// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/unicode"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

// cfg is a configuration of the fake platform: the objects with their text.
// ref:Kind.Name in a text is a reference, id:x the identifier when it is not
// the name, order:x the order of the parts. The text of a role is its rights.
type cfg map[string]string

var (
	refs   = regexp.MustCompile(`ref:([^ <]+)`)
	ids    = regexp.MustCompile(`id:([^ <]+)`)
	order  = regexp.MustCompile(` order:[^ <]+`)
	wanted = regexp.MustCompile(`"([^"]+)">\s*<MergeRule>GetFromSecond`)
)

func (c cfg) id(name string) string {
	if m := ids.FindStringSubmatch(c[name]); m != nil {
		return m[1]
	}
	return "id-" + name
}

// byID is the name of the object with the identifier, "" for none.
func (c cfg) byID(id string) string {
	for n := range c {
		if c.id(n) == id {
			return n
		}
	}
	return ""
}

// dumps counts the dumps of all tests.
var dumps atomic.Int64

// dump writes the configuration as files, those of the list only.
func (c cfg) dump(t *testing.T, dir string, list ...string) {
	t.Helper()
	// Older than any stamp, and each dump by a second newer than the one before:
	// git on Windows compares the times by seconds, and takes a file of the same
	// size and an old time for the same one.
	at := time.Now().Add(-time.Hour + time.Duration(dumps.Add(1))*time.Second)
	names := slices.Sorted(maps.Keys(c))
	if len(list) == 0 || slices.Contains(list, "Configuration") || slices.Contains(list, "Configuration.shop") {
		put(t, dir, "Configuration.xml", conf(append([]string{"Language.Русский"}, names...)...), at)
	}
	for _, n := range names {
		if len(list) > 0 && !slices.Contains(list, n) {
			continue
		}
		kind, _, _ := strings.Cut(n, ".")
		if kind == "Role" {
			put(t, dir, objectPath(n)+"/Ext/Rights.xml", c[n], at)
			put(t, dir, objectPath(n)+".xml", object(kind), at)
			continue
		}
		put(t, dir, objectPath(n)+".xml", "<MetaDataObject><"+kind+">"+c[n]+"</"+kind+"></MetaDataObject>", at)
	}
	if len(list) == 0 {
		c.info(t, dir)
	}
}

func (c cfg) info(t *testing.T, dir string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("<ConfigDumpInfo><ConfigVersions>")
	names := slices.Sorted(maps.Keys(c))
	fmt.Fprintf(&b, `<Metadata name="Configuration.shop" id="shop" configVersion="%x"/>`, strings.Join(names, " "))
	for _, n := range names {
		fmt.Fprintf(&b, `<Metadata name="%s" id="%s" configVersion="%x"><Metadata name="%s.Attribute.Цена" id="%[2]s.x"/></Metadata>`, n, c.id(n), c[n], n)
	}
	b.WriteString("</ConfigVersions></ConfigDumpInfo>")
	put(t, dir, dumpInfoName, b.String(), time.Now())
}

// designer is a text as the Designer compares it: a right on a part of an
// object is nothing to it, and an object is its identifier.
func (c cfg) designer(text string) string {
	return rightsObject.ReplaceAllStringFunc(text, func(item string) string {
		name := rightsObject.FindStringSubmatch(item)[1]
		if strings.Count(name, ".") > 1 {
			return ""
		}
		return strings.Replace(item, name, c.id(name), 1)
	})
}

// diff is the report of a comparison with other, by the identifiers.
func (c cfg) diff(other cfg) string {
	var b strings.Builder
	b.WriteString("\t***- Объект изменен\n\n")
	head := "\t- ***Конфигурация.shop\n"
	for _, n := range slices.Sorted(maps.Keys(c)) {
		mark, text := "", ""
		there := other.byID(c.id(n))
		a, o := c.designer(c[n]), other.designer(other[there])
		switch {
		case there == "":
			mark = platform.FirstOnly
		case there != n:
			mark, text = platform.Changed, "\t\t\t- Имя - Изменено\n"
		case order.ReplaceAllString(a, "") != order.ReplaceAllString(o, ""):
			mark, text = platform.Changed, "\t\t\t- Текст - Изменено\n"
		case a != o:
			text = "\t\t\t- " + n + ".Attribute.Цена\n\t\t\t\t^Порядок объекта изменен\n"
		default:
			continue
		}
		b.WriteString(head + "\t\t- " + mark + n + "\n" + text)
		head = ""
	}
	for _, n := range slices.Sorted(maps.Keys(other)) {
		if c.byID(other.id(n)) == "" {
			b.WriteString(head + "\t\t- " + platform.SecondOnly + n + "\n")
			head = ""
		}
	}
	return b.String()
}

