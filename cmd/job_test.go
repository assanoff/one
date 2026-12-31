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
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/git"
)

// hold keeps the platform busy in a base of the stand until the func it
// returns is called.
func (s *stand) hold(t *testing.T, base string) func() {
	t.Helper()
	if err := putFiles(filepath.Join(s.home, "srv", base), map[string]string{"hold": ""}); err != nil {
		t.Fatal(err)
	}
	free := func() { _ = os.Remove(filepath.Join(s.home, "srv", base, "hold")) }
	t.Cleanup(func() {
		free()
		s.idle(t)
	})
	return free
}

// idle waits for the operations of the agent to end: they write to its folder,
// which the test is about to delete.
func (s *stand) idle(t *testing.T) {
	t.Helper()
	cfg, err := agent.LoadConfig(s.agentDir)
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		st, err := agent.ReadState(cfg)
		if err == nil && !slices.ContainsFunc(st.Ops, func(op agent.Op) bool { return op.Finished == nil }) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("операции агента не кончились за 10 с")
}

var opNumber = regexp.MustCompile(`^op_[0-9A-V]+\n$`)

// detached runs a command with -d and gives the number it prints: nothing
// else goes to stdout.
func detached(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := run(t, append(args, "-d", "--timeout", "1m")...) // an operation in the way is waited for
	if code != ExitOK || !opNumber.MatchString(out) {
		t.Fatalf("%q -d = %d %q\n%s", args, code, out, errOut)
	}
	return strings.TrimSpace(out)
}

// stopped runs a command and stops it with Ctrl-C in a moment.
func stopped(t *testing.T, args ...string) (int, string) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	var errOut bytes.Buffer
	root := NewRootCmd()
	root.SetOut(io.Discard)
	root.SetErr(&errOut)
	root.SetArgs(args)
	time.AfterFunc(300*time.Millisecond, stop)
	c, err := root.ExecuteContextC(ctx)
	return Report(c, err, args), errOut.String()
}

