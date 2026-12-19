// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"crypto/sha256"
	"crypto/x509"
	"embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

//go:embed ui/pages.html ui/style.css ui/htmx.min.js
var uiFiles embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"join":    strings.Join,
	"fmtTime": fmtTime,
	"fmtSize": fmtSize,
	"cell":    cell,
	"opState": newOpState,
}).ParseFS(uiFiles, "ui/pages.html"))

func fmtTime(t time.Time) string {
	return t.Local().Format("02.01.2006 15:04:05")
}

func fmtSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f ГБ", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f МБ", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f КБ", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d Б", n)
}

// cell shows a value of a query: a reference by its text, the rest as
// JSON.
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case data.Ref:
		return x.Text
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// page is what every page template gets.
type page struct {
	Title, Page, Host, Addr string
	User                    *User
	CSRF                    string
	Curl                    string // curl's flags: the key and the pinned certificate
	Fingerprint             string
	Info                    Info
	CanRead, CanAct         bool
	CanCancel               bool // the operation of the page
	Rows                    int
	Bad                     bool
	Bases                   []BaseInfo
	Ops                     []Op
	Op                      Op
	Files                   []FileInfo
	Audit                   []Record
	Cluster                 *clusterView
}

// clusterView is the cluster page: a server base, its sessions and lock,
// the working processes.
type clusterView struct {
	Base      string
	Bases     []string // the server bases the key sees
	Sessions  []cluster.Session
	Processes []cluster.Process
	Lock      *cluster.Infobase
	Err       string
	LockErr   string
	CanManage bool // act on this base, and prod-act if it is prod
}

// opState is the state fragment of an operation's page.
type opState struct {
	Op        Op
	CanCancel bool
}

func newOpState(op Op, can bool) opState {
	return opState{Op: op, CanCancel: can}
}

// uiRoutes adds the pages. They take the session cookie; without one they
// send to the login page.
func (s *Server) uiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /static/{file}", s.static)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		p := s.page(r, nil, "Вход", "login")
		p.Bad = r.URL.Query().Get("bad") != ""
		s.render(w, "login", p)
	})
	for path, f := range map[string]func(http.ResponseWriter, *http.Request, *User, page){
		"GET /{$}":               s.uiOverview,
		"GET /ui/bases":          s.uiBases,
		"GET /ui/cluster":        s.uiCluster,
		"GET /ui/ops":            s.uiOps,
		"GET /ui/ops/list":       s.uiOpsList,
		"GET /ui/ops/{id}":       s.uiOp,
		"GET /ui/ops/{id}/log":   s.uiOpLog,
		"GET /ui/ops/{id}/state": s.uiOpState,
		"POST /ui/ops":           s.uiStartOp,
		"GET /ui/query":          s.uiQueryPage,
		"POST /ui/query":         s.uiQuery,
		"GET /ui/files":          s.uiFiles,
		"GET /ui/audit":          s.uiAudit,
	} {
		method, pattern, _ := strings.Cut(path, " ")
		mux.Handle(path, s.endpoint(route{
			method: method, path: pattern, scope: ScopeRead, summary: "UI",
			h: func(w http.ResponseWriter, r *http.Request, u *User) error {
				f(w, r, u, s.page(r, u, "", ""))
				return nil
			},
		}))
	}
}

// static serves the UI's own files.
func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	data, err := uiFiles.ReadFile("ui/" + name)
	if err != nil || name == "pages.html" {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "max-age=86400")
	_, _ = w.Write(data)
}

func (s *Server) page(r *http.Request, u *User, title, name string) page {
	host, _ := os.Hostname()
	p := page{
		Title: title, Page: name, Host: host, Addr: r.Host, User: u, Rows: s.cfg.Limits.Rows,
		Fingerprint: s.fingerprint(), Curl: s.curlFlags(),
	}
	if sess := s.sessions.get(r); sess != nil {
		p.CSRF = sess.csrf
	}
	if u != nil {
		p.Info = s.infoFor(u, host)
		p.CanRead, p.CanAct = u.Can(ScopeRead), u.Can(ScopeAct)
	}
	return p
}