// bench is a project over a fake platform: base is what the project's base
// holds, source what is in the .cf merged from.
type bench struct {
	*Project
	base, scratch, source cfg

	out     strings.Builder
	runs    []string
	loaded  bool         // something was loaded into the base
	fail    string       // the run that fails: "shop-one /LoadCfg"
	merging func(to cfg) // what a merge does besides
}

const denied = "\ufeff<Rights>\n<object>\n<name>%s</name>\n<right>Delete</right>\n</object>\n</Rights>\n"

func rights(on string) string { return fmt.Sprintf(denied, on) }

// newBench is a project, committed, equal to its base: two catalogs and a
// role. With files false it is the base alone.
func newBench(t *testing.T, files bool) *bench {
	t.Helper()
	b := &bench{base: cfg{"Catalog.Товары": "25", "Catalog.Склады": "s", "Role.Админ": rights("Catalog.Товары")}}
	b.source = maps.Clone(b.base)
	b.Project = &Project{Name: "shop", Base: &config.Base{Name: "shop-one", File: `C:\bases\shop-one`}}
	b.Conn = platform.Conn{File: b.Base.File}
	b.Out = &b.out
	b.Runner = &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: b.exec(t)}
	if !files {
		return b
	}
	b.Root = t.TempDir()
	if err := git.Init(t.Context(), b.Root); err != nil {
		t.Skip("нет git:", err)
	}
	put(t, b.Root, ".gitignore", ".one/\n", time.Now())
	b.base.dump(t, b.Root)
	b.commit(t)
	if _, _, err := b.trees(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveState(); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bench) commit(t *testing.T) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"}} {
		if _, err := b.Repo().Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
}

func readCF(file string) (c cfg, err error) {
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	return c, err
}

func (b *bench) exec(t *testing.T) func(context.Context, string, []string) error {
	return func(_ context.Context, _ string, args []string) error {
		if args[0] == "CREATEINFOBASE" {
			b.scratch = cfg{}
			return nil
		}
		out := slices.Index(args, "/Out") + 1
		opts := args[out+1:]
		at, on := &b.scratch, "scratch"
		if args[2] == b.Base.File {
			at, on = &b.base, b.Base.Name
		}
		run := on + " " + opts[0]
		b.runs = append(b.runs, run)
		if run == b.fail {
			return errors.New("код 1")
		}
		switch opts[0] {
		case "/DumpCfg":
			data, err := json.Marshal(*at)
			if err != nil {
				return err
			}
			return os.WriteFile(opts[1], data, 0o600)
		case "/LoadCfg":
			b.loaded = b.loaded || on == b.Base.Name
			var err error
			*at, err = readCF(opts[1])
			return err
		case "/UpdateDBCfg":
			return nil
		case "/DumpConfigToFiles":
			if slices.Contains(opts, "-configDumpInfoOnly") {
				at.info(t, opts[1])
				return nil
			}
			if i := slices.Index(opts, "-listFile"); i >= 0 {
				list, err := os.ReadFile(opts[i+1])
				at.dump(t, opts[1], strings.Fields(strings.TrimPrefix(string(list), "\ufeff"))...)
				return err
			}
			for _, dir := range []string{"Catalogs", "Roles"} { // an update deletes what is gone
				if err := os.RemoveAll(filepath.Join(opts[1], dir)); err != nil {
					return err
				}
			}
			at.dump(t, opts[1])
			return nil
		case "/CompareCfg":
			var sides [2]cfg
			for i, key := range []string{"-FirstFile", "-SecondFile"} {
				if !slices.Contains(opts, key) { // the main configuration of the base
					sides[i] = *at
					continue
				}
				var err error
				if sides[i], err = readCF(opts[slices.Index(opts, key)+1]); err != nil {
					return err
				}
			}
			report, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(sides[0].diff(sides[1]))
			if err != nil {
				return err
			}
			return os.WriteFile(opts[len(opts)-1], []byte(report), 0o600)
		case "/MergeCfg":
			return b.merge(t, args[out], opts)
		}
		return fmt.Errorf("нежданный запуск: %q", opts)
	}
}

