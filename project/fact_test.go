// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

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

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

func put(t *testing.T, root, f, text string, at time.Time) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(f))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// TestClassify: the base of the test lost an edit of git (Old), has an edit
// of its own (Edit), only another order of types (Order), an object of its
// own (Extra) and one deleted from the tree (Gone); the tree changed one
// file since the sync (Changed), only the order of lines of a module (Swap)
// and of the values of an enumeration (Enums), and has one the base lacks
// (New).
func TestClassify(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := git.Init(ctx, root); err != nil {
		t.Skip("нет git:", err)
	}
	r := git.Open(root)
	commit := func(msg string) {
		t.Helper()
		if _, err := r.Run(ctx, "add", "-A"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(ctx, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", msg); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now().Add(-time.Hour)
	at := time.Now().Add(-time.Minute)
	old := "Catalogs/Old/Ext/ObjectModule.bsl"
	put(t, root, ".gitignore", ".one/\n", before)
	put(t, root, "Configuration.xml", "c", before)
	put(t, root, old, "v1\n", before)
	commit("v1")
	put(t, root, old, "v2\n", before)
	for _, f := range []string{"Catalogs/Edit.xml", "Catalogs/Changed.xml", "Catalogs/Same.xml"} {
		put(t, root, f, f+"\n", before)
	}
	put(t, root, "Catalogs/Order.xml", "<Type>\n<Type>a</Type>\n<Type>b</Type>\n</Type>\n", before)
	put(t, root, "Catalogs/New.xml", "new\n", before)
	commit("v2")
	put(t, root, "Catalogs/Changed.xml", "changed\n", time.Now())
	swap := "Catalogs/Swap/Ext/ObjectModule.bsl"
	put(t, root, swap, "a\nb\n", time.Now())
	enum, value := "Enums/Swap.xml", "<ChildObjects>\n<EnumValue>%s</EnumValue>\n<EnumValue>%s</EnumValue>\n</ChildObjects>\n"
	put(t, root, enum, fmt.Sprintf(value, "b", "a"), time.Now())

	p := &Project{Root: root, Name: "x"}
	base := p.snapDir("files")
	put(t, base, "Configuration.xml", "c", before)
	put(t, base, old, "v1\n", before)
	put(t, base, "Catalogs/Edit.xml", "edited in the Designer\n", before)
	put(t, base, "Catalogs/Changed.xml", "Catalogs/Changed.xml\n", before)
	put(t, base, "Catalogs/Same.xml", "Catalogs/Same.xml\n", before)
	put(t, base, "Catalogs/Order.xml", "<Type>\n<Type>b</Type>\n<Type>a</Type>\n</Type>\n", before)
	put(t, base, swap, "b\na\n", before)
	put(t, base, enum, fmt.Sprintf(value, "a", "b"), before)
	put(t, base, "Catalogs/Extra.xml", "only in the base\n", before)
	put(t, base, "Catalogs/Gone.xml", "deleted from the tree\n", before)
	if err := os.MkdirAll(p.snapDir("objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	trees := map[string]string{}
	for dir, index := range map[string]string{base: "index", root: "work.index"} {
		s := p.snap(dir, index)
		if _, err := s.Run(ctx, "add", "-A"); err != nil {
			t.Fatal(err)
		}
		out, err := s.Run(ctx, "write-tree")
		if err != nil {
			t.Fatal(err)
		}
		trees[index] = strings.TrimSpace(out)
	}
	s := p.snap(root, "work.index")
	saved := []string{"Catalogs/Gone.xml", "Catalogs/Same.xml"}

	d, err := p.classify(ctx, s, trees["index"], trees["work.index"], at, saved)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Catalogs/Changed.xml", "Catalogs/New.xml", old, swap, enum}; !slices.Equal(d.load, want) {
		t.Errorf("load = %q, want %q", d.load, want)
	}
	if want := []string{"Catalogs/New.xml", old}; !slices.Equal(d.old, want) {
		t.Errorf("old = %q, want %q", d.old, want)
	}
	if want := []string{"Catalogs/Edit.xml", "Catalogs/Extra.xml"}; !slices.Equal(d.edits, want) {
		t.Errorf("edits = %q, want %q", d.edits, want)
	}
	if !slices.Equal(d.gone, []string{"Catalogs/Gone.xml"}) {
		t.Errorf("gone = %q", d.gone)
	}

	// No state: the files win wherever they differ, an edit of the base too.
	d, err = p.classify(ctx, s, trees["index"], trees["work.index"], time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Catalogs/Changed.xml", "Catalogs/Edit.xml", "Catalogs/New.xml", old, swap, enum}; !slices.Equal(d.load, want) {
		t.Errorf("no state: load = %q, want %q", d.load, want)
	}
}

// TestDeployRuns: an empty plan runs nothing, whatever made it; a partial
// one loads its list.
func TestDeployRuns(t *testing.T) {
	p := tree(t, files...)
	var runs [][]string
	p.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
	p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		runs = append(runs, args)
		return nil
	}
	o := DeployOptions{NoCheck: true}
	put(t, p.snapDir("files"), dumpInfoName, "v1", time.Now()) // what fact is taken from
	for _, pl := range []*Plan{{}, {fact: true}} {
		if err := p.deploy(t.Context(), pl, o); err != nil || len(runs) != 0 {
			t.Fatalf("empty plan %+v: %v, runs %q", pl, err, runs)
		}
	}
	pl := &Plan{Objects: []string{"Catalogs/Цены"}, Files: []string{"Catalogs/Цены.xml"}, fact: true}
	if err := p.deploy(t.Context(), pl, o); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || !slices.Contains(runs[0], "-partial") || !slices.Contains(runs[0], "/LoadConfigFromFiles") {
		t.Errorf("partial plan ran %q", runs)
	}
}

// TestDBBehind: after a load the database is behind until it is updated or the
// base is another; only of the base loaded.
func TestDBBehind(t *testing.T) {
	p := tree(t, files...)
	var fail error
	p.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
	p.Runner.Exec = func(context.Context, string, []string) error {
		return fail
	}
	ctx, cf := t.Context(), filepath.Join(p.Root, "README.md")
	loadCfg := func(update bool) func() error {
		return func() error { return p.LoadCfg(ctx, cf, update) }
	}
	update := func() error { return p.UpdateDB(ctx) }
	load := func() error {
		pl := &Plan{Objects: []string{"Catalogs/Цены"}, Files: []string{"Catalogs/Цены.xml"}, fact: true}
		return p.deploy(ctx, pl, DeployOptions{NoCheck: true})
	}
	for _, tc := range []struct {
		name string
		do   func() error
		fail error
		want bool
	}{
		{"nothing loaded", func() error { return nil }, nil, false},
		{"files loaded", load, nil, true},
		{"not updated", update, errors.New("код 1"), true},
		{"updated", update, nil, false},
		{".cf loaded", loadCfg(false), nil, true},
		{".cf loaded and updated", loadCfg(true), nil, false},
		{"loaded again", load, nil, true},
		{"another base in its place", p.ForgetState, nil, false},
		{"and again", load, nil, true},
	} {
		fail = tc.fail
		if err := tc.do(); (err != nil) != (tc.fail != nil) {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := p.DBBehind(); got != tc.want {
			t.Errorf("%s: behind %v, want %v", tc.name, got, tc.want)
		}
	}
	other := &Project{Root: p.Root, Base: &config.Base{Name: "y-one", File: `C:\bases\y-one`}}
	if other.DBBehind() {
		t.Error("another base is behind too")
	}
}

// checkBench is a project in git, nothing committed, whose module check says log;
// out is what one said of it.
func checkBench(t *testing.T) (p *Project, log *string, out *strings.Builder) {
	t.Helper()
	log, out = new(""), &strings.Builder{}
	p = &Project{Root: t.TempDir(), Name: "x", Base: &config.Base{Name: "x-one", File: `C:\bases\x-one`}, Out: out}
	if err := git.Init(t.Context(), p.Root); err != nil {
		t.Skip("нет git:", err)
	}
	for _, f := range []string{
		"Configuration.xml", "Ext/SessionModule.bsl", "CommonModules/Отчеты.xml", "CommonModules/Отчеты/Ext/Module.bsl",
		"CommonModules/ОтчетыПечать/Ext/Module.bsl",
	} {
		write(t, p.Root, f)
	}
	p.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Out: out}
	p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		path := args[slices.Index(args, "/Out")+1]
		if err := os.WriteFile(path, []byte("\xEF\xBB\xBF"+strings.ReplaceAll(*log, "\n", "\r\n")), 0o644); err != nil {
			return err
		}
		if *log == "" {
			return nil
		}
		return errors.New("код 101")
	}
	return p, log, out
}

func commit(t *testing.T, p *Project) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"}} {
		if _, err := p.Repo().Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
}

// moduleError is an error as the log of the module check has it.
func moduleError(module string, line int, msg, code string) string {
	return fmt.Sprintf("{%s(%d,3)}: %s\n\t\t%s (Проверка: Сервер)\n", module, line, msg, code)
}

// TestFirstCheck: the errors of the first check are shown; those in the
// objects changed since the commit fail it and do not become known.
func TestFirstCheck(t *testing.T) {
	const undef = "Переменная не определена (Итог)"
	reports := moduleError("ОбщийМодуль.Отчеты.Модуль", 1, undef, "<<?>>Итог = 1;")
	other := moduleError("ОбщийМодуль.ОтчетыПечать.Модуль", 2, undef, "<<?>>Итог = 2;")
	session := moduleError("МодульСеанса", 3, undef, "<<?>>Итог = 3;")
	many := ""
	for i := range 12 {
		many += moduleError("ОбщийМодуль.ОтчетыПечать.Модуль", i, undef, fmt.Sprintf("<<?>>Много(%d);", i))
	}
	for _, tc := range []struct {
		name, log string
		commit    bool
		change    string // a file written after the commit
		noRepo    bool
		fresh     string // of the error; "" for none
		says      []string
	}{
		{name: "nothing changed", log: reports + session, commit: true, says: []string{"Старые ошибки (2)", "Итог = 1", "Итог = 3", "новых ошибок нет, старых 2"}},
		{
			name: "one changed", log: reports + other, commit: true, change: "CommonModules/Отчеты/Ext/Module.bsl",
			fresh: "новых ошибок 1, они выше; старых 1", says: []string{"Старые ошибки (1)", "Итог = 2", "Новые ошибки:", "Итог = 1"},
		},
		{
			name: "module of the configuration", log: reports + session, commit: true, change: "Ext/SessionModule.bsl",
			fresh: "новых ошибок 1, они выше", says: []string{"Новые ошибки:", "Итог = 3"},
		},
		{
			name: "new object", log: other + moduleError("ОбщийМодуль.Новый.Модуль", 1, undef, "<<?>>Новое;"), commit: true,
			change: "CommonModules/Новый/Ext/Module.bsl", fresh: "новых ошибок 1, они выше", says: []string{"Новые ошибки:", "Новое"},
		},
		{name: "many", log: many, commit: true, says: []string{"Старые ошибки (12)", "Много(9)", "... и еще 2, все в логе"}},
		{name: "no commit", log: reports + other, fresh: "модулей x-one: ошибок 2, они выше", says: []string{"коммита, с которым сравнить, нет", "Итог = 1"}},
		{name: "no git", log: reports, noRepo: true, fresh: "модулей x-one: ошибок 1, они выше", says: []string{"коммита, с которым сравнить, нет"}},
		{name: "no errors", says: []string{"ошибок нет"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, log, out := checkBench(t)
			*log = tc.log
			if tc.commit {
				commit(t, p)
			}
			if tc.change != "" {
				write(t, p.Root, tc.change)
				put(t, p.Root, tc.change, "Итог = 1;", time.Now())
			}
			if tc.noRepo {
				if err := os.RemoveAll(filepath.Join(p.Root, ".git")); err != nil {
					t.Fatal(err)
				}
			}
			for try := range 2 { // the second check has a baseline, and says the same
				err := p.CheckModules(t.Context(), CheckOptions{})
				if (err != nil) != (tc.fresh != "") || err != nil && !strings.Contains(err.Error(), tc.fresh) {
					t.Errorf("check %d: %v, want %q\n%s", try+1, err, tc.fresh, out)
				}
				for _, s := range tc.says {
					if try == 0 && !strings.Contains(out.String(), s) {
						t.Errorf("no %q in\n%s", s, out)
					}
				}
			}
			if strings.Contains(out.String(), "Много(10)") {
				t.Errorf("all the errors are printed:\n%s", out)
			}
		})
	}
}

// TestPlaces: an error the check met in two modes is one for a person; the
// baseline keeps both.
func TestPlaces(t *testing.T) {
	p, log, out := checkBench(t)
	one := moduleError("ОбщийМодуль.Отчеты.Модуль", 1, "Переменная не определена (Итог)", "<<?>>Итог = 1;")
	two := moduleError("ОбщийМодуль.Отчеты.Модуль", 2, "Процедура не определена (Х)", "<<?>>Х();")
	*log = one + two + strings.ReplaceAll(one+two, "Сервер", "Внешнее соединение")
	err := p.CheckModules(t.Context(), CheckOptions{})
	if err == nil || err.Error() != "проверка модулей x-one: ошибок 2, они выше" {
		t.Errorf("the error: %v", err)
	}
	want := `==> Ошибки:
    {ОбщийМодуль.Отчеты.Модуль(1,3)}: Переменная не определена (Итог)
        <<?>>Итог = 1; (Проверка: Сервер, Внешнее соединение)
    {ОбщийМодуль.Отчеты.Модуль(2,3)}: Процедура не определена (Х)
        <<?>>Х(); (Проверка: Сервер, Внешнее соединение)
`
	if !strings.HasSuffix(out.String(), want) {
		t.Errorf("printed\n%s\nwant\n%s", out, want)
	}
	err = p.CheckModules(t.Context(), CheckOptions{Extended: true, Modes: []string{"Server", "ThinClient"}})
	if err == nil {
		t.Error("other modes have no known errors yet")
	}
	out.Reset()
	if err := p.CheckModules(t.Context(), CheckOptions{Baseline: true}); err != nil {
		t.Fatal(err)
	}
	*log = one + two // fixed in one mode: nothing new
	if err := p.CheckModules(t.Context(), CheckOptions{}); err != nil {
		t.Errorf("after --baseline: %v\n%s", err, out)
	}
	*log = strings.ReplaceAll(one, "Сервер", "Внешнее соединение")
	if err := p.CheckModules(t.Context(), CheckOptions{}); err == nil {
		t.Error("an error in another mode is not new")
	}
}

// TestDeployChecksAgain: until a check of the modules passes a deploy checks
// them with nothing to load too. A load left unchecked is not passed.
func TestDeployChecksAgain(t *testing.T) {
	p, log, out := checkBench(t)
	broken := moduleError("ОбщийМодуль.Отчеты.Модуль", 1, "Переменная не определена (Итог)", "<<?>>Итог = 1;")
	put(t, p.snapDir("files"), dumpInfoName, "v1", time.Now())
	checks, said := 0, p.Runner.Exec
	p.Runner.Exec = func(ctx context.Context, exe string, args []string) error {
		if !slices.Contains(args, "/CheckModules") {
			return nil
		}
		checks++
		return said(ctx, exe, args)
	}
	ctx := t.Context()
	some := &Plan{Objects: []string{"CommonModules/Отчеты"}, Files: []string{"CommonModules/Отчеты.xml"}, fact: true}
	none := &Plan{fact: true}
	check := func(o CheckOptions) func(*Plan, DeployOptions) error {
		return func(*Plan, DeployOptions) error {
			return p.CheckModules(ctx, o)
		}
	}
	deploy := func(pl *Plan, o DeployOptions) error {
		return p.deploy(ctx, pl, o)
	}
	for _, tc := range []struct {
		name   string
		do     func(*Plan, DeployOptions) error
		pl     *Plan
		o      DeployOptions
		log    string
		checks int
		fails  bool
		left   bool // unchecked after it
	}{
		{"an error is loaded", deploy, some, DeployOptions{}, broken, 1, true, true},
		{"nothing to load", deploy, none, DeployOptions{}, broken, 1, true, true},
		{"nothing to load, the database asked for", deploy, none, DeployOptions{UpdateDB: true}, broken, 1, true, true},
		{"--no-check", deploy, none, DeployOptions{NoCheck: true}, broken, 0, false, true},
		{"it passes", deploy, none, DeployOptions{}, "", 1, false, false},
		{"passed before", deploy, none, DeployOptions{}, broken, 0, false, false},
		{"loaded with --no-check", deploy, some, DeployOptions{NoCheck: true}, "", 0, false, true},
		{"checked by itself, other modes", check(CheckOptions{Modes: []string{"Server"}}), nil, DeployOptions{}, "", 1, false, true},
		{"checked by itself", check(CheckOptions{}), nil, DeployOptions{}, "", 1, false, false},
		{"fails by itself", check(CheckOptions{}), nil, DeployOptions{}, broken, 1, true, true},
		{"taken for known", check(CheckOptions{Baseline: true}), nil, DeployOptions{}, broken, 1, false, false},
	} {
		*log, checks = tc.log, 0
		out.Reset()
		err := tc.do(tc.pl, tc.o)
		if (err != nil) != tc.fails || checks != tc.checks || p.Unchecked() != tc.left {
			t.Errorf("%s: %v, checks %d, unchecked %v; want %d, %v\n%s", tc.name, err, checks, p.Unchecked(), tc.checks, tc.left, out)
		}
	}
	for _, run := range []string{"/CheckModules", "/LoadConfigFromFiles"} {
		if err := p.setLeft(stepCheck, false); err != nil {
			t.Fatal(err)
		}
		p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
			if slices.Contains(args, run) {
				return errors.New("прервано")
			}
			return nil
		}
		if err := deploy(some, DeployOptions{}); err == nil || !p.Unchecked() {
			t.Errorf("%s broken off: %v, unchecked %v", run, err, p.Unchecked())
		}
	}
	if err := p.ForgetState(); err != nil || !p.Unchecked() {
		t.Errorf("another base in its place: %v, unchecked %v", err, p.Unchecked())
	}
}

