// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/project"
)

func newExecCmd(a *app) *cobra.Command {
	var base string
	var params []string
	var rollback, detach bool
	c := &cobra.Command{
		Use:   "exec <файл.bsl|->",
		Short: "Выполнение кода 1С в базе (не на проде)",
		Long: `Выполняет код на встроенном языке во внешнем соединении: тело процедуры, как его
принимает Выполнить(). Сообщения кода (Сообщить()) печатаются строками, значение
переменной Результат печатается в JSON.

Параметры: -p Имя=значение для строки; -p Имя:=JSON для числа, булева, ссылки,
даты или массива, как у one query. Коду они доступны в структуре Параметры
(Параметры.Файл, Параметры.Объекты); без -p она пустая. Ссылка и дата
записываются как {"type": "...", "id": "..."}, массив становится Массивом.

С --rollback код выполняется в транзакции, которая откатывается в любом случае:
данные базы остаются прежними. Действия вне базы (файлы, HTTP-запросы, письма)
не откатываются. В базе с данными прода адреса обменов боевые: код, который к
ним обращается, нельзя запускать ни с --rollback, ни без него.

Код выполняется внешней обработкой one_exec: ее один раз собирает Конфигуратор
версии COM-коннектора (one platform com) в каталоге состояния one. Для рабочих
баз (role: prod) и серверных баз без роли отказ.

В базе через агента (agent: в настройках) код выполняет агент на сервере
(операция data.exec, ключу нужно право act), на рабочей базе никогда. С -d one не
ждет конца: сообщения и результат потом печатает one job wait.
` + dataLong,
		Example: `  one exec --rollback проверка.bsl
  echo 'Результат = Справочники.Валюты.НайтиПоКоду("398");' | one exec -b shop-one --rollback -
  one exec -p Файл=C:\Temp\цены.xml -p 'Объекты:=[{"type":"CatalogRef.Номенклатура","id":"7f3c..."}]' загрузка.bsl
  one exec -b shop-test --rollback проверка.bsl   через агента на сервере
  one exec -b shop-test -d пересчет.bsl           там же в фоне, печатает номер операции
  one exec -n --rollback проверка.bsl        что будет сделано`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			ps, err := parseParams(params)
			if err != nil {
				return usageError{err}
			}
			// The base first: a refused one should not wait for the code on stdin.
			b, cl, err := a.codeBase(c, base, detach)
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
				return a.agentExec(c, b, cl, req, detach)
			}
			epf, err := a.execProcessor(c)
			if err != nil {
				return err
			}
			if a.preview {
				say(a, c, "выполнить код (%d строк, параметров: %d) в %s, откат: %s",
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
			return a.behind(b, err)
		},
	}
	a.baseFlag(c, &base, notProd)
	c.Flags().StringArrayVarP(&params, "param", "p", nil, "параметр кода (Параметры.Имя): Имя=строка или Имя:=JSON")
	c.Flags().BoolVar(&rollback, "rollback", false, "в транзакции с откатом: данные базы не изменятся")
	detachFlag(c, &detach)
	return c
}

