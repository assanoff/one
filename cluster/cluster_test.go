// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cluster

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// The outputs below are in the format of rac 8.3: the names padded to one
// column, strings with spaces in double quotes, a blank line between
// objects.
const clusterList = `cluster                       : 1f5bd08c-7f6a-4b6e-a2b3-58e4f3a1c001
host                          : srv1c
port                          : 1541
name                          : "Локальный кластер"
expiration-timeout            : 60
lifetime-limit                : 0
max-memory-size               : 0
max-memory-time-limit         : 0
security-level                : 0
session-fault-tolerance-level : 0
load-balancing-mode           : performance
errors-count-threshold        : 0
kill-problem-processes        : yes
kill-by-memory-with-dump      : no

`

const infobaseSummary = `infobase : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a01
name     : shop
descr    : "Интернет-магазин"

infobase : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a02
name     : CRM
descr    :

`

const sessionList = `session                          : 7c1e2a10-0001-4b6e-a2b3-58e4f3a1c0aa
session-id                       : 3
infobase                         : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a01
connection                       : 3f9a1c00-0001-4b6e-a2b3-58e4f3a1c0bb
process                          : 5d2e7b00-0001-4b6e-a2b3-58e4f3a1c0cc
user-name                        : "Иванов И.И."
host                             : BUH-07
app-id                           : 1CV8C
locale                           : ru_RU
started-at                       : 2026-12-19T09:15:23
last-active-at                   : 2026-12-19T10:01:12
hibernate                        : no
passive-session-hibernate-time   : 1200
hibernate-session-terminate-time : 86400
blocked-by-dbms                  : 0
blocked-by-ls                    : 0
bytes-all                        : 1048576
bytes-last-5min                  : 0
calls-all                        : 345
calls-last-5min                  : 0
dbms-bytes-all                   : 52428
dbms-bytes-last-5min             : 0
db-proc-info                     :
db-proc-took                     : 0
db-proc-took-at                  :
duration-all                     : 12345
duration-all-dbms                : 1200
duration-current                 : 0
duration-current-dbms            : 0
duration-last-5min               : 0
duration-last-5min-dbms          : 0
memory-current                   : 0
memory-last-5min                 : 0
memory-total                     : 2097152
read-current                     : 0
read-last-5min                   : 0
read-total                       : 0
write-current                    : 0
write-last-5min                  : 0
write-total                      : 0
duration-current-service         : 0
duration-last-5min-service       : 0
duration-all-service             : 0
current-service-name             :
cpu-time-current                 : 0
cpu-time-last-5min               : 0
cpu-time-total                   : 1500
data-separation                  : ''
client-ip                        : 10.1.2.7

session                          : 7c1e2a10-0002-4b6e-a2b3-58e4f3a1c0aa
session-id                       : 4
infobase                         : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a01
connection                       : 00000000-0000-0000-0000-000000000000
process                          : 00000000-0000-0000-0000-000000000000
user-name                        : Обмен
host                             : srv1c
app-id                           : BackgroundJob
locale                           : ru_RU
started-at                       : 2026-12-19T10:00:00
last-active-at                   : 2026-12-19T10:00:05
hibernate                        : no
blocked-by-dbms                  : 0
blocked-by-ls                    : 3
duration-current                 : 65000
memory-current                   : 4096
db-proc-info                     : "SELECT 1"
data-separation                  : ''

session                          : 7c1e2a10-0003-4b6e-a2b3-58e4f3a1c0aa
session-id                       : 5
infobase                         : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a01
user-name                        :
host                             : srv1c
app-id                           : SrvrConsole
started-at                       : 2026-12-19T08:00:00
last-active-at                   : 0001-01-01T00:00:00
hibernate                        : no
blocked-by-dbms                  : 0
blocked-by-ls                    : 0

`

const connectionList = `connection     : 3f9a1c00-0001-4b6e-a2b3-58e4f3a1c0bb
conn-id        : 17
host           : BUH-07
process        : 5d2e7b00-0001-4b6e-a2b3-58e4f3a1c0cc
infobase       : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a01
application    : "1CV8C"
connected-at   : 2026-12-19T09:15:20
session-number : 3
blocked-by-ls  : 0

`