// TestCheckOfAnotherKind: a kind of check with no known errors of its own takes
// the committed ones for old, but does not undo the failure of another kind.
func TestCheckOfAnotherKind(t *testing.T) {
	p, log, _ := checkBench(t)
	broken := moduleError("ОбщийМодуль.Отчеты.Модуль", 1, "Переменная не определена (Итог)", "<<?>>Итог = 1;")
	ctx, extended := t.Context(), CheckOptions{Extended: true}
	*log = broken
	if err := p.CheckModules(ctx, CheckOptions{}); err == nil || !p.Unchecked() {
		t.Fatalf("an error: %v, unchecked %v", err, p.Unchecked())
	}
	commit(t, p)
	put(t, p.snapDir("files"), dumpInfoName, "v1", time.Now())
	if err := p.deploy(ctx, &Plan{fact: true}, DeployOptions{Extended: true}); err != nil || !p.Unchecked() {
		t.Errorf("load --extended: %v, unchecked %v", err, p.Unchecked())
	}
	if err := os.RemoveAll(p.oneDir("check")); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckModules(ctx, extended); err != nil || !p.Unchecked() {
		t.Errorf("cfg check --extended: %v, unchecked %v", err, p.Unchecked())
	}
	*log = ""
	if err := p.CheckModules(ctx, CheckOptions{}); err != nil || p.Unchecked() {
		t.Errorf("no errors: %v, unchecked %v", err, p.Unchecked())
	}

	// The errors a first load brings with the commit fail nothing.
	*log = broken
	if err := os.RemoveAll(p.oneDir("check")); err != nil {
		t.Fatal(err)
	}
	said := p.Runner.Exec
	p.Runner.Exec = func(ctx context.Context, exe string, args []string) error {
		if !slices.Contains(args, "/CheckModules") {
			return nil
		}
		return said(ctx, exe, args)
	}
	pl := &Plan{Objects: []string{"CommonModules/Отчеты"}, Files: []string{"CommonModules/Отчеты.xml"}, fact: true}
	if err := p.deploy(ctx, pl, DeployOptions{}); err != nil || p.Unchecked() {
		t.Errorf("the first load: %v, unchecked %v", err, p.Unchecked())
	}
}

