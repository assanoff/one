// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// cluster is the agent's client of the cluster, made at its first use.
func (s *Server) cluster() (*cluster.Client, error) {
	s.clusterMu.Lock()
	defer s.clusterMu.Unlock()
	if s.clusterClient != nil {
		return s.clusterClient, nil
	}
	c := s.cfg.Cluster
	pw, err := s.cfg.Secret(c.Password)
	if err != nil {
		return nil, fmt.Errorf("cluster.password: %w", err)
	}
	s.clusterClient = cluster.New(cluster.Options{Agent: c.Agent, Cluster: c.Name, User: c.User, Password: pw})
	return s.clusterClient, nil
}

func fileBase(b *Base) error {
	return config.Refused("база %s файловая, кластера у нее нет", b.Name)
}

// account is who runs the Designer and changes the base's settings in the
// cluster: its admin, else its data user (a file base may have no users).
func (s *Server) account(b *Base) (cluster.Auth, error) {
	acc := b.Admin
	if acc.User == nil {
		acc = b.Data
	}
	pw, err := s.cfg.Secret(acc.Password)
	if err != nil {
		return cluster.Auth{}, fmt.Errorf("база %s, пользователь %s: %w", b.Name, acc.name(), err)
	}
	return cluster.Auth{User: acc.name(), Password: pw}, nil
}

// infobase is the cluster and the name of b in it.
func (s *Server) infobase(ctx context.Context, b *Base) (*cluster.Client, string, error) {
	if b.File != "" {
		return nil, "", fileBase(b)
	}
	c, err := s.cluster()
	if err != nil {
		return nil, "", err
	}
	id, err := c.Infobase(ctx, b.Ref)
	return c, id, err
}

// lockWait is how long the Designer's start waits for the cluster to tell
// of a lock.
const lockWait = 10 * time.Second

// permission is the code that lets the Designer into the base of op past a
// lock of its sessions, "" when there is none. A lock without a code keeps
// everyone out, the agent too. A cluster that does not answer is no refusal:
// the Designer may get in all the same.
func (s *Server) permission(ctx context.Context, op *Op, a cluster.Auth) (string, error) {
	b := s.cfg.Bases[op.Base]
	if b.File != "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	c, id, err := s.infobase(ctx, b)
	var l *cluster.Infobase
	if err == nil {
		l, err = c.Info(ctx, id, a)
	}
	switch {
	case err != nil:
		say(op, "закрыт ли вход в %s, кластер не сказал, Конфигуратор идет без кода разрешения: %s",
			b.Name, firstLine(err.Error()))
	case l.SessionsDeny && l.Code != "": // before its hours too: they may begin while op runs
		return l.Code, nil
	case l.Denies(time.Now()):
		return "", config.Refused("вход в %s закрыт без кода разрешения: one cluster unlock -b %s%s или "+
			"one cluster lock с --code", b.Name, b.Name, allowProd(b))
	}
	return "", nil
}

// leave closes the agent's own connections to the infobase of op: they
// would stand in the way of F7 until limits.idle-close.
func (s *Server) leave(ctx context.Context, op *Op) {
	b := s.cfg.Bases[op.Base]
	for _, n := range s.cfg.Names() {
		x, st := s.cfg.Bases[n], s.pool.state(n)
		same := strings.EqualFold(x.Ref, b.Ref) && strings.EqualFold(x.Server, b.Server)
		if !same || !st.Open && !st.Busy { // one that opens now is Busy
			continue
		}
		if err := s.pool.drop(ctx, n); err != nil {
			say(op, "соединение агента с %s не закрыто: %v", n, err)
			continue
		}
		say(op, "соединение агента с %s закрыто", n)
	}
}

// clusterBases are the bases a request is about, by their names in the
// cluster: the one named, or every server base the key sees.
func (s *Server) clusterBases(ctx context.Context, u *User, name string) (*cluster.Client, map[string]string, error) {
	if name != "" {
		b, err := s.base(u, name)
		if err != nil {
			return nil, nil, err
		}
		c, id, err := s.infobase(ctx, b)
		if err != nil {
			return nil, nil, err
		}
		return c, map[string]string{id: b.Name}, nil
	}
	var refs []*Base
	for _, n := range s.cfg.Names() {
		if b := s.cfg.Bases[n]; b.Ref != "" && u.Sees(n) {
			refs = append(refs, b)
		}
	}
	if len(refs) == 0 {
		return nil, map[string]string{}, nil
	}
	c, err := s.cluster()
	if err != nil {
		return nil, nil, err
	}
	ids, err := c.Infobases(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]string{}
	for _, b := range refs {
		if id, ok := ids[strings.ToLower(b.Ref)]; ok {
			out[id] = b.Name
		}
	}
	return c, out, nil
}

