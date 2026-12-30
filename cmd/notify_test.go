// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/agent"
)

// notified adds notify to agent.yaml of the stand and starts its agent anew.
// The recipient ci gets all of push, gone answers 404.
func (s *stand) notified(t *testing.T) <-chan agent.Notice {
	t.Helper()
	got := make(chan agent.Notice, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gone" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var n agent.Notice
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &n); err != nil {
			t.Errorf("%v: %s", err, b)
		}
		got <- n
	}))
	t.Cleanup(srv.Close)
	path := filepath.Join(s.agentDir, agent.ConfigFile)
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text = append(text, []byte(`name: srv1
notify:
  ci: {type: http, url: "`+srv.URL+`", ops: [push]}
  gone: {type: http, url: "`+srv.URL+`/gone", on: [failed]}
  off: {type: http, url: env:NO_SUCH_URL, on: [canceled]}
`)...)
	if err := os.WriteFile(path, text, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := agent.LoadConfig(s.agentDir)
	if err != nil {
		t.Fatal(err)
	}
	s.srv.Config.Handler = agent.New(cfg, "test", nil).Handler()
	return got
}

// TestNotify: what a push tells: that the database waits for F7, that it is
// done when there is nothing to accept, that it is refused; one notice each.
func TestNotify(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.set(t, "shop-prod", conf(catalog("1")))
	s.set(t, "shop-test", conf(catalog("1")))
	s.commit(t, conf(catalog("2")))
	got := s.notified(t)
	push := func(base string, code int, event, errorCode string) string {
		t.Helper()
		id := detached(t, "push", base, "--allow-prod")
		if c, _, errOut := run(t, "job", "wait", id); c != code {
			t.Errorf("job wait = %d, want %d\n%s", c, code, errOut)
		}
		select {
		case n := <-got:
			if n.ID != id || n.Event != event || n.ErrorCode != errorCode || n.Op != "push" || n.Base != base ||
				n.Agent != "srv1" || n.User != "dev" || n.Started.IsZero() || n.Finished.IsZero() || n.Text == "" {
				t.Errorf("push %s: %+v, want %s %s", base, n, event, errorCode)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("push %s: no notice", base)
		}
		return id
	}
	id := push("shop-prod", ExitOK, agent.NoticeWaiting, "")
	if _, out, _ := run(t, "job", "status", id); strings.Contains(out, "оповещения") {
		t.Errorf("a push that was told of:\n%s", out)
	}
	s.set(t, "shop-prod", conf(catalog("2"))) // F7
	// The name of the file has the time to a second, and the first is kept.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	push("shop-prod", ExitOK, agent.NoticeDone, "")

	cf, _ := json.Marshal(conf(catalog("не принято")))
	if err := os.WriteFile(filepath.Join(s.home, "srv", "shop-test", mainOf), cf, 0o644); err != nil {
		t.Fatal(err)
	}
	id = push("shop-test", ExitRefused, agent.NoticeFailed, "REFUSED")
	const lost = "не доставлены gone; причина в agent.log на сервере"
	_, out, _ := run(t, "job", "status", id)
	for start := time.Now(); !strings.Contains(out, lost) && time.Since(start) < 10*time.Second; {
		time.Sleep(20 * time.Millisecond)
		_, out, _ = run(t, "job", "status", id)
	}
	if !strings.Contains(out, lost) || strings.Contains(out, "off") {
		t.Errorf("job status:\n%s", out)
	}
	if len(got) != 0 {
		t.Errorf("one more notice: %+v", <-got)
	}
}

// TestNotifyTest: one agent notify test and its codes; no agent runs.
func TestNotifyTest(t *testing.T) {
	s := newStand(t)
	got := s.notified(t)
	s.srv.Close()
	code, out, errOut := run(t, "agent", "notify", "test", "ci")
	if code != ExitOK || out != "" || !strings.Contains(errOut, "оповещение ci доставлено: Пробное оповещение ci от one на srv1") {
		t.Errorf("ci = %d %q\n%s", code, out, errOut)
	}
	if n := <-got; n.Event != agent.NoticeTest || n.Op != "" {
		t.Errorf("sent %+v", n)
	}
	code, out, errOut = run(t, "agent", "notify", "test", "ci", "--json")
	var n agent.Notice
	if err := json.Unmarshal([]byte(out), &n); code != ExitOK || err != nil || n.ID != (<-got).ID {
		t.Errorf("--json = %d, %v\n%s%s", code, err, out, errOut)
	}
	if code, _, errOut = run(t, "agent", "notify", "test", "ci", "-n"); code != ExitOK || len(got) != 0 ||
		!strings.Contains(errOut, "отправить пробное оповещение ci (http)") {
		t.Errorf("-n = %d, sent %d\n%s", code, len(got), errOut)
	}
	for _, tc := range []struct {
		name string
		code int
		want string
	}{
		{"gone", ExitError, "оповещение gone не доставлено: получатель ответил 404"},
		{"off", ExitError, "оповещение off не доставлено: url: нет переменной окружения NO_SUCH_URL"},
		{"crm", ExitNotFound, "нет получателя crm (notify: ci, gone, off)"},
	} {
		if code, _, errOut = run(t, "agent", "notify", "test", tc.name); code != tc.code || !strings.Contains(errOut, tc.want) {
			t.Errorf("%s = %d\n%s", tc.name, code, errOut)
		}
	}
	code, out, _ = run(t, "agent", "doctor")
	if want := "внимание\tпароли\tnotify off, url: "; !strings.Contains(out, want) {
		t.Errorf("doctor = %d, no %q in\n%s", code, want, out)
	}
	path := filepath.Join(s.agentDir, agent.ConfigFile)
	if err := os.WriteFile(path, []byte("allow-from: [127.0.0.1]\nnotify: {ci: {type: mail}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut = run(t, "agent", "notify", "test", "ci"); code != ExitError || !strings.Contains(errOut, "notify ci: неизвестный type") {
		t.Errorf("wrong settings = %d\n%s", code, errOut)
	}
}
