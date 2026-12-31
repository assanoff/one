// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"io"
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
		Short:   "Базы: список, создание, копия, .dt, проверка, запуск, запрет входа",
		Long: `Базы на этой машине: создать, скопировать, выгрузить, проверить, открыть. Вход в базу на сервере
закрывает агент. Базу называют словом, one base check shop. Какие бывают имена: one help bases.`,
	}
	c.AddCommand(newBasesCmd(a, "one base ls"), newBaseCreateCmd(a), newBaseCopyCmd(a), newBaseDumpCmd(a),
		newBaseRestoreCmd(a), newBaseCheckCmd(a), newBaseOpenCmd(a), newBaseLockCmd(a), newBaseUnlockCmd(a), newBaseRmCmd(a))
	return c
}

// newBasesTopic is a page of the help and no command: what -b takes, told once
// for all the commands.
func newBasesTopic() *cobra.Command {
	return &cobra.Command{
		Use:   "bases",
		Short: "Как назвать базу и какую берет команда без -b",
		Long: `Базу называют словом, если работают над ней (one base check shop), и флагом -b, если в ней
(one query -b shop '...'). Это может быть:

  shop                         имя из настроек или по соглашению
  C:\Temp\copy                 каталог файловой базы
  shop@C:\Temp\copy            каталог, а учетная запись от базы shop
  'File="C:\Temp\copy";'       строка соединения, для серверной Srvr="...";Ref="...";

У проекта X до трех баз. Без имени в его каталоге команда берет одну из них:

  X-one     база разработки: load, release, cfg, ext, base open --designer
  X         копия с данными: query, describe, exec, call, run, mcp, base; если ее нет, X-one
  X-prod    рабочая: diff, pull, push, session ls

Каталоги этих баз по соглашению: ~/one/X-one и ~/one/X. Рабочую базу описывают в настройках:
напрямую one ее не меняет и не читает, только через агента. Какие базы есть: one ls.`,
	}
}

// platforms is what one platform reports.
type platforms struct {
	Versions []platformRow `json:"versions"` // oldest first
	COM      comStatus     `json:"com"`
}

// platformRow is one installed version of the platform.
type platformRow struct {
	Version string   `json:"version"`
	Bin     string   `json:"bin"`
	Tools   []string `json:"tools"`
	Default bool     `json:"default"` // the Designer one runs by default
}

// comStatus is the COM connector: Windows has one at a time.
type comStatus struct {
	ProgID     string   `json:"prog_id"`
	Registered string   `json:"registered"` // the DLL, "" when none
	Version    string   `json:"version,omitempty"`
	Installed  []string `json:"installed"` // comcntr.dll of every platform, newest first
}

func newPlatformCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "platform",
		Short: "Версии платформы и зарегистрированный COM-коннектор",
		Long: `Показывает установленные версии платформы, * у той, что запускается по умолчанию, и COM-коннектор:
через него работают команды с данными и агент. Коннектор в Windows один, и нужна версия, которой
открывается база, а для серверной базы версия сервера. Печатает готовые строки regsvr32.`,
		Example: `  one platform
  one platform --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			ps := platform.Installed(platform.Roots())
			def, _ := platform.PickDesigner(ps, a.cfg.Platform)
			res := platforms{
				Versions: make([]platformRow, len(ps)),
				COM:      comStatus{ProgID: com.ProgID, Registered: platform.Connector(com.ProgID)},
			}
			if res.COM.Registered != "" {
				res.COM.Version = platform.ConnectorVersion(res.COM.Registered)
			}
			for i, p := range ps {
				res.Versions[i] = platformRow{Version: p.Version, Bin: p.Bin, Tools: p.Tools(), Default: p.Bin == def.Bin}
			}
			for _, p := range slices.Backward(ps) {
				if dll := p.Exe("comcntr.dll"); dll != "" {
					res.COM.Installed = append(res.COM.Installed, dll)
				}
			}
			if a.json {
				return printJSON(c, res)
			}
			return printPlatforms(c.OutOrStdout(), res)
		},
	}
}

func printPlatforms(w io.Writer, res platforms) error {
	tw := columns(w)
	for _, r := range res.Versions {
		mark := ""
		if r.Default {
			mark = "*"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Version, mark, strings.Join(r.Tools, ","), r.Bin)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	s := res.COM
	if s.Registered == "" {
		_, _ = fmt.Fprintf(w, "\n%s: не зарегистрирован\n", s.ProgID)
	} else {
		_, _ = fmt.Fprintf(w, "\n%s: %s (%s)\n", s.ProgID, s.Version, s.Registered)
	}
	if len(s.Installed) == 0 {
		_, err := fmt.Fprintln(w, "comcntr.dll нет ни в одной версии платформы: поставьте платформу с компонентом сервера 1С:Предприятия или COM-соединения")
		return err
	}
	_, _ = fmt.Fprintln(w, "зарегистрировать (PowerShell от имени администратора):")
	for _, dll := range s.Installed {
		mark := ""
		if strings.EqualFold(dll, s.Registered) {
			mark = "    # зарегистрирован сейчас"
		}
		// Not %q: it doubles the backslashes, and the line gets pasted.
		_, _ = fmt.Fprintf(w, "  regsvr32 \"%s\"%s\n", dll, mark)
	}
	return nil
}

func newConfigCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Настройки one",
		Long:  "Что one взял из файла настроек, переменных ONE_* и флагов.",
	}
	view := &cobra.Command{
		Use:   "view",
		Short: "Действующие настройки: файл, ONE_* и флаги вместе",
		Long: `Показывает действующие настройки: флаги, переменные ONE_<КЛЮЧ>, файл и умолчания, они отмечены.
Файл: --config, иначе $ONE_CONFIG, иначе ~/.config/one/config.yaml; он не обязателен.

Ошибки в файле называет в stderr и показывает остальное; что исправить, скажет и one doctor.`,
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
			text, err := encodeYAML(&view)
			if err != nil {
				return err
			}
			_, err = c.OutOrStdout().Write(text)
			return err
		},
	}
	c.AddCommand(view)
	return c
}
