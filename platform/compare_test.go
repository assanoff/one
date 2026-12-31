// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/encoding/unicode"
)

const reportLegend = "\r\n\t***- Объект изменен\r\n\t-->- Объект присутствует только в основной конфигурации\r\n" +
	"\t<--- Объект присутствует только в файле\r\n\t^- Порядок объекта изменен\r\n\r\n"

// TestCompare: the keys of the Designer, and a report that is the legend
// alone is of equal configurations, an empty one is not.
func TestCompare(t *testing.T) {
	changed := "\t- ***Конфигурация.Магазин\r\n\t\t- Версия - Изменено\r\n\t\t- ***Справочник.Товары\r\n" +
		"\t\t\t- ***Справочник.Товары.Реквизит.Артикул\r\n\t\t- <--Справочник.Поставщики\r\n\t\t- ^Роль.Админ\r\n"
	// The order of the attributes is a change of the catalog, a place among
	// the other catalogs is not.
	order := "\t- Конфигурация.Магазин\r\n\t\t- Краткая информация (ред. 2.1) - Изменено\r\n" +
		"\t\t- Справочник.Склады\r\n\t\t\t^Порядок объекта изменен\r\n" +
		"\t\t- Справочник.Товары\r\n\t\t\t- Справочник.Товары.Реквизит.Артикул\r\n\t\t\t\t^Порядок объекта изменен\r\n" +
		"\t\t\t- Справочник.Товары.Реквизит.Цена\r\n\t\t\t\t^Порядок объекта изменен\r\n" +
		"\t\t- Перечисление.Ставки\r\n\t\t\t^Порядок объекта изменен\r\n\t\t\t- Перечисление.Ставки.ЗначениеПеречисления.НДС\r\n"
	with := filepath.Join(t.TempDir(), "x.cf")
	if err := os.WriteFile(with, []byte("main"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, report string
		same, ok     bool
		objects      []string
	}{
		{"equal", reportLegend, true, true, nil},
		{"changed", reportLegend + changed, false, true, []string{"Справочник.Товары", "Справочник.Поставщики", "Роль.Админ"}},
		{"no legend", changed, false, true, []string{"Справочник.Товары", "Справочник.Поставщики", "Роль.Админ"}},
		{"empty", "\r\n", false, false, nil},
		{"order", reportLegend + order, false, true, []string{"Справочник.Товары", "Перечисление.Ставки"}},
	} {
		var got []string
		r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
			if i := slices.Index(args, "/DumpCfg"); i >= 0 {
				return os.WriteFile(args[i+1], []byte("main"), 0o600)
			}
			got = args
			out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(tc.report)
			if err != nil {
				return err
			}
			return os.WriteFile(args[len(args)-1], []byte(out), 0o600)
		}}
		c, err := r.Compare(t.Context(), Conn{File: "b"}, "compare", MainCfg, with, true)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
		if err != nil {
			continue
		}
		if c.Same != tc.same || (c.Report == "") != tc.same || !slices.Equal(c.Objects(), tc.objects) ||
			c.First != "main" || c.Second != "x.cf" {
			t.Errorf("%s: %+v, objects %q", tc.name, c, c.Objects())
		}
		want := `/CompareCfg -FirstConfigurationType MainConfiguration -SecondConfigurationType File ` +
			`-SecondFile ` + with + ` -MappingRule ByObjectIDs -ReportType Full -ReportFormat txt -ReportFile`
		if !strings.Contains(strings.Join(got, " "), want) {
			t.Errorf("1cv8 %q lacks %s", got, want)
		}
	}
}

// TestCompareBy: how the objects are paired is told to the platform in every
// run of the comparison.
func TestCompareBy(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.cf"), filepath.Join(dir, "b.cf")
	for _, f := range []string{a, b} { // other bytes: the answer is checked by more runs
		if err := os.WriteFile(f, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for mapping, want := range map[string]string{
		ByIDs:   "b.cf -MappingRule ByObjectIDs -ReportType Brief",
		ByNames: "b.cf -MappingRule ByObjectNames -ReportType Brief",
	} {
		var got []string
		var out strings.Builder
		r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Out: &out, Exec: func(_ context.Context, _ string, args []string) error {
			got = append(got, strings.Join(args, " "))
			return os.WriteFile(args[len(args)-1], []byte("\t***- Объект изменен\r\n"), 0o600)
		}}
		c, err := r.CompareBy(t.Context(), Conn{File: "b"}, "diff-two", a, b, mapping, false)
		if out.String() != "==> Сравнение конфигураций\n" { // one line, however many the runs
			t.Errorf("printed\n%s", out.String())
		}
		if err != nil || !c.Same || len(got) != 5 {
			t.Errorf("%q: %+v, %v after %d runs", mapping, c, err, len(got))
		}
		for _, run := range got {
			if !strings.Contains(run, want) {
				t.Errorf("%q: 1cv8 %s", mapping, run)
			}
		}
	}
}

func TestRows(t *testing.T) {
	c := Comparison{Report: "\t***- Объект изменен\n\n" +
		"\t- ***Конфигурация.Магазин\n" +
		"\t\t- Версия - Различаются значения\n" +
		"\t\t\tФайл\n" +
		"\t\t- ^Справочник.Склады\n" +
		"\t\t\t\t< \"// было\"\n" +
		"\t\t\t\t> \"// стало\"\n" +
		"\t\t- <--Справочник.Поставщики"}
	want := []Row{
		{0, Changed, "Конфигурация.Магазин"},
		{1, "", "Версия - Различаются значения"},
		{2, "", "Файл"},
		{1, Moved, "Справочник.Склады"},
		{3, FirstOnly, `"// было"`},
		{3, SecondOnly, `"// стало"`},
		{1, SecondOnly, "Справочник.Поставщики"},
	}
	if got := c.Rows(); !slices.Equal(got, want) {
		t.Errorf("Rows = %+v, want %+v", got, want)
	}
}

// TestCompareSame: the platform's word that two configurations are the same
// is checked by their bytes, then by more runs.
func TestCompareSame(t *testing.T) {
	changed := reportLegend + "\t- ***Конфигурация.Магазин\r\n\t\t- ***Справочник.Товары\r\n"
	for _, tc := range []struct {
		name     string
		main, db string   // what is dumped
		reports  []string // of the runs of /CompareCfg, the last one again and again
		same     bool
		runs     int
	}{
		{"different at once", "2", "1", []string{changed}, false, 2}, // told twice
		{"the same bytes", "1", "1", []string{reportLegend}, true, 1},
		{"a false answer", "2", "1", []string{reportLegend, reportLegend, changed}, false, 4},
		{"the same in other bytes", "2", "1", []string{reportLegend}, true, 5},
	} {
		runs := 0
		r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
			opt := args[slices.Index(args, "/Out")+2:]
			switch opt[0] {
			case "/DumpCfg":
				return os.WriteFile(opt[1], []byte(tc.main), 0o600)
			case "/DumpDBCfg":
				return os.WriteFile(opt[1], []byte(tc.db), 0o600)
			}
			report := tc.reports[min(runs, len(tc.reports)-1)]
			runs++
			return os.WriteFile(args[len(args)-1], []byte("\ufeff"+report), 0o600)
		}}
		c, err := r.Compare(t.Context(), Conn{File: "b"}, "compare", DBCfg, MainCfg, false)
		if err != nil || c.Same != tc.same || runs != tc.runs || c.First != DBCfg || c.Second != MainCfg {
			t.Errorf("%s: %+v, %v after %d runs, want same %v after %d", tc.name, c, err, runs, tc.same, tc.runs)
		}
	}
}

