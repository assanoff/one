// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// rehearse does a merge of the source of the bench into what its base holds.
func (b *bench) rehearse(t *testing.T, drop bool, objects ...string) (*Rehearsal, error) {
	t.Helper()
	dir := t.TempDir()
	for name, c := range map[string]cfg{"source.cf": b.source, "was.cf": b.base} {
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := &ObjectMerge{
		Runner: b.Runner, Say: b.Say, Dir: dir, Source: "vendor.cf", Base: "shop-test", Objects: objects,
		DropRights: drop, Advice: Advice{Refs: "и их: %s", Rights: "и на них: %s", Parts: "не все"},
	}
	return m.Rehearse(t.Context(), filepath.Join(dir, "source.cf"), filepath.Join(dir, "was.cf"))
}

// TestRehearse: what a merge into a base would lose or change is told before
// it, and the base is not touched.
func TestRehearse(t *testing.T) {
	t.Parallel()
	price := rights("Catalog.Цены")
	both := strings.Replace(price, "</Rights>",
		"<object>\n<name>Catalog.Товары.Attribute.Новый</name>\n<right>View</right>\n</object>\n</Rights>", 1)
	lost := []LostRight{
		{"Role.Кладовщик", "Catalog.Цены"}, {"Role.Кладовщик", "Catalog.Товары.Attribute.Новый"},
	}
	for _, tc := range []struct {
		name    string
		objects string
		drop    bool
		source  cfg // over that of the bench
		merging func(to cfg)

		err     error
		says    string // in the error or in the output
		lost    []LostRight
		same    bool
		reorder bool // the order of all the objects comes from the source
	}{
		{name: "changed", objects: "Catalog.Товары", source: cfg{"Catalog.Товары": "50", "Catalog.Склады": "x"}},
		{name: "new", objects: "Catalog.Цены,Role.Кладовщик", source: cfg{"Catalog.Цены": "p", "Role.Кладовщик": price}},
		{
			name: "a new role that loses nothing", objects: "Role.Кладовщик",
			source: cfg{"Role.Кладовщик": rights("Catalog.Товары.Attribute.Цена")},
		},
		{
			name: "a right on a missing object", objects: "Role.Кладовщик", source: cfg{"Catalog.Цены": "p", "Role.Кладовщик": price},
			err: config.ErrRefused, says: "    Role.Кладовщик: права на Catalog.Цены\nи на них: Catalog.Цены",
		},
		{
			name: "and on a missing attribute", objects: "Role.Кладовщик", source: cfg{"Catalog.Цены": "p", "Role.Кладовщик": both},
			err: config.ErrRefused, says: "Catalog.Товары.Attribute.Новый\nи на них: Catalog.Цены,Catalog.Товары",
		},
		{
			name: "let go", objects: "Role.Кладовщик", drop: true, source: cfg{"Catalog.Цены": "p", "Role.Кладовщик": both},
			lost: lost,
		},
		{
			name: "let go, but something else is lost too", objects: "Role.Кладовщик", drop: true,
			source: cfg{"Catalog.Цены": "p", "Role.Кладовщик": strings.Replace(both, "<Rights>", "<Rights>a", 1)},
			merging: func(to cfg) {
				to["Role.Кладовщик"] = strings.Replace(to["Role.Кладовщик"], "<Rights>a", "<Rights>b", 1)
			},
			err: config.ErrRefused, says: "собранное не равно источнику",
		},
		{
			name: "a right on what the base calls otherwise", objects: "Role.Кладовщик",
			source: cfg{"Catalog.Склады": "", "Catalog.Хранилища": "s id:id-Catalog.Склады", "Role.Кладовщик": rights("Catalog.Хранилища")},
		},
		{
			name: "a missing reference", objects: "Catalog.Товары",
			source: cfg{"Catalog.Товары": "ref:Catalog.Цены", "Catalog.Цены": "ref:Catalog.Валюты", "Catalog.Валюты": "v"},
			err:    config.ErrRefused, says: "в shop-test нет (2)",
		},
		{
			name: "renamed", objects: "Catalog.Хранилища",
			source: cfg{"Catalog.Склады": "", "Catalog.Хранилища": "s id:id-Catalog.Склады"},
		},
		{
			name: "the parts in another order", objects: "Catalog.Товары", source: cfg{"Catalog.Товары": "25 order:ba"},
			says: "только вместе с порядком всех объектов", reorder: true,
		},
		{
			name: "another object changed", objects: "Catalog.Товары", source: cfg{"Catalog.Товары": "50"},
			merging: func(to cfg) { to["Role.Админ"] = wide },
			err:     config.ErrRefused, says: "изменило не только названное",
		},
		{
			name: "another object lost", objects: "Catalog.Товары", source: cfg{"Catalog.Товары": "50"},
			merging: func(to cfg) { delete(to, "Catalog.Склады") },
			err:     config.ErrRefused, says: "изменило не только названное",
		},
		{name: "the base has it", objects: "Catalog.Товары,Role.Админ", source: cfg{"Catalog.Склады": "x"}, same: true},
		{name: "nowhere", objects: "Catalog.товары", err: config.ErrNotFound, says: "Catalog.товары (есть Catalog.Товары)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t, false)
			b.merging = tc.merging
			maps.Copy(b.source, tc.source)
			maps.DeleteFunc(b.source, func(_, text string) bool {
				return text == ""
			})
			was := maps.Clone(b.base)
			got, err := b.rehearse(t, tc.drop, strings.Split(tc.objects, ",")...)
			if !errors.Is(err, tc.err) {
				t.Fatalf("%v, want %v", err, tc.err)
			}
			said := b.out.String()
			if err != nil {
				said = err.Error()
			}
			if !strings.Contains(said, tc.says) {
				t.Errorf("%q does not say %q", said, tc.says)
			}
			if !maps.Equal(b.base, was) || strings.Contains(strings.Join(b.runs, "\n"), "shop-one ") {
				t.Errorf("the base was touched: %q, runs %q", b.base, b.runs)
			}
			if err != nil {
				return
			}
			if !slices.Equal(got.Lost, tc.lost) || got.Same != tc.same {
				t.Errorf("%+v, want lost %v, same %v", got, tc.lost, tc.same)
			}
			doc, err := os.ReadFile(got.Settings)
			if err != nil || strings.Contains(string(doc), "ObjectOrder") == tc.reorder {
				t.Errorf("%v, the settings:\n%s", err, doc)
			}
		})
	}
}

