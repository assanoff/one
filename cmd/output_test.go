// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
)

// ofTime is what of the output is another every time.
var ofTime = regexp.MustCompile(`\d{8}-\d{6}|\bop_\w+|коммиту [0-9a-f]{7,}|за \d+s`)

// TestOutput: what a person sees of the commands that change something. Steps
// in words, no command line of 1cv8, short paths, the result in the end and
// what comes next, if that is known; stdout has the whole path.
func TestOutput(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.set(t, "shop-prod", conf(catalog("1")))
	s.set(t, "shop-test", conf(catalog("1")))
	dt, _ := json.Marshal(conf(catalog("из .dt")))
	ext := map[string]string{"ext/Configuration.xml": "<ObjectBelonging>Adopted</ObjectBelonging><Name>Оценка</Name>"}
	if err := putFiles(s.home, map[string]string{"x.dt": string(dt), "x.cf": string(dt)}); err != nil {
		t.Fatal(err)
	}
	if err := putFiles(s.home, ext); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", s.home)
	t.Setenv("HOME", s.home)
	edit := func(text string) func() {
		return func() {
			if err := putFiles(s.shop(), map[string]string{"Catalogs/Товары.xml": catalog(text)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		before func()
		args   string
		want   string // ~ in it is the home folder of stdout too
	}{
		{nil, "base create shop-one", `==> База shop-one создана
~\shop-one
==> дальше: one load
`},
		{nil, "load", `==> Первая сверка shop-one с файлами проекта: полная выгрузка, дальше только измененного
==> Полная загрузка: в базе shop-one еще нет конфигурации. Права ролей при ней могут расшириться, сверка с git: one cfg roles
==> Проверка модулей shop-one
==> Загружено в shop-one: вся конфигурация
==> Проверка модулей: ошибок нет
==> дальше: one load --update-db
`},
		{edit("2"), "load --update-db", `==> Сверка shop-one с файлами проекта
==> Загрузка в shop-one
==> Проверка модулей shop-one
==> Загружено в shop-one: объектов 1 (Catalogs/Товары)
==> Проверка модулей: ошибок нет
==> Обновление конфигурации базы данных shop-one
==> Конфигурация базы данных shop-one обновлена
==> дальше: git commit
`},
		{func() { s.commit(t, conf(catalog("2"))) }, "release", `==> Сверка shop-one с файлами проекта
==> Загружать нечего: в shop-one то же, что в файлах проекта
==> Обновление конфигурации базы данных shop-one
==> Выгрузка конфигурации shop-one
==> Сверка выпуска с git
==> Выпуск равен <>
~\art\shop-<>-*.cf
==> дальше: one push -n
`},
		{nil, "release -o " + s.home + `\r.cf`, `==> Сверка shop-one с файлами проекта
==> Загружать нечего: в shop-one то же, что в файлах проекта
==> Обновление конфигурации базы данных shop-one
==> Выгрузка конфигурации shop-one
==> Сверка выпуска с git
==> Выпуск равен <>
~\r.cf
`},
		{nil, "push shop-test", `==> shop: сверка базы shop-test с git (shop-test, агент loc)
==> агент loc: cfg.dump shop-test, операция <>
==> Выгрузка конфигурации shop-test
файл: shop-test-<>-db.cf
==> Скачивание с агента loc
==> затирать нечего: все, что заменит доставка, есть в git
==> Доставка ~\art\shop-<>-*.cf в shop-test, агент loc
==> агент loc: push shop-test, операция <>
==> Есть ли в shop-test непринятые правки: сравнение конфигурации базы данных с основной
==> Выгрузка основной конфигурации shop-test до доставки
файл: shop-test-<>-before-push.cf
==> Загрузка .cf в shop-test
==> Что изменит F7 в shop-test: сравнение конфигурации базы данных с основной
	***- Объект изменен

	- ***Конфигурация.Магазин
		- ***Справочник.Товары
==> Выгрузка основной конфигурации shop-test после доставки, для сверки с git
файл: shop-test-<>-after-push.cf
==> доставлено в основную конфигурацию; база данных работает по прежней
==> Скачивание с агента loc
==> shop: сверка основной конфигурации shop-test с git (shop-test-<>-after-push.cf)
==> Доставлено в shop-test: основная конфигурация = git
shop: основная конфигурация shop-test (shop-test-<>-after-push.cf, *), в git это *
    отличий нет
==> дальше: F7 в Конфигураторе shop-test; отменить доставку: one cfg rollback -b shop-test
`},
		{nil, "pull -q", "*"},
		{nil, `cfg dump -o ~\d.cf`, `==> Выгрузка конфигурации shop-one
==> Конфигурация shop-one выгружена
~\d.cf
`},
		{nil, `cfg load ~\x.cf`, `==> Загрузка .cf в shop-one
==> x.cf загружен в shop-one
==> дальше: one cfg export --full, файлы проекта теперь не те, что в базе
`},
		{nil, "cfg rollback -b shop-one", `==> Сравнение конфигурации базы данных shop-one с основной
==> Будет потеряно:
    	***- Объект изменен
    	- ***Конфигурация.Магазин
    		- ***Справочник.Товары
==> Выгрузка конфигурации shop-one
==> Возврат shop-one к конфигурации базы данных
==> Прежняя основная конфигурация: .one\rollback\shop-one-<>-before-rollback.cf
==> Основная конфигурация shop-one = конфигурация базы данных
==> дальше: one load
`},
		{nil, "cfg export --full", `==> Выгрузка shop-one в файлы проекта
==> Выгружено из shop-one в файлы проекта
==> дальше: one release
`},
		{nil, "base dump shop-one -o ~\\d.dt", `==> Выгрузка shop-one в .dt
==> База shop-one выгружена
~\d.dt
`},
		{nil, `base copy shop-one ~\copy`, `==> Копирование shop-one в ~\copy
==> Скопировано <>
~\copy
`},
		{nil, `base restore ~\copy --from ~\x.dt --yes`, `==> Загрузка .dt в copy
==> В базе copy теперь содержимое x.dt
`},
		{nil, `base restore ~\second --from ~\x.dt`, `==> Создание базы second из x.dt
==> В базе second теперь содержимое x.dt
`},
		{nil, "base restore shop-one --from ~\\x.dt --yes", `==> Загрузка .dt в shop-one
==> В базе shop-one теперь содержимое x.dt
==> дальше: one load
`},
		{nil, `base rm ~\copy --yes`, "==> База copy удалена\n"},
		{nil, `ext load ~\ext -b shop-one`, `==> Загрузка расширения в shop-one
==> Расширение Оценка загружено в shop-one
==> дальше: one ext load ~\ext -b shop-one --update-db
`},
		{nil, `ext load ~\ext -b shop-one --update-db`, `==> Загрузка расширения в shop-one
==> Обновление базы данных shop-one
==> Расширение Оценка загружено в shop-one
`},
		{nil, "ext rm Оценка --yes", `==> Удаление расширения из shop-one
==> Расширение Оценка удалено из shop-one
`},
		{nil, "run --command привет -b shop-one", `==> Запуск клиента 1С в shop-one
привет
==> Клиент 1С закончил работу в shop-one
`},
		{nil, "run --command привет -b shop-one -q", "привет\n"},
	} {
		if tc.before != nil {
			tc.before()
		}
		var out bytes.Buffer
		root := NewRootCmd()
		root.SetOut(&out)
		root.SetErr(&out)
		args := strings.Fields(strings.ReplaceAll(tc.args, `~\`, s.home+`\`))
		root.SetArgs(args)
		c, err := root.ExecuteContextC(t.Context())
		code := Report(c, err, args)
		got := ofTime.ReplaceAllString(strings.ReplaceAll(out.String(), s.home, "~"), "<>")
		if code != ExitOK || !like(tc.want, got) || strings.Contains(got, "1cv8") {
			t.Errorf("one %s = %d\n%s\nwant\n%s", tc.args, code, got, tc.want)
		}
	}
}

// like reports whether got is the text want, where * is anything on a line; all
// of it, when want is that alone.
func like(want, got string) bool {
	if want == "*" {
		return true
	}
	re := strings.ReplaceAll(regexp.QuoteMeta(want), `\*`, `[^\n]*`)
	re = strings.ReplaceAll(re, `[^\n]*[^\n]*[^\n]*`, `\*\*\*`)
	return regexp.MustCompile("^" + re + "$").MatchString(got)
}

// TestCopyAccount: a copy says how to open it as the base it is of.
func TestCopyAccount(t *testing.T) {
	h := emptyHome(t)
	makeBase(t, h, "shop")
	if err := os.WriteFile(filepath.Join(h, "one.yaml"), []byte("bases:\n  shop: {file: '"+filepath.Join(h, "shop")+"', user: admin, role: data}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", filepath.Join(h, "one.yaml"))
	to := filepath.Join(h, "copy")
	code, out, errOut := run(t, "base", "copy", "shop", to)
	if code != ExitOK || out != to+"\n" || strings.Count(errOut, "\n") != 2 ||
		!strings.Contains(errOut, ", под учетной записью shop ее открывает -b 'shop@"+to+"'\n") {
		t.Errorf("base copy = %d %q\n%s", code, out, errOut)
	}
}

// TestCodeStays: code that has run says that what it changed stays, and how to try
// it without that; with --rollback nothing is said to stay.
func TestCodeStays(t *testing.T) {
	fakeAgent(t)
	code := filepath.Join(t.TempDir(), "my code.bsl")
	if err := os.WriteFile(code, []byte("Результат = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	const stays = "изменения данных остались в базе shop-one"
	for _, tc := range []struct {
		args []string
		last string
	}{
		{[]string{"exec", code}, stays + "; попробовать без записи: one exec '" + code + "' --rollback\n"},
		{[]string{"exec", "--rollback", code}, "==> Код выполнен в shop-one\n"},
		{[]string{"call", "М.Ф"}, stays + "\n"},
	} {
		if got, _, errOut := run(t, tc.args...); got != ExitOK || !strings.HasSuffix(errOut, tc.last) {
			t.Errorf("one %q = %d\n%s\nwant in the end %s", tc.args, got, errOut, tc.last)
		}
	}
}

// TestInterrupted: Ctrl+C is told in our words, without the advice about a
// failure and with what is left as it was.
func TestInterrupted(t *testing.T) {
	c := NewRootCmd()
	sub, _, _ := c.Find([]string{"load"})
	var errOut bytes.Buffer
	c.SetErr(&errOut)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "one: прервано\n"},
		{
			fmt.Errorf("загрузка не выполнена: %w. Закройте Конфигуратор\nбаза shop-one не изменена", context.Canceled),
			"one: загрузка не выполнена: прервано\nбаза shop-one не изменена\n",
		},
	} {
		errOut.Reset()
		if code := Report(sub, tc.err, nil); code != ExitInterrupt || errOut.String() != tc.want {
			t.Errorf("%v: exit %d, %q, want %q", tc.err, code, errOut.String(), tc.want)
		}
	}
	errOut.Reset()
	Report(sub, config.NotFound("нет context"), nil)
	if errOut.String() != "one: нет context\n" {
		t.Errorf("another error: %q", errOut.String())
	}
}
