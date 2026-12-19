// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// rac is the agent's client of the cluster, made at its first use: rac.exe
// from cluster.rac, else next to the platform's 1cv8.exe.
func (s *Server) rac() (*cluster.Client, error) {
	s.racMu.Lock()
	defer s.racMu.Unlock()
	if s.racClient != nil {
		return s.racClient, nil
	}
	c := s.cfg.Cluster
	exe := c.Rac
	if exe == "" {
		p, err := platform.PickDesigner(platform.Installed(platform.Roots()), s.cfg.Platform)
		if err != nil {
			return nil, err
		}
		exe = filepath.Join(filepath.Dir(p.Designer()), "rac.exe")
	}
	if !fileflow.Exists(exe) {
		return nil, config.NotFound("нет %s: поставьте компоненту платформы «Администрирование сервера "+
			"1С:Предприятия» или укажите путь в cluster.rac", exe)
	}
	pw, err := s.cfg.Secret(c.Password)
	if err != nil {
		return nil, fmt.Errorf("cluster.password: %w", err)
	}
	s.racClient = cluster.New(cluster.Options{Rac: exe, RAS: c.RAS, Cluster: c.Name, User: c.User, Password: pw})
	return s.racClient, nil
}

func fileBase(b *Base) error {
	return config.Refused("%s — файловая база: кластера у неё нет", b.Name)
}

// account is who runs the Designer and changes the base's settings in the
// cluster: its admin, else its data user (a file base may have no users).
func (s *Server) account(b *Base) (cluster.Auth, error) {
	acc := b.Admin
	if acc.User == "" {
		acc = b.Data
	}
	pw, err := s.cfg.Secret(acc.Password)
	if err != nil {
		return cluster.Auth{}, fmt.Errorf("база %s, пользователь %s: %w", b.Name, acc.User, err)
	}
	return cluster.Auth{User: acc.User, Password: pw}, nil
}

// infobase is the cluster and the id of b in it.
func (s *Server) infobase(ctx context.Context, b *Base) (*cluster.Client, string, error) {
	if b.File != "" {
		return nil, "", fileBase(b)
	}
	c, err := s.rac()
	if err != nil {
		return nil, "", err
	}
	id, err := c.Infobase(ctx, b.Ref)
	return c, id, err
}

// clusterBases are the bases a request is about, by their ids in the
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
	c, err := s.rac()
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

// one is the only key of m, "" when there are more: rac then lists the
// whole cluster and the agent picks.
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

func (s *Server) clusterConnections(w http.ResponseWriter, r *http.Request, u *User) error {
	name := r.URL.Query().Get("base")
	noteCall(r).base = name
	out := []cluster.Connection{}
	c, ibs, err := s.clusterBases(r.Context(), u, name)
	if err != nil {
		return err
	}
	if len(ibs) > 0 {
		cs, err := c.Connections(r.Context(), one(ibs))
		if err != nil {
			return err
		}
		for _, x := range cs {
			if n, ok := ibs[x.Infobase]; ok {
				x.Base = n
				out = append(out, x)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": out})
	return nil
}

func (s *Server) clusterProcesses(w http.ResponseWriter, r *http.Request, _ *User) error {
	c, err := s.rac()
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
// own), those of the applications, or all but the cluster's own.
func terminateOp(ctx context.Context, s *Server, op *Op, _ *platform.Runner) error {
	a := op.args.(termArgs)
	c, ib, err := s.infobase(ctx, s.cfg.Bases[op.Base])
	if err != nil {
		return err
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
		_, _ = fmt.Fprintf(op.log, "завершён: %s\n", sessionLine(x))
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
		parts = append(parts, "сообщение «"+l.Message+"»")
	}
	if l.Code != "" {
		parts = append(parts, "с кодом разрешения (/UC) входить можно")
	} else {
		parts = append(parts, "кода разрешения нет: не войдёт никто, снять — unlock")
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
// base; the sessions there stay: terminate ends them.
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
	return s.noteLock(ctx, c, ib, a, op, "вход запрещён")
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
		return "включён"
	}
	return "выключен"
}
