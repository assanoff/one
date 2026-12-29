// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/git"
)

const (
	goods   = "Catalogs/Товары.xml"
	reports = "Catalogs/Проверки.xml"
	list    = "Catalogs/Товары/Forms/Список.xml"
	inside  = "Catalogs/Товары/Forms/Список/Ext/Form.xml"
)

// newShopOf is a shop of two commits: the first has the goods, the second
// brings two catalogs more.
func newShopOf(t *testing.T) (s *shop, first, both map[string]string) {
	t.Helper()
	first = map[string]string{rootFile: rootXML("1", "Товары"), goods: brand("1")}
	s = newShop(t, first)
	s.AnyOrder = true
	both = with(first, rootFile, rootXML("1", "Товары", "Бренды", "Проверки"), brands, brand("б"), reports, brand("п"))
	return s, first, both
}

// only are the files of git in a base without some of the catalogs.
func only(files map[string]string, version string, catalogs ...string) map[string]string {
	c := map[string]string{}
	for f, text := range files {
		if f != rootFile && slices.Contains(catalogs, strings.TrimPrefix(objectKey(f), "Catalogs/")) {
			c[f] = text
		}
	}
	c[rootFile] = rootXML(version, catalogs...)
	return c
}

// pushed is the check after a push that left the main configuration these
// files; of the objects delivered, or all.
func (s *shop) pushed(t *testing.T, files map[string]string, delivered ...string) *Report {
	t.Helper()
	after := filepath.Join(t.TempDir(), "after.cf")
	cf, _ := json.Marshal(files)
	if err := os.WriteFile(after, cf, 0o644); err != nil {
		t.Fatal(err)
	}
	check := *s.Job
	check.Src, check.NoReport, check.Delivered = Source{Path: after}, true, delivered
	r, err := Pull(t.Context(), &check, false)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// drop commits the deletion of the file.
func (s *shop) drop(t *testing.T, files map[string]string, path string) {
	t.Helper()
	if _, err := git.Open(s.P.Root).Run(t.Context(), "rm", "-q", "--", path); err != nil {
		t.Fatal(err)
	}
	s.commit(t, files)
}

// forget makes the state of the project one of a version with no memory.
func (s *shop) forget(t *testing.T) {
	t.Helper()
	if err := os.Remove(s.memoryFile()); err != nil {
		t.Fatal(err)
	}
}

// wants checks what the report calls deleted there, not delivered and of
// neither known.
func (r *Report) wants(t *testing.T, when string, prod, deleted, ours, unsure []string) {
	t.Helper()
	for _, c := range []struct {
		name      string
		got, want []string
	}{
		{"prod", r.Prod, prod}, {"deleted", r.Deleted, deleted}, {"ours", r.Ours, ours}, {"unsure", r.Unsure, unsure},
	} {
		got, want := slices.Sorted(slices.Values(c.got)), slices.Sorted(slices.Values(c.want))
		if !slices.Equal(got, want) {
			t.Errorf("%s: %s %q, want %q", when, c.name, got, want)
		}
	}
	if len(r.Conflicts)+len(r.Old) > 0 {
		t.Errorf("%s: conflicts %q, old %v", when, r.Conflicts, r.Old)
	}
}

// TestNotDelivered: a new object the base has not seen is ours, before a
// push of the others, after it, before F7 and after; one deleted there is an
// edit of the base, both in one report.
func TestNotDelivered(t *testing.T) {
	t.Parallel()
	s, first, both := newShopOf(t)
	s.pull(t, first)
	s.commit(t, both)
	s.pull(t, first).wants(t, "nothing delivered", nil, nil, []string{rootFile, brands, reports}, nil)
	part := only(both, "1", "Товары", "Бренды")
	s.pushed(t, part, "Catalogs/Бренды").wants(t, "after the push", nil, nil, []string{rootFile, reports}, nil)
	s.pull(t, first).wants(t, "before F7, or rolled back", nil, nil, []string{rootFile, brands, reports}, nil)
	for range 2 {
		s.pull(t, part).wants(t, "after F7", nil, nil, []string{rootFile, reports}, nil)
	}

	s.pull(t, first).wants(t, "deleted there", []string{rootFile, brands}, []string{brands}, []string{reports}, nil)
	r := s.pull(t, first)
	r.wants(t, "still deleted", []string{rootFile, brands}, []string{brands}, []string{reports}, nil)
	if want := rootXML("1", "Товары", "Проверки"); string(r.root) != want {
		t.Errorf("Configuration.xml to apply:\n%s", r.root)
	}
	diff, err := os.ReadFile(r.Diff)
	if err != nil || strings.Count(string(diff), "deleted file mode") != 1 || !strings.Contains(string(diff), "-<Catalog>Бренды</Catalog>") ||
		strings.Contains(string(diff), "-<Catalog>Проверки") {
		t.Errorf("the patch, %v:\n%s", err, diff)
	}
	if got, err := s.Unknown(t.Context(), r.Prod); err != nil || !slices.Contains(got, brands) {
		t.Errorf("Unknown = %q, %v", got, err)
	}

	kept, err := os.ReadFile(s.memoryFile())
	if err != nil {
		t.Fatal(err)
	}
	s.pushed(t, both)
	s.pull(t, first).wants(t, "delivered over that, before F7", nil, nil, []string{rootFile, brands, reports}, []string{brands})
	if err := os.WriteFile(s.memoryFile(), kept, 0o644); err != nil { // as if there was no such push
		t.Fatal(err)
	}

	other := only(both, "1", "Товары", "Проверки")
	s.pushed(t, other, "Catalogs/Проверки").wants(t, "the rest delivered", []string{rootFile, brands}, []string{brands}, nil, nil)
	s.pull(t, other).wants(t, "and accepted", []string{rootFile, brands}, []string{brands}, nil, nil)
	if r := s.pull(t, both); !r.Same() {
		t.Errorf("all of it: %+v", r)
	}
	s.pull(t, other).wants(t, "deleted again", []string{rootFile, brands}, []string{brands}, nil, nil)
}

// TestNoMemory: without a comparison before this one, or without its commit,
// a file the base does not have is ours, and one says it does not know.
func TestNoMemory(t *testing.T) {
	t.Parallel()
	s, first, both := newShopOf(t)
	s.commit(t, both)
	all := []string{rootFile, brands, reports}
	s.pull(t, first).wants(t, "the first time", nil, nil, all, all[1:])
	s.pull(t, first).wants(t, "the second time", nil, nil, all, all[1:])
	part := only(both, "1", "Товары", "Бренды")
	s.pull(t, part).wants(t, "some came", nil, nil, []string{rootFile, reports}, []string{reports})
	if err := os.WriteFile(s.memoryFile(), []byte("head nosuch\ntree nosuch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.pull(t, first).wants(t, "a spoiled memory", nil, nil, all, all[1:])
}

// TestOldSnapshot: the snapshot an older version of one left serves for the
// memory it did not keep.
func TestOldSnapshot(t *testing.T) {
	t.Parallel()
	// A pull was the last: what it saw is in the snapshot.
	s, first, both := newShopOf(t)
	s.commit(t, both)
	part := only(both, "1", "Товары", "Бренды")
	s.pull(t, part)
	s.forget(t)
	s.pull(t, first).wants(t, "deleted there", []string{rootFile, brands}, []string{brands}, []string{reports}, []string{reports})

	// A push was: the snapshot is what it left, and the database may not
	// have it yet.
	s, first, both = newShopOf(t)
	s.commit(t, both)
	s.pull(t, first)
	s.pushed(t, part, "Catalogs/Бренды")
	s.forget(t)
	at := time.Now().Add(time.Minute)
	if err := os.Chtimes(s.dir("tree"), at, at); err != nil {
		t.Fatal(err)
	}
	s.pull(t, first).wants(t, "before F7", nil, nil, []string{rootFile, brands, reports}, []string{brands, reports})
	s.pull(t, part)
	s.pull(t, first).wants(t, "then deleted", []string{rootFile, brands}, []string{brands}, []string{reports}, []string{reports})

	// The same, but an object of old is gone.
	s, first, both = newShopOf(t)
	s.pull(t, first)
	s.commit(t, both)
	s.pull(t, first)
	s.pushed(t, both)
	s.forget(t)
	if err := os.Chtimes(s.dir("tree"), at, at); err != nil {
		t.Fatal(err)
	}
	s.pull(t, only(both, "1", "Бренды", "Проверки")).
		wants(t, "goods deleted", []string{rootFile, goods}, []string{goods}, nil, nil)
}

// TestDeletedInGit: what git deleted, the push took away and git has again
// is not deleted there.
func TestDeletedInGit(t *testing.T) {
	for _, by := range []string{"a push", "a push before F7", "hand", "hand, compared before"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			s, _, both := newShopOf(t)
			s.commit(t, both)
			s.pull(t, both)
			less := only(both, "1", "Товары", "Бренды")
			s.drop(t, less, reports)
			if by != "hand" {
				s.pull(t, both)
			}
			switch by {
			case "a push":
				s.pushed(t, less)
				s.pull(t, less)
			case "a push before F7":
				s.pushed(t, less)
				s.pull(t, both)
			}
			s.commit(t, both)
			s.pull(t, less).wants(t, "back in git", nil, nil, []string{rootFile, reports}, nil)
			s.pull(t, both)
			s.pull(t, less).wants(t, "delivered and deleted there", []string{rootFile, reports}, []string{reports}, nil, nil)
		})
	}
}

// TestTakenFromProd: an object made there and brought to git is known to
// have been there.
func TestTakenFromProd(t *testing.T) {
	t.Parallel()
	s, first, both := newShopOf(t)
	s.pull(t, both).wants(t, "made there", []string{rootFile, brands, reports}, nil, nil, nil)
	s.commit(t, both)
	s.pull(t, first).wants(t, "deleted there", []string{rootFile, brands, reports}, []string{brands, reports}, nil, nil)
}

// TestPartOfObject: a form that has not come leaves the object ours to
// deliver; one deleted there takes the line of the object with it.
func TestPartOfObject(t *testing.T) {
	t.Parallel()
	forms := func(names ...string) string {
		text := "<ChildObjects>"
		for _, n := range names {
			text += "<Form>" + n + "</Form>"
		}
		return brand(text + "</ChildObjects>")
	}
	first := map[string]string{rootFile: rootXML("1", "Товары", "Бренды"), goods: forms(), brands: brand("1")}
	next := with(first, goods, forms("Список"), list, "<form/>\n", inside, "<Form/>\n", brands, brand("2"))
	s := newShop(t, first)
	s.AnyOrder = true
	s.pull(t, first)
	s.commit(t, next)
	some := with(first, brands, brand("2"))
	r := s.pull(t, some)
	if len(r.Prod)+len(r.Conflicts)+len(r.Unsure) > 0 || !slices.Contains(r.Ours, list) || !slices.Contains(r.Ours, inside) {
		t.Errorf("the form has not come: %+v", r)
	}
	r = s.pull(t, with(some, goods, strings.Replace(forms(), "Бренды", "Другие", 1)))
	if !slices.Equal(r.Conflicts, []string{goods}) || len(r.Prod) > 0 {
		t.Errorf("the object edited there: %+v", r)
	}
	if r = s.pull(t, next); !r.Same() {
		t.Errorf("delivered: %+v", r)
	}
	for range 2 {
		s.pull(t, some).wants(t, "the form deleted there", []string{goods, list, inside}, []string{list, inside}, nil, nil)
	}
	s.commit(t, with(next, list, "<form>2</form>\n"))
	r = s.pull(t, some)
	if !slices.Equal(r.Conflicts, []string{list}) || !slices.Equal(r.Deleted, []string{list, inside}) {
		t.Errorf("deleted there, edited here: %+v", r)
	}
}

// TestRootEdited: a property changed there is an edit of Configuration.xml
// as it was, and what has not come stays on the list that goes to git.
func TestRootEdited(t *testing.T) {
	t.Parallel()
	s, first, both := newShopOf(t)
	s.pull(t, first)
	s.commit(t, both)
	part := only(both, "1", "Товары", "Бренды")
	s.pull(t, part)
	r := s.pull(t, with(part, rootFile, rootXML("2", "Товары", "Бренды", "Свой")))
	r.wants(t, "edited there", []string{rootFile}, nil, []string{reports}, nil)
	if want := rootXML("2", "Товары", "Бренды", "Проверки", "Свой"); string(r.root) != want {
		t.Errorf("Configuration.xml to apply:\n%s", r.root)
	}
	diff, err := os.ReadFile(r.Diff)
	if err != nil || strings.Contains(string(diff), "-<Catalog>") || !strings.Contains(string(diff), "+<Catalog>Свой</Catalog>") {
		t.Errorf("the patch, %v:\n%s", err, diff)
	}
}

// TestPut: what was deleted there goes from the working tree, what has not
// come stays.
func TestPut(t *testing.T) {
	t.Parallel()
	s, _, both := newShopOf(t)
	both = with(both, module, "// 1\n")
	s.commit(t, both)
	s.pull(t, only(both, "1", "Товары", "Бренды"))
	r := s.pull(t, with(only(both, "1", "Товары"), goods, brand("2")))
	if err := s.put(r); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]string{
		rootFile: rootXML("1", "Товары", "Проверки"), goods: brand("2"), brands: "", module: "", reports: both[reports],
	} {
		got, err := os.ReadFile(filepath.Join(s.P.Root, filepath.FromSlash(f)))
		if string(got) != want || err != nil && want != "" {
			t.Errorf("%s: %q, %v", f, got, err)
		}
	}
}