// TestDetach: -d starts the operation, prints its number and waits for
// nothing; the file it works on stays there.
func TestDetach(t *testing.T) {
	ops := fakeAgent(t)
	dir := t.TempDir()
	file := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("Сообщить(1);"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cf, code, epf := file("x.cf"), file("x.bsl"), file("x.epf")
	for _, tc := range []struct {
		args []string
		op   string
		says string
	}{
		{[]string{"cfg", "load", cf, "-b", "shop-one"}, "cfg.load shop-one", "остается на агенте: shop-one-load-"},
		{[]string{"cfg", "rollback", "-b", "shop-prod", "--allow-prod"}, "cfg.rollback shop-prod", "one job wait op_1"},
		{[]string{"cfg", "dump", "-b", "shop-prod"}, "cfg.dump shop-prod", "one job get op_1"},
		{[]string{"diff", "--pending", "shop-prod", "--full"}, "cfg.compare shop-prod", "one job log op_1 -f"},
		{[]string{"base", "dump", "-b", "shop-prod"}, "base.dump shop-prod", "one job get op_1"},
		{[]string{"base", "dump", "-b", "shop-prod", "--keep"}, "base.dump shop-prod", "one job get op_1"},
		{[]string{"exec", code, "-b", "shop-one"}, "data.exec shop-one", "one job wait op_1"},
		{[]string{"call", "М.Ф", "-b", "shop-one"}, "data.call shop-one", "one job wait op_1"},
		{[]string{"run", "-b", "shop-one", epf}, "enterprise.run shop-one", "остается на агенте: shop-one-run-"},
		{[]string{"run", "-b", "shop-one", "--command", "x"}, "enterprise.run shop-one", "one job wait op_1"},
	} {
		code, out, stderr := run(t, append(tc.args, "-d")...)
		if got := ops(); code != ExitOK || out != "op_1\n" || !slices.Equal(got, []string{tc.op}) || !strings.Contains(stderr, tc.says) {
			t.Errorf("%q -d = %d %q, operations %q\n%s", tc.args, code, out, got, stderr)
		}
		var got startedJob
		_, out, stderr = run(t, append(tc.args, "--detach", "--json", "-q")...)
		what, base, _ := strings.Cut(tc.op, " ")
		if err := json.Unmarshal([]byte(out), &got); err != nil || got != (startedJob{"op_1", what, base, "loc", "running"}) || stderr != "" {
			t.Errorf("%q -d --json -q = %+v, %v\n%s", tc.args, got, err, stderr)
		}
		ops()
		code, out, stderr = run(t, append(tc.args, "-d", "-n")...)
		if code != ExitOK || strings.Contains(out, "op_1") || !strings.Contains(stderr, "с -n в фон ничего не уходит") {
			t.Errorf("%q -d -n = %d %q\n%s", tc.args, code, out, stderr)
		}
		ops()
	}
}

// TestDetachRefused: what cannot go on without the command is refused before
// any work.
func TestDetachRefused(t *testing.T) {
	ops := fakeAgent(t)
	home := os.Getenv("ONE_HOME")
	makeBase(t, home, "here")
	local := filepath.Join(home, "here")
	file := filepath.Join(t.TempDir(), "x.cf")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const noAgent = "не через агента, а в фоне (-d) пока идут только операции агента"
	for _, tc := range []struct {
		args []string
		code int
		says string
	}{
		{[]string{"cfg", "load", file, "-b", local}, ExitRefused, noAgent},
		{[]string{"cfg", "rollback", "-b", local}, ExitRefused, noAgent},
		{[]string{"cfg", "dump", "-b", local}, ExitRefused, noAgent},
		{[]string{"diff", "--pending", local}, ExitRefused, noAgent},
		{[]string{"base", "dump", "-b", local}, ExitRefused, noAgent},
		{[]string{"exec", file, "-b", local}, ExitRefused, noAgent},
		{[]string{"call", "М.Ф", "-b", local}, ExitRefused, noAgent},
		{[]string{"run", "--command", "x", "-b", local}, ExitRefused, noAgent},
		{[]string{"run", "--command", "x", "-b", local, "-n"}, ExitRefused, noAgent},
		{[]string{"cfg", "load", file}, ExitRefused, "такую базу нужно назвать: one cfg load"}, // the project's base, as without -d
		{[]string{"diff", "--pending", file}, ExitUsage, "это файл .cf"},
		{[]string{"diff", "shop-one", "shop-prod"}, ExitUsage, "--detach работает только с --pending"},
		{[]string{"diff", "--pending", "shop-one", "--objects"}, ExitUsage, "--objects и --detach вместе нельзя"},
		{[]string{"cfg", "dump", "-o", file, "-b", "shop-one"}, ExitUsage, "one job get <номер> -o " + file},
		{[]string{"base", "dump", "-b", "shop-one", "-o", file}, ExitUsage, "one job get <номер> -o " + file},
		{[]string{"cfg", "load", file, "-b", "shop-prod"}, ExitRefused, "one push"},
		{[]string{"cfg", "rollback", "-b", "shop-prod"}, ExitRefused, "только с --allow-prod"},
		{[]string{"push", "--drop-rights", "--merge", "Role.Кладовщик", "--allow-prod"}, ExitUsage, "--drop-rights не работает с -d"},
		{[]string{"base", "lock", "-b", "shop-one"}, ExitUsage, "нет флага -d"},
		{[]string{"session", "kill", "-b", "shop-one"}, ExitUsage, "нет флага -d"},
		{[]string{"diff"}, ExitUsage, "--detach работает только с --pending"},
	} {
		code, out, stderr := run(t, append(tc.args, "-d")...)
		if got := ops(); code != tc.code || out != "" || len(got) > 0 || !strings.Contains(stderr, tc.says) {
			t.Errorf("%q -d = %d %q, operations %q, want %d and %q\n%s", tc.args, code, out, got, tc.code, tc.says, stderr)
		}
	}
}

// TestPushDetached: the comparison with git before the push is done all the
// same; after it one diff is as after any push.
func TestPushDetached(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.set(t, "shop-prod", conf(catalog("чужое")))
	s.commit(t, conf(catalog("2")))
	code, out, errOut := run(t, "push", "--allow-prod", "-d")
	if code != ExitRefused || out != "" || s.main(t, "shop-prod") != catalog("чужое") {
		t.Fatalf("a push over an edit = %d %q\n%s", code, out, errOut)
	}

	s.set(t, "shop-prod", conf(catalog("1")))
	code, out, errOut = run(t, "push", "--allow-prod", "-d")
	if code != ExitOK || !opNumber.MatchString(out) || !strings.Contains(errOut, "после F7 с git сверит one diff") ||
		!strings.Contains(errOut, "one diff shop-prod "+s.home) {
		t.Fatalf("push -d = %d %q\n%s", code, out, errOut)
	}
	id := strings.TrimSpace(out)
	code, out, errOut = run(t, "job", "wait", id)
	if code != ExitOK || out != "" || !strings.Contains(errOut, "дальше: F7 в Конфигураторе shop-prod") || s.main(t, "shop-prod") != catalog("2") {
		t.Errorf("job wait = %d %q\n%s", code, out, errOut)
	}
	code, out, _ = run(t, "job", "status", id)
	if code != ExitOK || !strings.Contains(out, "изменит F7: \n") || !strings.Contains(out, "***Справочник.Товары") {
		t.Errorf("job status = %d\n%s", code, out)
	}
	dir := t.TempDir()
	code, out, errOut = run(t, "job", "get", id, "-o", dir)
	if paths := strings.Fields(out); code != ExitOK || len(paths) != 2 || filepath.Dir(paths[0]) != dir {
		t.Errorf("job get = %d %q\n%s", code, out, errOut)
	}
	code, _, errOut = run(t, "job", "get", id, "-o", filepath.Join(s.home, "one.yaml"))
	if code != ExitUsage || !strings.Contains(errOut, "нужен каталог") {
		t.Errorf("two files into one = %d\n%s", code, errOut)
	}

	s.set(t, "shop-prod", conf(catalog("2"))) // F7
	code, out, errOut = run(t, "diff")
	if code != ExitOK || !strings.Contains(out, "отличий нет") {
		t.Errorf("diff after F7 = %d\n%s%s", code, out, errOut)
	}
}

// TestJobWait: the exit code and the output are of the command that started
// the operation.
func TestJobWait(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.set(t, "shop-test", conf(catalog("1")))

	id := detached(t, "run", "-b", "shop-test", "--command", "готово")
	if code, out, errOut := run(t, "job", "wait", id); code != ExitOK || out != "готово\n" {
		t.Errorf("a run that is done = %d %q\n%s", code, out, errOut)
	}
	id = detached(t, "run", "-b", "shop-test", "--command", "сбой")
	code, out, errOut := run(t, "job", "wait", id)
	if code != ExitError || out != "сбой\n" || !strings.Contains(errOut, "one: агент loc: enterprise.run shop-test: ") {
		t.Errorf("a run that failed = %d %q\n%s", code, out, errOut)
	}
	if code, out, _ = run(t, "job", "status", id); code != ExitOK || !strings.Contains(out, "failed") || !strings.Contains(out, "ошибка: ") {
		t.Errorf("its status = %d\n%s", code, out)
	}
	var j struct{ ID, Op, Base, Agent, State, Error string }
	code, out, _ = run(t, "job", "wait", id, "--json")
	if err := json.Unmarshal([]byte(out), &j); err != nil || code != ExitError || j.ID != id || j.Op != "enterprise.run" ||
		j.Base != "shop-test" || j.Agent != "loc" || j.State != agent.StateFailed || j.Error == "" {
		t.Errorf("job wait --json = %d %+v, %v", code, j, err)
	}

	// Changes nobody has accepted: the agent refuses the push.
	cf, _ := json.Marshal(conf(catalog("не принято")))
	if err := os.WriteFile(filepath.Join(s.home, "srv", "shop-test", mainOf), cf, 0o644); err != nil {
		t.Fatal(err)
	}
	id = detached(t, "push", "shop-test")
	if code, _, errOut = run(t, "job", "wait", id); code != ExitRefused {
		t.Errorf("a push that was refused = %d\n%s", code, errOut)
	}
	if _, out, _ = run(t, "job", "status", id); !strings.Contains(out, "непринятые правки, база не тронута") {
		t.Errorf("its status:\n%s", out)
	}

	id = detached(t, "diff", "--pending", "shop-test")
	if code, out, errOut = run(t, "job", "wait", id); code != ExitOK || !strings.Contains(out, "***Справочник.Товары") ||
		!strings.Contains(errOut, "отличается объектов: 1") {
		t.Errorf("a comparison = %d\n%s%s", code, out, errOut)
	}

	free := s.hold(t, "shop-test")
	id = detached(t, "cfg", "dump", "-b", "shop-test")
	code, _, errOut = run(t, "job", "wait", id, "--for", "100ms")
	if code != ExitWaited || !strings.Contains(errOut, "операция еще идет") {
		t.Errorf("job wait --for = %d\n%s", code, errOut)
	}
	code, out, errOut = run(t, "job", "wait", id, "--for", "100ms", "--json")
	if code != ExitWaited || !strings.Contains(out, `"state": "running"`) || !strings.Contains(errOut, `"STILL_RUNS"`) {
		t.Errorf("job wait --for --json = %d\n%s%s", code, out, errOut)
	}
	for _, d := range []string{"0", "-1s"} {
		if code, _, errOut = run(t, "job", "wait", id, "--for", d); code != ExitUsage {
			t.Errorf("--for %s = %d\n%s", d, code, errOut)
		}
	}
	if code, errOut = stopped(t, "job", "wait", id); code != ExitInterrupt || !strings.Contains(errOut, "one job cancel "+id) {
		t.Errorf("Ctrl-C in job wait = %d\n%s", code, errOut)
	}
	if _, out, _ = run(t, "job", "status", id, "--json"); !strings.Contains(out, `"state": "running"`) {
		t.Errorf("Ctrl-C in job wait stopped the operation:\n%s", out)
	}
	free()
	if code, _, errOut = run(t, "job", "wait", id, "--for", "1m"); code != ExitOK || !strings.Contains(errOut, "one job get "+id) {
		t.Errorf("job wait of a dump = %d\n%s", code, errOut)
	}
}

// TestJobGet: the files come under the names of the agent or as -o says, and
// stay there without --rm.
func TestJobGet(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-test", conf(catalog("1")))
	free := s.hold(t, "shop-test")
	id := detached(t, "base", "dump", "-b", "shop-test")
	if code, _, errOut := run(t, "job", "get", id); code != ExitRefused || !strings.Contains(errOut, "one job wait "+id) {
		t.Errorf("the files of what still runs = %d\n%s", code, errOut)
	}
	free()
	if code, _, errOut := run(t, "job", "wait", id); code != ExitOK {
		t.Fatalf("job wait = %d\n%s", code, errOut)
	}
	left := s.left(t)
	if len(left) != 1 || filepath.Ext(left[0]) != ".dt" {
		t.Fatalf("on the agent: %q", left)
	}
	name := filepath.Base(left[0])

	dir := t.TempDir()
	t.Chdir(dir)
	file := filepath.Join(dir, "new", "x.dt")
	for _, tc := range []struct{ out, want string }{
		{"", filepath.Join(dir, name)},
		{dir, filepath.Join(dir, name)},
		{"sub/", filepath.Join(dir, "sub", name)},
		{file, file},
	} {
		if code, out, errOut := run(t, "job", "get", id, "-n", "-o", tc.out); code != ExitOK || out != "" || !strings.Contains(errOut, tc.want) {
			t.Errorf("job get -n -o %q = %d %q\n%s", tc.out, code, out, errOut)
		}
		_ = os.Remove(tc.want)
		code, out, errOut := run(t, "job", "get", id, "-o", tc.out)
		if _, err := os.Stat(tc.want); err != nil || code != ExitOK || out != tc.want+"\n" {
			t.Errorf("job get -o %q = %d %q, want %q\n%s", tc.out, code, out, tc.want, errOut)
		}
	}
	if words, files := offered(t, "job", "get", "op_"); !slices.Equal(words, []string{id}) || files {
		t.Errorf("Tab offers %q, files %v", words, files)
	}
	var got struct{ Files []string }
	code, out, _ := run(t, "job", "get", id, "--json", "--rm")
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != ExitOK || len(got.Files) != 1 || len(s.left(t)) != 0 {
		t.Errorf("job get --json --rm = %d %q, left %q", code, out, s.left(t))
	}
	if code, _, errOut := run(t, "job", "get", id); code != ExitNotFound || !strings.Contains(errOut, "limits.keep-files") {
		t.Errorf("a file that is gone = %d\n%s", code, errOut)
	}
	if words, _ := offered(t, "job", "get", "op_"); len(words) > 0 {
		t.Errorf("Tab offers %q, whose file is gone", words)
	}
	id = detached(t, "diff", "--pending", "shop-test")
	run(t, "job", "wait", id)
	if code, _, errOut := run(t, "job", "get", id); code != ExitNotFound || !strings.Contains(errOut, "файлов нет") {
		t.Errorf("an operation without files = %d\n%s", code, errOut)
	}
}

// TestJobLog: without -f the log goes as far as it goes now.
func TestJobLog(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-test", conf(catalog("1")))
	free := s.hold(t, "shop-test")
	id := detached(t, "cfg", "dump", "-b", "shop-test")
	code, out, errOut := run(t, "job", "log", id)
	if code != ExitOK || strings.Contains(errOut, "старше") {
		t.Errorf("job log = %d\n%s%s", code, out, errOut)
	}
	if code, errOut = stopped(t, "job", "log", id, "-f"); code != ExitInterrupt || !strings.Contains(errOut, "идет дальше") {
		t.Errorf("Ctrl-C in job log -f = %d\n%s", code, errOut)
	}
	time.AfterFunc(200*time.Millisecond, free)
	code, whole, errOut := run(t, "job", "log", id, "-f")
	if code != ExitOK || len(whole) <= len(out) || !strings.HasPrefix(whole, out) || !strings.Contains(errOut, id+": done") {
		t.Errorf("job log -f = %d\n%s%s", code, whole, errOut)
	}
	var got map[string]string
	_, out, _ = run(t, "job", "log", id, "--json")
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["log"] != whole || got["state"] != "done" || got["agent"] != "loc" {
		t.Errorf("job log --json: %v\n%s", err, out)
	}
}

// TestJobCancel: an operation is stopped by its number; one that has ended,
// or another's with a key that only reads, is refused.
func TestJobCancel(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-prod", conf(catalog("1")))
	s.hold(t, "shop-prod")
	id := detached(t, "cfg", "rollback", "-b", "shop-prod", "--allow-prod")

	admin := os.Getenv("LOC_KEY")
	s.key(t, "reader", "read")
	if code, _, errOut := run(t, "job", "cancel", id); code != ExitRefused {
		t.Errorf("another's operation with a key that reads = %d\n%s", code, errOut)
	}
	t.Setenv("LOC_KEY", admin)

	if code, out, errOut := run(t, "job", "cancel", id, "-n"); code != ExitOK || out != "" || !strings.Contains(errOut, "==> план: остановить ") {
		t.Errorf("job cancel -n = %d %q\n%s", code, out, errOut)
	}
	if _, out, _ := run(t, "job", "status", id, "--json"); !strings.Contains(out, `"state": "running"`) {
		t.Errorf("job cancel -n stopped the operation:\n%s", out)
	}
	code, out, errOut := run(t, "job", "cancel", id)
	if code != ExitOK || out != "" || !strings.Contains(errOut, "прервана") || !strings.Contains(errOut, "one diff --pending shop-prod") {
		t.Errorf("job cancel = %d %q\n%s", code, out, errOut)
	}
	if code, _, errOut = run(t, "job", "cancel", id); code != ExitRefused || !strings.Contains(errOut, "уже кончилась: canceled") {
		t.Errorf("job cancel again = %d\n%s", code, errOut)
	}
	if code, _, errOut = run(t, "job", "wait", id); code != ExitError || !strings.Contains(errOut, "прервана") {
		t.Errorf("job wait of a cancelled one = %d\n%s", code, errOut)
	}
}

// TestJobPlan: a plan did nothing, so it is not in the list; its number finds
// it all the same.
func TestJobPlan(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-prod", conf(catalog("1")))
	code, _, errOut := run(t, "cfg", "rollback", "-b", "shop-prod", "-n")
	cfg, err := agent.LoadConfig(s.agentDir)
	if err != nil {
		t.Fatal(err)
	}
	s.idle(t)
	st, err := agent.ReadState(cfg)
	if err != nil || code != ExitOK || len(st.Ops) != 1 {
		t.Fatalf("the plan = %d, operations of the agent %+v, %v\n%s", code, st, err, errOut)
	}
	id := st.Ops[0].ID
	for _, args := range [][]string{{"job", "list"}, {"job", "list", "--json"}} {
		if code, out, errOut := run(t, args...); code != ExitOK || strings.Contains(out, id) {
			t.Errorf("%q = %d %q\n%s", args, code, out, errOut)
		}
	}
	if code, out, errOut := run(t, "job", "log", id); code != ExitOK || !strings.Contains(out, "==> план: ") {
		t.Errorf("job log = %d %q\n%s", code, out, errOut)
	}
}

// TestBusyBase: an operation refused for another one on the base waits for its
// end and goes on; Ctrl-C and --timeout end the wait, not the other one.
func TestBusyBase(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-test", conf(catalog("1")))
	file := filepath.Join(s.home, "x.cf")
	for _, tc := range []struct {
		name string
		args []string
		out  string // of stdout, a pattern
	}{
		{"waited for", []string{"cfg", "dump", "-o", file, "-b", "shop-test"}, `^\Q` + file + `\E\n$`},
		{"JSON", []string{"cfg", "dump", "-o", file, "-b", "shop-test", "--json"}, `^{\n  "cf": `},
		{"in the background", []string{"cfg", "dump", "-b", "shop-test", "-d"}, opNumber.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			free := s.hold(t, "shop-test")
			id := detached(t, "base", "dump", "-b", "shop-test")
			time.AfterFunc(700*time.Millisecond, free)
			code, out, errOut := run(t, tc.args...)
			if code != ExitOK || !regexp.MustCompile(tc.out).MatchString(out) ||
				strings.Count(errOut, "на базе shop-test идет base.dump, операция "+id+" (dev, уже ") != 1 ||
				!strings.Contains(errOut, "Ctrl+C") {
				t.Errorf("%q = %d %q\n%s", tc.args, code, out, errOut)
			}
			if opNumber.MatchString(out) {
				run(t, "job", "wait", strings.TrimSpace(out)) // the next hold is not for it
			}
		})
	}

	s.hold(t, "shop-test")
	id := detached(t, "base", "dump", "-b", "shop-test")
	code, out, errOut := run(t, "cfg", "dump", "-o", file, "-b", "shop-test", "--timeout", "300ms")
	if code != ExitRefused || out != "" || !strings.Contains(errOut, "уже идет операция "+id) || !strings.Contains(errOut, "ждали 300ms (--timeout)") {
		t.Errorf("--timeout = %d %q\n%s", code, out, errOut)
	}
	for _, args := range [][]string{{"cfg", "rollback", "-b", "shop-test", "-n"}, {"cfg", "dump", "-b", "shop-test", "-d", "-n"}} {
		if code, out, errOut := run(t, args...); code != ExitRefused || out != "" || !strings.Contains(errOut, "уже идет операция "+id) ||
			strings.Contains(errOut, "жду") {
			t.Errorf("a plan of a base that is busy: %q = %d %q\n%s", args, code, out, errOut)
		}
	}
	if code, errOut := stopped(t, "cfg", "dump", "-o", file, "-b", "shop-test"); code != ExitInterrupt || !strings.Contains(errOut, id) {
		t.Errorf("Ctrl-C = %d\n%s", code, errOut)
	}
	if _, out, _ := run(t, "job", "status", id, "--json"); !strings.Contains(out, `"state": "running"`) {
		t.Errorf("the wait has stopped the other operation:\n%s", out)
	}
}

