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
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/ext"
)

func newExtCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "ext",
		Short: "Расширения: сборка, загрузка, выгрузка, удаление",
		Long: `Расширения конфигурации базы. В каталоге проекта это база проекта X-one, другая
задается -b. Команды, которые меняют базу, рабочие базы (role: prod) не трогают.`,
	}
	c.AddCommand(newExtListCmd(a), newExtBuildCmd(a), newExtLoadCmd(a), newExtApplyCmd(a),
		newExtExportCmd(a), newExtRmCmd(a))
	return c
}

func newExtListCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:   "list",
		Short: "Список расширений базы",
		Long: `Расширения базы через COM-соединение: имя, версия, назначение, активно ли,
безопасный режим. Пользователь берется из настроек базы. Рабочие базы one
напрямую не открывает.`,
		Example: `  one ext list -b shop
  one ext list -b shop-one --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			b, err := a.dataBaseOf(c, base, config.KindDev, false)
			if err != nil {
				return err
			}
			var list []data.Extension
			err = a.withConn(c, b, func(conn *data.Conn) error {
				list, err = conn.Extensions(c.Context())
				return err
			})
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, list)
			}
			if len(list) == 0 {
				if isTerminal(c.OutOrStdout()) {
					say(a, c, "Расширений нет")
				}
				return nil
			}
			w := columns(c.OutOrStdout())
			for _, e := range list {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\tбезопасный режим: %s\t%s\n",
					e.Name, e.Version, e.Purpose, yesNo(e.Active), e.SafeMode, e.Synonym)
			}
			return w.Flush()
		},
	}
	a.baseFlag(c, &base, readHere)
	return c
}

func newExtBuildCmd(a *app) *cobra.Command {
	var o ext.BuildOptions
	var forWhat string
	c := &cobra.Command{
		Use:   "build <src>",
		Short: "Сборка расширения под конфигурацию",
		Long: `Расширение повторяет несколько свойств конфигурации, которую расширяет: режим
запуска, режим совместимости интерфейса, UUID заимствованных объектов, и его
режим совместимости не выше, чем у нее. build берет их из --for и пишет готовое
расширение в -o (по умолчанию <src>\..\build\<имя конфигурации>); UUID
собственных объектов расширения остаются как в src.

--for задает каталог XML-выгрузки конфигурации (проект) или базу: из базы
Конфигуратор выгружает только свойства конфигурации и заимствованные объекты.
Заимствованной роли ПолныеПрава в конфигурации может не быть, тогда она не
заимствуется; остальные заимствованные объекты в ней должны быть.