// merge takes the objects of the settings as 8.3.27 does: a reference to an
// object that will not be there is an error, or is cleared, and a right on
// one goes without a word.
func (b *bench) merge(t *testing.T, log string, opts []string) error {
	t.Helper()
	source, err := readCF(opts[1])
	if err != nil {
		return err
	}
	settings, err := os.ReadFile(opts[3])
	if err != nil {
		return err
	}
	to := maps.Clone(b.scratch)
	var taken []string
	for _, m := range wanted.FindAllStringSubmatch(string(settings), -1) {
		taken = append(taken, m[1])
		was := to.byID(source.id(m[1]))
		text := source[m[1]]
		if strings.Contains(string(settings), "<ObjectOrder>GetFromMain") && was != "" {
			text = order.ReplaceAllString(text, "") + order.FindString(to[was])
		}
		delete(to, was)
		to[m[1]] = text
	}
	var lost strings.Builder
	for _, n := range taken {
		for _, m := range refs.FindAllStringSubmatch(to[n], -1) {
			if _, ok := to[m[1]]; ok {
				continue
			}
			if slices.Contains(opts, "-ClearUnresolvedRefs") {
				to[n] = strings.Replace(to[n], m[0], "", 1)
				continue
			}
			fmt.Fprintf(&lost, "Неразрешимые ссылки на объект %s во второй конфигурации:\n\t%s.Тип\n", m[1], n)
		}
		if strings.HasPrefix(n, "Role.") {
			to[n] = rightsObject.ReplaceAllStringFunc(to[n], func(item string) string {
				name := rightsObject.FindStringSubmatch(item)[1]
				top := topObject(name)
				there := to.byID(source.id(top)) // under a name of its own
				if there == "" || strings.HasSuffix(name, ".Новый") {
					return ""
				}
				return strings.Replace(item, top, there, 1)
			})
		}
	}
	if lost.Len() > 0 {
		if err := os.WriteFile(log, []byte("\ufeff"+lost.String()), 0o600); err != nil {
			return err
		}
		return errors.New("код 1")
	}
	if b.merging != nil {
		b.merging(to)
	}
	b.scratch = to
	return nil
}

func (b *bench) take(t *testing.T, o TakeOptions, objects ...string) (*Taken, error) {
	t.Helper()
	b.runs, b.loaded = nil, false
	b.out.Reset()
	o.Source, o.Objects = "vendor.cf", objects
	o.Fetch = func(_ context.Context, dir string) (string, error) {
		file := filepath.Join(dir, "source.cf")
		data, err := json.Marshal(b.source)
		if err != nil {
			return "", err
		}
		return file, os.WriteFile(file, data, 0o600)
	}
	return b.Take(t.Context(), o)
}