var certOnce struct {
	sync.Once
	fingerprint, pin string
}

// fingerprint and pin are the certificate's SHA-256 and its public key's,
// read once: what trust compares and what curl pins.
func (s *Server) fingerprint() string {
	s.readCert()
	return certOnce.fingerprint
}

func (s *Server) curlFlags() string {
	s.readCert()
	return `-sk --pinnedpubkey "sha256//` + certOnce.pin + `" -H "Authorization: Bearer $ONE_KEY"`
}

func (s *Server) readCert() {
	certOnce.Do(func() {
		raw, err := os.ReadFile(s.cfg.Path(CertFile))
		if err != nil {
			return
		}
		block, _ := pem.Decode(raw)
		if block == nil {
			return
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return
		}
		sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
		certOnce.fingerprint = Fingerprint(block.Bytes)
		certOnce.pin = base64.StdEncoding.EncodeToString(sum[:])
	})
}

func (s *Server) render(w http.ResponseWriter, name string, p any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	if err := pages.ExecuteTemplate(w, name, p); err != nil {
		s.log.Error("ui", "template", name, "err", err)
	}
}

// uiError answers a fragment with the error in place of the result.
func (s *Server) uiError(w http.ResponseWriter, err error) {
	s.render(w, "op-started", map[string]any{"Err": asAPI(err).msg})
}

func (s *Server) uiOverview(w http.ResponseWriter, _ *http.Request, _ *User, p page) {
	p.Title, p.Page = "Обзор", "overview"
	s.render(w, "overview", p)
}

func (s *Server) uiBases(w http.ResponseWriter, _ *http.Request, u *User, p page) {
	p.Title, p.Page = "Базы", "bases"
	files, _ := s.files()
	for _, n := range s.cfg.Names() {
		if u.Sees(n) {
			p.Bases = append(p.Bases, s.baseInfo(s.cfg.Bases[n], files))
		}
	}
	s.render(w, "bases", p)
}

func (s *Server) uiCluster(w http.ResponseWriter, r *http.Request, u *User, p page) {
	p.Title, p.Page = "Кластер", "cluster"
	v := &clusterView{}
	p.Cluster = v
	for _, n := range s.cfg.Names() {
		if s.cfg.Bases[n].Ref != "" && u.Sees(n) {
			v.Bases = append(v.Bases, n)
		}
	}
	if len(v.Bases) == 0 {
		s.render(w, "cluster", p)
		return
	}
	v.Base = r.URL.Query().Get("base")
	if !slices.Contains(v.Bases, v.Base) {
		v.Base = v.Bases[0]
	}
	b := s.cfg.Bases[v.Base]
	v.CanManage = u.Can(ScopeAct) && (b.Role != config.RoleProd || u.Can(ScopeProdAct))
	ctx := r.Context()
	var err error
	if v.Sessions, err = s.sessionsFor(ctx, u, v.Base, nil, false); err != nil {
		v.Err = asAPI(err).msg
		s.render(w, "cluster", p)
		return
	}
	if v.Lock, err = s.lockState(ctx, u, v.Base); err != nil {
		v.LockErr = asAPI(err).msg
	}
	if c, err := s.rac(); err == nil {
		v.Processes, _ = c.Processes(ctx)
	}
	s.render(w, "cluster", p)
}

func (s *Server) visibleOps(u *User) []Op {
	var out []Op
	for _, op := range s.ops.snapshot("", "") {
		if u.Sees(op.Base) {
			out = append(out, op)
		}
	}
	return out
}

func (s *Server) uiOps(w http.ResponseWriter, _ *http.Request, _ *User, p page) {
	p.Title, p.Page = "Операции", "ops"
	s.render(w, "ops", p)
}

