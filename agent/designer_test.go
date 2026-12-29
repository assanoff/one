// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/unicode"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// TestMayStart: on a base of agent.yaml the platform starts only with the
// options listed, whatever stands beside them; in the agent's own scratch
// bases with any.
func TestMayStart(t *testing.T) {
	ta := newTestAgent(t)
	s := ta.s
	prod := platform.Conn{Server: "localhost", Ref: "shop"}
	work := platform.Conn{File: s.cfg.Path("work/op_1/src")}
	s.cfg.Bases["shop-inside"] = &Base{Name: "shop-inside", File: s.cfg.Path("work/shop")}
	merge := []string{"/MergeCfg", "x.cf", "-Settings", "s.xml"}
	for _, tc := range []struct {
		mode string
		conn platform.Conn
		opts []string
		ok   bool
	}{
		{"DESIGNER", prod, []string{"/DumpCfg", "x.cf"}, true},
		{"DESIGNER", prod, []string{"/DumpDBCfg", "x.cf"}, true},
		{"DESIGNER", prod, []string{"/DumpIB", "x.dt"}, true},
		{"DESIGNER", prod, []string{"/LoadCfg", "x.cf"}, true},
		{"DESIGNER", prod, []string{"/RollbackCfg"}, true},
		{"DESIGNER", prod, merge, true},
		{"DESIGNER", prod, []string{"/CompareCfg", "-FirstConfigurationType", "DBConfiguration", "-ReportFile", "r"}, true},

		{"DESIGNER", prod, []string{"/UpdateDBCfg"}, false},
		{"DESIGNER", prod, []string{"/updatedbcfg"}, false},
		{"DESIGNER", prod, []string{"-UpdateDBCfg"}, false},
		{"DESIGNER", prod, []string{"/RestoreIB", "x.dt"}, false},
		{"DESIGNER", prod, []string{"/LoadConfigFromFiles", "dir"}, false},
		{"DESIGNER", prod, []string{"/LoadCfg", "x.cf", "/UpdateDBCfg"}, false}, // a second key of the same line
		{"DESIGNER", prod, []string{"/LoadCfg", "x.cf", "-UpdateDBCfg"}, false},
		{"DESIGNER", prod, []string{"/LoadCfg", "x.cf", " /UpdateDBCfg"}, false},
		{"DESIGNER", prod, append(slices.Clone(merge), "/UpdateDBCfg"), false},
		{"DESIGNER", prod, append(slices.Clone(merge), "-force"), false},
		{"DESIGNER", prod, []string{"/DumpIB", "x.dt", "/RestoreIB", "y.dt"}, false},
		{"DESIGNER", prod, []string{"/DumpCfg", "x.cf", "/LoadCfg", "y.cf"}, false}, // one key a run
		{"DESIGNER", prod, []string{"x.cf", "/DumpCfg"}, false},
		{"DESIGNER", prod, nil, false},
		{"CREATEINFOBASE", prod, nil, false},
		{"CONFIG", prod, []string{"/DumpCfg", "x.cf"}, false},
		{"DESIGNER", platform.Conn{File: `C:\nowhere\shop-one`}, []string{"/UpdateDBCfg"}, false},

		{"ENTERPRISE", prod, []string{"/AllowExecuteScheduledJobs", "-Off", "/C", "/UpdateDBCfg", "/Execute", "x.epf"}, true},
		{"ENTERPRISE", prod, []string{"/C", "/C", "/UpdateDBCfg"}, false},
		{"ENTERPRISE", prod, []string{"/Execute", "x.epf", "/UpdateDBCfg"}, false},

		{"DESIGNER", work, []string{"/LoadConfigFromFiles", "dir", "/UpdateDBCfg"}, true},
		{"CREATEINFOBASE", work, nil, true},
		{"DESIGNER", platform.Conn{File: s.cfg.Path("exec/8.3.27.1/base")}, []string{"/LoadExternalDataProcessorOrReportFromFiles"}, true},
		{"DESIGNER", platform.Conn{File: s.cfg.Path("work/shop")}, []string{"/UpdateDBCfg"}, false}, // a base of agent.yaml all the same
		{"DESIGNER", platform.Conn{File: s.cfg.Path("work/../shop")}, []string{"/UpdateDBCfg"}, false},
		{"DESIGNER", platform.Conn{File: s.cfg.Path("workshop")}, []string{"/UpdateDBCfg"}, false},
	} {
		err := s.mayStart(tc.mode, tc.conn, tc.opts)
		if (err == nil) != tc.ok || err != nil && !errors.Is(err, config.ErrRefused) {
			t.Errorf("%s %+v %q = %v, want ok %v", tc.mode, tc.conn, tc.opts, err, tc.ok)
		}
	}
	// The runner of an operation asks before anything starts.
	started := false
	r := s.runner("1cv8.exe", time.Minute, nil)
	r.Exec = func(context.Context, string, []string) error {
		started = true
		return nil
	}
	if _, err := r.Designer(t.Context(), prod, "x", "/LoadCfg", "x.cf", "/UpdateDBCfg"); err == nil || started {
		t.Errorf("/UpdateDBCfg: %v, started %v", err, started)
	}
	if _, err := r.CreateInfobase(t.Context(), `C:\nowhere\shop-one`, "x.dt"); err == nil || started {
		t.Errorf("a base made outside work: %v, started %v", err, started)
	}
}