// TestMemoryKept: -n, a release and a .cf file after the base itself write
// nothing.
func TestMemoryKept(t *testing.T) {
	t.Parallel()
	s, first, both := newShopOf(t)
	s.commit(t, both)
	s.pull(t, both)
	was, err := os.ReadFile(s.memoryFile())
	if err != nil {
		t.Fatal(err)
	}
	if m := parseMemory(string(was)); m.String() != string(was) || !m.agent || m.head == "" || m.tree == "" {
		t.Errorf("read back:\n%s\nis\n%s", was, m)
	}
	kept := newMemory()
	kept.last["Catalogs/Товары.xml"] = "b0"
	if got := parseMemory(kept.String()).last; !maps.Equal(got, kept.last) {
		t.Errorf("last read back = %v", got)
	}
	cf, _ := json.Marshal(first)
	file := filepath.Join(t.TempDir(), "shop.cf")
	if err := os.WriteFile(file, cf, 0o644); err != nil {
		t.Fatal(err)
	}
	s.Src = Source{Path: file}
	r, err := Pull(t.Context(), s.Job, false)
	if err != nil {
		t.Fatal(err)
	}
	r.wants(t, "an old .cf file", nil, nil, []string{rootFile, brands, reports}, []string{brands, reports})
	s.P.Preview = true
	if _, err := s.compare(t.Context()); err != nil {
		t.Error(err)
	}
	if now, _ := os.ReadFile(s.memoryFile()); string(now) != string(was) {
		t.Errorf("the memory:\n%s\nwas\n%s", now, was)
	}
}

func TestParentOf(t *testing.T) {
	for path, want := range map[string]string{
		rootFile: "", goods: "", list: goods, inside: "",
		"Catalogs/Товары/Ext/ObjectModule.bsl":        "",
		"Subsystems/А/Subsystems/Б.xml":               "Subsystems/А.xml",
		"Subsystems/А/Subsystems/Б/Subsystems/В.xml":  "Subsystems/А/Subsystems/Б.xml",
		"Catalogs/Товары/Forms/Список/Ext/Form/x.xml": "",
	} {
		if got := parentOf(path); got != want {
			t.Errorf("parentOf(%s) = %q, want %q", path, got, want)
		}
	}
}
