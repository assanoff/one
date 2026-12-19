// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// Op states.
const (
	StateQueued   = "queued"
	StateRunning  = "running"
	StateDone     = "done"
	StateFailed   = "failed"
	StateCanceled = "canceled"
)

// OpRequest starts an operation: POST /v1/ops.
type OpRequest struct {
	Op      string         `json:"op"`
	Base    string         `json:"base"`
	Args    map[string]any `json:"args,omitempty"`
	Preview bool           `json:"preview,omitempty"`
}

// Op is an operation: a long run of the platform on a base, followed by its
// log.
type Op struct {
	ID       string     `json:"id"`
	Op       string     `json:"op"`
	Base     string     `json:"base"`
	User     string     `json:"user"`
	Preview  bool       `json:"preview,omitempty"`
	State    string     `json:"state"`
	Started  time.Time  `json:"started_at"`
	Finished *time.Time `json:"finished_at,omitempty"`
	Files    []string   `json:"files"`
	Error    *string    `json:"error"`
	Code     string     `json:"error_code,omitempty"` // of the error, as an answer of the API has: NOT_FOUND, REFUSED…
	Result   any        `json:"result,omitempty"`     // what the operation found or did: sessions, the lock

	args   any // the arguments, parsed by the kind
	log    *opLog
	cancel context.CancelFunc
}

// opKind is what an operation needs: the right, whether it may touch prod,
// and what it does.
type opKind struct {
	scope    string
	prodAct  bool                                  // on prod it takes prod-act
	writes   bool                                  // on prod it takes allow-prod-writes too
	never    bool                                  // never on prod
	server   bool                                  // a server base only: it is the cluster's; no Designer
	parse    func(*Server, OpRequest) (any, error) // reads the arguments; nil: there are none
	run      func(ctx context.Context, s *Server, op *Op, r *platform.Runner) error
	ready    bool // done in this version
	describe string
}

// opKinds are the operations of the design; those not ready answer 501.
var opKinds = map[string]opKind{
	"cfg.dump":  {scope: ScopeRead, run: cfgDump, ready: true, describe: ".cf базы → файлы агента"},
	"base.dump": {scope: ScopeAct, prodAct: true, run: baseDump, ready: true, describe: ".dt базы → файлы агента"},
	"cluster.session.terminate": {
		scope: ScopeAct, prodAct: true, server: true, parse: parseTerminate, run: terminateOp, ready: true,
		describe: "завершить сеансы",
	},
	"cluster.lock": {
		scope: ScopeAct, prodAct: true, server: true, parse: parseLock, run: lockOp, ready: true,
		describe: "запрет сеансов",
	},
	"cluster.unlock": {
		scope: ScopeAct, prodAct: true, server: true, parse: parseUnlock, run: unlockOp, ready: true,
		describe: "снять запрет",
	},
	"cfg.load": {
		scope: ScopeAct, prodAct: true, writes: true, parse: parseLoad, run: cfgLoad, ready: true,
		describe: "загрузка .cf",
	},
	"push": {
		scope: ScopeAct, prodAct: true, writes: true, parse: parsePush, run: push, ready: true,
		describe: "доставка .cf: бэкап, запрет входа, загрузка, обновление БД",
	},
	"enterprise.run": {
		scope: ScopeAct, prodAct: true, writes: true, parse: parseRun, run: enterpriseRun, ready: true,
		describe: "пакетный запуск клиента: command (/C), file — обработка (/Execute)",
	},
	"data.exec": {
		scope: ScopeAct, never: true, parse: parseExec, run: dataExec, ready: true,
		describe: "выполнить код (параметры — params, откат — rollback)",
	},
	"data.call": {
		scope: ScopeAct, never: true, parse: parseCall, run: dataCall, ready: true,
		describe: "вызвать экспортную функцию",
	},
}

// ops keeps the operations of this run of the agent; their files stay in
// files\ after it.
type ops struct {
	mu   sync.Mutex
	list []*Op
}

func (o *ops) add(op *Op) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, x := range o.list {
		if x.Base == op.Base && (x.State == StateQueued || x.State == StateRunning) {
			return config.Refused("на базе %s уже идёт операция %s (%s): дождитесь её или отмените", x.Base, x.ID, x.Op)
		}
	}
	o.list = append(o.list, op)
	return nil
}

func (o *ops) get(id string) *Op {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, x := range o.list {
		if x.ID == id {
			return x
		}
	}
	return nil
}

// snapshot copies the operations the filter picks, newest first.
func (o *ops) snapshot(state, base string) []Op {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := []Op{}
	for _, x := range slices.Backward(o.list) {
		if (state == "" || x.State == state) && (base == "" || x.Base == base) {
			out = append(out, x.copy())
		}
	}
	return out
}

// view copies an operation as it is now: its run changes it.
func (o *ops) view(op *Op) Op {
	o.mu.Lock()
	defer o.mu.Unlock()
	return op.copy()
}

func (op *Op) copy() Op {
	c := *op
	c.Files = slices.Clone(op.Files)
	return c
}

func (o *ops) set(op *Op, f func(*Op)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f(op)
}

