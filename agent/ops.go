// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"cmp"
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

// States are all of them, in the order an operation goes through.
var States = []string{StateQueued, StateRunning, StateDone, StateFailed, StateCanceled}

// OpRequest starts an operation: POST /v1/ops.
type OpRequest struct {
	Op      string         `json:"op"`
	Base    string         `json:"base"`
	Args    map[string]any `json:"args,omitempty"`
	Preview bool           `json:"preview,omitempty"`
	Verbose bool           `json:"verbose,omitempty"` // the whole log of the Designer, noise included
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
	Code     string     `json:"error_code,omitempty"` // of the error, as an answer of the API has: NOT_FOUND, REFUSED...
	Result   any        `json:"result,omitempty"`     // what the operation found or did: sessions, the lock

	Undelivered []string `json:"undelivered,omitempty"` // names of notify that were not told of its end; why is in agent.log

	args    any // the arguments, parsed by the kind
	verbose bool
	log     *opLog
	cancel  context.CancelFunc
}

// opKind is what an operation needs: the right (act takes prod-act on
// prod), whether it may touch prod, and what it does.
type opKind struct {
	scope  string
	writes bool                                  // on prod it takes allow-prod-writes too
	never  bool                                  // never on prod
	server bool                                  // a server base only: it is the cluster's; no Designer
	parse  func(*Server, OpRequest) (any, error) // reads the arguments; nil: there are none
	run    func(ctx context.Context, s *Server, op *Op, r *platform.Runner) error
}

// opKinds are the operations of the agent.
var opKinds = map[string]opKind{
	"cfg.dump":                  {scope: ScopeRead, parse: parseDump, run: cfgDump}, // the .cf into the agent's files
	"cfg.compare":               {scope: ScopeRead, parse: parseCompare, run: cfgCompare},
	"base.dump":                 {scope: ScopeAct, run: baseDump}, // the .dt into the agent's files
	"cluster.session.terminate": {scope: ScopeAct, server: true, parse: parseTerminate, run: terminateOp},
	"cluster.lock":              {scope: ScopeAct, server: true, parse: parseLock, run: lockOp},
	"cluster.unlock":            {scope: ScopeAct, server: true, parse: parseUnlock, run: unlockOp},
	"cfg.load":                  {scope: ScopeAct, writes: true, parse: parseLoad, run: cfgLoad},
	"cfg.rollback":              {scope: ScopeAct, writes: true, run: cfgRollback},
	"push":                      {scope: ScopeAct, writes: true, parse: parsePush, run: push},
	"enterprise.run":            {scope: ScopeAct, never: true, parse: parseRun, run: enterpriseRun},
	"data.exec":                 {scope: ScopeAct, never: true, parse: parseExec, run: dataExec},
	"data.call":                 {scope: ScopeAct, never: true, parse: parseCall, run: dataCall},
}

// ops keeps the operations of this run of the agent; their files stay in
// files\ after it.
type ops struct {
	mu     sync.Mutex
	list   []*Op
	closed bool // the agent stops: no new ones
}

func (o *ops) add(op *Op) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return config.Refused("агент останавливается: новые операции он не начинает")
	}
	for _, x := range o.list {
		if x.Base == op.Base && x.under() {
			return config.Refused("на базе %s уже идет операция %s (%s): дождитесь ее или отмените", x.Base, x.ID, x.Op) // underWay reads it
		}
	}
	o.list = append(o.list, op)
	return nil
}

// under reports whether the operation has not ended yet.
func (op *Op) under() bool {
	return op.State == StateQueued || op.State == StateRunning
}

// under counts the operations that have not ended.
func (o *ops) under() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, x := range o.list {
		if x.under() {
			n++
		}
	}
	return n
}

