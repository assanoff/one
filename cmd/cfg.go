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
		Short: "Основная конфигурация базы: выгрузка, загрузка, проверка",
		Long: `Команды над основной конфигурацией одной базы. Внутри каталога проекта –
база X-one проекта, другая – через -b: имя из настроек, строка соединения
(File=...; или Srvr=...;Ref=...;) или каталог файловой базы.`,
	}
	c.AddCommand(newCfgExportCmd(a), newCfgCheckCmd(a), newCfgDumpCmd(a), newCfgLoadCmd(a),
		newCfgCompareCmd(a), newCfgDiffCmd(a), newCfgMergeCmd(a), newCfgRollbackCmd(a), newCfgChangesCmd(a), newCfgRolesCmd(a))
	return c
}

func baseFlag(c *cobra.Command, p *string) {
	c.Flags().StringVarP(p, "base", "b", "", "база: имя, File=...; Srvr=...;Ref=...; каталог или "+
		"<база>@<каталог> (копия с учётной записью базы)")
}

func newCfgExportCmd(a *app) *cobra.Command {
	var base string
	var o project.ExportOptions
	c := &cobra.Command{
		Use:   "export",
		Short: "Основная конфигурация базы → XML-файлы проекта",
		Long: `Обратное направление к one deploy: когда конфигурацию меняли прямо в
Конфигураторе, выгрузка переносит изменения в файлы, а оттуда в git.
По умолчанию инкрементально (по ConfigDumpInfo.xml); --full выгружает всё
заново, сначала удалив файлы конфигурации (.git, .env, README не трогаются).
При незакоммиченных изменениях откажется: выгрузка их перезапишет.`,
		Example: `  one cfg export              изменённое в X-one → файлы
  one cfg export --full       всё заново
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
	baseFlag(c, &base)
	c.Flags().BoolVar(&o.Full, "full", false, "полная выгрузка")
	c.Flags().BoolVar(&o.Overwrite, "overwrite", false, "выгружать поверх незакоммиченных изменений")
	return c
}

func newCfgCheckCmd(a *app) *cobra.Command {
	var base string
	var modes []string
	var extended, baseline bool
	c := &cobra.Command{
		Use:   "check",
		Short: "Проверка модулей основной конфигурации",
		Long: `«Конфигурация → Проверка модулей» в пакетном режиме, без загрузки файлов.
Режимы: --modes, иначе ONE_CHECK_MODES из .env проекта или check-modes из
настроек, иначе по Configuration.xml: обычное приложение – толстый клиент,
сервер и внешнее соединение; управляемое – тонкий клиент вместо толстого.`,
		Example: `  one cfg check
  one cfg check --extended
  one cfg check --modes Server,ThinClient`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			if len(modes) > 0 {
				p.CheckModes = modes
			}
			return p.CheckModules(c.Context(), project.CheckOptions{Extended: extended, Baseline: baseline})
		},
	}
	baseFlag(c, &base)
	c.Flags().StringSliceVar(&modes, "modes", nil, "режимы проверки через запятую (ThinClient, Server, ...)")
	c.Flags().BoolVar(&extended, "extended", false, "расширенная проверка (-ExtendedModulesCheck)")
	c.Flags().BoolVar(&baseline, "baseline", false, "ошибки этой проверки – известные: записать их в базовый список")
	return c
}

func newCfgDumpCmd(a *app) *cobra.Command {
	var base string
	var db bool
	c := &cobra.Command{
		Use:   "dump <файл.cf>",
		Short: "Конфигурация базы → файл .cf: основная или, с --db, конфигурация базы данных",
		Long: `/DumpCfg – основная конфигурация, та, что в Конфигураторе. С --db –
/DumpDBCfg: конфигурация базы данных, по которой база работает; они разные,
пока правки не приняты (F7). Для .cf, который пойдёт в рабочую базу, есть one
release: он выпускает .cf только из коммита и сверяет права ролей.

База через агента: .cf выгружает агент (хватает права read), one скачивает его и
на агенте удаляет.`,
		Example: `  one cfg dump C:\Temp\shop-one.cf
  one cfg dump -b shop C:\Temp\shop-data.cf
  one cfg dump -b shop --db C:\Temp\shop-db.cf
  one cfg dump -b shop-prod shop.cf           через агента на сервере`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			file, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			if b, err := a.cfg.Resolve(base, ".", config.KindDev); err == nil && base != "" && b.Agent != nil {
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
	baseFlag(c, &base)
	c.Flags().BoolVar(&db, "db", false, "конфигурация базы данных, а не основная")
	return c
}

func newCfgLoadCmd(a *app) *cobra.Command {
	var base string
	var updateDB bool
	c := &cobra.Command{
		Use:   "load <файл.cf>",
		Short: "Файл .cf → основная конфигурация базы",
		Long: `/LoadCfg, с --update-db – и /UpdateDBCfg в том же запуске. Загрузка .cf не
расширяет права ролей (в отличие от загрузки XML в 8.3.27). После неё база
проекта не совпадает с файлами: выгрузите их (one cfg export --full).
Рабочие базы (role: prod) не меняет.

База через агента (agent: в настройках): .cf уходит на агента, и тот
загружает его на сервере (операция cfg.load, ключу нужно право act). Сеансы
базы при этом не мешают. Конфигурацию базы данных агент не обновляет, поэтому
--update-db для такой базы – отказ: загруженное принимает человек, F7 в
Конфигураторе. На рабочую базу .cf доставляет one push: проверка непринятых
правок, прежняя конфигурация в .cf, сверка с git.`,
		Example: `  one cfg load --update-db prod.cf     .cf прода в X-one
  one cfg load -b shop-test art.cf     через агента на сервере
  one cfg load -b shop -n art.cf       что будет сделано`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			if b, err := a.cfg.Resolve(base, ".", config.KindDev); err == nil && base != "" && b.Agent != nil {
				return a.agentLoad(c, b, operands[0], updateDB)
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
	baseFlag(c, &base)
	c.Flags().BoolVar(&updateDB, "update-db", false, "сразу обновить конфигурацию базы данных (не для базы через агента)")
	return c
}

func newCfgCompareCmd(a *app) *cobra.Command {
	var base, with string
	var full bool
	c := &cobra.Command{
		Use:   "compare",
		Short: "Чем отличаются конфигурации базы: база данных, основная, файл .cf",
		Long: `Отчёт Конфигуратора о сравнении (/CompareCfg): какие объекты изменены, что
есть только с одной стороны; с --full – и значения. Ничего не меняет, сеансы
базы не мешают. Что сравнивается, говорит --with:

  main         конфигурация базы данных против основной: что изменит F7
               в Конфигураторе (так без --with)
  db           основная против конфигурации базы данных: что вернёт
               one cfg rollback
  <файл.cf>    основная против файла: что изменит его загрузка

База через агента: сравнивает агент (операция cfg.compare, хватает права read),
файл .cf уходит на агента и после сравнения там удаляется.

Объекты сопоставляются по внутренним идентификаторам, как при F7: удалённый и
созданный заново под тем же именем – другой объект, данные прежнего F7 удалит.
Изредка платформа теряет часть отличий или все, поэтому one сравнивает дважды, а
ответ «отличий нет» проверяет, выгрузив обе конфигурации.

Код 0 и при отличиях; в --json есть признак same. Сравнить две разные базы или
два файла .cf – one cfg diff.`,
		Example: `  one cfg compare                          непринятые правки X-one
  one cfg compare -b shop-prod             что изменит F7 на рабочей базе
  one cfg compare -b shop-prod --with shop-20261219-120000-abc1234.cf --full
  one cfg compare -b shop-one --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			file := with != platform.MainCfg && with != platform.DBCfg
			if file {
				if !strings.EqualFold(filepath.Ext(with), ".cf") {
					return usageError{fmt.Errorf("--with %q: нужно main, db или файл .cf", with)}
				}
				var err error
				if with, err = filepath.Abs(with); err != nil {
					return err
				}
				if _, err := os.Stat(with); err != nil {
					return config.NotFound("нет файла %s", with)
				}
			}
			if b, err := a.cfg.Resolve(base, ".", config.KindDev); err == nil && base != "" && b.Agent != nil {
				res, err := a.agentCompare(c, b, with, file, full)
				return a.printComparison(c, res, err)
			}
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			res, err := p.Runner.Compare(c.Context(), p.Conn, "compare", agent.CompareWith(with), with, full)
			return a.printComparison(c, res, err)
		},
	}
	baseFlag(c, &base)
	f := c.Flags()
	f.StringVar(&with, "with", platform.MainCfg, "с чем сравнить: main, db или файл .cf")
	f.BoolVar(&full, "full", false, "и значения свойств, и тексты модулей")
	return c
}