// TestDumpPlace: a dump no -o places does not go into the files of a project:
// git would take it for a part of the configuration, and one release would
// refuse. Outside of a project it is in the current folder.
func TestDumpPlace(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.set(t, "shop-test", conf(catalog("1")))
	id := detached(t, "base", "dump", "shop-test")
	run(t, "job", "wait", id)
	elsewhere := t.TempDir()
	for dir, want := range map[string]string{s.shop(): filepath.Join(s.home, "art"), elsewhere: elsewhere} {
		t.Chdir(dir)
		for _, args := range [][]string{{"cfg", "dump", "-b", "shop-test"}, {"base", "dump", "shop-test"}, {"job", "get", id}} {
			code, out, errOut := run(t, args...)
			if file := strings.TrimSpace(out); code != ExitOK || filepath.Dir(file) != want {
				t.Errorf("one %q in %s = %d %q, want it in %s\n%s", args, dir, code, file, want, errOut)
			}
		}
	}
	if dirty, err := git.Open(s.shop()).Status(t.Context()); err != nil || len(dirty) > 0 {
		t.Errorf("git status: %q, %v", dirty, err)
	}
	code, out, errOut := run(t, "-C", s.shop(), "cfg", "dump", "-b", "shop-test", "-o", "here.cf")
	if code != ExitOK || strings.TrimSpace(out) != filepath.Join(s.shop(), "here.cf") {
		t.Errorf("-o = %d %q\n%s", code, out, errOut)
	}
}

