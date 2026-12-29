// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/platform"
)

// ObjectMerge takes objects, whole, from one configuration, the source, into
// the configuration of a base. It does so in a scratch base of its own and
// checks what came out: the objects taken are equal to the source, and
// nothing else has changed. One cfg merge loads the build into the base
// (Take); one push --merge does the same merge there again (Rehearse).
type ObjectMerge struct {
	Runner  *platform.Runner
	Say     func(format string, args ...any)
	Dir     string   // for the files of the run; the caller makes and removes it
	Source  string   // the name of the source, for messages
	Base    string   // the name of the base
	Objects []string // asked for: Catalog.Товары

	// What the base does not have may be left out of the objects taken:
	// with Clear every reference to it, with DropRights the rights on it.
	Clear      bool
	DropRights bool

	Advice Advice

	scratch platform.Conn
	files   string // the dump of the configuration of the base, then of the build
	whole   bool   // it has all the files, not only what the checks read

	has         map[string]bool   // the objects of the source
	source      []metadata        // the same with their parts, when whole or a role is taken
	role        map[string][]byte // the rights of the roles of the source asked for
	objects     []string          // the objects to take, those the source has
	sourceOrder bool              // take the order of all the objects from the source

	// unlisted adds what else is missing in the base to the objects a merge
	// names, with the places; nil: nothing.
	unlisted func() map[string][]string
}

// Advice is what a refusal says to do; %s in it are the objects to take too.
type Advice struct {
	Refs   string // when the objects taken refer to others the base does not have
	Rights string // when the roles taken give rights on what the base does not have
	Parts  string // when the build is not equal to the source
}

func advise(advice string, objects []string) string {
	return strings.ReplaceAll(advice, "%s", strings.Join(objects, ","))
}

// LostRight is what a role gives rights on and a base does not have. The
// Designer drops such rights out of a role it merges and says nothing.
type LostRight struct {
	Role string `json:"role"` // Role.Кладовщик
	On   string `json:"on"`   // Catalog.Бренды, Catalog.Товары.Attribute.Вес
}

func (l LostRight) String() string { return l.Role + ": права на " + l.On }

// lines are the rights lost as one shows them.
func lines(lost []LostRight) []string {
	out := make([]string, len(lost))
	for i, l := range lost {
		out[i] = l.String()
	}
	return out
}

// Rehearsal is a merge that came out right in a scratch base.
type Rehearsal struct {
	Settings string      // the file for /MergeCfg -Settings
	Lost     []LostRight // the rights that will not come, with DropRights
	Same     bool        // the base has the objects just like that
}