// TestCheckStopped: a check that was stopped has a log cut short: it is an
// error, and neither the known errors nor the mark change by it.
func TestCheckStopped(t *testing.T) {
	broken := moduleError("ОбщийМодуль.Отчеты.Модуль", 1, "Переменная не определена (Итог)", "<<?>>Итог = 1;")
	for _, failed := range []bool{false, true} {
		for _, timeout := range []time.Duration{0, 50 * time.Millisecond} { // 0 is Ctrl+C
			p, log, _ := checkBench(t)
			commit(t, p)
			if failed {
				put(t, p.Root, "CommonModules/Отчеты/Ext/Module.bsl", "x", time.Now())
			}
			*log = broken + strings.ReplaceAll(broken, "Итог", "Всего")
			_ = p.CheckModules(t.Context(), CheckOptions{})
			file := p.oneDir("check", "x-one-ThickClientOrdinaryApplication+Server+ExternalConnection.txt")
			was, err := os.ReadFile(file)
			if err != nil || p.Unchecked() != failed {
				t.Fatalf("the check before: %v, unchecked %v", err, p.Unchecked())
			}
			ctx, cancel := context.WithCancel(t.Context())
			said := p.Runner.Exec
			p.Runner.Exec = func(ctx context.Context, exe string, args []string) error {
				err := said(ctx, exe, args)
				if timeout == 0 {
					cancel()
				}
				<-ctx.Done()
				return err
			}
			p.Runner.Timeout, *log = timeout, broken
			err = p.CheckModules(ctx, CheckOptions{})
			cancel()
			now, _ := os.ReadFile(file)
			if err == nil || !strings.Contains(err.Error(), "не выполнена") || string(now) != string(was) || p.Unchecked() != failed {
				t.Errorf("--timeout %s, failed before %v: %v, unchecked %v, known\n%s\nwas\n%s", timeout, failed, err, p.Unchecked(), now, was)
			}
		}
	}
}