const processList = `process              : 5d2e7b00-0001-4b6e-a2b3-58e4f3a1c0cc
host                 : srv1c
port                 : 1560
pid                  : 4120
turned-on            : yes
running              : yes
started-at           : 2026-12-18T22:00:01
use                  : used
available-perfomance : 120
capacity             : 1000
connections          : 12
memory-size          : 1536000
memory-excess-time   : 0
selection-size       : 61440
avg-back-call-time   : 0.000
avg-call-time        : 0.312
avg-db-call-time     : 0.104
avg-lock-call-time   : 0.000
avg-server-call-time : -0.208
avg-threads          : 1.002
reserve              : no

`

const infobaseInfo = `infobase                                   : 0b8e5a42-2f1d-4f11-9a3c-6f0b6d1e0a01
name                                       : shop
dbms                                       : MSSQLServer
db-server                                  : sql1
db-name                                    : shop
db-user                                    : sa
security-level                             : 0
license-distribution                       : allow
scheduled-jobs-deny                        : off
sessions-deny                              : on
denied-from                                : 2026-12-19T22:00:00
denied-message                             : "Обновление, вернёмся в 23:00"
denied-parameter                           :
denied-to                                  :
permission-code                            : upd42
external-session-manager-connection-string :
external-session-manager-required          : no
security-profile-name                      :
safe-mode-security-profile-name            :
reserve-working-processes                  : no
descr                                      :

`

// fake answers rac by the command's words and remembers each call.
type fake struct {
	calls [][]string
	out   map[string]func() (string, error)
}

func (f *fake) run(_ context.Context, args []string) ([]byte, error) {
	f.calls = append(f.calls, args)
	var words []string
	for _, a := range args {
		if strings.HasPrefix(a, "--") {
			break
		}
		words = append(words, a)
	}
	h, ok := f.out[strings.Join(words, " ")]
	if !ok {
		return nil, errors.New("rac: неизвестная команда " + strings.Join(words, " "))
	}
	s, err := h()
	return []byte(s), err
}

func text(s string) func() (string, error) {
	return func() (string, error) { return s, nil }
}

func newFake(t *testing.T, out map[string]func() (string, error)) (*Client, *fake) {
	t.Helper()
	f := &fake{out: map[string]func() (string, error){"cluster list": text(clusterList)}}
	for k, v := range out {
		f.out[k] = v
	}
	c := New(Options{Rac: "rac", User: "admin", Password: "s3cret", Run: f.run, Pause: time.Millisecond})
	return c, f
}

func TestParseSessions(t *testing.T) {
	ss := parseSessions(sessionList)
	if len(ss) != 3 {
		t.Fatalf("sessions = %d, want 3", len(ss))
	}
	s := ss[0]
	want := time.Date(2026, 12, 19, 9, 15, 23, 0, time.Local)
	if s.ID != "7c1e2a10-0001-4b6e-a2b3-58e4f3a1c0aa" || s.Number != 3 || s.User != "Иванов И.И." ||
		s.App != "1CV8C" || s.Host != "BUH-07" || s.ClientIP != "10.1.2.7" || !s.Started.Equal(want) || s.Waits() {
		t.Errorf("session 3 = %+v", s)
	}
	if s := ss[1]; s.BlockedByLS != 3 || !s.Waits() || s.DurationCurrent != 65000 || s.DBProcInfo != "SELECT 1" {
		t.Errorf("session 4 = %+v", s)
	}
	if s := ss[2]; !s.LastActive.IsZero() || s.User != "" {
		t.Errorf("session 5: the zero time and the empty user are not empty: %+v", s)
	}
}

