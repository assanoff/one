// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	brands = "Catalogs/Бренды.xml"
	module = "Catalogs/Бренды/Ext/ObjectModule.bsl"
	form   = "Catalogs/Бренды/Forms/Список/Ext/Form.bin"
)

func brand(text string) string {
	return "<MetaDataObject><Catalog><Name>Бренды</Name>" + text + "</Catalog></MetaDataObject>\n"
}

// brandShop is a shop whose second commit brings the catalog of brands, with
// a base one push --merge has delivered it to.
func brandShop(t *testing.T) (s *shop, git, merged map[string]string) {
	t.Helper()
	s = newShop(t, map[string]string{rootFile: rootXML("1", "Товары"), "Catalogs/Товары.xml": brand("1")})
	git = map[string]string{
		rootFile: rootXML("1", "Товары", "Бренды"), "Catalogs/Товары.xml": brand("1"),
		brands: brand(""), module: "// 1\n", form: "форма",
	}
	s.commit(t, git)
	merged = with(git, brands, brand(spelled))
	return s, git, merged
}

// with is files with pairs of a path and a text put over.
func with(files map[string]string, pairs ...string) map[string]string {
	c := map[string]string{}
	for f, text := range files {
		c[f] = text
	}
	for i := 0; i < len(pairs); i += 2 {
		c[pairs[i]] = pairs[i+1]
	}
	return c
}

