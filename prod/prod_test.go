// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// TestFind: the .cf of a project is <name>.cf; no other name is guessed.
func TestFind(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"shop.cf", "prefix_crm.cf"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]Source{
		"shop":       {Path: filepath.Join(dir, "shop.cf")},
		"shop.cf":    {Path: filepath.Join(dir, "shop.cf")},
		"prefix_crm": {Path: filepath.Join(dir, "prefix_crm.cf")},
	} {
		if got, err := Find(dir, name); err != nil || got != want {
			t.Errorf("Find(%s) = %+v, %v", name, got, err)
		}
	}
	for _, name := range []string{"crm", "none"} {
		if _, err := Find(dir, name); !errors.Is(err, config.ErrNotFound) {
			t.Errorf("Find(%s): %v", name, err)
		}
	}
	all, err := All(dir)
	if err != nil || !slices.Equal(all, []string{"prefix_crm", "shop"}) {
		t.Errorf("All = %+v, %v", all, err)
	}
}

func TestCopyHashed(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.cf")
	if err := os.WriteFile(src, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "prod", "prod.cf")
	sum, err := copyHashed(src, dst, 3)
	if err != nil || sum != "a9993e364706816aba3e25717850c26c9cd0d89d" {
		t.Fatalf("copyHashed = %s, %v", sum, err)
	}
	if _, err := copyHashed(src, dst, 4); err == nil {
		t.Error("a short copy is accepted")
	}
	if data, _ := os.ReadFile(dst); string(data) != "abc" {
		t.Errorf("a failed copy spoiled the old one: %q", data)
	}
}

