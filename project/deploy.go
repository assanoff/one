// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/one/config"
)

// Plan is what a deploy loads.
type Plan struct {
	Full    string   `json:"full,omitempty"`    // why everything is loaded from XML
	Merge   string   `json:"merge,omitempty"`   // why the change is built in a scratch base (merge.go)
	Objects []string `json:"objects"`           // metadata objects to load
	Files   []string `json:"files"`             // their files
	Deleted []string `json:"deleted,omitempty"` // files the tree has no more

	// LineEnds are the modules of the tree whose lines the load ended with
	// CRLF, as the base does (lines.go).
	LineEnds []string `json:"line_ends,omitempty"`

	root bool // Configuration.xml, or something of Ext/ deleted
	fact bool // made by what the base holds, not by the times of the files
}

// Empty reports that there is nothing to load.
func (pl *Plan) Empty() bool {
	return pl.Full == "" && !pl.root && len(pl.Objects)+len(pl.Deleted) == 0
}

// Plan finds what changed since the last load or dump. A partial load works
// per metadata object: its description and all of its files go together.
// Everything is loaded when asked (full) and on the first load into this
// base. What a load from XML would widen the roles with goes through a
// merge: a change of Configuration.xml or of a role, files deleted.
func (p *Project) Plan(full bool) (*Plan, error) {
	if full {
		return &Plan{Full: "задан --full"}, nil
	}
	at, ok := p.state().valid(p.Target())
	if !ok {
		return &Plan{Full: "эта база еще не загружалась из этого проекта"}, nil
	}
	list, err := listConfig(p.Root)
	if err != nil {
		return nil, err
	}
	saved, err := p.state().saved()
	if err != nil {
		return nil, err
	}
	files := make([]string, len(list))
	var changed []string
	for i, f := range list {
		if files[i] = f.path; f.mod.After(at) {
			changed = append(changed, f.path)
		}
	}
	return p.planOf(changed, missing(saved, files), files), nil
}

// planFiles is the load of the files given, as Plan makes it for the files
// changed; those the tree does not have are to be deleted.
func (p *Project) planFiles(changed []string) (*Plan, error) {
	files, err := configFiles(p.Root)
	if err != nil {
		return nil, err
	}
	return p.planOf(changed, missing(changed, files), files), nil
}

// missing are the files of list that files, sorted, lack.
func missing(list, files []string) []string {
	var gone []string
	for _, f := range list {
		if _, found := slices.BinarySearch(files, f); !found {
			gone = append(gone, f)
		}
	}
	return gone
}

