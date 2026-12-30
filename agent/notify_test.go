// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/trace"
)

// notifyConfig writes agent.yaml with the bases of testConfig and notify,
// the text of the section; quick makes the tries of a test short.
func notifyConfig(t *testing.T, notify string) (*Config, []error) {
	t.Helper()
	dir := t.TempDir()
	const quick = "limits: {notify-tries: 3, notify-pause: 1ms, notify-timeout: 5s, notify-stop: 100ms}\n"
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte("name: srv1\n"+testConfig+quick+notify), 0o600); err != nil {
		t.Fatal(err)
	}
	return ReadConfig(dir)
}

// notifyAgent is an agent with notify and its log.
func notifyAgent(t *testing.T, notify string) (*testAgent, *syncBuffer) {
	t.Helper()
	cfg, wrong := notifyConfig(t, notify)
	if len(wrong) > 0 {
		t.Fatal(errors.Join(wrong...))
	}
	return loggedAgent(t, cfg)
}

// loggedAgent is an agent over cfg, its user admin, and all it logs.
func loggedAgent(t *testing.T, cfg *Config) (*testAgent, *syncBuffer) {
	t.Helper()
	log := &syncBuffer{}
	s := New(cfg, "test", slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: trace.Level})))
	key, err := s.users.Add(t.Context(), "admin", []string{ScopeRead, ScopeAct}, []string{"*"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &testAgent{s: s, h: s.Handler(), keys: map[string]string{"admin": key}}, log
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// ended adds an operation of the agent that has ended and tells of it.
func (ta *testAgent) ended(t *testing.T, op Op) *Op {
	t.Helper()
	op.ID, op.User = newOpID(), "admin"
	op.Finished = new(time.Now())
	if err := ta.s.ops.add(&op); err != nil {
		t.Fatal(err)
	}
	if n := newNotice(ta.s.cfg.Name, &op); n != nil {
		ta.s.notices.put(n)
	}
	return &op
}

// got is a request a recipient was sent.
type got struct {
	path   string
	header http.Header
	body   string
}

// recipient is a server that answers by answer, the number of the call from 1.
func recipient(t *testing.T, answer func(w http.ResponseWriter, call int)) (string, func() []got) {
	t.Helper()
	var mu sync.Mutex
	var all []got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		all = append(all, got{r.URL.RequestURI(), r.Header, r.Method + " " + string(b)})
		n := len(all)
		mu.Unlock()
		if answer != nil {
			answer(w, n)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []got {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(all)
	}
}

// TestNotifyConfig: every wrong key of notify is told by the name of the
// recipient, and a value that may be a secret is not repeated.
func TestNotifyConfig(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"ci:", "notify ci: пустое описание"},
		{"ci: {url: 'https://ci.example.com'}", "notify ci: нужен type: http или telegram"},
		{"ci: {type: mail}", `notify ci: неизвестный type "mail" (http, telegram)`},
		{"ci: {type: http, bogus: 1}", "неизвестный ключ bogus"},
		{"ci: {type: http}", "notify ci: нужен url"},
		{"ci: {type: http, url: s3cret}", "notify ci: url: нужен адрес с https:// или http://, или ссылка"},
		{"ci: {type: http, url: 'ftp://s3cret'}", "notify ci: url: нужен адрес"},
		{"ci: {type: http, url: 'https://'}", "notify ci: url: нужен адрес"},
		{"ci: {type: http, url: 'https://a.example.com', secret: s3cret}", "notify.ci.secret: только ссылкой"},
		{"ci: {type: http, url: 'https://a.example.com', body: '{{'}", "notify ci: body: "},
		{"ci: {type: http, url: 'https://a.example.com', body: '{{.Bogus}}'}", "notify ci: body: "},
		{"ci: {type: http, url: 'https://a.example.com', body: '{{if eq .Event \"failed\"}}{{.Bogus}}{{end}}'}", "Bogus"},
		{"ci: {type: http, url: 'https://a.example.com', chat: s3cret}", "notify ci: chat указывают только с type: telegram"},
		{"tg: {type: telegram, chat: '1'}", "notify tg: нужен token"},
		{"tg: {type: telegram, token: 's3cret:abc', chat: '1'}", "notify.tg.token: только ссылкой"},
		{"tg: {type: telegram, token: 'env:T'}", "notify tg: нужен chat"},
		{"tg: {type: telegram, token: 'env:T', chat: '1', api: s3cret}", "notify tg: api: нужен адрес"},
		{"tg: {type: telegram, token: 'env:T', chat: '1', url: s3cret}", "notify tg: url указывают только с type: http"},
		{"ci: {type: http, url: 'env:U', on: [ended]}", `notify ci: on: неизвестное событие "ended" (done, failed, canceled, waiting)`},
		{"ci: {type: http, url: 'env:U', on: []}", "notify ci: on: пустой список"},
		{"ci: {type: http, url: 'env:U', ops: [query]}", `notify ci: ops: неизвестная операция "query" (base.dump, `},
		{"ci: {type: http, url: 'env:U', bases: [crm]}", `notify ci: bases: неизвестная база "crm" (shop-one, shop-prod)`},
	} {
		_, wrong := notifyConfig(t, "notify:\n  "+tc.yaml+"\n")
		if len(wrong) == 0 || !strings.Contains(errors.Join(wrong...).Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.yaml, wrong, tc.want)
		}
		if s := errors.Join(wrong...); s != nil && strings.Contains(s.Error(), "s3cret") {
			t.Errorf("%s: a value is told: %v", tc.yaml, s)
		}
	}
	below := &Config{Limits: Limits{NotifyTries: -1, NotifyPause: -1, NotifyTimeout: -1, NotifyQueue: -1, NotifyStop: -1}}
	for _, key := range []string{"tries", "pause", "timeout", "queue", "stop"} {
		if err := errors.Join(below.fill()...); !strings.Contains(err.Error(), "limits.notify-"+key+": нужно значение больше 0") {
			t.Errorf("limits.notify-%s below zero: %v", key, err)
		}
	}
	cfg, wrong := notifyConfig(t, `notify:
  ops-chat: {type: telegram, token: env:T, chat: -100123, on: [failed, waiting], bases: [shop-prod]}
  ci: {type: http, url: https://ci.example.com/hook, secret: file:secrets/ci.txt, body: '{"text": {{json .Text}}}'}
`)
	if len(wrong) > 0 || strings.Join(cfg.Recipients(), " ") != "ci ops-chat" {
		t.Fatalf("%v, %v", cfg.Recipients(), wrong)
	}
	if r := cfg.Notify["ops-chat"]; r.Chat != "-100123" || r.API != DefaultTelegram || strings.Join(r.On, " ") != "failed waiting" {
		t.Errorf("ops-chat = %+v", r)
	}
	if cfg, wrong := ReadConfig("../examples/agent"); len(wrong) > 0 || len(cfg.Recipients()) != 3 {
		t.Errorf("the example: %v, %v", cfg.Recipients(), wrong)
	}
	c := &Config{}
	_ = c.fill()
	if l := c.Limits; l.NotifyTries != 5 || l.NotifyPause != 2*time.Second || l.NotifyTimeout != 10*time.Second ||
		l.NotifyQueue != 100 || l.NotifyStop != 5*time.Second || c.Name == "" {
		t.Errorf("defaults: %+v, name %q", l, c.Name)
	}
}

