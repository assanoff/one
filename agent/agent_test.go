// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

// testAgent is an agent's folder with two bases, one of them prod, and
// three users; no base is ever opened.
type testAgent struct {
	s    *Server
	h    http.Handler
	keys map[string]string
}

const testConfig = `listen: 127.0.0.1:0
allow-from: [192.0.2.0/24, "127.0.0.1"]
bases:
  shop-prod:
    ref: shop
    role: prod
    admin: {user: Админ, password: file:secrets/admin.txt}
  shop-one:
    file: C:\nowhere\shop-one
    role: dev
`

func newTestAgent(t *testing.T) *testAgent {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, "test", nil)
	ta := &testAgent{s: s, h: s.Handler(), keys: map[string]string{}}
	for _, u := range []struct {
		name          string
		scopes, bases []string
	}{
		{"reader", []string{ScopeRead}, []string{"*-one"}},
		{"admin", []string{ScopeRead, ScopeAct}, []string{"*"}},
		{"prom", []string{ScopeMetrics}, nil},
	} {
		key, err := s.users.Add(t.Context(), u.name, u.scopes, u.bases, nil)
		if err != nil {
			t.Fatal(err)
		}
		ta.keys[u.name] = key
	}
	return ta
}

// do sends a request as user ("" for no key) and decodes a JSON error's code.
func (ta *testAgent) do(t *testing.T, user, method, target, body string) (int, string, *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+ta.keys[user])
	}
	w := httptest.NewRecorder()
	ta.h.ServeHTTP(w, req)
	var e ErrorBody
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return w.Code, e.Error.Code, w
}