// fake1C stands for 1cv8 on the base shop-one: its two configurations are
// texts, a .cf is a file with one. A scratch base unpacks into a
// Configuration.xml of two catalogs and a role, whose rights a merge there
// leaves as they are but for lost; its comparison finds no difference, or
// one in the catalog Товары when a side is not merged.
type fake1C struct {
	main, db string
	keys     []string // of the runs on the base
	fail     string   // the key whose run on the base fails,
	says     string   // with this log
	times    int      // so many times; 0: always
	report   string   // where the last comparison wrote

	lost   string // what the role gives rights on and the base does not have
	merged bool   // in the scratch base
}

// scratch is a run on a scratch base, by what follows the log.
func (f *fake1C) scratch(key []string, arg func(string) string) error {
	file := func(name, text string) error {
		path := filepath.Join(key[1], filepath.FromSlash(name))
		return errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600))
	}
	switch key[0] {
	case "/MergeCfg":
		f.merged = true
	case "/CompareCfg":
		report := ""
		if arg("-SecondConfigurationType") == "MainConfiguration" { // with what was
			report = "\t- ***Конфигурация.Магазин\r\n\t\t- ***Справочник.Товары\r\n"
		}
		return writeReport1C(arg("-ReportFile"), report)
	case "/DumpConfigToFiles":
		if slices.Contains(key, "-configDumpInfoOnly") {
			return file("ConfigDumpInfo.xml", `<ConfigDumpInfo><ConfigVersions><Metadata name="Catalog.Товары" id="1"/>`+
				`<Metadata name="Role.Кладовщик" id="2"/></ConfigVersions></ConfigDumpInfo>`)
		}
		rights := "<Rights><object><name>Catalog.Товары</name></object>"
		if f.lost != "" && !f.merged {
			rights += "<object><name>" + f.lost + "</name></object>"
		}
		return errors.Join(file("Roles/Кладовщик/Ext/Rights.xml", rights+"</Rights>"),
			file("Configuration.xml", `<MetaDataObject><Configuration><Properties><Name>Магазин</Name></Properties><ChildObjects>`+
				`<Role>Кладовщик</Role><Catalog>Товары</Catalog><Catalog>Склады</Catalog></ChildObjects></Configuration></MetaDataObject>`))
	}
	return nil
}

// writeReport1C writes a report of the Designer with the differences.
func writeReport1C(file, differences string) error {
	out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().
		String("\r\n\t***- Объект изменен\r\n\t^- Порядок объекта изменен\r\n\r\n" + differences)
	return errors.Join(err, os.WriteFile(file, []byte(out), 0o600))
}

