// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/assanoff/one/agent"
)

// wire is the network between one and an agent, which a test cuts and mends.
type wire struct {
	addr string

	mu    sync.Mutex
	to    string // the agent
	ln    net.Listener
	conns []net.Conn
}

func newWire(t *testing.T, to string) *wire {
	t.Helper()
	w := &wire{to: to, addr: "127.0.0.1:0"}
	w.mend(t)
	w.addr = w.ln.Addr().String()
	t.Cleanup(w.cut)
	return w
}

func (w *wire) cut() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ln != nil {
		_ = w.ln.Close()
	}
	for _, c := range w.conns {
		_ = c.Close()
	}
	w.ln, w.conns = nil, nil
}

func (w *wire) mend(t *testing.T) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", w.addr)
	if err != nil {
		t.Error(err)
		return
	}
	w.mu.Lock()
	w.ln = ln
	w.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			w.mu.Lock()
			up, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", w.to)
			if err != nil || w.ln != ln {
				_ = c.Close()
			} else {
				w.conns = append(w.conns, c, up)
				go pipe(c, up)
				go pipe(up, c)
			}
			w.mu.Unlock()
		}
	}()
}

func pipe(to, from net.Conn) {
	_, _ = io.Copy(to, from)
	_ = to.Close()
	_ = from.Close()
}