func TestLoadConfig(t *testing.T) {
	ta := newTestAgent(t)
	cfg := ta.s.cfg
	// A password of the agent's secrets\ as Notepad on a server saves it.
	if err := os.MkdirAll(cfg.Path("secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.Path("secrets/ro.txt"), []byte("\xEF\xBB\xBFПароль1\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pw, err := cfg.Secret("file:secrets/ro.txt"); err != nil || pw != "Пароль1" {
		t.Errorf("a password file with a BOM = %q, %v", pw, err)
	}
	if got := strings.Join(cfg.Names(), ","); got != "shop-one,shop-prod" {
		t.Errorf("Names = %s", got)
	}
	prod, dev := cfg.Bases["shop-prod"], cfg.Bases["shop-one"]
	if prod.Server != "localhost" || prod.Data.Name() != "ro" {
		t.Errorf("prod defaults: server %q, data user %q", prod.Server, prod.Data.Name())
	}
	if dev.Data.User != nil {
		t.Errorf("a file base got data user %q: it may have no users", dev.Data.Name())
	}
	if l := cfg.Limits; l.Rows != 1000 || l.Timeout != time.Minute || l.IdleClose != 5*time.Minute {
		t.Errorf("limits = %+v", l)
	}
	if cfg.Cluster.Agent != "localhost:1540" {
		t.Errorf("cluster.agent = %q", cfg.Cluster.Agent)
	}
	for _, tc := range []struct{ yaml, want string }{
		{"listen: :1\n", "allow-from"},
		{"allow-from: [10.0.0.0/8]\nbases: {x: {ref: a, file: b}}\n", "file и ref"},
		{"allow-from: [10.0.0.0/8]\nbases: {x: {role: dev}}\n", "нужен ref"},
		{"allow-from: [10.0.0.0/8]\nbases: {x: {ref: a, data: {password: secret}}}\n", "только ссылкой"},
		{"allow-from: [10.0.0.0/8]\nlimits: {connections: 2}\n", "connections"},
		{"allow-from: [nonsense]\n", "allow-from"},
		{"allow-from: [10.0.0.0/8]\nbogus: 1\n", "bogus"},
		{"allow-from: [10.0.0.0/8]\ncluster: {ras: \"localhost:1545\"}\n", "cluster.ras больше нет"},
		{"allow-from: [10.0.0.0/8]\ncluster: {name: a, rac: rac.exe}\n", "cluster.rac больше нет"},
		{"allow-from: [10.0.0.0/8]\ncluster: {bogus: 1}\n", "bogus"},
		{"allow-from: [10.0.0.0/8]\ncluster: {agent: srv}\n", "host:port"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("LoadConfig(%q) = %v, want an error about %s", tc.yaml, err, tc.want)
		}
	}
	if _, err := LoadConfig(t.TempDir()); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("LoadConfig of an empty folder = %v, want NotFound", err)
	}
}

// TestNoUser: user: "" is a base without users, a user left out is ro's, and
// the admin's stands before the data's even when empty.
func TestNoUser(t *testing.T) {
	for _, tc := range []struct{ yaml, data, admin string }{
		{`{ref: shop}`, `Srvr="localhost";Ref="shop";Usr="ro";`, "ro"},
		{`{ref: shop, data: {user: }}`, `Srvr="localhost";Ref="shop";Usr="ro";`, "ro"},
		{`{ref: shop, data: {user: ""}}`, `Srvr="localhost";Ref="shop";`, ""},
		{`{ref: shop, admin: {user: ""}}`, `Srvr="localhost";Ref="shop";Usr="ro";`, ""},
		{`{ref: shop, data: {user: ""}, admin: {user: Админ}}`, `Srvr="localhost";Ref="shop";`, "Админ"},
		{`{file: shop}`, `File="shop";`, ""},
	} {
		dir := t.TempDir()
		text := "allow-from: [127.0.0.1]\nbases:\n  shop: " + tc.yaml + "\n"
		if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		b := cfg.Bases["shop"]
		cs, err := cfg.connection(b)
		a, aerr := New(cfg, "test", nil).account(b)
		if cs != tc.data || a.User != tc.admin || err != nil || aerr != nil {
			t.Errorf("%s: data %s, admin %q, %v, %v", tc.yaml, cs, a.User, err, aerr)
		}
	}
}

func TestUsers(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), UsersFile)
	us := OpenUsers(file)
	key, err := us.Add(ctx, "bob", []string{ScopeRead}, []string{"*"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, keyPrefix) {
		t.Errorf("key %q lacks the prefix", key)
	}
	raw, _ := os.ReadFile(file)
	if strings.Contains(string(raw), key) {
		t.Error("users.yaml holds the key itself")
	}
	now := time.Now()
	if u, _ := us.Find(key, now); u == nil || u.Name != "bob" {
		t.Fatalf("Find(key) = %v", u)
	}
	if u, _ := us.Find(key+"x", now); u != nil {
		t.Error("a wrong key found a user")
	}
	if _, err := us.Add(ctx, "bob", []string{ScopeRead}, []string{"*"}, nil); !errors.Is(err, config.ErrRefused) {
		t.Errorf("second add = %v, want Refused", err)
	}
	for _, bad := range []struct {
		name          string
		scopes, bases []string
	}{
		{"Bob", []string{ScopeRead}, []string{"*"}},
		{"x", []string{"write"}, []string{"*"}},
		{"x", []string{ScopeRead}, nil},
		{"x", nil, []string{"*"}},
		{"x", []string{ScopeRead}, []string{"["}},
	} {
		_, err := us.Add(ctx, bad.name, bad.scopes, bad.bases, nil)
		if _, ok := errors.AsType[*InputError](err); !ok {
			t.Errorf("Add(%v) = %v, want InputError", bad, err)
		}
	}
	if err := us.Revoke(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if u, _ := us.Find(key, now); u != nil {
		t.Error("a revoked key still works")
	}
	key2, err := us.Rotate(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := us.Find(key2, now); u == nil {
		t.Error("the rotated key does not work")
	}
	if err := us.Revoke(ctx, "nobody"); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("Revoke(nobody) = %v, want NotFound", err)
	}
	soon := now.Add(time.Hour)
	key3, err := us.Add(ctx, "temp", []string{ScopeRead}, []string{"*"}, &soon)
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := us.Find(key3, now.Add(2*time.Hour)); u != nil {
		t.Error("an expired key still works")
	}
}

func TestSees(t *testing.T) {
	u := &User{Bases: []string{"*-prod", "dev"}}
	for base, want := range map[string]bool{"shop-prod": true, "dev": true, "shop": false, "dev2": false} {
		if got := u.Sees(base); got != want {
			t.Errorf("Sees(%s) = %v", base, got)
		}
	}
}

func TestAudit(t *testing.T) {
	a := OpenAudit(filepath.Join(t.TempDir(), AuditFile))
	t0 := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	for i, u := range []string{"a", "b", "a", "a"} {
		if err := a.Add(Record{Time: t0.Add(time.Duration(i) * time.Minute), User: u, Base: "x", Status: 200}); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := a.Read(AuditFilter{User: "a", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || !recs[1].Time.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("Read(user a, last 2) = %+v", recs)
	}
	recs, _ = a.Read(AuditFilter{Since: t0.Add(90 * time.Second)})
	if len(recs) != 2 {
		t.Errorf("Read(since) = %d records, want 2", len(recs))
	}
	seen, _ := a.LastSeen()
	if !seen["b"].Equal(t0.Add(time.Minute)) {
		t.Errorf("LastSeen = %v", seen)
	}
}

func TestAuth(t *testing.T) {
	ta := newTestAgent(t)
	for _, tc := range []struct {
		user, method, target string
		status               int
		code                 string
	}{
		{"", "GET", "/healthz", 200, ""},
		{"", "GET", "/v1/info", 401, "UNAUTHENTICATED"},
		{"reader", "GET", "/v1/info", 200, ""},
		{"prom", "GET", "/v1/bases", 403, "FORBIDDEN"},
		{"prom", "GET", "/metrics", 200, ""},
		{"reader", "GET", "/metrics", 403, "FORBIDDEN"},
		{"reader", "GET", "/v1/bases/shop-one", 200, ""},
		{"reader", "GET", "/v1/bases/shop-prod", 403, "FORBIDDEN"},
		{"reader", "GET", "/v1/bases/nope", 404, "NOT_FOUND"},
		{"reader", "GET", "/v1/data/shop-prod/info", 403, "FORBIDDEN"},
		{"reader", "GET", "/v1/data/shop-one/metadata", 400, "USAGE"},
		{"reader", "GET", "/v1/cluster/sessions", 200, ""}, // no server base of its own: the cluster is not asked
		{"reader", "POST", "/mcp/shop-prod", 403, "FORBIDDEN"},
		{"reader", "GET", "/v1/audit?since=yesterday", 400, "USAGE"},
		{"reader", "GET", "/v1/openapi.json", 200, ""},
	} {
		status, code, w := ta.do(t, tc.user, tc.method, tc.target, "")
		if status != tc.status || code != tc.code {
			t.Errorf("%s %s %s = %d %s, want %d %s: %s", tc.user, tc.method, tc.target,
				status, code, tc.status, tc.code, w.Body)
		}
	}
	// Bases the key may not see are not listed.
	_, _, w := ta.do(t, "reader", "GET", "/v1/bases", "")
	var bases []BaseInfo
	if err := json.Unmarshal(w.Body.Bytes(), &bases); err != nil || len(bases) != 1 || bases[0].Name != "shop-one" {
		t.Errorf("reader's bases = %s", w.Body)
	}
}

func TestAllowFrom(t *testing.T) {
	ta := newTestAgent(t)
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	w := httptest.NewRecorder()
	ta.h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("a request from outside allow-from = %d", w.Code)
	}
}

func TestRateLimit(t *testing.T) {
	ta := newTestAgent(t)
	ta.keys["bad"] = keyPrefix + "wrong"
	for range failLimit {
		ta.do(t, "bad", "GET", "/v1/info", "")
	}
	status, code, w := ta.do(t, "reader", "GET", "/v1/info", "")
	if status != http.StatusTooManyRequests || code != "RATE_LIMITED" || w.Header().Get("Retry-After") == "" {
		t.Errorf("after %d wrong keys = %d %s, Retry-After %q", failLimit, status, code, w.Header().Get("Retry-After"))
	}
}

func TestOps(t *testing.T) {
	ta := newTestAgent(t)
	for _, tc := range []struct {
		user, body string
		status     int
		code       string
	}{
		{"reader", `{"op": "nope", "base": "shop-one"}`, 400, "USAGE"},
		{"reader", `{"op": "cfg.dump", "base": "shop-one", "bogus": 1}`, 400, "USAGE"},
		{"reader", `{"op": "cfg.dump", "base": "shop-prod"}`, 403, "FORBIDDEN"},
		{"reader", `{"op": "base.dump", "base": "shop-one"}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "data.exec", "base": "shop-one"}`, 400, "USAGE"},
		{"admin", `{"op": "data.call", "base": "shop-one", "args": {"args": "[1"}}`, 400, "USAGE"},
		{"reader", `{"op": "data.exec", "base": "shop-one", "args": {"code": "x"}}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "base.dump", "base": "shop-prod"}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "data.exec", "base": "shop-prod"}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "data.call", "base": "shop-prod", "args": {"function": "М.Ф"}}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "cfg.dump", "base": "nope"}`, 404, "NOT_FOUND"},
	} {
		status, code, w := ta.do(t, tc.user, "POST", "/v1/ops", tc.body)
		if status != tc.status || code != tc.code {
			t.Errorf("%s %s = %d %s, want %d %s: %s", tc.user, tc.body, status, code, tc.status, tc.code, w.Body)
		}
	}
	if status, code, _ := ta.do(t, "reader", "GET", "/v1/ops/op_nope", ""); status != 404 || code != "NOT_FOUND" {
		t.Errorf("a missing op = %d %s", status, code)
	}
}

func TestOneOpABase(t *testing.T) {
	o := &ops{}
	if err := o.add(&Op{ID: "1", Base: "x", State: StateRunning}); err != nil {
		t.Fatal(err)
	}
	if err := o.add(&Op{ID: "2", Base: "x", State: StateQueued}); !errors.Is(err, config.ErrRefused) {
		t.Errorf("a second op on a base = %v, want Refused", err)
	}
	if err := o.add(&Op{ID: "3", Base: "y", State: StateQueued}); err != nil {
		t.Errorf("an op on another base = %v", err)
	}
	if got := o.snapshot("", "y"); len(got) != 1 || got[0].ID != "3" {
		t.Errorf("snapshot(base y) = %+v", got)
	}
}

func TestOpLog(t *testing.T) {
	l := newOpLog()
	_, _ = fmt.Fprint(l, "one\n")
	chunk, closed, grow := l.from(0)
	if string(chunk) != "one\n" || closed {
		t.Fatalf("from(0) = %q, %v", chunk, closed)
	}
	go func() { _, _ = fmt.Fprint(l, "two\n"); l.close() }()
	<-grow
	for {
		chunk, closed, grow = l.from(4)
		if closed {
			break
		}
		<-grow
	}
	if string(chunk) != "two\n" {
		t.Errorf("from(4) = %q", chunk)
	}
}

func TestFiles(t *testing.T) {
	ta := newTestAgent(t)
	dir := ta.s.cfg.Path(FilesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"shop-one-20261219-040002.cf", "shop-prod-20261219-040002.cf", ".shop-one-x.cf.part"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, _, w := ta.do(t, "reader", "GET", "/v1/files", "")
	var files []FileInfo
	if err := json.Unmarshal(w.Body.Bytes(), &files); err != nil || len(files) != 1 || files[0].Base != "shop-one" {
		t.Errorf("reader's files = %s", w.Body)
	}
	req := httptest.NewRequest("GET", "/v1/files/shop-one-20261219-040002.cf", nil)
	req.Header.Set("Authorization", "Bearer "+ta.keys["reader"])
	req.Header.Set("Range", "bytes=2-4")
	rw := httptest.NewRecorder()
	ta.h.ServeHTTP(rw, req)
	if rw.Code != http.StatusPartialContent || rw.Body.String() != "234" {
		t.Errorf("range = %d %q", rw.Code, rw.Body)
	}
	const own, admins, pushed = "shop-one-1-db.cf", "shop-one-2-db.cf", "shop-one-3-after-push.cf"
	for f, op := range map[string]*Op{
		own:    {Op: "cfg.dump", User: "reader", Base: "shop-one"},
		admins: {Op: "cfg.dump", User: "admin", Base: "shop-one"},
		pushed: {Op: "push", User: "reader", Base: "shop-one"}, // made while the key had act
	} {
		op.Files = []string{f}
		ta.s.ops.list = append(ta.s.ops.list, op)
		ta.upload(t, f, "cf")
	}
	for _, tc := range []struct {
		user, method, name string
		status             int
	}{
		{"reader", "DELETE", own, 204},
		{"reader", "DELETE", own, 404},
		{"reader", "DELETE", admins, 403},
		{"reader", "DELETE", pushed, 403},
		{"prom", "DELETE", admins, 404}, // not on a base of its key
		{"reader", "GET", "shop-prod-20261219-040002.cf", 404},
		{"reader", "GET", ".shop-one-x.cf.part", 400},
		{"reader", "GET", url.PathEscape(`..\agent.yaml`), 400},
		{"reader", "DELETE", "shop-one-20261219-040002.cf", 403},
		{"admin", "DELETE", "shop-one-20261219-040002.cf", 204},
		{"admin", "GET", "shop-one-20261219-040002.cf", 404},
	} {
		if status, _, w := ta.do(t, tc.user, tc.method, "/v1/files/"+tc.name, ""); status != tc.status {
			t.Errorf("%s %s %s = %d, want %d: %s", tc.user, tc.method, tc.name, status, tc.status, w.Body)
		}
	}
}

func TestUISession(t *testing.T) {
	ta := newTestAgent(t)
	page := httptest.NewRecorder()
	ta.h.ServeHTTP(page, httptest.NewRequest("GET", "/", nil))
	if page.Code != http.StatusSeeOther || page.Header().Get("Location") != "/login" {
		t.Errorf("/ without a session = %d %s", page.Code, page.Header().Get("Location"))
	}
	status, _, w := ta.do(t, "", "POST", "/v1/login", fmt.Sprintf(`{"key": %q}`, ta.keys["admin"]))
	if status != http.StatusOK {
		t.Fatalf("login = %d %s", status, w.Body)
	}
	var in struct{ CSRF string }
	_ = json.Unmarshal(w.Body.Bytes(), &in)
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie = %+v", cookie)
	}
	send := func(method, target, csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(`{"op": "data.exec", "base": "shop-one"}`))
		req.AddCookie(cookie)
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		ta.h.ServeHTTP(w, req)
		return w
	}
	for _, p := range []string{"/", "/ui/bases", "/ui/cluster", "/ui/ops", "/ui/query", "/ui/files", "/ui/audit"} {
		if w := send("GET", p, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") {
			t.Errorf("GET %s = %d", p, w.Code)
		}
	}
	if w := send("GET", "/ui/cluster", ""); !strings.Contains(w.Body.String(), "one cluster lock -b shop-prod --allow-prod ") {
		t.Errorf("the commands for a prod base lack --allow-prod:\n%s", w.Body)
	}
	if w := send("GET", "/ui/ops/list", ""); w.Code != http.StatusOK {
		t.Errorf("GET /ui/ops/list = %d", w.Code)
	}
	if w := send("POST", "/v1/ops", ""); w.Code != http.StatusForbidden {
		t.Errorf("POST without the CSRF token = %d", w.Code)
	}
	if w := send("POST", "/v1/ops", in.CSRF); w.Code != http.StatusBadRequest { // past the CSRF check: no code
		t.Errorf("POST with the CSRF token = %d: %s", w.Code, w.Body)
	}
	if w := send("GET", "/static/htmx.min.js", ""); w.Code != http.StatusOK {
		t.Errorf("htmx = %d", w.Code)
	}
}

func TestPinnedTLS(t *testing.T) {
	nothing := func(http.ResponseWriter, *http.Request) {}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(nothing))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the wrong pin's handshake fails on purpose
	srv.StartTLS()
	defer srv.Close()
	fp := Fingerprint(srv.Certificate().Raw)
	get := func(pin string) error {
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: PinnedTLS(pin)}}
		resp, err := c.Get(srv.URL)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get("sha256:" + strings.ToLower(strings.ReplaceAll(fp, ":", ""))); err != nil {
		t.Errorf("the right pin: %v", err)
	}
	if err := get("AA:BB"); err == nil {
		t.Error("a wrong pin connected")
	}
}