func (f *fake1C) run(_ context.Context, _ string, args []string) error {
	arg := func(key string) string {
		if i := slices.Index(args, key); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	key := args[slices.Index(args, "/Out")+2:]
	if args[0] == "CREATEINFOBASE" {
		dir := strings.TrimPrefix(args[1], "File=")
		return errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "1Cv8.1CD"), nil, 0o600))
	}
	if arg("/F") != `C:\nowhere\shop-one` {
		return f.scratch(key, arg)
	}
	f.keys = append(f.keys, key[0])
	if key[0] == f.fail {
		if f.times--; f.times == 0 {
			f.fail = ""
		}
		_ = os.WriteFile(arg("/Out"), []byte("\ufeff"+f.says), 0o600)
		return errors.New("1cv8 завершился с кодом 1")
	}
	text := func(kind, file string) string {
		switch arg(kind) {
		case "MainConfiguration":
			return f.main
		case "DBConfiguration":
			return f.db
		}
		b, _ := os.ReadFile(arg(file))
		return string(b)
	}
	switch key[0] {
	case "/DumpCfg":
		return os.WriteFile(key[1], []byte(f.main), 0o600)
	case "/DumpDBCfg":
		return os.WriteFile(key[1], []byte(f.db), 0o600)
	case "/DumpIB":
		return os.WriteFile(key[1], []byte("dt"), 0o600)
	case "/LoadCfg":
		b, err := os.ReadFile(key[1])
		f.main = string(b)
		return err
	case "/MergeCfg":
		b, err := os.ReadFile(arg("-Settings"))
		f.main = "merged " + string(b)
		return err
	case "/RollbackCfg":
		f.main = f.db
	case "/CompareCfg":
		a, b := text("-FirstConfigurationType", "-FirstFile"), text("-SecondConfigurationType", "-SecondFile")
		report := ""
		switch {
		case strings.TrimSuffix(a, " moved") == strings.TrimSuffix(b, " moved") && a != b:
			report = "\t- Конфигурация.Магазин\r\n\t\t- Справочник.Товары\r\n\t\t\t^Порядок объекта изменен\r\n"
		case a != b:
			report = "\t- ***Конфигурация.Магазин\r\n\t\t- ***Справочник.Товары\r\n"
		}
		f.report = arg("-ReportFile")
		return writeReport1C(f.report, report)
	}
	return nil
}

// runFake runs an operation on shop-one with the fake 1cv8.
func (ta *testAgent) runFake(t *testing.T, f *fake1C, name string, a args) (*Op, error) {
	t.Helper()
	return ta.startFake(t, f, name, a, false)
}

