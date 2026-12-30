// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/trace"
)

// Server is a running agent.
type Server struct {
	// Ready, if set, is called once the agent takes requests, with the
	// address it listens on.
	Ready func(addr string)

	// Heard, if set, is called with every call answered and with every
	// operation begun and ended, from many goroutines at once.
	Heard func(Event)

	// Stopping, if set, is called when the agent is told to stop with
	// operations under way: the agent waits for them until the channel it
	// gives closes. Not set, they are cancelled at once.
	Stopping func(ctx context.Context, under []Op) (now <-chan struct{})

	cfg     *Config
	users   *Users
	audit   *Audit
	pool    *pool
	ops     *ops
	log     *slog.Logger
	version string
	started time.Time
	ctx     context.Context // ends when the agent stops: operations go with it

	sessions *sessions
	limiter  *limiter
	metrics  *metrics
	notices  *notices

	mcpMu   sync.Mutex
	mcpBase map[string]*mcp.Server

	clusterClient *cluster.Client

	running   sync.WaitGroup // the operations under way
	stateMu   sync.Mutex     // state.json
	leaveWait time.Duration  // how long base.dump waits for connections to close
	linger    time.Duration  // how long it serves on after the last operation

	cert func() (fp, pin string) // of the certificate, read once
}

// New makes an agent over its configuration.
func New(cfg *Config, version string, log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Server{
		cfg: cfg, users: OpenUsers(cfg.Path(UsersFile)), audit: OpenAudit(cfg.Path(AuditFile)),
		pool: newPool(cfg, log), ops: &ops{}, log: log, version: version, started: time.Now(),
		ctx: context.Background(), sessions: newSessions(), limiter: newLimiter(), metrics: newMetrics(),
		mcpBase: map[string]*mcp.Server{}, clusterClient: cluster.New(cfg.ClusterOptions()),
		leaveWait: leaveWait, linger: linger,
		cert: sync.OnceValues(func() (string, string) {
			return certPins(cfg.Path(CertFile))
		}),
	}
	s.notices = newNotices(cfg, version, log, s.untold)
	return s
}

