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
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

// With Configuration.xml in the list a load from XML, a partial one too,
// reads every file of the tree, and 8.3.27 rewrites what it reads: roles
// get rights git does not have (InteractiveDeleteMarked -> Update, Edit).
// A new object, a deleted one, a property of the configuration cannot come
// without Configuration.xml. Such a change is built in a scratch base:
//
//  1. the tree is loaded from XML there and dumped into second.cf, its
//     roles widened; of new objects alone only stubs are (stubs.go);
//  2. the configuration of the project's base is loaded in its place, and
//     second.cf is merged into it by settings that name every object: the
//     changed ones are taken, all the rest is left alone;
//  3. the changed objects are loaded over it from XML, without
//     Configuration.xml: a merge writes some of them in other words;
//  4. what came out is dumped into the snapshot of the base (fact.go) and
//     compared with the tree.
//
// Only a build equal to the tree goes into the project's base, as a .cf. A
// role read from XML can be widened itself, so changed roles are built the
// same way, by the steps 3 and 4 alone.

// mergeAsked is the reason of a plan built in a scratch base only because
// it was asked for.
const mergeAsked = "задан --merge"

// deployMerge builds the plan in a scratch base and loads the .cf of it
// into the base of the project, which nothing changes before that.
func (p *Project) deployMerge(ctx context.Context, pl *Plan) error {
	why := pl.Merge
	if why != mergeAsked {
		why += ". Прямая загрузка из XML могла бы расширить права ролей"
	}
	p.Say("Правка собирается в служебной базе: %s", why)
	p.planned("В сборке", pl)
	dir := p.oneDir("merge")
	if !p.Preview {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		defer os.RemoveAll(dir) //nolint:errcheck // the next build clears it
	}
	cf, err := p.build(ctx, pl, dir)
	if err != nil {
		return fmt.Errorf("%w\nбаза %s не изменена", err, p.Base.Name)
	}
	if err := p.LoadCfg(ctx, cf, false); err != nil || p.Preview {
		return err
	}
	return p.saveSnapshot()
}

// saveSnapshot remembers that the files of the project match the base, once
// the snapshot is them both: nothing differs, or a build is loaded into the
// base, and a .cf keeps the versions of objects.
func (p *Project) saveSnapshot() error {
	if err := p.SaveState(); err != nil {
		return err
	}
	versions, err := os.ReadFile(p.snapDir("files", dumpInfoName))
	if err != nil {
		return err
	}
	return fileflow.ReplaceBytes(p.state().dumpInfo(), versions, 0o644)
}

// build makes in dir the .cf of the project's base with the plan in it,
// equal to the working tree.
func (p *Project) build(ctx context.Context, pl *Plan, dir string) (string, error) {
	switch added, last := p.fresh(pl); {
	case len(added) > 0 && !last:
		p.Say("Быстрее, если новый объект в Configuration.xml последний среди своего вида")
	case len(added) > 0:
		cf, err := p.buildOf(ctx, pl, added, filepath.Join(dir, "stubs"))
		if !errors.Is(err, errStubs) || ctx.Err() != nil {
			return cf, err
		}
		p.Say("Собирается из всех файлов проекта: %v", err)
	}
	return p.buildOf(ctx, pl, nil, filepath.Join(dir, "tree"))
}