func TestMakeCert(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{Dir: dir, Secrets: OpenSecrets(dir)}
	fp, err := cfg.Secrets.Renew(t.Context(), "", false, []string{"192.0.2.10", "srv1"})
	if err != nil {
		t.Fatal(err)
	}
	cert, key := cfg.Path(CertFile), cfg.Path(SecretsFile)
	got, err := CertFingerprint(cert)
	if err != nil || !SameFingerprint(got, fp) {
		t.Errorf("CertFingerprint = %s, %v; MakeCert said %s", got, err, fp)
	}
	if ufp, pin := certPins(cert); ufp != got || len(pin) != 44 {
		t.Errorf("the UI shows %s, pin %q; the certificate is %s", ufp, pin, got)
	}
	if ufp, pin := certPins(key); ufp != "" || pin != "" {
		t.Errorf("a key is no certificate: %s %s", ufp, pin)
	}
	pair, err := cfg.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	if hosts := CertHosts(cert); !slices.Equal(hosts, []string{"srv1", "192.0.2.10"}) {
		t.Errorf("CertHosts = %v", hosts)
	}
	// The folder has moved here from another machine.
	name, _ := os.Hostname()
	der := *pair.Leaf
	der.RawSubject, der.Subject.CommonName = nil, certOf+"old"
	der.DNSNames = []string{"old", "localhost", name}
	raw, err := x509.CreateCertificate(rand.Reader, &der, &der, pair.Leaf.PublicKey, pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(moved, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if hosts := CertHosts(moved); !slices.Equal(hosts, []string{name, "192.0.2.10"}) {
		t.Errorf("CertHosts of a moved folder = %v", hosts)
	}
	if pair.Leaf == nil || !strings.Contains(strings.Join(pair.Leaf.DNSNames, " "), "srv1") || len(pair.Leaf.IPAddresses) < 2 {
		t.Errorf("names = %v %v", pair.Leaf.DNSNames, pair.Leaf.IPAddresses)
	}
}

func TestPoolLimits(t *testing.T) {
	ta := newTestAgent(t)
	p := ta.s.pool
	p.cfg.Limits.QueueWait, p.cfg.Limits.Timeout = 50*time.Millisecond, 100*time.Millisecond
	defer p.close() //nolint:errcheck // nothing was opened
	slow := func(_ context.Context, _ *data.Conn) (int, error) {
		time.Sleep(300 * time.Millisecond) // COM does not stop: neither does this
		return 1, nil
	}
	started := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		close(started)
		_, err := onBase(t.Context(), p, "shop-one", slow)
		errc <- err
	}()
	<-started
	time.Sleep(10 * time.Millisecond)
	if _, err := onBase(t.Context(), p, "shop-one", slow); !errors.Is(err, errBusy) {
		t.Errorf("a call behind a running one = %v, want errBusy", err)
	}
	if st := p.state("shop-one"); !st.Busy || st.Calls != 1 {
		t.Errorf("state = %+v", st)
	}
	if err := <-errc; !errors.Is(err, errTimeout) {
		t.Errorf("a slow call = %v, want errTimeout", err)
	}
	if status := asAPI(errBusy).status; status != http.StatusServiceUnavailable {
		t.Errorf("errBusy is HTTP %d", status)
	}
}

// TestLogNow: ?follow=false gives what the log has and does not wait for the
// end of the operation; without it the log goes on.
func TestLogNow(t *testing.T) {
	ta := newTestAgent(t)
	srv := httptest.NewTLSServer(ta.h)
	defer srv.Close()
	cl := NewClient("t", srv.URL, Fingerprint(srv.Certificate().Raw), ta.keys["admin"])
	op := &Op{ID: "op_1", Op: "push", Base: "shop-one", State: StateRunning, log: newOpLog()}
	if err := ta.s.ops.add(op); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"", "шаг 1\n", "шаг 1\nшаг 2\n"} {
		log, whole, err := cl.Log(t.Context(), "op_1")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(log)
		if err = errors.Join(err, log.Close()); err != nil || string(got) != want || !whole {
			t.Errorf("Log = %q, %v, %v, want %q", got, whole, err, want)
		}
		_, _ = fmt.Fprintf(op.log, "шаг %d\n", strings.Count(want, "\n")+1)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := cl.Follow(ctx, "op_1", io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Follow of an operation under way = %v", err)
	}
	if _, _, err := cl.Log(t.Context(), "op_2"); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("the log of no operation = %v", err)
	}
	for state, want := range map[string]int{"": 1, StateRunning: 1, StateDone: 0} {
		if got, err := cl.Ops(t.Context(), state, "shop-one"); err != nil || len(got) != want {
			t.Errorf("Ops(%q) = %+v, %v", state, got, err)
		}
	}
}

