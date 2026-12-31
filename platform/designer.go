// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/assanoff/one/trace"
)

// Conn is how the Designer reaches a base.
type Conn struct {
	Name     string // what people call the base; "" for a scratch one
	File     string // a file base folder, or
	Server   string // a cluster
	Ref      string // and a base in it
	User     string
	Password string
	UC       string // the permission code that lets in past a lock of sessions
}

// args are the connection options of 1cv8.
func (c Conn) args() []string {
	var a []string
	if c.File != "" {
		a = append(a, "/F", c.File)
	} else {
		a = append(a, "/S", c.Server+`\`+c.Ref)
	}
	if c.UC != "" {
		a = append(a, "/UC"+c.UC)
	}
	if c.User != "" {
		a = append(a, "/N", c.User)
	}
	if c.Password != "" {
		a = append(a, "/P", c.Password)
	}
	return a
}

// Runner starts the platform. Zero values are usable but for Exe.
type Runner struct {
	Exe     string        // 1cv8.exe
	LogDir  string        // where the /Out logs go; "" = a temporary folder
	Preview bool          // say the steps, run nothing
	Verbose bool          // print the whole log, noise included
	Quiet   bool          // print a log only when the run failed
	Timeout time.Duration // one run; 0 = no limit
	TempDir string        // where a run keeps its scratch files; "" = the system's
	Out     io.Writer     // progress and logs; nil = discard

	// OnAgent is a run whose log is read far from here: a failed one points at
	// its file on the server, not at the flags of a command.
	OnAgent bool

	// NoLog prints no log, a failed run's either: the caller prints what
	// it wants of the Result.
	NoLog bool

	// Check, when set, is asked before every start, a plan's too, what of
	// the platform is started on what base with what options; its error is
	// the run's, and nothing starts. An agent keeps its list of what it may
	// run here. mode is DESIGNER, ENTERPRISE or CREATEINFOBASE.
	Check func(mode string, conn Conn, opts []string) error

	// Exec runs the program, nil: as a process. A test puts a fake here.
	Exec func(ctx context.Context, exe string, args []string) error
}

// Result is what a run of the Designer left in its log.
type Result struct {
	Log     string   // the whole log, decoded
	Lines   []string // the log without the noise
	Hidden  int      // lines of noise dropped
	LogFile string
	Cut     bool // the run was stopped, by Ctrl+C or Timeout: the log may lack its end
}

// Designer runs 1cv8 DESIGNER against the base with the given batch
// options, e.g. "/DumpCfg", "x.cf". step is one of steps; it names the log
// file too.
func (r *Runner) Designer(ctx context.Context, conn Conn, step string, opts ...string) (*Result, error) {
	return r.batch(ctx, "DESIGNER", conn, step, opts)
}

// Enterprise runs the client, 1cv8 ENTERPRISE, in batch: with the startup
// dialogs and messages off, a client that needs a window to log in ends
// with an error in its log rather than waits. What the code it runs says
// with Сообщить() goes to the log too (Messages). A client the code does
// not end, or one that shows a window later (an error, a question), runs
// until Timeout. opts are e.g. "/C", "..." or "/Execute", "x.epf".
func (r *Runner) Enterprise(ctx context.Context, conn Conn, step string, opts ...string) (*Result, error) {
	return r.batch(ctx, "ENTERPRISE", conn, step, opts)
}

// batch runs 1cv8 in mode on the base without its startup dialogs and
// messages.
func (r *Runner) batch(ctx context.Context, mode string, conn Conn, step string, opts []string) (*Result, error) {
	if err := r.check(mode, conn, opts); err != nil {
		return nil, err
	}
	args := append([]string{mode}, conn.args()...)
	args = append(args, "/DisableStartupDialogs", "/DisableStartupMessages")
	return r.run(ctx, conn, step, args, opts)
}

func (r *Runner) check(mode string, conn Conn, opts []string) error {
	if r.Check == nil {
		return nil
	}
	return r.Check(mode, conn, opts)
}

// RunResult is what a run of the client said: the lines of its log.
type RunResult struct {
	Messages []string `json:"messages"`
}

// Messages are the lines of the log of a client's run, empty ones dropped.
func Messages(res *Result) *RunResult {
	out := &RunResult{Messages: []string{}}
	if res == nil {
		return out
	}
	for l := range strings.SplitSeq(res.Log, "\n") {
		if l = strings.TrimRight(l, " \t"); strings.TrimSpace(l) != "" {
			out.Messages = append(out.Messages, l)
		}
	}
	return out
}

// WriteList writes a list file of the Designer (-listFile): UTF-8 with a
// BOM, a line each, CRLF.
func WriteList(path string, lines []string, perm fs.FileMode) error {
	var b strings.Builder
	b.WriteString("\ufeff")
	for _, l := range lines {
		b.WriteString(l + "\r\n")
	}
	return os.WriteFile(path, []byte(b.String()), perm)
}

// NoWindows is what the log of a client run in batch says when it needed
// a window: to log in, most often.
const NoWindows = "Запрещено использование окон"

// CreateInfobase makes a file base in dir: an empty one, or one from
// template, a .cf or a .dt.
func (r *Runner) CreateInfobase(ctx context.Context, dir, template string) (*Result, error) {
	var opts []string
	if template != "" {
		opts = []string{"/UseTemplate", template}
	}
	conn := Conn{File: dir}
	if err := r.check("CREATEINFOBASE", conn, opts); err != nil {
		return nil, err
	}
	return r.run(ctx, conn, "create", []string{"CREATEINFOBASE", "File=" + fileOf(dir)}, opts)
}

// fileOf is dir as File= of CREATEINFOBASE takes it (8.3.27): a path with a
// space needs quotes, and double ones, escaped by os/exec, it does not
// understand.
func fileOf(dir string) string {
	if strings.Contains(dir, " ") && !strings.Contains(dir, "'") {
		return "'" + dir + "'"
	}
	return dir
}

// Launch starts 1C for a person on conn and does not wait for it: the
// client (ENTERPRISE) or the Designer (DESIGNER), with the options given.
// thin starts the thin client, 1cv8c.exe next to the Designer. It returns
// the process id; with Preview it starts nothing.
func (r *Runner) Launch(ctx context.Context, conn Conn, mode string, thin bool, opts ...string) (int, error) {
	exe := r.Exe
	if thin {
		exe = filepath.Join(filepath.Dir(r.Exe), "1cv8c.exe")
		if _, err := os.Stat(exe); err != nil {
			return 0, fmt.Errorf("нет тонкого клиента %s", exe)
		}
	}
	if err := r.check(mode, conn, opts); err != nil {
		return 0, err
	}
	args := append(append([]string{mode}, conn.args()...), opts...)
	if r.command(ctx, exe, args); r.Preview {
		return 0, nil
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	return pid, cmd.Process.Release()
}

func (r *Runner) run(ctx context.Context, conn Conn, step string, head, opts []string) (*Result, error) {
	if r.Exe == "" {
		return nil, errors.New("не задан 1cv8.exe")
	}
	log, err := r.logFile(step)
	if err != nil {
		return nil, err
	}
	args := append(append(head, "/Out", log), opts...)
	words := stepWords(step, conn.Name)
	if words != "" {
		r.say(words)
	}
	if r.command(ctx, r.Exe, args); r.Preview {
		return &Result{LogFile: log}, nil
	}
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	run := r.Exec
	if run == nil {
		run = execProgram
	}
	start := time.Now()
	runErr := run(ctx, r.Exe, args)
	trace.Call(ctx, start, runErr, "1cv8", "шаг", step, "лог", log)
	res := &Result{LogFile: log, Cut: ctx.Err() != nil}
	if data, err := os.ReadFile(log); err == nil {
		res.Log = DecodeLog(data)
		res.Lines, res.Hidden = filter(res.Log)
	}
	if runErr != nil && errors.Is(ctx.Err(), context.Canceled) { // killed, 1cv8 only gives a code
		return res, ctx.Err()
	}
	switch {
	case runErr != nil && !r.NoLog:
		r.PrintLog(res)
	case !r.Quiet && !r.NoLog:
		r.printLines(res, res.Lines)
	}
	where := "лог: " + log
	if !r.OnAgent && !trace.On(ctx) {
		where += "; вызов 1cv8 покажет --debug"
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return res, fmt.Errorf("1cv8 не уложился в %s и остановлен (%s)", r.Timeout, where)
	case runErr != nil:
		return res, fmt.Errorf("%w (%s)", runErr, where)
	}
	return res, nil
}

// command tells --debug of a command line of 1cv8, that of a plan too. There is
// no --debug on an agent: the log of a plan has it when one is asked for it.
func (r *Runner) command(ctx context.Context, exe string, args []string) {
	line := render(exe, args)
	switch {
	case !r.Preview:
		trace.Log(ctx, "1cv8 запускается", "команда", line)
	case r.OnAgent && r.Verbose:
		r.say(line)
	default:
		trace.Log(ctx, "1cv8 с -n не запускается", "команда", line)
	}
}

// lastLines are how many lines of the log of a failed run are printed.
const lastLines = 20

// PrintLog prints the end of the log of a failed run, without the noise, and
// says how much of it is left out; all of it with Verbose.
func (r *Runner) PrintLog(res *Result) {
	lines := res.Lines[max(0, len(res.Lines)-lastLines):]
	r.printLines(res, lines)
	hidden := res.Hidden + len(res.Lines) - len(lines)
	if r.Out == nil || r.Verbose || hidden == 0 {
		return
	}
	hint := "все покажет -v"
	if r.OnAgent {
		hint += " или в " + res.LogFile
	}
	_, _ = fmt.Fprintf(r.Out, "    (скрыто строк лога: %d, %s)\n", hidden, hint)
}

// printLines prints lines of the log of a run, the whole log with Verbose.
func (r *Runner) printLines(res *Result, lines []string) {
	if r.Out == nil {
		return
	}
	if r.Verbose {
		if s := strings.TrimSpace(res.Log); s != "" {
			_, _ = fmt.Fprintln(r.Out, s)
		}
		return
	}
	for _, l := range lines {
		_, _ = fmt.Fprintln(r.Out, "    "+l)
	}
}

func (r *Runner) logFile(step string) (string, error) {
	dir := r.LogDir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "one-logs")
	}
	if !r.Preview {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, time.Now().Format("20060102-150405.000")+"-"+step+".log"), nil
}

// Step begins the line of a step. A plan names the steps in the same words, so
// each of its lines says that it is one.
func Step(plan bool) string {
	if plan {
		return "==> план: "
	}
	return "==> "
}

func (r *Runner) say(line string) {
	if r.Out != nil && !r.Quiet {
		_, _ = fmt.Fprintln(r.Out, Step(r.Preview)+line)
	}
}

// render is a command line as a person would type it, with the password
// and the permission code replaced by ***.
func render(exe string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, quote(exe))
	for _, a := range trace.HideArgs(args) {
		parts = append(parts, quote(a))
	}
	return strings.Join(parts, " ")
}

func quote(s string) string {
	if s == "" || strings.ContainsAny(s, " \t") {
		return `"` + s + `"`
	}
	return s
}

func execProgram(ctx context.Context, exe string, args []string) error {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return fmt.Errorf("1cv8 завершился с кодом %d", exit.ExitCode())
	}
	return err
}