// TestNotice: the event and the text of an operation, and what it does not
// tell another's system.
func TestNotice(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f7 := &platform.Comparison{Report: `Справочник.Товары C:\1C\s3cret`}
	for _, tc := range []struct {
		op          Op
		event, text string
	}{
		{
			Op{Op: "push", State: StateDone, Result: &PushResult{Pending: f7}},
			NoticeWaiting,
			"Доставка на shop-prod: доставлено в основную конфигурацию, база данных ждет F7 в Конфигураторе",
		},
		{
			Op{Op: "push", State: StateDone, Result: &PushResult{Pending: &platform.Comparison{Same: true}}},
			NoticeDone, "Доставка на shop-prod: выполнено",
		},
		{Op{Op: "push", State: StateDone, Result: &PushResult{}}, NoticeDone, "Доставка на shop-prod: выполнено"},
		{
			// loaded, and then failed: what waits for F7 is not the news
			Op{Op: "push", State: StateFailed, Code: "REFUSED", Error: new("s3cret"), Result: &PushResult{Pending: f7}},
			NoticeFailed, "Доставка на shop-prod: не выполнено, REFUSED. Подробно: one job status op_1",
		},
		{
			Op{Op: "data.exec", State: StateFailed, Code: codeOther, Error: new("s3cret")},
			NoticeFailed, "Выполнение кода в shop-prod: не выполнено. Подробно: one job status op_1",
		},
		{Op{Op: "data.exec", State: StateCanceled}, NoticeCanceled, "Выполнение кода в shop-prod: прервано"},
		{Op{Op: "base.dump", State: StateDone, Files: []string{"s3cret.dt"}}, NoticeDone, "Выгрузка .dt из shop-prod: выполнено"},
		{Op{Op: "push", State: StateDone, Preview: true}, "", ""},
	} {
		op := tc.op
		op.ID, op.Base, op.User, op.Started, op.Finished = "op_1", "shop-prod", "alice", at, new(at.Add(time.Minute))
		n := newNotice("srv1", &op)
		if n == nil {
			if tc.event != "" {
				t.Errorf("%s %s: no notice", op.Op, op.State)
			}
			continue
		}
		if n.Event != tc.event || n.Text != tc.text {
			t.Errorf("%s %s: %s %q, want %s %q", op.Op, op.State, n.Event, n.Text, tc.event, tc.text)
		}
		b, _ := json.Marshal(n)
		want := `{"version":1,"event":"` + tc.event + `","id":"op_1","op":"` + op.Op + `","base":"shop-prod","agent":"srv1",` +
			`"user":"alice","error_code":"` + op.Code + `","started_at":"2026-01-02T03:04:05Z",` +
			`"finished_at":"2026-01-02T03:05:05Z","text":"` + tc.text + `"}`
		if string(b) != want {
			t.Errorf("JSON\n%s, want\n%s", b, want)
		}
	}
	// Every operation has its phrase, or the text would be broken.
	if a, b := slices.Sorted(maps.Keys(opKinds)), slices.Sorted(maps.Keys(opPhrases)); !slices.Equal(a, b) {
		t.Errorf("operations %v, phrases %v", a, b)
	}
}

