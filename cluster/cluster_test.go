// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cluster

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/com"
	"github.com/assanoff/one/config"
)

var testSessions = []Session{
	{ID: "shop:3", Number: 3, Infobase: "shop", User: "Иванов И.И.", App: "1CV8C"},
	{ID: "shop:4", Number: 4, Infobase: "shop", User: "Обмен", App: "BackgroundJob"},
	{ID: "shop:5", Number: 5, Infobase: "shop", App: "SrvrConsole"},
}

// fake is an administration whose sessions list gives; the methods a test
// does not set panic, the way a bug in a COM call does.
type fake struct {
	Admin
	sessions func() []Session
	end      func(Session, string) error
	base     Infobase
	closed   int
}

func (f *fake) dial(Options) (Admin, error) { return f, nil }

func (f *fake) Close() { f.closed++ }

func (f *fake) Infobases() ([]string, error) {
	return []string{"Shop", "crm"}, nil
}

func (f *fake) Sessions(string) ([]Session, error) {
	return f.sessions(), nil
}

func (f *fake) End(s Session, message string) error {
	return f.end(s, message)
}

func (f *fake) Change(_ string, _ Auth, set func(*Infobase)) error {
	set(&f.base)
	return nil
}

func newClient(f *fake) *Client {
	return New(Options{Dial: f.dial, Pause: time.Millisecond})
}

// TestVisit: a visit is closed whatever it came to, a panic in a COM call
// is an error, and a server that does not answer is one too, not a hang.
func TestVisit(t *testing.T) {
	f := &fake{}
	c := newClient(f)
	if n, err := c.Infobase(t.Context(), "SHOP"); err != nil || n != "Shop" {
		t.Errorf("Infobase = %q, %v", n, err)
	}
	if _, err := c.Infobase(t.Context(), "gone"); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("a base that is not there = %v", err)
	}
	if _, err := c.Processes(t.Context()); err == nil || !strings.Contains(err.Error(), "сбой в вызове COM") {
		t.Errorf("a panic in a call = %v", err)
	}
	if f.closed != 3 {
		t.Errorf("closed %d times of 3", f.closed)
	}

	stuck, release := make(chan struct{}), make(chan struct{})
	c = New(Options{Agent: "srv:1540", Dial: func(Options) (Admin, error) {
		close(stuck)
		<-release
		return f, nil
	}})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := c.Infobases(ctx)
	if err == nil || !strings.Contains(err.Error(), "srv:1540 не ответил") {
		t.Errorf("a server that hangs = %v", err)
	}
	<-stuck
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if _, err := c.Infobases(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled call behind the one that hangs = %v", err)
	}
	close(release)
}

// TestLock: a lock is all of what was asked, the hours of an earlier one
// do not stay; the scheduled jobs change only when named.
func TestLock(t *testing.T) {
	at := time.Date(2026, 12, 19, 22, 0, 0, 0, time.Local)
	f := &fake{base: Infobase{Name: "shop", From: at, To: at.Add(time.Hour), Code: "old"}}
	c := newClient(f)
	ctx, lock := t.Context(), func(l Lock) error {
		return c.Lock(t.Context(), "shop", Auth{}, l)
	}
	for _, tc := range []struct {
		name string
		err  func() error
		want Infobase
	}{
		{
			"lock", func() error { return lock(Lock{Message: "Обновление"}) },
			Infobase{Name: "shop", SessionsDeny: true, Message: "Обновление"},
		},
		{
			"with the jobs",
			func() error {
				return lock(Lock{Code: "c1", From: at, Jobs: true})
			},
			Infobase{Name: "shop", SessionsDeny: true, JobsDeny: true, Code: "c1", From: at},
		},
		{
			"unlock",
			func() error { return c.Unlock(ctx, "shop", Auth{}, false) },
			Infobase{Name: "shop", JobsDeny: true, Code: "c1", From: at},
		},
		{
			"and the jobs",
			func() error { return c.Unlock(ctx, "shop", Auth{}, true) },
			Infobase{Name: "shop", Code: "c1", From: at},
		},
	} {
		if err := tc.err(); err != nil || f.base != tc.want {
			t.Errorf("%s = %+v, %v, want %+v", tc.name, f.base, err, tc.want)
		}
	}
}

