// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import "testing"

func TestObjectName(t *testing.T) {
	for in, want := range map[string]string{
		"Справочник.Товары":               "Catalog.Товары",
		"справочник.Товары":               "Catalog.Товары",
		"catalog.Товары":                  "Catalog.Товары",
		"Catalog.Товары":                  "Catalog.Товары",
		"Отчёт.Продажи":                   "Report.Продажи",
		"HTTPСервис.Обмен":                "HTTPService.Обмен",
		"Справочник.Товары.Реквизит.Цена": "Catalog.Товары.Реквизит.Цена",
		"ПланВидовХарактеристик.Свойства": "ChartOfCharacteristicTypes.Свойства",
		"НечтоНовое.Объект":               "НечтоНовое.Объект",
		"Товары":                          "Товары",
		"":                                "",
	} {
		if got := ObjectName(in); got != want {
			t.Errorf("ObjectName(%q) = %q, want %q", in, got, want)
		}
	}
	seen := map[string]bool{}
	for _, k := range kindNames {
		if seen[k.name] || seen[k.ru] || k.ru == "" {
			t.Errorf("%s – %s: a name twice or none", k.name, k.ru)
		}
		seen[k.name], seen[k.ru] = true, true
	}
}