// planOf is the load of the files changed among files, and of those gone
// from the tree. A module or a property of the configuration itself, a file
// of Ext/, is an object here: the platform loads it alone, without
// Configuration.xml.
func (p *Project) planOf(changed, gone, files []string) *Plan {
	pl := &Plan{Deleted: gone}
	var keys []string
	role := ""
	for _, f := range slices.Concat(changed, gone) {
		kind, rest, inFolder := strings.Cut(f, "/")
		if !inFolder {
			pl.root = true
			continue
		}
		obj, _, _ := strings.Cut(rest, "/")
		key := kind + "/" + strings.TrimSuffix(obj, ".xml")
		if kind == "Roles" && role == "" {
			role = key
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	for _, f := range gone {
		pl.root = pl.root || strings.HasPrefix(f, "Ext/")
	}
	switch {
	case pl.root && len(gone) == 0:
		pl.Merge = "изменен Configuration.xml"
	case len(gone) > 0:
		pl.Merge = "удалены файлы, например " + gone[0]
	case role != "":
		pl.Merge = "изменена роль " + role
	}
	for _, key := range keys {
		had := len(pl.Files)
		if _, found := slices.BinarySearch(files, key+".xml"); found {
			pl.Files = append(pl.Files, key+".xml")
		}
		for _, f := range files {
			if f == key || strings.HasPrefix(f, key+"/") {
				pl.Files = append(pl.Files, f)
			}
		}
		if len(pl.Files) > had { // else deleted whole
			pl.Objects = append(pl.Objects, key)
		}
	}
	return pl
}

// DeployOptions are the switches of Deploy.
type DeployOptions struct {
	Full     bool // load everything from XML
	Merge    bool // build the change in a scratch base whatever it is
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
	if o.Merge && pl.Full == "" && pl.Merge == "" && !pl.Empty() {
		pl.Merge = mergeAsked
	}
	if !o.Full && p.Preview {
		p.Say("по времени файлов; на деле one сначала сверит %s с файлами проекта", p.Base.Name)
		if !pl.Empty() && Locked(p.Root) {
			p.Say("%s на поддержке поставщика, изменения закрыты: загрузка откажет. Открыть: %s", p.Base.Name, OpenSupport)
		}
	}
	return pl, p.deploy(ctx, pl, o)
}

// deploy loads the plan, checks the modules and updates the database
// configuration as o asks. With nothing to load the modules are checked too
// until they pass.
func (p *Project) deploy(ctx context.Context, pl *Plan, o DeployOptions) error {
	if err := p.endLines(pl); err != nil {
		return err
	}
	check, failed := !o.NoCheck, p.Unchecked()
	if pl.Empty() {
		if pl.fact {
			p.Say("Загружать нечего: в %s то же, что в файлах проекта", p.Base.Name)
			if err := p.saveSnapshot(); err != nil {
				return err
			}
		} else {
			p.Say("Изменений после прошлой загрузки нет")
		}
		check = check && failed
	} else {
		load := p.deployXML
		if pl.Merge != "" {
			load = p.deployMerge
		}
		// Before the load: whatever ends it, what the base has by then is unchecked.
		if err := p.setLeft(stepCheck, true); err != nil {
			return err
		}
		if err := load(ctx, pl); err != nil {
			if !failed && errors.Is(err, errRefusedLoad) {
				err = errors.Join(err, p.setLeft(stepCheck, false))
			}
			return err
		}
	}
	var c *moduleCheck
	var err error
	if check {
		c, err = p.runCheck(ctx, CheckOptions{Extended: o.Extended})
	}
	if !pl.Empty() { // after the check: the end of the output is what came of it all
		p.Done("Загружено в %s: %s", p.Base.Name, pl.loaded())
	}
	if err != nil {
		return err
	}
	if c != nil {
		c.failed = failed
		if err := p.report(ctx, c); err != nil {
			return err
		}
	}
	if o.UpdateDB {
		return p.UpdateDB(ctx)
	}
	return nil
}

// loaded is what the plan has loaded, in a line.
func (pl *Plan) loaded() string {
	if pl.Full != "" {
		return "вся конфигурация"
	}
	var parts []string
	if n := len(pl.Objects); n > 0 {
		parts = append(parts, fmt.Sprintf("объектов %d (%s)", n, few(pl.Objects)))
	}
	if n := len(pl.Deleted); n > 0 {
		parts = append(parts, fmt.Sprintf("удалено файлов %d (%s)", n, few(pl.Deleted)))
	}
	return cmp.Or(strings.Join(parts, ", "), "свойства конфигурации")
}

// few are the first names of a list and how many more there are.
func few(list []string) string {
	const n = 5
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s и еще %d", strings.Join(list[:n], ", "), len(list)-n)
}

// deployXML loads the plan from XML into the base: everything, or the files
// of its objects.
func (p *Project) deployXML(ctx context.Context, pl *Plan) error {
	load := []string{"/LoadConfigFromFiles", winPath(p.Root), "-Format", "Hierarchical"}
	if pl.Full != "" {
		p.Say("Полная загрузка: %s. Права ролей при ней могут расшириться, сверка с git: one cfg roles", pl.Full)
		return p.load(ctx, "load-full", load)
	}
	p.planned("Частичная загрузка", pl)
	list := p.oneDir("state", "load-list.txt")
	if err := p.loadList(list, pl.Files); err != nil {
		return err
	}
	return p.load(ctx, "load", append(load, "-listFile", list, "-partial"))
}

// planned says with -n what is to be loaded and how; the load itself names it
// when it is done (loaded).
func (p *Project) planned(how string, pl *Plan) {
	if !p.Preview {
		return
	}
	p.Say("%s: объектов %d, файлов %d", how, len(pl.Objects), len(pl.Files))
	for _, o := range pl.Objects {
		p.Line("%s", o)
	}
	for _, f := range pl.Deleted {
		p.Line("%s: удален", f)
	}
}

// loadList writes the list of the files of the tree to load.
func (p *Project) loadList(list string, files []string) error {
	if p.Preview {
		return nil
	}
	lines := make([]string, len(files))
	for i, f := range files {
		lines[i] = filepath.Join(winPath(p.Root), filepath.FromSlash(f))
	}
	return writeList(list, lines)
}

// UpdateDB updates the database configuration: /UpdateDBCfg.
func (p *Project) UpdateDB(ctx context.Context) error {
	if _, err := p.Runner.Designer(ctx, p.Conn, "update-db", "/UpdateDBCfg"); err != nil {
		return fmt.Errorf("конфигурация базы данных не обновлена: %w", err)
	}
	return p.setLeft(stepUpdateDB, false)
}

// Done reports a result; in preview mode nothing was done, nothing is said.
func (p *Project) Done(format string, args ...any) {
	if !p.Preview {
		p.Say(format, args...)
	}
}

// errRefusedLoad is a load the platform has refused, with the reason in its
// log: it saves nothing then, and the base is as it was. Of one stopped
// halfway nobody can say that.
var errRefusedLoad = errors.New("загрузка не выполнена")

// load runs /LoadConfigFromFiles with the versions of the base in the
// tree's ConfigDumpInfo.xml and saves the state; the versions the load
// gives the base go to .one\state, the tree keeps its file (dumpinfo.go).
func (p *Project) load(ctx context.Context, step string, args []string) error {
	var own ownDumpInfo
	if !p.Preview {
		var err error
		if own, err = p.swapDumpInfo(); err != nil {
			return err
		}
	}
	res, err := p.Runner.Designer(ctx, p.Conn, step, append(args, "-updateConfigDumpInfo")...)
	switch {
	case err != nil && res != nil && closedObject(res.Lines):
		err = fmt.Errorf("%w: объект на поддержке поставщика и закрыт для изменений. Открыть: %s",
			errRefusedLoad, OpenSupport)
	case err != nil:
		failed := errors.New("загрузка не выполнена")
		if res != nil && !res.Cut && len(res.Lines) > 0 {
			failed = errRefusedLoad
		}
		err = fmt.Errorf("%w: %w. Если база открыта в Конфигураторе, закройте его; "+
			"если мешает то, что загрузка частичная: one load --full", failed, err)
	default:
		err = errors.Join(p.setLeft(stepUpdateDB, true), p.SaveState())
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
