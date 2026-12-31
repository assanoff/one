// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/assanoff/one/config"
)

func TestParseParams(t *testing.T) {
	got, err := parseParams([]string{
		"Код=00123", "Пусто=", "Ч:=5", `Р:={"type":"CatalogRef.Items","id":"7f3c"}`, "Сп:=[1,2]", "Ф=a=b",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"Код":   "00123", // a string: codes are strings of digits
		"Пусто": "",
		"Ч":     json.Number("5"),
		"Р":     map[string]any{"type": "CatalogRef.Items", "id": "7f3c"},
		"Сп":    []any{json.Number("1"), json.Number("2")},
		"Ф":     "a=b",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("parseParams (-want +got):\n%s", diff)
	}
	if _, err := parseParams([]string{"Код=1", "Код:=2"}); err == nil {
		t.Error("one parameter given twice")
	}
	for _, bad := range []string{
		"Код", "=1", ":=1", "Ч:=", "Ч:={bad", "Ч:=1}", "Ч:=1 2",
		"1Код=x", "Имя с пробелом=x", "Код.Сч=x", // not a name 1C takes
	} {
		t.Run(bad, func(t *testing.T) {
			if _, err := parseParams([]string{bad}); err == nil {
				t.Error("no error")
			}
		})
	}
}

// dataHome is emptyHome with bases of every role in the configuration file,
// none of which exists: every command here must stop before connecting.
func dataHome(t *testing.T) {
	t.Helper()
	h := emptyHome(t)
	file := filepath.Join(h, "config.yaml")
	yml := `bases:
  live:
    server: no-such-host
    ref: live
    role: prod
  somewhere:
    server: no-such-host
    ref: somewhere
  gone:
    file: ` + filepath.Join(h, "gone") + `
    role: data
`
	if err := os.WriteFile(file, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", file)
}

func TestDataExitCodes(t *testing.T) {
	dataHome(t)
	code := filepath.Join(t.TempDir(), "code.bsl")
	if err := os.WriteFile(code, []byte("Результат = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"query", "-h"}, ExitOK},
		{[]string{"query"}, ExitUsage},
		{[]string{"query", "-b", "gone", "-o", "xml", "ВЫБРАТЬ 1"}, ExitUsage},
		{[]string{"query", "-b", "gone", "-p", "Код", "ВЫБРАТЬ 1"}, ExitUsage},
		{[]string{"query", "-b", "gone", "--limit", "-1", "ВЫБРАТЬ 1"}, ExitUsage},
		{[]string{"metadata", "-b", "gone", "Bogus"}, ExitUsage},
		{[]string{"call", "-b", "gone", "М.Ф", "не-json"}, ExitUsage},
		{[]string{"mcp", "serve", "-b", "gone", "--limit", "0"}, ExitUsage},
		{[]string{"mcp", "serve", "-b", "gone", "--idle-close", "-1s"}, ExitUsage},
		{[]string{"query", "-b", "gone", "ВЫБРАТЬ 1"}, ExitNotFound},
		{[]string{"query", "-b", "nosuch", "ВЫБРАТЬ 1"}, ExitNotFound},
		{[]string{"exec", "-b", "gone", code}, ExitNotFound},
		{[]string{"exec", "-b", "gone", "-p", "Файл", code}, ExitUsage},
		{[]string{"exec", "-b", "gone", "-p", "Объекты:=[1,", code}, ExitUsage},
		{[]string{"exec", "-b", "gone", "-p", "1Файл=x", code}, ExitUsage},
		{[]string{"run", "-b", "gone"}, ExitUsage},                                   // neither --command nor --execute
		{[]string{"run", "-b", "gone", "--command", "x", "--allow-prod"}, ExitUsage}, // no such flag
		{[]string{"run", "-b", "gone", "--execute", filepath.Join(t.TempDir(), "x.epf")}, ExitNotFound},
		{[]string{"run", "-b", "gone", "--command", "x"}, ExitNotFound},
		{[]string{"run", "-b", "live", "--command", "x"}, ExitRefused},
		{[]string{"run", "-b", "somewhere", "--command", "x"}, ExitRefused},
		// Prod: no reading, no running code, no MCP server.
		{[]string{"query", "-b", "live", "ВЫБРАТЬ 1"}, ExitRefused},
		{[]string{"describe", "-b", "live", "Справочник.Валюты"}, ExitRefused},
		{[]string{"exec", "-b", "live", "--rollback", code}, ExitRefused},
		{[]string{"call", "-b", "live", "М.Ф"}, ExitRefused},
		{[]string{"mcp", "serve", "-b", "live"}, ExitRefused},
		// A server base of no stated role may be prod: read it, but not change it.
		{[]string{"exec", "-b", "somewhere", code}, ExitRefused},
		{[]string{"mcp", "serve", "-b", "somewhere", "--write"}, ExitRefused},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			if got, _, stderr := run(t, tc.args...); got != tc.code {
				t.Errorf("exit %d, want %d\n%s", got, tc.code, stderr)
			}
		})
	}
}

// A refused base is refused before the text is read: exec and query do not
// wait for stdin first.
func TestRefusedBeforeStdin(t *testing.T) {
	dataHome(t)
	for _, args := range [][]string{{"exec", "-b", "live", "-"}, {"query", "-b", "live", "-"}} {
		t.Run(args[0], func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close() //nolint:errcheck // end of test
			defer w.Close() //nolint:errcheck // end of test
			root := NewRootCmd()
			root.SetIn(r) // never written to: a read would hang the test
			root.SetArgs(args)
			root.SetOut(&strings.Builder{})
			root.SetErr(&strings.Builder{})
			c, err := root.ExecuteContextC(t.Context())
			if code := Report(c, err, args); code != ExitRefused {
				t.Errorf("exit %d, want %d", code, ExitRefused)
			}
		})
	}
}

