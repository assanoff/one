// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

func newCfgMergeCmd(a *app) *cobra.Command {
	var base string
	var take []string
	var o project.TakeOptions
	c := &cobra.Command{
		Use:   "merge <источник> --take <объект>[,<объект>…]",
		Short: "Названные объекты из чужой конфигурации (.cf или базы) → X-one и файлы проекта",
		Long: `Берёт названные объекты целиком из другой конфигурации в основную конфигурацию
X-one. Источник – файл .cf или база, как в one cfg diff. Остальные объекты,
свойства конфигурации и права ролей не меняются. Имена – в любом языке:
Catalog.Товары или Справочник.Товары; список даёт one cfg diff --objects.

До объединения X-one должна совпадать с файлами проекта, а в файлах этих
объектов не должно быть незакоммиченных правок: иначе отказ (код 5), чтобы
ничего не затереть. Объединение собирается в служебной базе .one\merge и
сверяется: взятое равно источнику, остальное – прежней X-one. Только потом
готовый .cf загружается в X-one, а изменённые файлы – в проект: что взято,
покажут git status и git diff. При любой неудаче X-one и файлы остаются
прежними.

Взятое ссылается на объекты, которых в базе нет, – отказ с их списком: возьмите
их тоже или очистите ссылки (--clear-unresolved). Чего в источнике нет, не
удаляется. В прежние роли и подсистемы новые объекты не входят: права добавьте
сами. Модули не проверяются: one cfg check.

С -b – другая база, сама по себе: файлов у неё нет, меняется только она. Рабочие
базы (role: prod) не меняет. В базу через агента – one push --merge.

С -n объединение собирается и сверяется на самом деле, но ни в базу, ни в файлы
не попадает: видно, что изменится во взятых объектах.`,
		Example: `  one cfg diff shop-one vendor.cf --objects
  one cfg merge vendor.cf --take Catalog.Товары -n
  one cfg merge vendor.cf --take Catalog.Товары,Catalog.Поставщики
  one cfg merge shop-test --take Справочник.Товары --take Role.Кладовщик --update-db
  one cfg merge vendor.cf --take Document.Заказ -b C:\Temp\try`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			var err error
			if o.Objects, err = objectNames(c, take); err != nil {
				return err
			}
			return a.cfgMerge(c, operands[0], base, o)
		},
		ValidArgsFunction: operands(a.completeConfig),
	}
	f := c.Flags()
	f.StringSliceVar(&take, "take", nil, "какие объекты взять, через запятую или повторением: Catalog.Товары")
	a.baseFlagAs(c, &base, here, "база вместо X-one проекта, без файлов проекта")
	f.BoolVar(&o.Clear, "clear-unresolved", false, "очистить ссылки на объекты, которых в базе нет: "+
		"реквизит такого типа станет строкой, права на них и строки состава пропадут")
	f.BoolVar(&o.UpdateDB, "update-db", false, "сразу обновить конфигурацию базы данных")
	return c
}

// objectNames are the objects to take, each once, by the names one gives
// them: whole objects of the configuration, in either language.
func objectNames(c *cobra.Command, list []string) ([]string, error) {
	var names []string
	for _, n := range list {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		kind, name, _ := strings.Cut(n, ".")
		if kind == "" || name == "" {
			return nil, wrongCall(c, "--take %s: нужно полное имя объекта, например Catalog.Товары", n)
		}
		if strings.Contains(name, ".") {
			return nil, wrongCall(c, "--take %s: объект берётся целиком, например %s", n,
				platform.ObjectName(kind+"."+name[:strings.Index(name, ".")]))
		}
		if n = platform.ObjectName(n); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, wrongCall(c, "нужно указать, что взять: --take <объект>; какие объекты отличаются – "+
			"one cfg diff <база> <источник> --objects")
	}
	return names, nil
}

func (a *app) cfgMerge(c *cobra.Command, source, base string, o project.TakeOptions) error {
	from, err := a.resolve(source, config.KindDev)
	if err != nil {
		return err
	}
	// A plan is worth something only when it is built: the runs of the
	// Designer change nothing but scratch files.
	o.Plan, a.preview = a.preview, false
	p, err := a.mergeInto(c, base)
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
	o.Source = from.Name
	o.Fetch = func(ctx context.Context, dir string) (string, error) {
		return a.cfOf(ctx, c, from, filepath.Join(dir, "source.cf"), false)
	}
	done, err := p.Take(c.Context(), o)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(c, done)
	}
	if done.Report != "" {
		if _, err := fmt.Fprintln(c.OutOrStdout(), done.Report); err != nil {
			return err
		}
	}
	a.mergeWords(c, p, done)
	return nil
}

