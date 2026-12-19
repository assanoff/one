// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// fakeJournal keeps what the service wrote to the journal.
type fakeJournal struct{ lines []string }

func (j *fakeJournal) Info(eid uint32, msg string) error {
	j.lines = append(j.lines, fmt.Sprintf("info %d %s", eid, msg))
	return nil
}

func (j *fakeJournal) Error(eid uint32, msg string) error {
	j.lines = append(j.lines, fmt.Sprintf("error %d %s", eid, msg))
	return nil
}

// execute runs the handler as the service manager does, sending stop once
// the service runs, and returns the states it reported.
func execute(t *testing.T, h *handler) ([]svc.State, bool, uint32) {
	t.Helper()
	req := make(chan svc.ChangeRequest, 1)
	status := make(chan svc.Status, 10)
	var states []svc.State
	type result struct {
		ssec bool
		code uint32
	}
	res := make(chan result, 1)
	go func() {
		ssec, code := h.Execute(nil, req, status)
		res <- result{ssec, code}
	}()
	for {
		select {
		case st := <-status:
			states = append(states, st.State)
			if st.State == svc.Running {
				req <- svc.ChangeRequest{Cmd: svc.Stop}
			}
		case r := <-res:
			for len(status) > 0 {
				states = append(states, (<-status).State)
			}
			return states, r.ssec, r.code
		case <-time.After(10 * time.Second):
			t.Fatal("the handler hangs")
		}
	}
}

// TestServiceHandler: the service runs only once serve takes requests, and
// the start, the stop and an error go to the journal.
func TestServiceHandler(t *testing.T) {
	j := &fakeJournal{}
	failing := &handler{journal: j, serve: func(context.Context, func(string)) error {
		return errors.New("agent.log: Access is denied")
	}}
	states, ssec, code := execute(t, failing)
	if !slices.Equal(states, []svc.State{svc.StartPending}) || !ssec || code != 1 {
		t.Errorf("a failed start: states %v, exit %v %d", states, ssec, code)
	}
	if want := []string{"error 3 one agent не запустился: agent.log: Access is denied"}; !slices.Equal(j.lines, want) {
		t.Errorf("journal of a failed start: %q", j.lines)
	}

	j = &fakeJournal{}
	working := &handler{journal: j, serve: func(ctx context.Context, ready func(string)) error {
		ready("127.0.0.1:3230")
		ready("127.0.0.1:3230") // once only
		<-ctx.Done()
		return nil
	}}
	states, ssec, code = execute(t, working)
	if !slices.Equal(states, []svc.State{svc.StartPending, svc.Running, svc.StopPending}) || ssec || code != 0 {
		t.Errorf("a stop: states %v, exit %v %d", states, ssec, code)
	}
	if want := []string{"info 1 one agent работает: 127.0.0.1:3230", "info 2 one agent остановлен"}; !slices.Equal(j.lines, want) {
		t.Errorf("journal of a stop: %q", j.lines)
	}

	j = &fakeJournal{}
	broken := &handler{journal: j, serve: func(ctx context.Context, ready func(string)) error {
		ready(":3230")
		<-ctx.Done()
		return errors.New("pool: close")
	}}
	if _, ssec, code = execute(t, broken); !ssec || code != 1 ||
		!slices.Contains(j.lines, "error 3 one agent остановлен с ошибкой: pool: close") {
		t.Errorf("an error after the start: exit %v %d, journal %q", ssec, code, j.lines)
	}

	quiet := &handler{serve: func(context.Context, func(string)) error {
		return errors.New("x")
	}}
	if _, ssec, _ := execute(t, quiet); !ssec {
		t.Error("no journal: the error is lost")
	}
}

// states is a query of the service state that gives these states in turn,
// then the last one forever.
func states(list ...svc.Status) func() (svc.Status, error) {
	return func() (svc.Status, error) {
		st := list[0]
		if len(list) > 1 {
			list = list[1:]
		}
		return st, nil
	}
}

