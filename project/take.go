// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
)

// Take brings named objects, whole, from another configuration into the main
// one of the base, and with a project into its files. The result is built and
// checked in a scratch base, and only a build that passed goes into the base,
// as a .cf:
//
//  1. the base equals the files of the project, and the files of the objects
//     named have no uncommitted edits: nobody's work is to be lost;
//  2. the source is loaded into the scratch base for the list of its objects;
//  3. the configuration of the base is loaded there in its place, and the
//     source is merged into it by settings that take the objects named and
//     leave alone all the others;
//  4. the build is compared with the source: the objects taken are equal to
//     it; and with what the base had: nothing else differs, rights of roles
//     included, for which the Designer's comparison is not enough.
//
// Whatever fails on the way, neither the base nor the files are changed.

// TakeOptions say what Take takes and how.
type TakeOptions struct {
	Source  string   // the name of the source, for messages
	Objects []string // Catalog.Товары
	Clear   bool     // clear the references to what the base does not have
	Plan    bool     // build and check, change neither the base nor the files

	// UpdateDB updates the database configuration after the load.
	UpdateDB bool

	// Fetch gives the .cf of the source; it may put it in dir.
	Fetch func(ctx context.Context, dir string) (cf string, err error)
}

// Taken is what Take did, or with Plan would do.
type Taken struct {
	Base    string   `json:"base"`
	Source  string   `json:"source"`
	Objects []string `json:"objects"`           // the objects taken
	New     []string `json:"new"`               // of them, those the base did not have
	Skipped []string `json:"skipped,omitempty"` // asked for, but only the base has them
	Same    bool     `json:"same"`              // the base had them just like that
	Report  string   `json:"report"`            // the Designer's: the base before and after
	Files   []string `json:"files,omitempty"`   // files of the project written or deleted
	Cleared []string `json:"cleared,omitempty"` // what differs from the source for the references cleared
	Open    []string `json:"open,omitempty"`    // roles that give rights to new objects by themselves
	Plan    bool     `json:"plan,omitempty"`    // nothing was changed
	Updated bool     `json:"updated,omitempty"` // the database configuration too
}

// take is one run of Take: a merge of objects over the files of a project.
type take struct {
	ObjectMerge
	p *Project
	o TakeOptions

	inBase, inSource map[string]string // the objects of both, by name, with their identifiers

	repo    *git.Repo // git over files
	before  string    // the tree of files as the base had them
	skipped []string  // asked for, but only the base has them
	lines   []string  // modules of the project with other line ends than the base has
}

// takeAdvice is what one cfg merge says to do about a refusal.
var takeAdvice = Advice{
	Refs: "возьмите и их: добавьте --take %s\nили очистите ссылки: --clear-unresolved, тогда реквизит такого типа " +
		"станет строкой, а роль, подсистема и подобные потеряют такую строку",
	Rights: "возьмите и эти объекты или согласитесь на потерю: --clear-unresolved",
	Parts: "обычно это значит, что взятое опирается на реквизиты объектов, которых в базе нет: " +
		"возьмите и эти объекты или согласитесь на потерю: --clear-unresolved",
}

// Take is one cfg merge. With no Root there are no files: only the base.
func (p *Project) Take(ctx context.Context, o TakeOptions) (*Taken, error) {
	if err := p.Base.Writable(false); err != nil {
		return nil, err
	}
	t := &take{p: p, o: o, ObjectMerge: ObjectMerge{
		Runner: p.Runner, Say: p.Say, Source: o.Source, Base: p.Base.Name, Objects: o.Objects, Clear: o.Clear,
		Advice: takeAdvice, whole: true,
	}}
	if !o.Clear {
		t.unlisted = t.missingRights
	}
	if err := t.begin(ctx); err != nil {
		return nil, err
	}
	defer os.RemoveAll(t.Dir) //nolint:errcheck // a scratch folder
	done, cf, err := t.assemble(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w\nбаза %s не изменена", err, p.Base.Name)
	}
	if o.Plan {
		return done, nil
	}
	if !done.Same {
		if err := p.LoadCfg(ctx, cf, false); err != nil {
			return nil, err
		}
		if err := t.export(done.Files); err != nil {
			return nil, fmt.Errorf("объекты уже в %s, а в файлы проекта выгружены не все: %w\n"+
				"довыгрузить: one cfg export --overwrite", p.Base.Name, err)
		}
	}
	if o.UpdateDB {
		if err := p.UpdateDB(ctx); err != nil {
			again := "ту же команду"
			if p.Root != "" {
				again = "one deploy --update-db"
			}
			return nil, fmt.Errorf("взятое уже в основной конфигурации %s, но %w\n"+
				"закройте сеансы базы и повторите: %s", p.Base.Name, err, again)
		}
		done.Updated = true
	}
	return done, nil
}

