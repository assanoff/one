// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
		Short: "Конфигурация базы: выгрузка, загрузка, сравнение, проверка",
		Long: `Команды над основной конфигурацией одной базы; one cfg diff сравнивает и две
конфигурации. В каталоге проекта это база проекта X-one, другая задается -b: имя
из настроек, строка соединения (File=...; или Srvr=...;Ref=...;) или каталог
файловой базы.`,
	}
	c.AddCommand(newCfgDiffCmd(a), newCfgChangesCmd(a), newCfgCheckCmd(a), newCfgRolesCmd(a), newCfgExportCmd(a),
		newCfgDumpCmd(a), newCfgLoadCmd(a), newCfgMergeCmd(a), newCfgRollbackCmd(a))
	return c
}

func newCfgExportCmd(a *app) *cobra.Command {
	var base string
	var o project.ExportOptions
	c := &cobra.Command{
		Use:   "export",
		Short: "Выгрузка основной конфигурации базы в XML-файлы проекта",
		Long: `Направление, обратное one deploy: изменения, сделанные в Конфигураторе, попадают
в файлы, а оттуда в git. По умолчанию выгрузка инкрементальная (по
ConfigDumpInfo.xml); --full выгружает все заново, сначала удалив файлы
конфигурации (.git, .env, README остаются). При незакоммиченных изменениях
отказ: выгрузка их перезапишет.`,
		Example: `  one cfg export              измененное в X-one в файлы
  one cfg export --full       все заново
  one cfg export -n           показать команду`,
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
			return p.Export(c.Context(), o)
		},
	}
	a.baseFlag(c, &base, there)
	c.Flags().BoolVar(&o.Full, "full", false, "полная выгрузка")
	c.Flags().BoolVar(&o.Overwrite, "overwrite", false, "выгружать поверх незакоммиченных изменений")
	return c
}

func newCfgCheckCmd(a *app) *cobra.Command {
	var base string
	var o project.CheckOptions
	c := &cobra.Command{
		Use:   "check",
		Short: "Проверка модулей основной конфигурации",
		Long: `Команда "Проверка модулей" меню "Конфигурация" Конфигуратора в пакетном режиме,
без загрузки файлов. Режимы: --modes, иначе ONE_CHECK_MODES из .env проекта или
check-modes из настроек, иначе по Configuration.xml: для обычного приложения
толстый клиент, сервер и внешнее соединение, для управляемого тонкий клиент
вместо толстого.

Код 1 дают только новые ошибки, известные лежат в .one\check. Первая проверка
базы показывает все: ошибки объектов, измененных после коммита, новые, остальные
записываются как известные. Без коммита новые все.`,
		Example: `  one cfg check
  one cfg check --extended
  one cfg check --modes Server,ThinClient`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			return p.CheckModules(c.Context(), o)
		},
	}
	a.baseFlag(c, &base, there)
	c.Flags().StringSliceVar(&o.Modes, "modes", nil, "режимы проверки через запятую (ThinClient, Server, ...)")
	c.Flags().BoolVar(&o.Extended, "extended", false, "расширенная проверка (-ExtendedModulesCheck)")
	c.Flags().BoolVar(&o.Baseline, "baseline", false, "записать ошибки этой проверки в базовый список как известные")
	return c
}