// startFake is runFake that may be a preview.
func (ta *testAgent) startFake(t *testing.T, f *fake1C, name string, a args, preview bool) (*Op, error) {
	t.Helper()
	kind := opKinds[name]
	op := &Op{ID: "op_1", Op: name, Base: "shop-one", Preview: preview, log: newOpLog()}
	if kind.parse != nil {
		var err error
		if op.args, err = kind.parse(ta.s, OpRequest{Op: name, Base: op.Base, Args: a}); err != nil {
			t.Fatal(err)
		}
	}
	r := ta.s.runner("1cv8.exe", time.Minute, op.log)
	r.LogDir, r.Exec, r.Preview = t.TempDir(), f.run, preview
	if err := os.MkdirAll(r.TempDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return op, kind.run(t.Context(), ta.s, op, r)
}

// upload puts a file into the agent's files.
func (ta *testAgent) upload(t *testing.T, name, text string) string {
	t.Helper()
	path := ta.s.cfg.Path(FilesDir + "/" + name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (ta *testAgent) file(name string) string {
	b, _ := os.ReadFile(ta.s.cfg.Path(FilesDir + "/" + name))
	return string(b)
}

// TestPush: the order of a push, the refusal over changes nobody accepted,
// and what it says when something fails after the load.
func TestPush(t *testing.T) {
	ta := newTestAgent(t)
	ta.upload(t, "shop-one-push-1.cf", "v2")
	file := args{"file": "shop-one-push-1.cf"}

	f := &fake1C{main: "v1", db: "v1"}
	op, err := ta.runFake(t, f, "push", file)
	res, _ := op.Result.(*PushResult)
	if err != nil || res == nil || f.main != "v2" || f.db != "v1" {
		t.Fatalf("push = %v, main %s, db %s", err, f.main, f.db)
	}
	want := []string{
		"/CompareCfg", "/DumpDBCfg", "/DumpCfg", // the same, and checked
		"/DumpCfg", "/LoadCfg", "/CompareCfg", "/CompareCfg", "/DumpCfg", // the report, twice
	}
	if !slices.Equal(f.keys, want) {
		t.Errorf("push ran %q, want %q", f.keys, want)
	}
	if ta.file(res.Backup) != "v1" || ta.file(res.CF) != "v2" ||
		!strings.HasSuffix(res.Backup, "-before-push.cf") || !strings.HasSuffix(res.CF, "-after-push.cf") {
		t.Errorf("the files of a push: %+v", res)
	}
	if res.Pending == nil || res.Pending.Same || !slices.Equal(res.Pending.Objects(), []string{"Справочник.Товары"}) {
		t.Errorf("what F7 changes = %+v", res.Pending)
	}

	f = &fake1C{main: "чужое", db: "v1"}
	_, err = ta.runFake(t, f, "push", file)
	if !errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), "***Справочник.Товары") ||
		!strings.Contains(err.Error(), "one cfg rollback -b shop-one") || f.main != "чужое" ||
		!slices.Equal(f.keys, []string{"/CompareCfg", "/CompareCfg"}) {
		t.Errorf("a push over changes nobody accepted = %v, ran %q", err, f.keys)
	}
	op, err = ta.runFake(t, f, "push", args{"file": "shop-one-push-1.cf", "overwrite": true})
	if err != nil || f.main != "v2" || ta.file(op.Result.(*PushResult).Backup) != "чужое" {
		t.Errorf("--overwrite = %v, main %s", err, f.main)
	}

	f = &fake1C{main: "v1", db: "v1", fail: "/LoadCfg", says: "Файл поврежден"}
	if _, err = ta.runFake(t, f, "push", file); err == nil || f.main != "v1" ||
		!strings.Contains(err.Error(), "не загружена") || strings.Contains(err.Error(), "уже в основной") {
		t.Errorf("a load that failed = %v", err)
	}
	f = &fake1C{main: "v1", db: "v1"}
	kind := opKinds["push"]
	op = &Op{ID: "op_2", Op: "push", Base: "shop-one", log: newOpLog()}
	op.args, _ = kind.parse(ta.s, OpRequest{Op: "push", Base: "shop-one", Args: file})
	r := ta.s.runner("1cv8.exe", time.Minute, op.log)
	r.LogDir = t.TempDir()
	r.Exec = func(ctx context.Context, exe string, a []string) error {
		if slices.Contains(f.keys, "/LoadCfg") {
			f.fail = "/CompareCfg"
		}
		return f.run(ctx, exe, a)
	}
	if err = kind.run(t.Context(), ta.s, op, r); err == nil || !strings.Contains(err.Error(), "уже в основной конфигурации shop-one") ||
		!strings.Contains(err.Error(), "вернуть: one cfg rollback -b shop-one") {
		t.Errorf("a push that failed after the load = %v", err)
	}
}

// TestPushMerge: the objects named are merged by settings that leave the
// others and their order alone, never loaded from XML, and first in a
// scratch base: what comes out wrong there is refused before the base, and
// no file of the refused push stays.
func TestPushMerge(t *testing.T) {
	ta := newTestAgent(t)
	ta.upload(t, "shop-one-push-1.cf", "v2")
	f := &fake1C{main: "v1", db: "v1"}
	op, err := ta.runFake(t, f, "push", args{"file": "shop-one-push-1.cf", "mode": "merge", "objects": "Catalog.Товары"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/CompareCfg", "/DumpDBCfg", "/DumpCfg", // the same, and checked
		"/DumpCfg", "/MergeCfg", "/CompareCfg", "/CompareCfg", "/DumpCfg", // the report, twice
	}
	if !slices.Equal(f.keys, want) {
		t.Errorf("push --merge ran %q, want %q", f.keys, want)
	}
	for object, rule := range map[string]string{
		"Configuration.Магазин": "DoNotMerge", "Catalog.Склады": "DoNotMerge", "Role.Кладовщик": "DoNotMerge",
		"Catalog.Товары": "GetFromSecondConfiguration",
	} {
		if !strings.Contains(f.main, `"`+object+"\">\n\t\t\t<MergeRule>"+rule+"<") {
			t.Errorf("%s is not %s in the settings:\n%s", object, rule, f.main)
		}
	}
	if !strings.Contains(f.main, "<ObjectOrder>GetFromMainConfiguration<") {
		t.Errorf("the order of the base is not kept:\n%s", f.main)
	}
	if _, err := os.Stat(ta.s.cfg.Path("work/" + op.ID)); !os.IsNotExist(err) {
		t.Errorf("the scratch base stayed: %v", err)
	}
	if res := op.Result.(*PushResult); ta.file(res.Backup) != "v1" || len(res.LostRights) > 0 || !slices.Equal(op.Files, []string{res.Backup, res.CF}) {
		t.Errorf("%+v, files %q", res, op.Files)
	}
	f = &fake1C{main: "v1", db: "v1"}
	_, err = ta.runFake(t, f, "push", args{"file": "shop-one-push-1.cf", "mode": "merge", "objects": "Catalog.Нет"})
	if !errors.Is(err, config.ErrNotFound) || !strings.Contains(err.Error(), "база не тронута") || f.main != "v1" {
		t.Errorf("an object the .cf does not have = %v, ran %q", err, f.keys)
	}
}

// TestPushMergeRights: a role with rights on what the base does not have is
// refused before the base, or goes without them when told to, and the result
// names them.
func TestPushMergeRights(t *testing.T) {
	ta := newTestAgent(t)
	ta.upload(t, "shop-one-push-1.cf", "v2")
	a := args{"file": "shop-one-push-1.cf", "mode": "merge", "objects": "Role.Кладовщик,Catalog.Товары"}
	f := &fake1C{main: "v1", db: "v1", lost: "Catalog.Бренды"}
	op, err := ta.runFake(t, f, "push", a)
	if !errors.Is(err, config.ErrRefused) || f.main != "v1" || slices.Contains(f.keys, "/MergeCfg") || len(op.Files) > 0 {
		t.Errorf("a role that loses rights = %v, ran %q, files %q", err, f.keys, op.Files)
	}
	for _, say := range []string{"Role.Кладовщик: права на Catalog.Бренды", "--merge Catalog.Бренды", "--drop-rights", "база не тронута"} {
		if !strings.Contains(err.Error(), say) {
			t.Errorf("the refusal does not say %q: %v", say, err)
		}
	}
	if res := op.Result.(*PushResult); res.Backup != "" {
		t.Errorf("the refusal names %s, which is not there", res.Backup)
	}
	left, _ := filepath.Glob(ta.s.cfg.Path("work/*"))
	if len(left) > 0 {
		t.Errorf("left in work: %q", left)
	}

	a["drop_rights"] = true
	f = &fake1C{main: "v1", db: "v1", lost: "Catalog.Бренды"}
	op, err = ta.runFake(t, f, "push", a)
	if err != nil {
		t.Fatal(err)
	}
	want := []project.LostRight{{Role: "Role.Кладовщик", On: "Catalog.Бренды"}}
	if res := op.Result.(*PushResult); !slices.Equal(res.LostRights, want) || !strings.HasPrefix(f.main, "merged") {
		t.Errorf("--drop-rights = %+v, main %s", res, f.main)
	}
}

// TestPushMoved: another order of the objects in the main configuration is
// not a change somebody has not accepted.
func TestPushMoved(t *testing.T) {
	ta := newTestAgent(t)
	ta.upload(t, "shop-one-push-1.cf", "v2")
	f := &fake1C{main: "v1 moved", db: "v1"}
	op, err := ta.runFake(t, f, "push", args{"file": "shop-one-push-1.cf"})
	if err != nil || f.main != "v2" || op.Result.(*PushResult).Unaccepted != nil {
		t.Errorf("%v, main %s, %+v", err, f.main, op.Result)
	}
}

func TestRollback(t *testing.T) {
	ta := newTestAgent(t)
	f := &fake1C{main: "v2", db: "v1"}
	op, err := ta.runFake(t, f, "cfg.rollback", nil)
	res, _ := op.Result.(*RollbackResult)
	if err != nil || f.main != "v1" || res == nil || res.Lost.Same || ta.file(res.Backup) != "v2" {
		t.Errorf("rollback = %v, main %s, %+v", err, f.main, res)
	}
	if want := []string{"/CompareCfg", "/CompareCfg", "/DumpCfg", "/RollbackCfg"}; !slices.Equal(f.keys, want) {
		t.Errorf("rollback ran %q, want %q", f.keys, want)
	}
	f.keys = nil
	op, err = ta.runFake(t, f, "cfg.rollback", nil)
	if res, _ = op.Result.(*RollbackResult); err != nil || !res.Lost.Same || res.Backup != "" || slices.Contains(f.keys, "/RollbackCfg") {
		t.Errorf("nothing to roll back = %v, %+v, ran %q", err, res, f.keys)
	}
}

// TestLeave: a delivery and a rollback end with no connection of the agent
// to the base, also when they fail: it would keep F7 out. A plan and a
// comparison leave it, and so do all of them that of another base.
func TestLeave(t *testing.T) {
	const closed = "соединение агента с shop-one закрыто"
	for _, tc := range []struct {
		op      string
		args    args
		fail    string
		preview bool
		open    bool
	}{
		{op: "push", args: args{"file": "shop-one-push-1.cf"}},
		{op: "push", args: args{"file": "shop-one-push-1.cf"}, fail: "/CompareCfg"},
		{op: "push", args: args{"file": "shop-one-push-1.cf"}, preview: true, open: true},
		{op: "cfg.load", args: args{"file": "shop-one-push-1.cf"}},
		{op: "cfg.load", args: args{"file": "shop-one-push-1.cf"}, fail: "/LoadCfg"},
		{op: "cfg.rollback"},
		{op: "cfg.rollback", fail: "/RollbackCfg"},
		{op: "cfg.compare", open: true},
	} {
		ta := newTestAgent(t)
		ta.upload(t, "shop-one-push-1.cf", "v2")
		other, left := ta.busy(t, "shop-prod"), func() bool { return true }
		if !tc.open {
			left = ta.busy(t, "shop-one")
		}
		f := &fake1C{main: "v2", db: "v1", fail: tc.fail}
		if tc.op == "push" {
			f.main = "v1"
		}
		op, err := ta.startFake(t, f, tc.op, tc.args, tc.preview)
		if (err != nil) != (tc.fail != "") {
			t.Errorf("%s, %s fails: %v", tc.op, tc.fail, err)
		}
		log, _, _ := op.log.from(0)
		if left() != tc.open || strings.Contains(string(log), closed) == tc.open || !other() {
			t.Errorf("%s, %s fails, preview %v: the agent's connection is left %v, of another base %v; it said\n%s",
				tc.op, tc.fail, tc.preview, left(), other(), log)
		}
	}
}

func TestSameBase(t *testing.T) {
	for _, tc := range []struct {
		a, b Base
		want bool
	}{
		{Base{Ref: "shop"}, Base{Ref: "Shop"}, true},
		{Base{Ref: "shop"}, Base{Ref: "shop", Server: "srv"}, false},
		{Base{File: "shop-one"}, Base{File: "./Shop-one/"}, true},
		{Base{File: "shop-one"}, Base{File: "shop"}, false},
		{Base{File: "shop"}, Base{Ref: "shop"}, false},
	} {
		if tc.a.same(&tc.b) != tc.want || tc.b.same(&tc.a) != tc.want {
			t.Errorf("%+v is %+v: want %v", tc.a, tc.b, tc.want)
		}
	}
}

// TestCompare: what is compared with what, and that a .cf uploaded for it
// goes after, another .cf of the agent stays.
func TestCompare(t *testing.T) {
	ta := newTestAgent(t)
	mine := ta.upload(t, "shop-one-1"+compareSuffix, "v2")
	kept := ta.upload(t, "shop-one-1-before-push.cf", "v2")
	for _, tc := range []struct {
		args          args
		first, second string
		same          bool
	}{
		{nil, "db", "main", false},
		{args{"with": "main"}, "db", "main", false},
		{args{"with": "db", "full": true}, "main", "db", false},
		{args{"with": "shop-one-1-before-push.cf"}, "main", "shop-one-1-before-push.cf", true},
		{args{"with": "shop-one-1" + compareSuffix}, "main", "shop-one-1" + compareSuffix, true},
	} {
		f := &fake1C{main: "v2", db: "v1"}
		op, err := ta.runFake(t, f, "cfg.compare", tc.args)
		if rel, rerr := filepath.Rel(ta.s.cfg.Path("work"), f.report); rerr != nil || !filepath.IsLocal(rel) {
			t.Errorf("the report was made in %s, not in the agent's work", f.report)
		}
		if _, serr := os.Stat(f.report); !os.IsNotExist(serr) {
			t.Errorf("the report stayed: %v", serr)
		}
		c, _ := op.Result.(*platform.Comparison)
		if err != nil || c == nil || c.First != tc.first || c.Second != tc.second || c.Same != tc.same ||
			(c.Report == "") != tc.same || f.main != "v2" {
			t.Errorf("compare %v = %+v, %v", tc.args, c, err)
		}
	}
	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Errorf("the .cf uploaded for a comparison stayed: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("a .cf of the agent is gone: %v", err)
	}

	// A key with read alone uploads for a comparison, not for a load, and
	// such a file is loaded by nobody.
	name := "shop-one-2" + compareSuffix
	if status, _, w := ta.do(t, "reader", "PUT", "/v1/files/"+name, "cf"); status != 201 {
		t.Errorf("PUT %s by reader = %d: %s", name, status, w.Body)
	}
	for _, op := range []string{"push", "cfg.load"} {
		body := `{"op": "` + op + `", "base": "shop-one", "args": {"file": "` + name + `"}}`
		if status, code, _ := ta.do(t, "admin", "POST", "/v1/ops", body); status != 400 || code != "USAGE" {
			t.Errorf("%s of %s = %d %s", op, name, status, code)
		}
	}
	body := `{"op": "cfg.compare", "base": "shop-one", "args": {"with": "shop-one-none.cf"}}`
	if status, code, _ := ta.do(t, "reader", "POST", "/v1/ops", body); status != 404 || code != "NOT_FOUND" {
		t.Errorf("a missing .cf = %d %s", status, code)
	}
}

func TestDumpWhich(t *testing.T) {
	ta := newTestAgent(t)
	for which, want := range map[string]string{"": "v2", "main": "v2", "db": "v1"} {
		op, err := ta.runFake(t, &fake1C{main: "v2", db: "v1"}, "cfg.dump", args{"which": which})
		if err != nil || len(op.Files) != 1 || ta.file(op.Files[0]) != want {
			t.Errorf("cfg.dump %q = %v %v, want %s", which, op.Files, err, want)
		}
		_ = os.Remove(ta.s.cfg.Path(FilesDir + "/" + op.Files[0]))
	}
}

const (
	busySession = "Ошибка исключительной блокировки информационной базы.\r\nБаза данных заблокирована:\r\n" +
		"компьютер: srv1, пользователь: Админ, сеанс : 7, начат: 26.12.2026 в 23:13:53, приложение: Тонкий клиент;\r\n" +
		"компьютер: srv2, сеанс : 9, начат: 26.12.2026 в 23:14:00, приложение: COM-соединение\r\n"
	busyConn = "Ошибка разделенного доступа к информационной базе\r\nБаза данных заблокирована:\r\n" +
		"компьютер: srv1, соединение : 0, начато: 26.12.2026 в 23:26:15, приложение: COM-соединение\r\n"
)

// TestLocked: past a lock the Designer goes by its permission code, which
// shows nowhere; a lock without one refuses before the Designer starts, and
// a silent cluster stops nothing.
func TestLocked(t *testing.T) {
	ta := newTestAgent(t)
	ta.s.cfg.Bases["shop-test"] = &Base{Name: "shop-test", Ref: "shop", Server: "localhost", Role: config.RoleDev}
	hour := func(n time.Duration) time.Time {
		return time.Now().Add(n * time.Hour)
	}
	const code = "s3cret"
	for _, tc := range []struct {
		name string
		lock cluster.Infobase
		down bool
		uc   bool   // the Designer gets the code
		err  string // instead of a start
	}{
		{name: "open"},
		{name: "a code left by an old lock", lock: cluster.Infobase{Code: code}},
		{name: "locked", lock: cluster.Infobase{SessionsDeny: true, Code: code}, uc: true},
		{name: "not yet", lock: cluster.Infobase{SessionsDeny: true, Code: code, From: hour(1)}, uc: true},
		{name: "no code", lock: cluster.Infobase{SessionsDeny: true}, err: "вход в shop-test закрыт без кода разрешения"},
		{name: "no code, now", lock: cluster.Infobase{SessionsDeny: true, From: hour(-1), To: hour(1)}, err: "one cluster unlock"},
		{name: "no code, later", lock: cluster.Infobase{SessionsDeny: true, From: hour(1)}},
		{name: "no code, over", lock: cluster.Infobase{SessionsDeny: true, To: hour(-1)}},
		{name: "a silent cluster", lock: cluster.Infobase{SessionsDeny: true}, down: true},
	} {
		f := &fakeCluster{shop: tc.lock}
		dial := f.dial
		if tc.down {
			dial = func(cluster.Options) (cluster.Admin, error) {
				return nil, errors.New("кластер не отвечает")
			}
		}
		ta.s.clusterClient = cluster.New(cluster.Options{Dial: dial})
		var got []string
		op := &Op{ID: "op_1", Op: "cfg.dump", Base: "shop-test", log: newOpLog(), args: platform.MainCfg}
		r := ta.s.runner("1cv8.exe", time.Minute, op.log)
		r.LogDir, r.Exec = t.TempDir(), func(_ context.Context, _ string, args []string) error {
			got = args
			return os.WriteFile(args[len(args)-1], nil, 0o600)
		}
		err := cfgDump(t.Context(), ta.s, op, r)
		if tc.err != "" {
			if !errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), tc.err) || got != nil {
				t.Errorf("%s: %v, started with %q", tc.name, err, got)
			}
			continue
		}
		if err != nil || slices.Contains(got, "/UC"+code) != tc.uc {
			t.Errorf("%s: %v, started with %q", tc.name, err, got)
		}
		log, _, _ := op.log.from(0)
		if s := string(log); strings.Contains(s, code) || strings.Contains(s, "/UC***") != tc.uc ||
			strings.Contains(s, "кластер не отвечает") != tc.down {
			t.Errorf("%s: the log is %s", tc.name, s)
		}
	}
}