// printComparison prints the report of a comparison; with -n there is none.
func (a *app) printComparison(c *cobra.Command, res *platform.Comparison, err error) error {
	switch {
	case err != nil || a.preview:
		return err
	case a.json:
		return printJSON(c, res)
	case res.Same:
		say(a, c, "отличий нет: %s", comparedWords(res))
		return nil
	}
	say(a, c, "%s", comparedWords(res))
	_, err = fmt.Fprintln(c.OutOrStdout(), res.Report)
	return err
}

// comparedWords says what a comparison compared.
func comparedWords(res *platform.Comparison) string {
	word := func(cfg string) string {
		switch cfg {
		case platform.MainCfg:
			return "основная конфигурация"
		case platform.DBCfg:
			return "конфигурация базы данных"
		}
		return "файл " + cfg
	}
	return word(res.First) + " → " + word(res.Second)
}

func newCfgRollbackCmd(a *app) *cobra.Command {
	var base string
	var allowProd bool
	c := &cobra.Command{
		Use:   "rollback -b <база>",
		Short: "Возвращает основную конфигурацию к конфигурации базы данных",
		Long: `Убирает из основной конфигурации то, что ещё не принято (F7): загруженное
one push, one cfg load или сделанное в Конфигураторе. Сначала показывает, что
будет потеряно, и сохраняет основную конфигурацию в .cf, потом – /RollbackCfg.
Данные и работа базы не меняются. Без непринятых правок ничего не делает.
Посмотреть заранее – one cfg compare -b <база>.

Прежняя конфигурация остаётся в .one\rollback проекта, вне проекта – в каталоге
состояния one, а базы через агента – в файлах агента. Агенту нужно право act; на
рабочую базу (role: prod) – --allow-prod, права prod-act и allow-prod-writes, как
у one push. Рабочую базу не через агента команда не меняет.`,
		Example: `  one cfg rollback -b shop-one
  one cfg rollback -b shop-prod --allow-prod     передумали после one push
  one cfg rollback -b shop-test -n               что будет сделано`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if base == "" {
				return wrongCall(c, "не названа база: нужен -b <база>")
			}
			var res agent.RollbackResult
			where := ""
			if b, err := a.cfg.Resolve(base, ".", config.KindDev); err == nil && b.Agent != nil {
				if where, err = a.agentRollback(c, b, allowProd, &res); err != nil {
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
	baseFlag(c, &base)
	allowProdFlag(c, &allowProd)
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
		Short: "Какие объекты базы изменены после последней загрузки или выгрузки one",
		Long: `Быстрая проверка без выгрузки (-getChanges): какие объекты базы изменены
по сравнению с версиями, которые one запомнил при последней загрузке или
выгрузке (.one\state\ConfigDumpInfo.xml; нет его – ConfigDumpInfo.xml проекта).
FullDump – сравнить нельзя (другая база или выгрузка); тогда помогает one cfg
export во временный каталог. Ничего не меняет. Объекты – в stdout, по одному
в строке.`,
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
	baseFlag(c, &base)
	return c
}

// changes runs -getChanges against the project's ConfigDumpInfo.xml.
func changes(c *cobra.Command, p *project.Project) ([]string, error) {
	info := p.BaseDumpInfo()
	if _, err := os.Stat(info); err != nil {
		return nil, config.NotFound("нет %s – сравнивать не с чем", info)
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
		Short: "Права ролей базы совпадают с файлами проекта?",
		Long: `Роли выгружаются из базы и сравниваются с Roles/*/Ext/Rights.xml проекта без
учёта порядка объектов и прав. Полная загрузка из XML в 8.3.27 может
расширить права (InteractiveDeleteMarked → Update, Edit); one release делает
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
	baseFlag(c, &base)
	return c
}
