// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/mcpserver"
)

// QueryResult is POST /v1/data/{base}/query: the rows and how long the
// base took.
type QueryResult struct {
	*data.QueryResult
	ElapsedMS int64 `json:"elapsed_ms"`
}

func (s *Server) dataBase(r *http.Request, u *User) (*base, error) {
	b, err := s.base(u, r.PathValue("base"))
	if err != nil {
		return nil, err
	}
	return &base{p: s.pool, name: b.Name}, nil
}

func (s *Server) query(w http.ResponseWriter, r *http.Request, u *User) error {
	b, err := s.dataBase(r, u)
	if err != nil {
		return err
	}
	var in data.QueryRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Text) == "" {
		return errUsage("нет text: текст запроса 1С")
	}
	noteCall(r).detail = firstLine(in.Text)
	start := time.Now()
	res, err := b.Query(r.Context(), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, QueryResult{QueryResult: res, ElapsedMS: time.Since(start).Milliseconds()})
	return nil
}

func (s *Server) dataInfo(w http.ResponseWriter, r *http.Request, u *User) error {
	b, err := s.dataBase(r, u)
	if err != nil {
		return err
	}
	res, err := b.Info(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) metadata(w http.ResponseWriter, r *http.Request, u *User) error {
	b, err := s.dataBase(r, u)
	if err != nil {
		return err
	}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		return errUsage("нет kind: вид объектов (Catalogs, Справочники, ...)")
	}
	noteCall(r).detail = kind
	res, err := b.Metadata(r.Context(), kind, r.URL.Query().Get("contains"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, mcpserver.MetadataResult{Items: res})
	return nil
}

func (s *Server) describe(w http.ResponseWriter, r *http.Request, u *User) error {
	b, err := s.dataBase(r, u)
	if err != nil {
		return err
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		return errUsage("нет name: Справочник.Имя, Документ.Имя, ...")
	}
	noteCall(r).detail = name
	res, err := b.Describe(r.Context(), name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func firstLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return s
}

// FileInfo is a result file: a .cf or .dt of an operation.
type FileInfo struct {
	Name     string    `json:"name"`
	Base     string    `json:"base"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// files lists the result files. A file is named <base>-<time>.<ext>: its
// base is the longest base name it starts with.
func (s *Server) files() ([]FileInfo, error) {
	entries, err := os.ReadDir(s.cfg.Path(FilesDir))
	if os.IsNotExist(err) {
		return []FileInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []FileInfo{}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, FileInfo{
			Name: e.Name(), Base: s.baseOfFile(e.Name()), Size: info.Size(),
			Modified: info.ModTime().Truncate(time.Second),
		})
	}
	slices.SortFunc(out, func(a, b FileInfo) int {
		return b.Modified.Compare(a.Modified)
	})
	return out, nil
}

// file is a result file the user may see.
func (s *Server) file(u *User, name string) (*FileInfo, error) {
	if name == "" || strings.ContainsAny(name, `/\:`) || strings.HasPrefix(name, ".") {
		return nil, errUsage("имя файла %q", name)
	}
	files, err := s.files()
	if err != nil {
		return nil, err
	}
	for i := range files {
		if files[i].Name == name && files[i].Base != "" && u.Sees(files[i].Base) {
			return &files[i], nil
		}
	}
	return nil, errNotFound("нет файла %s", name)
}

func (s *Server) listFiles(w http.ResponseWriter, _ *http.Request, u *User) error {
	files, err := s.files()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, visibleFiles(u, files))
	return nil
}

// visibleFiles are the files of the bases u sees.
func visibleFiles(u *User, files []FileInfo) []FileInfo {
	out := []FileInfo{}
	for _, f := range files {
		if f.Base != "" && u.Sees(f.Base) {
			out = append(out, f)
		}
	}
	return out
}

// getFile serves a file with Range: a .cf of hundreds of megabytes over a
// VPN resumes where it broke.
func (s *Server) getFile(w http.ResponseWriter, r *http.Request, u *User) error {
	f, err := s.file(u, r.PathValue("name"))
	if err != nil {
		return err
	}
	c := noteCall(r)
	c.base, c.detail = f.Base, f.Name
	file, err := os.Open(filepath.Join(s.cfg.Path(FilesDir), f.Name))
	if err != nil {
		return err
	}
	defer file.Close() //nolint:errcheck // read only
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", f.Name))
	http.ServeContent(w, r, f.Name, f.Modified, file)
	return nil
}

// deleteFile takes act; a key with read may delete what a cfg.dump of its
// own made: who only compares a base with git leaves nothing here.
func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request, u *User) error {
	f, err := s.file(u, r.PathValue("name"))
	if err != nil {
		return err
	}
	c := noteCall(r)
	c.base, c.detail = f.Base, f.Name
	own := u.Can(ScopeRead) && s.ops.dumped(u.Name, f.Name)
	if !own && !u.Can(ScopeAct) {
		return errForbidden("у ключа %s нет права act: с правом read удалить можно только .cf "+
			"своей операции cfg.dump", u.Name)
	}
	if err := os.Remove(filepath.Join(s.cfg.Path(FilesDir), f.Name)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// sessions are the UI's: a random id in a cookie, the session in memory;
// a restart of the agent ends them all.
type sessions struct {
	mu   sync.Mutex
	byID map[string]*session
}

type session struct {
	user    string
	csrf    string
	expires time.Time
}

const (
	sessionCookie = "one_session"
	sessionTTL    = 12 * time.Hour
)

func newSessions() *sessions { return &sessions{byID: map[string]*session{}} }

func (ss *sessions) add(user string) (string, *session) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	now := time.Now()
	for id, s := range ss.byID {
		if now.After(s.expires) {
			delete(ss.byID, id)
		}
	}
	id := newToken()
	s := &session{user: user, csrf: newToken(), expires: now.Add(sessionTTL)}
	ss.byID[id] = s
	return id, s
}

func (ss *sessions) get(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s, ok := ss.byID[c.Value]
	if !ok || time.Now().After(s.expires) {
		return nil
	}
	return s
}

func (ss *sessions) drop(r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		ss.mu.Lock()
		delete(ss.byID, c.Value)
		ss.mu.Unlock()
	}
}

func (s *session) csrfOK(r *http.Request) bool {
	t := r.Header.Get("X-CSRF-Token")
	if t == "" {
		t = r.PostFormValue("csrf")
	}
	return t != "" && t == s.csrf
}

// login takes a key (form field key, or JSON {"key"}) and opens a UI
// session.
func (s *Server) login(w http.ResponseWriter, r *http.Request, _ *User) error {
	ip := remoteIP(r).String()
	if wait := s.limiter.blocked(ip); wait > 0 {
		return errRateLimited(wait)
	}
	key := r.PostFormValue("key")
	form := key != ""
	if !form {
		var in struct {
			Key string `json:"key"`
		}
		if err := decodeJSON(r, &in); err != nil {
			return err
		}
		key = in.Key
	}
	u, err := s.users.Find(strings.TrimSpace(key), time.Now())
	if err != nil {
		return err
	}
	if u == nil {
		s.limiter.fail(ip)
		if form {
			http.Redirect(w, r, "/login?bad=1", http.StatusSeeOther)
			return nil
		}
		return errUnauthenticated("ключ неверен, отозван или истек")
	}
	id, sess := s.sessions.add(u.Name)
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: id, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, Expires: sess.expires,
	})
	noteCall(r).detail = u.Name
	if form {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u.Name, "csrf": sess.csrf})
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, _ *User) error {
	s.sessions.drop(r)
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: true, SameSite: http.SameSiteStrictMode,
	})
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", "/login")
		return nil
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// limiter counts wrong keys an address: past 10 in a minute it waits a
// minute.
type limiter struct {
	mu    sync.Mutex
	fails map[string]*fails
}

type fails struct {
	n     int
	since time.Time
	until time.Time
}

const (
	failLimit  = 10
	failWindow = time.Minute
)

func newLimiter() *limiter { return &limiter{fails: map[string]*fails{}} }

func (l *limiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	f := l.fails[ip]
	if f == nil || now.Sub(f.since) > failWindow {
		f = &fails{since: now}
		l.fails[ip] = f
	}
	f.n++
	if f.n >= failLimit {
		f.until = now.Add(failWindow)
	}
}

// blocked is how many seconds the address must wait, 0 if none.
func (l *limiter) blocked(ip string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.fails[ip]
	if f == nil {
		return 0
	}
	if left := time.Until(f.until); left > 0 {
		return int(left.Seconds()) + 1
	}
	return 0
}

// metrics counts responses by status.
type metrics struct {
	mu       sync.Mutex
	byStatus map[int]int64
}

func newMetrics() *metrics { return &metrics{byStatus: map[int]int64{}} }

func (m *metrics) count(status int) {
	m.mu.Lock()
	m.byStatus[status]++
	m.mu.Unlock()
}

func (m *metrics) write(w io.Writer, open, running, bases int) {
	m.mu.Lock()
	codes := make([]int, 0, len(m.byStatus))
	for c := range m.byStatus {
		codes = append(codes, c)
	}
	slices.Sort(codes)
	_, _ = fmt.Fprintln(w, "# HELP one_agent_requests_total Ответы агента по коду HTTP.")
	_, _ = fmt.Fprintln(w, "# TYPE one_agent_requests_total counter")
	for _, c := range codes {
		_, _ = fmt.Fprintf(w, "one_agent_requests_total{code=\"%d\"} %d\n", c, m.byStatus[c])
	}
	m.mu.Unlock()
	for _, g := range []struct {
		name, help string
		v          int
	}{
		{"one_agent_bases", "Базы агента.", bases},
		{"one_agent_connections_open", "Открытые соединения COM.", open},
		{"one_agent_ops_running", "Идущие операции.", running},
	} {
		_, _ = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", g.name, g.help, g.name, g.name, g.v)
	}
}

// noteMCP tells the audit which tool an MCP request calls, and with what:
// the query an AI agent ran is what the journal is for.
func noteMCP(r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var msg struct {
		Method string `json:"method"`
		Params struct {
			Name      string `json:"name"`
			Arguments struct {
				Text string `json:"text"`
				Name string `json:"name"`
				Kind string `json:"kind"`
			} `json:"arguments"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &msg) != nil {
		return
	}
	c := noteCall(r)
	c.op = strings.TrimSpace(msg.Method + " " + msg.Params.Name)
	a := msg.Params.Arguments
	c.detail = firstLine(cmp.Or(a.Text, a.Name, a.Kind))
}

type userKey struct{}

func withUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, userKey{}, u)
}