func TestWaitRunning(t *testing.T) {
	pending, running := svc.Status{State: svc.StartPending}, svc.Status{State: svc.Running}
	if err := waitRunning(states(pending, pending, running), time.Second, time.Millisecond); err != nil {
		t.Errorf("a service that runs: %v", err)
	}
	stopped := svc.Status{
		State: svc.Stopped, Win32ExitCode: uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR), ServiceSpecificExitCode: 1,
	}
	if err := waitRunning(states(pending, stopped), time.Second, time.Millisecond); err == nil ||
		!strings.Contains(err.Error(), "код выхода 1") {
		t.Errorf("a service that stopped: %v", err)
	}
	if err := waitRunning(states(pending), 20*time.Millisecond, time.Millisecond); err == nil ||
		!strings.Contains(err.Error(), "запускается") {
		t.Errorf("a service that still starts: %v", err)
	}
	broken := func() (svc.Status, error) {
		return svc.Status{}, windows.ERROR_ACCESS_DENIED
	}
	if err := waitRunning(broken, time.Second, time.Millisecond); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("a query that fails: %v", err)
	}
}

func TestEventLine(t *testing.T) {
	const x = `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System>` +
		`<Provider Name='one-agent'/><EventID Qualifiers='0'>3</EventID><Level>2</Level>` +
		`<TimeCreated SystemTime='2026-12-19T17:48:02.3169265Z'/><Channel>Application</Channel></System>` +
		`<EventData><Data>one agent не запустился: listen :3230: bind: address in use</Data></EventData></Event>`
	got := eventLine(x)
	want := time.Date(2026, 12, 19, 17, 48, 2, 0, time.UTC).Local().Format("2006-01-02 15:04:05") +
		" ошибка: one agent не запустился: listen :3230: bind: address in use"
	if got != want {
		t.Errorf("eventLine = %q, want %q", got, want)
	}
	if eventLine("<not xml") != "" {
		t.Error("a line of no event")
	}
}

// TestJournal reads the journal of Windows: no events of a source no one
// registered. ONE_TEST_JOURNAL_SOURCE names a source that wrote some in the
// last week, to see them read.
func TestJournal(t *testing.T) {
	if lines, err := journal("one-agent-test-no-such-source", time.Now().Add(-time.Hour)); err != nil || len(lines) != 0 {
		t.Errorf("journal of no source = %q, %v", lines, err)
	}
	src := os.Getenv("ONE_TEST_JOURNAL_SOURCE")
	if src == "" {
		t.Skip("ONE_TEST_JOURNAL_SOURCE: a source with events, to read them")
	}
	lines, err := journal(src, time.Now().Add(-7*24*time.Hour))
	if err != nil || len(lines) == 0 {
		t.Fatalf("journal(%s) = %d lines, %v", src, len(lines), err)
	}
	t.Logf("%d events, the last: %s", len(lines), lines[len(lines)-1])
}

func TestStartFailed(t *testing.T) {
	dir := t.TempDir()
	if tail, err := tailLines(filepath.Join(dir, "agent.log"), 15); err == nil {
		t.Errorf("no log: %q", tail)
	}
	var log strings.Builder
	for i := range 20 {
		fmt.Fprintf(&log, "line %d\r\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.log"), []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	tail, err := tailLines(filepath.Join(dir, "agent.log"), 15)
	if err != nil || len(tail) != 15 || tail[0] != "line 5" || tail[14] != "line 19" {
		t.Errorf("tailLines = %q, %v", tail, err)
	}
	if startFailed(nil, time.Now(), dir) != nil {
		t.Error("an error of a service that runs")
	}
	msg := startFailed(errors.New("служба остановилась"), time.Now(), dir).Error()
	for _, want := range []string{
		"служба one-agent установлена, но не работает: служба остановилась",
		"событий этого запуска нет", "line 19", "Start-Service one-agent", "one agent uninstall",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the error lacks %q:\n%s", want, msg)
		}
	}
}
