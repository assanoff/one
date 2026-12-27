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
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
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

// take is one run of Take.
type take struct {
	p       *Project
	o       TakeOptions
	dir     string // the files of the run
	scratch platform.Conn

	files  string    // the dump of the configuration of the base, then of the build
	repo   *git.Repo // git over files
	before string    // the tree of files as the base had them

	base, source map[string]string // the objects of both, by name, with their identifiers
	role         map[string][]byte // the rights of the roles of the source asked for
	objects      []string          // the objects to take, those the source has
	skipped      []string
	sourceOrder  bool // take the order of all the objects from the source
}

// Take is one cfg merge. With no Root there are no files: only the base.
func (p *Project) Take(ctx context.Context, o TakeOptions) (*Taken, error) {
	if err := p.Base.Writable(false); err != nil {
		return nil, err
	}
	t := &take{p: p, o: o}
	if err := t.open(ctx); err != nil {
		return nil, err
	}
	defer os.RemoveAll(t.dir) //nolint:errcheck // a scratch folder
	done, cf, err := t.build(ctx)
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

// open makes the folder of the run and learns what the base has. With a
// project it refuses a base that differs from the files, and uncommitted
// edits in the files of the objects asked for.
func (t *take) open(ctx context.Context) error {
	p := t.p
	if p.Root == "" {
		var err error
		if t.dir, err = os.MkdirTemp("", "one-merge-"); err != nil {
			return err
		}
		t.files = filepath.Join(t.dir, "files")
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
		t.dir = p.oneDir("merge")
		if err := os.RemoveAll(t.dir); err != nil {
			return err
		}
		if err := os.MkdirAll(t.dir, 0o755); err != nil {
			return err
		}
	}
	t.scratch = platform.Conn{File: filepath.Join(t.dir, "base")}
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
	return refused("в файлах этих объектов незакоммиченные правки, объединение их затрёт:\n%s\n"+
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
		return refused("в базе %s ещё нет конфигурации: сначала one deploy", p.Base.Name)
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
	all := slices.Concat(d.edits, d.load, d.gone)
	switch {
	case !ok && len(all) > 0:
		return refused("%s отличается от файлов проекта (файлов: %d), и что новее, неизвестно: one их ещё не сверял "+
			"или в базу загружали .cf\n%s\nверны файлы – one deploy --overwrite; верна база – one cfg export и коммит",
			p.Base.Name, len(all), firstLines(all, 20))
	case len(d.edits) > 0:
		return refused("в %s правки, которых нет ни в рабочем дереве, ни в git (файлов: %d):\n%s\n"+
			"нужны – one cfg export и коммит; не нужны – one deploy --overwrite",
			p.Base.Name, len(d.edits), firstLines(d.edits, 20))
	case len(d.load)+len(d.gone) > 0:
		return refused("в файлах проекта то, чего нет в %s (файлов: %d):\n%s\nсначала загрузите их: one deploy",
			p.Base.Name, len(all), firstLines(all, 20))
	}
	return nil
}

// designer runs the Designer; what it was for heads the error.
func (t *take) designer(ctx context.Context, conn platform.Conn, step, what string, opts ...string) error {
	if _, err := t.p.Runner.Designer(ctx, conn, step, opts...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// build makes the .cf of the base with the objects taken and checks it.
func (t *take) build(ctx context.Context) (*Taken, string, error) {
	p := t.p
	source, err := t.o.Fetch(ctx, t.dir)
	if err != nil {
		return nil, "", err
	}
	if _, err := p.Runner.CreateInfobase(ctx, t.scratch.File, ""); err != nil {
		return nil, "", fmt.Errorf("служебная база не создана: %w", err)
	}
	if err := t.readSource(ctx, source); err != nil {
		return nil, "", err
	}
	was, built := filepath.Join(t.dir, "was.cf"), filepath.Join(t.dir, "built.cf")
	if err := t.readBase(ctx, was); err != nil {
		return nil, "", err
	}
	if err := t.resolve(); err != nil {
		return nil, "", err
	}
	p.Say("Объединение: %s из %s; остальное – как в %s", strings.Join(t.objects, ", "), t.o.Source, p.Base.Name)
	done, err := t.mergeAndVerify(ctx, source, was, built)
	if errors.Is(err, errOrder) {
		// Attributes in another order: they come only with the order of all
		// the objects.
		if err := t.designer(ctx, t.scratch, "take-to", "служебная база не собрана", "/LoadCfg", was); err != nil {
			return nil, "", err
		}
		p.Say("В источнике другой порядок реквизитов взятого: он берётся только вместе с порядком всех объектов")
		t.sourceOrder = true
		done, err = t.mergeAndVerify(ctx, source, was, built)
	}
	return done, built, err
}

// errOrder is a build that has all of the objects taken but the order of
// their parts.
var errOrder = errors.New("порядок реквизитов не как в источнике")

func (t *take) mergeAndVerify(ctx context.Context, source, was, built string) (*Taken, error) {
	if err := t.merge(ctx, source); err != nil {
		return nil, err
	}
	dump, _ := DumpToFiles(t.files)
	if err := t.designer(ctx, t.scratch, "take-dump", "сборка не выгружена", dump...); err != nil {
		_ = os.RemoveAll(t.files) // broken halfway, as in trees
		return nil, err
	}
	if err := t.designer(ctx, t.scratch, "take-cf", "сборка не выгружена в .cf", "/DumpCfg", built); err != nil {
		return nil, err
	}
	return t.verify(ctx, source, was, built)
}

// dumpInfo writes the list of the objects of conn into dir and reads it.
func (t *take) dumpInfo(ctx context.Context, conn platform.Conn, dir string) (map[string]string, error) {
	if err := t.designer(ctx, conn, "take-objects", "список объектов не прочитан",
		"/DumpConfigToFiles", dir, "-Format", "Hierarchical", "-configDumpInfoOnly"); err != nil {
		return nil, err
	}
	return readObjects(filepath.Join(dir, dumpInfoName))
}

// readSource loads the source into the scratch base for the names and the
// identifiers of its objects, and for the rights of the roles asked for.
func (t *take) readSource(ctx context.Context, cf string) error {
	if err := t.designer(ctx, t.scratch, "take-source", t.o.Source+" не прочитан", "/LoadCfg", cf); err != nil {
		return err
	}
	var err error
	if t.source, err = t.dumpInfo(ctx, t.scratch, filepath.Join(t.dir, "source-info")); err != nil {
		return err
	}
	want := []string{"Configuration"}
	for _, o := range t.o.Objects {
		if strings.HasPrefix(o, "Role.") && t.source[o] != "" {
			want = append(want, o)
		}
	}
	list, root := filepath.Join(t.dir, "list.txt"), t.sourceRoot()
	if err := writeList(list, want); err != nil {
		return err
	}
	if err := t.designer(ctx, t.scratch, "take-root", "состав "+t.o.Source+" не прочитан",
		"/DumpConfigToFiles", root, "-Format", "Hierarchical", "-listFile", list); err != nil {
		return err
	}
	t.role = map[string][]byte{}
	for _, o := range want[1:] {
		rights, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(objectPath(o)), "Ext", "Rights.xml"))
		if err != nil {
			return err
		}
		t.role[o] = rights
	}
	return nil
}

func (t *take) sourceRoot() string { return filepath.Join(t.dir, "source") }

// readBase saves the configuration of the base as cf, loads it into the
// scratch base and learns its objects. Without a project it is dumped there
// for the comparison with the build: with one, the snapshot is that dump.
func (t *take) readBase(ctx context.Context, cf string) error {
	if err := t.designer(ctx, t.p.Conn, "take-base", "конфигурация "+t.p.Base.Name+" не выгружена",
		"/DumpCfg", cf); err != nil {
		return err
	}
	if err := t.designer(ctx, t.scratch, "take-to", "служебная база не собрана", "/LoadCfg", cf); err != nil {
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
	var err error
	t.base, err = readObjects(filepath.Join(t.files, dumpInfoName))
	return err
}

// resolve finds the objects asked for in the source. One only the base has
// is skipped: a merge does not delete it. One the base has under another
// name is refused: the merge would rename it, and so change all that refers
// to it.
func (t *take) resolve() error {
	baseName, sourceName := swap(t.base), swap(t.source)
	var unknown, renamed []string
	for _, o := range t.o.Objects {
		in, had := t.source[o], t.base[o]
		there, here := sourceName[had], baseName[in] // "" for ""
		switch {
		case in == "" && had == "":
			unknown = append(unknown, o+t.like(o))
		case there != "" && there != o:
			renamed = append(renamed, fmt.Sprintf("%s базы %s в источнике называется %s", o, t.p.Base.Name, there))
		case here != "" && here != o:
			renamed = append(renamed, fmt.Sprintf("%s источника в базе %s называется %s", o, t.p.Base.Name, here))
		case in == "":
			t.skipped = append(t.skipped, o)
		default:
			t.objects = append(t.objects, o)
		}
	}
	switch {
	case len(unknown) > 0:
		return config.NotFound("в %s нет объектов: %s", t.o.Source, strings.Join(unknown, ", "))
	case len(renamed) > 0:
		return refused("объект переименован:\n%s\nобъединение переименовало бы его и там, где на него ссылаются: "+
			"сначала дайте ему в обеих конфигурациях одно имя", firstLines(renamed, 20))
	case len(t.objects) == 0:
		return refused("брать нечего: %s – только в %s, а объединение объекты не удаляет",
			strings.Join(t.skipped, ", "), t.p.Base.Name)
	case len(t.skipped) > 0:
		t.p.Say("Пропущено: %s – только в %s, в источнике их нет, а объединение объекты не удаляет",
			strings.Join(t.skipped, ", "), t.p.Base.Name)
	}
	return nil
}

// like is the object of the source whose name differs from o in case only,
// as a hint.
func (t *take) like(o string) string {
	for name := range t.source {
		if strings.EqualFold(name, o) {
			return " (есть " + name + ")"
		}
	}
	return ""
}

func swap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}

// unresolved is what the Designer says of an object the ones taken refer to
// and the base does not have; the lines after it are the places.
var unresolved = regexp.MustCompile(`^Неразрешимые ссылки на объект (\S+) `)

// parseUnresolved are the objects missing, with the places that refer to
// them, by the log of a merge.
func parseUnresolved(log string) map[string][]string {
	missing := map[string][]string{}
	name := ""
	for l := range strings.SplitSeq(log, "\n") {
		l = strings.TrimSpace(l)
		if m := unresolved.FindStringSubmatch(l); m != nil {
			if name = topObject(platform.ObjectName(m[1])); missing[name] == nil {
				missing[name] = []string{}
			}
		} else if name != "" && l != "" {
			missing[name] = append(missing[name], l)
		}
	}
	return missing
}

// topObject is the object of the configuration a full name belongs to:
// Catalog.Товары of Catalog.Товары.Attribute.Артикул.
func topObject(full string) string {
	parts := strings.SplitN(full, ".", 3)
	if len(parts) < 2 {
		return full
	}
	return parts[0] + "." + parts[1]
}

// merge merges the objects into the scratch base. When they refer to what
// the base will not have, it goes on with that taken too, to learn all that
// is missing at once, and refuses with the list. A right of a role on a
// missing object the Designer drops without a word: it counts as missing
// here.
func (t *take) merge(ctx context.Context, source string) error {
	missing := map[string][]string{}
	for {
		names := slices.Concat(t.objects, slices.Sorted(maps.Keys(missing)))
		found, err := t.mergeOnce(ctx, source, names)
		if err != nil {
			return err
		}
		if len(missing) == 0 && !t.o.Clear {
			for name, places := range t.missingRights() {
				found[name] = append(found[name], places...)
			}
		}
		if len(found) == 0 {
			break
		}
		maps.Copy(missing, found)
	}
	if len(missing) == 0 {
		return nil
	}
	names := slices.Sorted(maps.Keys(missing))
	lines := make([]string, len(names))
	for i, n := range names {
		lines[i] = n + " ← " + strings.Join(missing[n], "; ")
	}
	return refused("взятое ссылается на объекты, которых в %s нет (%d):\n%s\n"+
		"возьмите и их: добавьте --take %s\nили очистите ссылки: --clear-unresolved – реквизит такого типа станет строкой, "+
		"а роль, подсистема и подобные потеряют такую строку",
		t.p.Base.Name, len(names), firstLines(lines, 40), strings.Join(names, ","))
}

// mergeOnce merges the objects named. It returns the others they refer to
// that the base does not have, with the places: nothing is merged then.
func (t *take) mergeOnce(ctx context.Context, source string, names []string) (map[string][]string, error) {
	settings := filepath.Join(t.dir, "settings.xml")
	doc, err := takeSettings(t.sourceRoot(), names, !t.sourceOrder)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(settings, doc, 0o644); err != nil {
		return nil, err
	}
	opts := []string{"/MergeCfg", source, "-Settings", settings}
	if t.o.Clear {
		opts = append(opts, "-ClearUnresolvedRefs")
	}
	r := *t.p.Runner
	r.NoLog = true // an unresolved reference is told in our words
	res, err := r.Designer(ctx, t.scratch, "take-merge", opts...)
	if err == nil {
		return map[string][]string{}, nil
	}
	if res != nil && ctx.Err() == nil {
		found := parseUnresolved(res.Log)
		maps.DeleteFunc(found, func(name string, _ []string) bool {
			return slices.Contains(names, name) || t.source[name] == ""
		})
		if len(found) > 0 {
			return found, nil
		}
		t.p.Runner.PrintLog(res)
	}
	return nil, fmt.Errorf("объекты не объединены: %w", err)
}

// missingRights are the objects the roles taken give rights to and the base
// will not have, with the roles.
func (t *take) missingRights() map[string][]string {
	missing := map[string][]string{}
	here := swap(t.base)
	for _, role := range slices.Sorted(maps.Keys(t.role)) {
		for _, o := range rightsOn(t.role[role]) {
			id := t.source[o]
			if id != "" && here[id] == "" && t.base[o] == "" && !slices.Contains(t.objects, o) {
				missing[o] = append(missing[o], role+", права")
			}
		}
	}
	return missing
}

// verify compares the build with the source and with what the base had.
func (t *take) verify(ctx context.Context, source, was, built string) (*Taken, error) {
	p := t.p
	p.Say("Сверка сборки: взятое – с %s, остальное – с прежней %s", t.o.Source, p.Base.Name)
	done := &Taken{
		Base: p.Base.Name, Source: t.o.Source, Objects: t.objects, Skipped: t.skipped, Plan: t.o.Plan,
	}
	for _, o := range t.objects {
		if t.base[o] == "" {
			done.New = append(done.New, o)
		}
	}
	// The source: by names, as the merge pairs the objects.
	c, err := p.Runner.CompareBy(ctx, t.scratch, "take-verify", built, source, platform.ByNames, false)
	if err != nil {
		return nil, fmt.Errorf("сборка не сравнена с источником: %w", err)
	}
	if other := changesOf(c, func(o string) bool { return slices.Contains(t.objects, o) }); len(other) > 0 {
		if !t.sourceOrder && slices.ContainsFunc(other, moved) {
			return nil, errOrder
		}
		if !t.o.Clear {
			return nil, refused("собранное не равно источнику:\n%s\n"+
				"обычно это значит, что взятое опирается на реквизиты объектов, которых в базе нет: "+
				"возьмите и эти объекты или согласитесь на потерю – --clear-unresolved", firstLines(other, 40))
		}
		done.Cleared = other
	}
	// The base before: by identifiers, so that an attribute renamed is one.
	if c, err = p.Runner.CompareBy(ctx, t.scratch, "take-changes", was, built, platform.ByIDs, false); err != nil {
		return nil, fmt.Errorf("сборка не сравнена с прежней конфигурацией: %w", err)
	}
	alien := func(o string) bool { return !slices.Contains(t.objects, o) }
	if other := changesOf(c, alien); len(other) > 0 {
		return nil, refused("объединение изменило не только названное:\n%s", firstLines(other, 40))
	}
	lost, err := t.lostRights()
	if err != nil {
		return nil, err
	}
	if len(lost) > 0 && !t.o.Clear {
		return nil, refused("в роли не вошли права на то, чего в %s нет:\n%s\n"+
			"возьмите и эти объекты или согласитесь на потерю: --clear-unresolved", p.Base.Name, firstLines(lost, 40))
	}
	done.Cleared = append(done.Cleared, lost...)
	if len(changesOf(c, func(string) bool { return true })) == 0 {
		done.Same = true
		return done, nil
	}
	done.Report = strings.Join(c.Lines(), "\n")
	if done.Files, err = t.verifyFiles(ctx); err != nil {
		return nil, err
	}
	if len(done.New) > 0 {
		done.Open, err = openRoles(t.files)
	}
	if p.Root == "" {
		done.Files = nil
	}
	return done, err
}

// changesOf are the lines of a comparison about the objects pick takes, and
// about the configuration itself when it takes "". The place of an object
// among the others is no change of it.
func changesOf(c *platform.Comparison, pick func(object string) bool) []string {
	var lines, object []string
	head := platform.Row{}
	flush := func() {
		// An object listed without a mark and with nothing under it but its
		// place is not changed.
		if len(object) > 1 || len(object) == 1 && (head.Mark != "" || !isObject(head.Text)) {
			lines = append(lines, object...)
		}
		object = nil
	}
	on := false
	for _, r := range c.Rows() {
		switch {
		case r.Depth == 0: // the configuration
			continue
		case r.Depth == 1:
			flush()
			head = r
			name := ""
			if isObject(r.Text) {
				name = platform.ObjectName(r.Text)
			}
			on = pick(name)
		case r.Depth == 2 && r.Mark == platform.Moved:
			continue
		}
		if on {
			object = append(object, strings.Repeat("  ", r.Depth-1)+r.Mark+r.Text)
		}
	}
	flush()
	return lines
}

// moved tells the line of a place in the order among those of changesOf.
func moved(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " "), platform.Moved)
}