// mcpServer is the MCP server of a request: /mcp/{base} is the data tools
// of mcpserver over that base; /mcp is the agent's own lists.
func (s *Server) mcpServer(r *http.Request) *mcp.Server {
	u, _ := r.Context().Value(userKey{}).(*User)
	if name := r.PathValue("base"); name != "" {
		s.mcpMu.Lock()
		defer s.mcpMu.Unlock()
		srv, ok := s.mcpBase[name]
		if !ok {
			srv = mcpserver.New(&base{p: s.pool, name: name}, mcpserver.Options{
				Name: "one agent " + name, Version: s.version, Limit: s.cfg.Limits.Rows, Logger: s.log,
			})
			s.mcpBase[name] = srv
		}
		return srv
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "one agent", Version: s.version}, nil)
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "bases", Description: "The bases of this agent: role, connection, the last .cf.",
		Annotations: ro,
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, *basesOut, error) {
		files, err := s.files()
		if err != nil {
			return nil, nil, err
		}
		return nil, &basesOut{Bases: s.visibleBases(u, files)}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name: "sessions",
		Description: "Sessions of the cluster in the agent's server bases: user, application, computer, " +
			"start, the session whose lock it waits for.",
		Annotations: ro,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in sessionsIn) (*mcp.CallToolResult, *sessionsOut, error) {
		ss, err := s.sessionsFor(ctx, u, in.Base, splitList(in.App), in.Blocking)
		if err != nil {
			return nil, nil, errors.New(asAPI(err).msg)
		}
		return nil, &sessionsOut{Sessions: ss}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name: "ops", Description: "Operations of this agent: dumps of configurations and so on.",
		Annotations: ro,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in opsIn) (*mcp.CallToolResult, *opsOut, error) {
		return nil, &opsOut{Ops: s.visibleOps(u, in.State, in.Base)}, nil
	})
	return srv
}

type basesOut struct {
	Bases []BaseInfo `json:"bases"`
}

type sessionsIn struct {
	Base     string `json:"base,omitempty" jsonschema:"the base as the agent names it; all its server bases when empty"`
	App      string `json:"app,omitempty" jsonschema:"1CV8C, Designer, COMConnection, BackgroundJob, ...; comma-separated"`
	Blocking bool   `json:"blocking,omitempty" jsonschema:"only the sessions that wait for a lock or hold one"`
}

type sessionsOut struct {
	Sessions []cluster.Session `json:"sessions"`
}

type opsIn struct {
	State string `json:"state,omitempty" jsonschema:"queued, running, done, failed, canceled"`
	Base  string `json:"base,omitempty"`
}

type opsOut struct {
	Ops []Op `json:"ops"`
}