// TestPushDetachedCall: the call that compares what was left delivering is one to
// paste, whatever the path.
func TestPushDetachedCall(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.set(t, "shop-test", conf(catalog("1")))
	cf := filepath.Join(s.home, "my file.cf")
	if err := os.Rename(s.release(t), cf); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "push", "shop-test", "-d", "--cf", cf)
	if code != ExitOK || !strings.Contains(errOut, "one diff shop-test '"+cf+"'") {
		t.Errorf("push -d = %d\n%s", code, errOut)
	}
	run(t, "job", "wait", strings.TrimSpace(out))
}

// TestPushAfterWait: a push that waited for another operation compares the base
// with git once more: the edit that has come meanwhile is not lost.
func TestPushAfterWait(t *testing.T) {
	for _, tc := range []struct {
		name, goods string // of the base after the wait
		args        []string
		code        int
	}{
		{"nothing new", "1", nil, ExitOK},
		{"an edit", "чужое", nil, ExitRefused},
		{"an edit, in the background", "чужое", []string{"-d"}, ExitRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStand(t)
			s.commit(t, conf(catalog("1")))
			s.set(t, "shop-test", conf(catalog("1")))
			s.commit(t, conf(catalog("2")))
			next := s.srv.Config.Handler
			var once sync.Once
			s.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut { // the comparison is done, the delivery is not begun
					once.Do(func() {
						free := s.hold(t, "shop-test")
						detached(t, "base", "dump", "shop-test")
						s.set(t, "shop-test", conf(catalog(tc.goods)))
						time.AfterFunc(500*time.Millisecond, free)
					})
				}
				next.ServeHTTP(w, r)
			})
			code, out, errOut := run(t, append([]string{"push", "shop-test"}, tc.args...)...)
			want := catalog("2")
			if tc.code != ExitOK {
				want = catalog(tc.goods)
			}
			if code != tc.code || s.main(t, "shop-test") != want || !strings.Contains(errOut, "жду ее конца") ||
				strings.Count(errOut, "сверка базы shop-test с git") != 2 {
				t.Errorf("push = %d, main %q\n%s%s", code, s.main(t, "shop-test"), out, errOut)
			}
			for _, f := range s.left(t) {
				if strings.Contains(f, "-push-") && !strings.Contains(f, "before") && !strings.Contains(f, "after") {
					t.Errorf("the upload is left: %s", f)
				}
			}
		})
	}
}

