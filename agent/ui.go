// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"crypto/sha256"
	"crypto/x509"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/one/data"
)

//go:embed ui/pages.html ui/style.css ui/app.js ui/htmx.min.js
var uiFiles embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"join":      strings.Join,
	"fmtTime":   fmtTime,
	"fmtSize":   fmtSize,
	"cell":      cell,
	"state":     stateWord,
	"role":      roleWord,
	"kinds":     data.KindsRu,
	"form":      newForm,
	"fields":    newFieldsView,
	"sign":      markSign,
	"markClass": markClass,
	"indent":    indent,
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
	Assets                  string // of what version the scripts and styles are
	User                    *User
	CSRF                    string
	Curl                    string // curl's flags: the key and the pinned certificate
	Fingerprint             string
	Info                    Info
	CanAct                  bool
	Rows                    int
	Bad                     bool
	Bases                   []baseView
	Base                    baseView // of its own page
	Ops                     []Op
	Op                      opView
	Files                   []FileInfo
	Keep                    string // how long files are kept, "" for good
	Audit                   []Record
	Cluster                 *clusterView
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
		"GET /ui/bases/{base}":   s.uiBase,
		"GET /ui/cluster":        s.uiCluster,
		"GET /ui/cluster/state":  s.uiClusterState,
		"GET /ui/ops":            s.uiOps,
		"GET /ui/ops/list":       s.uiOpsList,
		"GET /ui/ops/{id}":       s.uiOp,
		"GET /ui/ops/{id}/log":   s.uiOpLog,
		"GET /ui/ops/{id}/state": s.uiOpState,
		"GET /ui/ops/{id}/line":  s.uiOpLine,
		"POST /ui/ops":           s.uiStartOp,
		"GET /ui/query":          s.uiQueryPage,
		"POST /ui/query":         s.uiQuery,
		"GET /ui/metadata":       s.uiMetadata,
		"GET /ui/describe":       s.uiDescribe,
		"GET /ui/files":          s.uiFiles,
		"GET /ui/audit":          s.uiAudit,
	} {
		_, pattern, _ := strings.Cut(path, " ")
		mux.Handle(path, s.endpoint(route{
			path: pattern, scope: ScopeRead,
			h: func(w http.ResponseWriter, r *http.Request, u *User) error {
				f(w, r, u, s.page(r, u, "", ""))
				return nil
			},
		}))
	}
}

// assets names the scripts and styles by what is in them: a browser keeps
// them for a day, and a new one.exe must not meet the old ones there.
var assets = sync.OnceValue(func() string {
	h := sha256.New()
	for _, name := range []string{"style.css", "app.js"} {
		b, _ := uiFiles.ReadFile("ui/" + name)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:10]
})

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
	fp, pin := s.cert()
	p := page{
		Title: title, Page: name, Host: host, Addr: r.Host, User: u, Rows: s.cfg.Limits.Rows, Assets: assets(),
		Fingerprint: fp, Curl: `-sk --pinnedpubkey "sha256//` + pin + `" -H "Authorization: Bearer $ONE_KEY"`,
	}
	if sess := s.sessions.get(r); sess != nil {
		p.CSRF = sess.csrf
	}
	if u != nil {
		p.Info = s.infoFor(u, host)
		p.CanAct = u.Can(ScopeAct)
	}
	return p
}

// certPins are the certificate's SHA-256 and its public key's: what trust
// compares and what curl pins; "" when the file is not a certificate.
func certPins(certFile string) (fp, pin string) {
	der, err := certDER(certFile)
	if err != nil {
		return "", ""
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return "", ""
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return Fingerprint(der), base64.StdEncoding.EncodeToString(sum[:])
}

func (s *Server) render(w http.ResponseWriter, name string, p any) {
	s.renderAs(w, http.StatusOK, name, p)
}

// stopPolling is the status that has htmx swap an answer and poll no more.
const stopPolling = 286

func (s *Server) renderAs(w http.ResponseWriter, status int, name string, p any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := pages.ExecuteTemplate(w, name, p); err != nil {
		s.log.Error("ui", "template", name, "err", err)
	}
}

// uiError answers with the error in place of the result; the audit has it.
func (s *Server) uiError(w http.ResponseWriter, r *http.Request, err error) {
	e := asAPI(err)
	noteCall(r).err = e.msg
	s.renderAs(w, e.status, "error", e.msg)
}

// notFound is the page for an address that has nothing for this key.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request, p page, err error) {
	e := asAPI(err)
	noteCall(r).err = e.msg
	p.Title = e.msg
	s.renderAs(w, e.status, "not-found", p)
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
			p.Bases = append(p.Bases, s.baseView(u, n, files))
		}
	}
	s.render(w, "bases", p)
}

func (s *Server) uiBase(w http.ResponseWriter, r *http.Request, u *User, p page) {
	b, err := s.base(u, r.PathValue("base"))
	if err != nil {
		s.notFound(w, r, p, err)
		return
	}
	p.Title, p.Page = b.Name, "bases"
	files, _ := s.files()
	p.Base = s.baseView(u, b.Name, files)
	for _, f := range files {
		if f.Base == b.Name {
			p.Files = append(p.Files, f)
		}
	}
	s.render(w, "base", p)
}

func (s *Server) uiCluster(w http.ResponseWriter, r *http.Request, u *User, p page) {
	p.Title, p.Page = "Кластер", "cluster"
	p.Cluster = s.clusterFor(u, r.URL.Query().Get("base"))
	p.Cluster.read(r.Context(), s, u)
	s.render(w, "cluster", p)
}

