// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

// errBusy is a call that waited for its base longer than limits.queue-wait.
var errBusy = errors.New("база занята другими запросами")

// errTimeout is a call that ran longer than limits.timeout.
var errTimeout = errors.New("запрос дольше предела")

// pool holds one COM connection a base: a connection is a 1C session and,
// on a server, a license. It opens at the first call and closes after
// limits.idle-close without calls and when the agent stops.
type pool struct {
	cfg *Config
	log *slog.Logger

	mu    sync.Mutex
	conns map[string]*baseConn
}

// baseConn is one base's connection and its queue: one call at a time.
type baseConn struct {
	conn *data.Conn
	turn chan struct{} // holds a token while a call runs

	mu      sync.Mutex
	last    time.Time // the last call ended
	waiting int
	calls   int
	held    string // the operation that has the base whole; calls are refused meanwhile
}

func newPool(cfg *Config, log *slog.Logger) *pool {
	return &pool{cfg: cfg, log: log, conns: map[string]*baseConn{}}
}

func (p *pool) get(name string) (*baseConn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if bc, ok := p.conns[name]; ok {
		return bc, nil
	}
	conn, err := p.newConn(name)
	if err != nil {
		return nil, err
	}
	bc := &baseConn{conn: conn, turn: make(chan struct{}, 1)}
	p.conns[name] = bc
	return bc, nil
}

// newConn is a connection to the base, not open yet: it opens at its
// first call.
func (p *pool) newConn(name string) (*data.Conn, error) {
	b, ok := p.cfg.Bases[name]
	if !ok {
		return nil, fmt.Errorf("нет базы %s", name)
	}
	cs, err := p.cfg.connection(b)
	if err != nil {
		return nil, err
	}
	return data.New(data.Options{
		Connection: cs, IdleClose: p.cfg.Limits.IdleClose,
		Logger: p.log.With("base", name),
	}), nil
}

