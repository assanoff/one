// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/platform"
)

// TestEnterpriseRunRights: a processor is uploaded and run with the rights
// of enterprise.run; on prod never, whatever the key may and the agent
// allows.
func TestEnterpriseRunRights(t *testing.T) {
	ta := newTestAgent(t)
	ta.s.cfg.AllowProdWrites = true
	key, err := ta.s.users.Add(t.Context(), "root", []string{ScopeRead, ScopeAct, ScopeProdAct}, []string{"*"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ta.keys["root"] = key
	put := func(user, name string) (int, string) {
		req := httptest.NewRequest("PUT", "/v1/files/"+url.PathEscape(name), strings.NewReader("epf"))
		req.Header.Set("Authorization", "Bearer "+ta.keys[user])
		w := httptest.NewRecorder()
		ta.h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	for _, tc := range []struct {
		user, name string
		status     int
	}{
		{"reader", "shop-one-run-1.epf", 403},
		{"admin", "shop-one-run-1.txt", 400},
		{"admin", "shop-one-run-1.epf", 201},
		{"admin", "shop-one-run-2.ERF", 201},
		{"admin", "shop-prod-run-1.epf", 403},
		{"root", "shop-prod-run-1.epf", 403},
	} {
		if status, body := put(tc.user, tc.name); status != tc.status {
			t.Errorf("PUT %s by %s = %d, want %d: %s", tc.name, tc.user, status, tc.status, body)
		}
	}
	if status, body := put("admin", "shop-one-load-1.cf"); status != 201 {
		t.Fatalf("PUT a .cf = %d: %s", status, body)
	}
	for _, tc := range []struct {
		user, body string
		status     int
		code       string
	}{
		{"admin", `{"op": "enterprise.run", "base": "shop-one"}`, 400, "USAGE"},
		{"admin", `{"op": "enterprise.run", "base": "shop-one", "args": {"command": "  "}}`, 400, "USAGE"},
		{"admin", `{"op": "enterprise.run", "base": "shop-one", "args": {"file": "shop-one-load-1.cf"}}`, 400, "USAGE"},
		{"admin", `{"op": "enterprise.run", "base": "shop-one", "args": {"file": "shop-one-nope.epf"}}`, 404, "NOT_FOUND"},
		{"admin", `{"op": "enterprise.run", "base": "shop-one", "args": {"command": "x", "timeout": "3h"}}`, 400, "USAGE"},
		{"admin", `{"op": "enterprise.run", "base": "shop-one", "args": {"command": "x", "debug": true}}`, 400, "USAGE"},
		{"reader", `{"op": "enterprise.run", "base": "shop-one", "args": {"command": "x"}}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "enterprise.run", "base": "shop-prod", "args": {"command": "x"}}`, 403, "FORBIDDEN"},
		{"root", `{"op": "enterprise.run", "base": "shop-prod", "args": {"command": "x"}}`, 403, "FORBIDDEN"},
		{"admin", `{"op": "cfg.load", "base": "shop-one", "args": {"file": "shop-one-run-1.epf"}}`, 400, "USAGE"},
	} {
		if status, code, w := ta.do(t, tc.user, "POST", "/v1/ops", tc.body); status != tc.status || code != tc.code {
			t.Errorf("%s %s = %d %s, want %d %s: %s", tc.user, tc.body, status, code, tc.status, tc.code, w.Body)
		}
	}
	v, err := parseRun(ta.s, OpRequest{Op: "enterprise.run", Base: "shop-one", Args: map[string]any{
		"command": "П", "file": "shop-one-run-1.epf", "jobs": "true", "timeout": "15m",
	}})
	r, _ := v.(runArgs)
	if err != nil || r.command != "П" || !r.jobs || r.timeout != 15*time.Minute ||
		r.path != filepath.Join(ta.s.cfg.Dir, FilesDir, "shop-one-run-1.epf") {
		t.Errorf("parseRun = %+v, %v", v, err)
	}
	if v, _ := parseRun(ta.s, OpRequest{Op: "enterprise.run", Args: map[string]any{"command": "x"}}); v.(runArgs).timeout != maxRun {
		t.Errorf("the default timeout: %+v", v)
	}
}

// TestEnterpriseRun runs the client with a fake 1cv8: the options it is
// given, and its log as the result.
func TestEnterpriseRun(t *testing.T) {
	ta := newTestAgent(t)
	var got []string
	r := &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
		got = args
		out := args[slices.Index(args, "/Out")+1]
		return os.WriteFile(out, []byte("\ufeffобработчики выполнены\r\n\r\nготово\r\n"), 0o600)
	}}
	op := &Op{ID: "op_1", Op: "enterprise.run", Base: "shop-one", log: newOpLog(), args: runArgs{
		command: "ЗапуститьОбновление;Завершить", timeout: time.Minute,
	}}
	if err := enterpriseRun(t.Context(), ta.s, op, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]string{
		{"ENTERPRISE", "/F", `C:\nowhere\shop-one`},
		{"/DisableStartupDialogs", "/DisableStartupMessages"},
		{"/AllowExecuteScheduledJobs", "-Off", "/C", "ЗапуститьОбновление;Завершить"},
	} {
		if i := slices.Index(got, want[0]); i < 0 || !slices.Equal(got[i:min(i+len(want), len(got))], want) {
			t.Errorf("1cv8 %q lacks %q", got, want)
		}
	}
	if r.Timeout != time.Minute {
		t.Errorf("timeout %s", r.Timeout)
	}
	res, ok := op.Result.(*platform.RunResult)
	if !ok || !slices.Equal(res.Messages, []string{"обработчики выполнены", "готово"}) {
		t.Errorf("result = %#v", op.Result)
	}
}
