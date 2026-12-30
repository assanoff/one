// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package cluster reads and manages a 1C cluster through the platform's COM
// connector: the agent of the server (ragent) tells the sessions and the
// connections of a base and the working processes, a working process holds
// the lock that keeps new sessions and scheduled jobs out of a base.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/trace"
)

// DefaultAgent is where the server's agent listens unless told otherwise.
const DefaultAgent = "localhost:1540"

// callTimeout is the limit of one visit to the cluster.
const callTimeout = 30 * time.Second

// Options say how to reach the cluster.
type Options struct {
	Agent    string                 // host:port of the server's agent; DefaultAgent when empty
	Cluster  string                 // the cluster's name, when the agent has several
	User     string                 // the cluster's administrator; "" when it has none
	Password func() (string, error) // asked at every visit: it may have changed since
	Pause    time.Duration          // between the rounds of Terminate; 2s when 0

	// Dial opens the administration in place of the COM connector: for tests.
	Dial func(Options) (Admin, error)
}

// Admin is the administration of a cluster for one visit: every method is
// called on the thread that dialed. An infobase is its name in the cluster.
type Admin interface {
	Infobases() ([]string, error)
	// Sessions are those of the infobase; of the whole cluster for "".
	Sessions(infobase string) ([]Session, error)
	Connections(infobase string) ([]Connection, error)
	Processes() ([]Process, error)
	// End ends a session the visit has read; its user sees the message.
	End(s Session, message string) error
	// Info is the infobase's settings as its user a sees them.
	Info(infobase string, a Auth) (*Infobase, error)
	// Change writes the infobase's settings that set has changed.
	Change(infobase string, a Auth, set func(*Infobase)) error
	Close()
}

// Auth is a user of a base: the cluster shows and changes the settings of
// the base, the lock among them, for one with the right to administer it.
type Auth struct {
	User, Password string
}

// Session is a session of the cluster.
type Session struct {
	ID         string    `json:"id"`             // infobase:number
	Number     int       `json:"number"`         // one of its base: what people see
	Infobase   string    `json:"infobase"`       // its name in the cluster
	Base       string    `json:"base,omitempty"` // the agent's name for the infobase
	Connection string    `json:"connection,omitempty"`
	Process    string    `json:"process,omitempty"`
	User       string    `json:"user"`
	App        string    `json:"app"`
	Host       string    `json:"host"`
	Started    time.Time `json:"started_at"`
	LastActive time.Time `json:"last_active_at,omitzero"`
	Hibernate  bool      `json:"hibernate,omitempty"`

	// BlockedByDBMS is the number of the connection whose lock in the
	// database this session waits for; BlockedByLS, of the session whose
	// managed lock. 0: it waits for nobody.
	BlockedByDBMS int `json:"blocked_by_dbms,omitempty"`
	BlockedByLS   int `json:"blocked_by_ls,omitempty"`

	DurationCurrent int64  `json:"duration_current_ms,omitempty"` // the call running now
	MemoryCurrent   int64  `json:"memory_current,omitempty"`
	DBProcInfo      string `json:"db_proc_info,omitempty"`
}

// Waits reports whether the session waits for another one's lock.
func (s Session) Waits() bool {
	return s.BlockedByDBMS != 0 || s.BlockedByLS != 0
}

// Connection is a connection of a client to a working process.
type Connection struct {
	ID          string    `json:"id"`
	Number      int       `json:"number"` // what BlockedByDBMS names; 0 of a service one
	Infobase    string    `json:"infobase"`
	Base        string    `json:"base,omitempty"`
	Process     string    `json:"process,omitempty"`
	Host        string    `json:"host"`
	App         string    `json:"app"`
	Connected   time.Time `json:"connected_at"`
	Session     int       `json:"session"` // the session's number, 0 when none
	BlockedByLS int       `json:"blocked_by_ls,omitempty"`
}

// Process is a working process of the cluster (rphost).
type Process struct {
	ID            string    `json:"id"` // host:port
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	PID           int       `json:"pid"`
	Running       bool      `json:"running"`
	Use           string    `json:"use,omitempty"`
	Started       time.Time `json:"started_at"`
	Memory        int64     `json:"memory"` // in bytes; COM tells it in KB
	Connections   int       `json:"connections"`
	Performance   float64   `json:"available_performance"`
	AvgCallTime   float64   `json:"avg_call_time"`
	AvgDBCallTime float64   `json:"avg_db_call_time"`
}