func TestParseOthers(t *testing.T) {
	cs := parseConnections(connectionList)
	if len(cs) != 1 || cs[0].Number != 17 || cs[0].App != "1CV8C" || cs[0].Session != 3 {
		t.Errorf("connections = %+v", cs)
	}
	ps := parseProcesses(processList)
	if len(ps) != 1 || ps[0].PID != 4120 || !ps[0].Running || ps[0].Memory != 1536000 ||
		ps[0].Performance != 120 || ps[0].AvgCallTime != 0.312 || ps[0].Port != 1560 {
		t.Errorf("processes = %+v", ps)
	}
	ib := parseInfobase(parse(infobaseInfo)[0])
	if !ib.SessionsDeny || ib.JobsDeny || ib.Message != "Обновление, вернёмся в 23:00" ||
		ib.Code != "upd42" || ib.From.Hour() != 22 || !ib.To.IsZero() {
		t.Errorf("infobase = %+v", ib)
	}
}

func TestParseLicensesNested(t *testing.T) {
	// session list --licenses nests the licenses: their names do not
	// overwrite the session's.
	out := "session    : s1\nsession-id : 1\nuser-name  : A\nlicense    :\n" +
		"  session    : s1\n  user-name  : A\n  license-type : soft\n\n"
	recs := parse(out)
	if len(recs) != 1 || recs[0]["session"] != "s1" || recs[0]["license-type"] != "soft" {
		t.Errorf("records = %v", recs)
	}
}

func TestDecode(t *testing.T) {
	oem, err := charmap.CodePage866.NewEncoder().String("user-name : Иванов\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"user-name : Иванов\n", "\ufeffuser-name : Иванов\n", oem} {
		if got := decode([]byte(in)); got != "user-name : Иванов\n" {
			t.Errorf("decode(%q) = %q", in, got)
		}
	}
}

func TestMask(t *testing.T) {
	got := Mask([]string{"infobase", "info", "--cluster-user=admin", "--cluster-pwd=s3cret", "--infobase-pwd=x"})
	if strings.Contains(got, "s3cret") || strings.Contains(got, "=x") || !strings.Contains(got, "--cluster-user=admin") {
		t.Errorf("Mask = %q", got)
	}
}

func TestClusterChoice(t *testing.T) {
	two := clusterList + strings.ReplaceAll(strings.ReplaceAll(clusterList, "c001", "c002"), "Локальный", "Второй")
	ctx := t.Context()
	c, _ := newFake(t, map[string]func() (string, error){"cluster list": text(two)})
	if _, err := c.cluster(ctx); err == nil || !strings.Contains(err.Error(), "cluster.name") {
		t.Errorf("two clusters, none named: %v", err)
	}
	c.o.Cluster = "второй кластер"
	if id, err := c.cluster(ctx); err != nil || !strings.HasSuffix(id, "c002") {
		t.Errorf("by name = %q, %v", id, err)
	}
	c, _ = newFake(t, nil)
	c.o.Cluster = "нет такого"
	if _, err := c.cluster(ctx); err == nil {
		t.Error("a cluster that is not there is found")
	}
}