// TestNotifyWants: on, ops and bases choose together, one left out takes all.
func TestNotifyWants(t *testing.T) {
	n := &Notice{Event: NoticeFailed, Op: "push", Base: "shop-prod"}
	for _, tc := range []struct {
		r    Recipient
		want bool
	}{
		{Recipient{}, true},
		{Recipient{On: []string{NoticeDone, NoticeFailed}, Ops: []string{"push"}, Bases: []string{"shop-prod"}}, true},
		{Recipient{On: []string{NoticeDone}}, false},
		{Recipient{Ops: []string{"cfg.dump"}}, false},
		{Recipient{Bases: []string{"shop"}}, false},
	} {
		if tc.r.wants(n) != tc.want {
			t.Errorf("%+v: %v", tc.r, !tc.want)
		}
	}
}

// TestNotifyHTTP: an operation that ends is told once to those who want it,
// signed, as JSON or by a template.
func TestNotifyHTTP(t *testing.T) {
	t.Setenv("HOOK_SECRET", "Ключ 1")
	url, calls := recipient(t, nil)
	ta, _ := notifyAgent(t, `notify:
  json: {type: http, url: `+url+`/json, secret: env:HOOK_SECRET}
  text: {type: http, url: '`+url+`/text?a=1', body: '{{.Event}} {{.Base}}'}
  slack: {type: http, url: `+url+`/slack, body: '{"text": {{json .Text}}}'}
  prod: {type: http, url: `+url+`/prod, bases: [shop-prod]}
  done: {type: http, url: `+url+`/done, on: [done]}
`)
	// Through the API: no platform and no base here, so it fails.
	code, _, w := ta.do(t, "admin", "POST", "/v1/ops", `{"op": "data.exec", "base": "shop-one", "args": {"code": "s3cret"}}`)
	if code != http.StatusAccepted {
		t.Fatal(w.Body)
	}
	_, _, w = ta.do(t, "admin", "POST", "/v1/ops", `{"op": "cfg.dump", "base": "shop-prod", "preview": true}`)
	if w.Code != http.StatusAccepted {
		t.Fatal(w.Body)
	}
	ta.s.running.Wait()
	ta.s.notices.sending.Wait()
	op := ta.s.ops.snapshot("", "shop-one")[0]
	by := map[string]got{}
	for _, g := range calls() {
		by[g.path] = g
	}
	if len(calls()) != 3 || len(by) != 3 {
		t.Fatalf("calls: %+v", calls())
	}
	text := "Выполнение кода в shop-one: не выполнено. Подробно: one job status " + op.ID
	if g := by["/text?a=1"]; g.body != "POST failed shop-one" || !strings.HasPrefix(g.header.Get("Content-Type"), "text/plain") {
		t.Errorf("text: %+v", g)
	}
	if g := by["/slack"]; g.body != `POST {"text": "`+text+`"}` || g.header.Get("Content-Type") != "application/json" ||
		g.header.Get(headerSignature) != "" {
		t.Errorf("slack: %+v", g)
	}
	g := by["/json"]
	body := strings.TrimPrefix(g.body, "POST ")
	var n Notice
	if err := json.Unmarshal([]byte(body), &n); err != nil || n.ID != op.ID || n.Text != text || n.Agent != "srv1" ||
		n.User != "admin" || strings.Contains(body, "s3cret") || strings.Contains(body, "nowhere") {
		t.Errorf("json: %s, %v", body, err)
	}
	mac := hmac.New(sha256.New, []byte("Ключ 1"))
	mac.Write([]byte(g.header.Get("X-One-Timestamp") + "." + body))
	if g.header.Get("X-One-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) || g.header.Get("X-One-Id") != op.ID {
		t.Errorf("headers: %v", g.header)
	}
	if op.Undelivered != nil {
		t.Errorf("undelivered: %v", op.Undelivered)
	}
}