func TestHolders(t *testing.T) {
	ss, cs := holders(strings.ReplaceAll(busySession+busyConn, "\r\n", "\n"))
	if len(ss) != 2 || len(cs) != 1 ||
		ss[0] != "компьютер: srv1, пользователь: Админ, сеанс: 7, начат: 26.12.2026 в 23:13:53, приложение: Тонкий клиент" {
		t.Errorf("holders = %q, %q", ss, cs)
	}
	if ss, cs = holders("Неправильное имя или пароль пользователя"); len(ss)+len(cs) != 0 {
		t.Errorf("holders of another failure = %q, %q", ss, cs)
	}
}

// TestBaseDumpBusy: a base with sessions is refused with their names, the
// connections of ended ones are waited for, and no .dt stays of a failure.
func TestBaseDumpBusy(t *testing.T) {
	ta := newTestAgent(t)
	// The base is the cluster's, and the cluster does not answer: the log
	// of the Designer decides.
	ta.s.cfg.Bases["shop-one"] = &Base{Name: "shop-one", Ref: "shop", Server: "localhost", Role: config.RoleDev}
	ta.s.clusterClient = cluster.New(cluster.Options{Dial: func(cluster.Options) (cluster.Admin, error) {
		return nil, errors.New("кластер не отвечает")
	}})
	for _, tc := range []struct {
		name, says string
		wait       time.Duration
		frees      int // the run that gets the base; 0: none
		runs       int
		want       string
	}{
		{"sessions", busySession, time.Minute, 0, 1, "сеанс: 7"},
		{"a connection that closes", busyConn, 100 * time.Millisecond, 2, 2, ""},
		{"a connection that stays", busyConn, 0, 0, 2, "соединения не закрылись"},
		{"another failure", "Неправильное имя или пароль пользователя", time.Minute, 0, 1, "кодом 1"},
	} {
		runs := 0
		ta.s.leaveWait = tc.wait
		f := func(_ context.Context, _ string, a []string) error {
			if runs++; runs == tc.frees {
				return os.WriteFile(a[len(a)-1], []byte("dt"), 0o600)
			}
			_ = os.WriteFile(a[len(a)-1], []byte("half"), 0o600)
			_ = os.WriteFile(a[slices.Index(a, "/Out")+1], []byte("\ufeff"+tc.says), 0o600)
			return errors.New("1cv8 завершился с кодом 1")
		}
		op := &Op{ID: "op_1", Op: "base.dump", Base: "shop-one", log: newOpLog()}
		r := ta.s.runner("1cv8.exe", time.Minute, op.log)
		r.LogDir, r.Exec = t.TempDir(), f
		err := baseDump(t.Context(), ta.s, op, r)
		if runs > tc.runs || (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %d runs, %v", tc.name, runs, err)
		}
		entries, _ := os.ReadDir(ta.s.cfg.Path(FilesDir))
		if want := len(op.Files); len(entries) != want {
			t.Errorf("%s: %d files left, want %d", tc.name, len(entries), want)
		}
		for _, e := range entries {
			_ = os.Remove(ta.s.cfg.Path(FilesDir + "/" + e.Name()))
		}
		if tc.name == "sessions" && (!errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), "one cluster session list -b shop-one")) {
			t.Errorf("a busy base = %v", err)
		}
	}
}