func TestCommands(t *testing.T) {
	ctx := t.Context()
	c, f := newFake(t, map[string]func() (string, error){
		"infobase summary list": text(infobaseSummary),
		"session list":          text(sessionList),
		"infobase update":       text(""),
		"infobase info":         text(infobaseInfo),
	})
	ib, err := c.Infobase(ctx, "crm")
	if err != nil || !strings.HasSuffix(ib, "0a02") {
		t.Fatalf("Infobase(crm) = %q, %v", ib, err)
	}
	if _, err := c.Infobase(ctx, "nope"); err == nil {
		t.Error("a base that is not there is found")
	}
	if _, err := c.Sessions(ctx, ib); err != nil {
		t.Fatal(err)
	}
	last := f.calls[len(f.calls)-1]
	wantStart := []string{
		"session", "list", "--cluster=1f5bd08c-7f6a-4b6e-a2b3-58e4f3a1c001",
		"--cluster-user=admin", "--cluster-pwd=s3cret", "--infobase=" + ib,
	}
	if !slices.Equal(last, wantStart) {
		t.Errorf("session list args = %q", last)
	}
	from := time.Date(2026, 12, 19, 22, 0, 0, 0, time.Local)
	err = c.Lock(ctx, ib, Auth{"Админ", "pw"}, Lock{Message: "Обновление", Code: "c1", From: from, Jobs: true})
	if err != nil {
		t.Fatal(err)
	}
	last = f.calls[len(f.calls)-1]
	for _, want := range []string{
		"--infobase-user=Админ", "--infobase-pwd=pw", "--sessions-deny=on",
		"--denied-message=Обновление", "--permission-code=c1", "--denied-from=2026-12-19T22:00:00",
		"--scheduled-jobs-deny=on",
	} {
		if !slices.Contains(last, want) {
			t.Errorf("lock args %q lack %s", last, want)
		}
	}
	if err := c.Unlock(ctx, ib, Auth{}, false); err != nil {
		t.Fatal(err)
	}
	last = f.calls[len(f.calls)-1]
	if !slices.Contains(last, "--sessions-deny=off") || slices.ContainsFunc(last, func(a string) bool {
		return strings.HasPrefix(a, "--scheduled-jobs-deny") || strings.HasPrefix(a, "--infobase-user")
	}) {
		t.Errorf("unlock without jobs and user = %q", last)
	}
	was, err := c.Info(ctx, ib, Auth{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Restore(ctx, ib, Auth{}, was); err != nil {
		t.Fatal(err)
	}
	last = f.calls[len(f.calls)-1]
	for _, want := range []string{"--sessions-deny=on", "--permission-code=upd42", "--scheduled-jobs-deny=off"} {
		if !slices.Contains(last, want) {
			t.Errorf("restore args %q lack %s", last, want)
		}
	}
}

func TestPick(t *testing.T) {
	ss := parseSessions(sessionList)
	count := func(p func(Session) bool) (n []int) {
		for _, s := range ss {
			if p(s) {
				n = append(n, s.Number)
			}
		}
		return n
	}
	for _, tc := range []struct {
		ids, apps []string
		want      []int
	}{
		{nil, nil, []int{3, 4}}, // the console stays
		{nil, []string{"backgroundjob"}, []int{4}},
		{[]string{"5"}, nil, []int{5}}, // named: even the console
		{[]string{"7c1e2a10-0001-4b6e-a2b3-58e4f3a1c0aa"}, nil, []int{3}},
	} {
		if got := count(Pick(tc.ids, tc.apps)); !slices.Equal(got, tc.want) {
			t.Errorf("Pick(%v, %v) = %v, want %v", tc.ids, tc.apps, got, tc.want)
		}
	}
}

func TestTerminate(t *testing.T) {
	ctx := t.Context()
	// Session 3 ends at the first try; session 4, a background job, comes
	// back in the second round and ends then; the console stays.
	reads := 0
	var c *Client
	var f *fake
	c, f = newFake(t, map[string]func() (string, error){
		"session list": func() (string, error) {
			reads++
			recs := strings.Split(sessionList, "\n\n")
			switch reads {
			case 1:
				return sessionList, nil
			case 2:
				return recs[1] + "\n\n" + recs[2] + "\n\n", nil
			default:
				return recs[2] + "\n\n", nil
			}
		},
		"session terminate": text(""),
	})
	res, err := c.Terminate(ctx, "ib", Pick(nil, nil), "Обновление")
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, s := range res.Ended {
		got = append(got, s.Number)
	}
	if !slices.Equal(got, []int{3, 4}) || len(res.Left) != 0 {
		t.Errorf("ended %v, left %+v", got, res.Left)
	}
	terms := 0
	for _, a := range f.calls {
		if a[0] == "session" && a[1] == "terminate" {
			terms++
			if !slices.Contains(a, "--error-message=Обновление") {
				t.Errorf("terminate without the message: %q", a)
			}
		}
	}
	if terms != 3 { // 3 and 4 in the first round, 4 again in the second
		t.Errorf("terminate calls = %d, want 3", terms)
	}

	// A session that never ends is reported after three rounds, with why.
	c, _ = newFake(t, map[string]func() (string, error){
		"session list": text(sessionList),
		"session terminate": func() (string, error) {
			return "", errors.New("сеанс занят")
		},
	})
	res, err = c.Terminate(ctx, "ib", Pick([]string{"3"}, nil), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Ended) != 0 || len(res.Left) != 1 || res.Left[0].Number != 3 ||
		len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "сеанс занят") {
		t.Errorf("stubborn session: %+v", res)
	}
}