// close refuses new operations from now on and gives those under way.
func (o *ops) close() []Op {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	var out []Op
	for _, x := range o.list {
		if x.under() {
			out = append(out, x.copy())
		}
	}
	return out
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

// dumped reports whether a cfg.dump of user made the file name. The agent
// remembers its operations until it stops; then nobody's dump is known.
func (o *ops) dumped(user, name string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.ContainsFunc(o.list, func(x *Op) bool {
		return x.Op == "cfg.dump" && x.User == user && slices.Contains(x.Files, name)
	})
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
	c.Files, c.Undelivered = slices.Clone(op.Files), slices.Clone(op.Undelivered)
	return c
}

func (o *ops) set(op *Op, f func(*Op)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f(op)
}

// newOpID is op_<time><random>. In the hex alphabet of base32 the digits come
// before the letters, as they do in text: the numbers sort by time.
func newOpID() string {
	var b [10]byte
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixMilli())<<16)
	_, _ = rand.Read(b[6:])
	return "op_" + base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])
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
		args: parsed, verbose: req.Verbose, log: newOpLog(), cancel: cancel,
	}
	if err := s.ops.add(op); err != nil {
		cancel()
		return nil, err
	}
	s.opEvent(op, StateRunning, nil, 0)
	s.running.Go(func() {
		s.run(ctx, op, kind)
	})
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
	case prod && kind.scope == ScopeAct && !u.Can(ScopeProdAct):
		return errForbidden("у ключа %s нет права prod-act на %s", u.Name, b.Name)
	case prod && kind.writes && !s.cfg.AllowProdWrites:
		return errForbidden("запись на прод выключена (allow-prod-writes: false)")
	}
	return nil
}

func (s *Server) run(ctx context.Context, op *Op, kind opKind) {
	defer op.cancel()
	defer op.log.close()
	start := time.Now()
	s.ops.set(op, func(o *Op) { o.State = StateRunning })
	s.saveState()
	err := s.runOp(ctx, op, kind)
	s.ops.set(op, func(o *Op) {
		o.Finished = new(time.Now().Truncate(time.Second))
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			o.State = StateCanceled
		case err != nil:
			o.State, o.Error, o.Code = StateFailed, new(err.Error()), asAPI(err).code
		default:
			o.State = StateDone
		}
	})
	if err != nil {
		_, _ = fmt.Fprintf(op.log, "ошибка: %v\n", err)
	}
	s.log.Info("operation", "id", op.ID, "op", op.Op, "base", op.Base, "user", op.User, "state", op.State)
	s.opEvent(op, op.State, err, time.Since(start))
	s.saveState()
	ended := s.ops.view(op)
	if n := newNotice(s.cfg.Name, &ended); n != nil {
		s.notices.put(n)
	}
}

// untold marks the operation of n: the recipient was not told of its end.
func (s *Server) untold(n *Notice, recipient string) {
	op := s.ops.get(n.ID)
	if op == nil {
		return
	}
	s.ops.set(op, func(o *Op) {
		o.Undelivered = append(o.Undelivered, recipient)
	})
	s.saveState()
}

func (s *Server) runOp(ctx context.Context, op *Op, kind opKind) error {
	if kind.server {
		return kind.run(ctx, s, op, nil)
	}
	p, err := platform.FindDesigner(s.cfg.Platform)
	if err != nil {
		return err
	}
	r := s.runner(p.Designer(), 2*time.Hour, op.log)
	r.Preview, r.Verbose = op.Preview, op.verbose
	for _, dir := range []string{r.LogDir, r.TempDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return kind.run(ctx, s, op, r)
}

// parseDump reads cfg.dump's which: main, the main configuration (it is
// the default), or db, the one the database works by.
func parseDump(_ *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("which"); err != nil {
		return nil, err
	}
	which, err := a.str("which")
	if err != nil {
		return nil, err
	}
	which = cmp.Or(which, platform.MainCfg)
	if which != platform.MainCfg && which != platform.DBCfg {
		return nil, errUsage("which: main (основная конфигурация) или db (конфигурация базы данных), а дано %q", which)
	}
	return which, nil
}

// cfgDump saves a configuration of the base into the agent's files.
func cfgDump(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	conn, err := s.designerConn(ctx, op)
	if err != nil {
		return err
	}
	key, name := "/DumpCfg", fmt.Sprintf("%s-%s.cf", op.Base, stamp())
	if op.args == platform.DBCfg {
		key, name = "/DumpDBCfg", fmt.Sprintf("%s-%s-db.cf", op.Base, stamp())
	}
	return s.dump(ctx, op, r, conn, "cfg-dump", key, name)
}
