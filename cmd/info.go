// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/com"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// baseRow is one base of "base list".
type baseRow struct {
	Name       string `json:"name"`
	Role       string `json:"role"`
	Connection string `json:"connection"`
	User       string `json:"user,omitempty"`
	Password   string `json:"password"` // where it comes from, never the value
	Project    string `json:"project,omitempty"`
	Source     string `json:"source"`
}

func newBaseCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:     "base",
		Aliases: []string{"ib"},
		Short:   "Базы: список, создать, скопировать, удалить, .dt, проверить и исправить, открыть",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "Базы, с которыми работает one",
		Long: `Базы из настроек и базы проектов по соглашениям: X-one и копия с данными X,
если она есть. Пароли не показываются – только откуда они берутся (env:,
file:, .env проекта).`,
		Example: `  one base list
  one base list --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			rows, err := a.bases()
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, rows)
			}
			tw := columns(c.OutOrStdout())
			for _, r := range rows {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Name, r.Role, r.Connection, r.Source)
			}
			return tw.Flush()
		},
	}
	c.AddCommand(list, newBaseCreateCmd(a), newBaseCopyCmd(a), newBaseRmCmd(a),
		newBaseDumpCmd(a), newBaseRestoreCmd(a), newBaseCheckCmd(a), newBaseOpenCmd(a))
	return c
}

func (a *app) bases() ([]baseRow, error) {
	var rows []baseRow
	seen := map[string]bool{}
	add := func(b *config.Base) {
		if seen[strings.ToLower(b.Name)] {
			return
		}
		seen[strings.ToLower(b.Name)] = true
		rows = append(rows, baseRow{
			Name: b.Name, Role: string(b.Role), Connection: b.Connection(), User: b.User,
			Password: b.Password.String(), Project: b.Project, Source: b.Source,
		})
	}
	for _, name := range slices.Sorted(maps.Keys(a.cfg.Bases)) {
		b, err := a.cfg.Resolve(name, ".", config.KindDev)
		if err != nil {
			return nil, err
		}
		add(b)
	}
	ps, err := a.projects(nil, true, true)
	if err != nil {
		return rows, nil //nolint:nilerr // no projects folder: only the configured bases
	}
	for _, cp := range ps {
		kinds := []config.Kind{config.KindDev}
		if a.cfg.HasData(cp) {
			kinds = append(kinds, config.KindData)
		}
		for _, k := range kinds {
			b, err := a.cfg.BaseOf(cp, k)
			if err != nil {
				return nil, err
			}
			add(b)
		}
	}
	return rows, nil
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
		Short: "Версии платформы и что в них есть (designer, thin, com, ibcmd, rac, ras)",
		Long: `Столбцы: версия, * у той, которую one берёт по умолчанию, что в ней есть,
каталог.`,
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
		Short: "Какой COM-коннектор зарегистрирован; как зарегистрировать другой",
		Long: `Команды с данными (query, exec, mcp serve…) и агент – с данными и с сеансами
кластера – работают через COM-коннектор: comcntr.dll платформы. Windows знает
его, только когда он зарегистрирован, и всегда один: побеждает последний
regsvr32. Регистрировать – коннектор той версии, которой открывается база, а у
серверной – версии сервера, из PowerShell от имени администратора.
Команда печатает готовые строки regsvr32 для всех установленных версий.`,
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
				_, err := fmt.Fprintln(w, "\ncomcntr.dll нет ни в одной версии платформы: поставьте платформу с компонентом «Сервер 1С:Предприятия» или «COM-соединение»")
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
		Long: `Порядок: флаги > переменные ONE_<КЛЮЧ> > файл настроек > умолчание. Файл –
--config, $ONE_CONFIG или ~/.config/one/config.yaml.

  home       каталог файловых баз проектов (X-one)    ONE_HOME       нет умолчания
  conf       каталог проектов                         ONE_CONF       <home>/conf
  artifacts  каталог выпусков .cf (one release)       ONE_ARTIFACTS  нет умолчания
  prod-dir   каталог .cf рабочих баз без агента       ONE_PROD_DIR   нет; --prod-dir
  platform   версия платформы, --platform             ONE_PLATFORM   самая новая
  timeout    предел запуска платформы, --timeout      ONE_TIMEOUT    2h
  bases, projects                                     только в файле

Без файла one работает в проекте с базой из -b или .env проекта (ONE_IB_PATH);
каталог, которого никто не задал, команда, которой он нужен, просит задать.`,
		Example: `  one config view
  one config view --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			file := a.cfg.File
			if _, err := os.Stat(file); err != nil {
				file += " (нет файла)"
			}
			_, _ = fmt.Fprintf(a.progress(c), "# %s\n", file)
			view := map[string]any{
				"home": a.cfg.Home, "conf": a.cfg.Conf, "artifacts": a.cfg.Artifacts,
				"prod-dir": a.cfg.ProdDir, "platform": a.cfg.Platform, "timeout": a.cfg.Timeout.String(),
				"bases": a.cfg.Bases, "projects": a.cfg.Projects,
			}
			if a.json {
				return printJSON(c, view)
			}
			enc := yaml.NewEncoder(c.OutOrStdout())
			enc.SetIndent(2)
			if err := enc.Encode(view); err != nil {
				return err
			}
			return enc.Close()
		},
	}
	c.AddCommand(view)
	return c
}