При режиме совместимости 8.3.8 и ниже общие модули и роли в расширении
недоступны: код общих модулей встраивается в HTTP-сервисы, роли убираются, и
сервис открыт любому пользователю базы. Поэтому тогда нужны --users и/или
--roles или --open: build записывает списки в строки модуля сервиса (имена
переменных в docs/extensions.md), проверяет их сам модуль.`,
		Example: `  one ext build C:\1C\ext\src --for C:\1C\projects\shop
  one ext build C:\1C\ext\src --for shop-one --users api -o C:\Temp\ext-shop
  one ext build C:\1C\ext\src --for shop --open`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			if forWhat == "" {
				return usageError{fmt.Errorf("укажите --for: каталог выгрузки конфигурации или базу")}
			}
			var err error
			if o.Src, err = filepath.Abs(operands[0]); err != nil {
				return err
			}
			if _, err := ext.Name(o.Src); err != nil {
				return err
			}
			target, cleanup, err := a.extTarget(c, o.Src, forWhat, o.Roles)
			if err != nil || a.preview {
				return err
			}
			defer cleanup()
			o.Target = target
			if o.Out == "" {
				name, err := targetName(target)
				if err != nil {
					return err
				}
				o.Out = filepath.Join(filepath.Dir(o.Src), "build", name)
			}
			if o.Out, err = filepath.Abs(o.Out); err != nil {
				return err
			}
			built, err := ext.Build(o)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, built)
			}
			say(a, c, "Для %s: режим совместимости %s, %s", built.For, built.Compat, layout(built))
			say(a, c, "Доступ: %s", access(built, o.Open))
			_, err = fmt.Fprintln(c.OutOrStdout(), built.Out)
			return err
		},
	}
	f := c.Flags()
	f.StringVar(&forWhat, "for", "", "конфигурация: каталог ее XML-выгрузки или база")
	_ = c.RegisterFlagCompletionFunc("for", a.completeBase(there))
	f.StringVarP(&o.Out, "output", "o", "", "каталог готового расширения (заменяется)")
	f.StringSliceVar(&o.Users, "users", nil, "пользователи с доступом к HTTP-сервису, через запятую")
	f.StringSliceVar(&o.Roles, "roles", nil, "роли с доступом к HTTP-сервису, через запятую")
	f.BoolVar(&o.Open, "open", false, "при 8.3.8 и ниже: сервис намеренно открыт всем пользователям")
	return c
}

// extTarget is the dump of the configuration an extension is built for: a
// folder that holds one, or a base, of which the Designer dumps the
// configuration's properties and the objects the extension borrows into a
// temporary folder that cleanup removes.
func (a *app) extTarget(c *cobra.Command, src, forWhat string, roles []string) (dir string, cleanup func(), err error) {
	if _, err := os.Stat(filepath.Join(forWhat, "Configuration.xml")); err == nil {
		abs, err := filepath.Abs(forWhat)
		return abs, func() {}, err
	}
	p, err := a.project(c, forWhat, false)
	if err != nil {
		return "", nil, err
	}
	objects, err := ext.Borrowed(src)
	if err != nil {
		return "", nil, err
	}
	for _, r := range roles {
		objects = append(objects, "Role."+r)
	}
	tmp, err := os.MkdirTemp("", "one-ext-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	if err := ext.DumpTarget(c.Context(), p.Runner, p.Conn, objects, tmp); err != nil {
		cleanup()
		return "", nil, err
	}
	return filepath.Join(tmp, "dump"), cleanup, nil
}

// targetName is the name of the configuration dumped in dir.
func targetName(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "Configuration.xml"))
	if err != nil {
		return "", err
	}
	s := string(data)
	i := strings.Index(s, "<Name>")
	j := strings.Index(s, "</Name>")
	if i < 0 || j < i {
		return "", fmt.Errorf("нет <Name> в %s", filepath.Join(dir, "Configuration.xml"))
	}
	return s[i+len("<Name>") : j], nil
}

func layout(b *ext.Built) string {
	switch {
	case b.Legacy:
		return "без общих модулей и ролей (при 8.3.8 и ниже их нельзя): код " +
			strings.Join(b.Inline, ", ") + " встроен в HTTP-сервис"
	case b.Admin:
		return "роль ПолныеПрава заимствована"
	}
	return "роли ПолныеПрава в конфигурации нет, не заимствована"
}

func access(b *ext.Built, open bool) string {
	var who []string
	if len(b.Users) > 0 {
		who = append(who, "пользователи "+strings.Join(b.Users, ", "))
	}
	if len(b.Roles) > 0 {
		who = append(who, "роли "+strings.Join(b.Roles, ", "))
	}
	switch {
	case len(who) > 0:
		return "только " + strings.Join(who, " и ")
	case b.Legacy && open:
		return "все пользователи базы (--open)"
	}
	return "по праву на HTTP-сервис"
}

// extName is the extension a command works on: --name, else the name in
// the XML source it loads.
func extName(name, src string) (string, error) {
	if name != "" {
		return name, nil
	}
	if strings.EqualFold(filepath.Ext(src), ".cfe") {
		return "", usageError{fmt.Errorf("для файла .cfe укажите --name: имя расширения в базе")}
	}
	return ext.Name(src)
}

func newExtLoadCmd(a *app) *cobra.Command {
	var base, name string
	var updateDB bool
	c := &cobra.Command{
		Use:   "load <каталог|файл.cfe>",
		Short: "Загрузка расширения в базу",
		Long: `Загружает расширение из XML-выгрузки (каталог) или из файла .cfe. Имя задает