// Run serves until ctx ends, then stops taking operations, cancels those
// under way or waits for them (see Stopping), lets the requests and the
// notices finish and closes the COM connections.
func (s *Server) Run(ctx context.Context) error {
	s.cfg.takeEnv()
	cert, err := s.cfg.Certificate()
	if err != nil {
		return fmt.Errorf("сертификат агента: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.Listen, err)
	}
	opsCtx, cancel := context.WithCancel(trace.With(context.WithoutCancel(ctx), s.log))
	defer cancel()
	s.ctx = opsCtx
	srv := &http.Server{
		Handler:           s.Handler(),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		// A call may run limits.timeout; logs and files lift the deadline.
		WriteTimeout: s.cfg.Limits.Timeout + s.cfg.Limits.QueueWait + 30*time.Second,
		IdleTimeout:  2 * time.Minute,
		ErrorLog:     slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	s.log.Info("agent started", "listen", ln.Addr().String(), "bases", len(s.cfg.Bases), "version", s.version)
	s.saveState()
	s.sweep(time.Now())
	s.notices.check()
	errc := make(chan error, 1)
	go func() { errc <- srv.ServeTLS(ln, "", "") }()
	if s.Ready != nil {
		s.Ready(ln.Addr().String())
	}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	hour := time.NewTicker(time.Hour)
	defer hour.Stop()
	for {
		select {
		case err := <-errc:
			return errors.Join(err, s.pool.close())
		case <-tick.C:
			s.saveState()
		case <-hour.C:
			s.sweep(time.Now())
		case <-ctx.Done():
			s.log.Info("agent stopping")
			s.finish(ctx)
			cancel() // the operations: their platform processes are killed
			sctx, scancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer scancel()
			err := srv.Shutdown(sctx)
			if errors.Is(err, context.DeadlineExceeded) {
				err = errors.New("запросы не закончились за 15 с, их ответы оборваны")
			}
			s.running.Wait()
			s.notices.close()
			err = errors.Join(err, s.pool.close())
			_ = os.Remove(s.cfg.Path(StateFile))
			return err
		}
	}
}

// route is one address of the API: who may call it and what it does.
type route struct {
	method, path string
	scope        string // "" for any key; "-" for no key
	summary      string
	h            func(w http.ResponseWriter, r *http.Request, u *User) error
}

func (s *Server) routes() []route {
	return []route{
		{"GET", "/healthz", "-", "жив ли агент", s.healthz},
		{"GET", "/v1/info", "", "версия, платформа, сервер, базы, мои права", s.info},
		{"GET", "/v1/openapi.json", "", "описание API", s.openapi},
		{"GET", "/v1/bases", ScopeRead, "базы агента: роль, соединение, последняя выгрузка .cf", s.listBases},
		{"GET", "/v1/bases/{base}", ScopeRead, "одна база: соединение, очередь, операции", s.getBase},
		{"POST", "/v1/data/{base}/query", ScopeRead, "запрос 1С от пользователя чтения", s.query},
		{"GET", "/v1/data/{base}/info", ScopeRead, "конфигурация, версия, режим совместимости", s.dataInfo},
		{"GET", "/v1/data/{base}/metadata", ScopeRead, "объекты вида: ?kind=Catalog&contains=", s.metadata},
		{"GET", "/v1/data/{base}/describe", ScopeRead, "реквизиты, измерения, ресурсы, ТЧ: ?name=", s.describe},
		{"GET", "/v1/cluster/sessions", ScopeRead, "сеансы: ?base=&app=&blocking=", s.clusterSessions},
		{"GET", "/v1/cluster/connections", ScopeRead, "соединения: ?base=", s.clusterConnections},
		{"GET", "/v1/cluster/processes", ScopeRead, "рабочие процессы", s.clusterProcesses},
		{"GET", "/v1/cluster/lock", ScopeRead, "запрет входа в базу: ?base=", s.clusterLock},
		{"POST", "/v1/ops", "", "запустить операцию: {op, base, args, preview, verbose}", s.startOp},
		{"GET", "/v1/ops", ScopeRead, "операции: ?state=running&base=", s.listOps},
		{"GET", "/v1/ops/{id}", ScopeRead, "статус операции", s.getOp},
		{"GET", "/v1/ops/{id}/log", ScopeRead, "лог операции потоком, пока идет; ?follow=false: только то, что уже есть", s.opLog},
		{"DELETE", "/v1/ops/{id}", "", "отменить идущую операцию", s.cancelOp},
		{"GET", "/v1/files", ScopeRead, "файлы результатов: .cf, .dt", s.listFiles},
		{"GET", "/v1/files/{name}", ScopeRead, "скачать файл (с докачкой)", s.getFile},
		{"PUT", "/v1/files/{name}", "", "загрузить .cf (push, cfg.load, cfg.compare) или .epf (enterprise.run): <база>-...", s.putFile},
		{"DELETE", "/v1/files/{name}", "", "удалить файл: act, а для .cf своей операции cfg.dump хватает read", s.deleteFile},
		{"GET", "/v1/audit", ScopeRead, "журнал вызовов: ?since=&user=&base=&limit=", s.getAudit},
		{"GET", "/metrics", ScopeMetrics, "метрики агента для Prometheus", s.getMetrics},
		{"POST", "/v1/login", "-", "вход в UI ключом", s.login},
		{"POST", "/v1/logout", "", "выход из UI", s.logout},
	}
}

// Handler is the agent's HTTP handler: the API, MCP and the UI.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.routes() {
		mux.Handle(rt.method+" "+rt.path, s.endpoint(rt))
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(s.mcpServer, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, Logger: s.log,
	})
	for _, p := range []string{"/mcp", "/mcp/{base}"} {
		mux.Handle(p, s.endpoint(route{
			path: p, scope: ScopeRead,
			h: func(w http.ResponseWriter, r *http.Request, u *User) error {
				if b := r.PathValue("base"); b != "" {
					if _, err := s.base(u, b); err != nil {
						return err
					}
				}
				noteMCP(r)
				mcpHandler.ServeHTTP(w, r.WithContext(withUser(r.Context(), u)))
				return nil
			},
		}))
	}
	s.uiRoutes(mux)
	return s.guard(mux)
}