func newCfgDumpCmd(a *app) *cobra.Command {
	var base string
	var db, detach bool
	c := &cobra.Command{
		Use:   "dump <файл.cf>",
		Short: "Выгрузка конфигурации базы в файл .cf",
		Long: `Выгружает основную конфигурацию (/DumpCfg), ту, что открыта в Конфигураторе. С
--db выгружает конфигурацию базы данных (/DumpDBCfg), по которой база работает;
они различаются, пока правки не приняты (F7). .cf для рабочей базы выпускает
one release: только из коммита и со сверкой прав ролей.

У базы через агента .cf выгружает агент (хватает права read), one скачивает его
и на агенте удаляет. С -d файл не указывается: печатается номер операции, .cf
остается на агенте, скачает его one job get, а с --rm и удалит там.`,
		Example: `  one cfg dump C:\Temp\shop-one.cf
  one cfg dump -b shop C:\Temp\shop-data.cf
  one cfg dump -b shop --db C:\Temp\shop-db.cf
  one cfg dump -b shop-prod shop.cf           через агента на сервере
  one cfg dump -b shop-prod -d                в фоне; скачать: one job get <номер>`,
		Args: func(c *cobra.Command, operands []string) error {
			if detach && len(operands) > 0 {
				return wrongCall(c, "с -d файл не указывается: его скачает one job get <номер> -o %s", operands[0])
			}
			if detach {
				return nil
			}
			return args(1, 1)(c, operands)
		},
		RunE: func(c *cobra.Command, operands []string) error {
			if detach {
				return a.dumpBehind(c, base, db)
			}
			file, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			if b, err := a.resolve(base, config.KindDev); err == nil && base != "" && b.Agent != nil {
				if err := a.agentDump(c, b, file, db); err != nil {
					return err
				}
				return a.printPath(c, "cf", file)
			}
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			if err := p.DumpCfg(c.Context(), file, db); err != nil {
				return err
			}
			if a.json {
				return printJSON(c, map[string]string{"cf": file})
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), file)
			return err
		},
	}
	a.baseFlag(c, &base, anyConfig)
	c.Flags().BoolVar(&db, "db", false, "конфигурация базы данных, а не основная")
	detachFlag(c, &detach)
	return c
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
		Long: `Выполняет /LoadCfg, с --update-db и /UpdateDBCfg в том же запуске. Загрузка .cf
не расширяет права ролей (в отличие от загрузки XML в 8.3.27). После нее база
проекта не совпадает с файлами, их выгружает one cfg export --full. Рабочие базы
(role: prod) и серверные базы без роли не меняются.

База через агента (agent: в настройках): .cf передается агенту, и он загружает
его на сервере (операция cfg.load, ключу нужно право act). Сеансы базы при этом
не мешают. Конфигурацию базы данных агент не обновляет, поэтому --update-db для
такой базы дает отказ: загруженное принимает человек, F7 в Конфигураторе. На
рабочую базу .cf доставляет one push: проверка непринятых правок, прежняя
конфигурация в .cf, сверка с git.`,
		Example: `  one cfg load --update-db prod.cf     .cf прода в X-one
  one cfg load -b shop-test art.cf     через агента на сервере
  one cfg load -b shop-test art.cf -d  в фоне, печатает номер операции
  one cfg load -b shop -n art.cf       что будет сделано`,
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
			if p.Root != "" && !a.preview {
				p.Say("Файлы проекта теперь не совпадают с базой: one cfg export --full")
			}
			return nil
		},
	}
	a.baseFlag(c, &base, notProd)
	c.Flags().BoolVar(&updateDB, "update-db", false, "сразу обновить конфигурацию базы данных (не для базы через агента)")
	detachFlag(c, &detach)
	return c
}