// one is the only key of m, "" when there are more: the whole cluster is
// then listed and the agent picks.
func one(m map[string]string) string {
	if len(m) != 1 {
		return ""
	}
	for k := range m {
		return k
	}
	return ""
}

// sessionsFor are the sessions of the bases name stands for; with blocking
// only those that wait for a lock or hold one others wait for.
func (s *Server) sessionsFor(ctx context.Context, u *User, name string, apps []string, blocking bool) ([]cluster.Session, error) {
	out := []cluster.Session{}
	c, ibs, err := s.clusterBases(ctx, u, name)
	if err != nil || len(ibs) == 0 {
		return out, err
	}
	ss, err := c.Sessions(ctx, one(ibs))
	if err != nil {
		return nil, err
	}
	for _, x := range ss {
		if n, ok := ibs[x.Infobase]; ok {
			x.Base = n
			out = append(out, x)
		}
	}
	if blocking {
		var conns []cluster.Connection
		dbms := func(x cluster.Session) bool {
			return x.BlockedByDBMS != 0
		}
		if slices.ContainsFunc(out, dbms) {
			if conns, err = c.Connections(ctx, one(ibs)); err != nil {
				return nil, err
			}
		}
		out = locking(out, conns)
	}
	if len(apps) > 0 {
		out = slices.DeleteFunc(out, func(x cluster.Session) bool {
			return !slices.ContainsFunc(apps, func(a string) bool {
				return strings.EqualFold(a, x.App)
			})
		})
	}
	slices.SortFunc(out, func(a, b cluster.Session) int {
		return cmp.Or(strings.Compare(a.Base, b.Base), a.Number-b.Number)
	})
	return out, nil
}

// locking keeps the sessions that wait for a lock and those that hold one
// another waits for: blocked-by-ls names a session, blocked-by-dbms a
// connection, whose session the connections tell.
func locking(ss []cluster.Session, conns []cluster.Connection) []cluster.Session {
	session := map[int]int{}
	for _, c := range conns {
		session[c.Number] = c.Session
	}
	held := map[int]bool{}
	for _, x := range ss {
		if x.BlockedByLS != 0 {
			held[x.BlockedByLS] = true
		}
		if n := session[x.BlockedByDBMS]; x.BlockedByDBMS != 0 && n != 0 {
			held[n] = true
		}
	}
	return slices.DeleteFunc(ss, func(x cluster.Session) bool {
		return !x.Waits() && !held[x.Number]
	})
}

// splitList splits a list written with commas, spaces or both.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' '
	})
}

func (s *Server) clusterSessions(w http.ResponseWriter, r *http.Request, u *User) error {
	q := r.URL.Query()
	blocking := false
	if v := q.Get("blocking"); v != "" {
		var err error
		if blocking, err = strconv.ParseBool(v); err != nil {
			return errUsage("blocking: true или false, а дано %q", v)
		}
	}
	noteCall(r).base = q.Get("base")
	ss, err := s.sessionsFor(r.Context(), u, q.Get("base"), splitList(q.Get("app")), blocking)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": ss})
	return nil
}

// connectionsFor are the connections to the bases name stands for.
func (s *Server) connectionsFor(ctx context.Context, u *User, name string) ([]cluster.Connection, error) {
	out := []cluster.Connection{}
	c, ibs, err := s.clusterBases(ctx, u, name)
	if err != nil || len(ibs) == 0 {
		return out, err
	}
	cs, err := c.Connections(ctx, one(ibs))
	if err != nil {
		return nil, err
	}
	for _, x := range cs {
		if n, ok := ibs[x.Infobase]; ok {
			x.Base = n
			out = append(out, x)
		}
	}
	return out, nil
}

