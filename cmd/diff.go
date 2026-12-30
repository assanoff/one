// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// cfgDiff is how two configurations differ, for --json.
type cfgDiff struct {
	First   string   `json:"first"` // as named in the call; of one base db and main
	Second  string   `json:"second"`
	Same    bool     `json:"same"`
	Objects []string `json:"objects"` // Catalog.Товары
	Report  string   `json:"report"`  // the Designer's; "" when the same
}

// diffOptions are the flags of one cfg diff.
type diffOptions struct {
	db, full, names, byName, detach bool
}

func newCfgDiffCmd(a *app) *cobra.Command {
	var base string
	var o diffOptions
	c := &cobra.Command{
		Use:   "diff [<база> | <первая> <вторая>]",
		Short: "Непринятые правки базы или отличия двух конфигураций",
		Long: `Отчет Конфигуратора о сравнении конфигураций (/CompareCfg). Ничего не меняет,
сеансы баз не мешают.

Одна база, аргументом или -b, без имени база проекта X-one: конфигурация базы
данных против основной. Это непринятые правки: их примет F7 в Конфигураторе и
уберет one cfg rollback. У базы через агента сравнивает агент (операция
cfg.compare, хватает права read).

Две конфигурации: чем вторая отличается от первой. Каждая задается файлом .cf
или базой: имя, каталог, строка соединения, как в -b. От базы берется основная
конфигурация, с --db конфигурация базы данных; у базы, описанной ключом cf:,
ее файл; у базы через агента .cf выгружает агент (хватает права read).
Сравниваются выгруженные .cf в служебной базе, которая потом удаляется.

В отчете *** объект изменен, --> есть только в первой, <-- только во второй.
С --full и значения свойств, и тексты модулей. С --objects одни имена
отличающихся объектов: их берет one cfg merge --take.

Объекты сопоставляются по внутренним идентификаторам, как при F7: переименованный
изменен, удаленный и созданный заново под тем же именем считается другим
объектом, данные прежнего F7 удалит. У конфигураций разного происхождения
идентификаторы разные у всего, и отчет показал бы каждый объект дважды; им нужен
--by-name: без пары по идентификатору объект сопоставляется по имени.

Изредка платформа теряет часть отличий или все, поэтому one сравнивает дважды и
верит отчету, который повторился.

Код 0 и при отличиях, в --json есть признак same.

С -d сравнивает агент, а one сразу выходит, напечатав номер операции; отчет потом
печатает one job wait. Так сравнивается только одна база через агента: две
конфигурации сравнивает one на этой машине.`,
		Example: `  one cfg diff                                 непринятые правки X-one
  one cfg diff shop-prod --full                что изменит F7 на рабочей базе
  one cfg diff shop-old.cf shop-new.cf         два файла
  one cfg diff shop-one shop.cf --objects      имена для one cfg merge --take
  one cfg diff shop-prod shop-test --db        две конфигурации базы данных
  one cfg diff shop-one vendor.cf --by-name    другого происхождения`,
		Args: args(0, 2),
		RunE: func(c *cobra.Command, names []string) error {
			switch {
			case base != "" && len(names) == 2:
				return wrongCall(c, "-b %s лишний: обе конфигурации уже названы, %s и %s", base, names[0], names[1])
			case base != "" && len(names) == 1 && !strings.EqualFold(base, names[0]):
				return wrongCall(c, "база названа дважды: %s и -b %s; сравнить их между собой: one cfg diff %[2]s %[1]s",
					names[0], base)
			case len(names) == 2 && o.detach:
				return wrongCall(c, "-d работает для одной базы через агента: две конфигурации one сравнивает на этой машине")
			case len(names) == 2:
				return a.diffTwo(c, names, o)
			case len(names) == 1:
				base = names[0]
			}
			return a.diffOne(c, base, o)
		},
		ValidArgsFunction: operands(a.completeConfig, a.completeConfig),
	}
	a.baseFlagAs(c, &base, anyConfig, "одна база, то же, что аргумент")
	f := c.Flags()
	f.BoolVar(&o.db, "db", false, "для двух: от баз конфигурация базы данных, а не основная")
	f.BoolVar(&o.full, "full", false, "и значения свойств, и тексты модулей")
	f.BoolVar(&o.names, "objects", false, "только имена отличающихся объектов, по одному в строке")
	f.BoolVar(&o.byName, "by-name", false, "для двух: сопоставлять и по именам, конфигурации разного происхождения")
	detachFlag(c, &o.detach)
	exclusive(c, "full", "objects")
	exclusive(c, "objects", "detach")
	return c
}

// diffOne compares the two configurations of one base, the one its database
// works by with the main one: what F7 will change. "" is the project's.
func (a *app) diffOne(c *cobra.Command, name string, o diffOptions) error {
	switch {
	case o.db:
		return wrongCall(c, "--db нужен только для двух конфигураций; у одной базы конфигурация базы данных "+
			"и так сравнивается с основной")
	case o.byName:
		return wrongCall(c, "--by-name нужен только для двух конфигураций; у одной базы объекты сопоставляются "+
			"по идентификаторам, как при F7")
	}
	b, err := a.resolve(name, config.KindDev)
	named := name != "" && err == nil // else a.project has the error or the base
	if o.detach && (err != nil || b.CF == "") {
		if _, err := a.detachedBase(c, name); err != nil {
			return err
		}
	}
	var res *platform.Comparison
	switch {
	case named && b.CF != "":
		return wrongCall(c, "%s: это файл .cf, нужна и вторая конфигурация, например one cfg diff shop-one vendor.cf", name)
	case named && b.Agent != nil:
		res, err = a.agentCompare(c, b, o.full, o.detach)
	default:
		var p *project.Project
		if p, err = a.project(c, name, false); err != nil {
			return err
		}
		res, err = p.Runner.Compare(c.Context(), p.Conn, "diff", platform.DBCfg, platform.MainCfg, o.full)
	}
	if err != nil || a.preview || o.detach {
		return err
	}
	return a.printDiff(c, cfgDiff{First: res.First, Second: res.Second}, res, o, true)
}