func (s *Server) uiOpsList(w http.ResponseWriter, _ *http.Request, u *User, p page) {
	p.Ops = s.visibleOps(u)
	s.render(w, "ops-list", p)
}

func (s *Server) uiOp(w http.ResponseWriter, r *http.Request, u *User, p page) {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p.Title, p.Page = op.Op+" "+op.Base, "ops"
	p.Op = s.ops.view(op)
	p.CanCancel = mayCancel(u, op)
	s.render(w, "op", p)
}

func (s *Server) uiOpLog(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	text, closed, _ := op.log.from(0)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if closed {
		w.WriteHeader(286) // the log is whole: htmx stops polling it
	}
	_, _ = w.Write([]byte(template.HTMLEscapeString(string(text))))
}

func (s *Server) uiOpState(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.render(w, "op-state", opState{Op: s.ops.view(op), CanCancel: mayCancel(u, op)})
}

func (s *Server) uiStartOp(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	req := OpRequest{Op: r.PostFormValue("op"), Base: r.PostFormValue("base"), Args: map[string]any{}}
	for k, v := range r.PostForm { // arg.message and the like: the operation's arguments
		if name, ok := strings.CutPrefix(k, "arg."); ok && len(v) > 0 && v[0] != "" {
			req.Args[name] = v[0]
		}
	}
	c := noteCall(r)
	c.base, c.op = req.Base, req.Op
	op, err := s.start(u, req)
	if err != nil {
		s.uiError(w, err)
		return
	}
	c.detail = op.ID + args(req.Args).note(req.Op)
	s.render(w, "op-started", map[string]any{"Op": s.ops.view(op)})
}

func (s *Server) uiQueryPage(w http.ResponseWriter, _ *http.Request, _ *User, p page) {
	p.Title, p.Page = "Запрос", "query"
	s.render(w, "query", p)
}

func (s *Server) uiQuery(w http.ResponseWriter, r *http.Request, u *User, p page) {
	name, text := r.PostFormValue("base"), r.PostFormValue("text")
	limit, _ := strconv.Atoi(r.PostFormValue("limit"))
	c := noteCall(r)
	c.base, c.detail = name, firstLine(text)
	body, _ := json.Marshal(data.QueryRequest{Text: text, Limit: limit})
	out := map[string]any{
		"Base": name, "Addr": p.Addr, "Curl": p.Curl, "Shell": shellQuote(text),
		"Body": shellQuote(string(body)),
	}
	b, err := s.base(u, name)
	if err == nil && strings.TrimSpace(text) == "" {
		err = errUsage("пустой запрос")
	}
	if err != nil {
		out["Err"] = asAPI(err).msg
		s.render(w, "query-result", out)
		return
	}
	start := time.Now()
	res, err := (&base{p: s.pool, name: b.Name}).Query(r.Context(), data.QueryRequest{Text: text, Limit: limit})
	if err != nil {
		out["Err"] = asAPI(err).msg
	} else {
		out["Res"], out["MS"] = res, time.Since(start).Milliseconds()
	}
	s.render(w, "query-result", out)
}

// shellQuote quotes for a POSIX shell: in single quotes, ' as '\”.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (s *Server) uiFiles(w http.ResponseWriter, _ *http.Request, u *User, p page) {
	p.Title, p.Page = "Файлы", "files"
	files, _ := s.files()
	for _, f := range files {
		if f.Base != "" && u.Sees(f.Base) {
			p.Files = append(p.Files, f)
		}
	}
	s.render(w, "files", p)
}

func (s *Server) uiAudit(w http.ResponseWriter, _ *http.Request, u *User, p page) {
	p.Title, p.Page = "Аудит", "audit"
	recs, err := s.audit.Read(AuditFilter{Limit: 200})
	if err != nil {
		s.uiError(w, err)
		return
	}
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Base == "" || u.Sees(recs[i].Base) {
			p.Audit = append(p.Audit, recs[i])
		}
	}
	s.render(w, "audit", p)
}