// TestNotifyTries: what is tried again and what is not; an operation keeps
// the names of those who were not told.
func TestNotifyTries(t *testing.T) {
	status := func(codes ...int) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, call int) {
			w.Header().Set("Location", "http://127.0.0.1:1/s3cret")
			w.WriteHeader(codes[min(call, len(codes))-1])
			_, _ = io.WriteString(w, "s3cret of the recipient")
		}
	}
	cutOff := func(http.ResponseWriter, int) {
		panic(http.ErrAbortHandler)
	}
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter, int)
		calls  int
		err    string // in the log; "": delivered
	}{
		{"at once", status(204), 1, ""},
		{"the second time", status(500, 200), 2, ""},
		{"408 and 429", status(408, 429, 200), 3, ""},
		{"never", status(503), 3, "попыток 3: получатель ответил 503 Service Unavailable"},
		{"400", status(400), 1, "получатель ответил 400 Bad Request"},
		{"404", status(404), 1, "получатель ответил 404 Not Found"},
		{"a redirect", status(302), 1, "получатель ответил 302 Found: по перенаправлениям one не ходит"},
		{"a redirect of POST", status(307), 1, "307 Temporary Redirect: по перенаправлениям"},
		{"cut off", cutOff, 3, "попыток 3: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, calls := recipient(t, tc.answer)
			ta, log := notifyAgent(t, "notify:\n  ci: {type: http, url: "+url+"}\n")
			op := ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateDone})
			ta.s.notices.sending.Wait()
			all := calls()
			if len(all) != tc.calls {
				t.Errorf("%d calls, want %d", len(all), tc.calls)
			}
			for _, g := range all {
				if g.header.Get(headerID) != op.ID || g.body != all[0].body {
					t.Errorf("a repeat is another: %+v", g)
				}
			}
			_, _, w := ta.do(t, "admin", "GET", "/v1/ops/"+op.ID, "")
			told := strings.Contains(w.Body.String(), `"undelivered": [`) && strings.Contains(w.Body.String(), `"ci"`)
			if told != (tc.err != "") || !strings.Contains(log.String(), tc.err) || strings.Contains(log.String(), "level=ERROR") != told {
				t.Errorf("undelivered %v, log:\n%s", told, log)
			}
			if strings.Contains(log.String(), "s3cret") {
				t.Errorf("what the recipient said is in the log:\n%s", log)
			}
		})
	}
}