func TestStamp(t *testing.T) {
	dir := t.TempDir()
	cf := filepath.Join(dir, "shop.cf")
	if err := os.WriteFile(cf, []byte("cf"), 0o644); err != nil {
		t.Fatal(err)
	}
	j := &Job{Src: Source{Path: cf}, P: &project.Project{Root: dir}}
	if err := os.MkdirAll(j.dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(cf)
	if err := j.writeStamp(stamp{Date: "2026-12-18", SHA1: "x", Size: st.Size(), Mod: st.ModTime()}); err != nil {
		t.Fatal(err)
	}
	old, ok := j.readStamp()
	if !ok || old.Date != "2026-12-18" {
		t.Fatalf("readStamp = %+v, %v", old, ok)
	}
	if same, err := j.unchanged(old); err != nil || !same {
		t.Errorf("unchanged = %v, %v", same, err)
	}
	at := time.Now().Add(time.Hour)
	if err := os.Chtimes(cf, at, at); err != nil {
		t.Fatal(err)
	}
	if same, _ := j.unchanged(old); same {
		t.Error("a newer .cf is the same")
	}
}

func TestReportSame(t *testing.T) {
	r := &Report{Noise: []string{"Configuration.xml"}}
	if !r.Same() {
		t.Error("noise is a difference")
	}
	r.Old = []Old{{Path: "x"}}
	if r.Same() {
		t.Error("a lost edit is no difference")
	}
}

// shop is a project with one commit over a fake platform, whose .cf is the
// JSON of its files.
type shop struct {
	*Job
	loads  int                 // runs of the Designer that loaded a .cf
	base   map[string]string   // the files of the configuration in the scratch base
	other  func(string) string // what a dump makes of a file loaded from files
	kind   string              // what the names in a report start with
	fails  string              // the key of the Designer that fails
	failed int
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for f, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

func newShop(t *testing.T, files map[string]string) *shop {
	t.Helper()
	root := t.TempDir()
	if err := git.Init(t.Context(), root); err != nil {
		t.Skip("нет git:", err)
	}
	s := &shop{kind: "Справочник.", other: strings.Clone}
	r := &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
	r.Exec = func(_ context.Context, _ string, args []string) error {
		if args[0] == "CREATEINFOBASE" {
			return nil
		}
		opt := args[slices.Index(args, "/Out")+2:]
		listed := func() []string {
			i := slices.Index(opt, "-listFile")
			if i < 0 {
				return nil
			}
			list, _ := os.ReadFile(opt[i+1])
			return strings.Fields(strings.TrimPrefix(string(list), "\ufeff"))
		}
		if opt[0] == s.fails {
			s.failed++
			return errors.New("1cv8: код возврата 1")
		}
		switch opt[0] {
		case "/LoadCfg":
			s.loads++
			var err error
			s.base, err = readCF(opt[1])
			return err
		case "/LoadConfigFromFiles":
			for _, f := range listed() {
				text, err := os.ReadFile(f)
				rel, _ := filepath.Rel(opt[1], f)
				if err != nil {
					return err
				}
				s.base[filepath.ToSlash(rel)] = s.other(string(text))
			}
		case "/DumpConfigToFiles":
			files, names := maps.Clone(s.base), listed()
			if names == nil {
				if err := os.RemoveAll(opt[1]); err != nil {
					return err
				}
			}
			maps.DeleteFunc(files, func(f, _ string) bool {
				return names != nil && !slices.Contains(names, partOf(f))
			})
			write(t, opt[1], files)
		case "/CompareCfg":
			cf, err := readCF(opt[slices.Index(opt, "-FirstFile")+1])
			if err != nil {
				return err
			}
			return os.WriteFile(opt[slices.Index(opt, "-ReportFile")+1], []byte(s.differ(cf, s.base)), 0o644)
		case "/DumpCfg":
			cf, _ := json.Marshal(s.base)
			return os.WriteFile(opt[1], cf, 0o644)
		}
		return nil
	}
	s.Job = &Job{P: &project.Project{Root: root, Name: "shop", Runner: r}}
	write(t, root, map[string]string{".gitignore": ".one/\n"})
	s.commit(t, files)
	return s
}

func readCF(cf string) (map[string]string, error) {
	files := map[string]string{}
	data, err := os.ReadFile(cf)
	return files, errors.Join(err, json.Unmarshal(data, &files))
}

// partOf is the name the Designer dumps the file by: Catalog.Товары,
// Catalog.Товары.Form.ФормаСписка.
func partOf(f string) string {
	p := strings.Split(strings.TrimSuffix(f, ".xml"), "/")
	switch {
	case len(p) == 1:
		return p[0]
	case len(p) > 3 && p[2] == "Forms":
		return strings.TrimSuffix(p[0], "s") + "." + p[1] + ".Form." + p[3]
	}
	return strings.TrimSuffix(p[0], "s") + "." + p[1]
}

// What a merge writes into a new object, meaning nothing.
const (
	spelled = "<StandardAttributes>как было</StandardAttributes>"
	newer   = "новый формат: "
)

// differ is the Designer's report of two configurations: it takes no notice
// of the words of a merge.
func (s *shop) differ(a, b map[string]string) string {
	means := strings.NewReplacer(spelled, "", newer, "")
	all := maps.Clone(a)
	maps.Copy(all, b)
	report := "\ufeff\t***- Объект изменен\r\n\r\n"
	for _, f := range slices.Sorted(maps.Keys(all)) {
		if means.Replace(a[f]) != means.Replace(b[f]) {
			report += "\t\t- ***" + s.kind + strings.TrimSuffix(strings.Split(f, "/")[1], ".xml") + "\r\n"
		}
	}
	return report
}

func (s *shop) commit(t *testing.T, files map[string]string) {
	t.Helper()
	write(t, s.P.Root, files)
	for _, args := range [][]string{
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"},
	} {
		if _, err := git.Open(s.P.Root).Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
}

// dumps makes the base the source, with these files; err is what the agent
// answers after half of the .cf.
func (s *shop) dumps(files map[string]string, err error) {
	s.Src = Source{Dump: &Dump{Base: "shop-prod", Agent: "loc", Fetch: func(_ context.Context, dst string) (string, error) {
		cf, _ := json.Marshal(files)
		if err != nil {
			cf = cf[:len(cf)/2]
		}
		return "shop-prod-1-db.cf", errors.Join(err, os.MkdirAll(filepath.Dir(dst), 0o755), os.WriteFile(dst, cf, 0o644))
	}}}
}

// TestPullDump: the dump of a base is compared as a .cf file is and lies on
// the disk once, one that did not come changes nothing, the same one again
// is not loaded, and a check after a push leaves the report of the last
// comparison alone.
func TestPullDump(t *testing.T) {
	v1 := map[string]string{"Configuration.xml": "<a/>\n", "Catalogs/Товары.xml": "<a>1</a>\n"}
	fixed := map[string]string{"Configuration.xml": "<a/>\n", "Catalogs/Товары.xml": "<a>2</a>\n"}
	s := newShop(t, v1)
	state := func(f string) string {
		b, _ := os.ReadFile(filepath.Join(stateDir(s.P.Root), f))
		return string(b)
	}
	lies := func() {
		t.Helper()
		left, _ := filepath.Glob(filepath.Join(stateDir(s.P.Root), "prod.cf*"))
		if len(left) != 1 || filepath.Base(left[0]) != "prod.cf" {
			t.Errorf("the .cf in .one/prod: %q", left)
		}
	}
	s.dumps(fixed, nil)
	r, err := Pull(t.Context(), s.Job, false)
	if err != nil {
		t.Fatal(err)
	}
	lies()
	if !slices.Equal(r.Prod, []string{"Catalogs/Товары.xml"}) || r.Agent != "loc" || r.CF != "shop-prod-1-db.cf" ||
		time.Since(r.Checked) > time.Minute || s.loads != 1 {
		t.Errorf("%d loads, report %+v", s.loads, r)
	}
	if last, err := LastReport(s.P.Root); err != nil || last.Agent != "loc" || !last.Checked.Equal(r.Checked) {
		t.Errorf("last report %+v, %v", last, err)
	}

	stamp, cf, patch := state("cf.sha1"), state("prod.cf"), state("prod.diff")
	s.dumps(v1, errors.New("обрыв"))
	if _, err := Pull(t.Context(), s.Job, false); err == nil || !strings.Contains(err.Error(), "обрыв") {
		t.Errorf("a broken download: %v", err)
	}
	lies()
	if state("cf.sha1") != stamp || state("prod.cf") != cf {
		t.Error("a broken download changed the snapshot")
	}

	s.dumps(fixed, nil)
	if r, err = Pull(t.Context(), s.Job, false); err != nil || s.loads != 1 || len(r.Prod) != 1 {
		t.Errorf("the same dump: %d loads, %+v, %v", s.loads, r, err)
	}

	after := filepath.Join(t.TempDir(), "after.cf")
	data, _ := json.Marshal(v1)
	if err := os.WriteFile(after, data, 0o644); err != nil {
		t.Fatal(err)
	}
	report := state("report.json")
	check := *s.Job
	check.Src, check.NoReport = Source{Path: after}, true
	if r, err = Pull(t.Context(), &check, false); err != nil || !r.Same() {
		t.Errorf("after the push: %+v, %v", r, err)
	}
	if state("report.json") != report || state("prod.diff") != patch {
		t.Error("the check after a push took the place of the report before it")
	}
	lies()
}

// TestUnknown: of the files that differ only those git never had count.
func TestUnknown(t *testing.T) {
	old := map[string]string{"Configuration.xml": "<a/>\n", "Catalogs/Товары.xml": "<a>1</a>\n", "Catalogs/Склады.xml": "<a>1</a>\n"}
	s := newShop(t, old)
	s.commit(t, map[string]string{"Catalogs/Товары.xml": "<a>2</a>\n", "Catalogs/Склады.xml": "<a>2</a>\n"})
	s.dumps(map[string]string{"Configuration.xml": "<a/>\n", "Catalogs/Товары.xml": "<a>1</a>\n", "Catalogs/Склады.xml": "<a>9</a>\n"}, nil)
	if _, err := Pull(t.Context(), s.Job, false); err != nil {
		t.Fatal(err)
	}
	got, err := s.Unknown(t.Context(), []string{"Catalogs/Товары.xml", "Catalogs/Склады.xml", "Catalogs/Нет.xml"})
	if want := []string{"Catalogs/Склады.xml", "Catalogs/Нет.xml"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("Unknown = %q, %v; want %q", got, err, want)
	}
}

// rootXML is a Configuration.xml with the catalogs in this order.
func rootXML(version string, catalogs ...string) string {
	return "<MetaDataObject><Configuration><Properties><Version>" + version + "</Version></Properties><ChildObjects>\n<Catalog>" +
		strings.Join(catalogs, "</Catalog>\n<Catalog>") + "</Catalog>\n</ChildObjects></Configuration></MetaDataObject>\n"
}

// TestAnyOrder: one push --merge leaves a base its order of the objects. Told
// so, a comparison names it and calls it no edit; a release must have ours.
func TestAnyOrder(t *testing.T) {
	const root = "Configuration.xml"
	s := newShop(t, map[string]string{root: rootXML("1", "А", "Б", "В")})
	s.commit(t, map[string]string{root: rootXML("1", "В", "А", "Б"), "Catalogs/А.xml": "<a>2</a>\n"})
	for _, tc := range []struct {
		name      string
		root      string
		any       bool
		same      bool
		reordered bool
		prod      []string // edits: in Prod or Conflicts
	}{
		{"as in HEAD", rootXML("1", "В", "А", "Б"), true, true, false, nil},
		{"another order", rootXML("1", "Б", "В", "А"), true, true, true, nil},
		{"another order of a release", rootXML("1", "Б", "В", "А"), false, false, false, []string{root}},
		{"another set", rootXML("1", "Б", "В", "А", "Г"), true, false, false, []string{root}},
		{"another property", rootXML("2", "Б", "В", "А"), true, false, false, []string{root}},
	} {
		s.AnyOrder = tc.any
		s.dumps(map[string]string{root: tc.root, "Catalogs/А.xml": "<a>2</a>\n"}, nil)
		r, err := Pull(t.Context(), s.Job, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Concat(r.Prod, r.Conflicts); r.Same() != tc.same || r.Reordered != tc.reordered || !slices.Equal(got, tc.prod) {
			t.Errorf("%s: same %v, %+v", tc.name, r.Same(), r)
		}
	}
	// The order of an older commit, and not all of HEAD delivered.
	s.AnyOrder = true
	s.commit(t, map[string]string{"Catalogs/Б.xml": "<a/>\n"})
	s.dumps(map[string]string{root: rootXML("1", "Б", "А", "В"), "Catalogs/А.xml": "<a>2</a>\n"}, nil)
	r, err := Pull(t.Context(), s.Job, false)
	if err != nil || !r.Reordered || len(r.Prod)+len(r.Conflicts) > 0 || !slices.Equal(r.Ours, []string{"Catalogs/Б.xml"}) {
		t.Errorf("%v, %+v", err, r)
	}
}

// TestNarrowedRole: a role one push delivered without a part of its rights is
// ours to deliver again, now and in the comparisons after; the same role with
// anything else changed is an edit.
func TestNarrowedRole(t *testing.T) {
	const role = "Roles/Кладовщик/Ext/Rights.xml"
	rights := func(on ...string) string {
		var b strings.Builder
		for _, o := range on {
			b.WriteString("<object>\n<name>" + o + "</name>\n<right>View</right>\n</object>\n")
		}
		return "<Rights>\n" + b.String() + "</Rights>\n"
	}
	full, less := rights("Catalog.А", "Catalog.Б"), rights("Catalog.А")
	s := newShop(t, map[string]string{"Configuration.xml": rootXML("1", "А", "Б"), role: full})
	files := func(text string) map[string]string {
		return map[string]string{"Configuration.xml": rootXML("1", "А", "Б"), role: text}
	}
	pull := func(text string, lost ...project.LostRight) *Report {
		t.Helper()
		s.Lost = lost
		s.dumps(files(text), nil)
		r, err := Pull(t.Context(), s.Job, false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	edit := func(when string, r *Report) {
		t.Helper()
		if !slices.Equal(r.Prod, []string{role}) || len(r.Narrowed) > 0 {
			t.Errorf("%s: %+v", when, r)
		}
	}
	ours := func(when string, r *Report) {
		t.Helper()
		if len(r.Prod) > 0 || !slices.Equal(r.Narrowed, []string{role}) || !slices.Equal(r.Ours, []string{role}) {
			t.Errorf("%s: %+v", when, r)
		}
	}
	lost := project.LostRight{Role: "Role.Кладовщик", On: "Catalog.Б"}
	edit("nobody told of it", pull(less))
	edit("more is gone than told", pull(rights("Catalog.В"), lost))
	ours("just delivered", pull(less, lost))
	ours("later", pull(less))
	edit("edited after", pull(rights()))
	if r := pull(full); !r.Same() || len(r.Narrowed) > 0 {
		t.Errorf("delivered again: %+v", r)
	}
}

// TestLastReportTime: a report made before it had its time has the file's.
func TestLastReportTime(t *testing.T) {
	root := t.TempDir()
	write(t, stateDir(root), map[string]string{"report.json": `{"project": "shop", "cf": "shop.cf"}`})
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local)
	file := filepath.Join(stateDir(root), "report.json")
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
	if r, err := LastReport(root); err != nil || !r.Checked.Equal(at) {
		t.Errorf("%+v, %v", r, err)
	}
}