// guard admits only the networks of allow-from and recovers from panics.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.log.Error("panic", "path", r.URL.Path, "panic", v)
				writeError(w, asAPI(fmt.Errorf("сбой агента: %v", v)))
			}
		}()
		ip := remoteIP(r)
		if !ip.IsValid() || !s.cfg.Allowed(ip) {
			s.metrics.count(http.StatusForbidden)
			writeError(w, asAPI(errForbidden("адрес %s не в allow-from агента", ip)))
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

// toLogin sends a browser without a session to the login page; htmx
// follows HX-Redirect instead of swapping the page into a fragment.
func toLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func remoteIP(r *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// call is what the audit learns of a request as it runs.
type call struct {
	base, op, detail string
	err              string // of a page that answers with the error in itself
}

type callKey struct{}

func noteCall(r *http.Request) *call {
	c, _ := r.Context().Value(callKey{}).(*call)
	if c == nil {
		return &call{}
	}
	return c
}

// polled are the addresses a monitor or an open page asks again and again.
var polled = map[string]bool{
	"/healthz": true, "/metrics": true,
	"/ui/ops/list": true, "/ui/ops/{id}/state": true, "/ui/ops/{id}/line": true, "/ui/ops/{id}/log": true,
}

// endpoint wraps a handler: the key and the right, the audit line, the
// error as JSON.
func (s *Server) endpoint(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		c := &call{base: r.PathValue("base")}
		r = r.WithContext(context.WithValue(trace.With(r.Context(), s.log), callKey{}, c))
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		var u *User
		err := func() error {
			if rt.scope == "-" {
				return rt.h(sw, r, nil)
			}
			var err error
			if u, err = s.authenticate(r); err != nil {
				return err
			}
			if rt.scope != "" && !u.Can(rt.scope) {
				return errForbidden("у ключа %s нет права %s", u.Name, rt.scope)
			}
			return rt.h(sw, r, u)
		}()
		rec := Record{
			Time: start.Truncate(time.Millisecond), IP: remoteIP(r).String(), Method: r.Method,
			Path: r.URL.Path, Base: c.base, Op: c.op, Detail: c.detail,
		}
		if u != nil {
			rec.User = u.Name
		}
		page := rt.path == "/{$}" || strings.HasPrefix(rt.path, "/ui/")
		if err != nil && page && !sw.wrote && asAPI(err).status == http.StatusUnauthorized {
			toLogin(sw, r)
			rec.Error, err = asAPI(err).msg, nil
		}
		if err != nil {
			if sw.wrote {
				s.log.Warn("error after the answer began", "path", r.URL.Path, "err", err)
			} else {
				e := asAPI(err)
				writeError(sw, e)
				rec.Error = e.msg
			}
		}
		rec.Error = cmp.Or(rec.Error, c.err)
		rec.Status, rec.MS = sw.status, time.Since(start).Milliseconds()
		trace.Call(r.Context(), start, err, "запрос", "метод", r.Method, "адрес", r.URL.RequestURI(),
			"от", rec.IP, "пользователь", rec.User, "код", rec.Status)
		s.metrics.count(sw.status)
		if polled[rt.path] && rec.Status < http.StatusBadRequest {
			return // every few seconds: not worth a line each
		}
		if aerr := s.audit.Add(rec); aerr != nil {
			s.log.Error("audit", "err", aerr)
		}
		s.answered(rt, r, rec, time.Since(start))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection: flushes and
// deadlines of streams and downloads.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// authenticate finds the user of a request: a key in Authorization, or the
// UI's session cookie (then a request that changes something must carry
// the session's CSRF token).
func (s *Server) authenticate(r *http.Request) (*User, error) {
	ip := remoteIP(r).String()
	if wait := s.limiter.blocked(ip); wait > 0 {
		return nil, errRateLimited(wait)
	}
	if h := r.Header.Get("Authorization"); h != "" {
		key, ok := strings.CutPrefix(h, "Bearer ")
		if !ok {
			return nil, errUnauthenticated("Authorization: нужно Bearer one_...")
		}
		u, err := s.users.Find(strings.TrimSpace(key), time.Now())
		if err != nil {
			return nil, err
		}
		if u == nil {
			s.limiter.fail(ip)
			return nil, errUnauthenticated("ключ неверен, отозван или истек")
		}
		return u, nil
	}
	if sess := s.sessions.get(r); sess != nil {
		u, err := s.users.Named(sess.user, time.Now())
		if err != nil || u == nil {
			return nil, errUnauthenticated("пользователь сеанса отозван: войдите снова")
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sess.csrfOK(r) {
			return nil, errForbidden("нет токена CSRF сеанса")
		}
		return u, nil
	}
	return nil, errUnauthenticated("нужен ключ: Authorization: Bearer one_... (выдает one agent user add на сервере)")
}

// base is a base the user may reach.
func (s *Server) base(u *User, name string) (*Base, error) {
	b, ok := s.cfg.Bases[name]
	switch {
	case !ok:
		return nil, errNotFound("нет базы %s у этого агента", name)
	case !u.Sees(name):
		return nil, errForbidden("у ключа %s нет доступа к базе %s", u.Name, name)
	}
	return b, nil
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request, _ *User) error {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.version})
	return nil
}

// Info is GET /v1/info.
type Info struct {
	Version  string    `json:"version"`
	Host     string    `json:"host"`
	Platform string    `json:"platform"`
	Started  time.Time `json:"started_at"`
	Bases    []string  `json:"bases"`
	Me       *User     `json:"me"`
	OS       string    `json:"os"`
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request, u *User) error {
	host, _ := os.Hostname()
	writeJSON(w, http.StatusOK, s.infoFor(u, host))
	return nil
}

func (s *Server) infoFor(u *User, host string) Info {
	in := Info{
		Version: s.version, Host: host, Platform: cmp.Or(s.cfg.Platform, "самая новая"),
		Started: s.started.Truncate(time.Second),
		Bases:   []string{}, Me: u, OS: runtime.GOOS + "/" + runtime.GOARCH,
	}
	for _, n := range s.cfg.Names() {
		if u.Sees(n) {
			in.Bases = append(in.Bases, n)
		}
	}
	return in
}

// BaseInfo is a base in GET /v1/bases.
type BaseInfo struct {
	Name  string    `json:"name"`
	Role  string    `json:"role"`
	Where string    `json:"where"` // ref@server or the file base's folder
	Conn  ConnState `json:"connection"`
	Cf    *FileInfo `json:"last_cf,omitempty"`
	Ops   []Op      `json:"ops,omitempty"`
}

func (s *Server) baseInfo(b *Base, files []FileInfo) BaseInfo {
	bi := BaseInfo{Name: b.Name, Role: string(b.Role), Where: b.Where(), Conn: s.pool.state(b.Name)}
	for i := range files {
		f := &files[i]
		if f.Base == b.Name && dumpedCf(f) && (bi.Cf == nil || f.Modified.After(bi.Cf.Modified)) {
			bi.Cf = f
		}
	}
	return bi
}

// dumped is how the name of a .cf goes on after the base in what the agent
// dumped: the time. A .cf uploaded says what it is for: push, load.
var dumped = regexp.MustCompile(`^-\d{8}-\d{6}`)

// dumpedCf reports whether f is a .cf dumped from its base, not uploaded.
func dumpedCf(f *FileInfo) bool {
	return uploadOp(f.Name) == "push" && dumped.MatchString(strings.TrimPrefix(f.Name, f.Base))
}

func (s *Server) listBases(w http.ResponseWriter, _ *http.Request, u *User) error {
	files, err := s.files()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.visibleBases(u, files))
	return nil
}

// visibleBases are the bases u sees, with their files.
func (s *Server) visibleBases(u *User, files []FileInfo) []BaseInfo {
	out := []BaseInfo{}
	for _, n := range s.cfg.Names() {
		if u.Sees(n) {
			out = append(out, s.baseInfo(s.cfg.Bases[n], files))
		}
	}
	return out
}

func (s *Server) getBase(w http.ResponseWriter, r *http.Request, u *User) error {
	b, err := s.base(u, r.PathValue("base"))
	if err != nil {
		return err
	}
	files, err := s.files()
	if err != nil {
		return err
	}
	bi := s.baseInfo(b, files)
	bi.Ops = s.ops.snapshot("", b.Name)
	writeJSON(w, http.StatusOK, bi)
	return nil
}

func (s *Server) startOp(w http.ResponseWriter, r *http.Request, u *User) error {
	var req OpRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	c := noteCall(r)
	c.base, c.op = req.Base, req.Op
	op, err := s.start(u, req)
	if err != nil {
		return err
	}
	c.detail = op.ID + args(req.Args).note(req.Op)
	writeJSON(w, http.StatusAccepted, s.ops.view(op))
	return nil
}

func (s *Server) listOps(w http.ResponseWriter, r *http.Request, u *User) error {
	writeJSON(w, http.StatusOK, s.visibleOps(u, r.URL.Query().Get("state"), r.URL.Query().Get("base")))
	return nil
}

// visibleOps are the operations u sees in the state and of the base given
// ("" for any).
func (s *Server) visibleOps(u *User, state, base string) []Op {
	out := []Op{}
	for _, op := range s.ops.snapshot(state, base) {
		if u.Sees(op.Base) {
			out = append(out, op)
		}
	}
	return out
}

func (s *Server) opFor(u *User, id string) (*Op, error) {
	op := s.ops.get(id)
	if op == nil || !u.Sees(op.Base) {
		return nil, errNotFound("нет операции %s", id)
	}
	return op, nil
}

func (s *Server) getOp(w http.ResponseWriter, r *http.Request, u *User) error {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	noteCall(r).base = op.Base
	writeJSON(w, http.StatusOK, s.ops.view(op))
	return nil
}

// opLog streams the log: what there is, then what comes, until the
// operation ends or the client goes. With ?follow=false only what there is,
// with its length: that is how a client tells it from a log that goes on.
func (s *Server) opLog(w http.ResponseWriter, r *http.Request, u *User) error {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	noteCall(r).base = op.Base
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("follow") == "false" {
		text, _, _ := op.log.from(0)
		w.Header().Set("Content-Length", strconv.Itoa(len(text)))
		_, _ = w.Write(text) // an error: the client went
		return nil
	}
	offset := 0
	for {
		chunk, closed, grow := op.log.from(offset)
		if len(chunk) > 0 {
			if _, err := w.Write(chunk); err != nil {
				return nil // the client went
			}
			_ = rc.Flush()
			offset += len(chunk)
		}
		if closed {
			return nil
		}
		select {
		case <-grow:
		case <-r.Context().Done():
			return nil
		}
	}
}

func (s *Server) cancelOp(w http.ResponseWriter, r *http.Request, u *User) error {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		return err
	}
	c := noteCall(r)
	c.base, c.op, c.detail = op.Base, op.Op, op.ID
	if !mayCancel(u, op) {
		return errForbidden("операцию %s запустил %s: отменить ее может он или ключ с правом act на %s",
			op.ID, op.User, op.Base)
	}
	op.cancel()
	writeJSON(w, http.StatusAccepted, map[string]string{"id": op.ID, "state": "canceling"})
	return nil
}

