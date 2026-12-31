// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/agent"
)

// fakeAgent is an agent that does what it is told at once and finds nothing,
// with shop-one, shop-prod and shop-test on it in the configuration of the test. The
// func it returns gives the operations started since the last call.
func fakeAgent(t *testing.T) func() []string {
	t.Helper()
	h := emptyHome(t)
	var ops []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/ops", func(w http.ResponseWriter, r *http.Request) {
		var req agent.OpRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		ops = append(ops, req.Op+" "+req.Base)
		_, _ = io.WriteString(w, `{"id": "op_1", "state": "running"}`)
	})
	mux.HandleFunc("GET /v1/ops/op_1/log", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /v1/ops/op_1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id": "op_1", "state": "done", "result": {}}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") })
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	file := filepath.Join(h, "one.yaml")
	if err := os.WriteFile(file, []byte(`agents:
  loc: {url: "`+srv.URL+`", fingerprint: "`+agent.Fingerprint(srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
bases:
  shop-one: {agent: loc, role: dev}
  shop-prod: {agent: loc, role: prod}
  shop-test: {agent: loc, role: data}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", file)
	t.Setenv("LOC_KEY", "one_x")
	t.Chdir(filepath.Join(h, "conf", "shop"))
	return func() []string {
		was := ops
		ops = nil
		return was
	}
}

// TestClusterProd: what throws people out of a base or keeps them out names
// the base, and takes --allow-prod on prod, but not for a plan; the list of
// sessions only reads.
func TestClusterProd(t *testing.T) {
	ops := fakeAgent(t)
	for cmd, op := range map[string]string{
		"cluster lock": "cluster.lock", "cluster unlock": "cluster.unlock",
		"cluster session kill --yes": "cluster.session.terminate",
	} {
		for _, tc := range []struct {
			flags string
			code  int
			ops   []string
			says  string
		}{
			{"", ExitUsage, nil, "не названа база: нужен -b <база>\nвызов: one " + strings.TrimSuffix(cmd, " --yes") + " -b <база>"},
			{"--allow-prod", ExitUsage, nil, "не названа база"},
			{"-b shop-prod", ExitRefused, nil, "база shop-prod рабочая (role: prod): "},
			{"-b shop-prod -n", ExitOK, []string{op + " shop-prod"}, "==> план: агент loc: " + op + " shop-prod"},
			{"-b shop-prod --allow-prod", ExitOK, []string{op + " shop-prod"}, ""},
			{"-b shop-prod --allow-prod -n", ExitOK, []string{op + " shop-prod"}, ""},
			{"-b shop-test", ExitOK, []string{op + " shop-test"}, ""},
		} {
			code, _, stderr := run(t, strings.Fields(cmd+" "+tc.flags)...)
			if got := ops(); code != tc.code || !slices.Equal(got, tc.ops) || !strings.Contains(stderr, tc.says) {
				t.Errorf("one %s %s: exit %d, want %d; operations %q, want %q\n%s", cmd, tc.flags, code, tc.code, got, tc.ops, stderr)
			}
		}
	}
	if code, _, stderr := run(t, "cluster", "session", "list"); code != ExitOK {
		t.Errorf("the sessions of the project's prod base: exit %d\n%s", code, stderr)
	}
}

// TestDumpDeleted: what cfg.dump made is deleted on the agent also when the
// download breaks off and after Ctrl-C, and no part of it stays here.
func TestDumpDeleted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files string // what the agent answers for the file
		stop  bool   // Ctrl-C while the dump runs
		code  int
	}{
		{"whole", "0123456789", false, ExitOK},
		{"broken off", "0123", false, ExitError},
		{"stopped", "0123456789", true, ExitInterrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := emptyHome(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var calls []string
			cancelled := false
			mux := http.NewServeMux()
			mux.HandleFunc("POST /v1/ops", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"id": "op_1", "state": "running"}`)
			})
			mux.HandleFunc("GET /v1/ops/op_1/log", func(_ http.ResponseWriter, r *http.Request) {
				if tc.stop && !cancelled {
					stop()
					<-r.Context().Done()
				}
			})
			mux.HandleFunc("DELETE /v1/ops/op_1", func(http.ResponseWriter, *http.Request) {
				cancelled = true
			})
			mux.HandleFunc("GET /v1/ops/op_1", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"id": "op_1", "state": "done", "finished": "2026-12-27T10:00:00Z", "files": ["shop-prod-1.cf"]}`)
			})
			mux.HandleFunc("GET /v1/files/shop-prod-1.cf", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "10")
				_, _ = io.WriteString(w, tc.files)
			})
			mux.HandleFunc("DELETE /v1/files/", func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.URL.Path)
				w.WriteHeader(http.StatusNoContent)
			})
			srv := httptest.NewTLSServer(mux)
			t.Cleanup(srv.Close)
			file := filepath.Join(h, "one.yaml")
			if err := os.WriteFile(file, []byte(`agents:
  loc: {url: "`+srv.URL+`", fingerprint: "`+agent.Fingerprint(srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
bases:
  shop-prod: {agent: loc, role: prod}
`), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ONE_CONFIG", file)
			t.Setenv("LOC_KEY", "one_x")

			var errOut bytes.Buffer
			root, args := NewRootCmd(), []string{"cfg", "dump", filepath.Join(h, "x.cf"), "-b", "shop-prod"}
			root.SetOut(io.Discard)
			root.SetErr(&errOut)
			root.SetArgs(args)
			c, err := root.ExecuteContextC(ctx)
			if code := Report(c, err, args); code != tc.code {
				t.Errorf("exit %d, want %d: %s", code, tc.code, &errOut)
			}
			if !slices.Equal(calls, []string{"/v1/files/shop-prod-1.cf"}) {
				t.Errorf("deleted on the agent: %q", calls)
			}
			want := 0
			if tc.code == ExitOK {
				want = 1
			}
			if left, _ := filepath.Glob(filepath.Join(h, "x.cf*")); len(left) != want {
				t.Errorf("here: %q", left)
			}
		})
	}
}
