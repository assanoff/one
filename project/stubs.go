// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A build (merge.go) needs the whole tree loaded from XML only for what
// Configuration.xml says of the objects already there. When it says nothing
// but new objects, the second configuration is made of them alone: each a
// stub, a name with its identifiers, which a merge puts into its place. The
// content comes with the files of the plan right after it, as it does anyway.
// For a configuration of 78 thousand files that saves half an hour.

// errStubs is a build of stubs that did not come out: one of the whole tree
// still may.
var errStubs = errors.New("новые объекты отдельно от остальных не собираются")

// fresh are the objects the plan adds, none if that is not all
// Configuration.xml of the tree has over the one of the base. last tells
// whether they are the last of their kinds, where a merge puts them.
func (p *Project) fresh(pl *Plan) (added []mdObject, last bool) {
	if !pl.root || len(pl.Deleted) > 0 {
		return nil, false
	}
	base, work := p.snapDir("files"), p.Root
	_, had, errBase := readConfiguration(base)
	_, has, errWork := readConfiguration(work)
	was, errWas := withoutObjects(base)
	now, errNow := withoutObjects(work)
	if errors.Join(errBase, errWork, errWas, errNow) != nil || !bytes.Equal(was, now) {
		return nil, false
	}
	old := known(had)
	for _, o := range has {
		if !old[o] {
			added = append(added, o)
		}
	}
	for _, o := range added {
		kind := func(other mdObject) bool { return other.Kind != o.Kind }
		want := slices.DeleteFunc(slices.Concat(had, added), kind)
		if !slices.Equal(want, slices.DeleteFunc(slices.Clone(has), kind)) {
			return added, false
		}
	}
	return added, true
}

// withoutObjects is the Configuration.xml in root with the list of the
// objects cut out.
func withoutObjects(root string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(root, "Configuration.xml"))
	if err != nil {
		return nil, err
	}
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	before, rest, _ := bytes.Cut(data, []byte("<ChildObjects>"))
	_, after, _ := bytes.Cut(rest, []byte("</ChildObjects>"))
	return slices.Concat(before, after), nil
}

// ownText are the kinds the platform does not take for a name alone: a
// register has to have a dimension, a scheduled job a method, a template the
// type of its content. They come with the text they have, and what it names
// with them as stubs.
var ownText = map[string]bool{
	"InformationRegister": true, "AccumulationRegister": true, "AccountingRegister": true, "CalculationRegister": true,
	"FunctionalOption": true, "FunctionalOptionsParameter": true, "CommonCommand": true, "ScheduledJob": true,
	"EventSubscription": true, "HTTPService": true, "WebService": true, "DocumentJournal": true, "BusinessProcess": true,
	"CommonTemplate": true, "XDTOPackage": true, "WSReference": true,
}

var (
	// apart is what lies in files of its own or names them: a form, a
	// template, a command with its module. A template of a URL has a slash.
	apart = regexp.MustCompile(`(?s)<\w*(?:Form|Template)>[\p{L}\d_.]*</\w+>|<Command uuid=.*?</Command>`)
	// naming is a name of an object or of its type: Catalog.X, CatalogRef.X.
	naming = regexp.MustCompile(`([A-Z][A-Za-z]+)\.([\p{L}\d_]+)`)
	// record is a register a document writes into.
	record = regexp.MustCompile(`<xr:Item[^>]*>(\w+)\.([^<]+)</xr:Item>`)
	// plain are the properties of a configuration that name no objects but
	// the language.
	plain = regexp.MustCompile(`<(?:Name|\w*CompatibilityMode|DefaultRunMode|ScriptVariant|DefaultLanguage|\w*UseMode|` +
		`DataLockControlMode|ObjectAutonumerationMode)>[^<]*</\w+>`)
)

// writeStubs makes in dir a configuration of the objects added and returns
// all that are in it: the languages and what the added ones name besides.
func (p *Project) writeStubs(dir string, pl *Plan, added []mdObject) ([]mdObject, error) {
	_, all, err := readConfiguration(p.Root)
	if err != nil {
		return nil, err
	}
	texts, names := map[mdObject]string{}, known(all)
	read := func(o mdObject) (string, error) {
		data, err := os.ReadFile(objectFile(p.Root, o))
		return string(data), err
	}
	for _, o := range all {
		if o.Kind == "Language" {
			if texts[o], err = read(o); err != nil {
				return nil, err
			}
		}
	}
	for _, o := range added {
		text, err := read(o)
		if err != nil {
			return nil, err
		}
		if err := copyContent(dir, p.Root, o, names); err != nil {
			return nil, err
		}
		if !ownText[o.Kind] {
			texts[o] = stub(text, o.Name)
			continue
		}
		texts[o] = apart.ReplaceAllString(text, "")
		for _, named := range objectsIn(texts[o], names) {
			if _, had := texts[named]; had || slices.Contains(added, named) {
				continue
			}
			text, err := read(named)
			if err != nil {
				return nil, err
			}
			texts[named] = stub(text, named.Name)
		}
	}
	if err := p.recorders(pl, added, texts); err != nil {
		return nil, err
	}
	conf, err := os.ReadFile(filepath.Join(p.Root, "Configuration.xml"))
	if err != nil {
		return nil, err
	}
	before, rest, _ := strings.Cut(string(conf), "<Properties>")
	properties, _, _ := strings.Cut(rest, "</Properties>")
	_, after, _ := strings.Cut(rest, "</ChildObjects>")
	var list strings.Builder
	var objects []mdObject
	for _, o := range all {
		text, ok := texts[o]
		if !ok {
			continue
		}
		objects = append(objects, o)
		list.WriteString("<" + o.Kind + ">" + o.Name + "</" + o.Kind + ">")
		if err := writeFile(objectFile(dir, o), text); err != nil {
			return nil, err
		}
	}
	return objects, writeFile(filepath.Join(dir, "Configuration.xml"), before+
		"<Properties>"+strings.Join(plain.FindAllString(properties, -1), "")+"</Properties>"+
		"<ChildObjects>"+list.String()+"</ChildObjects>"+after)
}