func TestPick(t *testing.T) {
	for _, tc := range []struct {
		ids, apps []string
		want      []int
	}{
		{nil, nil, []int{3, 4}}, // the console stays
		{nil, []string{"backgroundjob"}, []int{4}},
		{[]string{"5"}, nil, []int{5}}, // named: even the console
		{[]string{"shop:3"}, nil, []int{3}},
	} {
		var got []int
		for _, s := range testSessions {
			if Pick(tc.ids, tc.apps)(s) {
				got = append(got, s.Number)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("Pick(%v, %v) = %v, want %v", tc.ids, tc.apps, got, tc.want)
		}
	}
}

func TestTerminate(t *testing.T) {
	// Session 3 ends at the first try; session 4, a background job, comes
	// back in the second round and ends then; the console stays.
	reads := 0
	var tried []int
	f := &fake{sessions: func() []Session {
		reads++
		return testSessions[min(reads, 3)-1:]
	}, end: func(s Session, message string) error {
		if message != "Обновление" {
			t.Errorf("the message of %d = %q", s.Number, message)
		}
		tried = append(tried, s.Number)
		return nil
	}}
	res, err := newClient(f).Terminate(t.Context(), "shop", Pick(nil, nil), "Обновление")
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, s := range res.Ended {
		got = append(got, s.Number)
	}
	if !slices.Equal(got, []int{3, 4}) || len(res.Left) != 0 || !slices.Equal(tried, []int{3, 4, 4}) {
		t.Errorf("ended %v, left %+v, tried %v", got, res.Left, tried)
	}

	// A session that never ends is reported after three rounds, with why.
	tried = nil
	f = &fake{end: func(s Session, _ string) error {
		tried = append(tried, s.Number)
		return errors.New("сеанс занят")
	}}
	f.sessions = func() []Session { return testSessions }
	res, err = newClient(f).Terminate(t.Context(), "shop", Pick([]string{"3"}, nil), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Ended) != 0 || len(res.Left) != 1 || res.Left[0].Number != 3 || len(tried) != rounds ||
		len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "сеанс занят") {
		t.Errorf("stubborn session: %+v, tried %v", res, tried)
	}
}

func TestPickCluster(t *testing.T) {
	two := []string{"Локальный кластер", "Второй кластер"}
	for _, tc := range []struct {
		name  string
		names []string
		want  int
		err   error
	}{
		{"", two[:1], 0, nil},
		{"", nil, 0, config.ErrNotFound},
		{"", two, 0, config.ErrRefused},
		{"второй кластер", two, 1, nil},
		{"третий", two, 0, config.ErrNotFound},
	} {
		if i, err := pickCluster(Options{Cluster: tc.name}, tc.names); i != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("pickCluster(%q, %q) = %d, %v", tc.name, tc.names, i, err)
		}
	}
}

func TestServerError(t *testing.T) {
	for in, want := range map[string]string{
		"server_addr=tcp://srv:1540 descr=[::1]:1540:10061(0x0000274D): refused. ;\n127.0.0.1:1540:10061: refused. ;\n line=1068 file=src\\a.cpp": "[::1]:1540:10061(0x0000274D): refused.",
		"descr=Сервер недоступен line=715 file=src\\b.cpp":                                                                                        "Сервер недоступен",
		"Различаются версии клиента и сервера":                                                                                                    "Различаются версии клиента и сервера",
	} {
		if got := serverError(in); got != want {
			t.Errorf("serverError(%q) = %q, want %q", in, got, want)
		}
	}
}

