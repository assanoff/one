// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package cluster reads and manages a 1C cluster through rac, the
// platform's command-line client of the administration server (ras): the
// sessions and connections of a base, the working processes, and the lock
// that keeps new sessions and scheduled jobs out of a base.
package cluster

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/assanoff/one/config"
)

// DefaultRAS is where ras listens unless told otherwise.
const DefaultRAS = "localhost:1545"

// callTimeout is the limit of one call of rac.
const callTimeout = 30 * time.Second

// Options say how to reach the cluster.
type Options struct {
	Rac      string        // rac.exe
	RAS      string        // host:port of ras; DefaultRAS when empty
	Cluster  string        // the cluster's name or id, when ras knows several
	User     string        // the cluster's administrator; "" when it has none
	Password string        //nolint:gosec // G117: the value, read from a reference
	Pause    time.Duration // between the rounds of Terminate; 2s when 0

	// Run runs rac in place of the executable: for tests.
	Run func(ctx context.Context, args []string) ([]byte, error)
}

// Auth is a user of a base: rac needs one to read and change the base's
// settings, the lock among them.
type Auth struct {
	User, Password string
}

func (a Auth) args() []string {
	if a.User == "" {
		return nil
	}
	return []string{"--infobase-user=" + a.User, "--infobase-pwd=" + a.Password}
}

// Session is a session of the cluster.
type Session struct {
	ID         string    `json:"id"`     // its uuid: what terminate takes
	Number     int       `json:"number"` // session-id: what people see
	Infobase   string    `json:"infobase"`
	Base       string    `json:"base,omitempty"` // the agent's name for the infobase
	Connection string    `json:"connection,omitempty"`
	Process    string    `json:"process,omitempty"`
	User       string    `json:"user"`
	App        string    `json:"app"`
	Host       string    `json:"host"`
	ClientIP   string    `json:"client_ip,omitempty"`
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
	Number      int       `json:"number"` // conn-id: what blocked-by-dbms names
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
	ID            string    `json:"id"`
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	PID           int       `json:"pid"`
	Running       bool      `json:"running"`
	Use           string    `json:"use,omitempty"`
	Started       time.Time `json:"started_at"`
	Memory        int64     `json:"memory"`
	Connections   int       `json:"connections"`
	Performance   float64   `json:"available_performance"`
	AvgCallTime   float64   `json:"avg_call_time"`
	AvgDBCallTime float64   `json:"avg_db_call_time"`
}

// Infobase is a base's settings that the lock is made of.
type Infobase struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	SessionsDeny bool      `json:"sessions_deny"`
	JobsDeny     bool      `json:"scheduled_jobs_deny"`
	From         time.Time `json:"denied_from,omitzero"`
	To           time.Time `json:"denied_to,omitzero"`
	Message      string    `json:"denied_message,omitempty"`
	Code         string    `json:"-"` // the permission code: the way in past the lock
	CodeSet      bool      `json:"permission_code_set"`
}

// Lock keeps new sessions, and with Jobs the scheduled jobs, out of a base.
type Lock struct {
	Message  string    `json:"message,omitempty"`
	Code     string    `json:"-"` // the permission code (/UC) that still lets in
	From, To time.Time // the lock's time; zero: from now, until unlocked
	Jobs     bool      `json:"jobs,omitempty"`
}

// Client runs rac. It is safe for concurrent use.
type Client struct {
	o   Options
	run func(ctx context.Context, args []string) ([]byte, error)

	mu sync.Mutex
	id string // the cluster, once found
}

// New is a client of the cluster o names.
func New(o Options) *Client {
	if o.RAS == "" {
		o.RAS = DefaultRAS
	}
	if o.Pause == 0 {
		o.Pause = 2 * time.Second
	}
	c := &Client{o: o, run: o.Run}
	if c.run == nil {
		c.run = c.exec
	}
	return c
}

