// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestFresh: only when Configuration.xml says nothing but new objects, the last
// of their kinds, can a build do without the tree.
func TestFresh(t *testing.T) {
	base := []string{"Language.Русский", "Catalog.Товары", "Catalog.Цены", "Role.Админ"}
	for _, tc := range []struct {
		name string
		work string
		pl   Plan
		want string
		last bool
	}{
		{"new objects", conf("Language.Русский", "CommonModule.Отчеты", "Catalog.Товары", "Catalog.Цены", "Catalog.Бренды", "Role.Админ"), Plan{root: true}, "CommonModule.Отчеты Catalog.Бренды", true},
		{"with CRLF", strings.ReplaceAll(conf(append(slices.Clone(base), "Role.Склад")...), "\n", "\r\n"), Plan{root: true}, "Role.Склад", true},
		{"not the last", conf("Language.Русский", "Catalog.Бренды", "Catalog.Товары", "Catalog.Цены", "Role.Админ"), Plan{root: true}, "Catalog.Бренды", false},
		{"a property too", strings.Replace(conf(append(slices.Clone(base), "Role.Склад")...), "</Name>", "</Name><Version>2</Version>", 1), Plan{root: true}, "", false},
		{"the order alone", conf("Language.Русский", "Catalog.Цены", "Catalog.Товары", "Role.Админ"), Plan{root: true}, "", true},
		{"something deleted", conf(append(slices.Clone(base), "Role.Склад")...), Plan{root: true, Deleted: []string{"Catalogs/Цены.xml"}}, "", false},
		{"no Configuration.xml in the plan", conf(base...), Plan{}, "", false},
	} {
		p := &Project{Root: t.TempDir()}
		put(t, p.Root, "Configuration.xml", tc.work, time.Now())
		put(t, p.snapDir("files"), "Configuration.xml", conf(base...), time.Now())
		added, last := p.fresh(&tc.pl)
		var names []string
		for _, o := range added {
			names = append(names, o.Kind+"."+o.Name)
		}
		if got := strings.Join(names, " "); got != tc.want || last != tc.last {
			t.Errorf("%s: %q, last %v, want %q, %v", tc.name, got, last, tc.want, tc.last)
		}
	}
}

// described is an object as the platform dumps it, with an attribute and a form.
func described(kind, name, ref string) string {
	return "\ufeff<MetaDataObject>\n\t<" + kind + " uuid=\"id-" + name + "\">\n" +
		"\t\t<InternalInfo><xr:GeneratedType name=\"" + kind + "Ref." + name + "\"/></InternalInfo>\n" +
		"\t\t<Properties>\n\t\t\t<Name>" + name + "</Name>\n\t\t\t<DefaultListForm>" + kind + "." + name + ".Form.Список</DefaultListForm>\n\t\t</Properties>\n" +
		"\t\t<ChildObjects>\n\t\t\t<Dimension uuid=\"d\">\n\t\t\t\t<Properties><Name>Чего</Name><Type>cfg:" + ref + "</Type></Properties>\n\t\t\t</Dimension>\n" +
		"\t\t\t<Form>Список</Form>\n\t\t\t<Command uuid=\"c\">\n\t\t\t\t<Properties/>\n\t\t\t</Command>\n\t\t</ChildObjects>\n\t</" + kind + ">\n</MetaDataObject>\n"
}

