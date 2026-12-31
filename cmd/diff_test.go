// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
)

// fakePlatform puts a 1cv8.exe that does not run where one looks for it:
// enough for -n.
func fakePlatform(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "1cv8", "8.3.27.2", "bin", "1cv8.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ProgramFiles", dir)
	t.Setenv("ProgramFiles(x86)", dir)
	t.Setenv("XDG_STATE_HOME", dir)
}

// diffHome is ibHome with two .cf files, one of them described as a base,
// and with the project in the folder of the test.
func diffHome(t *testing.T) string {
	t.Helper()
	h := ibHome(t)
	fakePlatform(t)
	makeBase(t, h, "shop-one")
	yml, err := os.ReadFile(filepath.Join(h, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"old.cf", "new.cf"} {
		if err := os.WriteFile(filepath.Join(h, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	yml = append(yml, "  vendor:\n    cf: '"+filepath.Join(h, "new.cf")+"'\n  server:\n    server: 1c.example.com\n    ref: x\n"...)
	if err := os.WriteFile(filepath.Join(h, "config.yaml"), yml, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h, "conf", "shop", ".git"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(h, "conf", "shop"))
	return h
}

// TestDiff: with two names one compares two configurations, with --pending the
// two of a base, as F7 will.
func TestDiff(t *testing.T) {
	h := diffHome(t)
	before, after := filepath.Join(h, "old.cf"), filepath.Join(h, "new.cf")
	const pending = "/CompareCfg -FirstConfigurationType DBConfiguration -SecondConfigurationType MainConfiguration " +
		"-MappingRule ByObjectIDs -ReportType "
	for _, tc := range []struct {
		args string
		code int
		says []string
	}{
		{"--pending -n", ExitOK, []string{filepath.Join(h, "shop-one"), pending + "Brief"}},
		{"--pending -n --full", ExitOK, []string{pending + "Full"}},
		{"--pending copy -n --objects", ExitOK, []string{filepath.Join(h, "copy"), pending}},
		{"--pending live -n", ExitOK, []string{filepath.Join(h, "live"), pending}}, // prod is only read
		{"--pending gone", ExitNotFound, []string{"нет базы gone"}},
		{"--pending vendor", ExitUsage, []string{"это файл .cf", "one diff vendor <вторая>"}},
		{"--pending copy live", ExitUsage, []string{"лишний аргумент live"}},
		{"--pending --db", ExitUsage, []string{"--db работает только с двумя конфигурациями"}},
		{"--pending copy --by-name", ExitUsage, []string{"--by-name работает только с двумя"}},
		{"--pending --all", ExitUsage, []string{"--all работает только в сверке проекта с продом"}},
		{"gone", ExitNotFound, []string{"нет проекта gone"}},
		{"copy", ExitUsage, []string{"copy не проект", "one diff copy <вторая>", "one diff --pending copy\n"}},
		{before, ExitUsage, []string{"не проект, а база или файл .cf", "one diff " + before + " <вторая>"}},
		{"--full", ExitUsage, []string{"--full работает только с двумя конфигурациями или с --pending"}},
		{"-b copy", ExitUsage, []string{"нет флага -b"}},
		{"live copy --prod-dir x", ExitUsage, []string{"--prod-dir работает только в сверке"}},
		{"live copy vendor", ExitUsage, []string{"лишний аргумент vendor"}},
		{"copy --with main", ExitUsage, []string{"нет флага --with"}},
		{before + " " + after + " --db", ExitUsage, []string{"--db работает для баз"}},
		{before + " " + after + " --full --objects", ExitUsage, nil},
		{before + " none.cf", ExitNotFound, []string{"нет файла"}},
		{before + " gone", ExitNotFound, []string{"нет базы gone"}},
		{before + " " + after + " -n", ExitOK, []string{
			"CREATEINFOBASE", "-FirstFile " + before, "-SecondFile " + after, "-MappingRule ByObjectIDs -ReportType Brief",
		}},
		{before + " vendor -n --by-name --full", ExitOK, []string{"-SecondFile " + after, "-MappingRule ByObjectNames -ReportType Full"}},
		{"live copy -n", ExitOK, []string{filepath.Join(h, "live") + " ", "/DumpCfg", "first.cf", "second.cf"}}, // prod is only read
		{"shop-one " + after + " -n --db", ExitOK, []string{"/DumpDBCfg"}},
	} {
		code, out, stderr := run(t, append([]string{"diff", "--debug"}, strings.Fields(tc.args)...)...)
		if code != tc.code || out != "" {
			t.Errorf("one diff %s: exit %d, want %d, stdout %q\n%s", tc.args, code, tc.code, out, stderr)
		}
		for _, s := range tc.says {
			if !strings.Contains(stderr, s) {
				t.Errorf("one diff %s: no %q in\n%s", tc.args, s, stderr)
			}
		}
	}
}

// TestDiffAgentBases: the .cf of a base behind an agent is dumped by it with a
// key that only reads, the main configuration or with --db the other one,
// and nothing stays there.
func TestDiffAgentBases(t *testing.T) {
	s := newStand(t)
	s.set(t, "shop-prod", conf("<a>1</a>\n"))
	s.set(t, "shop-test", conf("<a>1</a>\n"))
	accepted, _ := json.Marshal(conf("<a>2</a>\n"))
	if err := putFiles(filepath.Join(s.home, "srv", "shop-test"), map[string]string{mainOf: string(accepted)}); err != nil {
		t.Fatal(err)
	}
	s.key(t, "reader", "read")
	for _, tc := range []struct {
		args []string
		out  string
	}{
		{[]string{"--objects"}, "Catalog.Товары\n"},
		{[]string{"--objects", "--db"}, ""},
	} {
		code, out, errOut := run(t, append([]string{"diff", "shop-prod", "shop-test"}, tc.args...)...)
		if code != ExitOK || out != tc.out || strings.Count(errOut, "cfg.dump") != 2 {
			t.Errorf("%q: exit %d, %q\n%s", tc.args, code, out, errOut)
		}
		if left := s.left(t); len(left) > 0 {
			t.Errorf("left on the agent: %q", left)
		}
	}
}

// TestDiffPending: what F7 will change on one base, by its agent with a key
// that only reads and here, in the same words and the same JSON.
func TestDiffPending(t *testing.T) {
	s := newStand(t)
	files := conf("<a>1</a>\n")
	files["Catalogs/Бренды.xml"] = "<a>1</a>\n"
	s.set(t, "shop-test", files)
	files["Catalogs/Бренды.xml"] = "<a>2</a>\n"
	accepted, _ := json.Marshal(files)
	there := filepath.Join(s.home, "srv", "shop-test")
	if err := putFiles(there, map[string]string{mainOf: string(accepted)}); err != nil {
		t.Fatal(err)
	}
	s.set(t, "shop-prod", files)
	s.key(t, "reader", "read")
	for _, base := range []string{"shop-test", there} {
		code, out, errOut := run(t, "diff", "--pending", base)
		if code != ExitOK || !strings.Contains(out, "***Справочник.Бренды") ||
			!strings.Contains(errOut, "первая: конфигурация базы данных; вторая: основная конфигурация; отличается объектов: 1") {
			t.Errorf("%s: exit %d\n%s%s", base, code, out, errOut)
		}
		if code, out, errOut = run(t, "diff", "--pending", base, "--objects"); code != ExitOK || out != "Catalog.Бренды\n" {
			t.Errorf("%s --objects: exit %d\n%s%s", base, code, out, errOut)
		}
		var d cfgDiff
		code, out, errOut = run(t, "diff", "--pending", base, "--json")
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		if code != ExitOK || d.First != "db" || d.Second != "main" || d.Same || d.Report == "" ||
			!slices.Equal(d.Objects, []string{"Catalog.Бренды"}) {
			t.Errorf("%s --json: exit %d, %+v\n%s", base, code, d, errOut)
		}
	}
	code, out, errOut := run(t, "diff", "--pending", "shop-prod")
	if code != ExitOK || out != "" || !strings.Contains(errOut, "непринятых правок нет, F7 ничего не изменит") {
		t.Errorf("nothing pending: exit %d\n%s%s", code, out, errOut)
	}
	if left := s.left(t); len(left) > 0 {
		t.Errorf("left on the agent: %q", left)
	}
}

func TestCfgMergeExitCodes(t *testing.T) {
	h := diffHome(t)
	other := filepath.Join(h, "conf", "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	makeBase(t, h, "other-one")
	for _, tc := range []struct {
		args string
		code int
		says string
	}{
		{"vendor", ExitUsage, "one diff <база> <источник> --objects"},
		{"--take Catalog.Товары", ExitUsage, "нужно указать <источник>"},
		{"vendor --take Товары", ExitUsage, "нужно полное имя объекта"},
		{"vendor --take Справочник.Товары.Реквизит.Цена", ExitUsage, "объект берется целиком, например Catalog.Товары"},
		{"gone --take Catalog.Товары -b vendor", ExitRefused, "файл .cf, а не база"},
		{"vendor --take Catalog.Товары -b live", ExitRefused, "база live рабочая"},
		{"vendor --take Catalog.Товары -b live -n", ExitRefused, "база live рабочая"},
		{"vendor --take Catalog.Товары -b gone", ExitNotFound, "нет базы gone"},
		{"vendor --take Catalog.Товары -b other-one", ExitRefused, "one -C " + other + " cfg merge"},
	} {
		code, _, stderr := run(t, append([]string{"cfg", "merge"}, strings.Fields(tc.args)...)...)
		if code != tc.code || !strings.Contains(stderr, tc.says) {
			t.Errorf("one cfg merge %s: exit %d, want %d and %q\n%s", tc.args, code, tc.code, tc.says, stderr)
		}
	}
	t.Chdir(h)
	if code, _, stderr := run(t, "cfg", "merge", "vendor", "--take", "Catalog.Товары"); code != ExitNotFound {
		t.Errorf("outside a project: exit %d\n%s", code, stderr)
	}
}

// TestCfgMergeAgent: a base behind an agent gets objects from a commit only.
func TestCfgMergeAgent(t *testing.T) {
	ops := fakeAgent(t)
	for _, args := range [][]string{{"-b", "shop-prod"}, {"-b", "shop-test"}, nil} { // nil: the project's own
		code, _, stderr := run(t, append([]string{"cfg", "merge", "x.cf", "--take", "Catalog.Товары"}, args...)...)
		if got := ops(); code != ExitRefused || len(got) > 0 || !strings.Contains(stderr, "one push --merge") {
			t.Errorf("%q: exit %d, operations %q\n%s", args, code, got, stderr)
		}
	}
}

func TestObjectNames(t *testing.T) {
	got, err := objectNames(newCfgMergeCmd(&app{cfg: &config.Config{}}),
		[]string{"Справочник.Товары", " Role.Админ ", "catalog.Товары", ""})
	if want := []string{"Catalog.Товары", "Role.Админ"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v; want %q", got, err, want)
	}
}

func TestBaseCheck(t *testing.T) {
	h := diffHome(t)
	shop := filepath.Join(h, "shop-one")
	for _, tc := range []struct {
		args string
		code int
		says []string
	}{
		{"-n --debug", ExitOK, []string{shop, "/IBCheckAndRepair -LogAndRefsIntegrity -TestOnly"}},
		{"copy --repair -n --debug", ExitOK, []string{"before-repair-", "-ReIndex -LogIntegrity -RecalcTotals -BadRefNone", "-TestOnly"}},
		{"copy --repair --bad-refs clear --no-backup -n --debug", ExitOK, []string{"-LogAndRefsIntegrity -RecalcTotals -BadRefClear"}},
		{"copy --repair", ExitUsage, []string{"подтверждает --yes: one base check"}},
		{"copy --bad-refs clear", ExitUsage, []string{"--bad-refs работает только вместе с --repair"}},
		{"copy --no-backup", ExitUsage, []string{"--no-backup работает только вместе с --repair"}},
		{"copy --repair --bad-refs all", ExitUsage, []string{"нужно clear или create"}},
		{"copy --repair --bad-refs=", ExitUsage, []string{"нужно clear или create"}},
		{"live", ExitRefused, []string{"база live рабочая"}},
		{"live --repair --yes", ExitRefused, []string{"база live рабочая"}},
		{"server", ExitRefused, []string{"роль не указана"}},
		{"vendor", ExitRefused, []string{"файл .cf"}},
		{"gone", ExitNotFound, nil},
		{"copy live", ExitUsage, []string{"лишний аргумент live"}},
	} {
		code, _, stderr := run(t, append([]string{"base", "check"}, strings.Fields(tc.args)...)...)
		if code != tc.code {
			t.Errorf("one base check %s: exit %d, want %d\n%s", tc.args, code, tc.code, stderr)
		}
		for _, s := range tc.says {
			if !strings.Contains(stderr, s) {
				t.Errorf("one base check %s: no %q in\n%s", tc.args, s, stderr)
			}
		}
	}
	if left, err := filepath.Glob(filepath.Join(h, "copy", "before-repair-*")); err != nil || len(left) > 0 {
		t.Errorf("a preview or a refusal made a copy: %q, %v", left, err)
	}
}

// TestBaseCheckAgent: on a server a person checks a base.
func TestBaseCheckAgent(t *testing.T) {
	ops := fakeAgent(t)
	for _, b := range []string{"shop-prod", "shop-test"} {
		code, _, stderr := run(t, "base", "check", b, "--repair", "--yes")
		if got := ops(); code != ExitRefused || len(got) > 0 || !strings.Contains(stderr, "делает человек") {
			t.Errorf("%s: exit %d, operations %q\n%s", b, code, got, stderr)
		}
	}
}

// TestPrintCheck: errors in the base are a failure, and a list with none in
// it is [] in JSON.
func TestPrintCheck(t *testing.T) {
	res := baseCheck{Base: "shop"}
	if got := printed(t, &res); !strings.Contains(got, `"errors": []`) {
		t.Errorf("no errors: %s", got)
	}
	for _, tc := range []struct {
		o    repairOpts
		errs []ib.Problem
		says string // "" for no error
	}{
		{repairOpts{}, nil, ""},
		{repairOpts{}, []ib.Problem{{Where: "a"}}, "исправить: --repair"},
		{repairOpts{repair: true}, []ib.Problem{{Where: "a"}}, "только --bad-refs"},
		{repairOpts{repair: true, badRefs: ib.BadRefsClear}, []ib.Problem{{Where: "a"}}, "осталось ошибок: 1"},
	} {
		c := newBaseCheckCmd(&app{})
		c.SetOut(new(strings.Builder))
		c.SetErr(new(strings.Builder))
		err := (&app{}).printCheck(c, &baseCheck{Base: "shop", Errors: tc.errs}, tc.o)
		if (err == nil) != (tc.says == "") || err != nil && !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%+v: %v, want %q", tc, err, tc.says)
		}
	}
}