// TestQuietErrors: the errors a check fails by are printed with -q too, for its
// error points at them; the old ones are not.
func TestQuietErrors(t *testing.T) {
	p, log, out := checkBench(t)
	commit(t, p)
	p.Out, p.Runner.Quiet = nil, true
	put(t, p.Root, "CommonModules/Отчеты/Ext/Module.bsl", "x", time.Now())
	*log = moduleError("ОбщийМодуль.Отчеты.Модуль", 1, "Переменная не определена (Итог)", "<<?>>Новое = 1;") +
		moduleError("ОбщийМодуль.ОтчетыПечать.Модуль", 1, "Переменная не определена (Итог)", "<<?>>Старое = 1;")
	err := p.CheckModules(t.Context(), CheckOptions{})
	if err == nil || !strings.Contains(err.Error(), "они выше") || !strings.Contains(out.String(), "Новое = 1") || strings.Contains(out.String(), "Старое") {
		t.Errorf("%v\n%s", err, out)
	}
}

// TestCheckBaseline: the first check makes the baseline; a moved line is an
// old error, another call a new one; a fixed error leaves the baseline.
func TestCheckBaseline(t *testing.T) {
	p, said, out := checkBench(t)
	commit(t, p)
	e := moduleError
	m, undef := "ОбщийМодуль.Отчеты.Модуль", "Переменная не определена (ТиповыеОтчеты)"
	a := e(m, 10, undef, "<<?>>ТиповыеОтчеты.Инициализировать(Отчет);")
	b := e(m, 40, undef, "<<?>>ТиповыеОтчеты.Схема(Отчет);")
	ctx, o := t.Context(), CheckOptions{}

	*said = a + b
	if err := p.CheckModules(ctx, o); err != nil || !strings.Contains(out.String(), "новых ошибок нет, старых 2") {
		t.Fatalf("the first check: %v\n%s", err, out.String())
	}

	out.Reset()
	*said = e(m, 12, undef, "<<?>>ТиповыеОтчеты.Инициализировать(Отчет);") + e(m, 42, undef, "<<?>>ТиповыеОтчеты.Схема(Отчет);")
	if err := p.CheckModules(ctx, o); err != nil || !strings.Contains(out.String(), "новых ошибок нет, старых 2") {
		t.Errorf("lines moved: %v\n%s", err, out.String())
	}

	out.Reset()
	c := e(m, 50, undef, "<<?>>ТиповыеОтчеты.Новая(Отчет);")
	*said = a + b + c
	err := p.CheckModules(ctx, o)
	if err == nil || !strings.Contains(err.Error(), "новых ошибок 1") || !strings.Contains(out.String(), "Новая(Отчет)") ||
		strings.Contains(out.String(), "Схема(Отчет)") {
		t.Errorf("a new call: %v\n%s", err, out.String())
	}

	out.Reset()
	*said = a
	if err := p.CheckModules(ctx, o); err != nil || !strings.Contains(out.String(), "новых ошибок нет, старых 1") {
		t.Errorf("one fixed: %v\n%s", err, out.String())
	}
	*said = a + b // fixed is gone from the baseline: back, it is new
	if err := p.CheckModules(ctx, o); err == nil {
		t.Error("an error fixed and back is not new")
	}

	out.Reset()
	if err := p.CheckModules(ctx, CheckOptions{Baseline: true}); err != nil || !strings.Contains(out.String(), "ошибок 2, теперь они известные") {
		t.Errorf("--baseline: %v\n%s", err, out.String())
	}
	if err := p.CheckModules(ctx, o); err != nil {
		t.Errorf("after --baseline: %v", err)
	}

	out.Reset()
	*said = a + b + "Модуль не откомпилирован\n" // a line unknown among errors: an error
	if err := p.CheckModules(ctx, o); err == nil || !strings.Contains(out.String(), "Модуль не откомпилирован") {
		t.Errorf("an unknown line: %v\n%s", err, out.String())
	}

	*said = "Не удалось открыть базу\n" // not errors of modules: the platform failed
	if err := p.CheckModules(ctx, o); err == nil || !strings.Contains(err.Error(), "не выполнена") {
		t.Errorf("a failed run: %v", err)
	}
}

