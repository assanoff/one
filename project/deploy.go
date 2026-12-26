// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/one/config"
)

// Plan is what a deploy loads.
type Plan struct {
	Full    string   `json:"full,omitempty"` // why everything is loaded
	Objects []string `json:"objects"`        // metadata objects of a partial load
	Files   []string `json:"files"`          // their files

	fact bool // made by what the base holds, not by the times of the files
}

// Empty reports that there is nothing to load.
func (pl *Plan) Empty() bool { return pl.Full == "" && len(pl.Objects) == 0 }

// Plan finds what changed since the last load or dump. A partial load works
// per metadata object: its description and all of its files go together.
// Everything is loaded when asked (full), on the first load into this base,
// when files were deleted, or when Configuration.xml changed.
func (p *Project) Plan(full bool) (*Plan, error) {
	if full {
		return &Plan{Full: "задан --full"}, nil
	}
	at, ok := p.state().valid(p.Target())
	if !ok {
		return &Plan{Full: "эта база ещё не загружалась из этого проекта"}, nil
	}
	files, err := configFiles(p.Root)
	if err != nil {
		return nil, err
	}
	saved, err := p.state().saved()
	if err != nil {
		return nil, err
	}
	if f := firstMissing(saved, files); f != "" {
		return &Plan{Full: fmt.Sprintf("удалены файлы, например %s", f)}, nil
	}
	var changed []string
	for _, f := range files {
		st, err := os.Stat(filepath.Join(p.Root, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		if st.ModTime().After(at) {
			changed = append(changed, f)
		}
	}
	return p.planOf(changed, files), nil
}

// planFiles is the load of the files given, as Plan makes it for the files
// changed: a partial one of their objects, or a full one when a file is the
// configuration's own or is gone from the tree.
func (p *Project) planFiles(changed []string) (*Plan, error) {
	files, err := configFiles(p.Root)
	if err != nil {
		return nil, err
	}
	if f := firstMissing(changed, files); f != "" {
		return &Plan{Full: "нет в рабочем дереве " + f}, nil
	}
	return p.planOf(changed, files), nil
}

// firstMissing is the first of list that files, sorted, lack; "" if none.
func firstMissing(list, files []string) string {
	for _, f := range list {
		if _, found := slices.BinarySearch(files, f); !found {
			return f
		}
	}
	return ""
}

// planOf is the load of the changed files among files. A module or a
// property of the configuration itself, a file of Ext/, is an object here:
// the platform loads it alone, without Configuration.xml.
func (p *Project) planOf(changed, files []string) *Plan {
	pl := &Plan{}
	for _, f := range changed {
		if !strings.Contains(f, "/") {
			pl.Full = "изменён " + f
			return pl
		}
	}
	for _, f := range changed {
		kind, rest, _ := strings.Cut(f, "/")
		obj, _, _ := strings.Cut(rest, "/")
		key := kind + "/" + strings.TrimSuffix(obj, ".xml")
		if !slices.Contains(pl.Objects, key) {
			pl.Objects = append(pl.Objects, key)
		}
	}
	for _, key := range pl.Objects {
		if _, found := slices.BinarySearch(files, key+".xml"); found {
			pl.Files = append(pl.Files, key+".xml")
		}
		for _, f := range files {
			if f == key || strings.HasPrefix(f, key+"/") {
				pl.Files = append(pl.Files, f)
			}
		}
	}
	return pl
}

// DeployOptions are the switches of Deploy.
type DeployOptions struct {
	Full     bool // load everything
	UpdateDB bool // update the database configuration after the load
	NoCheck  bool // skip the module check
	Extended bool // extended module check

	// Overwrite loads the files over edits made in the base itself, which
	// Deploy refuses otherwise.
	Overwrite bool
}

// Deploy loads into the main configuration of the base what it differs in
// from the working tree (planByFact), checks the modules and, if asked,
// updates the database configuration. A preview, which runs nothing, plans
// by the times of the files since the last load (Plan).
func (p *Project) Deploy(ctx context.Context, o DeployOptions) (*Plan, error) {
	if err := p.Check(); err != nil {
		return nil, err
	}
	if err := p.Base.Writable(false); err != nil {
		return nil, err
	}
	var pl *Plan
	var err error
	if o.Full || p.Preview {
		pl, err = p.Plan(o.Full)
	} else {
		pl, err = p.planByFact(ctx, o.Overwrite)
	}
	if err != nil {
		return nil, err
	}
	if !o.Full && p.Preview {
		p.Say("План по времени файлов: на деле one сначала выгрузит изменённые объекты базы и сверит их с рабочим деревом")
	}
	return pl, p.deploy(ctx, pl, o)
}

// deploy loads the plan, checks the modules and updates the database
// configuration as o asks.
func (p *Project) deploy(ctx context.Context, pl *Plan, o DeployOptions) error {
	if pl.Empty() {
		if pl.fact {
			p.Say("Загружать нечего: %s = рабочее дерево", p.Base.Name)
		} else {
			p.Say("Изменений после прошлой загрузки нет")
		}
		if o.UpdateDB {
			return p.UpdateDB(ctx)
		}
		return nil
	}
	load := []string{"/LoadConfigFromFiles", winPath(p.Root), "-Format", "Hierarchical"}
	if pl.Full != "" {
		p.Say("Полная загрузка: %s", pl.Full)
	} else {
		p.Say("Частичная загрузка: объектов %d, файлов %d", len(pl.Objects), len(pl.Files))
		for _, o := range pl.Objects {
			p.Line("%s", o)
		}
		list := p.oneDir("state", "load-list.txt")
		lines := make([]string, len(pl.Files))
		for i, f := range pl.Files {
			lines[i] = filepath.Join(winPath(p.Root), filepath.FromSlash(f))
		}
		if !p.Preview {
			if err := writeList(list, lines); err != nil {
				return err
			}
		}
		load = append(load, "-listFile", list, "-partial")
	}
	if err := p.load(ctx, load); err != nil {
		return err
	}
	p.Done("Загружено в основную конфигурацию базы %s", p.Base.Name)
	if !o.NoCheck {
		if err := p.CheckModules(ctx, CheckOptions{Extended: o.Extended}); err != nil {
			return err
		}
	}
	if o.UpdateDB {
		return p.UpdateDB(ctx)
	}
	p.Say("База данных не обновлялась: one deploy --update-db или F7 в Конфигураторе")
	return nil
}

// UpdateDB updates the database configuration: /UpdateDBCfg.
func (p *Project) UpdateDB(ctx context.Context) error {
	if _, err := p.Runner.Designer(ctx, p.Conn, "update-db", "/UpdateDBCfg"); err != nil {
		return fmt.Errorf("конфигурация базы данных не обновлена: %w", err)
	}
	p.Done("Конфигурация базы данных обновлена")
	return nil
}

// Done reports a result; in preview mode nothing was done, nothing is said.
func (p *Project) Done(format string, args ...any) {
	if !p.Preview {
		p.Say(format, args...)
	}
}

// load runs /LoadConfigFromFiles with the versions of the base in the
// tree's ConfigDumpInfo.xml and saves the state; the versions the load
// gives the base go to .one\state, the tree keeps its file (dumpinfo.go).
func (p *Project) load(ctx context.Context, args []string) error {
	var own ownDumpInfo
	if !p.Preview {
		var err error
		if own, err = p.swapDumpInfo(); err != nil {
			return err
		}
	}
	_, err := p.Runner.Designer(ctx, p.Conn, "load", append(args, "-updateConfigDumpInfo")...)
	if err != nil {
		err = fmt.Errorf("загрузка не выполнена: %w. Конфигуратор базы должен быть закрыт; "+
			"если дело в частичной загрузке – повторите с --full", err)
	} else {
		err = p.SaveState()
	}
	switch {
	case p.Preview:
		return err
	case err != nil:
		return errors.Join(err, p.putBackDumpInfo(own))
	}
	return p.asideDumpInfo(own)
}

// refused is an error of a precondition, with what to do about it.
func refused(format string, args ...any) error {
	return config.Refused(format, args...)
}
