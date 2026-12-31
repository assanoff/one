// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

// dataLong ends the help of every data command.
const dataLong = `
База задается -b: имя из настроек или по соглашению (shop, shop-one), строка
соединения или каталог файловой базы. В проекте без -b берется копия с данными
X, если она есть, иначе база проекта X-one. Пользователь и пароль берутся из
настроек базы (password: env:ИМЯ).
Рабочие базы (role: prod) one напрямую не читает, только через агента.
Работа идет через COM-коннектор (one platform), в конце соединение
закрывается.`

// formats are the ways query prints rows.
var formats = []string{"table", "tsv", "json"}

func newQueryCmd(a *app) *cobra.Command {
	var base, format string
	var params []string
	var limit int
	c := &cobra.Command{
		Use:   "query <запрос|->",
		Short: "Запрос к данным базы, только чтение",
		Long: `Выполняет запрос на языке запросов 1С и печатает строки: в терминал таблицей, в
конвейер TSV (строка заголовков, затем строка на запись), с --json в JSON;
другой вид задает -o. Текст запроса: аргумент или stdin (-). Язык запросов
данные не меняет.

Параметры: -p Имя=значение для строки; -p Имя:=JSON для числа, булева, ссылки,
даты или списка. Ссылка и дата записываются как {"type": "...", "id": "..."}, так же
их возвращает запрос с --json; список для В (&Имя) записывается массивом.

В таблице длинные значения обрезаны; в таблице и TSV ссылки показаны
представлением. Полные значения дает --json.
` + dataLong,
		Example: `  one query "ВЫБРАТЬ ПЕРВЫЕ 5 Код, Наименование ИЗ Справочник.Номенклатура"
  one query -b shop -p Код=00-001234 "ВЫБРАТЬ Ссылка ИЗ Справочник.Номенклатура ГДЕ Код = &Код"
  one query -p 'Начало:={"type":"Date","id":"2026-12-01T00:00:00"}' - < запрос.txt
  one query --json --limit 0 "ВЫБРАТЬ Код ИЗ Справочник.Валюты" | jq '.rows[].Код'`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			switch {
			case a.json:
				format = "json"
			case format == "" && isTerminal(c.OutOrStdout()):
				format = "table"
			case format == "":
				format = "tsv"
			case !slices.Contains(formats, format):
				return usageError{fmt.Errorf("-o %s: нужен %s", format, strings.Join(formats, ", "))}
			}
			if limit < 0 {
				return usageError{fmt.Errorf("--limit %d: нужно 0 (без предела) или больше", limit)}
			}
			in := data.QueryRequest{Text: operands[0], Limit: limit}
			var err error
			if in.Params, err = parseParams(params); err != nil {
				return usageError{err}
			}
			// The base first: a refused one should not wait for the text on stdin.
			b, err := a.dataBase(c, base, false)
			if err != nil {
				return err
			}
			if in.Text == "-" {
				if in.Text, err = a.readCode(c, "-"); err != nil {
					return err
				}
			}
			var res *data.QueryResult
			err = a.withReader(c, b, func(conn reader) (err error) {
				res, err = conn.Query(c.Context(), in)
				return err
			})
			if err != nil {
				return err
			}
			switch {
			case res.Truncated && b.Agent != nil && (limit == 0 || len(res.Rows) < limit):
				say(a, c, "показаны первые %d строк: больше агент не отдает (limits.rows в agent.yaml)", len(res.Rows))
			case res.Truncated:
				say(a, c, "показаны первые %d строк; все покажет --limit 0", limit)
			}
			switch {
			case format == "json":
				return printJSON(c, res)
			case len(res.Rows) == 0:
				// Nothing on stdout: a pipe counts 0 lines.
				if isTerminal(c.OutOrStdout()) {
					say(a, c, "строк нет")
				}
				return nil
			}
			return printRows(c.OutOrStdout(), res, format == "tsv")
		},
	}
	a.baseFlag(c, &base, readable)
	f := c.Flags()
	f.StringArrayVarP(&params, "param", "p", nil, "параметр запроса: Имя=строка или Имя:=JSON")
	f.IntVar(&limit, "limit", 1000, "наибольшее число строк (0 без предела)")
	f.StringVarP(&format, "output", "o", "", "вывод: table, tsv или json (по умолчанию table в терминал, tsv в конвейер)")
	_ = c.RegisterFlagCompletionFunc("output", cobra.FixedCompletions(formats, cobra.ShellCompDirectiveNoFileComp))
	return c
}

// parseParams reads -p: Name=value is a string, Name:=JSON any JSON value.
// A string by default, because codes in 1C are strings of digits as often as
// not, and 00123 read as a number finds nothing.
func parseParams(list []string) (map[string]any, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(list))
	for _, p := range list {
		name, value, ok := strings.Cut(p, "=")
		if !ok || name == "" || name == ":" {
			return nil, fmt.Errorf("-p %s: нужно Имя=значение или Имя:=JSON", p)
		}
		var v any = value
		if n, isJSON := strings.CutSuffix(name, ":"); isJSON {
			var err error
			if v, err = decodeJSON(value); err != nil {
				return nil, fmt.Errorf("-p %s: не JSON: %w", p, err)
			}
			name = n
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("-p %s: параметр %s уже задан", p, name)
		}
		out[name] = v
	}
	if err := data.CheckNames(out); err != nil {
		return nil, fmt.Errorf("-p: %w", err)
	}
	return out, nil
}