// TestStandsIn: with no copy with data the commands on data take the
// project's own base and say so once; not with --json, whose errors are
// alone on standard error, and not for a base named.
func TestStandsIn(t *testing.T) {
	ops := fakeAgent(t)
	const line = "база shop-one (копии с данными shop нет)\n"
	code := filepath.Join(t.TempDir(), "code.bsl")
	if err := os.WriteFile(code, []byte("Результат = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"query", "ВЫБРАТЬ 1"},
		{"metadata", "Catalogs"},
		{"exec", code},
		{"call", "М.Ф"},
		{"run", "--command", "x"},
		{"base", "dump", "-n"},
	} {
		for flag, want := range map[string]int{"": 1, "--json": 0, "-q": 0, "--base=shop-one": 0} {
			call := slices.Clone(args)
			if flag != "" {
				call = append(call, flag)
			}
			code, _, stderr := run(t, call...)
			if code != ExitOK || strings.Count(stderr, line) != want {
				t.Errorf("one %q: exit %d, the line %d times, want %d\n%s", call, code, strings.Count(stderr, line), want, stderr)
			}
		}
	}
	for _, op := range ops() {
		if !strings.HasSuffix(op, " shop-one") {
			t.Errorf("operation %s, not on shop-one", op)
		}
	}
}

// TestNoOldBase: a base X-dev is not taken for X-one, by any command, nor
// is X-one made in its place without a word.
func TestNoOldBase(t *testing.T) {
	h := emptyHome(t)
	makeBase(t, h, "shop-dev")
	dt := filepath.Join(h, "shop.dt")
	if err := os.WriteFile(dt, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(h, "conf", "shop"))
	for _, args := range [][]string{
		{"deploy"},
		{"cfg", "check"},
		{"query", "ВЫБРАТЬ 1"},
		{"mcp", "serve"},
		{"run", "--command", "x"},
		{"base", "open"},
		{"base", "open", "--designer"},
		{"base", "dump"},
		{"base", "restore", dt, "--yes"},
		{"base", "rm", "shop-one", "--yes"},
	} {
		code, _, stderr := run(t, args...)
		if code != ExitNotFound || !strings.Contains(stderr, "переименуйте каталог в shop-one") ||
			!strings.Contains(stderr, "projects.shop.dev: shop-dev") {
			t.Errorf("one %q: exit %d\n%s", args, code, stderr)
		}
	}
	if code, _, stderr := run(t, "query", "-b", "shop", "ВЫБРАТЬ 1"); code != ExitNotFound || strings.Contains(stderr, "shop-one") {
		t.Errorf("-b shop fell back: exit %d\n%s", code, stderr)
	}
}

// TestBehind: code that names what the database does not have is told that the
// database is behind the configuration one has loaded, when one knows it.
func TestBehind(t *testing.T) {
	h := emptyHome(t)
	shop, base := filepath.Join(h, "conf", "shop"), filepath.Join(h, "shop-one")
	a := &app{cfg: &config.Config{Home: h, Conf: filepath.Join(h, "conf")}}
	b := &config.Base{Name: "shop-one", File: base}
	t.Chdir(shop)
	const hint = "one deploy --update-db"
	noFunction := errors.New("Процедура или функция с указанным именем не определена (Новая)")
	if err := a.behind(b, noFunction); strings.Contains(err.Error(), hint) {
		t.Errorf("nothing is loaded: %v", err)
	}
	if err := putFiles(shop, map[string]string{".one/state/left.txt": "update-db File=" + base}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{noFunction, true},
		{errors.New("Переменная не определена (НовыйМодуль)"), true},
		{errors.New("Метод объекта не обнаружен (Новая)"), true},
		{errors.New("Поле объекта не обнаружено (Цвет)"), true},
		{errors.New("Поле не найдено \"Товары.Цвет\""), true},
		{errors.New("Таблица не найдена \"Справочник.Цвета\""), true},
		{config.NotFound("УчетТоваров.Новая: нет такой экспортной функции или процедуры"), true},
		{config.NotFound("НовыйМодуль: нет во внешнем соединении, у общего модуля должен стоять флаг Внешнее соединение"), true},
		{errors.New("Деление на 0"), false},
		{config.NotFound("нет файловой базы"), false},
	} {
		err := a.behind(b, tc.err)
		if !errors.Is(err, tc.err) || exitCode(err) != exitCode(tc.err) || err != nil && strings.Contains(err.Error(), hint) != tc.want {
			t.Errorf("%v: %v, want the hint %v", tc.err, err, tc.want)
		}
	}
	if err := a.behind(&config.Base{Name: "shop", File: filepath.Join(h, "shop")}, noFunction); strings.Contains(err.Error(), hint) {
		t.Errorf("another base: %v", err)
	}
}