func newCallCmd(a *app) *cobra.Command {
	var base string
	var detach bool
	c := &cobra.Command{
		Use:   "call <Модуль.Функция> [аргумент...]",
		Short: "Вызов экспортной функции модуля (не на проде)",
		Long: `Вызывает экспортную функцию или процедуру, доступную во внешнем соединении:
общего модуля с флагом "Внешнее соединение" (Модуль.Функция) или модуля
менеджера (Справочники.Номенклатура.Функция). Результат функции печатается в
JSON, сообщения (Сообщить()) печатаются строками.

Аргументы задаются значениями JSON: строка в кавычках ('"00-001234"'), число,
true, false, null, ссылка или дата {"type": "...", "id": "..."}, список массивом.
Вызов идет без транзакции: изменения, которые сделала функция, остаются. Для
рабочих баз (role: prod) и серверных баз без роли отказ. В базе через агента
функцию вызывает агент на сервере (операция data.call, ключу нужно право act). С
-d one не ждет конца: сообщения и результат потом печатает one job wait.
` + dataLong,
		Example: `  one call ОбщегоНазначения.ТекущаяДатаСеанса
  one call -b shop-one Справочники.Валюты.НайтиПоКоду '"398"'
  one call -n ОбменДанными.Проверить '{"type":"CatalogRef.Узлы","id":"7f3c..."}'`,
		Args: args(1, -1),
		RunE: func(c *cobra.Command, operands []string) error {
			callArgs := make([]any, 0, len(operands)-1)
			for i, s := range operands[1:] {
				v, err := decodeJSON(s)
				if err != nil {
					return usageError{fmt.Errorf("аргумент %d %q не JSON (%w): строку пишите в кавычках, '\"%s\"'",
						i+1, s, err, s)}
				}
				callArgs = append(callArgs, v)
			}
			b, cl, err := a.codeBase(c, base, detach)
			if err != nil {
				return err
			}
			if cl != nil {
				req := agent.OpRequest{Op: "data.call", Args: map[string]any{"function": operands[0], "args": callArgs}}
				return a.agentExec(c, b, cl, req, detach)
			}
			if a.preview {
				say(a, c, "вызвать %s(%s) в %s", operands[0], strings.Join(operands[1:], ", "), b.Name)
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
			return a.behind(b, err)
		},
	}
	a.baseFlag(c, &base, notProd)
	detachFlag(c, &detach)
	return c
}

// codeBase is the base exec and call run code on, as dataBase says, and
// the client of its agent when that reaches it: then the code runs there,
// as an operation, and a prod base is refused here already, as the agent
// refuses it. A base here has no client and takes no -d.
func (a *app) codeBase(c *cobra.Command, name string, detach bool) (*config.Base, *agent.Client, error) {
	b, err := a.resolve(name, config.KindData)
	if err != nil {
		return nil, nil, err
	}
	if err := notDetached(b, detach); err != nil {
		return nil, nil, err
	}
	if b.Agent == nil {
		if err := a.dataCheck(b, true); err != nil {
			return nil, nil, err
		}
		a.standsIn(c, b)
		return b, nil, nil
	}
	if b.Role == config.RoleProd {
		return nil, nil, config.Refused("база %s рабочая (role: prod): код в ней не выполняется никогда, "+
			"и агент этого не делает", b.Name)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return nil, nil, err
	}
	a.standsIn(c, b)
	return b, cl, nil
}

// unseen are the errors of code that names what the database does not have: a
// module, a function, an attribute, a table.
var unseen = regexp.MustCompile(`не определена \(|(?:Метод объекта|Поле объекта) не обнаружен|(?:Поле|Таблица) не найден|` +
	`нет во внешнем соединении|нет такой экспортной`)

// behind adds to an error of code what one knows of the project's base: its
// configuration is loaded and the database still works by the one before.
func (a *app) behind(b *config.Base, err error) error {
	if err == nil || !unseen.MatchString(err.Error()) {
		return err
	}
	cp, _ := a.cfg.FindProject(".") // without one nothing is known
	if cp == nil || b.Name != cp.Dev || !(&project.Project{Root: cp.Dir, Base: b}).DBBehind() {
		return err
	}
	return fmt.Errorf("%w\nправка загружена в %s, но база данных работает по прежней конфигурации: one deploy --update-db", err, b.Name)
}

// agentExec runs data.exec or data.call on the agent and prints what the
// code said and returned, as a run here does: messages and the result to
// stdout, the log of the operation to stderr. With detach it leaves it there.
func (a *app) agentExec(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest, detach bool) error {
	if a.background(c, detach) {
		return a.detach(c, b, cl, req)
	}
	done, err := a.agentOp(c, b, cl, req)
	if a.preview {
		return err
	}
	return a.opResult(c, done, err)
}

func yesNo(b bool) string {
	if b {
		return "да"
	}
	return "нет"
}