// TestCompareLight: that there is no difference is asked twice, and nothing
// is dumped for it.
func TestCompareLight(t *testing.T) {
	changed := reportLegend + "\t- ***Конфигурация.Магазин\r\n\t\t- ***Справочник.Товары\r\n"
	for _, tc := range []struct {
		reports []string // of the runs, the last one again and again
		same    bool
		runs    int
	}{
		{[]string{reportLegend}, true, 2},
		{[]string{reportLegend, changed}, false, 3},
		{[]string{changed}, false, 2},
	} {
		runs := 0
		r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
			report := tc.reports[min(runs, len(tc.reports)-1)]
			runs++
			return os.WriteFile(args[len(args)-1], []byte("\ufeff"+report), 0o600)
		}}
		c, err := r.CompareLight(t.Context(), Conn{File: "b"}, "check", MainCfg, "a.cf", ByNames, false)
		if err != nil || c.Same != tc.same || runs != tc.runs {
			t.Errorf("%q: %+v, %v after %d runs, want same %v after %d", tc.reports, c, err, runs, tc.same, tc.runs)
		}
	}
}

// TestCompareRepeated: a report is taken when the platform has
// given it twice, for now and then one lacks some lines.
func TestCompareRepeated(t *testing.T) {
	const part = reportLegend + "\t- ***Конфигурация.Магазин\r\n\t\t- ***Справочник.Товары\r\n"
	const whole = part + "\t\t- <--Справочник.Поставщики\r\n"
	dir := t.TempDir()
	for _, f := range []string{"a.cf", "b.cf"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		reports []string // of the runs, the last one again and again; "" for another one each time
		objects int
		runs    int
	}{
		{"twice", []string{whole}, 2, 2},
		{"the first lacks a line", []string{part, whole}, 2, 3},
		{"the second lacks a line", []string{whole, part, whole}, 2, 3},
		{"a false answer first", []string{reportLegend, whole}, 2, 3},
		{"a false answer second", []string{whole, reportLegend, whole}, 2, 3},
		{"never the same", []string{""}, 0, 7},
	} {
		runs := 0
		r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
			report := tc.reports[min(runs, len(tc.reports)-1)]
			runs++
			if report == "" {
				report = part + strings.Repeat("\t\t- <--Справочник.Склады\r\n", runs)
			}
			return os.WriteFile(args[len(args)-1], []byte("\ufeff"+report), 0o600)
		}}
		a, b := filepath.Join(dir, "a.cf"), filepath.Join(dir, "b.cf")
		c, err := r.CompareBy(t.Context(), Conn{File: "b"}, "diff", a, b, ByIDs, false)
		if (err == nil) != (tc.objects > 0) || runs != tc.runs {
			t.Errorf("%s: %v after %d runs, want %d", tc.name, err, runs, tc.runs)
		}
		if err == nil && (c.Same || len(c.Objects()) != tc.objects || c.First != "a.cf") {
			t.Errorf("%s: %+v", tc.name, c)
		}
	}
}

// TestHas: a report names an object in Russian, so it is found by its name.
func TestHas(t *testing.T) {
	c := &Comparison{Report: reportLegend + "\t- ***Конфигурация.Магазин\r\n\t\t- ***Справочник.Товары\r\n" +
		"\t\t- <--ОбщийМодуль.ОбменДанными\r\n"}
	for object, want := range map[string]bool{
		"Catalog.Товары": true, "CommonModule.ОбменДанными": true, "CommonModule.Обмен": false, "Role.Кладовщик": false,
	} {
		if c.Has(object) != want {
			t.Errorf("Has(%s) = %v", object, !want)
		}
	}
}