--name, иначе оно берется из Configuration.xml выгрузки. --update-db сразу
обновляет базу данных отдельным запуском Конфигуратора (в одном он отказывает).
Рабочие базы не меняются.`,
		Example: `  one ext load C:\Temp\ext-shop -b shop-one --update-db
  one ext load Доработки.cfe --name Доработки -b C:\Temp\shop-one
  one ext load build\Доработки -n`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			src, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			if name, err = extName(name, src); err != nil {
				return err
			}
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			if err := p.Base.Writable(false); err != nil {
				return err
			}
			if err := ext.Load(c.Context(), p.Runner, p.Conn, src, name); err != nil {
				return err
			}
			if !updateDB {
				return nil
			}
			return ext.Apply(c.Context(), p.Runner, p.Conn, name)
		},
	}
	a.baseFlag(c, &base, here)
	c.Flags().StringVar(&name, "name", "", "имя расширения (по умолчанию из выгрузки)")
	c.Flags().BoolVar(&updateDB, "update-db", false, "сразу обновить базу данных")
	return c
}

func newExtApplyCmd(a *app) *cobra.Command {
	var base, name string
	c := &cobra.Command{
		Use:   "apply --name <имя>",
		Short: "Обновление базы данных для расширения",
		Long: `Выполняет /UpdateDBCfg -Extension: изменения загруженного расширения вступают в
силу. Рабочие базы не меняются.`,
		Example: `  one ext apply --name Доработки -b shop-one
  one ext apply --name Доработки -n`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			if err := p.Base.Writable(false); err != nil {
				return err
			}
			return ext.Apply(c.Context(), p.Runner, p.Conn, name)
		},
	}
	a.baseFlag(c, &base, here)
	c.Flags().StringVar(&name, "name", "", "имя расширения")
	required(c, "name")
	return c
}

func newExtExportCmd(a *app) *cobra.Command {
	var base, name string
	c := &cobra.Command{
		Use:   "export <каталог>",
		Short: "Выгрузка расширений базы в XML-файлы",
		Long: `Выгружает расширение --name в каталог (иерархический формат); без --name все
расширения базы, каждое в свой подкаталог.`,
		Example: `  one ext export C:\Temp\ext --name Доработки -b shop
  one ext export C:\Temp\exts -b shop-one`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			dir, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			if err := ext.Export(c.Context(), p.Runner, p.Conn, name, dir); err != nil {
				return err
			}
			return a.printPath(c, "dir", dir)
		},
	}
	a.baseFlag(c, &base, there)
	c.Flags().StringVar(&name, "name", "", "имя расширения (по умолчанию все)")
	return c
}

func newExtRmCmd(a *app) *cobra.Command {
	var base, name string
	var yes bool
	c := &cobra.Command{
		Use:   "rm --name <имя>",
		Short: "Удаление расширения из базы",
		Long: `Удаляет расширение --name из базы вместе с данными, которые оно хранило. Рабочие
базы не меняются. Без терминала нужен --yes.`,
		Example: `  one ext rm --name Доработки -b C:\Temp\shop-copy --yes
  one ext rm --name Доработки -n`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			if err := p.Base.Writable(false); err != nil {
				return err
			}
			if err := a.confirm(c, yes, "Удалить расширение %s из базы %s?", name, p.Base.Name); err != nil {
				return err
			}
			return ext.Remove(c.Context(), p.Runner, p.Conn, name)
		},
	}
	a.baseFlag(c, &base, here)
	c.Flags().StringVar(&name, "name", "", "имя расширения")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "удалить без вопроса")
	required(c, "name")
	return c
}
