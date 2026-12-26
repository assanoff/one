// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/platform"
)

// browser is a user signed in to the pages: it sends the cookie, and the
// CSRF token unless told not to.
type browser struct {
	ta     *testAgent
	cookie *http.Cookie
	csrf   string
}

func (ta *testAgent) signIn(t *testing.T, user string) *browser {
	t.Helper()
	status, _, w := ta.do(t, "", "POST", "/v1/login", fmt.Sprintf(`{"key": %q}`, ta.keys[user]))
	if status != http.StatusOK {
		t.Fatalf("login of %s = %d %s", user, status, w.Body)
	}
	var in struct{ CSRF string }
	if err := json.Unmarshal(w.Body.Bytes(), &in); err != nil {
		t.Fatal(err)
	}
	return &browser{ta: ta, cookie: w.Result().Cookies()[0], csrf: in.CSRF}
}

func (b *browser) send(method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.AddCookie(b.cookie)
	if b.csrf != "" {
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	b.ta.h.ServeHTTP(w, req)
	return w
}

func (b *browser) page(t *testing.T, target string) string {
	t.Helper()
	w := b.send("GET", target, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, w.Code, w.Body)
	}
	return w.Body.String()
}

// form starts an operation as a page's form does.
func (b *browser) form(op, base string, args ...string) *httptest.ResponseRecorder {
	v := url.Values{"op": {op}, "base": {base}}
	for i := 0; i+1 < len(args); i += 2 {
		v.Set(args[i], args[i+1])
	}
	return b.send("POST", "/ui/ops", v.Encode())
}

