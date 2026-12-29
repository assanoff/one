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

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// cfgDiff is how two configurations differ, for --json.
type cfgDiff struct {
	First   string   `json:"first"` // as named in the call
	Second  string   `json:"second"`
	Same    bool     `json:"same"`
	Objects []string `json:"objects"` // Catalog.Товары
	Report  string   `json:"report"`  // the Designer's; "" when the same
}

func newCfgDiffCmd(a *app) *cobra.Command {
	var db, full, names, byName bool
	c := &cobra.Command{
		Use:   "diff <первая> <вторая>",
		Short: "Чем вторая конфигурация отличается от первой: файлы .cf и базы",
		Long: `Отчёт Конфигуратора о сравнении двух разных конфигураций. Каждая – файл .cf
или база: имя, каталог, строка соединения, как в -b. От базы берётся основная
конфигурация, с --db – конфигурация базы данных; у базы, описанной ключом cf:, –
её файл; у базы через агента .cf выгружает агент (хватает права read).

В отчёте *** – объект изменён, --> – есть только в первой, <-- – только во
второй. С --full – и значения свойств, и тексты модулей. С --objects – одни
имена отличающихся объектов: их берёт one cfg merge --take.

Объекты сопоставляются по внутренним идентификаторам: переименованный – изменён,
удалённый и созданный заново под тем же именем – другой объект. У конфигураций
разного происхождения идентификаторы разные у всего, и отчёт показал бы каждый
объект дважды; им нужен --by-name: без пары по идентификатору – по имени.

Базы не меняются, их сеансы не мешают: сравниваются выгруженные .cf в служебной
базе, которая потом удаляется. Изредка платформа теряет часть отличий или все,
поэтому one сравнивает дважды и верит отчёту, который повторился.

Код 0 и при отличиях, в --json есть признак same. Конфигурации одной базы между
собой – что изменит F7 – сравнивает one cfg compare.`,
		Example: `  one cfg diff shop-old.cf shop-new.cf
  one cfg diff shop-one shop.cf --objects      что взять one cfg merge
  one cfg diff shop-prod shop-test --db --full
  one cfg diff shop-one vendor.cf --by-name    другого происхождения`,
		Args: args(2, 2),
		RunE: func(c *cobra.Command, sides []string) error {
			return a.cfgDiff(c, sides, db, full, names, byName)
		},
		ValidArgsFunction: operands(a.completeConfig, a.completeConfig),
	}
	f := c.Flags()
	f.BoolVar(&db, "db", false, "от баз – конфигурация базы данных, а не основная")
	f.BoolVar(&full, "full", false, "и значения свойств, и тексты модулей")
	f.BoolVar(&names, "objects", false, "только имена отличающихся объектов, по одному в строке")
	f.BoolVar(&byName, "by-name", false, "сопоставлять и по именам: конфигурации разного происхождения")
	exclusive(c, "full", "objects")
	return c
}

func (a *app) cfgDiff(c *cobra.Command, sides []string, db, full, names, byName bool) error {
	bases := make([]*config.Base, len(sides))
	for i, name := range sides {
		b, err := a.resolve(name, config.KindDev)
		if err != nil {
			return err
		}
		bases[i] = b
	}
	if db && bases[0].CF != "" && bases[1].CF != "" {
		return wrongCall(c, "--db – для баз, а %s и %s – файлы .cf", sides[0], sides[1])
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
	ctx := c.Context()
	files := make([]string, len(bases))
	for i, b := range bases {
		if files[i], err = a.cfOf(ctx, c, b, filepath.Join(dir, []string{"first.cf", "second.cf"}[i]), db); err != nil {
			return err
		}
	}
	r := a.newRunner(c, p.Designer(), "")
	base := filepath.Join(dir, "base")
	if _, err := r.CreateInfobase(ctx, base, ""); err != nil {
		return fmt.Errorf("служебная база не создана: %w", err)
	}
	mapping := platform.ByIDs
	if byName {
		mapping = platform.ByNames
	}
	res, err := r.CompareBy(ctx, platform.Conn{File: base}, "diff", files[0], files[1], mapping, full)
	if err != nil || a.preview {
		return err
	}
	d := cfgDiff{First: bases[0].Name, Second: bases[1].Name, Same: res.Same, Report: res.Report}
	twice := 0
	for _, o := range res.Objects() {
		if o = platform.ObjectName(o); slices.Contains(d.Objects, o) {
			twice++
			continue
		}
		d.Objects = append(d.Objects, o)
	}
	if !a.json {
		a.diffWords(c, &d, twice)
	}
	switch {
	case a.json:
		return printJSON(c, d)
	case names:
		for _, o := range d.Objects {
			if _, err := fmt.Fprintln(c.OutOrStdout(), o); err != nil {
				return err
			}
		}
		return nil
	case d.Same:
		return nil
	}
	_, err = fmt.Fprintln(c.OutOrStdout(), d.Report)
	return err
}

// diffWords says on standard error what the report does not: twice is how
// many objects are there as two, one of each side.
func (a *app) diffWords(c *cobra.Command, d *cfgDiff, twice int) {
	switch {
	case d.Same:
		say(a, c, "отличий нет: %s → %s", d.First, d.Second)
		return
	case len(d.Objects) == 0:
		say(a, c, "%s → %s: объекты одинаковы, отличаются свойства самой конфигурации или порядок", d.First, d.Second)
	default:
		say(a, c, "%s → %s: отличается объектов – %d", d.First, d.Second, len(d.Objects))
	}
	if twice > 0 {
		say(a, c, "Под одним именем в них разные объекты (%d): конфигурации разного происхождения или объект создан заново. "+
			"Сопоставить по именам: --by-name", twice)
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