// Rehearse merges the objects of the .cf source into the .cf was, the
// configuration of the base, in a scratch base, and gives the settings by
// which the base itself will take them the same way. An object renamed in
// the source comes under its new name. With a Runner that only shows its
// commands nothing is read or written, and the Rehearsal has no findings.
func (m *ObjectMerge) Rehearse(ctx context.Context, source, was string) (*Rehearsal, error) {
	m.files = filepath.Join(m.Dir, "files")
	if err := m.open(ctx, source); err != nil {
		return nil, err
	}
	if err := m.load(ctx, was); err != nil {
		return nil, err
	}
	if err := m.named(); err != nil {
		return nil, err
	}
	var c *checked
	err := m.build(ctx, source, was, func() error {
		if err := m.dumpRoles(ctx, m.files); err != nil {
			return err
		}
		var err error
		c, err = m.check(ctx, source, was, platform.MainCfg)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Rehearsal{Settings: m.settings(), Lost: c.lost, Same: !m.Runner.Preview && c.same()}, nil
}

// named finds the objects asked for in the source.
func (m *ObjectMerge) named() error {
	if m.objects = m.Objects; m.Runner.Preview {
		return nil
	}
	var unknown []string
	for _, o := range m.Objects {
		if !m.has[o] {
			unknown = append(unknown, o+m.like(o))
		}
	}
	if len(unknown) > 0 {
		return config.NotFound("в %s нет объектов: %s", m.Source, strings.Join(unknown, ", "))
	}
	return nil
}

// designer runs the Designer; what it was for heads the error.
func (m *ObjectMerge) designer(ctx context.Context, conn platform.Conn, step, what string, opts ...string) error {
	if _, err := m.Runner.Designer(ctx, conn, step, opts...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// open makes the scratch base and loads the source there for the list of its
// objects and for the rights of the roles asked for.
func (m *ObjectMerge) open(ctx context.Context, source string) error {
	m.scratch = platform.Conn{File: filepath.Join(m.Dir, "base")}
	if _, err := m.Runner.CreateInfobase(ctx, m.scratch.File, ""); err != nil {
		return fmt.Errorf("служебная база не создана: %w", err)
	}
	if err := m.designer(ctx, m.scratch, "take-source", m.Source+" не прочитан", "/LoadCfg", source); err != nil {
		return err
	}
	root, what := m.sourceRoot(), "состав "+m.Source+" не прочитан"
	if err := m.dumpList(ctx, what, root, []string{"Configuration"}); err != nil || m.Runner.Preview {
		return err
	}
	_, objects, err := readConfiguration(root)
	if err != nil {
		return err
	}
	m.has, m.role = map[string]bool{}, map[string][]byte{}
	for _, o := range objects {
		m.has[o.Kind+"."+o.Name] = true
	}
	var roles []string
	for _, o := range m.Objects {
		if isRole(o) && m.has[o] {
			roles = append(roles, o)
		}
	}
	if len(roles) > 0 || m.whole {
		if m.source, err = m.dumpInfo(ctx, "source-info"); err != nil {
			return err
		}
	}
	if len(roles) == 0 {
		return nil
	}
	if err := m.dumpList(ctx, what, root, roles); err != nil {
		return err
	}
	for _, o := range roles {
		if m.role[o], err = os.ReadFile(rightsFile(root, o)); err != nil {
			return err
		}
	}
	return nil
}

// sourceRoot is the folder of what is dumped of the source.
func (m *ObjectMerge) sourceRoot() string {
	return filepath.Join(m.Dir, "source")
}

// settings is the file for /MergeCfg -Settings.
func (m *ObjectMerge) settings() string {
	return filepath.Join(m.Dir, "settings.xml")
}

// load puts a configuration into the scratch base in place of its own.
func (m *ObjectMerge) load(ctx context.Context, cf string) error {
	return m.designer(ctx, m.scratch, "take-to", "служебная база не собрана", "/LoadCfg", cf)
}

// dumpInfo is the list of the objects of the scratch base, with their parts;
// it is written into the folder name.
func (m *ObjectMerge) dumpInfo(ctx context.Context, name string) ([]metadata, error) {
	dir := filepath.Join(m.Dir, name)
	if err := m.designer(ctx, m.scratch, "take-objects", "список объектов не прочитан",
		"/DumpConfigToFiles", dir, "-Format", "Hierarchical", "-configDumpInfoOnly"); err != nil || m.Runner.Preview {
		return nil, err
	}
	return readMetadata(filepath.Join(dir, dumpInfoName))
}

// dumpList dumps the objects listed out of the scratch base into root.
func (m *ObjectMerge) dumpList(ctx context.Context, what, root string, objects []string) error {
	list := filepath.Join(m.Dir, "list.txt")
	if !m.Runner.Preview {
		if err := writeList(list, objects); err != nil {
			return err
		}
	}
	return m.designer(ctx, m.scratch, "take-root", what,
		"/DumpConfigToFiles", root, "-Format", "Hierarchical", "-listFile", list)
}

// dumpRoles dumps the roles taken out of the build into root.
func (m *ObjectMerge) dumpRoles(ctx context.Context, root string) error {
	roles := slices.DeleteFunc(slices.Clone(m.objects), func(o string) bool {
		return !isRole(o)
	})
	if len(roles) == 0 {
		return nil
	}
	return m.dumpList(ctx, "роли сборки не выгружены", root, roles)
}

func isRole(object string) bool { return strings.HasPrefix(object, "Role.") }

// rightsFile is where the rights of a role lie in the dump root.
func rightsFile(root, role string) string {
	return filepath.Join(root, filepath.FromSlash(RightsPath(role)))
}

// RightsPath is the file of the rights of a role, Role.Кладовщик, in a dump.
func RightsPath(role string) string {
	return objectPath(role) + "/Ext/Rights.xml"
}

// like is the object of the source whose name differs from o in case only,
// as a hint.
func (m *ObjectMerge) like(o string) string {
	for name := range m.has {
		if strings.EqualFold(name, o) {
			return " (есть " + name + ")"
		}
	}
	return ""
}

// errOrder is a build that has all of the objects taken but the order of
// their parts.
var errOrder = errors.New("порядок реквизитов не как в источнике")

// build merges the objects into the scratch base, which holds was, and
// checks the build. It keeps the order the objects have in the base, unless
// the check says that the objects taken lack theirs.
func (m *ObjectMerge) build(ctx context.Context, source, was string, check func() error) error {
	if err := m.merge(ctx, source); err != nil {
		return err
	}
	err := check()
	if !errors.Is(err, errOrder) {
		return err
	}
	// Attributes in another order: they come only with the order of all the
	// objects.
	if err := m.load(ctx, was); err != nil {
		return err
	}
	m.Say("В источнике другой порядок реквизитов взятого: он берется только вместе с порядком всех объектов")
	m.sourceOrder = true
	if err := m.merge(ctx, source); err != nil {
		return err
	}
	return check()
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
// is missing at once, and refuses with the list.
func (m *ObjectMerge) merge(ctx context.Context, source string) error {
	missing := map[string][]string{}
	for {
		names := slices.Concat(m.objects, slices.Sorted(maps.Keys(missing)))
		found, err := m.mergeOnce(ctx, source, names)
		if err != nil {
			return err
		}
		if len(missing) == 0 && m.unlisted != nil {
			for name, places := range m.unlisted() {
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
		lines[i] = n + ": ссылка из " + strings.Join(missing[n], "; ")
	}
	return refused("взятое ссылается на объекты, которых в %s нет (%d):\n%s\n%s",
		m.Base, len(names), firstLines(lines, 40), advise(m.Advice.Refs, names))
}

// mergeOnce merges the objects named. It returns the others they refer to
// that the base does not have, with the places: nothing is merged then.
func (m *ObjectMerge) mergeOnce(ctx context.Context, source string, names []string) (map[string][]string, error) {
	if !m.Runner.Preview {
		doc, err := takeSettings(m.sourceRoot(), names, !m.sourceOrder)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(m.settings(), doc, 0o644); err != nil {
			return nil, err
		}
	}
	opts := []string{"/MergeCfg", source, "-Settings", m.settings()}
	if m.Clear {
		opts = append(opts, "-ClearUnresolvedRefs")
	}
	r := *m.Runner
	r.NoLog = true // an unresolved reference is told in our words
	res, err := r.Designer(ctx, m.scratch, "take-merge", opts...)
	if err == nil {
		return map[string][]string{}, nil
	}
	if res != nil && ctx.Err() == nil {
		found := parseUnresolved(res.Log)
		maps.DeleteFunc(found, func(name string, _ []string) bool {
			return slices.Contains(names, name) || !m.has[name]
		})
		if len(found) > 0 {
			return found, nil
		}
		m.Runner.PrintLog(res)
	}
	return nil, fmt.Errorf("объекты не объединены: %w", err)
}

// checked is what a check of the build found and let through.
type checked struct {
	lost    []LostRight          // the rights the roles taken came without
	unequal []string             // with Clear: what differs from the source for want of the references
	changes *platform.Comparison // the configuration of the base, before and after
}

// same reports whether the merge changed nothing. The order of the objects
// may be another even so: when the two configurations differ in that alone,
// 8.3.27 takes it from the source, whatever the settings say.
func (c *checked) same() bool { return OnlyMoved(c.changes) }

// OnlyMoved reports whether two configurations have the same objects, maybe
// in another order.
func OnlyMoved(c *platform.Comparison) bool {
	return len(changesOf(c, func(string) bool { return true })) == 0
}

// check compares the build with the source, both ways a comparison takes a
// configuration, and with what the base had, was.
func (m *ObjectMerge) check(ctx context.Context, source, was, built string) (*checked, error) {
	m.Say("Сверка сборки: взятое с %s, остальное с прежней %s", m.Source, m.Base)
	c := &checked{}
	narrowed, err := m.checkRoles(ctx, c)
	if err != nil {
		return nil, err
	}
	// The source: by names, as the merge pairs the objects.
	compare := m.Runner.CompareBy
	if !m.whole {
		compare = m.Runner.CompareLight // a push compares its result with git too
	}
	r, err := compare(ctx, m.scratch, "take-verify", built, source, platform.ByNames, false)
	if err != nil {
		return nil, fmt.Errorf("сборка не сравнена с источником: %w", err)
	}
	taken := func(o string) bool {
		return slices.Contains(m.objects, o) && !slices.Contains(narrowed, o)
	}
	if other := changesOf(r, taken); len(other) > 0 {
		if !m.sourceOrder && slices.ContainsFunc(other, moved) {
			return nil, errOrder
		}
		if !m.Clear {
			return nil, refused("собранное не равно источнику:\n%s\n%s", firstLines(other, 40), m.Advice.Parts)
		}
		c.unequal = other
	}
	// The base before: by identifiers, so that an attribute renamed is one.
	if c.changes, err = m.Runner.CompareBy(ctx, m.scratch, "take-changes", was, built, platform.ByIDs, false); err != nil {
		return nil, fmt.Errorf("сборка не сравнена с прежней конфигурацией: %w", err)
	}
	alien := func(o string) bool { return !slices.Contains(m.objects, o) }
	other := changesOf(c.changes, alien)
	if len(other) == 0 {
		return c, nil
	}
	old, err := m.renamed(ctx, c.changes)
	if err != nil {
		return nil, err
	}
	other = changesOf(c.changes, func(o string) bool {
		return alien(o) && !old[o]
	})
	if len(other) > 0 {
		return nil, refused("объединение изменило не только названное:\n%s", firstLines(other, 40))
	}
	return c, nil
}

// renamed are the objects of the changes, under their names of before, that
// the build has under another one. Only the objects taken get a name with a
// merge.
func (m *ObjectMerge) renamed(ctx context.Context, changes *platform.Comparison) (map[string]bool, error) {
	list, err := m.built(ctx)
	if err != nil {
		return nil, err
	}
	has, old := objectIDs(list), map[string]bool{}
	for _, r := range changes.Rows() {
		if name := platform.ObjectName(r.Text); r.Depth == 1 && r.Mark == platform.Changed && isObject(r.Text) && has[name] == "" {
			old[name] = true
		}
	}
	return old, nil
}

// checkRoles finds the rights the roles taken came without and refuses them
// unless told to let them go. It returns the roles that differ from the
// source in those alone.
func (m *ObjectMerge) checkRoles(ctx context.Context, c *checked) (narrowed []string, err error) {
	if c.lost, err = m.lostRights(ctx); err != nil || len(c.lost) == 0 {
		return nil, err
	}
	if !m.Clear && !m.DropRights {
		var objects []string
		for _, l := range c.lost {
			if o := topObject(l.On); !slices.Contains(objects, o) {
				objects = append(objects, o)
			}
		}
		return nil, refused("в роли не войдут права на то, чего в %s нет:\n%s\n%s",
			m.Base, firstLines(lines(c.lost), 40), advise(m.Advice.Rights, objects))
	}
	for role, full := range m.role {
		rights, err := os.ReadFile(rightsFile(m.files, role))
		if err != nil {
			return nil, err
		}
		if Narrowed(role, full, rights, c.lost) {
			narrowed = append(narrowed, role)
		}
	}
	return narrowed, nil
}

// lostRights are the rights of the roles taken that the build does not have
// because it has no such object or part of one, an attribute or a command.
// The Designer drops them without a word, and calls the roles equal when it
// is a part.
func (m *ObjectMerge) lostRights(ctx context.Context) ([]LostRight, error) {
	roles := slices.Sorted(maps.Keys(m.role))
	has := map[string]bool{}
	for _, role := range roles {
		rights, err := os.ReadFile(rightsFile(m.files, role))
		if err != nil {
			return nil, err
		}
		for _, name := range rightsOn(rights) {
			has[name] = true
		}
	}
	var lost []LostRight
	ids, is := map[string]string{}, map[string]bool{} // of the source by the name, of the build
	// An object or a part may have another name in the base: a right on it is
	// there under that one.
	there := func(name string) bool { return has[name] || is[ids[name]] }
	listed := false
	for _, role := range roles {
		for _, name := range rightsOn(m.role[role]) {
			if has[name] || strings.HasPrefix(name, "Configuration.") {
				continue
			}
			if !listed {
				list, err := m.built(ctx)
				if err != nil {
					return nil, err
				}
				walk(list, func(m metadata) {
					has[m.Name], is[m.ID] = true, true
				})
				walk(m.source, func(m metadata) {
					ids[m.Name] = m.ID
				})
				delete(is, "")
				listed = true
			}
			// A standard attribute is there whenever its object is, and is not
			// in the list.
			l := LostRight{Role: role, On: standard.ReplaceAllString(name, "")}
			if top := topObject(name); !there(top) {
				l.On = top
			} else if there(l.On) {
				continue
			}
			if !slices.Contains(lost, l) {
				lost = append(lost, l)
			}
		}
	}
	return lost, nil
}

// standard is the end of a name that is of a standard part of an object:
// Catalog.Товары.StandardAttribute.Code.
var standard = regexp.MustCompile(`\.Standard(Attribute|TabularSection)\..*`)

// built is the list of the objects of the build with their parts.
func (m *ObjectMerge) built(ctx context.Context) ([]metadata, error) {
	if m.whole {
		return readMetadata(filepath.Join(m.files, dumpInfoName))
	}
	return m.dumpInfo(ctx, "built-info")
}

// Narrowed reports whether rights are those a role has in full, less the
// ones lost.
func Narrowed(role string, full, rights []byte, lost []LostRight) bool {
	return sameXML(rightsWithout(full, func(name string) bool {
		return slices.ContainsFunc(lost, func(l LostRight) bool {
			return l.Role == role && (name == l.On || strings.HasPrefix(name, l.On+"."))
		})
	}), rights)
}

// rightsObject is one object in the rights of a role.
var rightsObject = regexp.MustCompile(`(?s)<object>\s*<name>([^<]*)</name>.*?</object>`)

// rightsWithout is the rights of a role without those on what drop picks.
func rightsWithout(rights []byte, drop func(name string) bool) []byte {
	return rightsObject.ReplaceAllFunc(rights, func(item []byte) []byte {
		if drop(string(rightsObject.FindSubmatch(item)[1])) {
			return nil
		}
		return item
	})
}

// rightsOn is what the rights of a role name: objects and their parts.
func rightsOn(rights []byte) []string {
	var names []string
	for _, m := range rightsObject.FindAllSubmatch(rights, -1) {
		names = append(names, string(m[1]))
	}
	return names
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
// property, "Версия - Изменено".
func isObject(text string) bool {
	return strings.Contains(text, ".") && !strings.Contains(text, " ")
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

// objectIDs are the objects of a configuration, by its ConfigDumpInfo.xml:
// their full names with their identifiers.
func objectIDs(list []metadata) map[string]string {
	objects := map[string]string{}
	for _, m := range list {
		if strings.Count(m.Name, ".") == 1 && !strings.HasPrefix(m.Name, "Configuration.") {
			objects[m.Name] = m.ID
		}
	}
	return objects
}

// walk calls do for each of the list and for all their parts.
func walk(list []metadata, do func(metadata)) {
	for _, m := range list {
		do(m)
		walk(m.Parts, do)
	}
}