// TestRetryAfter: a recipient may ask for a longer pause, in a header or, as
// Telegram does, in the body.
func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"": 0, "7": 7 * time.Second, "-7": 0, "x": 0, "99999999999": maxAfter,
		"Fri, 02 Jan 2026 03:04:35 GMT": 30 * time.Second, "Fri, 02 Jan 2026 03:04:00 GMT": 0,
	} {
		if d := retryAfter(v, now); d != want {
			t.Errorf("%q = %s, want %s", v, d, want)
		}
	}
	t.Setenv("BOT", "123456:s3cret-bot")
	url, calls := recipient(t, func(w http.ResponseWriter, call int) {
		if call == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"ok": false, "description": "Too Many Requests", "parameters": {"retry_after": 1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok": true}`)
	})
	ta, log := notifyAgent(t, "notify:\n  tg: {type: telegram, token: env:BOT, chat: '@ops', api: "+url+"/}\n")
	start := time.Now()
	ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateDone})
	ta.s.notices.sending.Wait()
	if took := time.Since(start); took < time.Second || len(calls()) != 2 {
		t.Errorf("%d calls in %s", len(calls()), took)
	}
	if g := calls()[1]; g.path != "/bot123456:s3cret-bot/sendMessage" ||
		g.body != `POST {"chat_id":"@ops","text":"Доставка на shop-one: выполнено"}` {
		t.Errorf("sendMessage: %+v", g)
	}
	if !strings.Contains(log.String(), "просит подождать 1s") || strings.Contains(log.String(), "s3cret") {
		t.Errorf("log:\n%s", log)
	}
}

