// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"fmt"
	"maps"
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

// diffOptions are the flags of the two comparisons the Designer makes.
type diffOptions struct {
	db, full, names, byName, detach bool
}

// The three comparisons of one diff, as the refusal of a flag names them.
const (
	diffProd    = "в сверке проекта с продом"
	diffTwo     = "с двумя конфигурациями"
	diffPending = "с --pending"
)

// diffTakes tells which of them take a flag.
var diffTakes = map[string][]string{
	"all": {diffProd}, "prod-dir": {diffProd}, "db": {diffTwo}, "by-name": {diffTwo},
	"full": {diffTwo, diffPending}, "objects": {diffTwo, diffPending}, "detach": {diffPending},
}

func newDiffCmd(a *app) *cobra.Command {
	var all, pending bool
	var o diffOptions
	c := &cobra.Command{
		Use:   "diff [<проект> | --all | <первая> <вторая> | --pending [база]]",
		Short: "Сверка проекта с продом или сравнение двух конфигураций",
		Long: `Сравнивает и печатает отчет, ни в проекте, ни в базах ничего не меняется. Код 0 и
при отличиях.

Проект с продом: без аргументов проект текущего каталога; проект можно назвать и
его рабочей базой, shop-prod. Конфигурацию прода дает сама рабочая база: если она
описана с agent:, ее агент выгружает конфигурацию базы данных, ту, по которой
работают пользователи (ключу хватает права read, сеансы не мешают). Не ответил
агент, это ошибка: файл вместо базы берется только с --prod-dir, он может быть
старым. Без agent: берется файл .cf: cf проекта в файле настроек, иначе X.cf в
prod-dir. Находится коммит, ближайший к проду, и отличия делятся на группы:

  на проде, нет в git        правка прода;
  удалено на проде           прошлая сверка файл там видела, git его не удалял:
                             тоже правка прода;
  старая версия              файл прода равен прежней версии из git: правка
                             проекта на проде пропала или еще не доставлена;
  конфликт                   файл изменен и в проекте, и на проде;
  правки уже в git           на проде другая версия файла, но все ее строки в git
                             есть: правки прода перенесли руками;
  у нас, еще нет на проде    коммиты после выпущенного и то из них, что
                             one push --merge не доставлял;
  запись XML                 отступы, пустые теги и порядок там, где платформа
                             ставит его сама: это не правка.

Патч правок прода: .one\prod\prod.diff, в проект их переносит one pull. Через
агента в отчете есть и правки, которые на проде ждут F7: в сверку они не входят.
С -n через агента печатается план без отчета.

Две конфигурации: чем вторая отличается от первой, отчет Конфигуратора. Каждая
задается файлом .cf или базой: имя, каталог, строка соединения. От базы берется
основная конфигурация, с --db конфигурация базы данных; у базы через агента .cf
выгружает агент. *** объект изменен, --> есть только в первой, <-- только во
второй. С --objects одни имена объектов: их берет one cfg merge --take. Объекты
сопоставляются по внутренним идентификаторам, как при F7; конфигурациям разного
происхождения нужен --by-name.

--pending: правки одной базы, которые ждут F7, то есть конфигурация базы данных
против основной. Без имени база проекта X-one. Их примет F7 в Конфигураторе и
уберет one cfg rollback. У базы через агента сравнивает агент (хватает права
read); с -d в фоне, отчет потом печатает one job wait.`,
		Example: `  one diff                                 текущий проект и прод
  one diff --all --json                    все проекты, отчет в JSON
  one diff --prod-dir C:\1C\prod           по файлу C:\1C\prod\shop.cf, не через агента
  one diff --pending shop-prod --full      что изменит F7 на рабочей базе
  one diff shop-old.cf shop-new.cf         два файла
  one diff shop-one shop.cf --objects      имена для one cfg merge --take
  one diff shop-prod shop-test --db        две конфигурации базы данных
  one diff shop-one vendor.cf --by-name    другого происхождения`,
		RunE: func(c *cobra.Command, names []string) error {
			switch {
			case pending:
				return a.diffPending(c, strings.Join(names, ""), o)
			case len(names) == 2:
				return a.diffTwo(c, names, o)
			case len(names) == 1 && a.projectNamed(names[0]) == nil && a.isBase(names[0]):
				return wrongCall(c, "%[1]s не проект, а база или файл .cf; сравнить: one diff %[1]s <вторая>; "+
					"правки базы, которые ждут F7: one diff --pending %[1]s", names[0])
			}
			return a.withProd(c, names, all, false)
		},
	}
	c.Annotations = map[string]string{byWord: ""} // of --pending
	c.Args = func(c *cobra.Command, names []string) error {
		most, mode := 2, diffProd
		switch {
		case pending:
			most, mode = 1, diffPending
		case len(names) > 1:
			mode = diffTwo
		}
		if err := cmp.Or(allOrNamed(&all)(c, names), args(0, most)(c, names)); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(diffTakes)) {
			if takes := diffTakes[name]; c.Flags().Changed(name) && !slices.Contains(takes, mode) {
				return wrongCall(c, "--%s работает только %s", name, strings.Join(takes, " или "))
			}
		}
		return nil
	}
	c.ValidArgsFunction = func(c *cobra.Command, names []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		switch {
		case all:
			return nil, cobra.ShellCompDirectiveNoFileComp
		case pending:
			return operands(a.completeBase(anyConfig))(c, names, typed)
		}
		return operands(a.completeDiff, a.completeConfig)(c, names, typed)
	}
	f := c.Flags()
	f.BoolVar(&all, "all", false, "все проекты с их продом")
	f.BoolVar(&pending, "pending", false, "правки одной базы, которые ждут F7: конфигурация базы данных против основной")
	f.BoolVar(&o.db, "db", false, "для двух: от баз конфигурация базы данных, а не основная")
	f.BoolVar(&o.full, "full", false, "для двух и --pending: и значения свойств, и тексты модулей")
	f.BoolVar(&o.names, "objects", false, "для двух и --pending: только имена отличающихся объектов, по одному в строке")
	f.BoolVar(&o.byName, "by-name", false, "для двух: сопоставлять и по именам, конфигурации разного происхождения")
	prodDirFlag(c)
	detachFlag(c, &o.detach)
	exclusive(c, "full", "objects")
	exclusive(c, "objects", "detach")
	return c
}

// completeDiff offers what one diff takes first: a project, or a configuration.
func (a *app) completeDiff(c *cobra.Command, names []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
	configs, files := a.completeConfig(c, names, typed)
	projects, _ := a.complete(a.projectNames)(c, names, typed)
	return append(projects, slices.DeleteFunc(configs, func(w cobra.Completion) bool {
		name, _, _ := strings.Cut(w, "\t")
		return slices.Contains(projects, name) // its copy with data
	})...), files
}

// isBase reports whether a name that is no project is a base or a .cf.
func (a *app) isBase(name string) bool {
	b, err := a.resolve(name, config.KindDev)
	return err == nil && (b.CF != "" || b.File == "" || ib.IsBase(b.File))
}

// diffPending compares the two configurations of one base, the one its database
// works by with the main one: what F7 will change. "" is the project's.
func (a *app) diffPending(c *cobra.Command, name string, o diffOptions) error {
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
		return wrongCall(c, "%s: это файл .cf, в нем ничего не ждет F7; сравнить его: one diff %[1]s <вторая>", name)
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
