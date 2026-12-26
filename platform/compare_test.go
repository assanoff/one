// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"context"
	"os"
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
	for _, tc := range []struct {
		name, report string
		same, ok     bool
		objects      []string
	}{
		{"equal", reportLegend, true, true, nil},
		{"changed", reportLegend + changed, false, true, []string{"Справочник.Товары", "Справочник.Поставщики", "Роль.Админ"}},
		{"no legend", changed, false, true, []string{"Справочник.Товары", "Справочник.Поставщики", "Роль.Админ"}},
		{"empty", "\r\n", false, false, nil},
	} {
		var got []string
		r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
			got = args
			out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(tc.report)
			if err != nil {
				return err
			}
			return os.WriteFile(args[len(args)-1], []byte(out), 0o600)
		}}
		c, err := r.Compare(t.Context(), Conn{File: "b"}, "compare", MainCfg, `C:\1C\x.cf`, true)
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
			`-SecondFile C:\1C\x.cf -ReportType Full -ReportFormat txt -ReportFile`
		if !strings.Contains(strings.Join(got, " "), want) {
			t.Errorf("1cv8 %q lacks %s", got, want)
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
