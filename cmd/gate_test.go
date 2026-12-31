// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/git"
)

// What cmd/testdata/1cv8 calls the two configurations of a base, and what it
// takes for other words.
const (
	mainOf  = "1Cv8.1CD"
	dbOf    = "1Cv8.1CL"
	spelled = "<StandardAttributes>как было</StandardAttributes>\n"
)

func cfFiles(cf string) (map[string]string, error) {
	b, err := os.ReadFile(cf)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	return files, json.Unmarshal(b, &files)
}

func putFiles(dir string, files map[string]string) error {
	for f, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			return err
		}
	}
	return nil
}

// buildPlatform makes exe a platform of testdata/1cv8, one that runs.
func buildPlatform(t *testing.T, exe string) {
	t.Helper()
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "./testdata/1cv8").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// stand is the project shop with an agent, a real one, over the fake
// platform: shop-prod and shop-test are bases of it.
type stand struct {
	home, agentDir string
	srv            *httptest.Server
}

func newStand(t *testing.T) *stand {
	t.Helper()
	h := emptyHome(t)
	s := &stand{home: h, agentDir: filepath.Join(h, "agent")}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(h, "1cv8", "8.3.27.1", "bin", "1cv8.exe")
	buildPlatform(t, exe)
	quoted := func(parts ...string) string {
		return "'" + filepath.Join(append([]string{h}, parts...)...) + "'"
	}
	must(os.MkdirAll(s.agentDir, 0o700))
	must(os.WriteFile(filepath.Join(s.agentDir, agent.ConfigFile), []byte(`listen: 127.0.0.1:0
allow-from: [127.0.0.1]
allow-prod-writes: true
platform: '`+exe+`'
bases:
  shop-prod: {file: `+quoted("srv", "shop-prod")+`, role: prod}
  shop-test: {file: `+quoted("srv", "shop-test")+`, role: dev}
`), 0o600))
	cfg, err := agent.LoadConfig(s.agentDir)
	must(err)
	s.srv = httptest.NewTLSServer(agent.New(cfg, "test", nil).Handler())
	t.Cleanup(s.srv.Close)
	t.Setenv("ONE_CONFIG", filepath.Join(h, "one.yaml"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(h, "state"))
	t.Setenv("ONE_AGENT_DIR", s.agentDir)
	must(os.WriteFile(filepath.Join(h, "one.yaml"), []byte(`platform: '`+exe+`'
artifacts: `+quoted("art")+`
agents:
  loc: {url: "`+s.srv.URL+`", fingerprint: "`+agent.Fingerprint(s.srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
bases:
  shop-prod: {agent: loc, role: prod}
  shop-test: {agent: loc, role: dev}
`), 0o644))
	s.key(t, "dev", "read,act,prod-act")

	must(putFiles(s.shop(), map[string]string{".gitignore": ".one/\n"}))
	if err := git.Init(t.Context(), s.shop()); err != nil {
		t.Skip("нет git:", err)
	}
	t.Chdir(s.shop())
	return s
}

func (s *stand) shop() string { return filepath.Join(s.home, "conf", "shop") }

// key makes a user of the agent and has one come with its key.
func (s *stand) key(t *testing.T, name, scopes string) {
	t.Helper()
	code, out, errOut := run(t, "agent", "key", "add", name, "--scope", scopes, "--bases", "*", "-q")
	if code != ExitOK {
		t.Fatal(errOut)
	}
	lines := strings.Fields(out)
	t.Setenv("LOC_KEY", lines[len(lines)-1])
}

// commit commits the files and releases a .cf of them.
func (s *stand) commit(t *testing.T, files map[string]string) {
	t.Helper()
	if err := errors.Join(putFiles(s.shop(), files), os.MkdirAll(filepath.Join(s.home, "art"), 0o755)); err != nil {
		t.Fatal(err)
	}
	r := git.Open(s.shop())
	for _, args := range [][]string{
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"},
	} {
		if _, err := r.Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	short, err := r.Short(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	paths, err := r.Lines(t.Context(), "-c", "core.quotepath=off", "ls-files", "*.xml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range paths {
		b, err := os.ReadFile(filepath.Join(s.shop(), filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		all[f] = string(b)
	}
	cf, _ := json.Marshal(all)
	if err := os.WriteFile(filepath.Join(s.home, "art", "shop-20261227-100000-"+short+".cf"), cf, 0o644); err != nil {
		t.Fatal(err)
	}
}

// set makes both configurations of a base of the agent these files.
func (s *stand) set(t *testing.T, base string, files map[string]string) {
	t.Helper()
	cf, _ := json.Marshal(files)
	dir := filepath.Join(s.home, "srv", base)
	if err := putFiles(dir, map[string]string{mainOf: string(cf), dbOf: string(cf)}); err != nil {
		t.Fatal(err)
	}
}

// main is the catalog Товары in the main configuration of the base.
func (s *stand) main(t *testing.T, base string) string {
	t.Helper()
	files, err := cfFiles(filepath.Join(s.home, "srv", base, mainOf))
	if err != nil {
		t.Fatal(err)
	}
	return files["Catalogs/Товары.xml"]
}

// left are the .cf the agent keeps.
func (s *stand) left(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(s.agentDir, agent.FilesDir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

const rootXML = "<MetaDataObject><Configuration><Properties><Name>Магазин</Name></Properties>" +
	"<ChildObjects><Catalog>Товары</Catalog></ChildObjects></Configuration></MetaDataObject>\n"

// catalog is the file of a catalog with this inside.
func catalog(text string) string {
	return "<MetaDataObject><Catalog>" + text + "</Catalog></MetaDataObject>\n"
}

// conf is the configuration with this catalog Товары.
func conf(goods string) map[string]string {
	return map[string]string{"Configuration.xml": rootXML, "Catalogs/Товары.xml": goods}
}

// TestDiffAgent: a prod base with an agent is dumped by it with a key that
// only reads, and nothing stays there; a file is taken only when --prod-dir
// says so, and an agent that does not answer is an error.
func TestDiffAgent(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf("<a>1</a>\n"))
	s.set(t, "shop-prod", conf("<a>2</a>\n"))
	s.key(t, "reader", "read")
	dir := filepath.Join(s.home, "prod") // ONE_PROD_DIR of the test
	old, _ := json.Marshal(conf("<a>1</a>\n"))
	if err := putFiles(dir, map[string]string{"shop.cf": string(old)}); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := run(t, "diff")
	if code != ExitOK || !strings.Contains(out, "изменено на проде мимо git (файлов: 1):\n      Catalogs/Товары (1)") ||
		strings.Contains(out+errOut, "отличий нет") || !strings.Contains(errOut, "непринятых правок в shop-prod нет") {
		t.Errorf("diff = %d\n%s%s", code, out, errOut)
	}
	if left := s.left(t); len(left) > 0 {
		t.Errorf("left on the agent: %q", left)
	}
	code, out, _ = run(t, "status")
	if code != ExitOK || !strings.Contains(out, "сверка: ") || strings.Contains(out, "новее") {
		t.Errorf("status = %d\n%s", code, out)
	}

	accepted, _ := json.Marshal(conf("<a>3</a>\n"))
	if err := putFiles(filepath.Join(s.home, "srv", "shop-prod"), map[string]string{mainOf: string(accepted)}); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Prod       []string
		Unaccepted struct{ Same bool }
	}
	r.Unaccepted.Same = true
	code, out, errOut = run(t, "diff", "--json", "shop-prod") // the prod base stands for its project
	if err := json.Unmarshal([]byte(strings.Trim(strings.TrimSpace(out), "[]")), &r); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if code != ExitOK || len(r.Prod) != 1 || r.Unaccepted.Same {
		t.Errorf("diff with changes nobody accepted = %d %+v", code, r)
	}

	s.srv.Close()
	code, out, errOut = run(t, "diff")
	if code != ExitError || out != "" || !strings.Contains(errOut, "--prod-dir") {
		t.Errorf("diff without the agent = %d\n%s%s", code, out, errOut)
	}
	code, out, errOut = run(t, "diff", "--prod-dir", dir)
	if code != ExitOK || !strings.Contains(out, "прод (shop.cf, ") || !strings.Contains(out, "отличий нет") {
		t.Errorf("diff --prod-dir = %d\n%s%s", code, out, errOut)
	}
}

// TestPull: one diff changes nothing in the project; one pull carries the
// edits of prod into the working tree and X-one, and commits nothing. It
// refuses a dirty tree and a conflict, after the report; with nothing to
// carry neither is in its way.
func TestPull(t *testing.T) {
	const goods = "Catalogs/Товары.xml"
	all := func(goodsText, brands, prices string) map[string]string {
		return map[string]string{
			"Configuration.xml": strings.Replace(rootXML, "</Catalog>", "</Catalog><Catalog>Бренды</Catalog><Catalog>Цены</Catalog>", 1),
			goods:               catalog(goodsText), "Catalogs/Бренды.xml": catalog(brands), "Catalogs/Цены.xml": catalog(prices),
		}
	}
	s := newStand(t)
	s.commit(t, all("1", "1", "1"))
	makeBase(t, s.home, "shop-one")
	one := filepath.Join(s.home, "shop-one")
	const loaded = "до переноса"
	if err := os.WriteFile(filepath.Join(one, mainOf), []byte(loaded), 0o644); err != nil {
		t.Fatal(err)
	}
	r := git.Open(s.shop())
	changed := func() string {
		t.Helper()
		lines, err := r.Lines(t.Context(), "-c", "core.quotepath=off", "status", "--short")
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(one, mainOf))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != loaded {
			lines = append(lines, "shop-one")
		}
		return strings.Join(lines, ", ")
	}
	const report = "изменено на проде мимо git (файлов: 1):\n      Catalogs/Товары (1)"

	s.set(t, "shop-prod", all("edit", "1", "1"))
	for _, args := range [][]string{{"diff"}, {"pull", "-n"}, {"diff", "-n"}} {
		code, out, errOut := run(t, args...)
		if code != ExitOK || strings.Contains(out, report) != (len(args) == 1) || changed() != "" {
			t.Errorf("%q = %d, changed %q\n%s%s", args, code, changed(), out, errOut)
		}
	}

	note := map[string]string{"Catalogs/Склады.xml": catalog("наше")}
	if err := putFiles(s.shop(), note); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "pull")
	if code != ExitRefused || !strings.Contains(out, report) || !strings.Contains(errOut, "незакоммиченные изменения") ||
		changed() != "?? Catalogs/Склады.xml" {
		t.Errorf("pull into a dirty tree = %d, changed %q\n%s%s", code, changed(), out, errOut)
	}
	if err := os.Remove(filepath.Join(s.shop(), "Catalogs", "Склады.xml")); err != nil {
		t.Fatal(err)
	}

	if code, out, errOut = run(t, "pull"); code != ExitOK || !strings.Contains(out, report) || changed() != " M "+goods+", shop-one" {
		t.Errorf("pull = %d, changed %q\n%s%s", code, changed(), out, errOut)
	}
	if got, err := cfFiles(filepath.Join(one, mainOf)); err != nil || got[goods] != catalog("edit") {
		t.Errorf("shop-one after a pull: %q, %v", got, err)
	}
	// The edit is not committed yet: carrying it again is refused, but once
	// prod has nothing new the dirty tree is in nobody's way.
	if code, out, errOut = run(t, "pull"); code != ExitRefused {
		t.Errorf("the same pull again = %d\n%s%s", code, out, errOut)
	}
	s.set(t, "shop-prod", all("1", "1", "1"))
	if code, out, errOut = run(t, "pull"); code != ExitOK || !strings.Contains(out, "отличий нет") || !strings.Contains(errOut, "переносить нечего") {
		t.Errorf("pull of nothing = %d\n%s%s", code, out, errOut)
	}

	s.commit(t, all("наше", "наше", "1"))
	s.set(t, "shop-prod", all("их", "1", "их"))
	code, out, errOut = run(t, "pull")
	if code != ExitRefused || !strings.Contains(out, "      Catalogs/Товары (1), правили и у нас\n") ||
		!strings.Contains(errOut, "есть конфликты (1)") || changed() != "shop-one" {
		t.Errorf("pull with a conflict = %d, changed %q\n%s%s", code, changed(), out, errOut)
	}
	s.set(t, "shop-prod", all("их", "1", "1")) // and with nothing but a conflict
	if code, out, errOut = run(t, "pull"); code != ExitRefused || !strings.Contains(errOut, "есть конфликты (1)") {
		t.Errorf("pull of a conflict alone = %d\n%s%s", code, out, errOut)
	}
}

// TestPushGate: a push stops before it takes away an edit git does not have,
// goes over it when told to, and is not stopped by an older version from git
// or by an object written in other words.
func TestPushGate(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.commit(t, conf(catalog("2")))
	for _, base := range []string{"shop-prod", "shop-test"} {
		s.set(t, base, conf(catalog("edit")))
		code, out, errOut := run(t, "push", base, "--allow-prod", "--json")
		var res struct{ Before struct{ Lost []string } }
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		if code != ExitRefused || !slices.Equal(res.Before.Lost, []string{"Catalogs/Товары.xml"}) ||
			!strings.Contains(errOut, "Catalogs/Товары (1)") || s.main(t, base) != catalog("edit") {
			t.Errorf("push to %s = %d, main %q\n%s%s", base, code, s.main(t, base), out, errOut)
		}
		if left := s.left(t); len(left) > 0 {
			t.Errorf("left on the agent: %q", left)
		}
	}

	code, out, errOut := run(t, "push", "--allow-prod", "--overwrite", "-q")
	if code != ExitOK || !strings.Contains(errOut, "Catalogs/Товары (1)") || s.main(t, "shop-prod") != catalog("2") {
		t.Errorf("push --overwrite = %d, main %q\n%s%s", code, s.main(t, "shop-prod"), out, errOut)
	}
	if !strings.Contains(out, "основная конфигурация shop-prod (") || !strings.Contains(out, "отличий нет") {
		t.Errorf("push says:\n%s", out)
	}
	code, out, _ = run(t, "status")
	if code != ExitOK || !strings.Contains(out, "конфликт 1") {
		t.Errorf("status before F7 = %d\n%s", code, out)
	}

	for name, goods := range map[string]string{
		"an older version": catalog("1"), "other words": catalog("2") + spelled,
	} {
		s.set(t, "shop-test", conf(goods))
		if code, out, errOut := run(t, "push", "shop-test"); code != ExitOK || s.main(t, "shop-test") != catalog("2") {
			t.Errorf("push over %s = %d\n%s%s", name, code, out, errOut)
		}
	}
}

// TestDiffTellsPush: one diff says whether prod takes a delivery now, and one push
// does as it says.
func TestDiffTellsPush(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.commit(t, conf(catalog("2")))
	waits, _ := json.Marshal(conf(catalog("ждет")))
	for _, tc := range []struct {
		name, prod string
		waits      bool // for F7
		says       string
		code       int
	}{
		{"an edit", "чужое", false, "one push сейчас откажет: он затер бы изменения прода. Сохранить их: ", ExitRefused},
		{"an edit that waits for F7", "1", true, "one push сейчас откажет: на проде есть правки, которые ждут F7. Показать их: one diff --pending shop-prod\n", ExitRefused},
		{"ours is not there", "1", false, "one push сейчас доставит это: затирать на проде нечего\n", ExitOK},
		{"the same", "2", false, "отличий нет\n", ExitOK},
	} {
		s.set(t, "shop-prod", conf(catalog(tc.prod)))
		if tc.waits {
			if err := putFiles(filepath.Join(s.home, "srv", "shop-prod"), map[string]string{mainOf: string(waits)}); err != nil {
				t.Fatal(err)
			}
		}
		code, out, errOut := run(t, "diff")
		if code != ExitOK || !strings.Contains(out, tc.says) || strings.Contains(out+errOut, "отличий нет") != (tc.name == "the same") ||
			strings.Contains(out, "one push") == (tc.name == "the same") {
			t.Errorf("%s: diff = %d\n%s%s", tc.name, code, out, errOut)
		}
		if code, _, errOut := run(t, "push", "--allow-prod"); code != tc.code {
			t.Errorf("%s: push = %d, want %d\n%s", tc.name, code, tc.code, errOut)
		}
	}
}

// TestBothEdited: a file edited here and on prod is a conflict though HEAD is
// as close to prod by its files as the commit prod was released from: neither
// a pull nor a push goes over either edit. Put together by hand it stops no
// pull, a push goes over it when told to, and status names it.
func TestBothEdited(t *testing.T) {
	const goods, stores = "Catalogs/Товары.xml", "Catalogs/Склады.xml"
	files := func(stores string, lines ...string) map[string]string {
		return map[string]string{
			"Configuration.xml": strings.Replace(rootXML, "</Catalog>", "</Catalog><Catalog>Склады</Catalog>", 1),
			goods:               catalog("\n" + strings.Join(lines, "\n") + "\n"), "Catalogs/Склады.xml": catalog(stores),
		}
	}
	s := newStand(t)
	s.commit(t, files("1", "<a/>"))
	s.commit(t, files("1", "<a/>", "<our/>"))
	makeBase(t, s.home, "shop-one")
	s.set(t, "shop-prod", files("1", "<a/>", "<their/>", "<edit/>"))

	code, out, errOut := run(t, "pull")
	if code != ExitRefused || !strings.Contains(out, "      Catalogs/Товары (1), правили и у нас\n") ||
		!strings.Contains(errOut, goods) || !strings.Contains(errOut, "prod.diff") {
		t.Errorf("a pull over ours = %d\n%s%s", code, out, errOut)
	}
	code, out, errOut = run(t, "push", "--allow-prod")
	if code != ExitRefused || !strings.Contains(errOut, "перенести в файлы проекта руками") {
		t.Errorf("a push over theirs = %d\n%s%s", code, out, errOut)
	}

	both := files("1", "<a/>", "<our/>", "<their/>", "<edit/>")
	s.commit(t, both)
	code, out, errOut = run(t, "push", "--allow-prod")
	if code != ExitRefused || !strings.Contains(errOut, "все ее строки уже есть в git") || !strings.Contains(errOut, "--overwrite") {
		t.Errorf("a push of both = %d\n%s%s", code, out, errOut)
	}
	s.set(t, "shop-prod", files("2", "<a/>", "<their/>", "<edit/>"))
	cf, _ := json.Marshal(both)
	if err := os.WriteFile(filepath.Join(s.home, "shop-one", mainOf), cf, 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = run(t, "pull")
	if code != ExitOK || !strings.Contains(out, "      Catalogs/Товары (1), все строки уже есть в git\n") {
		t.Errorf("a pull past them = %d\n%s%s", code, out, errOut)
	}
	got, err := cfFiles(filepath.Join(s.home, "shop-one", mainOf))
	if err != nil || got[goods] != both[goods] || got[stores] != catalog("2") {
		t.Errorf("shop-one after the pull: %q, %v", got, err)
	}
	lines, err := git.Open(s.shop()).Lines(t.Context(), "-c", "core.quotepath=off", "status", "--short")
	if err != nil || !slices.Equal(lines, []string{" M " + stores}) {
		t.Errorf("git status %q, %v", lines, err)
	}
	if code, out, _ = run(t, "status"); code != ExitOK || !strings.Contains(out, "на проде 1, правки уже в git 1") {
		t.Errorf("status = %d\n%s", code, out)
	}
	var st []struct {
		Prod struct{ Counts map[string]int }
	}
	code, out, _ = run(t, "status", "--json")
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != ExitOK || len(st) != 1 || st[0].Prod.Counts["merged"] != 1 {
		t.Errorf("status --json = %d %v\n%s", code, err, out)
	}

	s.commit(t, files("2", "<a/>", "<our/>", "<their/>", "<edit/>"))
	if code, out, errOut = run(t, "push", "--allow-prod", "--overwrite"); code != ExitOK || !strings.Contains(s.main(t, "shop-prod"), "<our/>") {
		t.Errorf("a push over them = %d\n%s%s", code, out, errOut)
	}
}

// accept is F7 on a base of the agent.
func (s *stand) accept(t *testing.T, base string) map[string]string {
	t.Helper()
	dir := filepath.Join(s.home, "srv", base)
	files, err := cfFiles(filepath.Join(dir, mainOf))
	if err != nil {
		t.Fatal(err)
	}
	s.set(t, base, files)
	return files
}

// TestPushMergeRole: a role with rights on what the base does not have is
// refused before the base, or goes without them when told to; that and the
// order a merge leaves in the base stop no push after it.
func TestPushMergeRole(t *testing.T) {
	const role = "Roles/Кладовщик/Ext/Rights.xml"
	shop := func(goods string, catalogs ...string) map[string]string {
		var list, rights strings.Builder
		files := map[string]string{}
		for _, c := range catalogs {
			list.WriteString("<Catalog>" + c + "</Catalog>")
			rights.WriteString("<object>\n<name>Catalog." + c + "</name>\n<right>View</right>\n</object>\n")
			files["Catalogs/"+c+".xml"] = catalog("1")
		}
		files["Catalogs/Товары.xml"] = goods
		files[role] = "<Rights>\n" + rights.String() + "</Rights>\n"
		files["Configuration.xml"] = strings.Replace(rootXML, "<Catalog>Товары</Catalog>", "<Role>Кладовщик</Role>"+list.String(), 1)
		return files
	}
	s := newStand(t)
	v1, v2 := shop(catalog("1"), "Склады", "Товары"), shop(catalog("2"), "Бренды", "Товары", "Склады")
	s.commit(t, v1)
	s.commit(t, v2)
	s.set(t, "shop-test", v1)

	code, out, errOut := run(t, "push", "shop-test", "--merge", "Role.Кладовщик")
	if code != ExitRefused || !maps.Equal(s.accept(t, "shop-test"), v1) || len(s.left(t)) > 0 {
		t.Errorf("a role that loses rights = %d, left %q\n%s%s", code, s.left(t), out, errOut)
	}
	for _, say := range []string{"Role.Кладовщик: права на Catalog.Бренды", "--merge Catalog.Бренды", "--drop-rights", "база не тронута"} {
		if !strings.Contains(errOut, say) {
			t.Errorf("the refusal does not say %q:\n%s", say, errOut)
		}
	}

	code, out, errOut = run(t, "push", "shop-test", "--merge", "Role.Кладовщик", "--drop-rights", "--json")
	var res struct {
		Lost   []struct{ Role, On string } `json:"lost_rights"`
		Report struct{ Narrowed []string }
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if code != ExitOK || len(res.Lost) != 1 || res.Lost[0].On != "Catalog.Бренды" || !slices.Equal(res.Report.Narrowed, []string{role}) {
		t.Errorf("--drop-rights = %d %+v\n%s", code, res, errOut)
	}
	if got := s.accept(t, "shop-test"); strings.Contains(got[role], "Бренды") || got["Configuration.xml"] != v1["Configuration.xml"] {
		t.Errorf("--drop-rights delivered %q", got)
	}

	// What the role gives rights on comes, and leaves the order alone.
	if code, out, errOut = run(t, "push", "shop-test", "--merge", "Catalog.Бренды,Catalog.Товары"); code != ExitOK {
		t.Errorf("objects after the role = %d\n%s%s", code, out, errOut)
	}
	want := strings.Replace(v1["Configuration.xml"], "</ChildObjects>", "<Catalog>Бренды</Catalog></ChildObjects>", 1)
	if got := s.accept(t, "shop-test"); got["Configuration.xml"] != want || got["Catalogs/Товары.xml"] != catalog("2") {
		t.Errorf("the objects delivered %q", got)
	}

	code, out, errOut = run(t, "push", "shop-test")
	if got := s.accept(t, "shop-test"); code != ExitOK || !maps.Equal(got, v2) || !strings.Contains(errOut, "порядок объектов") {
		t.Errorf("a full push after = %d, the base %q\n%s%s", code, got, out, errOut)
	}
}

// TestPushMergeNew: an object new to the base goes by its name in either
// language, and the words the merge wrote it in are an edit neither to the
// push nor to a diff after F7; an edit made there after is one, and so is
// what a .cf not of HEAD has.
func TestPushMergeNew(t *testing.T) {
	shop := func(brands string) map[string]string {
		return map[string]string{
			"Configuration.xml":   strings.Replace(rootXML, "</Catalog>", "</Catalog><Catalog>Бренды</Catalog>", 1),
			"Catalogs/Товары.xml": catalog("1"), "Catalogs/Бренды.xml": brands,
		}
	}
	const brands = "Catalogs/Бренды.xml"
	s := newStand(t)
	s.commit(t, conf(catalog("1")))
	s.commit(t, shop(catalog("1")))
	releases, _ := filepath.Glob(filepath.Join(s.home, "art", "*.cf"))
	head := slices.MaxFunc(releases, func(a, b string) int {
		one, _ := os.Stat(a)
		two, _ := os.Stat(b)
		return int(one.Size() - two.Size())
	})
	release, err := os.ReadFile(head)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := json.Marshal(shop(catalog("2")))
	if err := putFiles(s.home, map[string]string{"copy.cf": string(release), "other.cf": string(other)}); err != nil {
		t.Fatal(err)
	}

	push := func(args ...string) (int, string, string) {
		// Another base each time: of one the brands vanished from it is an edit.
		if err := os.RemoveAll(filepath.Join(s.shop(), ".one", "prod")); err != nil {
			t.Fatal(err)
		}
		s.set(t, "shop-prod", conf(catalog("1")))
		return run(t, append([]string{"push", "--allow-prod"}, args...)...)
	}
	for _, args := range [][]string{
		{"--merge", "Справочник.Бренды, Catalog.Бренды"},
		{"--merge", "Catalog.Бренды", "--cf", filepath.Join(s.home, "copy.cf")},
	} {
		code, out, errOut := push(args...)
		got := s.accept(t, "shop-prod")[brands]
		if code != ExitOK || !strings.Contains(got, spelled) || strings.Contains(errOut, "Справочник.Бренды, ") {
			t.Fatalf("push %q = %d, delivered %q\n%s%s", args, code, got, out, errOut)
		}
		if code, out, errOut = run(t, "diff"); code != ExitOK || !strings.Contains(out, "отличий нет (кроме записи XML") {
			t.Errorf("diff after push %q = %d\n%s%s", args, code, out, errOut)
		}
	}
	if code, out, errOut := run(t, "push", "--allow-prod"); code != ExitOK || s.accept(t, "shop-prod")[brands] != catalog("1") {
		t.Errorf("a full push after = %d\n%s%s", code, out, errOut)
	}

	s.set(t, "shop-prod", shop(catalog("правка")+spelled))
	if code, out, _ := run(t, "diff"); code != ExitOK || !strings.Contains(out, "изменено на проде мимо git (файлов: 1):\n      Catalogs/Бренды (1)") {
		t.Errorf("diff of an edited object = %d\n%s", code, out)
	}
	if code, out, errOut := run(t, "push", "--allow-prod", "--merge", "Справочник.Бренды"); code != ExitRefused {
		t.Errorf("push over an edit = %d\n%s%s", code, out, errOut)
	}

	code, out, errOut := push("--merge", "Catalog.Бренды", "--cf", filepath.Join(s.home, "other.cf"))
	if code != ExitError || !strings.Contains(errOut, "отличаются от git:\n  "+brands) {
		t.Errorf("push of another .cf = %d\n%s%s", code, out, errOut)
	}
	if code, _, errOut := push("--merge", ""); code != ExitUsage || !strings.Contains(errOut, "--merge") {
		t.Errorf("--merge of nothing = %d\n%s", code, errOut)
	}
}

// TestPushMergeRest: what a push of some of the new objects left out goes
// with the next one, and is no edit of the base until somebody deletes it
// there.
func TestPushMergeRest(t *testing.T) {
	const brands, checks = "Catalogs/Бренды.xml", "Catalogs/Проверки.xml"
	first := conf(catalog("1"))
	all := maps.Clone(first)
	all["Configuration.xml"] = strings.Replace(rootXML, "</Catalog>", "</Catalog><Catalog>Бренды</Catalog><Catalog>Проверки</Catalog>", 1)
	all[brands], all[checks] = catalog("б"), catalog("п")
	s := newStand(t)
	s.commit(t, first)
	s.commit(t, all)
	push := func(want int, base string, args ...string) string {
		t.Helper()
		code, out, errOut := run(t, append([]string{"push", base, "--allow-prod"}, args...)...)
		if code != want {
			t.Errorf("push %s %q = %d\n%s%s", base, args, code, out, errOut)
		}
		return errOut
	}
	for _, base := range []string{"shop-prod", "shop-test"} {
		s.set(t, base, first)
		if errOut := push(ExitOK, base, "--merge", "Catalog.Бренды"); !strings.Contains(errOut, "one не знает; доставка их принесет: Catalogs/Бренды\n") {
			t.Errorf("the first push says:\n%s", errOut)
		}
		s.accept(t, base)
		push(ExitOK, base, "--merge", "Catalog.Проверки")
		there := s.accept(t, base)
		push(ExitOK, base, "--merge", "Catalog.Товары") // sees them there

		delete(there, brands)
		there["Configuration.xml"] = strings.Replace(there["Configuration.xml"], "<Catalog>Бренды</Catalog>", "", 1)
		s.set(t, base, there)
		push(ExitOK, base, "--merge", "Catalog.Проверки")
		if errOut := push(ExitRefused, base, "--merge", "Catalog.Бренды"); !strings.Contains(errOut, "Catalogs/Бренды (1): удален на базе") {
			t.Errorf("a push of the deleted object says:\n%s", errOut)
		}
		push(ExitRefused, base)
	}

	code, out, errOut := run(t, "diff")
	if code != ExitOK || !strings.Contains(out, "\n      Catalogs/Бренды (1): удален на базе\n") {
		t.Errorf("diff = %d\n%s%s", code, out, errOut)
	}
	if code, out, _ = run(t, "status"); code != ExitOK || !strings.Contains(out, "на проде 1, удалено на проде 1 (one diff)") {
		t.Errorf("status = %d\n%s", code, out)
	}
	var r []struct{ Prod, Deleted, Unsure []string }
	code, out, errOut = run(t, "diff", "--json")
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != ExitOK || len(r) != 1 ||
		!slices.Equal(r[0].Deleted, []string{brands}) || len(r[0].Prod) != 2 || len(r[0].Unsure) > 0 {
		t.Errorf("diff --json = %d, %v, %+v\n%s", code, err, r, errOut)
	}
}
