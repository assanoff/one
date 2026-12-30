// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/com"
	"github.com/assanoff/one/platform"
)

func newBaseCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:     "base",
		Aliases: []string{"ib"},
		Short:   "Базы: список, создание, копия, .dt, проверка, запуск",
	}
	c.AddCommand(newBasesCmd(a, "list", "one base list", "ls"), newBaseCreateCmd(a), newBaseCopyCmd(a),
		newBaseDumpCmd(a), newBaseRestoreCmd(a), newBaseCheckCmd(a), newBaseOpenCmd(a), newBaseRmCmd(a))
	return c
}

// platformRow is one installed version of "platform list".
type platformRow struct {
	Version string   `json:"version"`
	Bin     string   `json:"bin"`
	Tools   []string `json:"tools"`
	Default bool     `json:"default"` // the Designer one runs by default
}

func newPlatformCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "platform",
		Short: "Установленные версии платформы",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "Список версий платформы и их состав",
		Long: `Столбцы: версия, * у той, которую one берет по умолчанию, состав (designer,
thin, com, ibcmd, rac, ras), каталог.`,
		Example: `  one platform list
  one platform list --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			ps := platform.Installed(platform.Roots())
			def, _ := platform.PickDesigner(ps, a.cfg.Platform)
			rows := make([]platformRow, len(ps))
			for i, p := range ps {
				rows[i] = platformRow{Version: p.Version, Bin: p.Bin, Tools: p.Tools(), Default: p.Bin == def.Bin}
			}
			if a.json {
				return printJSON(c, rows)
			}
			tw := columns(c.OutOrStdout())
			for _, r := range rows {
				mark := ""
				if r.Default {
					mark = "*"
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Version, mark, strings.Join(r.Tools, ","), r.Bin)
			}
			return tw.Flush()
		},
	}
	c.AddCommand(list, newPlatformCOMCmd(a))
	return c
}

// comStatus is what "platform com" reports.
type comStatus struct {
	ProgID     string   `json:"prog_id"`
	Registered string   `json:"registered"` // the DLL, "" when none
	Version    string   `json:"version,omitempty"`
	Installed  []string `json:"installed"` // comcntr.dll of every platform, newest first
}

func newPlatformCOMCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "com",
		Short: "Зарегистрированный COM-коннектор и строки для regsvr32",
		Long: `Через COM-коннектор, comcntr.dll платформы, работают команды с данными (query,
exec, mcp serve...) и агент: с данными и с сеансами кластера. Windows видит только
зарегистрированный коннектор, и он всегда один: последний regsvr32 заменяет
прежний. Нужен коннектор той версии, которой открывается база, а для серверной
базы версии сервера; регистрируется он из PowerShell от имени администратора.
Команда печатает, какой коннектор зарегистрирован, и готовые строки regsvr32 для
всех установленных версий.`,
		Example: `  one platform com
  one platform com --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			s := comStatus{ProgID: com.ProgID, Registered: platform.Connector(com.ProgID), Installed: []string{}}
			if s.Registered != "" {
				s.Version = platform.ConnectorVersion(s.Registered)
			}
			for _, p := range slices.Backward(platform.Installed(platform.Roots())) {
				if dll := p.Exe("comcntr.dll"); dll != "" {
					s.Installed = append(s.Installed, dll)
				}
			}
			if a.json {
				return printJSON(c, s)
			}
			w := c.OutOrStdout()
			if s.Registered == "" {
				_, _ = fmt.Fprintf(w, "%s: не зарегистрирован\n", s.ProgID)
			} else {
				_, _ = fmt.Fprintf(w, "%s: %s (%s)\n", s.ProgID, s.Version, s.Registered)
			}
			if len(s.Installed) == 0 {
				_, err := fmt.Fprintln(w, "\ncomcntr.dll нет ни в одной версии платформы: поставьте платформу с компонентом сервера 1С:Предприятия или COM-соединения")
				return err
			}
			_, _ = fmt.Fprintln(w, "\nЗарегистрировать (PowerShell от имени администратора):")
			for _, dll := range s.Installed {
				mark := ""
				if strings.EqualFold(dll, s.Registered) {
					mark = "    # зарегистрирован сейчас"
				}
				// Not %q: it doubles the backslashes, and the line gets pasted.
				_, _ = fmt.Fprintf(w, "  regsvr32 \"%s\"%s\n", dll, mark)
			}
			return nil
		},
	}
}

func newConfigCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Настройки one",
	}
	view := &cobra.Command{
		Use:   "view",
		Short: "Действующие настройки: файл, ONE_* и флаги вместе",
		Long: `Порядок: флаги > переменные ONE_<КЛЮЧ> > файл настроек > умолчание. Файл:
--config, $ONE_CONFIG, $XDG_CONFIG_HOME/one/config.yaml или
~/.config/one/config.yaml, первое из заданного.

  home       каталог файловых баз проектов (X-one)    ONE_HOME       ~/one
  conf       каталог проектов                         ONE_CONF       <home>/conf
  artifacts  каталог выпусков .cf (one release)       ONE_ARTIFACTS  <home>/artifacts
  prod-dir   каталог .cf рабочих баз без агента       ONE_PROD_DIR   нет; --prod-dir
  platform   версия платформы, --platform             ONE_PLATFORM   самая новая
  timeout    предел запуска платформы, --timeout      ONE_TIMEOUT    2h
  agent-wait сколько one job ждет ответа агента       ONE_AGENT_WAIT 5s
  tab-wait   сколько Tab ждет агентов                 ONE_TAB_WAIT   1s
  link-wait  сколько one job восстанавливает связь    ONE_LINK_WAIT  5m
  bases, projects, agents                             только в файле

Файл не обязателен, но если он назван в --config или $ONE_CONFIG, он должен
быть. Значения, которых никто не задал, в выводе отмечены: "по умолчанию".
Каталог создает команда, которая в него пишет: one init, one base create,
one release. У prod-dir умолчания нет, команда, которой он нужен, просит его
задать.

Ошибки (нет названного файла, неизвестный ключ, неполное описание базы или
агента) команда называет в stderr и показывает остальное. Другие команды с
такими настройками не работают; что исправить, показывает и one doctor.`,
		Example: `  one config view
  one config view --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if a.unread != nil {
				return a.unread
			}
			file := a.cfg.File
			if _, err := os.Stat(file); err != nil {
				file += " (нет файла)"
			}
			_, _ = fmt.Fprintf(a.progress(c), "# %s\n", file)
			if a.wrong != nil {
				_, _ = fmt.Fprintln(c.ErrOrStderr(), a.wrong)
			}
			if a.json {
				return printJSON(c, a.cfg.View())
			}
			var view yaml.Node
			if err := view.Encode(a.cfg.View()); err != nil {
				return err
			}
			for i := 0; i+1 < len(view.Content); i += 2 {
				if a.cfg.IsDefault(view.Content[i].Value) {
					view.Content[i+1].LineComment = "# по умолчанию"
				}
			}
			enc := yaml.NewEncoder(c.OutOrStdout())
			enc.SetIndent(2)
			if err := enc.Encode(&view); err != nil {
				return err
			}
			return enc.Close()
		},
	}
	c.AddCommand(view)
	return c
}