func (s *Server) clusterConnections(w http.ResponseWriter, r *http.Request, u *User) error {
	name := r.URL.Query().Get("base")
	noteCall(r).base = name
	cs, err := s.connectionsFor(r.Context(), u, name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": cs})
	return nil
}

func (s *Server) clusterProcesses(w http.ResponseWriter, r *http.Request, _ *User) error {
	c, err := s.cluster()
	if err != nil {
		return err
	}
	ps, err := c.Processes(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"processes": ps})
	return nil
}

func (s *Server) clusterLock(w http.ResponseWriter, r *http.Request, u *User) error {
	name := r.URL.Query().Get("base")
	if name == "" {
		return errUsage("нужен ?base=")
	}
	noteCall(r).base = name
	info, err := s.lockState(r.Context(), u, name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, info)
	return nil
}

func (s *Server) lockState(ctx context.Context, u *User, name string) (*cluster.Infobase, error) {
	b, err := s.base(u, name)
	if err != nil {
		return nil, err
	}
	c, id, err := s.infobase(ctx, b)
	if err != nil {
		return nil, err
	}
	a, err := s.account(b)
	if err != nil {
		return nil, err
	}
	return c.Info(ctx, id, a)
}

// termArgs are cluster.session.terminate's: the sessions by number or id,
// or the applications, and the message the users see.
type termArgs struct {
	ids, apps []string
	message   string
}

func parseTerminate(_ *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("sessions", "app", "message"); err != nil {
		return nil, err
	}
	var t termArgs
	var err error
	if t.ids, err = a.strs("sessions"); err != nil {
		return nil, err
	}
	if t.apps, err = a.strs("app"); err != nil {
		return nil, err
	}
	if t.message, err = a.str("message"); err != nil {
		return nil, err
	}
	if len(t.ids) > 0 && len(t.apps) > 0 {
		return nil, errUsage("sessions и app вместе: либо номера сеансов, либо приложения")
	}
	return t, nil
}

func sessionLine(x cluster.Session) string {
	return fmt.Sprintf("%d %s %s %s", x.Number, cmp.Or(x.User, "-"), x.App, x.Host)
}

// terminateOp ends the sessions of a base: named ones (even the cluster's
// own), those of the applications, or all but the cluster's own, the agent's
// connection among them.
func terminateOp(ctx context.Context, s *Server, op *Op, _ *platform.Runner) error {
	a := op.args.(termArgs)
	c, ib, err := s.infobase(ctx, s.cfg.Bases[op.Base])
	if err != nil {
		return err
	}
	if len(a.ids)+len(a.apps) == 0 && !op.Preview {
		s.leave(ctx, op)
	}
	ss, err := c.Sessions(ctx, ib)
	if err != nil {
		return err
	}
	pick := cluster.Pick(a.ids, a.apps)
	todo := slices.DeleteFunc(slices.Clone(ss), func(x cluster.Session) bool {
		return !pick(x)
	})
	var missing []string
	for _, id := range a.ids {
		if !slices.ContainsFunc(ss, cluster.Pick([]string{id}, nil)) {
			missing = append(missing, id)
			_, _ = fmt.Fprintf(op.log, "сеанса %s в базе %s нет\n", id, op.Base)
		}
	}
	if op.Preview || len(todo) == 0 {
		for _, x := range todo {
			_, _ = fmt.Fprintf(op.log, "завершить: %s\n", sessionLine(x))
		}
		res := &cluster.Terminated{Ended: []cluster.Session{}, Left: todo}
		s.ops.set(op, func(o *Op) { o.Result = res })
		if len(todo) == 0 && len(missing) > 0 {
			return config.NotFound("в базе %s нет сеансов %s", op.Base, strings.Join(missing, ", "))
		}
		if len(todo) == 0 {
			_, _ = fmt.Fprintln(op.log, "завершать нечего")
		}
		return nil
	}
	res, err := c.Terminate(ctx, ib, pick, a.message)
	if err != nil {
		return err
	}
	s.ops.set(op, func(o *Op) { o.Result = res })
	for _, x := range res.Ended {
		_, _ = fmt.Fprintf(op.log, "завершен: %s\n", sessionLine(x))
	}
	for _, x := range res.Left {
		_, _ = fmt.Fprintf(op.log, "остался: %s\n", sessionLine(x))
	}
	for _, e := range res.Errors {
		_, _ = fmt.Fprintf(op.log, "ошибка: %s\n", e)
	}
	if len(res.Left) > 0 {
		return fmt.Errorf("за %d раунда не завершены сеансы: %d", 3, len(res.Left))
	}
	return nil
}