func (s *shop) pull(t *testing.T, files map[string]string) *Report {
	t.Helper()
	s.dumps(files, nil)
	r, err := Pull(t.Context(), s.Job, false)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// asked is how many answers of the Designer are remembered.
func (s *shop) asked(t *testing.T) (same, other int) {
	t.Helper()
	data, err := os.ReadFile(s.answersFile())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count("\n"+string(data), "\n= "), strings.Count("\n"+string(data), "\n! ")
}

// TestDeliveredObject: a new object a merge wrote in other words is no edit,
// the Designer is asked of it once, and an edit of it is one whatever else
// is in other words.
func TestDeliveredObject(t *testing.T) {
	s, _, merged := brandShop(t)
	for _, tc := range []struct {
		name        string
		files       map[string]string
		prod, noise []string
		loads       int // of a .cf: one for the snapshot, none for a question
		same, other int // answers in all
	}{
		{"delivered", merged, nil, []string{brands}, 1, 1, 0},
		{"another edit there", with(merged, "Catalogs/Товары.xml", brand("2")), []string{"Catalogs/Товары.xml"}, []string{brands}, 1, 1, 0},
		{"its module", with(merged, module, "// 2\n"), []string{module}, []string{brands}, 1, 1, 0},
		{"its property", with(merged, brands, brand(spelled+"<Comment/>")), []string{brands}, nil, 1, 1, 0},
		{"a standard attribute", with(merged, brands, brand("<StandardAttributes>другое</StandardAttributes>")), []string{brands}, nil, 1, 1, 1},
		{"the same", with(merged, brands, brand("<StandardAttributes>другое</StandardAttributes>")), []string{brands}, nil, 0, 1, 1},
		{"its form", with(merged, form, "другая форма"), []string{form}, []string{brands}, 1, 1, 1},
		{"the form in the newer format", with(merged, form, newer+"форма"), []string{form}, []string{brands}, 1, 1, 1},
	} {
		s.loads = 0
		r := s.pull(t, tc.files)
		same, other := s.asked(t)
		if !slices.Equal(r.Prod, tc.prod) || !slices.Equal(r.Noise, tc.noise) || len(r.Conflicts)+len(r.Ours) > 0 || !r.BaseIsHead {
			t.Errorf("%s: %+v", tc.name, r)
		}
		if s.loads != tc.loads || same != tc.same || other != tc.other {
			t.Errorf("%s: %d loads, answers %d and %d", tc.name, s.loads, same, other)
		}
	}
}

// TestDeliveredForm: only of what a push has just brought from HEAD the
// Designer is asked about the form too, and the answer stays.
func TestDeliveredForm(t *testing.T) {
	s, _, merged := brandShop(t)
	merged[form] = newer + "форма"
	s.Delivered, s.FromHead = []string{"Catalogs/Бренды"}, true
	if r := s.pull(t, merged); !r.Same() || !slices.Equal(r.Noise, []string{form, brands}) && !slices.Equal(r.Noise, []string{brands, form}) {
		t.Errorf("after the push: %+v", r)
	}
	s.Delivered, s.FromHead = nil, false
	if r := s.pull(t, with(merged, "Catalogs/Товары.xml", brand("2"))); !slices.Equal(r.Prod, []string{"Catalogs/Товары.xml"}) || len(r.Noise) != 2 {
		t.Errorf("later: %+v", r)
	}
	if got, err := s.Unknown(t.Context(), []string{form, brands, "Catalogs/Товары.xml"}); err != nil ||
		!slices.Equal(got, []string{"Catalogs/Товары.xml"}) {
		t.Errorf("Unknown = %q, %v", got, err)
	}
}

// TestNoAnswer: without an answer of the Designer the file is an edit, and
// the next pull asks again; so it is when the load did not take the file or
// the report names something else.
func TestNoAnswer(t *testing.T) {
	s, _, merged := brandShop(t)
	s.kind = "Нечто"
	merged = with(merged, brands, brand("<StandardAttributes>другое</StandardAttributes>"))
	if r := s.pull(t, merged); !slices.Equal(r.Prod, []string{brands}) {
		t.Errorf("a report of something else: %+v", r)
	}
	for _, key := range []string{"/LoadConfigFromFiles", "/CompareCfg", ""} {
		s, _, merged := brandShop(t)
		same, other := 0, 0
		if s.fails = key; key == "" {
			s.other, other = func(string) string { return brand("не то") }, 1
		}
		r := s.pull(t, merged)
		if !slices.Equal(r.Prod, []string{brands}) {
			t.Errorf("%s: %+v", key, r)
		}
		if a, b := s.asked(t); a != same || b != other || key != "" && s.failed != 1 {
			t.Errorf("%s: answers %d and %d, failed %d times", key, a, b, s.failed)
		}
		if key == "" {
			continue
		}
		s.fails, s.loads = "", 0
		if r = s.pull(t, merged); !r.Same() || s.loads != 1 { // the base has git's file: the .cf anew
			t.Errorf("%s, again: %d loads, %+v", key, s.loads, r)
		}
	}
}

// TestNotAsked: a release has the files of git, and -n starts nothing.
func TestNotAsked(t *testing.T) {
	s, _, merged := brandShop(t)
	s.Exact = true
	if r := s.pull(t, merged); !slices.Equal(r.Prod, []string{brands}) {
		t.Errorf("a release: %+v", r)
	}
	s.Exact, s.P.Preview = false, true
	if r, err := s.compare(t.Context()); err != nil || !slices.Equal(r.Prod, []string{brands}) {
		t.Errorf("a preview: %+v, %v", r, err)
	}
	if same, other := s.asked(t); same+other > 0 {
		t.Error("the Designer was asked")
	}
}

// TestDeliveredThenEdited: git went on since the delivery, so the base has
// an older version in other words: ours to deliver, no conflict.
func TestDeliveredThenEdited(t *testing.T) {
	s, git, merged := brandShop(t)
	next := with(git, brands, brand("<Comment/>"))
	s.commit(t, next)
	for range 2 {
		r := s.pull(t, merged)
		if len(r.Prod)+len(r.Conflicts)+len(r.Old) > 0 || !slices.Equal(r.Ours, []string{brands}) || r.BaseIsHead {
			t.Errorf("not delivered: %+v", r)
		}
	}
	if r := s.pull(t, with(merged, brands, brand(spelled+"<Comment/>"))); !r.Same() || !r.BaseIsHead {
		t.Errorf("delivered: %+v", r)
	}
	if r := s.pull(t, with(merged, brands, brand(spelled+"<Comment>x</Comment>"))); !slices.Equal(r.Conflicts, []string{brands}) &&
		!slices.Equal(r.Prod, []string{brands}) {
		t.Errorf("edited there: %+v", r)
	}
}

// TestPartDelivered: some of the new objects of a commit came, so the
// Configuration.xml is of no commit, and nobody edited it.
func TestPartDelivered(t *testing.T) {
	first := map[string]string{rootFile: rootXML("1", "Товары"), "Catalogs/Товары.xml": brand("1")}
	s := newShop(t, first)
	next := with(first, rootFile, rootXML("1", "Товары", "А", "Б", "В"),
		"Catalogs/А.xml", brand("А"), "Catalogs/Б.xml", brand("Б"), "Catalogs/В.xml", brand("В"))
	s.commit(t, next)
	s.AnyOrder = true
	for _, tc := range []struct {
		root     string
		conflict []string
	}{
		{rootXML("1", "Товары", "Б"), nil},
		{rootXML("1", "Б", "Товары"), nil},
		{rootXML("1", "Товары", "Б", "Чужой"), []string{rootFile}},
		{rootXML("2", "Товары", "Б"), []string{rootFile}},
		{rootXML("1", "Б"), []string{rootFile}},
	} {
		r := s.pull(t, with(first, rootFile, tc.root, "Catalogs/Б.xml", brand("Б"+spelled)))
		if !slices.Equal(r.Conflicts, tc.conflict) || len(r.Prod) > 0 || !slices.Equal(r.Noise, []string{"Catalogs/Б.xml"}) {
			t.Errorf("%s: %+v", tc.root, r)
		}
		if want := tc.conflict == nil; slices.Contains(r.Ours, rootFile) != want {
			t.Errorf("%s: ours %q", tc.root, r.Ours)
		}
	}
}

func TestPartName(t *testing.T) {
	for path, want := range map[string]string{
		"Catalogs/Бренды.xml":                               "Catalog.Бренды",
		"Catalogs/Бренды/Ext/Predefined.xml":                "Catalog.Бренды",
		"Catalogs/Бренды/Forms/Список.xml":                  "Catalog.Бренды.Form.Список",
		"Catalogs/Бренды/Forms/Список/Ext/Form.bin":         "Catalog.Бренды.Form.Список",
		"Catalogs/Бренды/Templates/Макет/Ext/Template.xml":  "Catalog.Бренды.Template.Макет",
		"Subsystems/Бренды/Subsystems/А/Subsystems/Б.xml":   "Catalog.Бренды.Subsystem.А.Subsystem.Б",
		"Catalogs/Бренды/Ext/Form/Items/Картинка/Pic.xml":   "Catalog.Бренды",
		filepath.ToSlash("Catalogs/Бренды/Ext/Help.xml"):    "Catalog.Бренды",
		"Catalogs/Бренды/Commands/Печать/Ext/Something.xml": "Catalog.Бренды.Command.Печать",
	} {
		if got := partName("Catalog.Бренды", path); got != want {
			t.Errorf("partName(%s) = %s, want %s", path, got, want)
		}
	}
}
