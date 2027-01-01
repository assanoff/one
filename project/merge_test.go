// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

// TestPlanWay: Configuration.xml, a role and a deleted file send a plan
// through a merge, other objects and the modules of the configuration not.
func TestPlanWay(t *testing.T) {
	p := tree(t, append(files, "Roles/Админ/Ext/Rights.xml")...)
	all, err := configFiles(p.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		changed, gone []string
		merge         string
		root          bool
		objects       []string
	}{
		{"an object", []string{"Catalogs/Цены.xml"}, nil, "", false, []string{"Catalogs/Цены"}},
		{
			"a module of the configuration",
			[]string{"Ext/ManagedApplicationModule.bsl"},
			nil, "", false,
			[]string{"Ext/ManagedApplicationModule.bsl"},
		},
		{
			"a role",
			[]string{"Catalogs/Цены.xml", "Roles/Админ/Ext/Rights.xml"},
			nil,
			"изменена роль Roles/Админ", false,
			[]string{"Catalogs/Цены", "Roles/Админ"},
		},
		{"Configuration.xml alone", []string{"Configuration.xml"}, nil, "изменен Configuration.xml", true, nil},
		{
			"an object deleted",
			[]string{"Configuration.xml"},
			[]string{"Catalogs/Старый.xml", "Catalogs/Старый/Ext/ObjectModule.bsl"},
			"удалены файлы, например Catalogs/Старый.xml", true, nil,
		},
		{
			"a module deleted", nil,
			[]string{"Catalogs/Цены/Ext/ObjectModule.bsl"},
			"удалены файлы, например Catalogs/Цены/Ext/ObjectModule.bsl", false,
			[]string{"Catalogs/Цены"},
		},
		{
			"a module of the configuration deleted", nil,
			[]string{"Ext/SessionModule.bsl"},
			"удалены файлы, например Ext/SessionModule.bsl", true, nil,
		},
	} {
		pl := p.planOf(tc.changed, tc.gone, all)
		if pl.Full != "" || pl.Merge != tc.merge || pl.root != tc.root || !slices.Equal(pl.Objects, tc.objects) ||
			!slices.Equal(pl.Deleted, tc.gone) || pl.Empty() {
			t.Errorf("%s: %+v", tc.name, pl)
		}
	}
}

// conf is a Configuration.xml of shop with the objects given: Kind.Name.
func conf(objects ...string) string {
	var b strings.Builder
	b.WriteString("\ufeff<MetaDataObject xmlns=\"http://v8.1c.ru/8.3/MDClasses\">\n<Configuration>\n" +
		"<Properties>\n<Name>shop</Name>\n</Properties>\n<ChildObjects>\n")
	for _, o := range objects {
		kind, name, _ := strings.Cut(o, ".")
		b.WriteString("<" + kind + ">" + name + "</" + kind + ">\n")
	}
	b.WriteString("</ChildObjects>\n</Configuration>\n</MetaDataObject>\n")
	return b.String()
}

// object is the description of an object, its kind in it.
func object(kind string) string {
	return "\ufeff<MetaDataObject>\n<" + kind + " uuid=\"1\">\n</" + kind + ">\n</MetaDataObject>\n"
}

// rules reads the settings of a merge back: object -> rule.
func rules(t *testing.T, data []byte) (m map[string]string, deletion bool) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "s.xml")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Deletion bool `xml:"Parameters>AllowMainConfigurationObjectDeletion"`
		Objects  []struct {
			Name string `xml:"fullNameInSecondConfiguration,attr"`
			Rule string `xml:"MergeRule"`
		} `xml:"Objects>Object"`
	}
	if err := readXML(file, &doc); err != nil {
		t.Fatal(err)
	}
	m = map[string]string{}
	for _, o := range doc.Objects {
		m[o.Name] = o.Rule
	}
	return m, doc.Deletion
}