// TestNotifySecrets: neither the token of a bot nor an address given as a
// secret gets anywhere from the agent: not to the log, the audit, the state,
// the API or the page.
func TestNotifySecrets(t *testing.T) {
	url, _ := recipient(t, func(w http.ResponseWriter, _ int) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok": false, "description": "no chat for bot123456:s3cret-bot"}`)
	})
	const dead = "http://127.0.0.1:1" // nobody listens there
	t.Setenv("BOT", "123456:s3cret-bot")
	t.Setenv("HOOK", dead+"/s3cret-hook?key=s3cret-key")
	t.Setenv("PLAIN", "s3cret-plain")
	ta, log := notifyAgent(t, `notify:
  tg-dead: {type: telegram, token: env:BOT, chat: "1", api: "`+dead+`"}
  tg-no: {type: telegram, token: env:BOT, chat: "1", api: "`+url+`"}
  tg-odd: {type: telegram, token: env:PLAIN, chat: "1", api: "`+url+`"}
  hook: {type: http, url: env:HOOK, secret: env:PLAIN}
  bad: {type: http, url: env:PLAIN}
  none: {type: http, url: env:NONE_OF_THIS}
`)
	ta.s.notices.check()
	op := ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateDone})
	ta.s.notices.sending.Wait()
	ta.s.saveState()
	_, _, one := ta.do(t, "admin", "GET", "/v1/ops/"+op.ID, "")
	_, _, list := ta.do(t, "admin", "GET", "/v1/ops", "")
	_, _, info := ta.do(t, "admin", "GET", "/v1/info", "")
	_, _, audit := ta.do(t, "admin", "GET", "/v1/audit", "")
	page := ta.signIn(t, "admin").page(t, "/ui/ops/"+op.ID)
	state, _ := os.ReadFile(ta.s.cfg.Path(StateFile))
	for where, text := range map[string]string{
		"the log": log.String(), "the operation": one.Body.String(), "the list": list.Body.String(),
		"info": info.Body.String(), "the audit": audit.Body.String(), "the page": page, "the state": string(state),
	} {
		if text == "" || strings.Contains(text, "s3cret") || strings.Contains(text, "127.0.0.1:1/") {
			t.Errorf("%s:\n%s", where, text)
		}
	}
	for _, want := range []string{
		"no chat for bot***", "token: это не токен бота", "url: нужен адрес", "нет переменной окружения NONE_OF_THIS",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("no %q in the log:\n%s", want, log)
		}
	}
	if !strings.Contains(one.Body.String(), "undelivered") || !strings.Contains(string(state), "tg-dead") {
		t.Errorf("undelivered is not told:\n%s", one.Body)
	}
}