// decodeJSON reads one JSON value, numbers as json.Number so that a long
// one keeps its digits.
func decodeJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	// More would let "1}" through: it looks for the end of an array or object.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("после значения еще что-то: %q", s)
	}
	return v, nil
}

func newDescribeCmd(a *app) *cobra.Command {
	var base, contains string
	c := &cobra.Command{
		Use:        "describe <вид|Вид.Имя>",
		SuggestFor: []string{"get"},
		Short:      "Объекты метаданных одного вида или состав одного объекта",
		Long: `Вид дает список его объектов по имени. Вид на любом языке, во множественном или
единственном числе: Catalogs, Справочники, Catalog, Справочник.
Виды: ` + strings.Join(data.Kinds(), ", ") + `.

Полное имя, тоже на любом языке, дает состав объекта: поля с типами в записи языка
запросов (Строка(150), Число(15,2), Справочник.Номенклатура), табличные части,
значения перечисления.
` + dataLong,
		Example: `  one describe Справочники
  one describe Документы --contains заказ -b shop
  one describe Справочник.Номенклатура
  one describe РегистрНакопления.ТоварыНаСкладах -b shop --json`,
		Args:              args(1, 1),
		ValidArgsFunction: operands(cobra.FixedCompletions(data.Kinds(), cobra.ShellCompDirectiveNoFileComp)),
		RunE: func(c *cobra.Command, operands []string) error {
			name := operands[0]
			full := strings.Contains(name, ".")
			if full && contains != "" {
				return wrongCall(c, "--contains отбирает из списка, ему нужен вид, а %s это один объект", name)
			}
			b, err := a.dataBase(c, base, false)
			if err != nil {
				return err
			}
			switch _, noKind := data.Kind(name); {
			case full:
				return a.describe(c, b, name)
			case noKind != nil:
				return cmp.Or(a.withoutKind(c, b, name), noKind)
			}
			return a.listObjects(c, b, name, contains)
		},
	}
	a.baseFlag(c, &base, readable)
	c.Flags().StringVar(&contains, "contains", "", "для вида: только объекты, в имени или синониме которых есть эта строка")
	return c
}

// listObjects prints the objects of a kind.
func (a *app) listObjects(c *cobra.Command, b *config.Base, kind, contains string) error {
	var items []data.MetaItem
	err := a.withReader(c, b, func(conn reader) (err error) {
		items, err = conn.Metadata(c.Context(), kind, contains)
		return err
	})
	switch {
	case err != nil:
		return err
	case a.json:
		return printJSON(c, items)
	case len(items) == 0:
		// Nothing on stdout: a pipe counts 0 lines.
		if isTerminal(c.OutOrStdout()) {
			say(a, c, "таких объектов нет")
		}
		return nil
	}
	tw := columns(c.OutOrStdout())
	for _, it := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", it.FullName, it.Synonym)
	}
	return tw.Flush()
}

// withoutKind is the error of an object named without its kind, with the
// full names it has in b; nil when b has no such object.
func (a *app) withoutKind(c *cobra.Command, b *config.Base, name string) error {
	var found []string
	err := a.withReader(c, b, func(conn reader) error {
		for _, full := range data.FullNames(name) {
			obj, err := conn.Describe(c.Context(), full)
			switch {
			case err == nil:
				found = append(found, obj.FullName)
			case !errors.Is(err, config.ErrNotFound):
				return err
			}
		}
		return nil
	})
	if err != nil || len(found) == 0 {
		return err
	}
	return config.NotFound("нет вида %s, есть %s", name, strings.Join(found, ", "))
}

// describe prints what one object is made of.
func (a *app) describe(c *cobra.Command, b *config.Base, name string) error {
	var obj *data.MetaObject
	err := a.withReader(c, b, func(conn reader) (err error) {
		obj, err = conn.Describe(c.Context(), name)
		return err
	})
	switch {
	case err != nil:
		return err
	case a.json:
		return printJSON(c, obj)
	}
	return printObject(c.OutOrStdout(), obj)
}

// printObject writes a described object for a person: one section a
// collection, one line a field.
func printObject(w io.Writer, o *data.MetaObject) error {
	tw := columns(w)
	_, _ = fmt.Fprintf(tw, "%s\t%s\n", o.FullName, o.Synonym)
	section := func(title string, fields []data.Field) {
		if len(fields) == 0 {
			return
		}
		_, _ = fmt.Fprintf(tw, "\n%s:\n", title)
		for _, f := range fields {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\n", f.Name, f.Type, f.Synonym)
		}
	}
	section("Измерения", o.Dimensions)
	section("Ресурсы", o.Resources)
	section("Реквизиты", o.Attributes)
	for _, t := range o.TabularSections {
		section("Табличная часть "+t.Name, t.Attributes)
	}
	if len(o.Values) > 0 {
		_, _ = fmt.Fprintf(tw, "\nЗначения:\n")
		for _, v := range o.Values {
			_, _ = fmt.Fprintf(tw, "  %s\t%s\n", v.Name, v.Synonym)
		}
	}
	return tw.Flush()
}