// TestJobAgents: the agents are asked all at once; one that does not answer is
// named and holds nobody.
func TestJobAgents(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-test", conf(catalog("1")))
	done := detached(t, "diff", "--pending", "shop-test")
	run(t, "job", "wait", done)
	s.hold(t, "shop-test")
	id := detached(t, "cfg", "dump", "-b", "shop-test")

	silent := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(silent.Close)
	file := filepath.Join(s.home, "one.yaml")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	mute := `  mute: {url: "` + silent.URL + `", fingerprint: "` + agent.Fingerprint(silent.Certificate().Raw) + `", key: "env:LOC_KEY"}` + "\n"
	both := "agent-wait: 300ms\ntab-wait: 300ms\n" + strings.Replace(string(text), "agents:\n", "agents:\n"+mute, 1) +
		"  mute-test: {agent: mute, role: dev}\n  here: {file: here, role: dev}\n"
	if err := os.WriteFile(file, []byte(both), 0o644); err != nil {
		t.Fatal(err)
	}

	const named = "агент mute не ответил за 300ms (agent-wait)"
	for _, tc := range []struct {
		args string
		code int
		ids  []string
		says string
	}{
		{"ls", ExitOK, []string{id, done}, named},
		{"ls -q", ExitOK, []string{id, done}, named},
		{"list --state running", ExitOK, []string{id}, named},
		{"list --state canceled", ExitOK, nil, "операций нет"},
		{"list --agent loc", ExitOK, []string{id, done}, ""},
		{"list -b shop-test", ExitOK, []string{id, done}, ""},
		{"list -b shop-prod", ExitOK, nil, "операций нет"},
		{"list --agent mute", ExitError, nil, named},
		{"list -b mute-test", ExitError, nil, named},
		{"list --agent nope", ExitNotFound, nil, "агент nope не описан"},
		{"list --state бежит", ExitUsage, nil, "queued, running, done, failed, canceled"},
		{"list -b here", ExitRefused, nil, "база here описана без агента"},
	} {
		code, out, errOut := run(t, append([]string{"job"}, strings.Fields(tc.args)...)...)
		var ids []string
		for line := range strings.Lines(out) {
			ids = append(ids, strings.Split(line, "\t")[0])
		}
		if code != tc.code || !slices.Equal(ids, tc.ids) || !strings.Contains(errOut, tc.says) || tc.says == "" && errOut != "" {
			t.Errorf("job %s = %d %q, want %d %q\n%s", tc.args, code, ids, tc.code, tc.ids, errOut)
		}
	}
	var list []struct{ ID, Agent, User, State string }
	_, out, _ := run(t, "job", "ls", "--json")
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 2 || list[0].ID != id || list[0].Agent != "loc" ||
		list[0].User != "dev" || list[0].State != agent.StateRunning || strings.Contains(out, `"result"`) {
		t.Errorf("job ls --json: %v\n%s", err, out)
	}

	if code, _, errOut := run(t, "job", "status", id); code != ExitOK {
		t.Errorf("job status with an agent that is silent = %d\n%s", code, errOut)
	}
	code, _, errOut := run(t, "job", "status", "op_NOPE")
	if code != ExitNotFound || !strings.Contains(errOut, "нет операции op_NOPE (агент loc): агент помнит операции только со своего последнего запуска") ||
		!strings.Contains(errOut, named) {
		t.Errorf("no such number = %d\n%s", code, errOut)
	}
	if code, _, errOut = run(t, "job", "status", "op_NOPE", "--agent", "mute"); code != ExitError || !strings.Contains(errOut, named) {
		t.Errorf("an agent that does not answer = %d\n%s", code, errOut)
	}
	if code, _, errOut = run(t, "job", "wait", ""); code != ExitUsage {
		t.Errorf("no number = %d\n%s", code, errOut)
	}

	for _, tc := range []struct {
		line string
		want []string
	}{
		{"job wait op_", []string{id}},
		{"job cancel op_", []string{id}},
		{"job log op_X", nil},
		{"job wait --agent loc op_", []string{id}},
		{"job wait --agent mute op_", nil},
		{"job get op_", nil},
		{"job wait " + id + " op_", nil},
	} {
		if words, files := offered(t, strings.Fields(tc.line)...); !slices.Equal(words, tc.want) || files {
			t.Errorf("Tab after %q: %q, files %v", tc.line, words, files)
		}
	}
}