// turn waits for the base's turn, up to limits.queue-wait.
func (p *pool) turn(ctx context.Context, bc *baseConn) error {
	select {
	case bc.turn <- struct{}{}:
		return nil
	case <-time.After(p.cfg.Limits.QueueWait):
		return errBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

// hold gives an operation the base whole: it waits its turn like a call,
// closes the agent's connection (its session would keep the base open and,
// on a server, would count as a user) and refuses calls until release.
func (p *pool) hold(ctx context.Context, name, why string) (release func(), err error) {
	bc, err := p.get(name)
	if err != nil {
		return nil, err
	}
	if err := p.turn(ctx, bc); err != nil {
		return nil, err
	}
	release = func() {
		bc.mu.Lock()
		bc.held = ""
		bc.mu.Unlock()
		<-bc.turn
	}
	if err := bc.conn.Close(); err != nil {
		release()
		return nil, fmt.Errorf("соединение агента с базой %s не закрылось: %w", name, err)
	}
	conn, err := p.newConn(name)
	if err != nil {
		release()
		return nil, err
	}
	bc.mu.Lock()
	bc.conn, bc.held = conn, why
	bc.mu.Unlock()
	return release, nil
}

// drop closes the agent's connection to the base, if it has one, after the
// call that runs; the next call opens it again.
func (p *pool) drop(ctx context.Context, name string) error {
	p.mu.Lock()
	_, ok := p.conns[name]
	p.mu.Unlock()
	if !ok {
		return nil
	}
	release, err := p.hold(ctx, name, "агент закрывает своё соединение")
	if err != nil {
		return err
	}
	release()
	return nil
}

// close closes every connection: the sessions end, the licenses go back.
func (p *pool) close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	errs := make([]error, 0, len(p.conns))
	for _, bc := range p.conns {
		errs = append(errs, bc.conn.Close())
	}
	p.conns = map[string]*baseConn{}
	return errors.Join(errs...)
}

// ConnState is what the agent knows of a base's connection.
type ConnState struct {
	Open    bool      `json:"open"` // the agent has a session in the base
	Busy    bool      `json:"busy"`
	Waiting int       `json:"waiting"`
	Calls   int       `json:"calls"`
	Last    time.Time `json:"last_call,omitzero"`
	Held    string    `json:"held,omitempty"` // the operation that has the base whole
}

func (p *pool) state(name string) ConnState {
	p.mu.Lock()
	bc, ok := p.conns[name]
	p.mu.Unlock()
	if !ok {
		return ConnState{}
	}
	bc.mu.Lock()
	defer bc.mu.Unlock()
	return ConnState{
		Open: bc.conn.Open(), Busy: len(bc.turn) > 0 && bc.held == "",
		Waiting: bc.waiting, Calls: bc.calls, Last: bc.last, Held: bc.held,
	}
}

// onBase runs f on the base's connection: it waits its turn up to
// queue-wait (then errBusy) and runs up to timeout (then errTimeout). COM
// cannot stop a call that runs: past the timeout the caller gets its
// answer and the call goes on to its end, its result dropped. Its session
// could be ended through the cluster (yagni).
func onBase[T any](ctx context.Context, p *pool, name string, f func(context.Context, *data.Conn) (T, error)) (T, error) {
	var zero T
	bc, err := p.get(name)
	if err != nil {
		return zero, err
	}
	bc.mu.Lock()
	if why := bc.held; why != "" {
		bc.mu.Unlock()
		return zero, config.Refused("база %s занята: %s – повторите, когда она закончится", name, why)
	}
	bc.waiting++
	bc.mu.Unlock()
	err = p.turn(ctx, bc)
	bc.mu.Lock()
	bc.waiting--
	if err == nil {
		bc.calls++
	}
	bc.mu.Unlock()
	if err != nil {
		return zero, err
	}
	cctx, cancel := context.WithTimeout(ctx, p.cfg.Limits.Timeout)
	defer cancel()
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1) // the call never blocks on a caller gone
	go func() {
		defer func() {
			bc.mu.Lock()
			bc.last = time.Now()
			bc.mu.Unlock()
			<-bc.turn
		}()
		v, err := f(cctx, bc.conn)
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		if errors.Is(r.err, context.DeadlineExceeded) && ctx.Err() == nil {
			return zero, errTimeout
		}
		return r.v, r.err
	case <-cctx.Done():
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		return zero, errTimeout
	}
}

// base is one base as the MCP tools and the HTTP handlers see it: every
// call through the pool, queries no longer than limits.rows, and nothing
// that writes.
type base struct {
	p    *pool
	name string
}

func (b *base) Info(ctx context.Context) (*data.Info, error) {
	return onBase(ctx, b.p, b.name, func(ctx context.Context, c *data.Conn) (*data.Info, error) {
		return c.Info(ctx)
	})
}

func (b *base) Query(ctx context.Context, in data.QueryRequest) (*data.QueryResult, error) {
	rows := b.p.cfg.Limits.Rows
	if in.Limit <= 0 || in.Limit > rows {
		in.Limit = rows
	}
	return onBase(ctx, b.p, b.name, func(ctx context.Context, c *data.Conn) (*data.QueryResult, error) {
		return c.Query(ctx, in)
	})
}

func (b *base) Metadata(ctx context.Context, kind, contains string) ([]data.MetaItem, error) {
	return onBase(ctx, b.p, b.name, func(ctx context.Context, c *data.Conn) ([]data.MetaItem, error) {
		return c.Metadata(ctx, kind, contains)
	})
}

func (b *base) Describe(ctx context.Context, name string) (*data.MetaObject, error) {
	return onBase(ctx, b.p, b.name, func(ctx context.Context, c *data.Conn) (*data.MetaObject, error) {
		return c.Describe(ctx, name)
	})
}

// Write is not offered: the agent reads only (stage of the design: actions
// come later, and data.exec never on prod).
func (b *base) Write(context.Context, data.WriteRequest) (*data.WriteResult, error) {
	return nil, errForbidden("агент данные не меняет")
}