// Infobase is a base's settings that the lock is made of.
type Infobase struct {
	ID           string    `json:"id"` // the name: COM gives no other
	Name         string    `json:"name"`
	SessionsDeny bool      `json:"sessions_deny"`
	JobsDeny     bool      `json:"scheduled_jobs_deny"`
	From         time.Time `json:"denied_from,omitzero"`
	To           time.Time `json:"denied_to,omitzero"`
	Message      string    `json:"denied_message,omitempty"`
	Code         string    `json:"-"` // the permission code: the way in past the lock
	CodeSet      bool      `json:"permission_code_set"`
}

// Denies reports whether the base lets no new session in at t: denied, and
// t is within the hours of the lock.
func (i *Infobase) Denies(t time.Time) bool {
	return i.SessionsDeny && !t.Before(i.From) && (i.To.IsZero() || t.Before(i.To))
}

// Lock keeps new sessions, and with Jobs the scheduled jobs, out of a base.
type Lock struct {
	Message  string    `json:"message,omitempty"`
	Code     string    `json:"-"` // the permission code (/UC) that still lets in
	From, To time.Time // the lock's time; zero: from now, until unlocked
	Jobs     bool      `json:"jobs,omitempty"`
}

// Client visits the cluster. It is safe for concurrent use: the visits go
// one at a time.
type Client struct {
	o    Options
	turn chan struct{}
}

// New is a client of the cluster o names.
func New(o Options) *Client {
	if o.Agent == "" {
		o.Agent = DefaultAgent
	}
	if o.Pause == 0 {
		o.Pause = 2 * time.Second
	}
	if o.Dial == nil {
		o.Dial = dial
	}
	return &Client{o: o, turn: make(chan struct{}, 1)}
}

// visit asks the cluster for what: it runs f in the cluster's administration,
// opened for it and closed after, on a thread of its own. COM cannot stop a
// call that runs: past callTimeout the caller gets its answer, and the visit
// goes on to its end, the next ones waiting for it.
func visit[T any](ctx context.Context, c *Client, what string, f func(Admin) (T, error)) (_ T, err error) {
	var zero T
	start := time.Now()
	defer func() { trace.Call(ctx, start, err, "COM: кластер", "что", what, "агент", c.o.Agent) }()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	late := func() error {
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ctx.Err()
		}
		return fmt.Errorf("агент сервера 1С %s не ответил за %s: он работает, порт открыт? (cluster.agent)",
			c.o.Agent, time.Since(start).Round(time.Second))
	}
	select {
	case c.turn <- struct{}{}:
	case <-ctx.Done():
		return zero, late()
	}
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1) // the visit never blocks on a caller gone
	go func() {
		defer func() { <-c.turn }()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var r result
		defer func() {
			// go-ole panics on what it cannot marshal: one bad call must
			// not take the agent down.
			if p := recover(); p != nil {
				r = result{err: fmt.Errorf("сбой в вызове COM: %v", p)}
			}
			done <- r
		}()
		a, err := c.o.Dial(c.o)
		if err != nil {
			r.err = err
			return
		}
		defer a.Close()
		r.v, r.err = f(a)
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		return zero, late()
	}
}

// Infobases are the names of the cluster's bases by the same in lower case.
func (c *Client) Infobases(ctx context.Context) (map[string]string, error) {
	names, err := visit(ctx, c, "базы", Admin.Infobases)
	if err != nil {
		return nil, err
	}
	byLower := map[string]string{}
	for _, n := range names {
		byLower[strings.ToLower(n)] = n
	}
	return byLower, nil
}

// Infobase is the name of the base named name, as the cluster writes it.
func (c *Client) Infobase(ctx context.Context, name string) (string, error) {
	names, err := c.Infobases(ctx)
	if err != nil {
		return "", err
	}
	if n, ok := names[strings.ToLower(name)]; ok {
		return n, nil
	}
	return "", config.NotFound("в кластере нет базы %s", name)
}

// Sessions are the sessions of the infobase ib; of the cluster when ib is "".
func (c *Client) Sessions(ctx context.Context, ib string) ([]Session, error) {
	return visit(ctx, c, "сеансы "+ib, func(a Admin) ([]Session, error) {
		return a.Sessions(ib)
	})
}

// Connections are the connections to the infobase ib; to the cluster when
// ib is "".
func (c *Client) Connections(ctx context.Context, ib string) ([]Connection, error) {
	return visit(ctx, c, "соединения "+ib, func(a Admin) ([]Connection, error) {
		return a.Connections(ib)
	})
}

// Processes are the working processes of the cluster.
func (c *Client) Processes(ctx context.Context) ([]Process, error) {
	return visit(ctx, c, "рабочие процессы", Admin.Processes)
}