// status is what git says of the working tree.
func (b *bench) status(t *testing.T) string {
	t.Helper()
	if b.Root == "" {
		return ""
	}
	lines, err := b.Dirty(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

// TestTake: a changed object and a new one come, nothing else does, and the
// project is left equal to the base.
func TestTake(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	b.source["Catalog.Товары"] = "50 ref:Catalog.Цены"
	b.source["Catalog.Цены"] = "new"
	b.source["Catalog.Склады"] = "changed too"
	want := maps.Clone(b.base)
	want["Catalog.Товары"], want["Catalog.Цены"] = b.source["Catalog.Товары"], b.source["Catalog.Цены"]

	was := maps.Clone(b.base)
	plan, err := b.take(t, TakeOptions{Plan: true, UpdateDB: true}, "Catalog.Товары", "Catalog.Цены")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Plan || !strings.Contains(plan.Report, "<--Catalog.Цены") || b.loaded || !maps.Equal(b.base, was) || b.status(t) != "" {
		t.Errorf("a plan changed something or told nothing: %+v, base %q, git %s", plan, b.base, b.status(t))
	}

	got, err := b.take(t, TakeOptions{UpdateDB: true}, "Catalog.Товары", "Catalog.Цены")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(b.base, want) {
		t.Errorf("the base holds %q, want %q", b.base, want)
	}
	files := []string{"Catalogs/Товары.xml", "Catalogs/Цены.xml", "Configuration.xml"}
	if !slices.Equal(got.New, []string{"Catalog.Цены"}) || !slices.Equal(got.Files, files) || !got.Updated || got.Same {
		t.Errorf("result %+v", got)
	}
	if s := b.status(t); s != " M Catalogs/Товары.xml\n M Configuration.xml\n?? Catalogs/Цены.xml" {
		t.Errorf("git status:\n%s", s)
	}
	if n := len(b.runs); n < 2 || !slices.Equal(b.runs[n-2:], []string{"shop-one /LoadCfg", "shop-one /UpdateDBCfg"}) {
		t.Errorf("runs %q", b.runs)
	}
	if _, err := os.Stat(b.oneDir("merge")); err == nil {
		t.Error("the scratch base is left")
	}
	if err := os.RemoveAll(b.state().dir); err != nil {
		t.Fatal(err)
	}
	if pl, err := b.Deploy(t.Context(), DeployOptions{}); err != nil || !pl.Empty() {
		t.Errorf("the next deploy: %+v, %v", pl, err)
	}
	// With nothing to load it leaves the state of a load.
	if pl, err := b.Plan(false); err != nil || !pl.Empty() || b.BaseDumpInfo() != b.state().dumpInfo() {
		t.Errorf("after it: %+v, %v, versions %s", pl, err, b.BaseDumpInfo())
	}

	// Uncommitted now: a second merge would write over it.
	if _, err := b.take(t, TakeOptions{}, "Catalog.Товары"); !errors.Is(err, config.ErrRefused) || len(b.runs) > 0 {
		t.Errorf("uncommitted files: %v, runs %q", err, b.runs)
	}
	b.commit(t)
	got, err = b.take(t, TakeOptions{UpdateDB: true}, "Catalog.Товары")
	if err != nil || !got.Same || b.loaded || !got.Updated || b.runs[len(b.runs)-1] != "shop-one /UpdateDBCfg" {
		t.Errorf("the same again: %+v, %v, runs %q", got, err, b.runs)
	}
}

// TestTakeBase: a base on its own has no files to write.
func TestTakeBase(t *testing.T) {
	t.Parallel()
	b := newBench(t, false)
	b.source["Catalog.Товары"] = "50"
	got, err := b.take(t, TakeOptions{}, "Catalog.Товары")
	if err != nil {
		t.Fatal(err)
	}
	if b.base["Catalog.Товары"] != "50" || len(got.Files) > 0 || got.Same {
		t.Errorf("base %q, result %+v", b.base, got)
	}
}

// TestTakeClear: references to what the base does not have are cleared when
// that is asked for, and told.
func TestTakeClear(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	b.source["Catalog.Товары"] = "50 ref:Catalog.Цены"
	b.source["Catalog.Цены"] = "new"
	b.source["Role.Новая"] = rights("Catalog.Цены")
	got, err := b.take(t, TakeOptions{Clear: true}, "Catalog.Товары", "Role.Новая")
	if err != nil {
		t.Fatal(err)
	}
	told := strings.Join(got.Cleared, "\n")
	if b.base["Catalog.Товары"] != "50 " || !strings.Contains(told, "Catalog.Товары") ||
		!strings.Contains(told, "Role.Новая: права на Catalog.Цены") {
		t.Errorf("base %q, cleared\n%s", b.base, told)
	}
}

// TestTakeRefused: whatever is wrong, the base and the files stay.
func TestTakeRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		take string
		prep func(t *testing.T, b *bench)
		want error // nil = any
		says string
	}{
		{"a file not loaded", "Catalog.Товары", func(t *testing.T, b *bench) {
			put(t, b.Root, "Catalogs/Склады.xml", "<MetaDataObject><Catalog>x</Catalog></MetaDataObject>", time.Now().Add(time.Minute))
		}, config.ErrRefused, "сначала загрузите их: one load"},
		{"an edit in the base", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.base["Catalog.Склады"] = "in the Designer"
		}, config.ErrRefused, "правки, которых нет ни в рабочем дереве, ни в git"},
		{"an edit in the base, no state", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.base["Catalog.Склады"] = "in the Designer"
			if err := b.ForgetState(); err != nil {
				t.Fatal(err)
			}
		}, config.ErrRefused, "что новее, неизвестно"},
		{"missing objects, all of them", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.source["Catalog.Товары"] = "ref:Catalog.Цены"
			b.source["Catalog.Цены"] = "ref:Catalog.Валюты"
			b.source["Catalog.Валюты"] = "v"
		}, config.ErrRefused, "добавьте --take Catalog.Валюты,Catalog.Цены"},
		{"a right on a missing object", "Role.Новая", func(t *testing.T, b *bench) {
			b.source["Catalog.Цены"] = "p"
			b.source["Role.Новая"] = rights("Catalog.Цены")
		}, config.ErrRefused, "Catalog.Цены: ссылка из Role.Новая, права"},
		{"a right on a missing attribute", "Role.Новая", func(t *testing.T, b *bench) {
			b.source["Role.Новая"] = rights("Catalog.Товары.Attribute.Новый")
		}, config.ErrRefused, "Role.Новая: права на Catalog.Товары.Attribute.Новый"},
		{"a role widened", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.source["Catalog.Товары"] = "50"
			b.merging = func(to cfg) { to["Role.Админ"] = wide }
		}, config.ErrRefused, "изменило не только названное"},
		{"another object lost", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.source["Catalog.Товары"] = "50"
			b.merging = func(to cfg) { delete(to, "Catalog.Склады") }
		}, config.ErrRefused, "изменило не только названное"},
		{"not what the source has", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.source["Catalog.Товары"] = "50"
			b.merging = func(to cfg) { to["Catalog.Товары"] = "49" }
		}, config.ErrRefused, "собранное не равно источнику"},
		{"renamed in the source", "Catalog.Товары", func(t *testing.T, b *bench) {
			delete(b.source, "Catalog.Товары")
			b.source["Catalog.Номенклатура"] = "50 id:id-Catalog.Товары"
		}, config.ErrRefused, "в источнике называется Catalog.Номенклатура"},
		{"renamed in the base", "Catalog.Номенклатура", func(t *testing.T, b *bench) {
			delete(b.source, "Catalog.Товары")
			b.source["Catalog.Номенклатура"] = "50 id:id-Catalog.Товары"
		}, config.ErrRefused, "в базе shop-one называется Catalog.Товары"},
		{"only in the base", "Catalog.Товары", func(t *testing.T, b *bench) {
			delete(b.source, "Catalog.Товары")
		}, config.ErrRefused, "объекты не удаляет"},
		{"nowhere", "Catalog.товары", func(*testing.T, *bench) {}, config.ErrNotFound, "есть Catalog.Товары"},
		{"the merge fails", "Catalog.Товары", func(t *testing.T, b *bench) { b.fail = "scratch /MergeCfg" }, nil, "не объединены"},
		{"the build is not dumped", "Catalog.Товары", func(t *testing.T, b *bench) { b.fail = "scratch /DumpConfigToFiles" }, nil, ""},
		{"the load fails", "Catalog.Товары", func(t *testing.T, b *bench) {
			b.source["Catalog.Товары"], b.fail = "50", "shop-one /LoadCfg"
		}, nil, "не загружен"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t, true)
			tc.prep(t, b)
			base, status := maps.Clone(b.base), b.status(t)
			_, err := b.take(t, TakeOptions{}, tc.take)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("%v, want %q", err, tc.says)
			}
			if b.loaded || !maps.Equal(b.base, base) || b.status(t) != status {
				t.Errorf("changed: base %q, git\n%s", b.base, b.status(t))
			}
		})
	}
}