// TestDumpInfoAside: a load and an incremental dump run with the versions of
// the base in the tree's ConfigDumpInfo.xml; the tree keeps its committed
// file and the versions go to .one\state, until a dump brings a change.
func TestDumpInfoAside(t *testing.T) {
	v := func(n string) string { return versionsXML("Catalog.Цены a " + n) }
	ctx := t.Context()
	root := t.TempDir()
	if err := git.Init(ctx, root); err != nil {
		t.Skip("нет git:", err)
	}
	at := time.Now().Add(-time.Hour)
	put(t, root, ".gitignore", ".one/\n", at)
	put(t, root, "Configuration.xml", "c", at)
	put(t, root, "Catalogs/Цены.xml", "цены", at)
	put(t, root, "ConfigDumpInfo.xml", v("v1"), at)
	r := git.Open(root)
	if _, err := r.Run(ctx, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(ctx, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"); err != nil {
		t.Fatal(err)
	}
	p := &Project{Root: root, Name: "x", Base: &config.Base{Name: "x-one", File: `C:\bases\x-one`}}
	info, kept := filepath.Join(root, "ConfigDumpInfo.xml"), filepath.Join(root, ".one", "state", "ConfigDumpInfo.xml")
	read := func(f string) string {
		data, err := os.ReadFile(f)
		if err != nil {
			return "нет"
		}
		return string(data)
	}
	var seen, next string // the tree's file as the Designer ran, what it writes there
	var fail, change bool
	p.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
	p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		seen = read(info)
		if slices.Contains(args, "/LoadConfigFromFiles") && !slices.Contains(args, "-updateConfigDumpInfo") {
			t.Errorf("a load without -updateConfigDumpInfo: %q", args)
		}
		if i := slices.Index(args, "/DumpConfigToFiles"); i >= 0 {
			if slices.Contains(args, "-configDumpInfoOnly") {
				put(t, args[i+1], dumpInfoName, next, time.Now())
			} else if change {
				put(t, root, "Catalogs/Цены.xml", "новые цены", time.Now())
			}
			return nil
		}
		if err := os.WriteFile(info, []byte(next), 0o644); err != nil {
			return err
		}
		if fail {
			return errors.New("код 1")
		}
		return nil
	}
	check := func(step, wantSeen, wantInfo, wantKept string) {
		t.Helper()
		if seen != wantSeen || read(info) != wantInfo || read(kept) != wantKept {
			t.Errorf("%s: the Designer saw %s; the tree has %s, the state %s; want %s, %s, %s",
				step, seen, read(info), read(kept), wantSeen, wantInfo, wantKept)
		}
	}
	pl := &Plan{Objects: []string{"Catalogs/Цены"}, Files: []string{"Catalogs/Цены.xml"}, fact: true}
	o := DeployOptions{NoCheck: true}

	next = v("v2")
	if err := p.deploy(ctx, pl, o); err != nil {
		t.Fatal(err)
	}
	check("deploy", v("v1"), v("v1"), v("v2"))
	next = v("v3")
	if err := p.deploy(ctx, pl, o); err != nil {
		t.Fatal(err)
	}
	check("another deploy", v("v2"), v("v1"), v("v3"))
	next, fail = "плохо", true
	if err := p.deploy(ctx, pl, o); err == nil {
		t.Fatal("a failed load is no error")
	}
	check("a failed load", v("v3"), v("v1"), v("v3"))
	fail = false
	if got := p.BaseDumpInfo(); got != kept {
		t.Errorf("BaseDumpInfo = %s", got)
	}

	next = v("v4")
	if err := p.Export(ctx, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	check("a dump of nothing new", v("v3"), v("v1"), v("v4"))
	if dirty, err := p.Dirty(ctx); err != nil || len(dirty) != 0 {
		t.Errorf("the tree after a dump of nothing new: %q, %v", dirty, err)
	}
	next, change = v("v5"), true
	if err := p.Export(ctx, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	check("a dump of a change", v("v4"), v("v5"), "нет")
	if got := p.BaseDumpInfo(); got != info {
		t.Errorf("BaseDumpInfo after a dump of a change = %s", got)
	}
}