// isObject tells the line of an object, Справочник.Товары, from the line of a
// property, «Версия - Изменено».
func isObject(text string) bool {
	return strings.Contains(text, ".") && !strings.Contains(text, " ")
}

// verifyFiles refuses a build whose files differ from the files of the base
// in anything but the objects taken, and returns the files that differ. Two
// things follow from a change of the objects taken and are let through: their
// lines in Configuration.xml, and another object that names a renamed or
// deleted part of one taken – to the Designer it is the same. The order of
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
			if reordered = !sameXML(a, b); reordered && !sameXML(sortedObjects(a), sortedObjects(b)) {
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
		t.p.Say("Реквизиты взятого названы и в других объектах – их файлы изменились вслед:")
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

// childObjects is the list of the objects in Configuration.xml.
var childObjects = regexp.MustCompile(`(?s)<ChildObjects>.*</ChildObjects>`)

// sortedObjects is Configuration.xml with the lines of the objects sorted.
func sortedObjects(doc []byte) []byte {
	return childObjects.ReplaceAllFunc(doc, func(list []byte) []byte {
		lines := strings.Fields(string(list))
		slices.Sort(lines[1 : len(lines)-1])
		return []byte(strings.Join(lines, "\n"))
	})
}

// rightsObject is one object in the rights of a role.
var rightsObject = regexp.MustCompile(`(?s)<object>\s*<name>([^<]*)</name>.*?</object>`)

// withoutParts is the rights of a role without those on the parts of the
// objects taken, their attributes and commands: they go or change the name
// with the parts.
func (t *take) withoutParts(rights []byte) []byte {
	return rightsObject.ReplaceAllFunc(rights, func(item []byte) []byte {
		name := string(rightsObject.FindSubmatch(item)[1])
		if top := topObject(name); top != name && slices.Contains(t.objects, top) {
			return nil
		}
		return item
	})
}

// rightsOn are the objects of the configuration the rights of a role name.
func rightsOn(rights []byte) []string {
	var names []string
	for _, m := range rightsObject.FindAllSubmatch(rights, -1) {
		if o := topObject(string(m[1])); !slices.Contains(names, o) {
			names = append(names, o)
		}
	}
	return names
}

// lostRights are the rights of the roles taken that the build does not have
// because it has no such part of an object, an attribute or a command. The
// Designer drops them without a word and calls the roles equal.
func (t *take) lostRights() ([]string, error) {
	if len(t.role) == 0 {
		return nil, nil
	}
	list, err := readMetadata(filepath.Join(t.files, dumpInfoName))
	if err != nil {
		return nil, err
	}
	has := map[string]bool{}
	addNames(has, list)
	var lost []string
	for _, role := range slices.Sorted(maps.Keys(t.role)) {
		rights, err := os.ReadFile(filepath.Join(t.files, filepath.FromSlash(objectPath(role)), "Ext", "Rights.xml"))
		if err != nil {
			return nil, err
		}
		for _, m := range rightsObject.FindAllSubmatch(rights, -1) {
			has[string(m[1])] = true
		}
		for _, m := range rightsObject.FindAllSubmatch(t.role[role], -1) {
			// A standard attribute is there whenever its object is.
			name := string(m[1])
			if !has[name] && !strings.HasPrefix(name, "Configuration.") && !strings.Contains(name, ".Standard") {
				lost = append(lost, role+": права на "+name)
			}
		}
	}
	return lost, nil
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
	return p.saveBuilt()
}

// objectPath is where the files of an object lie in a dump, without .xml:
// Catalogs/Товары of Catalog.Товары.
func objectPath(name string) string {
	kind, rest, _ := strings.Cut(name, ".")
	return data.Folder(kind) + "/" + rest
}

// metadata is an object of ConfigDumpInfo.xml or a part of one.
type metadata struct {
	Name  string     `xml:"name,attr"` // full: Catalog.Товары.Attribute.Артикул
	ID    string     `xml:"id,attr"`
	Parts []metadata `xml:"Metadata"`
}

func readMetadata(file string) ([]metadata, error) {
	var doc struct {
		List []metadata `xml:"ConfigVersions>Metadata"`
	}
	err := readXML(file, &doc)
	return doc.List, err
}

// readObjects are the objects of a configuration, by its ConfigDumpInfo.xml:
// their full names with their identifiers.
func readObjects(file string) (map[string]string, error) {
	list, err := readMetadata(file)
	if err != nil {
		return nil, err
	}
	objects := map[string]string{}
	for _, m := range list {
		if strings.Count(m.Name, ".") == 1 && !strings.HasPrefix(m.Name, "Configuration.") {
			objects[m.Name] = m.ID
		}
	}
	return objects, nil
}

// addNames adds to names the full names of the list with all their parts.
func addNames(names map[string]bool, list []metadata) {
	for _, m := range list {
		names[m.Name] = true
		addNames(names, m.Parts)
	}
}