func TestClient(t *testing.T) {
	ta := newTestAgent(t)
	srv := httptest.NewUnstartedServer(ta.h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	fp := Fingerprint(srv.Certificate().Raw)
	ctx := t.Context()
	cl := NewClient("t", srv.URL, fp, ta.keys["reader"])
	info, err := cl.Info(ctx)
	if err != nil || info.Me == nil || info.Me.Name != "reader" || len(info.Bases) != 1 {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	if _, err := cl.Base("shop-prod").Query(ctx, data.QueryRequest{Text: "ВЫБРАТЬ 1"}); !errors.Is(err, config.ErrRefused) {
		t.Errorf("a base the key may not see = %v, want Refused", err)
	}
	if _, err := cl.Base("nope").Info(ctx); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("a missing base = %v, want NotFound", err)
	}
	if _, err := cl.Base("shop-one").Write(ctx, data.WriteRequest{}); !errors.Is(err, config.ErrRefused) {
		t.Errorf("Write = %v, want Refused", err)
	}
	if _, err := NewClient("t", srv.URL, "AA:BB", ta.keys["reader"]).Info(ctx); err == nil {
		t.Error("a client with a wrong fingerprint connected")
	}
	if _, err := NewClient("t", srv.URL, fp, keyPrefix+"wrong").Info(ctx); !errors.Is(err, config.ErrRefused) {
		t.Errorf("a wrong key = %v, want Refused", err)
	}

	// A finished operation: its log, its state, its file.
	l := newOpLog()
	_, _ = fmt.Fprint(l, "Сохранение конфигурации успешно завершено\n")
	l.close()
	name := "shop-one-20261219-040002.cf"
	op := &Op{
		ID: "op_T", Op: "cfg.dump", Base: "shop-one", State: StateDone,
		Files: []string{name}, log: l, cancel: func() {},
	}
	if err := ta.s.ops.add(op); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ta.s.cfg.Path(FilesDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ta.s.cfg.Path(FilesDir), name), []byte("cf"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	got, err := cl.Follow(ctx, "op_T", &out)
	if err != nil || got.State != StateDone || !strings.Contains(out.String(), "успешно") {
		t.Errorf("Follow = %+v, %v, log %q", got, err, out.String())
	}
	dst := filepath.Join(t.TempDir(), "x", "shop.cf")
	if err := cl.Download(ctx, name, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "cf" {
		t.Errorf("downloaded %q", b)
	}
	if err := cl.Download(ctx, "shop-one-none.cf", dst+"2"); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("a missing file = %v, want NotFound", err)
	}
}

func TestAsRef(t *testing.T) {
	ref := map[string]any{"type": "CatalogRef.X", "id": "1", "text": "один"}
	if got, ok := asRef(ref).(data.Ref); !ok || got.Text != "один" {
		t.Errorf("asRef(ref) = %#v", asRef(ref))
	}
	other := map[string]any{"type": "x", "id": "1"}
	if _, ok := asRef(other).(data.Ref); ok {
		t.Error("a map of two keys became a reference")
	}
}

func TestRunStops(t *testing.T) {
	ta := newTestAgent(t)
	cfg := ta.s.cfg
	if _, err := cfg.Secrets.Renew(t.Context(), "", false, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() { errc <- ta.s.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := ReadState(cfg); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Errorf("Run after cancel = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the agent did not stop")
	}
	if _, err := os.Stat(cfg.Path(StateFile)); !os.IsNotExist(err) {
		t.Errorf("state.json stayed after the stop: %v", err)
	}
}

func TestCancelRights(t *testing.T) {
	ta := newTestAgent(t)
	key, err := ta.s.users.Add(t.Context(), "reader2", []string{ScopeRead}, []string{"*-one"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ta.keys["reader2"] = key
	canceled := map[string]bool{}
	for _, id := range []string{"op_A", "op_B", "op_C"} {
		op := &Op{ID: id, Op: "cfg.dump", Base: "shop-one", User: "reader", State: StateRunning, log: newOpLog()}
		op.cancel = func() { canceled[op.ID] = true }
		ta.s.ops.list = append(ta.s.ops.list, op)
	}
	for _, tc := range []struct {
		user, id string
		status   int
	}{
		{"reader2", "op_A", http.StatusForbidden}, // read only, not the author
		{"reader", "op_A", http.StatusAccepted},   // the author
		{"admin", "op_B", http.StatusAccepted},    // act on the base
		{"prom", "op_C", http.StatusNotFound},     // no base of its own: not even listed
	} {
		if status, _, w := ta.do(t, tc.user, "DELETE", "/v1/ops/"+tc.id, ""); status != tc.status {
			t.Errorf("%s cancels %s = %d, want %d: %s", tc.user, tc.id, status, tc.status, w.Body)
		}
	}
	if !canceled["op_A"] || !canceled["op_B"] || canceled["op_C"] {
		t.Errorf("canceled = %v", canceled)
	}
}

// fakeCluster stands for the administration of a cluster with the base
// Shop: sessions 1 and 2 (2 waits for 1's lock), the console 4, and session
// 3 of another base. Terminated sessions leave the list.
type fakeCluster struct {
	mu       sync.Mutex
	gone     map[int]bool
	messages []string // what the users of the terminated ones saw
	auth     cluster.Auth
	shop     cluster.Infobase
}

func (f *fakeCluster) dial(cluster.Options) (cluster.Admin, error) {
	f.mu.Lock() // until Close
	return f, nil
}

func (f *fakeCluster) Close() { f.mu.Unlock() }

func (f *fakeCluster) Infobases() ([]string, error) {
	return []string{"Shop", "other"}, nil
}

func (f *fakeCluster) Sessions(ib string) ([]cluster.Session, error) {
	at := time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)
	all := []cluster.Session{
		{Number: 1, Infobase: "Shop", User: "Иванов И.И.", App: "1CV8C", Host: "PC1"},
		{Number: 2, Infobase: "Shop", User: "Обмен", App: "BackgroundJob", Host: "srv", BlockedByLS: 1},
		{Number: 3, Infobase: "other", User: "Чужой", App: "1CV8C", Host: "PC9"},
		{Number: 4, Infobase: "Shop", App: "SrvrConsole", Host: "srv"},
	}
	var out []cluster.Session
	for _, s := range all {
		s.ID, s.Started = fmt.Sprintf("%s:%d", s.Infobase, s.Number), at
		if !f.gone[s.Number] && (ib == "" || ib == s.Infobase) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeCluster) Connections(string) ([]cluster.Connection, error) {
	return nil, nil
}

func (f *fakeCluster) Processes() ([]cluster.Process, error) {
	return []cluster.Process{{ID: "srv:1560", Host: "srv", Port: 1560, PID: 4120, Running: true}}, nil
}

func (f *fakeCluster) End(s cluster.Session, message string) error {
	f.gone[s.Number] = true
	f.messages = append(f.messages, message)
	return nil
}

func (f *fakeCluster) Info(ib string, a cluster.Auth) (*cluster.Infobase, error) {
	if ib != "Shop" {
		return nil, config.NotFound("в кластере нет базы %s", ib)
	}
	f.auth = a
	i := f.shop
	i.CodeSet = i.Code != ""
	return &i, nil
}

func (f *fakeCluster) Change(ib string, a cluster.Auth, set func(*cluster.Infobase)) error {
	i, err := f.Info(ib, a)
	if err != nil {
		return err
	}
	set(i)
	f.shop = *i
	return nil
}

// waitOp waits for an operation to end and returns it.
func (ta *testAgent) waitOp(t *testing.T, user, id string) Op {
	t.Helper()
	for range 500 {
		_, _, w := ta.do(t, user, "GET", "/v1/ops/"+id, "")
		var op Op
		if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
			t.Fatal(err)
		}
		if op.State != StateQueued && op.State != StateRunning {
			return op
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("operation %s does not end", id)
	return Op{}
}

func TestCluster(t *testing.T) {
	ta := newTestAgent(t)
	if err := os.MkdirAll(filepath.Join(ta.s.cfg.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ta.s.cfg.Dir, "secrets", "admin.txt"), []byte("pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := ta.s.users.Add(t.Context(), "root", []string{ScopeRead, ScopeAct, ScopeProdAct}, []string{"*"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ta.keys["root"] = key
	f := &fakeCluster{gone: map[int]bool{}}
	ta.s.clusterClient = cluster.New(cluster.Options{Dial: f.dial, Pause: time.Millisecond})

	numbers := func(w *httptest.ResponseRecorder) (n []int) {
		var out struct{ Sessions []cluster.Session }
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		for _, s := range out.Sessions {
			if s.Base != "shop-prod" {
				t.Errorf("session %d of base %q", s.Number, s.Base)
			}
			n = append(n, s.Number)
		}
		return n
	}
	for _, tc := range []struct {
		target string
		want   []int
	}{
		{"/v1/cluster/sessions", []int{1, 2, 4}}, // not 3: its base is not the agent's
		{"/v1/cluster/sessions?base=shop-prod&app=1cv8c", []int{1}},
		{"/v1/cluster/sessions?base=shop-prod&blocking=true", []int{1, 2}},
	} {
		status, _, w := ta.do(t, "admin", "GET", tc.target, "")
		if got := numbers(w); status != 200 || !slices.Equal(got, tc.want) {
			t.Errorf("%s = %d %v, want %v", tc.target, status, got, tc.want)
		}
	}
	for _, tc := range []struct {
		user, method, target, body string
		status                     int
		code                       string
	}{
		{"admin", "GET", "/v1/cluster/sessions?base=shop-one", "", 409, "REFUSED"},
		{"admin", "GET", "/v1/cluster/sessions?blocking=maybe", "", 400, "USAGE"},
		{"admin", "GET", "/v1/cluster/processes", "", 200, ""},
		{"admin", "GET", "/v1/cluster/lock", "", 400, "USAGE"},
		{"reader", "GET", "/v1/cluster/lock?base=shop-prod", "", 403, "FORBIDDEN"},
		{"admin", "POST", "/v1/ops", `{"op": "cluster.lock", "base": "shop-prod"}`, 403, "FORBIDDEN"}, // no prod-act
		{"root", "POST", "/v1/ops", `{"op": "cluster.lock", "base": "shop-one"}`, 409, "REFUSED"},
		{"root", "POST", "/v1/ops", `{"op": "cluster.lock", "base": "shop-prod", "args": {"to": "завтра"}}`, 400, "USAGE"},
		{"root", "POST", "/v1/ops", `{"op": "cluster.unlock", "base": "shop-prod", "args": {"who": 1}}`, 400, "USAGE"},
		{"root", "POST", "/v1/ops", `{"op": "cluster.session.terminate", "base": "shop-prod",
			"args": {"sessions": [1], "app": "1CV8C"}}`, 400, "USAGE"},
	} {
		status, code, w := ta.do(t, tc.user, tc.method, tc.target, tc.body)
		if status != tc.status || code != tc.code {
			t.Errorf("%s %s %s %s = %d %s, want %d %s: %s", tc.user, tc.method, tc.target, tc.body,
				status, code, tc.status, tc.code, w.Body)
		}
	}

	run := func(body string) Op {
		t.Helper()
		status, _, w := ta.do(t, "root", "POST", "/v1/ops", body)
		var op Op
		if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || status != http.StatusAccepted {
			t.Fatalf("%s = %d: %s", body, status, w.Body)
		}
		return ta.waitOp(t, "root", op.ID)
	}
	ended := func(op Op) (n []int) {
		var res cluster.Terminated
		if err := op.Decode(&res); err != nil {
			t.Fatal(err)
		}
		for _, s := range res.Ended {
			n = append(n, s.Number)
		}
		return n
	}
	if op := run(`{"op": "cluster.session.terminate", "base": "shop-prod", "preview": true}`); op.State != StateDone || f.gone[1] {
		t.Errorf("preview = %s, terminated: %v", op.State, f.gone)
	}
	if op := run(`{"op": "cluster.session.terminate", "base": "shop-prod", "args": {"sessions": [3]}}`); op.State != StateFailed || f.gone[3] {
		t.Errorf("a session of another base: %s, %v", op.State, f.gone)
	}
	if op := run(`{"op": "cluster.session.terminate", "base": "shop-prod", "args": {"sessions": "2", "message": "Обновление"}}`); op.State != StateDone || !slices.Equal(ended(op), []int{2}) {
		t.Errorf("terminate 2: %s %v", op.State, ended(op))
	}
	if !slices.Equal(f.messages, []string{"Обновление"}) {
		t.Errorf("the messages of terminated sessions = %q", f.messages)
	}
	// All of the sessions are the agent's own too: it closes its connection
	// itself, once the call that runs has ended.
	own := ta.busy(t, "shop-prod")
	if op := run(`{"op": "cluster.session.terminate", "base": "shop-prod"}`); op.State != StateDone || !slices.Equal(ended(op), []int{1}) || f.gone[4] {
		t.Errorf("terminate all: %s %v, the console gone: %v", op.State, ended(op), f.gone[4])
	}

	if own() {
		t.Error("terminate all left the agent's connection open")
	}
	own = ta.busy(t, "shop-prod")
	op := run(`{"op": "cluster.lock", "base": "shop-prod", "args": {"message": "Обновление", "code": "c1", "jobs": true, "from": "2026-12-19T22:00"}}`)
	if own() {
		t.Error("the lock left the agent's connection open")
	}
	var l cluster.Infobase
	if err := op.Decode(&l); err != nil || op.State != StateDone || !l.SessionsDeny || !l.CodeSet {
		t.Errorf("lock: %s %+v %v", op.State, l, err)
	}
	want := cluster.Infobase{
		SessionsDeny: true, JobsDeny: true, Message: "Обновление", Code: "c1",
		From: time.Date(2026, 12, 19, 22, 0, 0, 0, time.Local),
	}
	if f.shop != want || f.auth != (cluster.Auth{User: "Админ", Password: "pw"}) {
		t.Errorf("the lock = %+v as %+v, want %+v", f.shop, f.auth, want)
	}
	recs, err := ta.s.audit.Read(AuditFilter{User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	var detail string
	for _, r := range recs {
		if r.Op == "cluster.lock" && r.Status == http.StatusAccepted {
			detail = r.Detail
		}
	}
	if !strings.Contains(detail, "message=Обновление") || !strings.Contains(detail, "jobs=true") || strings.Contains(detail, "c1") {
		t.Errorf("the audit of the lock = %q: the arguments, but not the code", detail)
	}
	_, _, w := ta.do(t, "admin", "GET", "/v1/cluster/lock?base=shop-prod", "")
	l = cluster.Infobase{}
	if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil || !l.SessionsDeny || strings.Contains(w.Body.String(), "c1") {
		t.Errorf("lock state = %s (the code must not show)", w.Body)
	}
	if op := run(`{"op": "cluster.unlock", "base": "shop-prod", "args": {"jobs": true}}`); op.State != StateDone {
		t.Errorf("unlock: %s", op.State)
	}
	if f.shop.SessionsDeny || f.shop.JobsDeny {
		t.Errorf("unlocked = %+v", f.shop)
	}
}

func TestActions(t *testing.T) {
	ta := newTestAgent(t)
	key, err := ta.s.users.Add(t.Context(), "root", []string{ScopeRead, ScopeAct, ScopeProdAct}, []string{"*"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ta.keys["root"] = key
	cf := "shop-one-push-20261219-120000-abc1234.cf"
	put := func(user, name, body, sum string) (int, string, *httptest.ResponseRecorder) {
		req := httptest.NewRequest("PUT", "/v1/files/"+url.PathEscape(name), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+ta.keys[user])
		if sum != "" {
			req.Header.Set("X-Content-SHA256", sum)
		}
		w := httptest.NewRecorder()
		ta.h.ServeHTTP(w, req)
		var e ErrorBody
		_ = json.Unmarshal(w.Body.Bytes(), &e)
		return w.Code, e.Error.Code, w
	}
	sum := "ad4b8d0e5e7a9e3f5d2c9d0c0b5d8f1a3c6e2b7f9a1d4c8e0b3f6a9d2c5e8b1f" // not of the body
	for _, tc := range []struct {
		user, name, sum string
		status          int
		code            string
	}{
		{"reader", cf, "", 403, "FORBIDDEN"},                   // no act
		{"admin", "nobody-x.cf", "", 400, "USAGE"},             // of no base
		{"admin", "shop-one-x.dt", "", 400, "USAGE"},           // a .cf only
		{"admin", "..\\shop-one-x.cf", "", 400, "USAGE"},       // no folders
		{"admin", "shop-one-bad.cf", sum, 400, "USAGE"},        // broken on the way
		{"admin", cf, "", 201, ""},                             // fine
		{"admin", cf, "", 409, "REFUSED"},                      // there already
		{"admin", "shop-prod-push-x.cf", "", 403, "FORBIDDEN"}, // a prod base: prod-act
		{"root", "shop-prod-push-x.cf", "", 403, "FORBIDDEN"},  // and allow-prod-writes
	} {
		if status, code, w := put(tc.user, tc.name, "PK fake cf", tc.sum); status != tc.status || code != tc.code {
			t.Errorf("PUT %s by %s = %d %s, want %d %s: %s", tc.name, tc.user, status, code, tc.status, tc.code, w.Body)
		}
	}
	if fileflow.Exists(filepath.Join(ta.s.cfg.Dir, FilesDir, ".shop-one-bad.cf.part")) ||
		fileflow.Exists(filepath.Join(ta.s.cfg.Dir, FilesDir, "shop-one-bad.cf")) {
		t.Error("a file broken on the way is kept")
	}
	if _, _, w := ta.do(t, "reader", "GET", "/v1/files", ""); !strings.Contains(w.Body.String(), cf) {
		t.Errorf("the uploaded file is not listed for its base: %s", w.Body)
	}

	for _, tc := range []struct {
		user, body string
		status     int
		code       string
	}{
		{"admin", `{"op": "push", "base": "shop-one"}`, 400, "USAGE"},                                           // no file
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "shop-one-nope.cf"}}`, 404, "NOT_FOUND"}, // not uploaded
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "shop-prod-push-x.cf"}}`, 400, "USAGE"},  // another base's
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "` + cf + `", "mode": "merge"}}`, 400, "USAGE"},
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "` + cf + `", "objects": ["Catalog.A"]}}`, 400, "USAGE"},
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "` + cf + `", "mode": "merge", "objects": ["Каталог"]}}`, 400, "USAGE"},
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "` + cf + `", "overwrite": "maybe"}}`, 400, "USAGE"},
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "` + cf + `", "drop_rights": true}}`, 400, "USAGE"}, // of a merge alone
		{"admin", `{"op": "push", "base": "shop-one", "args": {"file": "` + cf + `", "backup": false}}`, 400, "USAGE"},
		{"admin", `{"op": "cfg.load", "base": "shop-one", "args": {"file": "` + cf + `", "update_db": true}}`, 400, "USAGE"},
		{"admin", `{"op": "cfg.dump", "base": "shop-one", "args": {"which": "old"}}`, 400, "USAGE"},
		{"reader", `{"op": "cfg.rollback", "base": "shop-one"}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "cfg.rollback", "base": "shop-prod"}`, 403, "FORBIDDEN"}, // no prod-act
		{"root", `{"op": "cfg.rollback", "base": "shop-prod"}`, 403, "FORBIDDEN"},  // allow-prod-writes: false
		{"admin", `{"op": "cfg.load", "base": "shop-one", "args": {"file": "` + cf + `", "force": true}}`, 400, "USAGE"},
		{"admin", `{"op": "base.dump", "base": "shop-one", "args": {"to": "x"}}`, 400, "USAGE"},
		{"admin", `{"op": "push", "base": "shop-prod", "args": {"file": "shop-prod-push-x.cf"}}`, 403, "FORBIDDEN"}, // no prod-act
		{"root", `{"op": "push", "base": "shop-prod", "args": {"file": "shop-prod-push-x.cf"}}`, 403, "FORBIDDEN"},  // allow-prod-writes: false
		{"root", `{"op": "cfg.load", "base": "shop-prod", "args": {"file": "shop-prod-push-x.cf"}}`, 403, "FORBIDDEN"},
	} {
		status, code, w := ta.do(t, tc.user, "POST", "/v1/ops", tc.body)
		if status != tc.status || code != tc.code {
			t.Errorf("%s %s = %d %s, want %d %s: %s", tc.user, tc.body, status, code, tc.status, tc.code, w.Body)
		}
	}
	// A preview needs no file uploaded yet: it shows the plan.
	p, err := parsePush(ta.s, OpRequest{Base: "shop-one", Preview: true, Args: map[string]any{
		"file": "shop-one-later.cf", "mode": "merge", "objects": "Справочник.A, Document.B, Catalog.A", "overwrite": true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if a := p.(pushArgs); !a.overwrite || !slices.Equal(a.objects, []string{"Catalog.A", "Document.B"}) {
		t.Errorf("parsePush = %+v", a)
	}
	// An operation on a file base that is not there fails, and the base is
	// given back to calls.
	status, _, w := ta.do(t, "admin", "POST", "/v1/ops", `{"op": "base.dump", "base": "shop-one"}`)
	var op Op
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || status != http.StatusAccepted {
		t.Fatalf("base.dump = %d: %s", status, w.Body)
	}
	if op = ta.waitOp(t, "admin", op.ID); op.State != StateFailed || op.Error == nil ||
		!strings.Contains(*op.Error, "нет файловой базы") || op.Code != "NOT_FOUND" {
		t.Errorf("base.dump of a base that is not there: %s %s %v", op.State, op.Code, op.Error)
	}
	if err := op.Failure("агент a"); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("Failure = %v: the client would not exit with 4", err)
	}
	if st := ta.s.pool.state("shop-one"); st.Held != "" || st.Busy {
		t.Errorf("the base is not given back: %+v", st)
	}
}

func TestOpFailure(t *testing.T) {
	msg := "сеансов осталось 1"
	for _, tc := range []struct {
		op   Op
		want error
	}{
		{Op{State: StateDone}, nil},
		{Op{State: StateFailed, Error: &msg, Code: "REFUSED"}, config.ErrRefused},
		{Op{State: StateFailed, Error: &msg, Code: "NOT_FOUND"}, config.ErrNotFound},
	} {
		err := tc.op.Failure("агент a: push b")
		if tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("%+v: Failure = %v, want %v", tc.op, err, tc.want)
		}
	}
	err := (&Op{State: StateCanceled}).Failure("агент a: push b")
	if err == nil || err.Error() != "агент a: push b: операция прервана" || errors.Is(err, config.ErrRefused) {
		t.Errorf("a cancelled op = %v", err)
	}
}

// busy has a call run on the base's connection until something waits for
// its end; the func it returns tells whether that connection is still the
// agent's. How long an operation takes to get there depends on the load, so
// the call looks for the one who waits and does not count the time.
func (ta *testAgent) busy(t *testing.T, name string) func() bool {
	t.Helper()
	bc, err := ta.s.pool.get(name)
	if err != nil {
		t.Fatal(err)
	}
	bc.turn <- struct{}{}
	conn := bc.conn
	go func() {
		stacks := make([]byte, 1<<20)
		for !bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("(*pool).turn(")) && t.Context().Err() == nil {
			time.Sleep(time.Millisecond)
		}
		<-bc.turn
	}()
	return func() bool {
		bc.mu.Lock()
		defer bc.mu.Unlock()
		return bc.conn == conn
	}
}

func TestHold(t *testing.T) {
	ta := newTestAgent(t)
	release, err := ta.s.pool.hold(t.Context(), "shop-one", "идет операция push op_X")
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&base{p: ta.s.pool, name: "shop-one"}).Info(t.Context())
	if !errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), "op_X") {
		t.Errorf("a call on a held base = %v", err)
	}
	if st := ta.s.pool.state("shop-one"); st.Held == "" || st.Open {
		t.Errorf("state of a held base = %+v", st)
	}
	release()
	if st := ta.s.pool.state("shop-one"); st.Held != "" {
		t.Errorf("state after release = %+v", st)
	}
}

func TestRemovePart(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{".b-1.dt.part", ".b-1.dt.n1", ".b-10.dt.part", "b-1.dt"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removePart(filepath.Join(dir, ".b-1.dt.part"))
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := []string{".b-10.dt.part", "b-1.dt"}; !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
}

func TestExecArgs(t *testing.T) {
	if _, err := parseExec(nil, OpRequest{Args: map[string]any{"code": "  "}}); err == nil {
		t.Error("data.exec without code")
	}
	v, err := parseExec(nil, OpRequest{Args: map[string]any{"code": "Результат = 1;", "rollback": "true"}})
	if e, _ := v.(execArgs); err != nil || !e.rollback || e.code != "Результат = 1;" {
		t.Errorf("parseExec = %+v, %v", v, err)
	}
	v, err = parseExec(nil, OpRequest{Args: map[string]any{
		"code": "x", "params": map[string]any{"Файл": `C:\x.xml`, "Объекты": []any{}},
	}})
	if e, _ := v.(execArgs); err != nil || e.params["Файл"] != `C:\x.xml` || len(e.params) != 2 {
		t.Errorf("parseExec with params = %+v, %v", v, err)
	}
	v, err = parseExec(nil, OpRequest{Args: map[string]any{"code": "x", "params": `{"Ч": 12345678901234567890}`}})
	if e, _ := v.(execArgs); err != nil || e.params["Ч"] != json.Number("12345678901234567890") {
		t.Errorf("parseExec with params of a form = %+v, %v", v, err)
	}
	for _, bad := range []any{`[1]`, `{bad`, []any{1}, map[string]any{"1Имя": 1}, map[string]any{"А.Б": 1}} {
		_, err := parseExec(nil, OpRequest{Args: map[string]any{"code": "x", "params": bad}})
		var e *apiError
		if !errors.As(err, &e) || e.code != "USAGE" {
			t.Errorf("parseExec params %v: %v", bad, err)
		}
	}
	v, err = parseCall(nil, OpRequest{Args: map[string]any{"function": "М.Ф", "args": `[12345678901234567890, "398"]`}})
	c, _ := v.(callArgs)
	if err != nil || len(c.args) != 2 || c.args[0] != json.Number("12345678901234567890") || c.args[1] != "398" {
		t.Errorf("parseCall of a form = %+v, %v", v, err)
	}
	if _, err := parseCall(nil, OpRequest{Args: map[string]any{"args": []any{}}}); err == nil {
		t.Error("data.call without a function")
	}
	a := args{"code": "Сообщить(1);", "rollback": true}
	if n := a.note("data.exec"); !strings.Contains(n, "code=Сообщить(1);") {
		t.Errorf("the audit of data.exec lacks its code: %s", n)
	}
	if n := (args{"code": "secret", "message": "m"}).note("cluster.lock"); strings.Contains(n, "secret") {
		t.Errorf("the audit has the permission code of a lock: %s", n)
	}
	op := &Op{Result: map[string]any{"result": json.Number("12345678901234567890")}}
	var out struct{ Result any }
	if err := op.Decode(&out); err != nil || out.Result != json.Number("12345678901234567890") {
		t.Errorf("Decode lost the number: %v %v", out.Result, err)
	}
}

// TestOpNumbers: the numbers of operations sort by the time they began.
func TestOpNumbers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		last := ""
		for range 2000 { // every letter and digit at the end of the time
			id := newOpID()
			if id <= last {
				t.Fatalf("%s after %s", id, last)
			}
			last = id
			time.Sleep(time.Millisecond)
		}
	})
}
