// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// runOpts are what one run starts the client with.
type runOpts struct {
	command, execute string
	jobs, thick      bool
}

// args are the options of 1cv8 ENTERPRISE for o; epf is the processor's
// path where the client reads it.
func (o runOpts) args(epf string) []string {
	var a []string
	if o.thick {
		a = append(a, "/RunModeOrdinaryApplication")
	}
	if !o.jobs {
		a = append(a, "/AllowExecuteScheduledJobs", "-Off")
	}
	if o.command != "" {
		a = append(a, "/C", o.command)
	}
	if epf != "" {
		a = append(a, "/Execute", epf)
	}
	return a
}

func newRunCmd(a *app) *cobra.Command {
	var base string
	var detach bool
	var o runOpts
	c := &cobra.Command{
		Use:   "run (--command <строка> | --execute <файл.epf>)",
		Short: "Пакетный запуск клиента 1С: /C или /Execute",
		Long: `Запускает клиент 1С (1cv8 ENTERPRISE) без окон запуска. Нужен один из двух
флагов: --command передает строку параметра запуска (/C, в коде
ПараметрЗапуска), --execute открывает внешнюю обработку или отчет (/Execute).
Сообщения кода (Сообщить()) клиент пишет в /Out, one печатает их в stdout. Код
1, если клиент завершился с ошибкой или не уложился в --timeout.

Код 1С должен сам завершить работу клиента (ЗавершитьРаботуСистемы(Ложь)). Без
этого, а также когда клиенту понадобилось окно (ошибка кода, вопрос,
предупреждение), клиент ждет, пока его не остановит --timeout (по умолчанию 2h):
--timeout задается по длительности работы. Окно входа (нет пользователя или
пароля) клиент не открывает, а завершается с сообщением в /Out:
"` + platform.NoWindows + `".

На пустой базе (данных еще нет) обработка --execute выполняется только с
--thick: без него клиент ее не запускает и ждет до --timeout.

Регламентные задания клиент файловой базы не выполняет
(/AllowExecuteScheduledJobs -Off), --jobs их разрешает. Без -b берется копия с
данными X, если она есть, иначе база проекта X-one. Для рабочих баз (role: prod)
и серверных баз без роли отказ.

В базе через агента (agent: в настройках) клиента запускает агент на сервере
(операция enterprise.run, ключу нужно право act), обработка --execute передается
агенту. На рабочей базе агент клиента не запускает никогда. С -d one не ждет
клиента: его сообщения потом печатает one job wait.`,
		Example: `  # обработчики обновления после one deploy --update-db (конфигурации на БСП)
  one run -b shop --command "ЗапуститьОбновлениеИнформационнойБазы;ЗавершитьРаботуСистемы"

  one run -b shop-copy --execute C:\1C\epf\загрузка.epf --timeout 15m
  one run -b shop-test --execute проверка.epf     через агента на сервере
  one run -b shop-test --execute пересчет.epf -d  там же в фоне, печатает номер операции
  one run -n --command "ПроверкаОбменов"          что будет запущено`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if o.command == "" && o.execute == "" {
				return usageError{errors.New("нужен --command (параметр запуска) или --execute (обработка)")}
			}
			if o.execute != "" {
				file, err := filepath.Abs(o.execute)
				if err != nil {
					return err
				}
				if _, err := os.Stat(file); err != nil && !a.preview {
					return config.NotFound("нет файла %s", file)
				}
				o.execute = file
			}
			b, err := a.resolve(base, config.KindData)
			if err != nil {
				return err
			}
			if err := notDetached(b, detach); err != nil {
				return err
			}
			if b.Agent != nil {
				a.standsIn(c, b)
				return a.agentRun(c, b, o, detach)
			}
			if err := a.dataCheck(b, true); err != nil {
				return err
			}
			a.standsIn(c, b)
			r, cn, err := a.runnerConn(c, b, "")
			if err != nil {
				return err
			}
			r.NoLog = true // the log is the output: stdout
			res, err := r.Enterprise(c.Context(), cn, "run", o.args(o.execute)...)
			if a.preview {
				return err
			}
			return a.printRun(c, platform.Messages(res), err)
		},
	}
	a.baseFlag(c, &base, notProd)
	f := c.Flags()
	f.StringVar(&o.command, "command", "", "строка параметра запуска (/C)")
	f.StringVar(&o.execute, "execute", "", "внешняя обработка или отчет (/Execute)")
	f.BoolVar(&o.jobs, "jobs", false, "разрешить клиенту выполнять регламентные задания")
	f.BoolVar(&o.thick, "thick", false, "толстый клиент, обычное приложение; на пустой базе --execute выполняется только с ним")
	detachFlag(c, &detach)
	exclusive(c, "command", "execute")
	return c
}

// printRun prints what the client said: to stdout, or as JSON; err is how
// the run ended, with a hint when the client needed a window.
func (a *app) printRun(c *cobra.Command, out *platform.RunResult, err error) error {
	if a.json {
		if perr := printJSON(c, out); err == nil {
			err = perr
		}
	} else {
		for _, m := range out.Messages {
			_, _ = fmt.Fprintln(c.OutOrStdout(), m)
		}
	}
	if err != nil && strings.Contains(strings.Join(out.Messages, "\n"), platform.NoWindows) {
		err = fmt.Errorf("%w; клиенту понадобилось окно: проверьте пользователя и пароль базы, "+
			"а в коде, что он не задает вопросов", err)
	}
	return err
}

// agentRun runs the client on the agent: the processor goes there first,
// and is removed after the run. With detach the run and the processor are left
// there.
func (a *app) agentRun(c *cobra.Command, b *config.Base, o runOpts, detach bool) error {
	if b.Role == config.RoleProd {
		return config.Refused("база %s рабочая (role: prod): клиента на ней агент не запускает никогда", b.Name)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	args := map[string]any{"command": o.command, "jobs": o.jobs, "thick": o.thick}
	if a.cfg.Timeout > 0 {
		args["timeout"] = a.cfg.Timeout.String()
	}
	req := agent.OpRequest{Op: "enterprise.run", Args: args}
	behind := a.background(c, detach)
	remote, drop := "", func(error) {}
	if o.execute != "" {
		remote = fmt.Sprintf("%s-run-%s%s", b.Name, time.Now().Format("20060102-150405"),
			strings.ToLower(filepath.Ext(o.execute)))
		args["file"] = remote
		say(a, c, "%s на агент %s: %s", o.execute, b.Agent.Name, remote)
		if drop, err = a.upload(c, cl, o.execute, remote, "обработка осталась на агенте"); err != nil {
			return err
		}
	}
	if behind {
		return a.detachWith(c, b, cl, req, remote, drop)
	}
	done, err := a.agentOp(c, b, cl, req)
	drop(err)
	if a.preview {
		return err
	}
	return a.opResult(c, done, err)
}
