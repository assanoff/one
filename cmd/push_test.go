// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/prod"
)

func TestObjectDir(t *testing.T) {
	for in, want := range map[string]string{
		"Catalog.Товары":           "Catalogs/Товары",
		"Справочник.Товары":        "Catalogs/Товары",
		"ChartOfAccounts.Основной": "ChartsOfAccounts/Основной",
		"CommonModule.Обмен":       "CommonModules/Обмен",
		"FilterCriterion.ПоДате":   "FilterCriteria/ПоДате",
	} {
		if got, err := objectDir(in); err != nil || got != want {
			t.Errorf("objectDir(%s) = %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"Товары", "Catalog.", ".Товары", "Catalog.Товары/Ext", "Catalog.Т Т"} {
		if _, err := objectDir(in); err == nil {
			t.Errorf("objectDir(%q) takes a name that is not an object's", in)
		}
	}
}

func TestReleaseOf(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"shop-20261218-120000-abc1234.cf",
		"shop-20261219-120000-abc1234.cf",   // the newest of HEAD
		"shop-20261219-130000-def5678.cf",   // another commit
		"shop-x-20261219-140000-abc1234.cf", // another project
	} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := &app{cfg: &config.Config{Artifacts: dir}}
	got, err := a.releaseOf(&config.Project{Name: "shop"}, "abc1234")
	if err != nil || filepath.Base(got) != "shop-20261219-120000-abc1234.cf" {
		t.Errorf("releaseOf = %s, %v", got, err)
	}
	if _, err := a.releaseOf(&config.Project{Name: "shop"}, "0000000"); !strings.Contains(err.Error(), "one release") {
		t.Errorf("releaseOf of a commit not released = %v", err)
	}
}

func TestPushExitCodes(t *testing.T) {
	h := emptyHome(t)
	shop := filepath.Join(h, "conf", "shop")
	cfg := filepath.Join(h, "one.yaml")
	if err := os.WriteFile(cfg, []byte(`agents:
  loc: {url: "https://127.0.0.1:1", fingerprint: "AA:BB", key: "env:LOC_KEY"}
bases:
  shop-prod: {agent: loc, role: prod}
  shop-test: {file: '`+filepath.Join(h, "shop-test")+`'}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", cfg)
	t.Setenv("LOC_KEY", "one_x")
	for _, tc := range []struct {
		dir  string
		args []string
		code int
	}{
		{h, []string{"push"}, ExitNotFound},                      // not in a project
		{shop, []string{"push"}, ExitRefused},                    // prod without --allow-prod
		{shop, []string{"push", "shop-test"}, ExitRefused},       // not through an agent
		{shop, []string{"push", "-b", "shop-prod"}, ExitRefused}, // the same by -b
		{shop, []string{"push", "-b", "shop-test"}, ExitRefused},
		{shop, []string{"push", "-b", "nosuch-prod"}, ExitNotFound},
		{shop, []string{"push", "shop-test", "-b", "shop-prod"}, ExitUsage},   // two bases
		{shop, []string{"push", "shop-test", "-b", "shop-test"}, ExitRefused}, // one base twice
		{shop, []string{"push", "--merge", "Товары"}, ExitUsage},              // not an object's name
		{shop, []string{"push", "--drop-rights"}, ExitUsage},                  // of a merge alone
		{shop, []string{"push", "--no-backup"}, ExitUsage},                    // the .cf before is always kept
		{shop, []string{"push", "a", "b"}, ExitUsage},                         // one base
		{shop, []string{"push", "--allow-prod", "--cf", "нет.cf"}, ExitNotFound},
	} {
		t.Chdir(tc.dir) // not -C: it would leave the test in the folder
		if code, _, errOut := run(t, tc.args...); code != tc.code {
			t.Errorf("one %s in %s = %d, want %d: %s", strings.Join(tc.args, " "), tc.dir, code, tc.code, errOut)
		}
	}
}

// TestAgentChangeExitCodes: exec, call and cfg load go to the agent of a
// base, and stop here already where the agent would refuse.
func TestAgentChangeExitCodes(t *testing.T) {
	h := emptyHome(t)
	cfg := filepath.Join(h, "one.yaml")
	if err := os.WriteFile(cfg, []byte(`agents:
  loc: {url: "https://127.0.0.1:1", fingerprint: "AA:BB", key: "env:LOC_KEY"}
bases:
  shop-prod: {agent: loc, role: prod}
  shop-test: {agent: loc, role: data}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Mkdir(filepath.Join(h, "shop-one"), 0o755),
		os.WriteFile(filepath.Join(h, "shop-one", "1Cv8.1CD"), nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", cfg)
	t.Setenv("LOC_KEY", "one_x")
	t.Chdir(h)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"exec", "-b", "shop-prod", "--rollback", "x.bsl"}, ExitRefused},
		{[]string{"call", "-b", "shop-prod", "Модуль.Функция"}, ExitRefused},
		{[]string{"cfg", "load", "-b", "shop-prod", "x.cf"}, ExitRefused},
		{[]string{"cfg", "load", "-b", "shop-test", "нет.cf"}, ExitNotFound},
		{[]string{"base", "dump", "-b", "shop-prod", "--keep", "-o", "x.dt"}, ExitUsage},
		{[]string{"base", "dump", "-b", filepath.Join(h, "shop-one"), "--keep"}, ExitUsage}, // not an agent's
		{[]string{"cfg", "load", "-b", "shop-test", "--update-db", "нет.cf"}, ExitRefused},  // F7 is a person's
		{[]string{"cfg", "rollback", "-b", "shop-prod"}, ExitRefused},                       // prod without --allow-prod
		{[]string{"cfg", "rollback"}, ExitUsage},                                            // the base is always named
		{[]string{"cfg", "compare", "-b", "shop-prod", "--with", "old"}, ExitUsage},
		{[]string{"cfg", "compare", "-b", "shop-prod", "--with", "нет.cf"}, ExitNotFound},
		{[]string{"exec", "-b", "shop-test", "нет.bsl"}, ExitNotFound},
		{[]string{"run", "-b", "shop-prod", "--command", "x"}, ExitRefused}, // never on prod
		{[]string{"run", "-b", "shop-test", "--execute", "нет.epf"}, ExitNotFound},
	} {
		if code, _, errOut := run(t, tc.args...); code != tc.code {
			t.Errorf("one %s = %d, want %d: %s", strings.Join(tc.args, " "), code, tc.code, errOut)
		}
	}
}

func TestPrintReportSubject(t *testing.T) {
	r := &prod.Report{
		Project: "shop", CF: "shop-test-after-push.cf", CFDate: "2026-12-19", Base: "abc1234 2026-12-19 x",
		BaseIsHead: true, Old: []prod.Old{{Path: "Catalogs/A/Ext/ObjectModule.bsl", Commit: "f00 2026-12-01 y"}},
		Ours: []string{"Catalogs/B.xml"}, Diff: `C:\x\prod.diff`,
	}
	var b strings.Builder
	printReport(&b, r, prod.BaseSubject("shop-test"))
	out := b.String()
	for _, want := range []string{
		"shop: база shop-test (", "в базе shop-test СТАРАЯ версия", "у нас, ещё нет в базе shop-test",
		"патч отличий базы shop-test от git",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "прод") {
		t.Errorf("a test base is called prod:\n%s", out)
	}
	b.Reset()
	printReport(&b, r, prod.Prod)
	if !strings.Contains(b.String(), "shop: прод (") || !strings.Contains(b.String(), "на проде СТАРАЯ") {
		t.Errorf("prod report:\n%s", b.String())
	}
}

func TestFirstN(t *testing.T) {
	if got := firstN([]string{"a", "b", "c"}, 2); !slices.Equal(got, []string{"a", "b", "… и ещё 1"}) {
		t.Errorf("firstN = %q", got)
	}
	if got := firstN([]string{"a"}, 2); !slices.Equal(got, []string{"a"}) {
		t.Errorf("firstN = %q", got)
	}
}

// TestNamed: the Designer names an object in Russian, so what a push
// delivered is found in its report by the name.
func TestNamed(t *testing.T) {
	objects := []string{"Catalog.Товары", "Role.Кладовщик", "CommonModule.Обмен"}
	got := named(objects, []string{"Справочник.Товары", "ОбщийМодуль.ОбменДанными"})
	if !slices.Equal(got, []string{"Catalog.Товары"}) || len(objects) != 3 {
		t.Errorf("named = %q", got)
	}
}

// TestLostLines: a line for an object, with what a person needs to decide;
// what goes into the project by itself and what by hand.
func TestLostLines(t *testing.T) {
	files := t.TempDir()
	for _, f := range []string{"Configuration.xml", "Товары.xml", "Склады.xml"} {
		if err := os.WriteFile(filepath.Join(files, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := &prod.Report{
		Conflicts: []string{"Склады.xml"},
		Lost:      []string{"Товары.xml", "Товары/Ext/ObjectModule.bsl", "Цены.xml", "Склады.xml", "Configuration.xml"},
	}
	want := []string{
		"  Configuration (1)",
		"  Склады (1) – правили и у нас",
		"  Товары (1)",
		"  Товары/Ext (1) – на базе нет: удалён там или ещё не доставлен, git не знает",
		"  Цены (1) – на базе нет: удалён там или ещё не доставлен, git не знает",
	}
	if got := lostLines(r, files); !slices.Equal(got, want) {
		t.Errorf("lostLines =\n%s", strings.Join(got, "\n"))
	}
	if got := toGit(r, files, true); !strings.Contains(got, "руками") {
		t.Errorf("a conflict: %s", got)
	}
	r.Conflicts = nil
	if got := toGit(r, files, true); got != "one pull --apply" {
		t.Errorf("prod: %s", got)
	}
	if got := toGit(r, files, false); !strings.Contains(got, files) {
		t.Errorf("another base: %s", got)
	}
}

// TestDelivered: --merge takes the files of its objects, not of one whose
// name only starts the same.
func TestDelivered(t *testing.T) {
	files := []string{
		"Catalogs/Товары.xml", "Catalogs/Товары/Ext/ObjectModule.bsl", "Catalogs/ТоварыАрхив.xml",
		"Documents/Товары.xml", "Configuration.xml",
	}
	if got := delivered(files, []string{"Catalog.Товары"}); !slices.Equal(got, files[:2]) {
		t.Errorf("delivered = %q", got)
	}
}