// buildOf is build with a second configuration of the objects added alone, or
// with none of them, of the whole tree.
func (p *Project) buildOf(ctx context.Context, pl *Plan, added []mdObject, dir string) (string, error) {
	if !p.Preview {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	scratch := platform.Conn{File: filepath.Join(dir, "base")}
	baseCF, second, built := filepath.Join(dir, "base.cf"), filepath.Join(dir, "second.cf"), filepath.Join(dir, "build.cf")
	settings, list := filepath.Join(dir, "settings.xml"), filepath.Join(dir, "load-list.txt")
	merging := pl.root || len(pl.Deleted) > 0
	tree := []string{"/LoadConfigFromFiles", winPath(p.Root), "-Format", "Hierarchical"}
	type step struct {
		conn platform.Conn
		name string
		opts []string
	}
	first, stubs := step{scratch, "merge-tree", tree}, filepath.Join(dir, "second")
	if len(added) > 0 {
		first = step{scratch, "merge-stubs", []string{tree[0], stubs, tree[2], tree[3]}}
	}
	if merging && !p.Preview {
		data, err := p.mergeSettings(pl)
		if err == nil && len(added) > 0 {
			data, err = p.stubSettings(stubs, pl, added)
		}
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(settings, data, 0o644); err != nil {
			return "", err
		}
	}
	if _, err := p.Runner.CreateInfobase(ctx, scratch.File, ""); err != nil {
		return "", fmt.Errorf("служебная база не создана: %w", err)
	}
	var steps []step
	if merging {
		steps = append(steps, first, step{scratch, "merge-second", []string{"/DumpCfg", second}})
	}
	steps = append(steps,
		step{p.Conn, "merge-from", []string{"/DumpCfg", baseCF}},
		step{scratch, "merge-to", []string{"/LoadCfg", baseCF}})
	if merging {
		steps = append(steps, step{scratch, "merge", []string{
			"/MergeCfg", second, "-Settings", settings, "-ClearUnresolvedRefs", "-force",
		}})
	}
	if len(pl.Files) > 0 {
		if err := p.loadList(list, pl.Files); err != nil {
			return "", err
		}
		steps = append(steps, step{scratch, "merge-objects", append(slices.Clone(tree), "-listFile", list, "-partial")})
	}
	for _, s := range steps {
		r := *p.Runner
		tried := len(added) > 0 && slices.Contains([]string{first.name, "merge", "merge-objects"}, s.name)
		r.NoLog = r.NoLog || tried // nothing is wrong: the other way is left
		_, err := r.Designer(ctx, s.conn, s.name, s.opts...)
		switch {
		case err != nil && tried:
			return "", fmt.Errorf("%w (%w)", errStubs, err)
		case err != nil:
			return "", fmt.Errorf("правка не собрана: %w", err)
		}
	}
	files := p.snapDir("files")
	if err := Dump(ctx, p.Runner, scratch, "merge-dump", files); err != nil {
		if !p.Preview {
			_ = os.RemoveAll(files) // broken halfway, as in trees
		}
		return "", fmt.Errorf("сборка не выгружена: %w", err)
	}
	if !p.Preview {
		paths, err := p.buildDiff(ctx)
		switch {
		case err != nil:
			return "", err
		case len(added) > 0 && len(paths) > 0:
			return "", fmt.Errorf("%w (отличаются %s)", errStubs, strings.Join(paths, ", "))
		case len(paths) > 0:
			return "", p.refuseBuild(paths)
		}
	}
	if _, err := p.Runner.Designer(ctx, scratch, "merge-cf", "/DumpCfg", built); err != nil {
		return "", fmt.Errorf("сборка не выгружена в .cf: %w", err)
	}
	return built, nil
}

// buildDiff are the files in which a build, dumped into the snapshot, differs
// from the working tree, the noise of a dump left out. The base of the
// project equals the tree in all the plan does not name, so a build equal
// to it has the changes of the plan and no others.
func (p *Project) buildDiff(ctx context.Context) ([]string, error) {
	built, err := WriteTree(ctx, p.snap(p.snapDir("files"), "index"))
	if err != nil {
		return nil, err
	}
	s := p.snap(p.Root, "work.index")
	work, err := WriteTree(ctx, s)
	if err != nil {
		return nil, err
	}
	return realDiff(ctx, s, built, work)
}

// refuseBuild says what of a build is not the working tree.
func (p *Project) refuseBuild(paths []string) error {
	hint := "если правка верна, сделайте ее в Конфигураторе %s и выгрузите: one cfg export"
	if slices.ContainsFunc(paths, func(f string) bool { return strings.HasPrefix(f, "Roles/") }) {
		hint = "права роли, прочитанной из XML, платформа дополняет сама, без Конфигуратора их не загрузить: " +
			"верните файл роли из git, загрузите остальное (one load), измените роль в Конфигураторе %s " +
			"и выгрузите: one cfg export"
	}
	return refused("сборка не равна рабочему дереву (файлов: %d):\n%s\n"+hint+"\nчто собралось: %s",
		len(paths), firstLines(paths, 20), p.Base.Name, p.snapDir("files"))
}

// realDiff are the configuration files that differ between two trees, the
// noise of a dump left out.
func realDiff(ctx context.Context, s *git.Repo, a, b string) ([]string, error) {
	paths, err := ConfigDiff(ctx, s, a, b)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	ab, err := LsTree(ctx, s, a)
	if err != nil {
		return nil, err
	}
	bb, err := LsTree(ctx, s, b)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(paths, func(f string) bool {
		return Noise(ctx, s, f, ab[f], bb[f])
	}), nil
}

// mdObject is a metadata object of a configuration: Catalog, Товары.
type mdObject struct{ Kind, Name string }

// readConfiguration is the name of the configuration dumped into root and
// the objects its Configuration.xml lists.
func readConfiguration(root string) (name string, objects []mdObject, err error) {
	var doc struct {
		Name    string `xml:"Configuration>Properties>Name"`
		Objects struct {
			List []struct {
				XMLName xml.Name
				Name    string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"Configuration>ChildObjects"`
	}
	if err := readXML(filepath.Join(root, "Configuration.xml"), &doc); err != nil {
		return "", nil, err
	}
	for _, o := range doc.Objects.List {
		objects = append(objects, mdObject{Kind: o.XMLName.Local, Name: strings.TrimSpace(o.Name)})
	}
	return strings.TrimSpace(doc.Name), objects, nil
}

func readXML(file string, v any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := xml.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), v); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// noObjects reports a configuration, dumped into root, of a base just made:
// it has no objects but the language, and nothing to merge into.
func noObjects(root string) (bool, error) {
	_, objects, err := readConfiguration(root)
	return err == nil && !slices.ContainsFunc(objects, func(o mdObject) bool {
		return o.Kind != "Language"
	}), err
}

// objectOf is the metadata object of a plan's one, Catalogs/Товары.
func (p *Project) objectOf(key string) (mdObject, error) {
	return objectAt(p.Root, key)
}

// ObjectAt is the full name, Catalog.Товары, of the object a dump in root has
// as Catalogs/Товары.
func ObjectAt(root, key string) (string, error) {
	o, err := objectAt(root, key)
	return o.Kind + "." + o.Name, err
}

func objectAt(root, key string) (mdObject, error) {
	var doc struct {
		Object struct{ XMLName xml.Name } `xml:",any"`
	}
	file := filepath.Join(root, filepath.FromSlash(key)+".xml")
	if err := readXML(file, &doc); err != nil {
		return mdObject{}, err
	}
	_, name, _ := strings.Cut(key, "/")
	return mdObject{Kind: doc.Object.XMLName.Local, Name: name}, nil
}

// mergeSettings is the file of /MergeCfg -Settings for the plan. The
// configuration itself is taken when Configuration.xml changed or something
// is to be deleted, which is a change of it.
func (p *Project) mergeSettings(pl *Plan) ([]byte, error) {
	name, objects, err := readConfiguration(p.Root)
	if err != nil {
		return nil, err
	}
	take := map[mdObject]bool{{"Configuration", name}: pl.root}
	for _, key := range pl.Objects {
		if strings.HasPrefix(key, "Ext/") {
			continue // of the configuration itself
		}
		o, err := p.objectOf(key)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(objects, o) {
			return nil, refused("%s.xml есть, а в Configuration.xml такого объекта нет: "+
				"добавьте <%s>%s</%s> в ChildObjects", key, o.Kind, o.Name, o.Kind)
		}
		take[o] = true
	}
	return settingsXML(name, objects, take, len(pl.Deleted) > 0, false), nil
}

// takeSettings is the file of /MergeCfg -Settings that takes from a .cf the
// objects named, Catalog.Товары, whole: what the base has in them and the
// .cf does not goes. Objects new to the base come, all the others and the
// properties of the configuration stay the base's; so does the order of the
// objects with keepOrder, see settingsXML. root holds the dump of the .cf;
// its Configuration.xml is enough.
func takeSettings(root string, names []string, keepOrder bool) ([]byte, error) {
	name, objects, err := readConfiguration(root)
	if err != nil {
		return nil, err
	}
	take := map[mdObject]bool{}
	var missing []string
	for _, n := range names {
		kind, obj, _ := strings.Cut(n, ".")
		o := mdObject{Kind: kind, Name: obj}
		if !slices.Contains(objects, o) {
			missing = append(missing, n)
		}
		take[o] = true
	}
	if len(missing) > 0 {
		return nil, config.NotFound("в .cf нет объектов: %s", strings.Join(missing, ", "))
	}
	return settingsXML(name, objects, take, true, keepOrder), nil
}

// settingsXML names every object of the second configuration: what a merge is
// not told about it takes from there, and that one may have the roles
// widened. deletion lets it delete what the second one does not have, in
// the objects taken.
//
// Not told otherwise, a merge gives all the objects the order they have in
// the second configuration. keepOrder leaves them in their places, new ones
// at the end; 8.3.27 then leaves the attributes, values and other parts of
// an object taken in their old order too.
func settingsXML(name string, objects []mdObject, take map[mdObject]bool, deletion, keepOrder bool) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<Settings xmlns="http://v8.1c.ru/8.3/config/merge/settings" version="1.2" platformVersion="8.3.11">
	<Parameters>
		<ConfigurationsRelation>ConfigurationsNotRelated</ConfigurationsRelation>
		<AllowMainConfigurationObjectDeletion>%t</AllowMainConfigurationObjectDeletion>
	</Parameters>
	<Objects>
`, deletion)
	for _, o := range append([]mdObject{{"Configuration", name}}, objects...) {
		rule, order := "DoNotMerge", ""
		if take[o] {
			rule = "GetFromSecondConfiguration"
		} else if keepOrder && o.Kind == "Configuration" {
			order = "\t\t\t<ObjectOrder>GetFromMainConfiguration</ObjectOrder>\n"
		}
		fmt.Fprintf(&b, "\t\t<Object fullNameInSecondConfiguration=\"%s.%s\">\n"+
			"\t\t\t<MergeRule>%s</MergeRule>\n%s\t\t</Object>\n", o.Kind, o.Name, rule, order)
	}
	b.WriteString("\t</Objects>\n</Settings>\n")
	return []byte(b.String())
}