// TestLostOperation: a connection that breaks off does not end the operation:
// the error tells its number, and the file it works on stays.
func TestLostOperation(t *testing.T) {
	h := emptyHome(t)
	var gone []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/ops", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id": "op_1", "state": "running"}`)
	})
	mux.HandleFunc("GET /v1/ops/op_1/log", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "начало\n")
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	})
	mux.HandleFunc("PUT /v1/files/", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") })
	mux.HandleFunc("DELETE /", func(_ http.ResponseWriter, r *http.Request) { gone = append(gone, r.URL.Path) })
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	settings(t, h, `agents:
  loc: {url: "`+srv.URL+`", fingerprint: "`+agent.Fingerprint(srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
bases:
  shop-test: {agent: loc, role: dev}
`)
	t.Setenv("LOC_KEY", "one_x")
	cf := filepath.Join(h, "x.cf")
	if err := os.WriteFile(cf, []byte("cf"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := run(t, "cfg", "load", cf, "-b", "shop-test")
	if code != ExitError || !strings.Contains(errOut, "связь прервалась") || !strings.Contains(errOut, "one job wait op_1") ||
		!strings.Contains(errOut, "загруженный .cf остался на агенте: shop-test-load-") || len(gone) > 0 {
		t.Errorf("a connection that broke off = %d, deleted %q\n%s", code, gone, errOut)
	}
}

// TestJobOldAgent: an agent that knows nothing of ?follow=false sends the log
// until the operation ends, and one says why it waits.
func TestJobOldAgent(t *testing.T) {
	h := emptyHome(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ops/op_1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id": "op_1", "state": "running"}`)
	})
	mux.HandleFunc("GET /v1/ops/op_1/log", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "начало\n")
		_ = http.NewResponseController(w).Flush()
		_, _ = io.WriteString(w, "конец\n")
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	settings(t, h, `agents:
  loc: {url: "`+srv.URL+`", fingerprint: "`+agent.Fingerprint(srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
`)
	t.Setenv("LOC_KEY", "one_x")
	code, out, errOut := run(t, "job", "log", "op_1")
	if code != ExitOK || out != "начало\nконец\n" || !strings.Contains(errOut, "журнал печатается до конца операции") {
		t.Errorf("job log = %d %q\n%s", code, out, errOut)
	}
}
