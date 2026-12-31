// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

func newCfgCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "cfg",
		Short: "Конфигурация базы: выгрузка, загрузка, проверка",
		Long:  `Команды для основной конфигурации одной базы, без -b это X-one проекта. Сравнивает one diff.`,
	}
	c.AddCommand(newCfgCheckCmd(a), newCfgRolesCmd(a), newCfgExportCmd(a), newCfgDumpCmd(a), newCfgLoadCmd(a),
		newCfgMergeCmd(a), newCfgRollbackCmd(a))
	return c
}

func newCfgExportCmd(a *app) *cobra.Command {
	var base string
	var o project.ExportOptions
	c := &cobra.Command{
		Use:   "export",
		Short: "Выгрузка основной конфигурации базы в XML-файлы проекта",
		Long: `Выгружает основную конфигурацию базы в файлы проекта: так правка из Конфигуратора попадает в git.
Незакоммиченные изменения дают отказ (код 5): выгрузка их перезаписала бы.`,
		Example: `  one cfg export          измененное с прошлого раза
  one cfg export --full   все заново`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, true)
			if err != nil {
				return err
			}
			unlock, err := p.Lock()
			if err != nil {
				return err
			}
			defer unlock()
			if err := p.Export(c.Context(), o); err != nil {
				return err
			}
			a.sayNext(c, p.Base)
			return nil
		},
	}
	a.baseFlag(c, &base, there, notProjects)
	c.Flags().BoolVar(&o.Full, "full", false, "выгрузить все заново")
	c.Flags().BoolVar(&o.Overwrite, "overwrite", false, "поверх незакоммиченных изменений")
	return c
}

func newCfgCheckCmd(a *app) *cobra.Command {
	var base string
	var o project.CheckOptions
	c := &cobra.Command{
		Use:   "check",
		Short: "Проверка модулей основной конфигурации",
		Long: `Проверяет модули основной конфигурации, как "Проверка модулей" в Конфигураторе. Файлов не загружает.

Код 1 дают только новые ошибки. При первой проверке базы это ошибки в объектах, измененных после
коммита, остальные one запоминает как известные.`,
		Example: `  one cfg check
  one cfg check --extended
  one cfg check --baseline    считать все нынешние ошибки известными`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			return p.CheckModules(c.Context(), o)
		},
	}
	a.baseFlag(c, &base, there, notProjects)
	c.Flags().StringSliceVar(&o.Modes, "modes", nil, "режимы: через запятую, Server,ThinClient; по умолчанию по конфигурации")
	c.Flags().BoolVar(&o.Extended, "extended", false, "расширенная проверка")
	c.Flags().BoolVar(&o.Baseline, "baseline", false, "считать ошибки этой проверки известными")
	return c
}

func newCfgDumpCmd(a *app) *cobra.Command {
	var base, out string
	var db, detach bool
	c := &cobra.Command{
		Use:   "dump [-o <файл.cf>]",
		Short: "Выгрузка конфигурации базы в файл .cf",
		Long: `Выгружает основную конфигурацию базы в .cf, с --db конфигурацию базы данных, по которой она
работает. .cf для рабочей базы выпускает one release: из коммита и со сверкой.

У базы через агента выгружает агент (право read), one скачивает файл и на агенте удаляет.`,
		Example: `  one cfg dump                             файл в текущем каталоге
  one cfg dump -b shop -o C:\Temp\shop.cf
  one cfg dump -b shop-prod -d             в фоне; скачать: one job get <номер>`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			switch {
			case detach && out != "":
				return getLater(out)
			case detach:
				return a.dumpBehind(c, base, db)
			}
			b, err := a.resolve(base, config.KindDev)
			remote := err == nil && base != "" && b.Agent != nil
			var p *project.Project
			if !remote {
				if p, err = a.project(c, base, false); err != nil {
					return err
				}
				b = p.Base
			}
			file, err := dumpFile(out, b, ".cf")
			if err != nil {
				return err
			}
			if remote {
				err = a.agentDump(c, b, file, db)
			} else {
				err = p.DumpCfg(c.Context(), file, db)
			}
			if err != nil {
				return err
			}
			return a.printPath(c, "cf", file, "Конфигурация "+b.Name+" выгружена")
		},
	}
	a.baseFlag(c, &base, anyConfig, notProjects)
	outputFlag(c, &out, "файл: .cf, по умолчанию <база>-<дата>-<время>.cf в текущем каталоге")
	c.Flags().BoolVar(&db, "db", false, "конфигурация базы данных, а не основная")
	detachFlag(c, &detach)
	return c
}

// dumpFile is where a dump of the base goes: out, or a file of the current
// folder with the base, the time and ext in its name.
func dumpFile(out string, b *config.Base, ext string) (string, error) {
	return filepath.Abs(cmp.Or(out, b.Name+"-"+time.Now().Format("20060102-150405")+ext))
}

// getLater refuses -o with -d: there is no file to write yet.
func getLater(out string) error {
	return betterCall("-o не работает с -d, файла еще нет: потом его скачает one job get <номер> -o %s", quoted(out))
}