// used waits until somebody is connected through the wire.
func (w *wire) used(t *testing.T) {
	t.Helper()
	for range 100 {
		w.mu.Lock()
		n := len(w.conns)
		w.mu.Unlock()
		if n > 0 {
			time.Sleep(200 * time.Millisecond) // for the log to be asked for
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("nobody is connected")
}

// wired is a stand that one reaches through a wire.
func wired(t *testing.T) (*stand, *wire) {
	t.Helper()
	s := newStand(t)
	w := newWire(t, s.srv.Listener.Addr().String())
	file := filepath.Join(s.home, "one.yaml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text = bytes.Replace(text, []byte(s.srv.URL), []byte("https://"+w.addr), 1)
	if err := os.WriteFile(file, text, 0o644); err != nil {
		t.Fatal(err)
	}
	s.set(t, "shop-test", conf(catalog("1")))
	return s, w
}

// TestJobWaitLostLink: a link that breaks off says nothing of the operation,
// so one job wait does not fail by it.
func TestJobWaitLostLink(t *testing.T) {
	const (
		again = "подключаюсь снова, не дольше "
		back  = "связь с агентом loc восстановлена"
	)
	s, w := wired(t)
	for _, tc := range []struct {
		name  string
		limit string // link-wait
		args  string
		off   bool // cut before the command starts
		then  func(free func())
		code  int
		says  []string
		not   string
	}{
		{
			name: "mended", limit: "1m", code: ExitOK, says: []string{again + "1m0s (link-wait)", back, "выполнено за"},
			then: func(free func()) {
				free()
				time.Sleep(700 * time.Millisecond) // the first tries fail
				w.mend(t)
			},
		},
		{
			name: "mended before the end", limit: "1m", code: ExitOK, says: []string{again, back, "выполнено за"},
			then: func(free func()) {
				w.mend(t)
				time.Sleep(time.Second)
				free()
			},
		},
		{
			name: "not there at first", limit: "1m", off: true, code: ExitOK, says: []string{again, back, "выполнено за"},
			then: func(free func()) {
				free()
				w.mend(t)
			},
		},
		{
			name: "for good", limit: "1s", code: ExitWaited,
			says: []string{again, "итог операции неизвестен: связи с агентом нет дольше 1s (link-wait): агент loc: ", "ее итог: one job wait op_"}, not: back,
		},
		{
			name: "never there", limit: "1s", off: true, code: ExitWaited,
			says: []string{again, "итог операции неизвестен: связи с агентом нет дольше 1s (link-wait): агент loc: "}, not: back,
		},
		{
			name: "for good, JSON", limit: "1s", args: "--json", code: ExitWaited,
			says: []string{`"code":"UNKNOWN","exit_code":124`}, not: back,
		},
		{
			name: "--for is over", limit: "1m", args: "--for 1200ms", code: ExitWaited,
			says: []string{again, "итог операции неизвестен: связи с агентом нет, ждали 1.2s (--for): агент loc: "}, not: "еще идет",
		},
		{
			name: "--for is over, never there", limit: "1m", args: "--for 300ms", off: true, code: ExitWaited,
			says: []string{"итог операции неизвестен: связи с агентом нет, ждали 300ms (--for): агент loc: "},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ONE_LINK_WAIT", tc.limit)
			free := s.hold(t, "shop-test")
			id := detached(t, "cfg", "dump", "-b", "shop-test")
			w.cut()
			if !tc.off {
				w.mend(t)
			}
			var wg sync.WaitGroup
			wg.Go(func() {
				if !tc.off {
					w.used(t)
					w.cut()
				}
				if tc.then != nil {
					time.Sleep(100 * time.Millisecond)
					tc.then(free)
				}
			})
			start := time.Now()
			code, out, errOut := run(t, append([]string{"job", "wait", id}, strings.Fields(tc.args)...)...)
			took := time.Since(start)
			wg.Wait()
			if code != tc.code || out != "" || tc.not != "" && strings.Contains(errOut, tc.not) || took > 10*time.Second {
				t.Errorf("job wait = %d %q in %s, want %d without %q\n%s", code, out, took, tc.code, tc.not, errOut)
			}
			for _, want := range tc.says {
				if strings.Count(errOut, want) != 1 {
					t.Errorf("%q is there %d times\n%s", want, strings.Count(errOut, want), errOut)
				}
			}
			free()
			w.cut()
			w.mend(t)
			run(t, "job", "wait", id) // the base is free again
		})
	}
}

// TestBusyLostLink: while the operation in the way is waited for the link may
// break off too; without it for good nothing has begun, so its outcome is known.
func TestBusyLostLink(t *testing.T) {
	s, w := wired(t)
	for _, tc := range []struct {
		limit string // link-wait
		mend  bool
		code  int
		says  string
	}{
		{"1m", true, ExitOK, "связь с агентом loc восстановлена"},
		{"1s", false, ExitError, "операция на базе shop-test не начата: "},
	} {
		t.Setenv("ONE_LINK_WAIT", tc.limit)
		free := s.hold(t, "shop-test")
		id := detached(t, "cfg", "dump", "-b", "shop-test")
		w.cut()
		w.mend(t)
		var wg sync.WaitGroup
		wg.Go(func() {
			w.used(t)
			w.cut()
			if tc.mend {
				free()
				w.mend(t)
			}
		})
		code, _, errOut := run(t, "cfg", "rollback", "-b", "shop-test")
		wg.Wait()
		if code != tc.code || !strings.Contains(errOut, "операция "+id) || !strings.Contains(errOut, tc.says) {
			t.Errorf("link-wait %s: %d, want %d and %q\n%s", tc.limit, code, tc.code, tc.says, errOut)
		}
		free()
		w.cut()
		w.mend(t)
		run(t, "job", "wait", id)
	}
}

// TestJobWaitAnswered: what the agent answers after a break is the end of the
// wait: it does not know the operation, or takes the key no more.
func TestJobWaitAnswered(t *testing.T) {
	s, w := wired(t)
	t.Setenv("ONE_LINK_WAIT", "1m")
	s.hold(t, "shop-test")
	id := detached(t, "cfg", "dump", "-b", "shop-test")

	wait := func(then func()) (int, string, time.Duration) {
		t.Helper()
		var wg sync.WaitGroup
		wg.Go(func() {
			w.used(t)
			w.cut()
			then()
			w.mend(t)
		})
		start := time.Now()
		code, _, errOut := run(t, "job", "wait", id)
		wg.Wait()
		w.cut()
		w.mend(t)
		return code, errOut, time.Since(start)
	}

	code, errOut, took := wait(func() {
		if code, _, errOut := run(t, "agent", "user", "revoke", "dev"); code != ExitOK {
			t.Error(errOut)
		}
	})
	if code != ExitRefused || !strings.Contains(errOut, "ключ неверен, отозван или истек") || took > 5*time.Second {
		t.Errorf("a key that was revoked = %d in %s\n%s", code, took, errOut)
	}
	if code, _, errOut = run(t, "job", "wait", id); code != ExitRefused || strings.Contains(errOut, "подключаюсь") {
		t.Errorf("a key that is not good from the start = %d\n%s", code, errOut)
	}
	s.key(t, "dev2", "read")

	cfg, err := agent.LoadConfig(s.agentDir)
	if err != nil {
		t.Fatal(err)
	}
	anew := httptest.NewTLSServer(agent.New(cfg, "test", nil).Handler())
	t.Cleanup(anew.Close)
	code, errOut, _ = wait(func() {
		w.mu.Lock()
		w.to = anew.Listener.Addr().String()
		w.mu.Unlock()
	})
	if code != ExitNotFound || !strings.Contains(errOut, "нет операции "+id+" (агент loc): агент помнит операции") ||
		strings.Contains(errOut, "этим не прервана") {
		t.Errorf("an agent started again = %d\n%s", code, errOut)
	}

	w.cut()
	start := time.Now()
	if code, errOut = stopped(t, "job", "wait", id); code != ExitInterrupt || time.Since(start) > 5*time.Second {
		t.Errorf("Ctrl-C without a link = %d in %s\n%s", code, time.Since(start), errOut)
	}
}

// TestJobLogResumed: the log goes on after a break from where it stopped,
// whoever cut it: the network, or somebody between who ends it as if it were
// whole.
func TestJobLogResumed(t *testing.T) {
	h := emptyHome(t)
	const whole = "==> раз\n==> два\n==> три\n"
	var n atomic.Int64 // the logs asked for
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ops/op_1", func(w http.ResponseWriter, _ *http.Request) {
		if n.Load() < 3 {
			_, _ = io.WriteString(w, `{"id": "op_1", "state": "running"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id": "op_1", "state": "done", "finished_at": "2026-12-30T10:00:00Z"}`)
	})
	mux.HandleFunc("GET /v1/ops/op_1/log", func(w http.ResponseWriter, _ *http.Request) {
		switch n.Add(1) {
		case 1:
			_, _ = io.WriteString(w, whole[:10])
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		case 2:
			_, _ = io.WriteString(w, whole[:20])
		default:
			_, _ = io.WriteString(w, whole)
		}
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	settings(t, h, `agents:
  loc: {url: "`+srv.URL+`", fingerprint: "`+agent.Fingerprint(srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
`)
	t.Setenv("LOC_KEY", "one_x")
	code, out, errOut := run(t, "job", "log", "op_1", "-f")
	if code != ExitOK || out != whole || strings.Count(errOut, "подключаюсь снова") != 2 || !strings.Contains(errOut, "op_1: done") {
		t.Errorf("job log -f = %d %q\n%s", code, out, errOut)
	}
}

// TestResumedWriter: whatever the pieces, nothing comes twice, and an error
// of the writer is told from one of the link.
func TestResumedWriter(t *testing.T) {
	var got bytes.Buffer
	r := &resumed{w: &got}
	for _, pieces := range [][]string{{"ab", "c"}, {"a", "bcd"}, {"abcd"}, {"abc", "def"}} {
		w := r.again()
		for _, p := range pieces {
			if n, err := io.WriteString(w, p); n != len(p) || err != nil {
				t.Errorf("%q: %d, %v", p, n, err)
			}
		}
	}
	if got.String() != "abcdef" {
		t.Errorf("got %q", got.String())
	}
	pr, pw := io.Pipe()
	_ = pr.Close()
	r = &resumed{w: pw}
	if _, err := io.WriteString(r.again(), "x"); err == nil || r.err == nil {
		t.Errorf("a pipe nobody reads: %v, %v", err, r.err)
	}
}
