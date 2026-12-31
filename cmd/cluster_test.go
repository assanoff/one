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

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
)

// fakeAgent is an agent that does what it is told at once and finds nothing,
// with one catalog in the bases, a processor and a report of one name, and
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
	mux.HandleFunc("GET /v1/data/{base}/describe", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		if !slices.Contains([]string{"Справочник.Товары", "Обработка.Обмен", "Отчет.Обмен"}, name) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "нет объекта"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"full_name": name})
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
		"base lock": "cluster.lock", "base unlock": "cluster.unlock",
		"session kill --yes": "cluster.session.terminate",
	} {
		for _, tc := range []struct {
			flags string
			code  int
			ops   []string
			says  string
		}{
			{"", ExitUsage, nil, "не названа база\nвызов: one " + strings.TrimSuffix(cmd, " --yes") + " <база>"},
			{"--allow-prod", ExitUsage, nil, "не названа база"},
			{"shop-prod", ExitRefused, nil, "база shop-prod рабочая (role: prod): "},
			{"shop-prod -n", ExitOK, []string{op + " shop-prod"}, "==> план: агент loc: " + op + " shop-prod"},
			{"--allow-prod shop-prod", ExitOK, []string{op + " shop-prod"}, ""},
			{"-b shop-prod --allow-prod -n", ExitOK, []string{op + " shop-prod"}, ""},
			{"-b shop-test", ExitOK, []string{op + " shop-test"}, ""},
		} {
			code, _, stderr := run(t, strings.Fields(cmd+" "+tc.flags)...)
			if got := ops(); code != tc.code || !slices.Equal(got, tc.ops) || !strings.Contains(stderr, tc.says) {
				t.Errorf("one %s %s: exit %d, want %d; operations %q, want %q\n%s", cmd, tc.flags, code, tc.code, got, tc.ops, stderr)
			}
		}
	}
	if code, _, stderr := run(t, "base", "lock", "nosuch"); code != ExitNotFound || !strings.Contains(stderr, "нет базы nosuch в ") {
		t.Errorf("a base that is not there: exit %d\n%s", code, stderr)
	}
	if code, _, stderr := run(t, "session", "ls"); code != ExitOK {
		t.Errorf("the sessions of the project's prod base: exit %d\n%s", code, stderr)
	}
}

// TestSessionsAndBase: a session is known by its look, wherever it stands.
func TestSessionsAndBase(t *testing.T) {
	const id = "0b5f0f30-5c1f-4d42-9d1e-2f6a3f3d1c11"
	ids, rest := sessionsAndBase(strings.Fields("12 shop-test " + id + " 1c 15"))
	if !slices.Equal(ids, []string{"12", id, "15"}) || !slices.Equal(rest, []string{"shop-test", "1c"}) {
		t.Errorf("sessions %q, the rest %q", ids, rest)
	}
	fakeAgent(t)
	if code, _, stderr := run(t, "session", "kill", "12", "shop-test", "shop-prod"); code != ExitUsage || !strings.Contains(stderr, "лишний аргумент shop-prod") {
		t.Errorf("two bases: exit %d\n%s", code, stderr)
	}
}

// TestBaseWord: what works on a base takes it as a word or by -b, not both.
func TestBaseWord(t *testing.T) {
	manyBases(t)
	var words []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		if _, ok := c.Annotations[byWord]; !ok || c.Flags().Lookup("base") == nil {
			return
		}
		path := strings.TrimPrefix(c.CommandPath(), "one ")
		words = append(words, path)
		more := []string{"--platform", "none"}
		if path == "base restore" {
			more = append(more, "--from", "x.dt")
		}
		call := append(strings.Fields(path), more...)
		if code, _, stderr := run(t, slices.Concat(call, []string{"data", "-b", "data"})...); code != ExitUsage ||
			!strings.Contains(stderr, "база названа дважды: data и -b data\n") {
			t.Errorf("one %s, twice: exit %d\n%s", path, code, stderr)
		}
		code, out, stderr := run(t, slices.Concat(call, []string{"data"})...)
		if again, same, said := run(t, slices.Concat(call, []string{"-b", "data"})...); again != code || same != out || said != stderr {
			t.Errorf("one %s data: exit %d\n%s%s\nwith -b: exit %d\n%s%s", path, code, out, stderr, again, same, said)
		}
	}
	walk(NewRootCmd())
	want := "push base dump base restore base check base open base lock base unlock session ls session kill"
	if got := strings.Join(words, " "); got != want {
		t.Errorf("by a word: %s\nwant %s", got, want)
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
			root, args := NewRootCmd(), []string{"cfg", "dump", "-o", filepath.Join(h, "x.cf"), "-b", "shop-prod"}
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