// newOpID is time-ordered: op_<time><random>, base32.
func newOpID() string {
	var b [10]byte
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixMilli())<<16)
	_, _ = rand.Read(b[6:])
	return "op_" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])
}

// opLog is an operation's log: written by the platform runner, read while
// it grows.
type opLog struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	closed bool
	grow   chan struct{} // closed and replaced at every write
}

func newOpLog() *opLog { return &opLog{grow: make(chan struct{})} }

func (l *opLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.buf.Write(p)
	close(l.grow)
	l.grow = make(chan struct{})
	return n, err
}

func (l *opLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	close(l.grow)
	l.grow = make(chan struct{})
}

// from returns the log after offset, whether it has ended, and a channel
// that closes when there is more.
func (l *opLog) from(offset int) ([]byte, bool, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buf.Bytes()
	if offset > len(b) {
		offset = len(b)
	}
	return slices.Clone(b[offset:]), l.closed, l.grow
}

// start checks the rights and starts an operation in the background.
func (s *Server) start(u *User, req OpRequest) (*Op, error) {
	kind, ok := opKinds[req.Op]
	if !ok {
		names := make([]string, 0, len(opKinds))
		for n := range opKinds {
			names = append(names, n)
		}
		slices.Sort(names)
		return nil, errUsage("неизвестная операция %q (%s)", req.Op, strings.Join(names, ", "))
	}
	b, err := s.base(u, req.Base)
	if err != nil {
		return nil, err
	}
	if err := s.mayRun(u, kind, req, b); err != nil {
		return nil, err
	}
	if !kind.ready {
		return nil, errNotImplemented("операция %s (%s) — в следующей версии агента", req.Op, kind.describe)
	}
	if kind.server && b.File != "" {
		return nil, fileBase(b)
	}
	var parsed any
	if kind.parse != nil {
		parsed, err = kind.parse(s, req)
	} else {
		err = args(req.Args).only()
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	op := &Op{
		ID: newOpID(), Op: req.Op, Base: req.Base, User: u.Name, Preview: req.Preview,
		State: StateQueued, Started: time.Now().Truncate(time.Second), Files: []string{},
		args: parsed, log: newOpLog(), cancel: cancel,
	}
	if err := s.ops.add(op); err != nil {
		cancel()
		return nil, err
	}
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		s.run(ctx, op, kind)
	}()
	return op, nil
}

// mayRun is the right to run an operation of kind on b.
func (s *Server) mayRun(u *User, kind opKind, req OpRequest, b *Base) error {
	prod := b.Role == config.RoleProd
	switch {
	case !u.Can(kind.scope):
		return errForbidden("у ключа %s нет права %s для %s", u.Name, kind.scope, req.Op)
	case prod && kind.never:
		return errForbidden("%s на рабочей базе %s не выполняется никогда", req.Op, b.Name)
	case prod && kind.prodAct && !u.Can(ScopeProdAct):
		return errForbidden("у ключа %s нет права prod-act на %s", u.Name, b.Name)
	case prod && kind.writes && !s.cfg.AllowProdWrites:
		return errForbidden("запись на прод выключена (allow-prod-writes: false)")
	}
	return nil
}

func (s *Server) run(ctx context.Context, op *Op, kind opKind) {
	defer op.cancel()
	defer op.log.close()
	s.ops.set(op, func(o *Op) { o.State = StateRunning })
	s.saveState()
	err := s.runOp(ctx, op, kind)
	now := time.Now().Truncate(time.Second)
	s.ops.set(op, func(o *Op) {
		o.Finished = &now
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			o.State = StateCanceled
		case err != nil:
			msg := err.Error()
			o.State, o.Error, o.Code = StateFailed, &msg, asAPI(err).code
		default:
			o.State = StateDone
		}
	})
	if err != nil {
		_, _ = fmt.Fprintf(op.log, "ошибка: %v\n", err)
	}
	s.log.Info("operation", "id", op.ID, "op", op.Op, "base", op.Base, "user", op.User, "state", op.State)
	s.saveState()
}

func (s *Server) runOp(ctx context.Context, op *Op, kind opKind) error {
	if kind.server {
		return kind.run(ctx, s, op, nil)
	}
	p, err := platform.PickDesigner(platform.Installed(platform.Roots()), s.cfg.Platform)
	if err != nil {
		return err
	}
	r := &platform.Runner{
		Exe: p.Designer(), LogDir: s.cfg.Path("logs"), Preview: op.Preview,
		Timeout: 2 * time.Hour, Out: op.log, LogFileHint: true,
	}
	if err := os.MkdirAll(r.LogDir, 0o700); err != nil {
		return err
	}
	return kind.run(ctx, s, op, r)
}

// cfgDump saves the base's configuration into the agent's files.
func cfgDump(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	conn, err := s.designerConn(s.cfg.Bases[op.Base])
	if err != nil {
		return err
	}
	return s.result(op, fmt.Sprintf("%s-%s.cf", op.Base, stamp()), func(tmp string) error {
		_, err := r.Designer(ctx, conn, "cfg-dump", "/DumpCfg", tmp)
		return err
	})
}
