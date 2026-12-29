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
)

// ConfigDiff are the configuration files that differ between two trees.
func ConfigDiff(ctx context.Context, s *git.Repo, a, b string) ([]string, error) {
	lines, err := s.Lines(ctx, "diff", "--no-renames", "--name-only", a, b)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(lines, func(l string) bool {
		return !isConfigPath(l)
	}), nil
}

// LsTree maps the paths of a tree to their blobs.
func LsTree(ctx context.Context, s *git.Repo, rev string) (map[string]string, error) {
	lines, err := s.Lines(ctx, "ls-tree", "-r", "--full-tree", rev)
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
	return errA == nil && errB == nil && sameXML(plainXML(da), plainXML(db))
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

// onlyOrder reports whether two Configuration.xml differ, and in the order of
// the objects alone.
func onlyOrder(a, b []byte) bool {
	return !sameXML(a, b) && sameXML(sortedObjects(a), sortedObjects(b))
}

// Reordered is onlyOrder of two blobs of Configuration.xml.
func Reordered(ctx context.Context, s *git.Repo, a, b string) (bool, error) {
	if a == "" || b == "" || a == b {
		return false, nil
	}
	da, errA := s.Bytes(ctx, "cat-file", "blob", a)
	db, errB := s.Bytes(ctx, "cat-file", "blob", b)
	return onlyOrder(da, db), errors.Join(errA, errB)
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

// WriteTree adds the snapshot's whole tree to its index, ConfigDumpInfo.xml
// left out, and returns the tree object of it.
func WriteTree(ctx context.Context, s *git.Repo) (string, error) {
	if _, err := s.Run(ctx, "add", "-A", "--", ".", ":(exclude)"+dumpInfoName); err != nil {
		return "", err
	}
	out, err := s.Run(ctx, "write-tree")
	return strings.TrimSpace(out), err
}

// DumpToFiles are the Designer options that dump the configuration into
// dir: only the objects changed since the last dump (update) when dir
// holds one.
func DumpToFiles(dir string) (opts []string, update bool) {
	opts = []string{"/DumpConfigToFiles", dir, "-Format", "Hierarchical"}
	if _, err := os.Stat(filepath.Join(dir, dumpInfoName)); err == nil {
		return append(opts, "-update", "-force"), true
	}
	return opts, false
}
