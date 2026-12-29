// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/config"
)

// tree makes a project with the files given, relative with /.
func tree(t *testing.T, files ...string) *Project {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		write(t, root, f)
	}
	return &Project{Root: root, Name: "x", Base: &config.Base{Name: "x-one", File: `C:\bases\x-one`}}
}

func write(t *testing.T, root, f string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(f))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
		t.Fatal(err)
	}
}

// later moves the time of a file past the state stamp.
func later(t *testing.T, root, f string) {
	t.Helper()
	at := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(f)), at, at); err != nil {
		t.Fatal(err)
	}
}

var files = []string{
	"Configuration.xml", "ConfigDumpInfo.xml", "README.md", ".env", ".git/config",
	"Catalogs/Товары.xml", "Catalogs/Товары/Ext/ObjectModule.bsl", "Catalogs/Товары/Forms/Ф.xml",
	"Catalogs/Цены.xml", "Ext/ManagedApplicationModule.bsl", "Roles/Админ.xml",
}

func TestConfigFiles(t *testing.T) {
	p := tree(t, files...)
	got, err := configFiles(p.Root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Catalogs/Товары.xml", "Catalogs/Товары/Ext/ObjectModule.bsl", "Catalogs/Товары/Forms/Ф.xml",
		"Catalogs/Цены.xml", "Configuration.xml", "Ext/ManagedApplicationModule.bsl", "Roles/Админ.xml",
	}
	if !slices.Equal(got, want) {
		t.Errorf("ConfigFiles =\n%q\nwant\n%q", got, want)
	}
}

func TestPlan(t *testing.T) {
	p := tree(t, files...)
	if pl, _ := p.Plan(false); !strings.Contains(pl.Full, "еще не загружалась") {
		t.Errorf("no state: %+v", pl)
	}
	if err := p.SaveState(); err != nil {
		t.Fatal(err)
	}
	if pl, _ := p.Plan(false); !pl.Empty() {
		t.Errorf("nothing changed: %+v", pl)
	}

	later(t, p.Root, "Catalogs/Товары/Ext/ObjectModule.bsl")
	pl, err := p.Plan(false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Catalogs/Товары.xml", "Catalogs/Товары/Ext/ObjectModule.bsl", "Catalogs/Товары/Forms/Ф.xml"}
	if pl.Full != "" || !slices.Equal(pl.Objects, []string{"Catalogs/Товары"}) || !slices.Equal(pl.Files, want) {
		t.Errorf("one module changed: %+v", pl)
	}

	later(t, p.Root, "Configuration.xml")
	if pl, _ := p.Plan(false); pl.Full != "" || pl.Merge != "изменен Configuration.xml" {
		t.Errorf("Configuration.xml changed: %+v", pl)
	}

	if err := p.SaveState(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p.Root, "Catalogs", "Цены.xml")); err != nil {
		t.Fatal(err)
	}
	if pl, _ := p.Plan(false); pl.Full != "" || !strings.Contains(pl.Merge, "удалены файлы") {
		t.Errorf("a file deleted: %+v", pl)
	}

	p.Base = &config.Base{Name: "y-one", File: `C:\bases\y-one`}
	if pl, _ := p.Plan(false); !strings.Contains(pl.Full, "еще не загружалась") {
		t.Errorf("another base: %+v", pl)
	}
}