// newUIAgent is a test agent with the users a page tells apart: reader sees
// shop-one only, admin has no prod-act, root has. A test puts what they
// start on hold: no platform runs.
func newUIAgent(t *testing.T) *testAgent {
	t.Helper()
	ta := newTestAgent(t)
	for name, scopes := range map[string][]string{
		"root": {ScopeRead, ScopeAct, ScopeProdAct}, "watcher": {ScopeRead},
	} {
		key, err := ta.s.users.Add(t.Context(), name, scopes, []string{"*"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ta.keys[name] = key
	}
	f := &fakeCluster{gone: map[int]bool{}}
	ta.s.clusterClient = cluster.New(cluster.Options{Dial: f.dial, Pause: time.Millisecond})
	return ta
}

// TestUIForms: a page has the forms the key may send and no others, and
// what it does not have is refused when sent all the same.
func TestUIForms(t *testing.T) {
	ta := newUIAgent(t)
	ta.s.cfg.Bases["shop-one"].Ref, ta.s.cfg.Bases["shop-one"].File = "other", "" // a server base has every form
	ta.s.cfg.Bases["shop-one"].Server = "localhost"
	reading := []string{"cfg.dump", "cfg.compare"}
	acting := []string{"base.dump", "cluster.lock", "cluster.unlock", "cluster.session.terminate"}
	writing := []string{"cfg.rollback", "push"}
	running := []string{"data.exec", "data.call", "enterprise.run"}
	type sees struct{ reading, acting, writing, running bool }
	for _, tc := range []struct {
		user, base string
		writes     bool // allow-prod-writes
		want       sees
	}{
		{"watcher", "shop-one", true, sees{reading: true}},
		{"watcher", "shop-prod", true, sees{reading: true}},
		{"admin", "shop-one", false, sees{true, true, true, true}},
		{"admin", "shop-prod", true, sees{reading: true}}, // no prod-act
		{"root", "shop-prod", false, sees{reading: true, acting: true}},
		{"root", "shop-prod", true, sees{true, true, true, false}},
	} {
		ta.s.cfg.AllowProdWrites = tc.writes
		b := ta.signIn(t, tc.user)
		all := b.page(t, "/ui/bases/"+tc.base) + b.page(t, "/ui/cluster?base="+tc.base)
		list := b.page(t, "/ui/bases")
		for _, g := range []struct {
			ops  []string
			want bool
		}{{reading, tc.want.reading}, {acting, tc.want.acting}, {writing, tc.want.writing}, {running, tc.want.running}} {
			for _, op := range g.ops {
				if got := strings.Contains(all, `name="op" value="`+op+`"`); got != g.want {
					t.Errorf("%s on %s (writes %v): form %s is %v, want %v", tc.user, tc.base, tc.writes, op, got, g.want)
				}
				if g.want {
					continue
				}
				if w := b.form(op, tc.base); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `class="err"`) {
					t.Errorf("%s sends %s on %s = %d %s, want 403", tc.user, op, tc.base, w.Code, w.Body)
				}
			}
		}
		button := `value="base.dump"><input type="hidden" name="base" value="` + tc.base + `"`
		if got := strings.Contains(list, button); got != tc.want.acting {
			t.Errorf("%s: the list has the .dt button of %s: %v, want %v", tc.user, tc.base, got, tc.want.acting)
		}
	}
	if n := len(ta.s.ops.snapshot("", "")); n != 0 {
		t.Errorf("%d operations started by those without the right", n)
	}
	recs, err := ta.s.audit.Read(AuditFilter{User: "watcher"})
	if err != nil {
		t.Fatal(err)
	}
	last := recs[len(recs)-1]
	if last.Status != http.StatusForbidden || last.Error == "" || last.Op == "" {
		t.Errorf("the audit of a refused form = %+v", last)
	}

	reader := ta.signIn(t, "reader") // sees shop-one only
	if p := reader.page(t, "/ui/bases"); strings.Contains(p, "shop-prod") {
		t.Error("a page shows a base the key does not see")
	}
	if w := reader.send("GET", "/ui/bases/shop-prod", ""); w.Code != http.StatusForbidden {
		t.Errorf("the page of a base the key does not see = %d", w.Code)
	}
	if w := reader.send("GET", "/ui/bases/none", ""); w.Code != http.StatusNotFound {
		t.Errorf("the page of no base = %d", w.Code)
	}
}

// TestUICSRF: without the token of the session no form, upload or deletion
// goes through.
func TestUICSRF(t *testing.T) {
	ta := newUIAgent(t)
	b := ta.signIn(t, "admin")
	if w := b.send("PUT", "/v1/files/shop-one-push-1-v2.cf", "cf"); w.Code != http.StatusCreated {
		t.Errorf("PUT from a page = %d %s", w.Code, w.Body)
	}
	b.csrf = ""
	for _, tc := range []struct{ method, target string }{
		{"PUT", "/v1/files/shop-one-push-2-v2.cf"},
		{"DELETE", "/v1/files/shop-one-push-1-v2.cf"},
		{"POST", "/ui/ops"},
		{"POST", "/ui/query"},
	} {
		if w := b.send(tc.method, tc.target, "op=push&base=shop-one"); w.Code != http.StatusForbidden {
			t.Errorf("%s %s without the token = %d", tc.method, tc.target, w.Code)
		}
	}
	if got := ta.file("shop-one-push-1-v2.cf"); got != "cf" {
		t.Errorf("the file is %q", got)
	}
}

// TestUIOps: what a page shows of an operation, and when it stops asking.
func TestUIOps(t *testing.T) {
	ta := newUIAgent(t)
	b := ta.signIn(t, "admin")
	report := "\t***- Объект изменен\n\n\t- ***Конфигурация.Магазин\n\t\t- -->Справочник.Склады\n\t\t- <--Справочник.Поставщики"
	differ := &platform.Comparison{First: "db", Second: "main", Report: report}
	refused := fmt.Sprintf("непринятые правки:\n%s\nпримите их", brief(differ))
	for _, tc := range []struct {
		op        string
		state     string
		err       string
		result    any
		has, lack []string
	}{
		{"cfg.compare", StateQueued, "", nil, []string{"в очереди", "Прервать"}, []string{"diff"}},
		{"cfg.compare", StateRunning, "", nil, []string{"идёт", "Прервать"}, nil},
		{
			"cfg.compare", StateDone, "", differ,
			[]string{
				"выполнена", "Что изменит F7", `class="d0 changed"`,
				`class="d1 gone"><span class="sign">−</span><span class="text">Справочник.Склады`,
				`class="d1 new"><span class="sign">+</span><span class="text">Справочник.Поставщики`,
			},
			[]string{"Прервать", "-->"},
		},
		{"cfg.compare", StateDone, "", &platform.Comparison{First: "db", Second: "main", Same: true}, []string{"Отличий нет"}, nil},
		{"cfg.rollback", StateDone, "", &RollbackResult{Lost: differ}, []string{`gone"><span class="sign">−</span><span class="text">Справочник.Поставщики`}, nil},
		{"push", StateDone, "", &PushResult{Pending: differ}, []string{"Что изменит F7", "примет F7 в Конфигураторе"}, nil},
		{
			"push", StateFailed, refused, &PushResult{Unaccepted: differ},
			[]string{"ошибка", "непринятые правки:\nпримите их", "Непринятые правки", "Справочник.Поставщики"},
			[]string{"***", "примет F7 в Конфигураторе"},
		},
		{"data.exec", StateDone, "", &data.ExecResult{Messages: []string{"привет"}, Result: 42}, []string{"привет", "42"}, nil},
		{"data.exec", StateDone, "", &data.ExecResult{}, []string{"ничего не вернул"}, nil},
		{"push", StateCanceled, "", nil, []string{"прервана"}, []string{"Прервать"}},
	} {
		op := &Op{
			ID: "op_" + strings.ToUpper(tc.state), Op: tc.op, Base: "shop-one", User: "admin", State: tc.state,
			Started: time.Now(), Result: tc.result, log: newOpLog(),
		}
		if tc.err != "" {
			op.Error = &tc.err
		}
		ta.s.ops.list = []*Op{op}
		page, state := b.page(t, "/ui/ops/"+op.ID), b.send("GET", "/ui/ops/"+op.ID+"/state", "")
		for _, text := range []string{html.UnescapeString(page), html.UnescapeString(state.Body.String())} {
			for _, s := range tc.has {
				if !strings.Contains(text, s) {
					t.Errorf("%s %s has no %q:\n%s", tc.op, tc.state, s, text)
				}
			}
			for _, s := range tc.lack {
				if strings.Contains(text, s) {
					t.Errorf("%s %s has %q:\n%s", tc.op, tc.state, s, text)
				}
			}
		}
		ended := !op.under()
		if (state.Code == stopPolling) != ended || (state.Header().Get("HX-Trigger") == "op-ended") != ended {
			t.Errorf("%s: the state answers %d, HX-Trigger %q", tc.state, state.Code, state.Header().Get("HX-Trigger"))
		}
		if polls := strings.Contains(page, "/state"); polls == ended {
			t.Errorf("%s: the page asks on: %v", tc.state, polls)
		}
	}
}

// TestUIStart: a form goes to the page of its operation, or has its line
// when it asks to stay; the audit has the start and not the polling.
func TestUIStart(t *testing.T) {
	ta := newUIAgent(t)
	ta.s.cfg.Bases["shop-one"] = &Base{Name: "shop-one", Ref: "shop", Server: "localhost", Role: config.RoleDev}
	b := ta.signIn(t, "admin")
	w := b.form("cluster.session.terminate", "shop-one", "stay", "true", "arg.message", "Обновление", "arg.sessions", "")
	op := ta.s.ops.snapshot("", "shop-one")[0]
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Body.String(), "/ui/ops/"+op.ID+"/line") {
		t.Errorf("a form that stays = %d %s: %s", w.Code, w.Header().Get("HX-Redirect"), w.Body)
	}
	ta.waitOp(t, "admin", op.ID)
	if w = b.send("GET", "/ui/ops/"+op.ID+"/line", ""); w.Code != stopPolling || !strings.Contains(w.Body.String(), "выполнена") {
		t.Errorf("the line of an ended operation = %d %s", w.Code, w.Body)
	}
	if p := b.page(t, "/ui/cluster/state?base=shop-one"); !strings.Contains(p, "Сеансы: 1") { // the console stays
		t.Errorf("the sessions after = %s", p)
	}
	w = b.form("cluster.lock", "shop-one", "preview", "true", "arg.code", "s3cret")
	op = ta.s.ops.snapshot("", "shop-one")[0]
	if w.Header().Get("HX-Redirect") != "/ui/ops/"+op.ID || !op.Preview {
		t.Errorf("a form = %d, HX-Redirect %q, %+v", w.Code, w.Header().Get("HX-Redirect"), op)
	}
	ta.waitOp(t, "admin", op.ID) // it writes its log in the folder of the test
	recs, err := ta.s.audit.Read(AuditFilter{User: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	starts := 0
	for _, r := range recs {
		if strings.HasSuffix(r.Path, "/line") || strings.Contains(r.Detail, "s3cret") {
			t.Errorf("the audit has %+v", r)
		}
		if r.Path == "/ui/ops" && r.Op != "" {
			starts++
		}
	}
	if starts != 2 {
		t.Errorf("%d starts in the audit, want 2", starts)
	}
}
