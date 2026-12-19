// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

func newCfgCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "cfg",
		Short: "Основная конфигурация базы: выгрузка, загрузка, проверка",
		Long: `Команды над основной конфигурацией одной базы. Внутри каталога проекта —
база X-dev проекта, другая — через -b: имя из настроек, строка соединения
(File=...; или Srvr=...;Ref=...;) или каталог файловой базы.`,
	}
	c.AddCommand(newCfgExportCmd(a), newCfgCheckCmd(a), newCfgDumpCmd(a), newCfgLoadCmd(a),
		newCfgChangesCmd(a), newCfgRolesCmd(a))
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
		Example: `  one cfg export              изменённое в X-dev → файлы
  one cfg export --full       всё заново
  one cfg export -n           показать команду`,
		Args: args(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, config.KindDev, true)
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
настроек, иначе по Configuration.xml: обычное приложение — толстый клиент,
сервер и внешнее соединение; управляемое — тонкий клиент вместо толстого.`,
		Example: `  one cfg check
  one cfg check --extended
  one cfg check --modes Server,ThinClient`,
		Args: args(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, config.KindDev, false)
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
	c.Flags().BoolVar(&baseline, "baseline", false, "ошибки этой проверки — известные: записать их в базовый список")
	return c
}

func newCfgDumpCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "dump <файл.cf>",
		Short: "Основная конфигурация базы → файл .cf",
		Long: `/DumpCfg. Для .cf, который пойдёт в рабочую базу, есть one release: он
выпускает .cf только из коммита и сверяет права ролей.`,
		Example: `  one cfg dump C:\Temp\shop-dev.cf
  one cfg dump -b shop C:\Temp\shop-data.cf
  one cfg dump -b shop-prod shop.cf           через агента на сервере`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			file, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			if b, err := a.cfg.Resolve(base, ".", config.KindDev); err == nil && base != "" && b.Agent != nil {
				if err := a.agentDump(c, b, file); err != nil || a.preview {
					return err
				}
				return a.printPath(c, "cf", file)
			}
			p, err := a.project(c, base, config.KindDev, false)
			if err != nil {
				return err
			}
			if err := p.DumpCfg(c.Context(), file); err != nil {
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
	return c
}

func newCfgLoadCmd(a *app) *cobra.Command {
	var base string
	var updateDB bool
	c := &cobra.Command{
		Use:   "load <файл.cf>",
		Short: "Файл .cf → основная конфигурация базы",
		Long: `/LoadCfg, с --update-db — и /UpdateDBCfg в том же запуске. Загрузка .cf не
расширяет права ролей (в отличие от загрузки XML в 8.3.27). После неё база
проекта не совпадает с файлами: выгрузите их (one cfg export --full).
Рабочие базы (role: prod) не меняет.

База через агента (agent: в настройках): .cf уходит на агента, и тот
загружает его на сервере (операция cfg.load, ключу нужно право act). На
рабочую базу .cf доставляет one push: бэкап, запрет входа, сверка с git.`,
		Example: `  one cfg load --update-db prod.cf     .cf прода в X-dev
  one cfg load -b shop-test art.cf     через агента на сервере
  one cfg load -b shop -n art.cf       что будет сделано`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			if b, err := a.cfg.Resolve(base, ".", config.KindDev); err == nil && base != "" && b.Agent != nil {
				return a.agentLoad(c, b, operands[0], updateDB)
			}
			p, err := a.project(c, base, config.KindDev, false)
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
	c.Flags().BoolVar(&updateDB, "update-db", false, "сразу обновить конфигурацию базы данных")
	return c
}

func newCfgChangesCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "changes",
		Short: "Какие объекты базы изменены после последней загрузки или выгрузки one",
		Long: `Быстрая проверка без выгрузки (-getChanges): какие объекты базы изменены
по сравнению с версиями, которые one запомнил при последней загрузке или
выгрузке (.one\state\ConfigDumpInfo.xml; нет его — ConfigDumpInfo.xml проекта).
FullDump — сравнить нельзя (другая база или выгрузка); тогда помогает one cfg
export во временный каталог. Ничего не меняет. Объекты — в stdout, по одному
в строке.`,
		Example: `  one cfg changes
  one cfg changes -b shop-dev --json`,
		Args: args(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, config.KindDev, true)
			if err != nil {
				return err
			}
			lines, err := changes(c, p)
			if err != nil {
				return err
			}
			if a.json {
				if lines == nil {
					lines = []string{}
				}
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
		return nil, config.NotFound("нет %s — сравнивать не с чем", info)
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
учёта порядка строк. Полная загрузка из XML в 8.3.27 может расширить права
(InteractiveDeleteMarked → Update, Edit); one release делает эту сверку сам.`,
		Example: `  one cfg roles
  one cfg roles -b shop-dev`,
		Args: args(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, config.KindDev, true)
			if err != nil {
				return err
			}
			return p.VerifyRoles(c.Context())
		},
	}
	baseFlag(c, &base)
	return c
}