// uiClusterState is the part of the cluster page an operation changes.
func (s *Server) uiClusterState(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	v := s.clusterFor(u, r.URL.Query().Get("base"))
	v.read(r.Context(), s, u)
	s.render(w, "cluster-state", v)
}

func (s *Server) uiOps(w http.ResponseWriter, _ *http.Request, _ *User, p page) {
	p.Title, p.Page = "Операции", "ops"
	s.render(w, "ops", p)
}

func (s *Server) uiOpsList(w http.ResponseWriter, r *http.Request, u *User, p page) {
	p.Ops = s.visibleOps(u, "", r.URL.Query().Get("base"))
	s.render(w, "ops-list", p)
}

// opView is the operation a page asks for; there is none for a key that
// does not see its base.
func (s *Server) opView(r *http.Request, u *User) (opView, error) {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		return opView{}, err
	}
	noteCall(r).base = op.Base
	return newOpView(s.ops.view(op), mayCancel(u, op)), nil
}

func (s *Server) uiOp(w http.ResponseWriter, r *http.Request, u *User, p page) {
	v, err := s.opView(r, u)
	if err != nil {
		s.notFound(w, r, p, err)
		return
	}
	p.Title, p.Page, p.Op = v.Op.Op+" "+v.Base, "ops", v
	s.render(w, "op", p)
}

func (s *Server) uiOpLog(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	op, err := s.opFor(u, r.PathValue("id"))
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	text, closed, _ := op.log.from(0)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if closed {
		w.WriteHeader(stopPolling)
	}
	template.HTMLEscape(w, text)
}

// uiOpState is the state of an operation on its page, uiOpLine the line of
// it beside the form that started it: both polled until it ends.
func (s *Server) uiOpState(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	s.pollOp(w, r, u, "op-state")
}

func (s *Server) uiOpLine(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	s.pollOp(w, r, u, "op-line")
}

func (s *Server) pollOp(w http.ResponseWriter, r *http.Request, u *User, name string) {
	v, err := s.opView(r, u)
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	status := http.StatusOK
	if !v.Under() {
		status = stopPolling
		w.Header().Set("HX-Trigger", "op-ended") // the tables it may have changed read themselves again
	}
	s.renderAs(w, status, name, v)
}

// uiStartOp starts the operation of a form and goes to its page; a form
// with stay has its line instead.
func (s *Server) uiStartOp(w http.ResponseWriter, r *http.Request, u *User, _ page) {
	req := OpRequest{
		Op: r.PostFormValue("op"), Base: r.PostFormValue("base"), Args: map[string]any{},
		Preview: r.PostFormValue("preview") != "",
	}
	for k, v := range r.PostForm { // arg.message and the like: the operation's arguments
		if name, ok := strings.CutPrefix(k, "arg."); ok && len(v) > 0 && v[0] != "" {
			req.Args[name] = v[0]
		}
	}
	c := noteCall(r)
	c.base, c.op = req.Base, req.Op
	op, err := s.start(u, req)
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	c.detail = op.ID + args(req.Args).note(req.Op)
	if r.PostFormValue("stay") == "" {
		w.Header().Set("HX-Redirect", "/ui/ops/"+op.ID)
		return
	}
	s.render(w, "op-started", newOpView(s.ops.view(op), false))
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
	start := time.Now()
	if err == nil {
		out["Res"], err = (&base{p: s.pool, name: b.Name}).Query(r.Context(), data.QueryRequest{Text: text, Limit: limit})
	}
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	out["MS"] = time.Since(start).Milliseconds()
	s.render(w, "query-result", out)
}

// uiMetadata lists the objects of a kind, uiDescribe the attributes of one.
func (s *Server) uiMetadata(w http.ResponseWriter, r *http.Request, u *User, p page) {
	q := r.URL.Query()
	c := noteCall(r)
	c.base, c.detail = q.Get("base"), q.Get("kind")
	b, err := s.base(u, c.base)
	var items []data.MetaItem
	if err == nil {
		items, err = (&base{p: s.pool, name: b.Name}).Metadata(r.Context(), c.detail, q.Get("contains"))
	}
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	s.render(w, "metadata", map[string]any{"Base": c.base, "Kind": c.detail, "Items": items, "Page": p})
}

func (s *Server) uiDescribe(w http.ResponseWriter, r *http.Request, u *User, p page) {
	q := r.URL.Query()
	c := noteCall(r)
	c.base, c.detail = q.Get("base"), q.Get("name")
	b, err := s.base(u, c.base)
	var o *data.MetaObject
	if err == nil {
		o, err = (&base{p: s.pool, name: b.Name}).Describe(r.Context(), c.detail)
	}
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	s.render(w, "describe", map[string]any{"Base": c.base, "Object": o, "Page": p})
}

// shellQuote quotes for a POSIX shell: in single quotes, a quote inside
// closes them, is escaped by a backslash and opens them again.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (s *Server) uiFiles(w http.ResponseWriter, _ *http.Request, u *User, p page) {
	p.Title, p.Page = "Файлы", "files"
	files, _ := s.files()
	p.Files = visibleFiles(u, files)
	if k := s.cfg.Limits.KeepFiles; k > 0 {
		p.Keep = k.String()
	}
	s.render(w, "files", p)
}

func (s *Server) uiAudit(w http.ResponseWriter, r *http.Request, u *User, p page) {
	p.Title, p.Page = "Аудит", "audit"
	recs, err := s.audit.Read(AuditFilter{Limit: 200})
	if err != nil {
		s.uiError(w, r, err)
		return
	}
	for _, rec := range slices.Backward(recs) {
		if rec.Base == "" || u.Sees(rec.Base) {
			p.Audit = append(p.Audit, rec)
		}
	}
	s.render(w, "audit", p)
}