// object is the properties of a COM object, as go-ole gives their values.
func object(values map[string]any) *props {
	return &props{get: func(name string) (any, error) {
		v, ok := values[name]
		if !ok {
			return nil, &com.Error{Name: name, Err: ole.NewError(0x80020006)}
		}
		if err, ok := v.(error); ok {
			return nil, err
		}
		return v, nil
	}}
}

// TestRead: the properties as the connector of 8.3.27 gives them; one that
// another version does not have is empty, another failure is an error.
func TestRead(t *testing.T) {
	at := time.Date(2026, 12, 19, 9, 15, 23, 0, time.UTC) // 1C's local time, which go-ole takes for UTC
	local := time.Date(2026, 12, 19, 9, 15, 23, 0, time.Local)
	empty := time.Date(100, 1, 1, 0, 0, 0, 0, time.UTC)
	s := readSession(object(map[string]any{
		"SessionID": int32(3), "userName": "Иванов", "AppID": "1CV8C", "Host": "PC1",
		"StartedAt": at, "LastActiveAt": empty, "Hibernate": true,
		"blockedByDBMS": uint32(17), "blockedByLS": uint32(0), "MemoryCurrent": uint64(math.MaxUint64), // -1
		"infoBase.Name": "shop", "process.HostName": "srv", "process.MainPort": int32(1560),
		"connection.ConnID": int32(12),
	}))
	if want := (Session{
		ID: "shop:3", Number: 3, Infobase: "shop", Connection: "12", Process: "srv:1560",
		User: "Иванов", App: "1CV8C", Host: "PC1", Started: local, Hibernate: true,
		BlockedByDBMS: 17, MemoryCurrent: -1,
	}); s != want {
		t.Errorf("session = %+v, want %+v", s, want)
	}
	c := readConnection(object(map[string]any{
		"ConnID": int32(12), "Application": "1CV8C", "ConnectedAt": at, "SessionID": int32(3), "infoBase.Name": "shop",
	}))
	if want := (Connection{ID: "12", Number: 12, Infobase: "shop", App: "1CV8C", Connected: local, Session: 3}); c != want {
		t.Errorf("connection = %+v, want %+v", c, want)
	}
	p := readProcess(object(map[string]any{
		"HostName": "srv", "MainPort": int32(1560), "PID": "4120", "Running": int32(1), "Use": int32(1),
		"MemorySize": int32(1536000), "AvailablePerfomance": int32(120), "AvgCallTime": 0.312,
	}))
	if want := (Process{
		ID: "srv:1560", Host: "srv", Port: 1560, PID: 4120, Running: true, Use: "used",
		Memory: 1536000, Performance: 120, AvgCallTime: 0.312,
	}); p != want {
		t.Errorf("process = %+v, want %+v", p, want)
	}
	i := readInfobase(object(map[string]any{
		"Name": "shop", "SessionsDenied": true, "DeniedFrom": at, "DeniedTo": empty, "PermissionCode": "c1",
	}))
	if want := (Infobase{ID: "shop", Name: "shop", SessionsDeny: true, From: local, Code: "c1", CodeSet: true}); *i != want {
		t.Errorf("infobase = %+v, want %+v", *i, want)
	}
	broken := object(map[string]any{"SessionID": errors.New("сервер ушёл"), "userName": "Иванов"})
	if s := readSession(broken); broken.err == nil || s.User != "" {
		t.Errorf("a property that fails: %+v, %v", s, broken.err)
	}
}

func TestDateOf(t *testing.T) {
	for _, at := range []time.Time{
		time.Date(2026, 12, 19, 22, 0, 5, 0, time.Local), time.Date(2027, 7, 1, 0, 0, 0, 0, time.Local), {},
	} {
		want := at
		if at.IsZero() {
			want = time.Date(100, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		v := dateOf(at)
		got, ok := v.Value().(time.Time)
		if v.VT != ole.VT_DATE || !ok || got.Format(time.DateTime) != want.Format(time.DateTime) {
			t.Errorf("dateOf(%v) = %v %v", at, v.VT, v.Value())
		}
	}
}