// diffTwo compares two configurations, each a base or a .cf.
func (a *app) diffTwo(c *cobra.Command, sides []string, o diffOptions) error {
	ctx := c.Context()
	bases, files := make([]*config.Base, len(sides)), make([]string, len(sides))
	for i, name := range sides {
		b, err := a.resolve(name, config.KindDev)
		if err != nil {
			return err
		}
		if bases[i] = b; b.CF == "" {
			continue
		}
		if files[i], err = a.cfOf(ctx, c, b, "", o.db); err != nil {
			return err // a missing file, before a base is dumped
		}
	}
	if o.db && bases[0].CF != "" && bases[1].CF != "" {
		return wrongCall(c, "--db работает для баз, а %s и %s это файлы .cf", sides[0], sides[1])
	}
	p, err := a.designer(nil)
	if err != nil {
		return err
	}
	dir := filepath.Join(os.TempDir(), "one-diff")
	if !a.preview {
		if dir, err = os.MkdirTemp("", "one-diff-"); err != nil {
			return err
		}
		defer os.RemoveAll(dir) //nolint:errcheck // a temporary folder
	}
	for i, b := range bases {
		if b.CF != "" {
			continue
		}
		if files[i], err = a.cfOf(ctx, c, b, filepath.Join(dir, []string{"first.cf", "second.cf"}[i]), o.db); err != nil {
			return err
		}
	}
	r := a.newRunner(c, p.Designer(), "")
	base := filepath.Join(dir, "base")
	if _, err := r.CreateInfobase(ctx, base, ""); err != nil {
		return fmt.Errorf("служебная база не создана: %w", err)
	}
	mapping := platform.ByIDs
	if o.byName {
		mapping = platform.ByNames
	}
	res, err := r.CompareBy(ctx, platform.Conn{File: base}, "diff", files[0], files[1], mapping, o.full)
	if err != nil || a.preview {
		return err
	}
	return a.printDiff(c, cfgDiff{First: bases[0].Name, Second: bases[1].Name}, res, o, false)
}

// printDiff prints what a comparison found: the report, the names alone or
// all of it in JSON. own says the two are of one base.
func (a *app) printDiff(c *cobra.Command, d cfgDiff, res *platform.Comparison, o diffOptions, own bool) error {
	d.Same, d.Report = res.Same, res.Report
	twice := 0
	for _, name := range res.Objects() {
		if name = platform.ObjectName(name); slices.Contains(d.Objects, name) {
			twice++
			continue
		}
		d.Objects = append(d.Objects, name)
	}
	if a.json {
		return printJSON(c, d)
	}
	a.diffWords(c, d, twice, own)
	switch {
	case o.names:
		for _, name := range d.Objects {
			if _, err := fmt.Fprintln(c.OutOrStdout(), name); err != nil {
				return err
			}
		}
		return nil
	case d.Same:
		return nil
	}
	_, err := fmt.Fprintln(c.OutOrStdout(), d.Report)
	return err
}

// diffWords says on standard error what the report does not: twice is how
// many objects are there as two, one of each side.
func (a *app) diffWords(c *cobra.Command, d cfgDiff, twice int, own bool) {
	first, second := d.First, d.Second
	anew := "конфигурации разного происхождения или объект создан заново. Сопоставить по именам: --by-name"
	if own {
		first, second = "конфигурация базы данных", "основная конфигурация"
		anew = "объект удален и создан заново, данные прежнего F7 удалит"
	}
	switch {
	case d.Same:
		say(a, c, "отличий нет: %s и %s", first, second)
		return
	case len(d.Objects) == 0:
		say(a, c, "%s и %s: объекты одинаковы, отличаются свойства самой конфигурации или порядок", first, second)
	default:
		say(a, c, "первая: %s; вторая: %s; отличается объектов: %d", first, second, len(d.Objects))
	}
	if twice > 0 {
		say(a, c, "Под одним именем в них разные объекты (%d): %s", twice, anew)
	}
}

// cfOf is the .cf of a side of a comparison or of a merge: the file itself,
// or the configuration of the base dumped into file. The base does not
// change, and nobody working in it is in the way.
func (a *app) cfOf(ctx context.Context, c *cobra.Command, b *config.Base, file string, db bool) (string, error) {
	switch {
	case b.CF != "":
		cf, err := filepath.Abs(b.CF)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(cf); err != nil {
			return "", config.NotFound("нет файла %s", cf)
		}
		return cf, nil
	case b.Agent != nil:
		return file, a.agentDump(c, b, file, db)
	}
	p, err := a.baseProject(c, b)
	if err != nil {
		return "", err
	}
	if err := p.DumpCfg(ctx, file, db); err != nil {
		return "", fmt.Errorf("%s: %w", b.Name, err)
	}
	return file, nil
}

// baseProject is the base on its own, without the files of a project.
func (a *app) baseProject(c *cobra.Command, b *config.Base) (*project.Project, error) {
	if b.File != "" && !a.preview && !ib.IsBase(b.File) {
		return nil, a.cfg.NoBase(b)
	}
	return a.newProject(c, b, "", b.Name)
}
