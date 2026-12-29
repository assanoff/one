// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/git"
)

// rootConf is a Configuration.xml of this version, with these objects.
func rootConf(version string, objects ...string) string {
	var b strings.Builder
	b.WriteString("\ufeff<MetaDataObject>\n<Configuration>\n<Properties>\n<Name>Магазин</Name>\n<Version>" + version +
		"</Version>\n</Properties>\n<ChildObjects>\n")
	for _, o := range objects {
		kind, name, _ := strings.Cut(o, ".")
		b.WriteString("<" + kind + ">" + name + "</" + kind + ">\n")
	}
	b.WriteString("</ChildObjects>\n</Configuration>\n</MetaDataObject>\n")
	return b.String()
}

// TestHad: a version of a file git had once is known, one it never had is
// not, and a Configuration.xml into which a merge put a new object is made of
// what git had, while an edit of it is not.
func TestHad(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := git.Init(ctx, root); err != nil {
		t.Skip("нет git:", err)
	}
	r := git.Open(root)
	const catalog, conf = "Catalogs/Товары.xml", "Configuration.xml"
	at := time.Now()
	commit := func(msg string, files map[string]string) {
		t.Helper()
		at = at.Add(time.Minute) // else git takes a file of the same size for the same
		for f, text := range files {
			put(t, root, f, text, at)
		}
		for _, args := range [][]string{
			{"add", "-A"},
			{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", msg},
		} {
			if _, err := r.Run(ctx, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	commit("1", map[string]string{catalog: "<a>1</a>\n", conf: rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары")})
	commit("2", map[string]string{catalog: "<a>2</a>\n"})
	commit("3", map[string]string{
		catalog: "<a>3</a>\n",
		conf:    rootConf("1.0.2", "Catalog.Поставщики", "Catalog.Склады", "Catalog.Товары"),
	})
	for _, tc := range []struct {
		name, path, text string
		had              bool
	}{
		{"HEAD's", catalog, "<a>3</a>\n", true},
		{"an older one", catalog, "<a>1</a>\n", true},
		{"an edit", catalog, "<a>4</a>\n", false},
		{"not there", catalog, "", false},
		{"never in git", "Catalogs/Чужой.xml", "<a>1</a>\n", false},
		{"no merge", conf, rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары"), true},
		{"merged", conf, rootConf("1.0.1", "Catalog.Поставщики", "Catalog.Склады", "Catalog.Товары"), true},
		{"another version", conf, rootConf("1.0.9", "Catalog.Склады", "Catalog.Товары"), false},
		{"an object of its own", conf, rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары", "Catalog.Чужой"), false},
		{"another order", conf, rootConf("1.0.1", "Catalog.Товары", "Catalog.Склады"), true},
	} {
		blob := ""
		if tc.text != "" {
			put(t, root, "blob", tc.text, at)
			out, err := r.Run(ctx, "hash-object", "-w", "blob")
			if err != nil {
				t.Fatal(err)
			}
			blob = strings.TrimSpace(out)
		}
		if had, err := Had(ctx, r, tc.path, blob); err != nil || had != tc.had {
			t.Errorf("%s: Had = %v, %v; want %v", tc.name, had, err, tc.had)
		}
	}
}

// TestMixed: the Configuration.xml of a base that some of the objects of a
// commit came to is made of the two versions of git; anything else in it is
// an edit.
func TestMixed(t *testing.T) {
	was := []byte(rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары"))
	now := []byte(rootConf("1.0.2", "Catalog.Бренды", "Catalog.Клиенты", "Catalog.Товары"))
	for _, tc := range []struct {
		name, text string
		mixed      bool
	}{
		{"some of the new", rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары", "Catalog.Клиенты"), true},
		{"the new version of the configuration", rootConf("1.0.2", "Catalog.Склады", "Catalog.Товары"), true},
		{"a version of its own", rootConf("1.0.3", "Catalog.Склады", "Catalog.Товары"), false},
		{"an object of its own", rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары", "Catalog.Чужой"), false},
		{"without what both have", rootConf("1.0.1", "Catalog.Склады", "Catalog.Клиенты"), false},
		{"without a property", strings.Replace(rootConf("1.0.1", "Catalog.Склады", "Catalog.Товары"), "<Name>Магазин</Name>\n", "", 1), false},
		{"something outside of the parts", strings.Replace(rootConf("1.0.1", "Catalog.Товары"), "<Configuration>\n", "<Configuration>\n<x/>\n", 1), false},
	} {
		if got, err := Mixed([]byte(tc.text), was, now); err != nil || got != tc.mixed {
			t.Errorf("%s: %v, %v", tc.name, got, err)
		}
	}
}

func TestSameButSpelledOut(t *testing.T) {
	const std = "<StandardAttributes>\n<xr:StandardAttribute name=\"Code\"/>\n</StandardAttributes>\n"
	doc := func(inside string) []byte {
		return []byte("<MetaDataObject>\r\n<Catalog>\n" + inside + "<Name>Товары</Name>\n</Catalog>\n</MetaDataObject>\n")
	}
	if SpellsOut(doc("")) || !SpellsOut(doc(std)) {
		t.Error("SpellsOut")
	}
	for _, tc := range []struct {
		name, a, b string
		same       bool
	}{
		{"new", std, "", true},
		{"both have them", std, strings.Replace(std, "Code", "Description", 1), true},
		{"another property", std + "<Comment>x</Comment>\n", "", false},
		{"tabular sections", "<StandardTabularSections>" + std + "</StandardTabularSections>", "", false},
	} {
		if got := SameButSpelledOut(doc(tc.a), doc(tc.b)); got != tc.same {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