// TestTakeProd: a working base is not written to.
func TestTakeProd(t *testing.T) {
	t.Parallel()
	b := newBench(t, false)
	b.Base.Role = config.RoleProd
	if _, err := b.take(t, TakeOptions{}, "Catalog.Товары"); !errors.Is(err, config.ErrRefused) || len(b.runs) > 0 {
		t.Errorf("%v, runs %q", err, b.runs)
	}
}

// TestVerifyFiles: what may differ in the files of a build besides the
// objects taken, and what may not.
func TestVerifyFiles(t *testing.T) {
	t.Parallel()
	attr := strings.Replace(narrow, "</Rights>", "<object>\n<name>Catalog.Товары.Attribute.Цена</name>\n<right>View</right>\n</object>\n</Rights>", 1)
	abc := []string{"Catalog.Склады", "Catalog.Товары", "Role.Админ"}
	for _, tc := range []struct {
		name       string
		file       string
		was, is    string
		ok         bool
		says, note string
	}{
		{"a new object listed", "Configuration.xml", conf(abc...), conf(append(abc, "Catalog.Цены")...), true, "", ""},
		{"somebody's object listed", "Configuration.xml", conf(abc...), conf(append(abc, "Catalog.Чужой")...), false, "Configuration.xml", ""},
		{"another order", "Configuration.xml", conf(append(abc, "Catalog.Я")...), conf("Catalog.Я", "Catalog.Товары", "Role.Админ", "Catalog.Склады"), true, "", "Порядок объектов"},
		{"a property", "Configuration.xml", conf(abc...), strings.Replace(conf(abc...), "<Name>shop<", "<Name>x<", 1), false, "Configuration.xml", ""},
		{"a right on a part of what is taken", "Roles/Админ/Ext/Rights.xml", attr, narrow, true, "", "Roles/Админ/Ext/Rights.xml"},
		{"a role widened", "Roles/Админ/Ext/Rights.xml", narrow, wide, false, "Roles/Админ/Ext/Rights.xml", ""},
		{"an object taken", "Catalogs/Товары.xml", "<a/>", "<b/>", true, "", ""},
		{"a file of another object gone", "Catalogs/Склады/Ext/ObjectModule.bsl", "x", "", false, "Catalogs/Склады", ""},
	} {
		b := newBench(t, false)
		dir := t.TempDir()
		if err := git.Init(t.Context(), dir); err != nil {
			t.Skip("нет git:", err)
		}
		tk := &take{p: b.Project, repo: git.Open(dir), ObjectMerge: ObjectMerge{
			files: dir, objects: []string{"Catalog.Товары", "Catalog.Цены"},
		}}
		write := func(text string) {
			if text == "" {
				_ = os.Remove(filepath.Join(dir, filepath.FromSlash(tc.file)))
				return
			}
			put(t, dir, tc.file, text, time.Now())
		}
		write(tc.was)
		var err error
		if tk.before, err = WriteTree(t.Context(), tk.repo); err != nil {
			t.Fatal(err)
		}
		write(tc.is)
		_, err = tk.verifyFiles(t.Context())
		if (err == nil) != tc.ok || err != nil && !strings.Contains(err.Error(), tc.says) || !strings.Contains(b.out.String(), tc.note) {
			t.Errorf("%s: %v\n%s", tc.name, err, b.out.String())
		}
	}
}

