// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/config"
)

// TestHeard: the window gets a line for a call and two for an operation,
// and none for what a client or a page asks all the time.
func TestHeard(t *testing.T) {
	ta := newTestAgent(t)
	ta.upload(t, "shop-one-1.cf", "cf")
	var mu sync.Mutex
	var got []Event
	ta.s.Heard = func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, e)
	}
	mcp := func(method string) string {
		return `{"jsonrpc": "2.0", "id": 1, "method": "` + method + `", "params": {"name": "none"}}`
	}
	for _, tc := range []struct {
		user, method, target, body string
		what, base, outcome        string // what "": no line
	}{
		{"admin", "GET", "/v1/files/shop-one-1.cf", "", "files", "shop-one", "выполнено: shop-one-1.cf"},
		{"admin", "DELETE", "/v1/files/shop-one-1.cf", "", "DELETE files", "shop-one", "выполнено: shop-one-1.cf"},
		{"admin", "GET", "/v1/bases/shop-prod", "", "bases", "shop-prod", "выполнено"},
		{"reader", "GET", "/v1/bases/shop-prod", "", "bases", "shop-prod", "отказ 403: у ключа reader нет доступа к базе shop-prod"},
		{"", "GET", "/v1/info", "", "info", "", "отказ 401: нужен ключ"},
		{"reader", "POST", "/v1/ops", `{"op": "push", "base": "shop-one"}`, "push", "shop-one", "отказ 403: у ключа reader нет права act"},
		{"admin", "POST", "/mcp/shop-one", mcp("tools/call"), "tools/call none", "shop-one", "отвечено"},
		{"admin", "POST", "/mcp/shop-one", mcp("tools/list"), "", "", ""},
		{"admin", "GET", "/v1/ops", "", "", "", ""},
		{"admin", "GET", "/healthz", "", "", "", ""},
		{"", "GET", "/login", "", "", "", ""},
	} {
		got = nil
		ta.do(t, tc.user, tc.method, tc.target, tc.body)
		if tc.what == "" {
			if len(got) != 0 {
				t.Errorf("%s %s %s: %+v, want no line", tc.method, tc.target, tc.body, got)
			}
			continue
		}
		if len(got) != 1 || got[0].What != tc.what || got[0].Base != tc.base || got[0].User != tc.user ||
			!strings.HasPrefix(got[0].Outcome, tc.outcome) || got[0].Time.IsZero() {
			t.Errorf("%s %s: %+v, want %s %s %s", tc.method, tc.target, got, tc.what, tc.base, tc.outcome)
		}
	}

	got = nil
	_, _, w := ta.do(t, "admin", "POST", "/v1/ops",
		`{"op": "cfg.compare", "base": "shop-one", "preview": true}`)
	if w.Code != 202 {
		t.Fatal(w.Body)
	}
	ta.s.running.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0].What != "cfg.compare -n" || got[0].State != StateRunning ||
		!strings.HasPrefix(got[0].Outcome, "начата op_") || got[1].State == StateRunning || got[1].User != "admin" {
		t.Errorf("the lines of an operation: %+v", got)
	}
}

// TestFinish: an agent told to stop takes no operations and waits for the
// ones under way, until told not to.
func TestFinish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ends  bool // the operation ends by itself
		state string
	}{
		{"waits", true, StateDone},
		{"cut", false, StateRunning},
	} {
		ta := newTestAgent(t)
		ta.s.linger = 0
		op := &Op{ID: "op_1", Op: "push", Base: "shop-one", State: StateRunning}
		if err := ta.s.ops.add(op); err != nil {
			t.Fatal(err)
		}
		ta.s.Stopping = func(_ context.Context, under []Op) <-chan struct{} {
			if len(under) != 1 || under[0].ID != "op_1" {
				t.Errorf("%s: under way %+v", tc.name, under)
			}
			if err := ta.s.ops.add(&Op{Base: "shop-prod"}); !errors.Is(err, config.ErrRefused) {
				t.Errorf("%s: an operation of an agent that stops = %v", tc.name, err)
			}
			now := make(chan struct{})
			if tc.ends {
				ta.s.ops.set(op, func(o *Op) { o.State = StateDone })
			} else {
				close(now)
			}
			return now
		}
		ta.s.finish(t.Context())
		if s := ta.s.ops.view(op).State; s != tc.state {
			t.Errorf("%s: finished with the operation %s", tc.name, s)
		}
	}
}

// TestSweep: only the files older than keep-files go, each with a line in
// the log, and none while an operation runs.
func TestSweep(t *testing.T) {
	ta := newTestAgent(t)
	var log bytes.Buffer
	ta.s.log = slog.New(slog.NewTextHandler(&log, nil))
	now := time.Now()
	for name, days := range map[string]int{
		"shop-one-old.cf": 31, "shop-one-new.cf": 29, ".shop-one-broken.cf.part": 40,
	} {
		path := ta.upload(t, name, "12345")
		if err := os.Chtimes(path, now, now.AddDate(0, 0, -days)); err != nil {
			t.Fatal(err)
		}
	}
	names := func() (out []string) {
		entries, err := os.ReadDir(ta.s.cfg.Path(FilesDir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	ta.s.sweep(now)
	if n := names(); len(n) != 3 {
		t.Errorf("without keep-files left %q", n)
	}
	if f, err := FilesUsage(ta.s.cfg); err != nil || f != (Files{Count: 3, Size: 15, Text: "15 Б"}) {
		t.Errorf("FilesUsage = %+v, %v", f, err)
	}
	ta.s.cfg.Limits.KeepFiles = Age(30 * 24 * time.Hour)
	op := &Op{ID: "op_1", Base: "shop-one", State: StateRunning}
	if err := ta.s.ops.add(op); err != nil {
		t.Fatal(err)
	}
	ta.s.sweep(now)
	if n := names(); len(n) != 3 {
		t.Errorf("while an operation runs left %q", n)
	}
	ta.s.ops.set(op, func(o *Op) { o.State = StateDone })
	ta.s.sweep(now)
	if n := names(); !slices.Equal(n, []string{"shop-one-new.cf"}) {
		t.Errorf("left %q", n)
	}
	if s := log.String(); strings.Count(s, "file deleted") != 2 || !strings.Contains(s, "file=shop-one-old.cf size=5") {
		t.Errorf("the log of it:\n%s", s)
	}
}

func TestAge(t *testing.T) {
	const day = 24 * time.Hour
	for in, want := range map[string]time.Duration{
		"0": 0, "0s": 0, "30d": 30 * day, "720h": 30 * day, "90m": 90 * time.Minute, "999999999999d": maxDays * day,
		"30": -1, "-1h": -1, "-3d": -1, "месяц": -1, "d": -1,
	} {
		var l Limits
		err := yaml.Unmarshal([]byte("keep-files: "+in), &l)
		if (err == nil) != (want >= 0) || err == nil && time.Duration(l.KeepFiles) != want {
			t.Errorf("keep-files: %s = %s, %v", in, l.KeepFiles, err)
		}
	}
	for a, want := range map[Age]string{0: "0s", Age(30 * day): "30d", Age(36 * time.Hour): "36h0m0s"} {
		if a.String() != want {
			t.Errorf("%d = %s, want %s", a, a, want)
		}
	}
}