func newCfgRollbackCmd(a *app) *cobra.Command {
	var base string
	var allowProd, detach bool
	c := &cobra.Command{
		Use:   "rollback -b <база>",
		Short: "Возврат основной конфигурации к конфигурации базы данных",
		Long: `Убирает из основной конфигурации непринятое (F7): загруженное one push,
one cfg load или сделанное в Конфигураторе. Сначала показывает, что будет
потеряно, и сохраняет основную конфигурацию в .cf, затем выполняет /RollbackCfg.
Данные и работа базы не меняются. Без непринятых правок ничего не делает.
Непринятое без отката показывает one cfg diff <база>.

Прежняя конфигурация остается в .one\rollback проекта, вне проекта в каталоге
состояния one, а у базы через агента в файлах агента. Агенту нужно право act;
для рабочей базы (role: prod) нужны --allow-prod и права prod-act и
allow-prod-writes, как у one push. Рабочая база не через агента не меняется.`,
		Example: `  one cfg rollback -b shop-one
  one cfg rollback -b shop-prod --allow-prod     отмена one push
  one cfg rollback -b shop-test -n               что будет сделано
  one cfg rollback -b shop-test -d               в фоне; что убрано: one job status <номер>`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if base == "" {
				return noBaseNamed(c)
			}
			var res agent.RollbackResult
			where := ""
			if detach {
				b, err := a.detachedBase(c, base)
				if err != nil {
					return err
				}
				_, err = a.agentRollback(c, b, allowProd, true, &res)
				return err
			}
			if b, err := a.resolve(base, config.KindDev); err == nil && b.Agent != nil {
				if where, err = a.agentRollback(c, b, allowProd, false, &res); err != nil {
					return err
				}
			} else if err := a.rollback(c, base, &res); err != nil {
				return err
			}
			if a.preview {
				return nil
			}
			if res.Backup != "" {
				say(a, c, "прежняя основная конфигурация%s: %s", where, res.Backup)
			}
			if a.json {
				return printJSON(c, res)
			}
			return nil
		},
	}
	a.baseFlag(c, &base, changeable)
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
	}
	return nil
}

func newCfgChangesCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "changes",
		Short: "Объекты базы, измененные после последней загрузки или выгрузки",
		Long: `Быстрая проверка без выгрузки (-getChanges): объекты базы, измененные по
сравнению с версиями, которые one запомнил при своей последней загрузке или
выгрузке (.one\state\ConfigDumpInfo.xml, а если его нет, ConfigDumpInfo.xml
проекта). Ответ FullDump означает, что сравнить нельзя (другая база или
выгрузка); тогда поможет one cfg export во временный каталог. Ничего не меняет.
Объекты печатаются в stdout по одному в строке.`,
		Example: `  one cfg changes
  one cfg changes -b shop-one --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, true)
			if err != nil {
				return err
			}
			lines, err := changes(c, p)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, lines)
			}
			if len(lines) == 0 && !a.preview {
				p.Say("Изменений нет: база = последней загрузке или выгрузке one")
			}
			for _, l := range lines {
				if _, err := fmt.Fprintln(c.OutOrStdout(), l); err != nil {
					return err
				}
			}
			return nil
		},
	}
	a.baseFlag(c, &base, there)
	return c
}

// changes runs -getChanges against the project's ConfigDumpInfo.xml.
func changes(c *cobra.Command, p *project.Project) ([]string, error) {
	info := p.BaseDumpInfo()
	if _, err := os.Stat(info); err != nil {
		return nil, config.NotFound("нет %s, сравнивать не с чем", info)
	}
	tmp, err := os.MkdirTemp("", "one-changes-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // a temporary folder
	out := filepath.Join(tmp, "changes.txt")
	_, err = p.Runner.Designer(c.Context(), p.Conn, "changes", "/DumpConfigToFiles", filepath.Join(tmp, "dump"),
		"-Format", "Hierarchical", "-getChanges", out, "-configDumpInfoForChanges", info)
	if err != nil || p.Preview {
		return nil, err
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	var lines []string
	for l := range strings.SplitSeq(platform.DecodeLog(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

func newCfgRolesCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "roles",
		Short: "Сверка прав ролей базы с файлами проекта",
		Long: `Роли выгружаются из базы и сравниваются с Roles/*/Ext/Rights.xml проекта без
учета порядка объектов и прав. Полная загрузка из XML в 8.3.27 может расширить
права (InteractiveDeleteMarked превращается в Update, Edit); one release делает
эту сверку сам.`,
		Example: `  one cfg roles
  one cfg roles -b shop-one`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, true)
			if err != nil {
				return err
			}
			return p.VerifyRoles(c.Context())
		},
	}
	a.baseFlag(c, &base, there)
	return c
}
