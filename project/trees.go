// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

// ConfigDiff are the configuration files that differ between two trees.
func ConfigDiff(ctx context.Context, s *git.Repo, a, b string) ([]string, error) {
	lines, err := s.Lines(ctx, "diff", "--no-renames", "--name-only", a, b)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(lines, func(l string) bool {
		return !IsConfigPath(l)
	}), nil
}

// Changed maps the configuration files that differ between two trees or
// commits to their blobs in a, "" for a file only b has.
func Changed(ctx context.Context, s *git.Repo, a, b string) (map[string]string, error) {
	lines, err := s.Lines(ctx, "diff", "--no-renames", "--raw", "--no-abbrev", a, b)
	if err != nil {
		return nil, err
	}
	was := make(map[string]string, len(lines))
	for _, l := range lines {
		// :<mode> <mode> <blob in a> <blob in b> <status> TAB <path>
		meta, path, ok := strings.Cut(l, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 5 && IsConfigPath(path) {
			was[path] = f[2]
			if strings.Trim(f[2], "0") == "" {
				was[path] = ""
			}
		}
	}
	return was, nil
}

// LsTree maps the paths of a tree, or only those given, to their blobs.
func LsTree(ctx context.Context, s *git.Repo, rev string, paths ...string) (map[string]string, error) {
	lines, err := s.Lines(ctx, append([]string{"ls-tree", "-r", "--full-tree", rev, "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(lines))
	for _, l := range lines {
		// <mode> SP <type> SP <object> TAB <path>
		meta, path, ok := strings.Cut(l, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 3 {
			m[path] = f[2]
		}
	}
	return m, nil
}

// Noise reports whether two blobs of the file f say the same in other
// words, which is not an edit: in XML only, for in a module the order of
// lines is the code. The platform writes some elements in an order of its
// own (unordered), and what it once read from XML in other words than what
// was made in the Designer (plainXML).
func Noise(ctx context.Context, s *git.Repo, f, a, b string) bool {
	if a == "" || b == "" || !strings.HasSuffix(f, ".xml") {
		return false
	}
	da, errA := s.Bytes(ctx, "cat-file", "blob", a)
	db, errB := s.Bytes(ctx, "cat-file", "blob", b)
	return errA == nil && errB == nil && SameFile(f, da, db)
}

// SameFile is Noise of two texts of the file f, equal ones too.
func SameFile(f string, a, b []byte) bool {
	return bytes.Equal(a, b) || strings.HasSuffix(f, ".xml") && sameXML(plainXML(a), plainXML(b))
}

// spelledOut are the standard attributes in the file of an object: a dump has
// them when somebody has changed one, a merge writes them all into an object
// new to the base. Those of the standard tabular sections of an account chart
// (xr:StandardAttributes) are not here: whether the Designer sees all of
// their changes was not tried.
var spelledOut = regexp.MustCompile(`(?s)<StandardAttributes>.*?</StandardAttributes>`)

// SpellsOut reports whether the file of an object has them.
func SpellsOut(text []byte) bool { return spelledOut.Match(text) }

// SameButSpelledOut reports whether two texts of the file of an object are
// the same but for them. Whether they say anything only the Designer can
// tell.
func SameButSpelledOut(a, b []byte) bool {
	return sameXML(spelledOut.ReplaceAll(a, nil), spelledOut.ReplaceAll(b, nil))
}

// Versions are the blobs path had in HEAD's history, the newest first.
func Versions(ctx context.Context, s *git.Repo, path string) ([]string, error) {
	lines, err := s.Lines(ctx, "log", "--format=", "--raw", "--no-abbrev", "--no-renames", "HEAD", "--", path)
	if err != nil {
		return nil, err
	}
	var blobs []string
	for _, l := range lines { // :100644 100644 <before> <after> M	path
		if f := strings.Fields(l); len(f) > 4 && !slices.Contains(blobs, f[3]) {
			blobs = append(blobs, f[3])
		}
	}
	return blobs, nil
}

// unordered are the elements whose order means nothing: in whatever order
// they are loaded from XML, 8.3.27 dumps them in its own. The end of the
// path to an element. Anywhere else (values of an enumeration, attributes,
// commands, items of a form, objects of the configuration) the platform
// keeps the order, and users see it: another order is an edit.
var unordered = []string{
	"Rights/object", "Rights/restrictionTemplate",
	"object/right", "right/restrictionByCondition", "restrictionByCondition/field",
	"Type/Type", "Type/TypeSet", "valueType/Type", "valueType/TypeSet",
	"CommandParameterType/Type",
	"EventSubscription/Properties/Source/Type", "EventSubscription/Properties/Source/TypeSet",
	"InternalInfo/GeneratedType", "InternalInfo/ContainedObject",
	"StandardAttributes/StandardAttribute",
	"Document/Properties/RegisterRecords/Item",
	"CommonAttribute/Properties/Content/Item",
	"ExchangePlanContent/Item",
	"CalculationTypePredefinedItems/Item",
	"UsedMobileApplicationFunctionalities/functionality",
	"ClientApplicationInterface/panelDef", "Style/Item",
	"Events/Event", "CommandSet/ExcludedCommand",
	"UseAlways/Field", "Save/Field", "Columns/AdditionalColumns",
	"appearance/item", "appearance/item/item", "outputParameters/item", "AppearanceTemplate/item",
	// A spreadsheet: rows, columns and areas have their numbers inside.
	"document/rowsItem", "columns/columnsItem", "document/namedItem",
	"document/merge", "document/verticalUnmerge", "document/horizontalUnmerge",
}

// sameXML compares two XML files without the indentation and the order of
// the unordered elements. A value that went to another parent, a right to
// another object, is a difference. A file that cannot be read is the same
// as none.
func sameXML(a, b []byte) bool {
	ca, errA := canonical(a)
	cb, errB := canonical(b)
	return errA == nil && errB == nil && ca == cb
}

// canonical is the XML with the unordered elements of every parent sorted,
// after the others, and the blanks between elements dropped.
func canonical(data []byte) (string, error) {
	type element struct {
		path, attr   string
		text         strings.Builder
		kept, sorted []string
	}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	stack := []*element{{}}
	for {
		token, err := d.Token()
		top := stack[len(stack)-1]
		if errors.Is(err, io.EOF) {
			if len(top.kept) != 1 || strings.TrimSpace(top.text.String()) != "" {
				return "", errors.New("not an XML document")
			}
			return top.kept[0], nil
		}
		if err != nil {
			return "", err
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			for _, a := range t.Attr {
				if name == "PredefinedData" && a.Name.Local == "type" {
					name = a.Value // of accounts, of calculation types: not ordered alike
				}
			}
			stack = append(stack, &element{path: top.path + "/" + name, attr: fmt.Sprintf("%s %q", t.Name.Space, t.Attr)})
		case xml.CharData:
			top.text.Write(t)
		case xml.EndElement:
			text := top.text.String()
			if len(top.kept)+len(top.sorted) > 0 {
				text = strings.TrimSpace(text)
			}
			slices.Sort(top.sorted)
			one := fmt.Sprintf("<%s %s %q %s%s>", path.Base(top.path), top.attr, text,
				strings.Join(top.kept, ""), strings.Join(top.sorted, ""))
			stack = stack[:len(stack)-1]
			parent := stack[len(stack)-1]
			if slices.ContainsFunc(unordered, func(end string) bool {
				return strings.HasSuffix(top.path, "/"+end)
			}) {
				parent.sorted = append(parent.sorted, one)
			} else {
				parent.kept = append(parent.kept, one)
			}
		}
	}
}

// silent are the lines 8.3.27 writes or leaves out for the same thing: no
// types of extra dimensions of a predefined account, the default font of a
// title, and the reference of a dynamic list named twice, ~List.Ссылка
// beside List.Ref.
var silent = regexp.MustCompile(`(?m)^[ \t]*(?:<ExtDimensionTypes/>|<TitleFont kind="AutoFont"/>|` +
	`<Field>~[^.<]+\.Ссылка</Field>)\r?\n`)

// sameRows are equal rows of a spreadsheet written as one: from index to
// indexTo.
var sameRows = regexp.MustCompile(`(<rowsItem>\s*<index>)(\d+)(</index>\s*)<indexTo>(\d+)</indexTo>\s*((?s:.*?)</rowsItem>)`)

// plainXML is the text without the silent lines and with every row of a
// spreadsheet on its own.
func plainXML(data []byte) []byte {
	data = silent.ReplaceAll(data, nil)
	return sameRows.ReplaceAllFunc(data, func(item []byte) []byte {
		m := sameRows.FindSubmatch(item)
		from, errA := strconv.Atoi(string(m[2]))
		to, errB := strconv.Atoi(string(m[4]))
		if errA != nil || errB != nil || to-from > 1<<16 {
			return item
		}
		var rows [][]byte
		for n := from; n <= to; n++ {
			rows = append(rows, fmt.Appendf(nil, "%s%d%s%s", m[1], n, m[3], m[5]))
		}
		return bytes.Join(rows, []byte("\n"))
	})
}

// OlderVersion is the commit of HEAD's history whose version of path is
// blob, described; "" when git never had it. A base or a .cf with such a
// version lost an edit (an old .cf over it); one git never had is a new
// edit, made past git.
func OlderVersion(ctx context.Context, s *git.Repo, path, blob string) (string, error) {
	if blob == "" {
		return "", nil
	}
	revs, err := s.Lines(ctx, "rev-list", "HEAD", "--", path)
	if err != nil {
		return "", err
	}
	for _, rev := range revs {
		b, err := s.Run(ctx, "rev-parse", "-q", "--verify", rev+":"+path)
		if err == nil && strings.TrimSpace(b) == blob {
			return s.Describe(ctx, rev)
		}
	}
	return "", nil
}

// childObjects is the list of the objects in Configuration.xml.
var childObjects = regexp.MustCompile(`(?s)<ChildObjects>.*</ChildObjects>`)

// sortedObjects is Configuration.xml with the lines of the objects sorted.
func sortedObjects(doc []byte) []byte {
	return childObjects.ReplaceAllFunc(doc, func(list []byte) []byte {
		lines := strings.Fields(strings.ReplaceAll(string(list), "><", ">\n<"))
		slices.Sort(lines[1 : len(lines)-1])
		return []byte(strings.Join(lines, "\n"))
	})
}

// OnlyOrder reports whether two Configuration.xml differ, and in the order of
// the objects alone.
func OnlyOrder(a, b []byte) bool {
	return !sameXML(a, b) && sameXML(sortedObjects(a), sortedObjects(b))
}

// Had reports whether git ever had this version of path, blob, in HEAD's
// history: the same, or the same in other words (Noise). Configuration.xml
// is taken by its parts, whatever the order of the objects in it. A file that
// is not there, blob "", git had not.
func Had(ctx context.Context, s *git.Repo, path, blob string) (bool, error) {
	if blob == "" {
		return false, nil
	}
	revs, err := s.Lines(ctx, "rev-list", "HEAD", "--", path)
	if err != nil {
		return false, err
	}
	var parts *rootParts
	if path == "Configuration.xml" {
		data, err := s.Bytes(ctx, "cat-file", "blob", blob)
		if err != nil {
			return false, err
		}
		if parts, err = parseRoot(data); err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
	}
	for _, rev := range revs {
		b, err := s.Run(ctx, "rev-parse", "-q", "--verify", rev+":"+path)
		if err != nil {
			continue // deleted by that commit
		}
		b = strings.TrimSpace(b)
		if b == blob || Noise(ctx, s, path, b, blob) {
			return true, nil
		}
		if parts == nil {
			continue
		}
		data, err := s.Bytes(ctx, "cat-file", "blob", b)
		if err != nil {
			return false, err
		}
		if was, err := parseRoot(data); err == nil && parts.seen(was) {
			return true, nil
		}
	}
	return false, nil
}

// rootParts is Configuration.xml taken apart: its properties and its
// objects. A merge takes single objects into a base and puts new ones at the
// end, and the Configuration.xml of the base is then no version git had, but
// the version before with new objects in it: nobody edited it.
type rootParts struct {
	props    map[string]string // by the name; seen deletes from it
	children map[string]bool   // Catalog.Товары, those not seen yet
}

func parseRoot(data []byte) (*rootParts, error) {
	type part struct {
		XMLName xml.Name
		Inner   string `xml:",innerxml"`
	}
	var doc struct {
		Configuration *struct {
			Properties struct {
				List []part `xml:",any"`
			}
			ChildObjects struct {
				List []part `xml:",any"`
			}
		}
	}
	if err := xml.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &doc); err != nil {
		return nil, err
	}
	if doc.Configuration == nil {
		return nil, errors.New("нет элемента Configuration")
	}
	r := &rootParts{props: map[string]string{}, children: map[string]bool{}}
	for _, p := range doc.Configuration.Properties.List {
		name := p.XMLName.Local
		text, err := canonical([]byte("<" + name + ">" + p.Inner + "</" + name + ">"))
		if err != nil {
			return nil, err
		}
		r.props[name] = text
	}
	for _, p := range doc.Configuration.ChildObjects.List {
		r.children[p.XMLName.Local+"."+strings.TrimSpace(p.Inner)] = true
	}
	return r, nil
}

// seen marks what of r the version was has too, and reports whether all of r
// is seen by now: every property with its value and every object.
func (r *rootParts) seen(was *rootParts) bool {
	for name, text := range r.props {
		if v, ok := was.props[name]; ok && v == text {
			delete(r.props, name)
		}
	}
	for o := range was.children {
		delete(r.children, o)
	}
	return len(r.props)+len(r.children) == 0
}

// configurationParts are the parts of Configuration.xml a rootParts has.
var configurationParts = regexp.MustCompile(`(?s)<Properties>.*?</Properties>|<ChildObjects>.*</ChildObjects>`)

// Mixed reports whether a Configuration.xml is made of two versions of git:
// every property is as in one of them, every object is in one of them, and
// none that both have is missing. A base some objects of a commit were
// delivered to has such a one, and nobody edited it.
func Mixed(text, a, b []byte) (bool, error) {
	var parts [3]*rootParts
	var rest [3][]byte
	for i, version := range [][]byte{text, a, b} {
		var err error
		if parts[i], err = parseRoot(version); err != nil {
			return false, fmt.Errorf("состав конфигурации не разобран: %w", err)
		}
		rest[i] = configurationParts.ReplaceAll(version, nil)
	}
	has, one, two := parts[0], parts[1], parts[2]
	for name, text := range has.props {
		if one.props[name] != text && two.props[name] != text {
			return false, nil
		}
	}
	for name := range one.props {
		if _, ok := has.props[name]; !ok && two.props[name] != "" {
			return false, nil
		}
	}
	for o := range has.children {
		if !one.children[o] && !two.children[o] {
			return false, nil
		}
	}
	for o := range one.children {
		if two.children[o] && !has.children[o] {
			return false, nil
		}
	}
	return sameXML(rest[0], rest[1]) || sameXML(rest[0], rest[2]), nil
}

// listed is a line of the objects in Configuration.xml, or of the forms and
// templates in the file of an object.
var listed = regexp.MustCompile(`(\s*)<(\w+)>([^<>\s]+)</(\w+)>`)

// Listed are the objects Configuration.xml lists, Catalog.Товары, in its
// order, each with the file of the object, Catalogs/Товары.xml.
func Listed(root []byte) (objects []string, files map[string]string) {
	files = map[string]string{}
	for _, m := range listed.FindAllSubmatch(childObjects.Find(root), -1) {
		o := string(m[2]) + "." + string(m[3])
		objects, files[o] = append(objects, o), objectPath(o)+".xml"
	}
	return objects, files
}

// Without is Configuration.xml with these objects off its list.
func Without(root []byte, objects []string) []byte {
	if len(objects) == 0 {
		return root
	}
	return childObjects.ReplaceAllFunc(root, func(list []byte) []byte {
		return listed.ReplaceAllFunc(list, func(line []byte) []byte {
			if m := listed.FindSubmatch(line); slices.Contains(objects, string(m[2])+"."+string(m[3])) {
				return nil
			}
			return line
		})
	})
}

// With is Configuration.xml with these objects of another one put on its
// list, each after the one it follows there.
func With(root, other []byte, objects []string) []byte {
	order, _ := Listed(other)
	return childObjects.ReplaceAllFunc(root, func(list []byte) []byte {
		for i, o := range order {
			if !slices.Contains(objects, o) {
				continue
			}
			kind, name, _ := strings.Cut(o, ".")
			line := "<" + kind + ">" + name + "</" + kind + ">"
			lines := listed.FindAllSubmatchIndex(list, -1)
			at, space := len("<ChildObjects>"), ""
			if len(lines) > 0 {
				space = string(list[lines[0][2]:lines[0][3]])
			}
			for _, prev := range slices.Backward(order[:i]) {
				n := slices.IndexFunc(lines, func(l []int) bool {
					return string(list[l[4]:l[5]])+"."+string(list[l[6]:l[7]]) == prev
				})
				if n >= 0 {
					at = lines[n][1]
					break
				}
			}
			list = slices.Concat(list[:at], []byte(space+line), list[at:])
		}
		return list
	})
}

// Deleted are the files the commits after from up to to deleted.
func Deleted(ctx context.Context, s *git.Repo, from, to string) (map[string]bool, error) {
	deleted := map[string]bool{}
	if from == to {
		return deleted, nil
	}
	lines, err := s.Lines(ctx, "log", "--format=", "--name-only", "--no-renames", "--diff-filter=D",
		"--diff-merges=first-parent", from+".."+to)
	for _, l := range lines {
		deleted[l] = true
	}
	return deleted, err
}

// EverDeleted reports whether a commit of HEAD's history deleted the file.
func EverDeleted(ctx context.Context, s *git.Repo, path string) (bool, error) {
	out, err := s.Run(ctx, "log", "-1", "--format=%H", "--no-renames", "--diff-filter=D", "HEAD", "--", path)
	return strings.TrimSpace(out) != "", err
}

// WriteTree adds the snapshot's whole tree to its index, ConfigDumpInfo.xml
// left out, and returns the tree object of it.
func WriteTree(ctx context.Context, s *git.Repo) (string, error) {
	if _, err := s.Run(ctx, "add", "-A", "--", ".", ":(exclude)"+dumpInfoName); err != nil {
		return "", err
	}
	out, err := s.Run(ctx, "write-tree")
	return strings.TrimSpace(out), err
}

// Dump makes dir the files of the configuration conn holds. Once dir has a
// dump, only what has changed since is dumped: the platform tells the versions
// of everything in seconds, and what has another one is dumped by its name.
// -update should do the same, yet it dumps a big configuration anew for one
// more attribute. It is left for what has gone or has another name: then files
// change whose versions do not, such as the rights of a role, and everything
// has to be dumped. So it has for a platform with a new format of the files.
func Dump(ctx context.Context, r *platform.Runner, conn platform.Conn, step, dir string) error {
	dump := func(step, to string, how ...string) error {
		_, err := r.Designer(ctx, conn, step, append([]string{"/DumpConfigToFiles", to, "-Format", "Hierarchical"}, how...)...)
		return err
	}
	own := filepath.Join(dir, dumpInfoName)
	if _, err := os.Stat(own); err != nil || r.Preview {
		return dump(step, dir)
	}
	tmp, err := os.MkdirTemp("", "one-dump-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // a temporary folder
	if err := dump(step, tmp, "-configDumpInfoOnly"); err != nil {
		return err
	}
	now := filepath.Join(tmp, dumpInfoName)
	names, listed, err := changedSince(own, now)
	switch {
	case err != nil:
		return err
	case !listed:
		return dump("dump-all", dir, "-update", "-force")
	case len(names) > 0:
		list := filepath.Join(tmp, "list.txt")
		if err := writeList(list, names); err != nil {
			return err
		}
		if err := dump("dump-list", dir, "-listFile", list); err != nil {
			return err
		}
	}
	return copyFile(own, now)
}