// recorders adds to texts the documents that write into the registers added,
// stubs with nothing but that: the platform takes no such register without a
// document. One that writes into a new register is in the plan itself.
func (p *Project) recorders(pl *Plan, added []mdObject, texts map[mdObject]string) error {
	for _, f := range pl.Files {
		name, ok := strings.CutPrefix(strings.TrimSuffix(f, ".xml"), "Documents/")
		if !ok || strings.Contains(name, "/") {
			continue
		}
		doc := mdObject{Kind: "Document", Name: name}
		data, err := os.ReadFile(objectFile(p.Root, doc))
		if err != nil {
			return err
		}
		text := string(data)
		_, rest, _ := strings.Cut(text, "<RegisterRecords>")
		records, _, _ := strings.Cut(rest, "</RegisterRecords>")
		var into strings.Builder
		for _, r := range record.FindAllStringSubmatch(records, -1) {
			if slices.Contains(added, mdObject{Kind: r[1], Name: r[2]}) {
				into.WriteString(r[0])
			}
		}
		if into.Len() > 0 {
			texts[doc] = strings.Replace(stub(text, name), "</Properties>",
				"<RegisterRecords>"+into.String()+"</RegisterRecords></Properties>", 1)
		}
	}
	return nil
}

// stubSettings makes in dir the configuration of the objects added and gives
// the file for /MergeCfg -Settings that takes them from it.
func (p *Project) stubSettings(dir string, pl *Plan, added []mdObject) ([]byte, error) {
	objects, err := p.writeStubs(dir, pl, added)
	if err != nil {
		return nil, err
	}
	name, _, err := readConfiguration(dir)
	return settingsXML(name, objects, known(added), false, true), err
}

// copyContent copies what an object keeps in its Ext: modules, a picture, a
// help. A partial load over an object that has none loses what it brings, and
// says nothing. A file that names objects, as the rights of a role do, stays.
func copyContent(to, from string, o mdObject, names map[mdObject]bool) error {
	ext := strings.TrimSuffix(objectFile(from, o), ".xml")
	return filepath.WalkDir(filepath.Join(ext, "Ext"), func(path string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil || d.IsDir():
			return err
		}
		if filepath.Ext(path) == ".xml" {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if len(objectsIn(string(data), names)) > 0 {
				return nil
			}
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		return copyFile(filepath.Join(to, rel), path)
	})
}

// stub is the XML of an object with nothing but its name and identifiers.
func stub(text, name string) string {
	before, rest, _ := strings.Cut(text, "<Properties>")
	_, after, _ := strings.Cut(rest, "</Properties>") // the first is its own
	if i := strings.Index(after, "<ChildObjects>"); i >= 0 {
		after = after[:i] + "<ChildObjects/>" + after[strings.LastIndex(after, "</ChildObjects>")+len("</ChildObjects>"):]
	}
	return before + "<Properties><Name>" + name + "</Name></Properties>" + after
}

func known(objects []mdObject) map[mdObject]bool {
	set := make(map[mdObject]bool, len(objects))
	for _, o := range objects {
		set[o] = true
	}
	return set
}

// objectsIn are those of the objects in names the text names, itself or by a
// type.
func objectsIn(text string, names map[mdObject]bool) []mdObject {
	var found []mdObject
	seen := map[mdObject]bool{}
	for _, m := range naming.FindAllStringSubmatch(text, -1) {
		for end := len(m[1]); end > 0; end-- { // CatalogRef: Catalog
			o := mdObject{Kind: m[1][:end], Name: m[2]}
			if !names[o] {
				continue
			}
			if !seen[o] {
				found = append(found, o)
			}
			seen[o] = true
			break
		}
	}
	return found
}

func objectFile(root string, o mdObject) string {
	return filepath.Join(root, filepath.FromSlash(objectPath(o.Kind+"."+o.Name))+".xml")
}

func writeFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}