// dumpBehind is one cfg dump -d: the agent dumps, one job get fetches. With
// -n it is the plan of the dump.
func (a *app) dumpBehind(c *cobra.Command, base string, db bool) error {
	b, err := a.detachedBase(c, base)
	if err != nil {
		return err
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	which := platform.MainCfg
	if db {
		which = platform.DBCfg
	}
	req := agent.OpRequest{Op: "cfg.dump", Args: map[string]any{"which": which}}
	if a.background(c, true) {
		return a.detach(c, b, cl, req)
	}
	_, err = a.agentOp(c, b, cl, req)
	return err
}

func newCfgLoadCmd(a *app) *cobra.Command {
	var base string
	var updateDB, detach bool
	c := &cobra.Command{
		Use:   "load <файл.cf>",
		Short: "Загрузка файла .cf в основную конфигурацию базы",
		Long: `Загружает .cf в основную конфигурацию базы. После загрузки в X-one файлы проекта отстают от нее, их
выгрузит one cfg export --full. Рабочую базу не меняет: на нее .cf доставляет one push.

В базу через агента загружает агент (право act). Базу данных он не обновляет: F7 нажимает человек.`,
		Example: `  one cfg load shop.cf --update-db     в X-one и сразу обновить базу данных
  one cfg load shop.cf -b shop-test    в другую базу
  one cfg load shop.cf -n              что будет сделано`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			if detach {
				b, err := a.detachedBase(c, base)
				if err != nil {
					return err
				}
				return a.agentLoad(c, b, operands[0], updateDB, true)
			}
			if b, err := a.resolve(base, config.KindDev); err == nil && base != "" && b.Agent != nil {
				return a.agentLoad(c, b, operands[0], updateDB, false)
			}
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			file, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			if p.Root != "" {
				unlock, err := p.Lock()
				if err != nil {
					return err
				}
				defer unlock()
			}
			if err := p.LoadCfg(c.Context(), file, updateDB); err != nil {
				return err
			}
			p.Done("%s загружен в %s", filepath.Base(file), p.Base.Name)
			if updateDB {
				p.Done("Конфигурация базы данных %s обновлена", p.Base.Name)
			}
			if p.Root != "" && base == "" {
				p.Done("дальше: one cfg export --full, файлы проекта теперь не те, что в базе")
			}
			return nil
		},
	}
	a.baseFlag(c, &base, notProd, notProjects)
	c.Flags().BoolVar(&updateDB, "update-db", false, "сразу обновить базу данных, как F7; не через агента")
	detachFlag(c, &detach)
	return c
}

func newCfgRollbackCmd(a *app) *cobra.Command {
	var base string
	var allowProd, detach bool
	c := &cobra.Command{
		Use:   "rollback -b <база>",
		Short: "Возврат основной конфигурации к конфигурации базы данных",
		Long: `Убирает из основной конфигурации то, что не принято F7: доставку one push, one cfg load, правку в
Конфигураторе. Показывает, что будет потеряно, и сохраняет прежнюю конфигурацию в .cf.

Данные и работа базы не меняются. Рабочей базе нужны агент и --allow-prod.`,
		Example: `  one cfg rollback -b shop-one
  one cfg rollback -b shop-prod --allow-prod    отмена one push
  one cfg rollback -b shop-test -n              что будет сделано`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if base == "" {
				return noBaseNamed(c)
			}
			var res agent.RollbackResult
			if detach {
				b, err := a.detachedBase(c, base)
				if err != nil {
					return err
				}
				_, err = a.agentRollback(c, b, allowProd, true, &res)
				return err
			}
			if b, err := a.resolve(base, config.KindDev); err == nil && b.Agent != nil {
				where, err := a.agentRollback(c, b, allowProd, false, &res)
				if err != nil {
					return err
				}
				if res.Backup != "" {
					say(a, c, "прежняя основная конфигурация%s: %s", where, res.Backup)
				}
			} else if err := a.rollback(c, base, &res); err != nil {
				return err
			}
			if a.preview {
				return nil
			}
			if a.json {
				return printJSON(c, res)
			}
			return nil
		},
	}
	a.baseFlag(c, &base, changeable, "база: обязательно (one help bases)")
	allowProdFlag(c, &allowProd)
	detachFlag(c, &detach)
	return c
}

// rollback is one cfg rollback of a base reached from here.
func (a *app) rollback(c *cobra.Command, base string, res *agent.RollbackResult) error {
	p, err := a.project(c, base, false)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s-%s-before-rollback.cf", p.Base.Name, time.Now().Format("20060102-150405"))
	backup := stateDir("rollback", name)
	if p.Root != "" {
		backup = filepath.Join(p.Root, ".one", "rollback", name)
		unlock, err := p.Lock()
		if err != nil {
			return err
		}
		defer unlock()
	}
	if res.Lost, err = p.Rollback(c.Context(), backup); err != nil || a.preview {
		return err
	}
	if !res.Lost.Same {
		res.Backup = backup
		a.sayNext(c, p.Base)
	}
	return nil
}

func newCfgRolesCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "roles",
		Short: "Сверка прав ролей базы с файлами проекта",
		Long: `Сравнивает права ролей базы с файлами проекта. Расширить их может полная загрузка из XML. one
release делает эту сверку сам.`,
		Example: `  one cfg roles
  one cfg roles -b shop-one`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, true)
			if err != nil {
				return err
			}
			if err := p.VerifyRoles(c.Context()); err != nil {
				return err
			}
			p.Done("Права ролей %s совпадают с git", p.Base.Name)
			return nil
		},
	}
	a.baseFlag(c, &base, there, notProjects)
	return c
}