// begin makes the folder of the run and learns what the base has. With a
// project it refuses a base that differs from the files, and uncommitted
// edits in the files of the objects asked for.
func (t *take) begin(ctx context.Context) error {
	p := t.p
	if p.Root == "" {
		var err error
		if t.Dir, err = os.MkdirTemp("", "one-merge-"); err != nil {
			return err
		}
		t.files = filepath.Join(t.Dir, "files")
	} else {
		if err := p.Check(); err != nil {
			return err
		}
		if err := t.committed(ctx); err != nil {
			return err
		}
		if err := t.inSync(ctx); err != nil {
			return err
		}
		t.Dir = p.oneDir("merge")
		if err := os.RemoveAll(t.Dir); err != nil {
			return err
		}
		if err := os.MkdirAll(t.Dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// committed refuses uncommitted edits in the files of the objects asked for.
func (t *take) committed(ctx context.Context) error {
	var paths []string
	for _, o := range t.o.Objects {
		paths = append(paths, objectPath(o)+".xml", objectPath(o))
	}
	dirty, err := t.p.Dirty(ctx, paths...)
	if err != nil || len(dirty) == 0 {
		return err
	}
	return refused("в файлах этих объектов незакоммиченные правки, объединение их затрет:\n%s\n"+
		"закоммитьте их или уберите", firstLines(dirty, 10))
}

// inSync refuses a base that differs from the working tree, and leaves the
// dump of the base in the snapshot.
func (t *take) inSync(ctx context.Context) error {
	p := t.p
	base, work, err := p.trees(ctx)
	if err != nil {
		return err
	}
	t.files, t.before = p.snapDir("files"), base
	t.repo = p.snap(t.files, "index")
	if empty, err := noObjects(t.files); err != nil {
		return err
	} else if empty {
		return refused("в базе %s еще нет конфигурации: сначала one deploy", p.Base.Name)
	}
	at, ok := p.state().valid(p.Target())
	var saved []string
	if ok {
		if saved, err = p.state().saved(); err != nil {
			return err
		}
	}
	d, err := p.classify(ctx, p.snap(p.Root, "work.index"), base, work, at, saved)
	if err != nil {
		return err
	}
	t.lines = d.lines
	all := slices.Concat(d.edits, d.load, d.gone)
	switch {
	case !ok && len(all) > 0:
		return refused("%s отличается от файлов проекта (файлов: %d), и что новее, неизвестно: one их еще не сверял "+
			"или в базу загружали .cf\n%s\nесли верны файлы: one deploy --overwrite; если верна база: one cfg export и коммит",
			p.Base.Name, len(all), firstLines(all, 20))
	case len(d.edits) > 0:
		return refused("в %s правки, которых нет ни в рабочем дереве, ни в git (файлов: %d):\n%s\n"+
			"если они нужны: one cfg export и коммит; если не нужны: one deploy --overwrite",
			p.Base.Name, len(d.edits), firstLines(d.edits, 20))
	case len(d.load)+len(d.gone) > 0:
		return refused("в файлах проекта то, чего нет в %s (файлов: %d):\n%s\nсначала загрузите их: one deploy",
			p.Base.Name, len(all), firstLines(all, 20))
	}
	return nil
}

// assemble makes the .cf of the base with the objects taken and checks it.
func (t *take) assemble(ctx context.Context) (*Taken, string, error) {
	source, err := t.o.Fetch(ctx, t.Dir)
	if err != nil {
		return nil, "", err
	}
	if err := t.open(ctx, source); err != nil {
		return nil, "", err
	}
	t.inSource = objectIDs(t.source)
	was, built := filepath.Join(t.Dir, "was.cf"), filepath.Join(t.Dir, "built.cf")
	if err := t.readBase(ctx, was); err != nil {
		return nil, "", err
	}
	if err := t.resolve(); err != nil {
		return nil, "", err
	}
	t.Say("Объединение: %s из %s; остальное как в %s", strings.Join(t.objects, ", "), t.Source, t.Base)
	var done *Taken
	err = t.build(ctx, source, was, func() error {
		dump, _ := DumpToFiles(t.files)
		if err := t.designer(ctx, t.scratch, "take-dump", "сборка не выгружена", dump...); err != nil {
			_ = os.RemoveAll(t.files) // broken halfway, as in trees
			return err
		}
		if err := t.designer(ctx, t.scratch, "take-cf", "сборка не выгружена в .cf", "/DumpCfg", built); err != nil {
			return err
		}
		done, err = t.verify(ctx, source, was, built)
		return err
	})
	return done, built, err
}

// readBase saves the configuration of the base as cf, loads it into the
// scratch base and learns its objects. Without a project it is dumped there
// for the comparison with the build: with one, the snapshot is that dump.
func (t *take) readBase(ctx context.Context, cf string) error {
	if err := t.designer(ctx, t.p.Conn, "take-base", "конфигурация "+t.Base+" не выгружена",
		"/DumpCfg", cf); err != nil {
		return err
	}
	if err := t.load(ctx, cf); err != nil {
		return err
	}
	if t.p.Root == "" {
		if err := os.MkdirAll(t.files, 0o755); err != nil {
			return err
		}
		if err := git.Init(ctx, t.files); err != nil {
			return err
		}
		t.repo = git.Open(t.files)
		dump, _ := DumpToFiles(t.files)
		if err := t.designer(ctx, t.scratch, "take-before", "конфигурация базы не выгружена", dump...); err != nil {
			return err
		}
		var err error
		if t.before, err = WriteTree(ctx, t.repo); err != nil {
			return err
		}
	}
	list, err := readMetadata(filepath.Join(t.files, dumpInfoName))
	t.inBase = objectIDs(list)
	return err
}

// resolve finds the objects asked for in the source. One only the base has
// is skipped: a merge does not delete it. One the base has under another
// name is refused: the merge would rename it, and so change all that refers
// to it.
func (t *take) resolve() error {
	baseName, sourceName := swap(t.inBase), swap(t.inSource)
	var unknown, renamed []string
	for _, o := range t.Objects {
		in, had := t.inSource[o], t.inBase[o]
		there, here := sourceName[had], baseName[in] // "" for ""
		switch {
		case in == "" && had == "":
			unknown = append(unknown, o+t.like(o))
		case there != "" && there != o:
			renamed = append(renamed, fmt.Sprintf("%s базы %s в источнике называется %s", o, t.Base, there))
		case here != "" && here != o:
			renamed = append(renamed, fmt.Sprintf("%s источника в базе %s называется %s", o, t.Base, here))
		case in == "":
			t.skipped = append(t.skipped, o)
		default:
			t.objects = append(t.objects, o)
		}
	}
	switch {
	case len(unknown) > 0:
		return config.NotFound("в %s нет объектов: %s", t.Source, strings.Join(unknown, ", "))
	case len(renamed) > 0:
		return refused("объект переименован:\n%s\nобъединение переименовало бы его и там, где на него ссылаются: "+
			"сначала дайте ему в обеих конфигурациях одно имя", firstLines(renamed, 20))
	case len(t.objects) == 0:
		return refused("брать нечего: %s есть только в %s, а объединение объекты не удаляет",
			strings.Join(t.skipped, ", "), t.Base)
	case len(t.skipped) > 0:
		t.Say("Пропущено: %s есть только в %s, в источнике их нет, а объединение объекты не удаляет",
			strings.Join(t.skipped, ", "), t.Base)
	}
	return nil
}

func swap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}

// missingRights are the objects the roles taken give rights to and the base
// will not have, with the roles: they count as missing before the build is
// checked, so that all there is to take is told at once.
func (t *take) missingRights() map[string][]string {
	missing := map[string][]string{}
	here := swap(t.inBase)
	for _, role := range slices.Sorted(maps.Keys(t.role)) {
		for _, o := range rightsOn(t.role[role]) {
			id := t.inSource[o]
			if id != "" && here[id] == "" && t.inBase[o] == "" && !slices.Contains(t.objects, o) {
				missing[o] = append(missing[o], role+", права")
			}
		}
	}
	return missing
}

// verify checks the build and tells what it is, by the files of it too.
func (t *take) verify(ctx context.Context, source, was, built string) (*Taken, error) {
	c, err := t.check(ctx, source, was, built)
	if err != nil {
		return nil, err
	}
	done := &Taken{
		Base: t.Base, Source: t.Source, Objects: t.objects, Skipped: t.skipped, Plan: t.o.Plan,
		Cleared: append(c.unequal, lines(c.lost)...),
	}
	for _, o := range t.objects {
		if t.inBase[o] == "" {
			done.New = append(done.New, o)
		}
	}
	if done.Same = c.same(); done.Same {
		return done, nil
	}
	done.Report = strings.Join(c.changes.Lines(), "\n")
	if done.Files, err = t.verifyFiles(ctx); err != nil {
		return nil, err
	}
	if len(done.New) > 0 {
		done.Open, err = openRoles(t.files)
	}
	if t.p.Root == "" {
		done.Files = nil
	}
	return done, err
}

// verifyFiles refuses a build whose files differ from the files of the base
// in anything but the objects taken, and returns the files that differ. Two
// things follow from a change of the objects taken and are let through: their
// lines in Configuration.xml, and another object that names a renamed or
// deleted part of one taken, as to the Designer it is the same. The order of
// the objects can come from the source too, and that is told.
func (t *take) verifyFiles(ctx context.Context) ([]string, error) {
	after, err := WriteTree(ctx, t.repo)
	if err != nil {
		return nil, err
	}
	paths, err := realDiff(ctx, t.repo, t.before, after)
	if err != nil {
		return nil, err
	}
	was, err := LsTree(ctx, t.repo, t.before)
	if err != nil {
		return nil, err
	}
	is, err := LsTree(ctx, t.repo, after)
	if err != nil {
		return nil, err
	}
	var bad, renamed []string
	reordered := false
	for _, f := range paths {
		if t.owns(f) {
			continue
		}
		a, errA := t.blob(ctx, was[f])
		b, errB := t.blob(ctx, is[f])
		if err := errors.Join(errA, errB); err != nil {
			return nil, err
		}
		switch {
		case f == "Configuration.xml":
			a, b = t.withoutTaken(a), t.withoutTaken(b)
			if reordered = !sameXML(a, b); reordered && !OnlyOrder(a, b) {
				bad = append(bad, f)
			}
		case strings.HasPrefix(f, "Roles/"):
			if !sameXML(t.withoutParts(a), t.withoutParts(b)) {
				bad = append(bad, f)
			} else {
				renamed = append(renamed, f)
			}
		case len(a) == 0 || len(b) == 0:
			bad = append(bad, f)
		default:
			renamed = append(renamed, f)
		}
	}
	if len(bad) > 0 {
		return nil, refused("объединение изменило файлы других объектов (%d):\n%s", len(bad), firstLines(bad, 20))
	}
	if reordered {
		t.p.Say("Порядок объектов в конфигурации стал как в источнике: Конфигуратор взял и его")
	}
	if len(renamed) > 0 {
		t.p.Say("Реквизиты взятого названы и в других объектах, их файлы изменились вслед:")
		for _, f := range renamed {
			t.p.Line("%s", f)
		}
	}
	return paths, nil
}

func (t *take) blob(ctx context.Context, id string) ([]byte, error) {
	if id == "" {
		return nil, nil
	}
	return t.repo.Bytes(ctx, "cat-file", "blob", id)
}

// owns reports whether the file is of an object taken.
func (t *take) owns(f string) bool {
	return slices.ContainsFunc(t.objects, func(o string) bool {
		path := objectPath(o)
		return f == path+".xml" || strings.HasPrefix(f, path+"/")
	})
}

// withoutTaken is Configuration.xml without the lines of the objects taken: a
// new one gets a line, and a merge may give one a place as in the source.
func (t *take) withoutTaken(doc []byte) []byte {
	for _, o := range t.objects {
		kind, name, _ := strings.Cut(o, ".")
		doc = bytes.Replace(doc, fmt.Appendf(nil, "<%s>%s</%s>", kind, name, kind), nil, 1)
	}
	return doc
}

// withoutParts is the rights of a role without those on the parts of the
// objects taken, their attributes and commands: they go or change the name
// with the parts.
func (t *take) withoutParts(rights []byte) []byte {
	return rightsWithout(rights, func(name string) bool {
		top := topObject(name)
		return top != name && slices.Contains(t.objects, top)
	})
}

// openRoles are the roles in the dump root that give rights to new objects
// by themselves.
func openRoles(root string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(root, "Roles", "*", "Ext", "Rights.xml"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range files {
		doc, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if bytes.Contains(doc, []byte("<setForNewObjects>true<")) {
			names = append(names, "Role."+filepath.Base(filepath.Dir(filepath.Dir(f))))
		}
	}
	return names, nil
}

// export brings the files that differ from the dump of the build into the
// project and remembers that it matches the base.
func (t *take) export(paths []string) error {
	p := t.p
	if p.Root == "" {
		return nil
	}
	for _, f := range paths {
		dst := filepath.Join(p.Root, filepath.FromSlash(f))
		doc, err := os.ReadFile(filepath.Join(t.files, filepath.FromSlash(f)))
		switch {
		case os.IsNotExist(err):
			if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		case err != nil:
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := fileflow.ReplaceBytes(dst, doc, 0o644); err != nil {
			return err
		}
	}
	if err := p.endLines(&Plan{LineEnds: t.lines}); err != nil {
		return err
	}
	return p.saveSnapshot()
}
