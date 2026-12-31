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
		Long: `Выполняет код 1С в базе: тело процедуры, как его берет Выполнить(). Сообщить() печатается строками,
переменная Результат в JSON. Параметры -p код видит в структуре Параметры. Не на рабочей базе.

С --rollback изменения данных откатываются всегда. Файлы, HTTP-запросы и письма не откатываются: в
копии рабочей базы не запускайте код, который ходит во внешние системы.`,
		Example: `  one exec --rollback проверка.bsl
  one exec -b shop -p Код=001 -p 'Цена:=100' цена.bsl
  echo 'Результат = 1;' | one exec -b shop-one -`,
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
			return a.ran(c, b, rollback, err)
		},
	}
	a.baseFlag(c, &base, notProd, notData)
	c.Flags().StringArrayVarP(&params, "param", "p", nil, "Имя=строка: или Имя:=JSON, параметр кода Параметры.Имя")
	c.Flags().BoolVar(&rollback, "rollback", false, "откатить изменения данных")
	detachFlag(c, &detach)
	return c
}

func newCallCmd(a *app) *cobra.Command {
	var base string
	var detach bool
	c := &cobra.Command{
		Use:   "call <Модуль.Функция> [аргумент...]",
		Short: "Вызов экспортной функции модуля (не на проде)",
		Long: `Вызывает экспортную функцию общего модуля с флагом "Внешнее соединение" или модуля менеджера.
Результат печатается в JSON, Сообщить() строками. Не на рабочей базе.

Аргументы пишут в JSON: строку в кавычках, '"00-001"', число, true, ссылку как в ответе one query
--json. Транзакции нет: то, что функция изменила, остается.`,
		Example: `  one call ОбщегоНазначения.ТекущаяДатаСеанса
  one call -b shop-one Справочники.Валюты.НайтиПоКоду '"398"'`,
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
			return a.ran(c, b, false, err)
		},
	}
	a.baseFlag(c, &base, notProd, notData)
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
	return fmt.Errorf("%w\nправка загружена в %s, но база данных работает по прежней конфигурации: one load --update-db", err, b.Name)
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
	return a.ran(c, b, req.Args["rollback"] == true, a.opResult(c, done, err))
}

// ran is how code ended in b, and what is left of its work there: the code says
// nothing of that itself.
func (a *app) ran(c *cobra.Command, b *config.Base, rolledBack bool, err error) error {
	switch {
	case err != nil:
	case rolledBack:
		say(a, c, "Код выполнен в %s", b.Name)
	default:
		try := ""
		if c.Flags().Lookup("rollback") != nil {
			try = "; попробовать без записи: " + a.callWith("--rollback")
		}
		say(a, c, "Код выполнен, изменения данных остались в базе %s%s", b.Name, try)
	}
	return a.behind(b, err)
}

func yesNo(b bool) string {
	if b {
		return "да"
	}
	return "нет"
}