// Info is the infobase's settings, the lock among them.
func (c *Client) Info(ctx context.Context, ib string, a Auth) (*Infobase, error) {
	return visit(ctx, c, "свойства "+ib, func(d Admin) (*Infobase, error) {
		return d.Info(ib, a)
	})
}

// Lock denies new sessions of the infobase, and with l.Jobs its scheduled
// jobs; the sessions there stay until they end or are terminated.
func (c *Client) Lock(ctx context.Context, ib string, a Auth, l Lock) error {
	return c.change(ctx, ib, a, func(i *Infobase) {
		i.SessionsDeny = true
		i.JobsDeny = i.JobsDeny || l.Jobs
		// All of the lock is l's: the hours of an earlier one, left there,
		// would let people in.
		i.Message, i.Code, i.From, i.To = l.Message, l.Code, l.From, l.To
	})
}

// Unlock lets sessions into the infobase again, and with jobs its
// scheduled jobs.
func (c *Client) Unlock(ctx context.Context, ib string, a Auth, jobs bool) error {
	return c.change(ctx, ib, a, func(i *Infobase) {
		i.SessionsDeny = false
		i.JobsDeny = i.JobsDeny && !jobs
	})
}

func (c *Client) change(ctx context.Context, ib string, a Auth, set func(*Infobase)) error {
	_, err := visit(ctx, c, "запрет входа "+ib, func(d Admin) (struct{}, error) {
		return struct{}{}, d.Change(ib, a, set)
	})
	return err
}

// Service reports whether app is the cluster's own: the console, the
// administration server, the job scheduler, the debugger. Terminate leaves
// them alone unless named by number.
func Service(app string) bool {
	switch app {
	case "SrvrConsole", "COMConsole", "RAS", "JobScheduler", "SystemBackgroundJob", "Debugger":
		return true
	}
	return false
}

// Pick chooses the sessions to terminate: those numbered or with the ids
// given, else those of the applications given, else all but the cluster's
// own.
func Pick(ids, apps []string) func(Session) bool {
	return func(s Session) bool {
		if len(ids) > 0 {
			return slices.Contains(ids, s.ID) || slices.Contains(ids, strconv.Itoa(s.Number))
		}
		if len(apps) > 0 {
			return slices.ContainsFunc(apps, func(a string) bool {
				return strings.EqualFold(a, s.App)
			})
		}
		return !Service(s.App)
	}
}

// Terminated is what Terminate did.
type Terminated struct {
	Ended  []Session `json:"terminated"`
	Left   []Session `json:"left"`
	Errors []string  `json:"errors,omitempty"` // why a session left could not be ended
}

// rounds is how many times Terminate reads the sessions again and ends
// those still there: a session busy in a server call, or one that a client
// opened anew, may outlive the first try.
const rounds = 3

// Terminate ends the sessions of the infobase ib that pick chooses, the
// way БСП does: read them again, end each, up to three rounds, and report
// those left. A session gone between the reading and its end is no error.
func (c *Client) Terminate(ctx context.Context, ib string, pick func(Session) bool, message string) (*Terminated, error) {
	ended := map[string]Session{}
	why := map[string]string{}
	var left []Session
	for round := range rounds + 1 {
		type tried struct {
			Session
			err error
		}
		ss, err := visit(ctx, c, "завершение сеансов "+ib, func(a Admin) ([]tried, error) {
			all, err := a.Sessions(ib)
			var ss []tried
			for _, s := range all {
				if !pick(s) {
					continue
				}
				t := tried{Session: s}
				if round < rounds {
					t.err = a.End(s, message)
				}
				ss = append(ss, t)
			}
			return ss, err
		})
		if err != nil {
			return nil, err
		}
		left = nil
		for _, t := range ss {
			left = append(left, t.Session)
			if round == rounds {
				continue
			}
			if t.err != nil {
				why[t.ID] = t.err.Error()
				continue
			}
			ended[t.ID] = t.Session
		}
		if len(left) == 0 || round == rounds {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.o.Pause):
		}
	}
	res := &Terminated{Ended: []Session{}, Left: left}
	for _, s := range left {
		delete(ended, s.ID)
		if why[s.ID] != "" {
			res.Errors = append(res.Errors, fmt.Sprintf("%d: %s", s.Number, why[s.ID]))
		}
	}
	for _, s := range ended {
		res.Ended = append(res.Ended, s)
	}
	slices.SortFunc(res.Ended, func(a, b Session) int {
		return a.Number - b.Number
	})
	return res, nil
}