// mergeInto is where a merge goes: the project with its X-one or, by -b, a
// base on its own. The X-one of another project is refused: its files would
// be left behind.
func (a *app) mergeInto(c *cobra.Command, base string) (*project.Project, error) {
	cp, err := a.cfg.FindProject(".")
	if err != nil {
		return nil, err
	}
	if base == "" && cp == nil {
		return nil, a.notInProject("cfg merge", "назовите базу (-b <база>)")
	}
	var own, b *config.Base
	if cp != nil {
		if own, err = a.baseOf(cp, config.KindDev); err != nil && base == "" {
			return nil, err
		}
	}
	if b = own; base != "" {
		if b, err = a.resolve(base, config.KindDev); err != nil {
			return nil, err
		}
	}
	if b.Agent != nil {
		return nil, config.Refused("%s – база через агента %s, в неё объекты доставляет one push --merge: "+
			"из коммита проекта, с прежней конфигурацией в .cf", b.Name, b.Agent.Name)
	}
	if err := b.Writable(false); err != nil {
		return nil, err
	}
	if own != nil && sameBase(own, b) {
		if b.File != "" && !ib.IsBase(b.File) {
			return nil, a.cfg.NoBase(b)
		}
		return a.newProject(c, b, cp.Dir, filepath.Base(cp.Dir))
	}
	if other := a.projectOf(b); other != nil {
		return nil, config.Refused("%s – база проекта %s, вместе с ней меняются его файлы: one -C %s cfg merge …",
			b.Name, other.Name, other.Dir)
	}
	return a.baseProject(c, b)
}

// projectOf is the project whose X-one the base is, nil when there is none.
func (a *app) projectOf(b *config.Base) *config.Project {
	names := []string{b.Project}
	if name, ok := strings.CutSuffix(filepath.Base(b.File), "-one"); ok {
		names = append(names, name)
	}
	for name := range a.cfg.Projects {
		names = append(names, name)
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		p := a.cfg.Project(name)
		if p == nil {
			continue
		}
		if own, err := a.baseOf(p, config.KindDev); err == nil && sameBase(own, b) {
			return p
		}
	}
	return nil
}

// sameBase reports whether two descriptions are of one base.
func sameBase(a, b *config.Base) bool {
	if a.File != "" || b.File != "" {
		return strings.EqualFold(filepath.Clean(a.File), filepath.Clean(b.File))
	}
	return strings.EqualFold(a.Connection(), b.Connection())
}

// mergeWords says what came of a merge and what is left to do.
func (a *app) mergeWords(c *cobra.Command, p *project.Project, t *project.Taken) {
	if t.Same {
		say(a, c, "брать нечего: в %s уже те же %s, что в %s", t.Base, strings.Join(t.Objects, ", "), t.Source)
		return
	}
	if len(t.Cleared) > 0 {
		say(a, c, "Ссылки очищены, поэтому взятое отличается от источника:\n    %s",
			strings.Join(firstN(t.Cleared, 40), "\n    "))
	}
	// A role and a subsystem are where the others are named.
	named := slices.DeleteFunc(slices.Clone(t.New), func(o string) bool {
		return strings.HasPrefix(o, "Role.") || strings.HasPrefix(o, "Subsystem.")
	})
	if len(named) > 0 {
		say(a, c, "Новые объекты: %s. В прежние роли и подсистемы они не вошли – права и место в командном "+
			"интерфейсе добавьте сами", strings.Join(named, ", "))
		if len(t.Open) > 0 {
			say(a, c, "Права на новые объекты сами даёт роль: %s", strings.Join(t.Open, ", "))
		}
	}
	if t.Plan {
		say(a, c, "Это план: база %s и файлы не изменены, сборка сверена и загрузится", t.Base)
		return
	}
	say(a, c, "Взято в %s из %s: %s", t.Base, t.Source, strings.Join(t.Objects, ", "))
	next := "Дальше: one cfg check"
	if p.Root != "" {
		say(a, c, "Изменено файлов проекта: %d, что взято – git status и git diff", len(t.Files))
		next += ", коммит, one release"
		if !t.Updated {
			next += "; конфигурация базы данных не обновлялась: one deploy --update-db"
		}
	} else if !t.Updated {
		next += "; конфигурация базы данных не обновлялась: --update-db или F7 в Конфигураторе"
	}
	say(a, c, "%s", next)
}