// TestWriteStubs: a catalog comes as its name and identifiers; a register,
// which the platform does not take without a dimension, as it is but for its
// forms and commands, with a stub of the catalog it names.
func TestWriteStubs(t *testing.T) {
	p := &Project{Root: t.TempDir()}
	tree := strings.Replace(conf("Language.Русский", "CommonPicture.Знак", "Catalog.Товары", "Catalog.Цены", "Catalog.Бренды", "Document.Скидка", "Document.Заказ", "InformationRegister.Скидки"),
		"</Name>", "</Name>\n<DefaultRoles>Role.Нет</DefaultRoles>\n<CompatibilityMode>Version8_3_27</CompatibilityMode>", 1)
	put(t, p.Root, "Configuration.xml", tree, time.Now())
	put(t, p.Root, "Languages/Русский.xml", object("Language"), time.Now())
	for _, name := range []string{"Товары", "Цены", "Бренды"} {
		put(t, p.Root, "Catalogs/"+name+".xml", described("Catalog", name, "CatalogRef.Цены"), time.Now())
	}
	put(t, p.Root, "InformationRegisters/Скидки.xml", described("InformationRegister", "Скидки", "CatalogRef.Товары"), time.Now())

	put(t, p.Root, "Catalogs/Бренды/Ext/ObjectModule.bsl", "text", time.Now())
	put(t, p.Root, "Catalogs/Бренды/Ext/Predefined.xml", "<Type>cfg:CatalogRef.Цены</Type>", time.Now())
	put(t, p.Root, "Catalogs/Бренды/Forms/Список/Ext/Form.xml", "<Form/>", time.Now())
	put(t, p.Root, "CommonPictures/Знак.xml", described("CommonPicture", "Знак", "CatalogRef.Цены"), time.Now())
	put(t, p.Root, "CommonPictures/Знак/Ext/Picture/Picture.png", "dots", time.Now())

	dir := t.TempDir()
	const records = "<RegisterRecords><xr:Item xsi:type=\"t\">InformationRegister.Цены</xr:Item><xr:Item xsi:type=\"t\">InformationRegister.Скидки</xr:Item></RegisterRecords>"
	put(t, p.Root, "Documents/Скидка.xml", strings.Replace(described("Document", "Скидка", "CatalogRef.Цены"), "</Name>", "</Name>"+records, 1), time.Now())
	put(t, p.Root, "Documents/Заказ.xml", described("Document", "Заказ", "CatalogRef.Цены"), time.Now())
	pl := &Plan{Files: []string{"Documents/Скидка.xml", "Documents/Заказ.xml", "Documents/Заказ/Ext/ObjectModule.bsl"}}
	data, err := p.stubSettings(dir, pl, []mdObject{{"Catalog", "Бренды"}, {"InformationRegister", "Скидки"}, {"CommonPicture", "Знак"}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := rules(t, data)
	for object, want := range map[string]string{
		"Configuration.shop": "DoNotMerge", "Language.Русский": "DoNotMerge", "Catalog.Товары": "DoNotMerge", "Catalog.Цены": "",
		"Document.Скидка": "DoNotMerge", "Document.Заказ": "",
		"Catalog.Бренды": "GetFromSecondConfiguration", "InformationRegister.Скидки": "GetFromSecondConfiguration",
	} {
		if got[object] != want {
			t.Errorf("%s is %q, want %q", object, got[object], want)
		}
	}
	if _, objects, err := readConfiguration(dir); err != nil || len(objects) != 6 {
		t.Errorf("the second configuration has %v, %v", objects, err)
	}
	read := func(f string) string {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			t.Error(err)
		}
		return string(data)
	}
	if c := read("CommonPictures/Знак/Ext/Picture/Picture.png"); c != "dots" {
		t.Errorf("the picture is %q", c)
	}
	if c := read("Catalogs/Бренды/Ext/ObjectModule.bsl"); c != "text" {
		t.Errorf("the module is %q", c)
	}
	for _, f := range []string{"Catalogs/Бренды/Ext/Predefined.xml", "Catalogs/Бренды/Forms"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Error(f + " came too")
		}
	}
	if c := read("Configuration.xml"); strings.Contains(c, "Role.Нет") || !strings.Contains(c, "Version8_3_27") {
		t.Errorf("the configuration:\n%s", c)
	}
	for _, f := range []string{"Catalogs/Бренды.xml", "Catalogs/Товары.xml"} {
		c := read(f)
		if !strings.Contains(c, "GeneratedType") || !strings.Contains(c, "<Name>") || strings.Contains(c, "Dimension") || strings.Contains(c, "Form") {
			t.Errorf("%s is no stub:\n%s", f, c)
		}
	}
	if c := read("Documents/Скидка.xml"); !strings.Contains(c, "InformationRegister.Скидки") || strings.Contains(c, "InformationRegister.Цены") || strings.Contains(c, "Dimension") {
		t.Errorf("the recorder:\n%s", c)
	}
	if c := read("InformationRegisters/Скидки.xml"); !strings.Contains(c, "CatalogRef.Товары") || strings.Contains(c, "Form") || strings.Contains(c, "Command") {
		t.Errorf("the register:\n%s", c)
	}
}

// TestBuildAnotherWay: when stubs do not come out, the whole tree is loaded.
func TestBuildAnotherWay(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.stubs = "/LoadConfigFromFiles"
	if _, err := s.run(t, DeployOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	loads := 0
	for _, r := range s.runs {
		if r == "scratch /LoadConfigFromFiles" {
			loads++
		}
	}
	if loads != 3 { // stubs, the tree, the objects of the plan
		t.Errorf("runs %q", s.runs)
	}
	if !strings.Contains(s.out.String(), "Собирается из всех файлов проекта") {
		t.Errorf("the other way is not told:\n%s", s.out.String())
	}
}
