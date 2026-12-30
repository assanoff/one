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

// TestCheckBaseline: the first check makes the baseline; a moved line is an
// old error, another call a new one; a fixed error leaves the baseline.
func TestCheckBaseline(t *testing.T) {
	p := tree(t, files...)
	var out strings.Builder
	p.Out = &out
	log := ""
	p.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Out: &out}
	p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		path := args[slices.Index(args, "/Out")+1]
		if err := os.WriteFile(path, []byte("\xEF\xBB\xBF"+strings.ReplaceAll(log, "\n", "\r\n")), 0o644); err != nil {
			return err
		}
		if log == "" {
			return nil
		}
		return errors.New("код 101")
	}
	e := func(module string, line int, msg, code string) string {
		return fmt.Sprintf("{%s(%d,3)}: %s\n\t\t%s (Проверка: Сервер)\n", module, line, msg, code)
	}
	m, undef := "ОбщийМодуль.Отчеты.Модуль", "Переменная не определена (ТиповыеОтчеты)"
	a := e(m, 10, undef, "<<?>>ТиповыеОтчеты.Инициализировать(Отчет);")
	b := e(m, 40, undef, "<<?>>ТиповыеОтчеты.Схема(Отчет);")
	ctx, o := t.Context(), CheckOptions{}

	log = a + b
	if err := p.CheckModules(ctx, o); err != nil || !strings.Contains(out.String(), "еще не было") {
		t.Fatalf("the first check: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "Инициализировать") {
		t.Errorf("the errors of the baseline are printed:\n%s", out.String())
	}

	out.Reset()
	log = e(m, 12, undef, "<<?>>ТиповыеОтчеты.Инициализировать(Отчет);") + e(m, 42, undef, "<<?>>ТиповыеОтчеты.Схема(Отчет);")
	if err := p.CheckModules(ctx, o); err != nil || !strings.Contains(out.String(), "старых ошибок 2 (как в базовом списке), новых нет") {
		t.Errorf("lines moved: %v\n%s", err, out.String())
	}

	out.Reset()
	c := e(m, 50, undef, "<<?>>ТиповыеОтчеты.Новая(Отчет);")
	log = a + b + c
	err := p.CheckModules(ctx, o)
	if err == nil || !strings.Contains(err.Error(), "новых ошибок 1") || !strings.Contains(out.String(), "Новая(Отчет)") ||
		strings.Contains(out.String(), "Схема(Отчет)") {
		t.Errorf("a new call: %v\n%s", err, out.String())
	}

	out.Reset()
	log = a
	if err := p.CheckModules(ctx, o); err != nil || !strings.Contains(out.String(), "старых ошибок 1 (как в базовом списке), исправлено 1") {
		t.Errorf("one fixed: %v\n%s", err, out.String())
	}
	log = a + b // fixed is gone from the baseline: back, it is new
	if err := p.CheckModules(ctx, o); err == nil {
		t.Error("an error fixed and back is not new")
	}

	out.Reset()
	if err := p.CheckModules(ctx, CheckOptions{Baseline: true}); err != nil || !strings.Contains(out.String(), "Базовый список ошибок проверки (2)") {
		t.Errorf("--baseline: %v\n%s", err, out.String())
	}
	if err := p.CheckModules(ctx, o); err != nil {
		t.Errorf("after --baseline: %v", err)
	}

	out.Reset()
	log = a + b + "Модуль не откомпилирован\n" // a line unknown among errors: an error
	if err := p.CheckModules(ctx, o); err == nil || !strings.Contains(out.String(), "Модуль не откомпилирован") {
		t.Errorf("an unknown line: %v\n%s", err, out.String())
	}

	log = "Не удалось открыть базу\n" // not errors of modules: the platform failed
	p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		path := args[slices.Index(args, "/Out")+1]
		_ = os.WriteFile(path, []byte(log), 0o644)
		return errors.New("код 1")
	}
	if err := p.CheckModules(ctx, o); err == nil || !strings.Contains(err.Error(), "не выполнена") {
		t.Errorf("a failed run: %v", err)
	}
}

// TestDumpInfoAside: a load and an incremental dump run with the versions of
// the base in the tree's ConfigDumpInfo.xml; the tree keeps its committed
// file and the versions go to .one\state, until a dump brings a change.
func TestDumpInfoAside(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := git.Init(ctx, root); err != nil {
		t.Skip("нет git:", err)
	}
	at := time.Now().Add(-time.Hour)
	put(t, root, ".gitignore", ".one/\n", at)
	put(t, root, "Configuration.xml", "c", at)
	put(t, root, "Catalogs/Цены.xml", "цены", at)
	put(t, root, "ConfigDumpInfo.xml", "v1", at)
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
		if change {
			put(t, root, "Catalogs/Цены.xml", "новые цены", time.Now())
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

	next = "v2"
	if err := p.deploy(ctx, pl, o); err != nil {
		t.Fatal(err)
	}
	check("deploy", "v1", "v1", "v2")
	next = "v3"
	if err := p.deploy(ctx, pl, o); err != nil {
		t.Fatal(err)
	}
	check("another deploy", "v2", "v1", "v3")
	next, fail = "плохо", true
	if err := p.deploy(ctx, pl, o); err == nil {
		t.Fatal("a failed load is no error")
	}
	check("a failed load", "v3", "v1", "v3")
	fail = false
	if got := p.BaseDumpInfo(); got != kept {
		t.Errorf("BaseDumpInfo = %s", got)
	}

	next = "v4"
	if err := p.Export(ctx, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	check("a dump of nothing new", "v3", "v1", "v4")
	if dirty, err := p.Dirty(ctx); err != nil || len(dirty) != 0 {
		t.Errorf("the tree after a dump of nothing new: %q, %v", dirty, err)
	}
	next, change = "v5", true
	if err := p.Export(ctx, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	check("a dump of a change", "v4", "v5", "нет")
	if got := p.BaseDumpInfo(); got != info {
		t.Errorf("BaseDumpInfo after a dump of a change = %s", got)
	}
}