// mayCancel: an operation is cancelled by whoever started it, or by a key
// with act on its base; a key that only reads does not stop another's.
func mayCancel(u *User, op *Op) bool {
	return op.User == u.Name || u.Can(ScopeAct) && u.Sees(op.Base)
}

func (s *Server) getAudit(w http.ResponseWriter, r *http.Request, u *User) error {
	q := r.URL.Query()
	f := AuditFilter{User: q.Get("user"), Base: q.Get("base"), Limit: 1000}
	if v := q.Get("since"); v != "" {
		t, err := parseSince(v)
		if err != nil {
			return err
		}
		f.Since = t
	}
	if v := q.Get("limit"); v != "" {
		if _, err := fmt.Sscan(v, &f.Limit); err != nil || f.Limit < 1 {
			return errUsage("limit: целое больше 0")
		}
	}
	recs, err := s.audit.Read(f)
	if err != nil {
		return err
	}
	out := []Record{}
	for _, rec := range recs {
		if rec.Base == "" || u.Sees(rec.Base) {
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// parseSince reads an RFC 3339 time or a duration back from now (24h).
func parseSince(v string) (time.Time, error) {
	if d, err := time.ParseDuration(v); err == nil {
		return time.Now().Add(-d), nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, errUsage("since: время RFC 3339 (2026-12-19T09:00:00+05:00) или срок (24h)")
	}
	return t, nil
}

func (s *Server) getMetrics(w http.ResponseWriter, _ *http.Request, _ *User) error {
	running := len(s.ops.snapshot(StateRunning, ""))
	open := 0
	for _, n := range s.cfg.Names() {
		if s.pool.state(n).Open {
			open++
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	s.metrics.write(w, open, running, len(s.cfg.Bases))
	return nil
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return errUsage("тело запроса должно быть JSON: %v", err)
	}
	return nil
}

// AgentState is state.json: what one agent status shows of a running
// agent without a key: the file is the agent's own, readable by the
// server's administrators only.
type AgentState struct {
	PID     int                  `json:"pid"`
	Version string               `json:"version"`
	Listen  string               `json:"listen"`
	Started time.Time            `json:"started_at"`
	Updated time.Time            `json:"updated_at"`
	Conns   map[string]ConnState `json:"connections"`
	Ops     []Op                 `json:"ops"`
}

// saveState writes it, one at a time: an older state must not come after a
// newer one.
func (s *Server) saveState() {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st := AgentState{
		PID: os.Getpid(), Version: s.version, Listen: s.cfg.Listen, Started: s.started.Truncate(time.Second),
		Updated: time.Now().Truncate(time.Second), Conns: map[string]ConnState{},
	}
	for _, n := range s.cfg.Names() {
		st.Conns[n] = s.pool.state(n)
	}
	st.Ops = s.ops.snapshot("", "")
	if len(st.Ops) > 10 {
		st.Ops = st.Ops[:10]
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		s.log.Warn("state", "err", err)
		return
	}
	// Windows does not replace a file somebody reads, as one agent status does
	// for a moment.
	for range 10 {
		if err = fileflow.ReplaceBytes(s.cfg.Path(StateFile), data, 0o600); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.log.Warn("state", "err", err)
}

// ReadState reads the state file of a running agent.
func ReadState(cfg *Config) (*AgentState, error) {
	data, err := os.ReadFile(cfg.Path(StateFile))
	if err != nil {
		return nil, err
	}
	var st AgentState
	return &st, json.Unmarshal(data, &st)
}

// newToken is a random token for sessions and CSRF.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