func TestParseUnresolved(t *testing.T) {
	got := parseUnresolved("Объединение не выполнено\r\n" +
		"Неразрешимые ссылки на объект Справочник.Поставщики во второй конфигурации:\r\n" +
		"\tСправочник.Товары.Реквизит.Поставщик.Тип\r\n\tДокумент.Заказ.Реквизит.Поставщик.Тип\r\n" +
		"Неразрешимые ссылки на объект Справочник.Договоры во второй конфигурации:\r\n\tПодсистема.Закупки.Состав\r\n")
	if len(got) != 2 || len(got["Catalog.Поставщики"]) != 2 ||
		!slices.Equal(got["Catalog.Договоры"], []string{"Подсистема.Закупки.Состав"}) {
		t.Errorf("%q", got)
	}
}

// TestKeepOrder: the order of the base is kept only when told so.
func TestKeepOrder(t *testing.T) {
	root := t.TempDir()
	put(t, root, "Configuration.xml", conf("Catalog.Товары", "Role.Админ"), time.Now())
	for _, keep := range []bool{true, false} {
		data, err := takeSettings(root, []string{"Catalog.Товары"}, keep)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "<ObjectOrder>GetFromMainConfiguration<") != keep {
			t.Errorf("keep %v:\n%s", keep, data)
		}
		if err := xml.Unmarshal(data, new(struct{})); err != nil {
			t.Error(err)
		}
	}
}