// exec runs rac with args and the address of ras last, as its grammar
// wants. The passwords go on rac's command line, there is no other way to
// give them; they are masked in the errors.
func (c *Client) exec(ctx context.Context, args []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.o.Rac, append(slices.Clone(args), c.o.RAS)...) //nolint:gosec // G204: rac from the agent's settings
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(decode(errb.Bytes()))
		if msg == "" {
			msg = strings.TrimSpace(decode(out.Bytes()))
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg = err.Error()
		}
		return nil, fmt.Errorf("rac %s: %s", mask(args), msg)
	}
	return out.Bytes(), nil
}

// mask is rac's arguments with the passwords hidden.
func mask(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		k, _, ok := strings.Cut(a, "=")
		if ok && strings.HasSuffix(k, "-pwd") {
			a = k + "=***"
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

func (c *Client) call(ctx context.Context, args ...string) (string, error) {
	out, err := c.run(ctx, args)
	if err != nil {
		return "", err
	}
	return decode(out), nil
}

// in runs a command on the cluster: its words ("session list"), then
// --cluster and the cluster's administrator, then args.
func (c *Client) in(ctx context.Context, words string, args ...string) (string, error) {
	id, err := c.cluster(ctx)
	if err != nil {
		return "", err
	}
	a := append(strings.Fields(words), "--cluster="+id)
	if c.o.User != "" {
		a = append(a, "--cluster-user="+c.o.User, "--cluster-pwd="+c.o.Password)
	}
	out, err := c.call(ctx, append(a, args...)...)
	if err != nil {
		c.mu.Lock()
		c.id = "" // the cluster may have gone: look for it again next time
		c.mu.Unlock()
	}
	return out, err
}

// cluster finds the cluster: the one Options name, else the only one.
func (c *Client) cluster(ctx context.Context) (string, error) {
	c.mu.Lock()
	id := c.id
	c.mu.Unlock()
	if id != "" {
		return id, nil
	}
	out, err := c.call(ctx, "cluster", "list")
	if err != nil {
		return "", err
	}
	recs := parse(out)
	var names []string
	for _, r := range recs {
		names = append(names, r["name"])
		if c.o.Cluster != "" && (r["cluster"] == c.o.Cluster || strings.EqualFold(r["name"], c.o.Cluster)) {
			id = r["cluster"]
		}
	}
	switch {
	case id != "":
	case c.o.Cluster != "":
		return "", config.NotFound("на %s нет кластера %s (есть: %s)", c.o.RAS, c.o.Cluster, strings.Join(names, ", "))
	case len(recs) == 1:
		id = recs[0]["cluster"]
	case len(recs) == 0:
		return "", config.NotFound("на %s нет ни одного кластера", c.o.RAS)
	default:
		return "", config.Refused("на %s кластеров %d (%s): укажите нужный в cluster.name",
			c.o.RAS, len(recs), strings.Join(names, ", "))
	}
	c.mu.Lock()
	c.id = id
	c.mu.Unlock()
	return id, nil
}

// Infobases are the ids of the cluster's bases by their names in lower case.
func (c *Client) Infobases(ctx context.Context) (map[string]string, error) {
	out, err := c.in(ctx, "infobase summary list")
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for _, r := range parse(out) {
		ids[strings.ToLower(r["name"])] = r["infobase"]
	}
	return ids, nil
}

// Infobase is the id of the base named name in the cluster.
func (c *Client) Infobase(ctx context.Context, name string) (string, error) {
	ids, err := c.Infobases(ctx)
	if err != nil {
		return "", err
	}
	if id, ok := ids[strings.ToLower(name)]; ok {
		return id, nil
	}
	return "", config.NotFound("в кластере нет базы %s", name)
}

// Sessions are the sessions of the infobase ib; of the cluster when ib is "".
func (c *Client) Sessions(ctx context.Context, ib string) ([]Session, error) {
	out, err := c.in(ctx, "session list", ofBase(ib)...)
	if err != nil {
		return nil, err
	}
	return parseSessions(out), nil
}

// Connections are the connections to the infobase ib; to the cluster when
// ib is "".
func (c *Client) Connections(ctx context.Context, ib string) ([]Connection, error) {
	out, err := c.in(ctx, "connection list", ofBase(ib)...)
	if err != nil {
		return nil, err
	}
	return parseConnections(out), nil
}

// Processes are the working processes of the cluster.
func (c *Client) Processes(ctx context.Context) ([]Process, error) {
	out, err := c.in(ctx, "process list")
	if err != nil {
		return nil, err
	}
	return parseProcesses(out), nil
}

// Info is the infobase's settings, the lock among them.
func (c *Client) Info(ctx context.Context, ib string, a Auth) (*Infobase, error) {
	out, err := c.onBase(ctx, "infobase info", ib, a)
	if err != nil {
		return nil, err
	}
	recs := parse(out)
	if len(recs) == 0 {
		return nil, fmt.Errorf("rac infobase info: пустой ответ")
	}
	return parseInfobase(recs[0]), nil
}

// Lock denies new sessions of the infobase, and with l.Jobs its scheduled
// jobs; the sessions there stay until they end or are terminated.
func (c *Client) Lock(ctx context.Context, ib string, a Auth, l Lock) error {
	_, err := c.onBase(ctx, "infobase update", ib, a, lockArgs(l)...)
	return err
}

func lockArgs(l Lock) []string {
	args := []string{"--sessions-deny=on", "--denied-message=" + l.Message, "--permission-code=" + l.Code}
	if !l.From.IsZero() {
		args = append(args, "--denied-from="+l.From.Format(timeLayout))
	}
	if !l.To.IsZero() {
		args = append(args, "--denied-to="+l.To.Format(timeLayout))
	}
	if l.Jobs {
		args = append(args, "--scheduled-jobs-deny=on")
	}
	return args
}

// Unlock lets sessions into the infobase again, and with jobs its
// scheduled jobs.
func (c *Client) Unlock(ctx context.Context, ib string, a Auth, jobs bool) error {
	args := []string{"--sessions-deny=off"}
	if jobs {
		args = append(args, "--scheduled-jobs-deny=off")
	}
	_, err := c.onBase(ctx, "infobase update", ib, a, args...)
	return err
}

// Restore puts back the lock that Info read: what was there before a push.
func (c *Client) Restore(ctx context.Context, ib string, a Auth, was *Infobase) error {
	args := []string{"--sessions-deny=off"}
	if was.SessionsDeny {
		args = lockArgs(Lock{Message: was.Message, Code: was.Code, From: was.From, To: was.To})
	}
	args = append(args, "--scheduled-jobs-deny="+onOff(was.JobsDeny))
	_, err := c.onBase(ctx, "infobase update", ib, a, args...)
	return err
}

// onBase runs rac words on the infobase ib as its user a, args after.
func (c *Client) onBase(ctx context.Context, words, ib string, a Auth, args ...string) (string, error) {
	return c.in(ctx, words, slices.Concat([]string{"--infobase=" + ib}, a.args(), args)...)
}

// ofBase is --infobase=ib, or nothing for the whole cluster.
func ofBase(ib string) []string {
	if ib == "" {
		return nil
	}
	return []string{"--infobase=" + ib}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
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
		ss, err := c.Sessions(ctx, ib)
		if err != nil {
			return nil, err
		}
		left = slices.DeleteFunc(ss, func(s Session) bool { return !pick(s) })
		if len(left) == 0 || round == rounds {
			break
		}
		for _, s := range left {
			args := []string{"--session=" + s.ID}
			if message != "" {
				args = append(args, "--error-message="+message)
			}
			if _, err := c.in(ctx, "session terminate", args...); err != nil {
				why[s.ID] = err.Error()
				continue
			}
			ended[s.ID] = s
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