// TestRehearsePreview: a plan shows the runs and leaves no files.
func TestRehearsePreview(t *testing.T) {
	t.Parallel()
	b := newBench(t, false)
	b.Runner.Preview = true
	dir := t.TempDir()
	m := &ObjectMerge{Runner: b.Runner, Say: b.Say, Dir: dir, Objects: []string{"Role.Админ", "Catalog.Товары"}}
	got, err := m.Rehearse(t.Context(), "v.cf", "was.cf")
	if err != nil || got.Same || len(b.runs) > 0 {
		t.Errorf("%+v, %v, runs %q", got, err, b.runs)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
		t.Errorf("%v, left %v", err, files)
	}
}

// TestNarrowed: a role less the rights told lost, and nothing else.
func TestNarrowed(t *testing.T) {
	full := strings.Replace(rights("Catalog.Цены"), "</Rights>", "<object>\n<name>Catalog.Цены.Attribute.Валюта</name>\n"+
		"<right>View</right>\n</object>\n<object>\n<name>Catalog.ЦеныОпт</name>\n<right>View</right>\n</object>\n</Rights>", 1)
	less := rights("Catalog.ЦеныОпт")
	less = strings.Replace(less, "Delete", "View", 1)
	for _, tc := range []struct {
		name string
		lost []LostRight
		is   string
		want bool
	}{
		{"the object and its parts", []LostRight{{"Role.Кладовщик", "Catalog.Цены"}}, less, true},
		{"of another role", []LostRight{{"Role.Админ", "Catalog.Цены"}}, less, false},
		{"less than told", []LostRight{{"Role.Кладовщик", "Catalog.Цены"}}, full, false},
		{"more than told", []LostRight{{"Role.Кладовщик", "Catalog.Цены"}}, rights("Catalog.Товары"), false},
	} {
		if got := Narrowed("Role.Кладовщик", []byte(full), []byte(tc.is), tc.lost); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// TestOnlyMoved: the place of an object among the others is no difference, the
// place of its part is.
func TestOnlyMoved(t *testing.T) {
	const head = "\t***- Объект изменен\n\t^- Порядок объекта изменен\n\n\t- Конфигурация.Магазин\n"
	for _, tc := range []struct {
		report string
		want   bool
	}{
		{"", true},
		{head + "\t\t- Роль.Кладовщик\n\t\t\t^Порядок объекта изменен\n\t\t- Справочник.Товары\n\t\t\t^Порядок объекта изменен\n", true},
		{head + "\t\t- Справочник.Товары\n\t\t\t- Справочник.Товары.Реквизит.Цена\n\t\t\t\t^Порядок объекта изменен\n", false},
		{head + "\t\t- Роль.Кладовщик\n\t\t\t^Порядок объекта изменен\n\t\t- ***Справочник.Товары\n", false},
		{head + "\t\t- Версия - Изменено\n", false},
	} {
		if got := OnlyMoved(&platform.Comparison{Report: tc.report}); got != tc.want {
			t.Errorf("%v of\n%s", got, tc.report)
		}
	}
}
