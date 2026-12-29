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
	dbOf    = "db"
	spelled = "<StandardAttributes/>\n"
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
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "./testdata/1cv8").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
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
	code, out, errOut := run(t, "agent", "user", "add", name, "--scope", scopes, "--bases", "*", "-q")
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

// conf is the configuration with this catalog Товары.
func conf(goods string) map[string]string {
	return map[string]string{"Configuration.xml": rootXML, "Catalogs/Товары.xml": goods}
}

// TestPullAgent: a prod base with an agent is dumped by it with a key that
// only reads, and nothing stays there; a file is taken only when --prod-dir
// says so, and an agent that does not answer is an error.
func TestPullAgent(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf("<a>1</a>\n"))
	s.set(t, "shop-prod", conf("<a>2</a>\n"))
	s.key(t, "reader", "read")
	dir := filepath.Join(s.home, "prod") // ONE_PROD_DIR of the test
	old, _ := json.Marshal(conf("<a>1</a>\n"))
	if err := putFiles(dir, map[string]string{"shop.cf": string(old)}); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := run(t, "pull")
	if code != ExitOK || !strings.Contains(out, "на проде, нет в git (файлов: 1):\n      Catalogs/Товары (1)") ||
		!strings.Contains(out, "непринятых правок (F7) в shop-prod нет") {
		t.Errorf("pull = %d\n%s%s", code, out, errOut)
	}
	if left := s.left(t); len(left) > 0 {
		t.Errorf("left on the agent: %q", left)
	}
	code, out, _ = run(t, "status")
	if code != ExitOK || !strings.Contains(out, "сверка – ") || strings.Contains(out, "новее") {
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
	code, out, errOut = run(t, "pull", "--json", "shop")
	if err := json.Unmarshal([]byte(strings.Trim(strings.TrimSpace(out), "[]")), &r); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if code != ExitOK || len(r.Prod) != 1 || r.Unaccepted.Same {
		t.Errorf("pull with changes nobody accepted = %d %+v", code, r)
	}

	s.srv.Close()
	code, out, errOut = run(t, "pull")
	if code != ExitError || out != "" || !strings.Contains(errOut, "--prod-dir") {
		t.Errorf("pull without the agent = %d\n%s%s", code, out, errOut)
	}
	code, out, errOut = run(t, "pull", "--prod-dir", dir)
	if code != ExitOK || !strings.Contains(out, "прод (shop.cf, ") || !strings.Contains(out, "отличий нет") {
		t.Errorf("pull --prod-dir = %d\n%s%s", code, out, errOut)
	}
}

// TestPushGate: a push stops before it takes away an edit git does not have,
// goes over it when told to, and is not stopped by an older version from git
// or by an object written in other words.
func TestPushGate(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf("<a>1</a>\n"))
	s.commit(t, conf("<a>2</a>\n"))
	for _, base := range []string{"shop-prod", "shop-test"} {
		s.set(t, base, conf("<a>edit</a>\n"))
		code, out, errOut := run(t, "push", base, "--allow-prod", "--json")
		var res struct{ Before struct{ Lost []string } }
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		if code != ExitRefused || !slices.Equal(res.Before.Lost, []string{"Catalogs/Товары.xml"}) ||
			!strings.Contains(errOut, "Catalogs/Товары (1)") || s.main(t, base) != "<a>edit</a>\n" {
			t.Errorf("push to %s = %d, main %q\n%s%s", base, code, s.main(t, base), out, errOut)
		}
		if left := s.left(t); len(left) > 0 {
			t.Errorf("left on the agent: %q", left)
		}
	}

	code, out, errOut := run(t, "push", "--allow-prod", "--overwrite", "-q")
	if code != ExitOK || !strings.Contains(errOut, "Catalogs/Товары (1)") || s.main(t, "shop-prod") != "<a>2</a>\n" {
		t.Errorf("push --overwrite = %d, main %q\n%s%s", code, s.main(t, "shop-prod"), out, errOut)
	}
	if !strings.Contains(out, "основная конфигурация shop-prod (") || !strings.Contains(out, "отличий нет") {
		t.Errorf("push says:\n%s", out)
	}
	code, out, _ = run(t, "status")
	if code != ExitOK || !strings.Contains(out, "на проде 1") {
		t.Errorf("status before F7 = %d\n%s", code, out)
	}

	for name, goods := range map[string]string{
		"an older version": "<a>1</a>\n", "other words": "<a>2</a>\n" + spelled,
	} {
		s.set(t, "shop-test", conf(goods))
		if code, out, errOut := run(t, "push", "shop-test"); code != ExitOK || s.main(t, "shop-test") != "<a>2</a>\n" {
			t.Errorf("push over %s = %d\n%s%s", name, code, out, errOut)
		}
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
			files["Catalogs/"+c+".xml"] = "<a>1</a>\n"
		}
		files["Catalogs/Товары.xml"] = goods
		files[role] = "<Rights>\n" + rights.String() + "</Rights>\n"
		files["Configuration.xml"] = strings.Replace(rootXML, "<Catalog>Товары</Catalog>", "<Role>Кладовщик</Role>"+list.String(), 1)
		return files
	}
	s := newStand(t)
	v1, v2 := shop("<a>1</a>\n", "Склады", "Товары"), shop("<a>2</a>\n", "Бренды", "Товары", "Склады")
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
	if got := s.accept(t, "shop-test"); got["Configuration.xml"] != want || got["Catalogs/Товары.xml"] != "<a>2</a>\n" {
		t.Errorf("the objects delivered %q", got)
	}

	code, out, errOut = run(t, "push", "shop-test")
	if got := s.accept(t, "shop-test"); code != ExitOK || !maps.Equal(got, v2) || !strings.Contains(errOut, "порядок объектов") {
		t.Errorf("a full push after = %d, the base %q\n%s%s", code, got, out, errOut)
	}
}