// TestNotifyTest: one notice marked as a test, past the filters and with no
// second try; the reason of a failure without a secret.
func TestNotifyTest(t *testing.T) {
	url, calls := recipient(t, func(w http.ResponseWriter, call int) {
		if call > 1 {
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	t.Setenv("BOT", "123456:s3cret-bot")
	cfg, wrong := notifyConfig(t, `notify:
  ci: {type: http, url: `+url+`, on: [failed], bases: [shop-prod]}
  tg: {type: telegram, token: env:BOT, chat: "1", api: "http://127.0.0.1:1"}
  page: {type: telegram, token: env:BOT, chat: "1", api: "`+url+`"}
`)
	if len(wrong) > 0 {
		t.Fatal(wrong)
	}
	n, err := cfg.TestNotify(t.Context(), "ci", "test")
	if err != nil || n.Event != NoticeTest || !strings.HasPrefix(n.ID, "test_") ||
		n.Text != "Пробное оповещение ci от one на srv1" || !strings.Contains(calls()[0].body, `"event":"test"`) {
		t.Errorf("%+v, %v", n, err)
	}
	if _, err := cfg.TestNotify(t.Context(), "ci", "test"); err == nil || len(calls()) != 2 ||
		err.Error() != "оповещение ci не доставлено: получатель ответил 500 Internal Server Error" {
		t.Errorf("a recipient that fails: %v, %d calls", err, len(calls()))
	}
	if _, err := cfg.TestNotify(t.Context(), "tg", "test"); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("a dead address: %v", err)
	}
	if _, err := cfg.TestNotify(t.Context(), "crm", "test"); !errors.Is(err, config.ErrNotFound) ||
		!strings.Contains(err.Error(), "ci, page, tg") {
		t.Errorf("no such recipient: %v", err)
	}
	// 200 of something that is not Telegram is no success.
	url2, _ := recipient(t, nil)
	cfg.Notify["page"].API = url2
	if _, err := cfg.TestNotify(t.Context(), "page", "test"); err == nil || !strings.Contains(err.Error(), "проверьте api") {
		t.Errorf("not Telegram: %v", err)
	}
	// A certificate nobody has signed is refused.
	self := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a notice went to a server with a wrong certificate")
	}))
	self.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	self.StartTLS()
	defer self.Close()
	cfg.Notify["ci"].URL = self.URL
	if _, err := cfg.TestNotify(t.Context(), "ci", "test"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a wrong certificate: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := cfg.TestNotify(ctx, "ci", "test"); !errors.Is(err, context.Canceled) {
		t.Errorf("Ctrl-C: %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// TestNotifyHang: a recipient that hangs holds neither the operation nor the
// other recipients, its queue is bounded, and an agent that stops waits for
// it no longer than limits.notify-stop. A panic ends the one notice.
func TestNotifyHang(t *testing.T) {
	free := make(chan struct{})
	var hung atomic.Int32
	hang := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		hung.Add(1)
		select {
		case <-free:
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	defer close(free)
	url, calls := recipient(t, nil)
	ta, log := notifyAgent(t, "notify:\n  hang: {type: http, url: "+hang.URL+"}\n  ok: {type: http, url: "+url+"}\n")
	ta.s.cfg.Limits.NotifyQueue = 2
	start := time.Now()
	ids := make([]string, 0, 5)
	for i := range 5 {
		ids = append(ids, ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateDone}).ID)
		if i == 0 {
			for hung.Load() == 0 { // the first is being sent, the queue is empty
				time.Sleep(time.Millisecond)
			}
		}
		for len(calls()) <= i && time.Since(start) < 5*time.Second {
			time.Sleep(time.Millisecond)
		}
	}
	if len(calls()) != 5 {
		t.Fatalf("the other recipient got %d of 5", len(calls()))
	}
	if n := strings.Count(log.String(), "очередь полна, в ней 2 (limits.notify-queue)"); n != 2 {
		t.Errorf("%d notices over the queue, want 2:\n%s", n, log)
	}
	start = time.Now()
	ta.s.notices.close()
	if took := time.Since(start); took < 100*time.Millisecond || took > 3*time.Second {
		t.Errorf("the agent stopped in %s", took)
	}
	for _, id := range ids {
		if op := ta.s.ops.view(ta.s.ops.get(id)); strings.Join(op.Undelivered, " ") != "hang" {
			t.Errorf("%s: undelivered %v", id, op.Undelivered)
		}
	}
	if hung.Load() != 1 {
		t.Errorf("%d calls of the one that hangs: tried again while stopping", hung.Load())
	}

	ta, log = notifyAgent(t, "notify:\n  ci: {type: http, url: "+url+"}\n")
	ta.s.cfg.Limits.NotifyTimeout = 20 * time.Millisecond
	ta.s.cfg.Notify["ci"].URL = hang.URL
	ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateDone})
	ta.s.notices.sending.Wait()
	if !strings.Contains(log.String(), "попыток 3: получатель не ответил за 20ms (limits.notify-timeout)") {
		t.Errorf("no answer:\n%s", log)
	}
	ta.s.notices.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		panic("boom")
	})
	ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateDone})
	ta.s.notices.sending.Wait()
	if !strings.Contains(log.String(), "сбой при отправке: boom") {
		t.Errorf("a panic:\n%s", log)
	}
}

// TestNotifyStop: an agent told to stop sends the notices of what has just
// ended, and one that waits for its next try does not hold it.
func TestNotifyStop(t *testing.T) {
	url, calls := recipient(t, func(w http.ResponseWriter, _ int) {
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	})
	down, tried := recipient(t, func(w http.ResponseWriter, _ int) {
		w.WriteHeader(http.StatusBadGateway)
	})
	ta, log := notifyAgent(t, "notify:\n  ok: {type: http, url: "+url+"}\n  down: {type: http, url: "+down+"}\n")
	ta.s.cfg.Limits.NotifyPause, ta.s.cfg.Limits.NotifyStop = time.Hour, 10*time.Second
	for range 3 {
		ta.ended(t, Op{Op: "push", Base: "shop-one", State: StateCanceled})
	}
	start := time.Now()
	ta.s.notices.close()
	if len(calls()) != 3 || time.Since(start) > 5*time.Second {
		t.Errorf("%d notices of 3 in %s", len(calls()), time.Since(start))
	}
	if len(tried()) != 3 || strings.Count(log.String(), "агент остановлен, попыток 1: ") != 3 {
		t.Errorf("%d tries:\n%s", len(tried()), log)
	}
}