func parseLock(_ *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("message", "code", "jobs", "from", "to"); err != nil {
		return nil, err
	}
	var l cluster.Lock
	var err error
	if l.Message, err = a.str("message"); err != nil {
		return nil, err
	}
	if l.Code, err = a.str("code"); err != nil {
		return nil, err
	}
	if l.Jobs, err = a.boolean("jobs"); err != nil {
		return nil, err
	}
	if l.From, err = a.time("from"); err != nil {
		return nil, err
	}
	if l.To, err = a.time("to"); err != nil {
		return nil, err
	}
	if !l.From.IsZero() && !l.To.IsZero() && !l.To.After(l.From) {
		return nil, errUsage("to раньше from")
	}
	return l, nil
}

// describeLock is the lock in words, for the log.
func describeLock(l cluster.Lock) string {
	var parts []string
	if l.Message != "" {
		parts = append(parts, `сообщение "`+l.Message+`"`)
	}
	if l.Code != "" {
		parts = append(parts, "с кодом разрешения (/UC) входить можно")
	} else {
		parts = append(parts, "кода разрешения нет: не войдет никто, снять запрет: unlock")
	}
	switch {
	case !l.From.IsZero() && !l.To.IsZero():
		parts = append(parts, "с "+l.From.Format("02.01 15:04")+" по "+l.To.Format("02.01 15:04"))
	case !l.From.IsZero():
		parts = append(parts, "с "+l.From.Format("02.01 15:04"))
	case !l.To.IsZero():
		parts = append(parts, "до "+l.To.Format("02.01 15:04"))
	}
	if l.Jobs {
		parts = append(parts, "и регламентные задания")
	}
	return strings.Join(parts, "; ")
}

// lockOp keeps new sessions, and with jobs the scheduled jobs, out of a
// base; the sessions there stay, but for the agent's own: terminate ends
// them.
func lockOp(ctx context.Context, s *Server, op *Op, _ *platform.Runner) error {
	l := op.args.(cluster.Lock)
	b := s.cfg.Bases[op.Base]
	c, ib, err := s.infobase(ctx, b)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(op.log, "запрет входа в %s: %s\n", b.Name, describeLock(l))
	if op.Preview {
		return nil
	}
	a, err := s.account(b)
	if err != nil {
		return err
	}
	if err := c.Lock(ctx, ib, a, l); err != nil {
		return err
	}
	s.leave(ctx, op) // after the lock: a new one does not open then
	return s.noteLock(ctx, c, ib, a, op, "вход запрещен")
}

func parseUnlock(_ *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("jobs"); err != nil {
		return nil, err
	}
	return a.boolean("jobs")
}

func unlockOp(ctx context.Context, s *Server, op *Op, _ *platform.Runner) error {
	jobs := op.args.(bool)
	b := s.cfg.Bases[op.Base]
	c, ib, err := s.infobase(ctx, b)
	if err != nil {
		return err
	}
	what := "вход"
	if jobs {
		what = "вход и регламентные задания"
	}
	_, _ = fmt.Fprintf(op.log, "разрешить в %s: %s\n", b.Name, what)
	if op.Preview {
		return nil
	}
	a, err := s.account(b)
	if err != nil {
		return err
	}
	if err := c.Unlock(ctx, ib, a, jobs); err != nil {
		return err
	}
	return s.noteLock(ctx, c, ib, a, op, "разрешено")
}

// noteLock reads the lock back into the operation's result.
func (s *Server) noteLock(ctx context.Context, c *cluster.Client, ib string, a cluster.Auth, op *Op, done string) error {
	info, err := c.Info(ctx, ib, a)
	if err != nil {
		return err
	}
	s.ops.set(op, func(o *Op) { o.Result = info })
	_, _ = fmt.Fprintf(op.log, "%s: запрет входа %s, запрет регламентных заданий %s\n", done,
		onOff(info.SessionsDeny), onOff(info.JobsDeny))
	return nil
}

func onOff(b bool) string {
	if b {
		return "включен"
	}
	return "выключен"
}
