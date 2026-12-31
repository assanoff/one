// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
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
		Long:  `Расширения базы, без -b это X-one проекта. Рабочие базы эти команды не меняют.`,
	}
	c.AddCommand(newExtLsCmd(a), newExtBuildCmd(a), newExtLoadCmd(a), newExtExportCmd(a), newExtRmCmd(a))
	return c
}

func newExtLsCmd(a *app) *cobra.Command {
	var base string
	c := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "Список расширений базы",
		Long:    `Печатает расширения базы: имя, версия, назначение, активно ли, безопасный режим.`,
		Example: `  one ext ls
  one ext ls -b shop --json`,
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
	a.baseFlag(c, &base, readHere, notProjects)
	return c
}

func newExtBuildCmd(a *app) *cobra.Command {
	var o ext.BuildOptions
	var forWhat string
	c := &cobra.Command{
		Use:   "build <src> --for <каталог|база> [-o <каталог>]",
		Short: "Сборка расширения под конфигурацию",
		Long: `Собирает расширение под конфигурацию --for: берет из нее режимы запуска и совместимости и UUID
заимствованных объектов. Без -o пишет в <src>\..\build\<имя конфигурации>.

При режиме совместимости 8.3.8 и ниже ролей в расширении нет, и его HTTP-сервис открыт всем: тогда
скажите, кому можно, --users, --roles или --open.`,
		Example: `  one ext build C:\1C\ext\src --for C:\1C\projects\shop
  one ext build C:\1C\ext\src --for shop-one --users api -o C:\Temp\ext-shop`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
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
			if _, err := fmt.Fprintln(c.OutOrStdout(), built.Out); err != nil {
				return err
			}
			if !isDump(forWhat) { // built for a base
				say(a, c, "дальше: %s", callLine([]string{"ext", "load", built.Out, "-b", forWhat}))
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&forWhat, "for", "", "каталог|база: конфигурация, под которую собирать")
	required(c, "for")
	_ = c.RegisterFlagCompletionFunc("for", a.completeBase(there))
	outputFlag(c, &o.Out, "каталог: готового расширения, заменяется")
	f.StringSliceVar(&o.Users, "users", nil, "имена: пользователи, которым можно в HTTP-сервис, через запятую")
	f.StringSliceVar(&o.Roles, "roles", nil, "имена: роли, которым можно в HTTP-сервис, через запятую")
	f.BoolVar(&o.Open, "open", false, "в HTTP-сервис можно всем пользователям базы")
	return c
}

// isDump reports whether dir holds the XML dump of a configuration.
func isDump(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "Configuration.xml"))
	return err == nil
}

// extTarget is the dump of the configuration an extension is built for: a
// folder that holds one, or a base, of which the Designer dumps the
// configuration's properties and the objects the extension borrows into a
// temporary folder that cleanup removes.
func (a *app) extTarget(c *cobra.Command, src, forWhat string, roles []string) (dir string, cleanup func(), err error) {
	if isDump(forWhat) {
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
		Use:   "load <каталог|файл.cfe> [--name <имя>]",
		Short: "Загрузка расширения в базу",
		Long:  `Загружает расширение из XML-выгрузки или файла .cfe. Без --update-db оно загружено, но не действует.`,
		Example: `  one ext load C:\Temp\ext-shop --update-db
  one ext load Доработки.cfe --name Доработки -b shop`,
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
			if updateDB {
				if err := ext.Apply(c.Context(), p.Runner, p.Conn, name); err != nil {
					return err
				}
			}
			p.Done("Расширение %s загружено в %s", name, p.Base.Name)
			if !updateDB {
				again := []string{"ext", "load", src}
				if c.Flags().Changed("name") {
					again = append(again, "--name", name)
				}
				if base != "" {
					again = append(again, "-b", base)
				}
				p.Done("дальше: %s", callLine(append(again, "--update-db")))
			}
			return nil
		},
	}
	a.baseFlag(c, &base, here, notProjects)
	c.Flags().StringVar(&name, "name", "", "имя: расширения, для .cfe обязательно")
	c.Flags().BoolVar(&updateDB, "update-db", false, "сразу обновить базу данных")
	return c
}

func newExtExportCmd(a *app) *cobra.Command {
	var base, out string
	c := &cobra.Command{
		Use:   "export [имя] [-o <каталог>]",
		Short: "Выгрузка расширений базы в XML-файлы",
		Long: `Выгружает расширение в XML-файлы, без имени все расширения базы, каждое в свой подкаталог. Каталог
по умолчанию должен быть пуст; в каталоге из -o прежние файлы заменяются.`,
		Example: `  one ext export Доработки -o C:\Temp\ext
  one ext export -b shop      все расширения базы`,
		Args:              args(0, 1),
		ValidArgsFunction: cobra.NoFileCompletions, // only the base itself knows the names
		RunE: func(c *cobra.Command, operands []string) error {
			p, err := a.project(c, base, false)
			if err != nil {
				return err
			}
			name := strings.Join(operands, "")
			dir, err := filepath.Abs(cmp.Or(out, name, p.Base.Name+"-ext"))
			if err != nil {
				return err
			}
			if entries, err := os.ReadDir(dir); out == "" && err == nil && len(entries) > 0 {
				return config.Refused("каталог %s не пуст: писать поверх или в другое место, скажите флагом -o", dir)
			}
			if err := ext.Export(c.Context(), p.Runner, p.Conn, name, dir); err != nil {
				return err
			}
			return a.printPath(c, "dir", dir, "Выгружено из "+p.Base.Name)
		},
	}
	a.baseFlag(c, &base, there, notProjects)
	outputFlag(c, &out, "каталог: по умолчанию <имя> или <база>-ext в текущем")
	return c
}

func newExtRmCmd(a *app) *cobra.Command {
	var base string
	var yes bool
	c := &cobra.Command{
		Use:   "rm <имя>",
		Short: "Удаление расширения из базы",
		Long:  `Удаляет расширение из базы вместе с данными, которые оно хранило. Без терминала нужен --yes.`,
		Example: `  one ext rm Доработки
  one ext rm Доработки -b shop --yes`,
		Args:              args(1, 1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(c *cobra.Command, operands []string) error {
			name := operands[0]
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
			if err := ext.Remove(c.Context(), p.Runner, p.Conn, name); err != nil {
				return err
			}
			p.Done("Расширение %s удалено из %s", name, p.Base.Name)
			return nil
		},
	}
	a.baseFlag(c, &base, here, notProjects)
	c.Flags().BoolVarP(&yes, "yes", "y", false, "удалить без вопроса")
	return c
}
