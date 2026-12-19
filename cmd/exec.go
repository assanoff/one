// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

func newExecCmd(a *app) *cobra.Command {
	var base string
	var params []string
	var rollback bool
	c := &cobra.Command{
		Use:   "exec <файл.bsl|->",
		Short: "Выполнить код 1С в базе (не на проде)",
		Long: `Выполняет код на встроенном языке во внешнем соединении: тело процедуры,
как его принимает Выполнить(). Что код сообщает через Сообщить(), печатается
строками, а значение, положенное в переменную Результат, — в JSON.

Параметры: -p Имя=значение — строка; -p Имя:=JSON — число, булево, ссылка,
дата или массив, как у one query. Код видит их в структуре Параметры
(Параметры.Файл, Параметры.Объекты); без -p она пустая. Ссылка и дата —
{"type": "…", "id": "…"}, массив становится Массивом.

--rollback — в транзакции, которая откатывается в любом случае: данные базы
остаются как были. То, что код сделал вне базы, — файлы, HTTP-запросы,
письма — не откатывается. В копиях прода (база X) адреса обменов боевые:
такой код не запускайте ни с --rollback, ни без.

Код выполняется внешней обработкой one_exec: её один раз собирает
Конфигуратор версии COM-коннектора (one platform com) в каталоге состояния
one. Рабочие базы (role: prod) и серверные базы без роли — отказ.

База через агента (agent: в настройках) — код выполняет агент на сервере
(операция data.exec, ключу нужно право act); на рабочей базе — никогда.
` + dataLong,
		Example: `  one exec --rollback проверка.bsl
  echo 'Результат = Справочники.Валюты.НайтиПоКоду("398");' | one exec -b shop-dev --rollback -
  one exec -p Файл=C:\Temp\цены.xml -p 'Объекты:=[{"type":"CatalogRef.Номенклатура","id":"7f3c…"}]' загрузка.bsl
  one exec -b shop-test --rollback проверка.bsl   через агента на сервере
  one exec -n --rollback проверка.bsl        что будет сделано`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			ps, err := parseParams(params)
			if err != nil {
				return usageError{err}
			}
			// The base first: a refused one should not wait for the code on stdin.
			b, cl, err := a.agentData(base)
			if err == nil && b == nil {
				b, err = a.dataBase(base, true)
			}
			if err != nil {
				return err
			}
			code, err := a.readCode(c, operands[0])
			if err != nil {
				return err
			}
			if strings.TrimSpace(code) == "" {
				return usageError{fmt.Errorf("%s: кода нет", operands[0])}
			}
			if cl != nil {
				req := agent.OpRequest{Op: "data.exec", Args: map[string]any{"code": code, "rollback": rollback}}
				if ps != nil {
					req.Args["params"] = ps
				}
				return a.agentExec(c, b, cl, req)
			}
			epf, err := a.execProcessor(c)
			if err != nil {
				return err
			}
			if a.preview {
				_, _ = fmt.Fprintf(a.progress(c), "==> выполнить код (%d строк, параметров: %d) в %s, откат: %s\n"+
					"    (--preview: не запускалось)\n",
					strings.Count(strings.TrimRight(code, "\r\n"), "\n")+1, len(ps), b.Name, yesNo(rollback))
				return nil
			}
			var out *data.ExecResult
			err = a.withConn(c, b, func(conn *data.Conn) (err error) {
				out, err = conn.Exec(c.Context(), epf, code, ps, rollback)
				return err
			})
			if perr := a.printExec(c, out); err == nil {
				err = perr
			}
			return err
		},
	}
	baseFlag(c, &base)
	c.Flags().StringArrayVarP(&params, "param", "p", nil, "параметр кода (Параметры.Имя): Имя=строка или Имя:=JSON")
	c.Flags().BoolVar(&rollback, "rollback", false, "в транзакции с откатом: данные базы не изменятся")
	return c
}

func newCallCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "call <Модуль.Функция> [аргумент…]",
		Short: "Вызвать экспортную функцию модуля (не на проде)",
		Long: `Вызывает экспортную функцию или процедуру, которую видно во внешнем
соединении: общего модуля с флагом «Внешнее соединение» (Модуль.Функция) или
модуля менеджера (Справочники.Номенклатура.Функция). Что функция вернула —
в JSON, что сообщила через Сообщить() — строками.

Аргументы — значения JSON: строка в кавычках ('"00-001234"'), число, true,
false, null, ссылка или дата {"type": "…", "id": "…"}, список — массив.
Вызов идёт без транзакции: что функция изменит, то и останется.
Рабочие базы (role: prod) и серверные базы без роли — отказ. База через
агента — вызывает агент на сервере (операция data.call, право act).
` + dataLong,
		Example: `  one call ОбщегоНазначения.ТекущаяДатаСеанса
  one call -b shop-dev Справочники.Валюты.НайтиПоКоду '"398"'
  one call -n ОбменДанными.Проверить '{"type":"CatalogRef.Узлы","id":"7f3c…"}'`,
		Args: args(cobra.MinimumNArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			callArgs := make([]any, 0, len(operands)-1)
			for i, s := range operands[1:] {
				v, err := decodeJSON(s)
				if err != nil {
					return usageError{fmt.Errorf("аргумент %d %q — не JSON (%v): строку пишите в кавычках, '\"%s\"'",
						i+1, s, err, s)}
				}
				callArgs = append(callArgs, v)
			}
			b, cl, err := a.agentData(base)
			if err == nil && b == nil {
				b, err = a.dataBase(base, true)
			}
			if err != nil {
				return err
			}
			if cl != nil {
				req := agent.OpRequest{Op: "data.call", Args: map[string]any{"function": operands[0], "args": callArgs}}
				return a.agentExec(c, b, cl, req)
			}
			if a.preview {
				_, _ = fmt.Fprintf(a.progress(c), "==> вызвать %s(%s) в %s\n    (--preview: не запускалось)\n",
					operands[0], strings.Join(operands[1:], ", "), b.Name)
				return nil
			}
			var out *data.ExecResult
			err = a.withConn(c, b, func(conn *data.Conn) (err error) {
				out, err = conn.Call(c.Context(), operands[0], callArgs)
				return err
			})
			if perr := a.printExec(c, out); err == nil {
				err = perr
			}
			return err
		},
	}
	baseFlag(c, &base)
	return c
}

// agentData is the base -b names when its agent reaches it: exec and call
// run there, as operations. Nil when it is not such a base; a prod one is
// refused here already, as the agent refuses it.
func (a *app) agentData(name string) (*config.Base, *agent.Client, error) {
	b, err := a.cfg.Resolve(name, ".", config.KindData)
	if err != nil || b.Agent == nil {
		return nil, nil, nil // the local way says what is wrong
	}
	if b.Role == config.RoleProd {
		return nil, nil, config.Refused("%s — рабочая база (role: prod): код в ней не выполняется никогда, "+
			"и агент этого не делает", b.Name)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return nil, nil, err
	}
	return b, cl, nil
}

// agentExec runs data.exec or data.call on the agent and prints what the
// code said and returned, as a run here does: messages and the result to
// stdout, the log of the operation to stderr.
func (a *app) agentExec(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest) error {
	done, err := a.agentOp(c, b, cl, req)
	if done == nil || done.Result == nil || a.preview {
		return err
	}
	var out data.ExecResult
	if derr := done.Decode(&out); derr != nil {
		return errors.Join(err, derr)
	}
	if perr := a.printExec(c, &out); err == nil {
		err = perr
	}
	return err
}

func yesNo(b bool) string {
	if b {
		return "да"
	}
	return "нет"
}