func TestPlanOf(t *testing.T) {
	p := tree(t, append(files, "Ext/Splash.xml", "Ext/Splash/Picture.png")...)
	pl, err := p.planFiles([]string{"Catalogs/Товары/Ext/ObjectModule.bsl", "Catalogs/Цены.xml"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Catalogs/Товары.xml", "Catalogs/Товары/Ext/ObjectModule.bsl", "Catalogs/Товары/Forms/Ф.xml",
		"Catalogs/Цены.xml",
	}
	if pl.Full != "" || !slices.Equal(pl.Objects, []string{"Catalogs/Товары", "Catalogs/Цены"}) ||
		!slices.Equal(pl.Files, want) {
		t.Errorf("two objects: %+v", pl)
	}
	own := []string{"Ext/ManagedApplicationModule.bsl"}
	if pl, _ := p.planFiles(own); pl.Full != "" || !slices.Equal(pl.Objects, own) || !slices.Equal(pl.Files, own) {
		t.Errorf("the configuration's own module: %+v", pl)
	}
	pl, _ = p.planFiles([]string{"Ext/Splash/Picture.png"})
	if want := []string{"Ext/Splash.xml", "Ext/Splash/Picture.png"}; !slices.Equal(pl.Files, want) {
		t.Errorf("the splash of the configuration: %+v", pl)
	}
}

func TestCheckArgs(t *testing.T) {
	got, err := checkArgs([]string{"ThickClientManagedApplication server", "ExternalConnection"})
	want := []string{"-Server", "-ExternalConnection", "-ThickClientManagedApplication"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("checkArgs = %q, %v; want %q", got, err, want)
	}
	if _, err := checkArgs([]string{"Thin"}); err == nil {
		t.Error("an unknown mode is accepted")
	}
}

func TestDefaultCheckModes(t *testing.T) {
	p := tree(t)
	if got := defaultCheckModes(p.Root); got[0] != "ThickClientOrdinaryApplication" {
		t.Errorf("no Configuration.xml: %q", got)
	}
	cfg := "<DefaultRunMode>ManagedApplication</DefaultRunMode>"
	if err := os.WriteFile(filepath.Join(p.Root, "Configuration.xml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := defaultCheckModes(p.Root); got[0] != "ThinClient" {
		t.Errorf("managed: %q", got)
	}
}

// TestOrder: order is noise only where the platform sets its own.
func TestOrder(t *testing.T) {
	for _, path := range unordered {
		if a, b := swapped(path); !sameXML(a, b) {
			t.Errorf("%s: the order of the platform is an edit", path)
		}
	}
	for _, path := range []string{
		"Enum/ChildObjects/EnumValue",
		"Catalog/ChildObjects/Attribute",
		"Catalog/ChildObjects/TabularSection",
		"Catalog/ChildObjects/Command",
		"Configuration/ChildObjects/Catalog",
		"Form/ChildItems/InputField",
		"Form/Attributes/Attribute",
		"Form/Commands/Command",
		"Attribute/Columns/Column",
		"InputField/ChoiceList/item",
		"Subsystem/Properties/Content/Item",
		"Sequence/Properties/RegisterRecords/Item",
		"CatalogPredefinedItems/Item",
		"row/c",           // cells of a spreadsheet
		"document/format", // a cell names its format by the number
		"document/drawing",
	} {
		if a, b := swapped(path); sameXML(a, b) {
			t.Errorf("%s: another order is not seen", path)
		}
	}
	// Predefined items are named by their type.
	items := func(kind, one, two string) []byte {
		return fmt.Appendf(nil, `<PredefinedData xmlns:xsi="i" xsi:type="%s"><Item>%s</Item><Item>%s</Item></PredefinedData>`, kind, one, two)
	}
	for kind, same := range map[string]bool{"CalculationTypePredefinedItems": true, "CatalogPredefinedItems": false} {
		if sameXML(items(kind, "1", "2"), items(kind, "2", "1")) != same {
			t.Errorf("%s: want %t", kind, same)
		}
	}
}

// swapped are two elements at the end of the path in one order and in the
// other.
func swapped(path string) (a, b []byte) {
	names := strings.Split(path, "/")
	last := names[len(names)-1]
	var open, end string
	for _, n := range names[:len(names)-1] {
		open, end = open+"<"+n+">\n", "</"+n+">\n"+end
	}
	one, two := "<"+last+">1</"+last+">\n", "<"+last+">2</"+last+">\n"
	return []byte(open + one + two + end), []byte(open + two + one + end)
}

// TestSameXML: the platform changes the order of elements, not whose they
// are.
func TestSameXML(t *testing.T) {
	object := func(name, read, edit string) string {
		return "<object>\n<name>" + name + "</name>\n<right>\n<name>Read</name>\n<value>" + read +
			"</value>\n</right>\n<right>\n<name>Edit</name>\n<value>" + edit + "</value>\n</right>\n</object>\n"
	}
	rights := func(objects ...string) string {
		return "<Rights xmlns=\"r\">\n" + strings.Join(objects, "") + "</Rights>\n"
	}
	role := rights(object("Catalog.Товары", "true", "false"), object("Catalog.Склады", "true", "true"))
	for _, tc := range []struct {
		name, a, b string
		same       bool
	}{
		{"indentation, CR, BOM", "\ufeff<a>\r\n\t<b/>\r\n</a>\r\n", "<a>\n<b></b></a>", true},
		{"objects in another order", role, rights(object("Catalog.Склады", "true", "true"), object("Catalog.Товары", "true", "false")), true},
		{"a right of another object", role, rights(object("Catalog.Товары", "true", "true"), object("Catalog.Склады", "true", "false")), false},
		{"another right of the object", role, rights(object("Catalog.Товары", "false", "true"), object("Catalog.Склады", "true", "true")), false},
		{"lines of a query", "<q>ВЫБРАТЬ\n1</q>", "<q>1\nВЫБРАТЬ</q>", false},
		{"an attribute", `<a x="1"/>`, `<a x="2"/>`, false},
		{"broken", "<a>", "<a>", false},
		{"not XML", "one", "two", false},
	} {
		if same := sameXML([]byte(tc.a), []byte(tc.b)); same != tc.same {
			t.Errorf("%s: %t", tc.name, same)
		}
	}
}

// TestPlainXML: what the platform writes in other words is the same, an
// edit next to it is not.
func TestPlainXML(t *testing.T) {
	row := func(index string) string {
		return "\t<rowsItem>\r\n\t\t" + index + "\r\n\t\t<row>\r\n\t\t\t<empty>true</empty>\r\n\t\t</row>\r\n\t</rowsItem>\r\n"
	}
	for _, tc := range []struct {
		name, a, b string
		same       bool
	}{
		{"no extra dimensions", "<Item>\r\n\t<ExtDimensionTypes/>\r\n</Item>\r\n", "<Item>\r\n</Item>\r\n", true},
		{"extra dimensions", "<ExtDimensionTypes>\n<Type/>\n</ExtDimensionTypes>\n", "", false},
		{"the default font", "<a/>\n\t<TitleFont kind=\"AutoFont\"/>\n", "<a/>\n", true},
		{"another font", "<TitleFont ref=\"sys:DefaultGUIFont\" kind=\"WindowsFont\"/>\n", "", false},
		{"the reference twice", "<Field>~Список.Ссылка</Field>\n<Field>Список.Ref</Field>\n", "<Field>Список.Ref</Field>\n", true},
		{"another field", "<Field>~Список.Владелец</Field>\n", "", false},
		{
			"equal rows", row("<index>1</index>") + row("<index>2</index>") + row("<index>3</index>"),
			row("<index>1</index>") + row("<index>2</index>\r\n\t\t<indexTo>3</indexTo>"), true,
		},
		{"a row more", row("<index>2</index>") + row("<index>3</index>"), row("<index>2</index>\r\n\t\t<indexTo>4</indexTo>"), false},
	} {
		wrap := func(s string) []byte {
			return plainXML([]byte("<Root>\n" + s + "</Root>\n"))
		}
		if same := sameXML(wrap(tc.a), wrap(tc.b)); same != tc.same {
			t.Errorf("%s: %t\n%s", tc.name, same, plainXML([]byte(tc.b)))
		}
	}
}

func TestReleaseFile(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 18, 17, 23, 35, 0, time.Local)
	if got := ReleaseFile(dir, "shop", "41d619f", at); got != filepath.Join(dir, "shop-20261218-172335-41d619f.cf") {
		t.Errorf("folder: %s", got)
	}
	if got := ReleaseFile(`C:\none\`, "shop", "41d619f", at); !strings.HasSuffix(got, "shop-20261218-172335-41d619f.cf") {
		t.Errorf("folder with a separator: %s", got)
	}
	if got := ReleaseFile(`C:\tmp\fix.cf`, "shop", "41d619f", at); got != `C:\tmp\fix.cf` {
		t.Errorf("file: %s", got)
	}
}

func TestScaffold(t *testing.T) {
	p := tree(t)
	if err := os.WriteFile(filepath.Join(p.Root, ".gitignore"), []byte(".env"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := Scaffold(p.Root)
	if err != nil || !slices.Equal(changed, []string{".gitignore", ".gitattributes"}) {
		t.Fatalf("first run: %q, %v", changed, err)
	}
	data, _ := os.ReadFile(filepath.Join(p.Root, ".gitignore"))
	if string(data) != ".env\n.one/\n" {
		t.Errorf(".gitignore = %q", data)
	}
	if changed, err := Scaffold(p.Root); err != nil || len(changed) != 0 {
		t.Errorf("second run: %q, %v", changed, err)
	}
}