// TestMergeSettings: the settings name every object of the tree, those of
// the plan are taken and the rest is left; an object Configuration.xml does
// not list is refused.
func TestMergeSettings(t *testing.T) {
	p := &Project{Root: t.TempDir()}
	at := time.Now()
	put(t, p.Root, "Configuration.xml", conf("Language.Русский", "Catalog.Товары", "Catalog.Цены", "Role.Админ"), at)
	put(t, p.Root, "Catalogs/Цены.xml", object("Catalog"), at)
	put(t, p.Root, "Catalogs/Забыт.xml", object("Catalog"), at)

	const no, yes = "DoNotMerge", "GetFromSecondConfiguration"
	data, err := p.mergeSettings(&Plan{Objects: []string{"Catalogs/Цены", "Ext/SessionModule.bsl"}, root: true})
	if err != nil {
		t.Fatal(err)
	}
	got, deletion := rules(t, data)
	want := map[string]string{
		"Configuration.shop": yes, "Language.Русский": no, "Catalog.Товары": no, "Catalog.Цены": yes, "Role.Админ": no,
	}
	if len(got) != len(want) || deletion {
		t.Errorf("rules %v, deletion %t; want %v", got, deletion, want)
	}
	for o, r := range want {
		if got[o] != r {
			t.Errorf("%s: %q, want %q", o, got[o], r)
		}
	}

	data, err = p.mergeSettings(&Plan{Objects: []string{"Catalogs/Цены"}, Deleted: []string{"Catalogs/Цены/Ext/ObjectModule.bsl"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, deletion := rules(t, data); got["Configuration.shop"] != no || !deletion {
		t.Errorf("a module deleted: rules %v, deletion %t", got, deletion)
	}

	_, err = p.mergeSettings(&Plan{Objects: []string{"Catalogs/Забыт"}, root: true})
	if !errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), "<Catalog>Забыт</Catalog>") {
		t.Errorf("an object not listed: %v", err)
	}
}

// TestTakeSettings: of a .cf only the objects named are taken; one it
// does not have is an error, not a merge of the rest.
func TestTakeSettings(t *testing.T) {
	root := t.TempDir()
	xml := "\ufeff<MetaDataObject><Configuration><Properties><Name>Магазин</Name></Properties><ChildObjects>" +
		"<Role>Товары</Role><Catalog>Товары</Catalog></ChildObjects></Configuration></MetaDataObject>"
	if err := os.WriteFile(filepath.Join(root, "Configuration.xml"), []byte(xml), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := takeSettings(root, []string{"Catalog.Товары"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for object, rule := range map[string]string{
		"Configuration.Магазин": "DoNotMerge", "Role.Товары": "DoNotMerge", "Catalog.Товары": "GetFromSecondConfiguration",
	} {
		if !strings.Contains(string(data), `"`+object+"\">\n\t\t\t<MergeRule>"+rule+"<") {
			t.Errorf("%s is not %s:\n%s", object, rule, data)
		}
	}
	for _, o := range []string{"Catalog.Нет", "Configuration.Магазин", "Catalog.Товары.Attribute.Артикул"} {
		if _, err := takeSettings(root, []string{"Catalog.Товары", o}, true); !errors.Is(err, config.ErrNotFound) {
			t.Errorf("%s = %v, want NotFound", o, err)
		}
	}
}

func TestNoObjects(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		conf  string
		empty bool
	}{
		{conf(), true},
		{conf("Language.Русский"), true},
		{conf("Language.Русский", "Role.Админ"), false},
	} {
		put(t, root, "Configuration.xml", tc.conf, time.Now())
		if empty, err := noObjects(root); err != nil || empty != tc.empty {
			t.Errorf("%s: %t, %v", tc.conf, empty, err)
		}
	}
}

// shop is a project with a new catalog, Цены, and a base without it. run
// makes a deploy of it over a fake platform: the build it dumps is the tree
// with the files of build over it. It returns the runs as "<base> <option>",
// the scratch base being "scratch".
type shop struct {
	*Project
	out  strings.Builder
	runs []string
	fail string // the option whose run fails

	stubs string // the option that fails for a configuration of stubs
}

const (
	narrow = "\ufeff<Rights>\n<object>\n<name>Catalog.Товары</name>\n<right>Delete</right>\n</object>\n</Rights>\n"
	wide   = "\ufeff<Rights>\n<object>\n<name>Catalog.Товары</name>\n<right>Delete</right>\n<right>Edit</right>\n</object>\n</Rights>\n"
)

// builtVersions is the ConfigDumpInfo.xml of a build.
var builtVersions = versionsXML("Catalog.Товары a v2")

func newShop(t *testing.T) *shop {
	t.Helper()
	root := t.TempDir()
	if err := git.Init(t.Context(), root); err != nil {
		t.Skip("нет git:", err)
	}
	at := time.Now().Add(-time.Hour)
	s := &shop{Project: &Project{Root: root, Name: "shop", Base: &config.Base{Name: "shop-one", File: `C:\bases\shop-one`}}}
	s.Conn = platform.Conn{File: s.Base.File}
	s.Out = &s.out
	base := s.snapDir("files")
	for _, dir := range []string{root, base} {
		put(t, dir, "Configuration.xml", conf("Language.Русский", "Catalog.Товары", "Role.Админ"), at)
		put(t, dir, "Catalogs/Товары.xml", object("Catalog"), at)
		put(t, dir, "Languages/Русский.xml", object("Language"), at)
		put(t, dir, "Roles/Админ.xml", object("Role"), at)
		put(t, dir, "Roles/Админ/Ext/Rights.xml", narrow, at)
		put(t, dir, "ConfigDumpInfo.xml", versionsXML("Catalog.Товары a v1"), at)
	}
	if err := os.WriteFile(s.snapDir("target.txt"), []byte(s.Target()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveState(); err != nil {
		t.Fatal(err)
	}
	put(t, root, "Configuration.xml", conf("Language.Русский", "Catalog.Товары", "Catalog.Цены", "Role.Админ"), at)
	put(t, root, "Catalogs/Цены.xml", object("Catalog"), at)
	later(t, root, "Configuration.xml")
	later(t, root, "Catalogs/Цены.xml")
	return s
}

func (s *shop) run(t *testing.T, o DeployOptions, build map[string]string) (*Plan, error) {
	t.Helper()
	s.runs = nil
	s.out.Reset()
	s.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
	s.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		if args[0] == "CREATEINFOBASE" {
			return nil
		}
		on, opt := "scratch", args[slices.Index(args, "/Out")+2]
		if args[2] == s.Base.File {
			on = s.Base.Name
		}
		s.runs = append(s.runs, on+" "+opt)
		if opt == s.fail || opt == s.stubs && strings.HasSuffix(args[slices.Index(args, opt)+1], "second") {
			return errors.New("код 1")
		}
		if slices.Contains(args, "-configDumpInfoOnly") {
			versions, err := os.ReadFile(s.snapDir("files", dumpInfoName)) // the base is as it was
			if on == "scratch" {
				versions = []byte(builtVersions)
			}
			put(t, args[slices.Index(args, opt)+1], dumpInfoName, string(versions), time.Now())
			return err
		}
		if on == "scratch" && opt == "/DumpConfigToFiles" {
			files, err := configFiles(s.Root)
			if err != nil {
				return err
			}
			for _, f := range files {
				data, err := os.ReadFile(filepath.Join(s.Root, filepath.FromSlash(f)))
				if err != nil {
					return err
				}
				put(t, s.snapDir("files"), f, string(data), time.Now())
			}
			for f, text := range build {
				put(t, s.snapDir("files"), f, text, time.Now())
			}
		}
		if opt == "/DumpCfg" || opt == "/MergeCfg" { // the .cf to load is there
			cf := args[slices.Index(args, opt)+1]
			return os.WriteFile(cf, nil, 0o644)
		}
		return nil
	}
	o.NoCheck = true
	return s.Deploy(t.Context(), o)
}

// TestDeployMerge: a new object is built in the scratch base, and the
// project's own is only read until the .cf of the build is loaded; then the
// state is that of a load.
func TestDeployMerge(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	// The platform writes the objects of a role in an order of its own.
	order := strings.Replace(narrow, "<name>Catalog.Товары</name>\n<right>Delete</right>\n", "<right>Delete</right>\n<name>Catalog.Товары</name>\n", 1)
	pl, err := s.run(t, DeployOptions{}, map[string]string{"Roles/Админ/Ext/Rights.xml": order})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Merge != "изменен Configuration.xml" || !slices.Equal(pl.Objects, []string{"Catalogs/Цены"}) {
		t.Errorf("plan %+v", pl)
	}
	want := []string{
		"shop-one /DumpConfigToFiles",
		"scratch /LoadConfigFromFiles", "scratch /DumpCfg",
		"shop-one /DumpCfg", "scratch /LoadCfg", "scratch /MergeCfg", "scratch /LoadConfigFromFiles",
		"scratch /DumpConfigToFiles", "scratch /DumpConfigToFiles", "scratch /DumpCfg", // versions, then what changed
		"shop-one /LoadCfg",
	}
	if !slices.Equal(s.runs, want) {
		t.Errorf("runs\n%q\nwant\n%q", s.runs, want)
	}
	if !strings.Contains(s.out.String(), "Правка собирается в служебной базе: изменен Configuration.xml") {
		t.Errorf("the way is not told:\n%s", s.out.String())
	}
	if data, _ := os.ReadFile(s.state().dumpInfo()); string(data) != builtVersions {
		t.Errorf("the versions of the base kept: %q", data)
	}
	if _, err := os.Stat(s.oneDir("merge")); err == nil {
		t.Error("the scratch base is left")
	}
	if pl, err := s.run(t, DeployOptions{}, nil); err != nil || !pl.Empty() {
		t.Errorf("the next deploy: %+v, %v", pl, err)
	}
}

// TestDeployMergeRefused: a build that is not the tree, and a run that
// fails, leave the base of the project alone.
func TestDeployMergeRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, fail string
		build      map[string]string
		want       []string
	}{
		{"a role widened", "", map[string]string{"Roles/Админ/Ext/Rights.xml": wide}, []string{"Roles/Админ/Ext/Rights.xml", "верните файл роли из git"}},
		{"another object changed", "", map[string]string{"Catalogs/Товары.xml": "x"}, []string{"Catalogs/Товары.xml", "сделайте ее в Конфигураторе shop-one"}},
		{"an object more", "", map[string]string{"Catalogs/Лишний.xml": "x"}, []string{"Catalogs/Лишний.xml"}},
		{"the merge fails", "/MergeCfg", nil, []string{"правка не собрана"}},
	} {
		s := newShop(t)
		s.fail = tc.fail
		_, err := s.run(t, DeployOptions{}, tc.build)
		if err == nil || errors.Is(err, config.ErrRefused) != (tc.fail == "") {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		for _, w := range append(tc.want, "база shop-one не изменена") {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: no %q in\n%v", tc.name, w, err)
			}
		}
		if slices.Contains(s.runs, "shop-one /LoadCfg") || slices.Contains(s.runs, "shop-one /LoadConfigFromFiles") {
			t.Errorf("%s: the base was loaded: %q", tc.name, s.runs)
		}
	}
}

// TestDeployWay: a role alone is built with no merge; --merge builds what
// would load partially; --full and an empty base load from XML and warn.
func TestDeployWay(t *testing.T) {
	t.Parallel()
	edit := func(s *shop) { // only an object changed
		put(t, s.Root, "Configuration.xml", conf("Language.Русский", "Catalog.Товары", "Role.Админ"), time.Now())
		_ = os.Remove(filepath.Join(s.Root, "Catalogs", "Цены.xml"))
		put(t, s.Root, "Catalogs/Товары.xml", strings.Replace(object("Catalog"), "</Catalog>", "<Edited/></Catalog>", 1), time.Now().Add(time.Minute))
	}
	scratch := []string{
		"shop-one /DumpConfigToFiles", "shop-one /DumpCfg", "scratch /LoadCfg", "scratch /LoadConfigFromFiles",
		"scratch /DumpConfigToFiles", "scratch /DumpConfigToFiles", "scratch /DumpCfg", "shop-one /LoadCfg",
	}
	for _, tc := range []struct {
		name   string
		change func(*shop)
		o      DeployOptions
		runs   []string
		say    string
	}{
		{"an object", edit, DeployOptions{}, []string{"shop-one /DumpConfigToFiles", "shop-one /LoadConfigFromFiles"}, "Загружено в shop-one: объектов 1 (Catalogs/Товары)"},
		{"--merge", edit, DeployOptions{Merge: true}, scratch, "Правка собирается в служебной базе: задан --merge"},
		{"a role", func(s *shop) {
			edit(s)
			put(t, s.Root, "Roles/Админ/Ext/Rights.xml", wide, time.Now().Add(time.Minute))
		}, DeployOptions{}, scratch, "Правка собирается в служебной базе: изменена роль Roles/Админ"},
		{"--full", edit, DeployOptions{Full: true}, []string{"shop-one /LoadConfigFromFiles"}, "Права ролей при ней могут расшириться"},
		{"an empty base", func(s *shop) {
			put(t, s.snapDir("files"), "Configuration.xml", conf("Language.Русский"), time.Now())
		}, DeployOptions{Merge: true}, []string{"shop-one /DumpConfigToFiles", "shop-one /LoadConfigFromFiles"}, "еще нет конфигурации"},
	} {
		s := newShop(t)
		tc.change(s)
		if _, err := s.run(t, tc.o, nil); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if !slices.Equal(s.runs, tc.runs) || !strings.Contains(s.out.String(), tc.say) {
			t.Errorf("%s: runs\n%q\nwant\n%q\n%s", tc.name, s.runs, tc.runs, s.out.String())
		}
	}
}
