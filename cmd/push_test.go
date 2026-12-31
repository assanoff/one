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
	"github.com/assanoff/one/platform"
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
		{shop, []string{"push", "shop-test", "-b", "shop-prod"}, ExitUsage}, // two bases
		{shop, []string{"push", "shop-test", "-b", "shop-test"}, ExitUsage}, // one base twice
		{shop, []string{"push", "--merge", "Товары"}, ExitUsage},            // not an object's name
		{shop, []string{"push", "--drop-rights"}, ExitUsage},                // of a merge alone
		{shop, []string{"push", "--no-backup"}, ExitUsage},                  // the .cf before is always kept
		{shop, []string{"push", "a", "b"}, ExitUsage},                       // one base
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
		{[]string{"diff", "shop-prod", "нет.cf"}, ExitNotFound},
		{[]string{"exec", "-b", "shop-test", "нет.bsl"}, ExitNotFound},
		{[]string{"run", "-b", "shop-prod", "--command", "x"}, ExitRefused}, // never on prod
		{[]string{"run", "-b", "shop-test", "нет.epf"}, ExitNotFound},
	} {
		if code, _, errOut := run(t, tc.args...); code != tc.code {
			t.Errorf("one %s = %d, want %d: %s", strings.Join(tc.args, " "), code, tc.code, errOut)
		}
	}
}

// TestPrintReport: the report says what is changed on prod past git, what is not
// there yet and what waits for F7, each object once and with a note; "no
// differences" is said when there are none at all.
func TestPrintReport(t *testing.T) {
	head := prod.Report{Project: "shop", CF: "shop.cf", CFDate: "2026-12-19", Base: "abc1234 2026-12-19 x", BaseIsHead: true}
	waits := &platform.Comparison{Report: "	- ***Конфигурация.Магазин\n		- ***Справочник.Товары"}
	none := &platform.Comparison{Same: true}
	const first = "shop: прод (shop.cf, 2026-12-19), в git это abc1234 2026-12-19 x"
	for _, tc := range []struct {
		name string
		of   prod.Subject
		do   func(r *prod.Report)
		want string
	}{
		{"nothing", prod.Prod, func(r *prod.Report) {
			r.Unaccepted = none
		}, first + "\n    отличий нет\n"},
		{"only the words", prod.Prod, func(r *prod.Report) {
			r.Noise = []string{"Catalogs/A.xml"}
		}, first + "\n    отличий нет (кроме записи XML, файлов: 1)\n"},
		{
			"only F7", prod.Prod, func(r *prod.Report) {
				r.Unaccepted = waits
			},
			first + "\n    все, по чему работает база данных, есть в git\n    ждут F7 на проде, в сверку с git не входят:\n      Справочник.Товары\n",
		},
		{
			"all", prod.Prod, func(r *prod.Report) {
				r.BaseIsHead = false
				r.Prod, r.Deleted = []string{"Catalogs/A.xml", "Catalogs/B.xml"}, []string{"Catalogs/B.xml"}
				r.Conflicts, r.Merged = []string{"Catalogs/C.xml"}, []string{"Catalogs/D.xml"}
				r.Ours = []string{"Catalogs/E.xml", "Catalogs/F.xml", "Roles/G.xml"}
				r.Unsure, r.Narrowed = []string{"Catalogs/F.xml"}, []string{"Roles/G.xml"}
				r.Old = []prod.Old{{Path: "Catalogs/H.xml", Commit: "f00 2026-12-01 y"}}
				r.Unaccepted, r.Diff = none, `C:\x\prod.diff`
			}, first + `, более новых коммитов там нет
    изменено на проде мимо git (файлов: 4):
      Catalogs/A (1)
      Catalogs/B (1): удален на базе
      Catalogs/C (1), правили и у нас
      Catalogs/D (1), все строки уже есть в git
    еще нет на проде (файлов: 4):
      Catalogs/E (1)
      Catalogs/F (1), не доставлено или удалено там: one не знает
      Catalogs/H (1), там версия f00 2026-12-01 y
      Roles/G (1), роль без части прав (--drop-rights): доставьте ее снова
    патч отличий прода от git: C:\x\prod.diff
`,
		},
		{
			"a base", prod.BaseSubject("shop-test"), func(r *prod.Report) {
				r.Ours = []string{"Catalogs/E.xml"}
			},
			strings.Replace(first, "прод (", "база shop-test (", 1) + "\n    еще нет в базе shop-test (файлов: 1):\n      Catalogs/E (1)\n",
		},
	} {
		r := head
		tc.do(&r)
		var b strings.Builder
		if printReport(&b, &r, tc.of); b.String() != tc.want {
			t.Errorf("%s:\n%s\nwant\n%s", tc.name, b.String(), tc.want)
		}
	}
}

func TestFirstN(t *testing.T) {
	if got := firstN([]string{"a", "b", "c"}, 2); !slices.Equal(got, []string{"a", "b", "... и еще 1"}) {
		t.Errorf("firstN = %q", got)
	}
	if got := firstN([]string{"a"}, 2); !slices.Equal(got, []string{"a"}) {
		t.Errorf("firstN = %q", got)
	}
}

// TestLostLines: a line for an object, with what a person needs to decide;
// what goes into the project by itself and what by hand.
func TestLostLines(t *testing.T) {
	const files = `C:\1C\conf\shop\.one\push\shop-test\files`
	r := &prod.Report{
		Conflicts: []string{"Склады.xml", "Цены.xml"},
		Merged:    []string{"Configuration.xml"},
		Deleted: []string{
			"Товары/Ext/ObjectModule.bsl", "Цены.xml", "Catalogs/Товары/Forms/Список.xml", "Catalogs/Нет.xml", "Catalogs/Нет/Ext/ObjectModule.bsl",
		},
		Lost: []string{
			"Товары.xml", "Товары/Ext/ObjectModule.bsl", "Цены.xml", "Склады.xml", "Configuration.xml",
			"Catalogs/Товары/Forms/Список.xml", "Catalogs/Нет.xml", "Catalogs/Нет/Ext/ObjectModule.bsl",
		},
	}
	want := []string{
		"  Catalogs/Нет (2): удален на базе",
		"  Catalogs/Товары (1): на базе удалено файлов 1",
		"  Configuration (1), все строки уже есть в git",
		"  Склады (1), правили и у нас",
		"  Товары (1)",
		"  Товары/Ext (1): на базе удалено файлов 1",
		"  Цены (1): удален на базе, правили и у нас",
	}
	if got := lostLines(r, r.Lost); !slices.Equal(got, want) {
		t.Errorf("lostLines =\n%s", strings.Join(got, "\n"))
	}
	if got := toGit(r, files, true); !strings.Contains(got, "руками") {
		t.Errorf("a conflict: %s", got)
	}
	r.Conflicts, r.Deleted = nil, nil
	if got := toGit(r, files, true); got != "one pull" {
		t.Errorf("prod: %s", got)
	}
	if got := toGit(r, files, false); !strings.Contains(got, files) || strings.Contains(got, "удал") {
		t.Errorf("another base: %s", got)
	}
	r.Deleted = []string{"Цены.xml"}
	if got := toGit(r, files, false); !strings.Contains(got, "удалить") {
		t.Errorf("another base, with a deletion: %s", got)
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
