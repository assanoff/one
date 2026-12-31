// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/one/git"
)

// TestMain gives the tests a home folder of their own: the default folders
// are in it, and none of the tests may touch those of who runs them. What go
// build of the fake platform keeps there stays where it was.
func TestMain(m *testing.M) {
	os.Exit(func() int {
		user, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		cache, err := os.UserCacheDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		home, err := os.MkdirTemp("", "one-home-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(home) //nolint:errcheck // a temporary folder
		for key, value := range map[string]string{
			"GOPATH":  cmp.Or(os.Getenv("GOPATH"), filepath.Join(user, "go")),
			"GOCACHE": cmp.Or(os.Getenv("GOCACHE"), filepath.Join(cache, "go-build")),
			"HOME":    home, "USERPROFILE": home, "ONE_AGENT_DIR": filepath.Join(home, "agent"),
		} {
			if err := os.Setenv(key, value); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		return m.Run()
	}())
}

// noUserHome takes the home folder away: the default folders are gone too.
func noUserHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
}

// run executes the tree as a user types it and returns the exit code with
// stdout and stderr.
func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runIn(t, "", args...)
}

// runIn is run with text on standard input.
func runIn(t *testing.T, text string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootCmd()
	root.SetIn(strings.NewReader(text))
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	os.Args = append([]string{"one"}, args...)
	c, err := root.ExecuteContextC(t.Context())
	code := Report(c, err, args)
	return code, out.String(), errOut.String()
}

// emptyHome points one at a home of its own with one project and no
// configuration file.
func emptyHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("ONE_HOME", h)
	noSettings(t)
	t.Setenv("ONE_PROD_DIR", filepath.Join(h, "prod"))
	dir := filepath.Join(h, "conf", "shop")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Configuration.xml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return h
}

// noSettings gives one a settings file with nothing in it, not the one of the
// person who runs the tests.
func noSettings(t *testing.T) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", file)
}

// makeBase makes an empty file that passes for the file base name in home.
func makeBase(t *testing.T, home, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, name, "1Cv8.1CD"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExitCodes(t *testing.T) {
	h := emptyHome(t)
	t.Chdir(".") // -C changes the folder of the process: back after the test
	for _, tc := range []struct {
		args []string
		code int
	}{
		{nil, ExitOK},
		{[]string{"help", "load"}, ExitOK},
		{[]string{"load", "-h"}, ExitOK},
		{[]string{"bogus"}, ExitUsage},
		{[]string{"load", "--bogus"}, ExitUsage},
		{[]string{"load", "extra"}, ExitUsage},
		{[]string{"cfg", "dump", "x.cf"}, ExitUsage},
		{[]string{"-C", t.TempDir(), "load"}, ExitNotFound},
		{[]string{"init", "nosuch"}, ExitNotFound},
		{[]string{"diff", "-C", filepath.Join(h, "conf", "shop")}, ExitRefused},
		{[]string{"pull", "-C", filepath.Join(h, "conf", "shop")}, ExitRefused},
	} {
		code, _, stderr := run(t, tc.args...)
		if code != tc.code {
			t.Errorf("one %s: exit %d, want %d\n%s", strings.Join(tc.args, " "), code, tc.code, stderr)
		}
	}
}

// TestNotInProject: every command that needs a project answers a folder of
// none with exit 4 and the call that would do, naming no folder no one set.
func TestNotInProject(t *testing.T) {
	h := emptyHome(t)
	t.Chdir(t.TempDir())
	conf := filepath.Join(h, "conf", "<проект>")
	for _, conf := range []string{conf, "git с XML-выгрузкой конфигурации"} {
		for _, call := range []string{
			"load", "release", "diff", "pull", "push", "cfg export", "cfg roles",
		} {
			code, _, stderr := run(t, strings.Fields(call)...)
			if code != ExitNotFound || !strings.Contains(stderr, "текущий каталог не в проекте") ||
				!strings.Contains(stderr, "("+conf+")") || !strings.Contains(stderr, "one -C <каталог> "+call+"\n") {
				t.Errorf("one %s: exit %d\n%s", call, code, stderr)
			}
		}
		t.Setenv("ONE_HOME", "") // and so no conf
		noUserHome(t)
	}
}

// TestUnsetFolders: with no folder set and none by default, a command that
// needs one fails with exit 2 and says how to set it; --prod-dir sets
// prod-dir.
func TestUnsetFolders(t *testing.T) {
	h := t.TempDir()
	noSettings(t)
	t.Setenv("ONE_CONF", filepath.Join(h, "conf"))
	for _, k := range []string{"ONE_HOME", "ONE_PROD_DIR", "ONE_ARTIFACTS"} {
		t.Setenv(k, "") // empty is unset
	}
	noUserHome(t)
	t.Chdir(h)
	code, _, stderr := run(t, "init", "shop")
	if code != ExitUsage || !strings.Contains(stderr, "не задан prod-dir") ||
		!strings.Contains(stderr, "--prod-dir, ONE_PROD_DIR или prod-dir в") {
		t.Errorf("init with no prod-dir: exit %d\n%s", code, stderr)
	}
	prodDir := filepath.Join(h, "prod")
	code, _, stderr = run(t, "init", "shop", "--prod-dir", prodDir)
	if code != ExitNotFound || !strings.Contains(stderr, filepath.Join(prodDir, "shop.cf")) {
		t.Errorf("init --prod-dir: exit %d\n%s", code, stderr)
	}

	proj := filepath.Join(h, "shop")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "Configuration.xml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = run(t, "load", "-C", proj)
	if code != ExitUsage || !strings.Contains(stderr, "не задан home") {
		t.Errorf("load with no home and no .env: exit %d\n%s", code, stderr)
	}
}

// TestNoSettings: with no settings one works in ~/one. The commands that only
// look find nothing there, say so and make no folder.
func TestNoSettings(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	for _, k := range []string{"ONE_CONFIG", "XDG_CONFIG_HOME", "ONE_HOME", "ONE_CONF", "ONE_ARTIFACTS", "ONE_PROD_DIR"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	one := filepath.Join(user, "one")
	for _, tc := range []struct {
		call        string
		code        int
		out, stderr string
	}{
		{"ls", ExitOK, "", "баз нет"},
		{"status", ExitOK, "", "проектов в " + filepath.Join(one, "conf") + " нет"},
		{"status --json", ExitOK, "[]\n", ""},
		{"diff --all", ExitOK, "", "one init"},
		{"config view", ExitOK, "home: " + one + " # по умолчанию\n", "нет файла"},
		{"query -b shop x", ExitNotFound, "", filepath.Join(one, "shop")},
		{"status shop", ExitNotFound, "", "нет проекта shop в " + filepath.Join(one, "conf")},
		{"base create shop-one -n", ExitOK, "", "Создание пустой базы shop-one\n==> план: результат: ~\\one\\shop-one\n==> план: ничего не изменено\n"},
		{"init shop -n --prod-dir " + user, ExitNotFound, "", "shop.cf"},
		{"load", ExitNotFound, "", filepath.Join(one, "conf", "<проект>")},
	} {
		code, out, stderr := run(t, strings.Fields(tc.call)...)
		if code != tc.code || !strings.Contains(out, tc.out) || tc.out == "" && out != "" || !strings.Contains(stderr, tc.stderr) {
			t.Errorf("one %s: exit %d, want %d\n%s%s", tc.call, code, tc.code, out, stderr)
		}
	}
	_, found := doctor(t, "doctor")
	is(t, found, "настройки", statusOK, "умолчания")
	for key, dir := range map[string]string{"home": "", "conf": "conf", "artifacts": "artifacts"} {
		is(t, found, key, statusOK, filepath.Join(one, dir)+" (по умолчанию), еще не создан")
	}
	if _, err := os.Stat(one); err == nil {
		t.Errorf("%s is made", one)
	}

	// A folder somebody set is meant to be there.
	t.Setenv("ONE_CONF", filepath.Join(user, "nowhere"))
	_, found = doctor(t, "doctor")
	is(t, found, "conf", statusError, "нет каталога")
	if code, _, stderr := run(t, "status"); code != ExitNotFound || !strings.Contains(stderr, "нет каталога проектов") {
		t.Errorf("status with no folder of conf: exit %d\n%s", code, stderr)
	}
}

// TestSettingsNotThere: a settings file a person named and that is not there
// is an error with its path, not a machine without settings; doctor and
// config view work, and show it.
func TestSettingsNotThere(t *testing.T) {
	emptyHome(t)
	t.Chdir(t.TempDir())
	file := filepath.Join(t.TempDir(), "none.yaml")
	for _, from := range []string{"--config", "$ONE_CONFIG"} {
		var flag []string
		if from == "--config" {
			flag = []string{"--config", file}
		} else {
			t.Setenv("ONE_CONFIG", file)
		}
		want := "нет файла настроек " + file + " (" + from + ")"
		for _, call := range []string{"ls", "status --all", "query -b shop x", "agent connect srv1 https://1c.example.com:3230"} {
			code, out, stderr := run(t, append(flag, strings.Fields(call)...)...)
			if code != ExitUsage || out != "" || !strings.Contains(stderr, want) {
				t.Errorf("one %s, %s: exit %d\n%s%s", call, from, code, out, stderr)
			}
		}
		code, out, stderr := run(t, append(flag, "config", "view")...)
		if code != ExitOK || !strings.Contains(out, "home: ") || !strings.Contains(stderr, want) {
			t.Errorf("config view, %s: exit %d\n%s%s", from, code, out, stderr)
		}
		code, found := doctor(t, append(flag, "doctor")...)
		if code == ExitOK {
			t.Errorf("doctor, %s: exit 0", from)
		}
		is(t, found, "настройки", statusError, file+" ("+from+")")
	}
	if _, err := os.Stat(file); err == nil {
		t.Errorf("%s is made", file)
	}

	// The place $XDG_CONFIG_HOME gives is nobody's file.
	t.Setenv("ONE_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if code, _, stderr := run(t, "ls"); code != ExitOK {
		t.Errorf("ls with an empty $XDG_CONFIG_HOME: exit %d\n%s", code, stderr)
	}
}

// TestSameNameElsewhere: a project out of conf named as one in it does not
// take that one's bases: not to load, to release or to read. What does not
// go into them works, and -b and .env take what they name.
func TestSameNameElsewhere(t *testing.T) {
	h := emptyHome(t)
	theirs := filepath.Join(h, "conf", "shop")
	for _, b := range []string{"shop-one", "shop"} {
		makeBase(t, h, b)
	}
	other := filepath.Join(t.TempDir(), "shop")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := git.Open(other).Run(t.Context(), "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "Configuration.xml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(other)
	for _, call := range []string{
		"load", "load -n", "release", "cfg load x.cf", "cfg export", "cfg check", "cfg merge x.cf --take Catalog.Товары",
		"base dump -o x.dt", "base open -n", "query x", "query x --json", "describe Catalogs",
		"exec x", "mcp serve", "ext ls",
	} {
		code, out, stderr := run(t, strings.Fields(call)...)
		if code != ExitRefused || out != "" || !strings.Contains(stderr, "ONE_IB_PATH") || !strings.Contains(stderr, "-b shop") {
			t.Errorf("one %s: exit %d\n%s%s", call, code, out, stderr)
		}
	}
	_, _, stderr := run(t, "load")
	for _, say := range []string{filepath.Join(h, "shop-one"), theirs, other, "projects.<имя>.dir: " + other, "-b shop-one"} {
		if !strings.Contains(stderr, say) {
			t.Errorf("the refusal does not say %q:\n%s", say, stderr)
		}
	}

	code, out, stderr := run(t, "status")
	if code != ExitOK || !strings.Contains(out, "shop-one: база проекта "+theirs) {
		t.Errorf("status: exit %d\n%s%s", code, out, stderr)
	}
	var rows []baseRow
	_, out, _ = run(t, "ls", "--json")
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 || rows[0].Current || rows[1].Current {
		t.Errorf("ls: %v\n%s", err, out)
	}
	for _, call := range []string{"load -n -b shop-one", "load -n"} { // the second with .env
		if code, _, stderr := run(t, strings.Fields(call)...); strings.Contains(stderr, theirs) {
			t.Errorf("one %s: exit %d\n%s", call, code, stderr)
		}
		env := "ONE_IB_PATH=" + filepath.Join(h, "shop-one") + "\n"
		if err := os.WriteFile(filepath.Join(other, ".env"), []byte(env), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Chdir(theirs) // the project itself is as before
	if code, _, stderr := run(t, "load", "-n"); strings.Contains(stderr, "называется так же") {
		t.Errorf("load in conf: exit %d\n%s", code, stderr)
	}
}

func TestDryRunIsPreview(t *testing.T) {
	emptyHome(t)
	root := NewRootCmd()
	root.SetArgs([]string{"--dry-run", "version"})
	root.SetOut(&bytes.Buffer{})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if f := root.PersistentFlags().Lookup("preview"); f.Value.String() != "true" {
		t.Error("--dry-run does not set --preview")
	}
}

func TestStatusJSON(t *testing.T) {
	emptyHome(t)
	code, out, stderr := run(t, "status", "--json")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var list []projectStatus
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(list) != 1 || list[0].Project != "shop" || list[0].Dev.Base != "shop-one" || list[0].Prod.Checked {
		t.Errorf("status = %+v", list)
	}
}

func TestErrorJSON(t *testing.T) {
	emptyHome(t)
	code, out, stderr := run(t, "--json", "init", "nosuch")
	if code != ExitNotFound || out != "" {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	var e struct {
		Error struct {
			Code     string `json:"code"`
			ExitCode int    `json:"exit_code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &e); err != nil || e.Error.Code != "NOT_FOUND" || e.Error.ExitCode != 4 {
		t.Errorf("stderr %q: %v", stderr, err)
	}
}

func TestConfigFile(t *testing.T) {
	h := emptyHome(t)
	file := filepath.Join(h, "config.yaml")
	yml := `timeout: 30m
bases:
  shop-prod:
    server: 1c.example.com
    ref: shop
    role: prod
    password: env:SHOP_PW
`
	if err := os.WriteFile(file, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", file)
	t.Setenv("ONE_PLATFORM", "8.3.25")
	code, out, stderr := run(t, "base", "ls", "--json")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var rows []baseRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1].Name != "shop-one" || rows[1].Role != "dev" || rows[0].Name != "shop-prod" || rows[0].Role != "prod" || rows[0].Password != "env:SHOP_PW" {
		t.Errorf("bases = %+v", rows)
	}
	makeBase(t, h, "shop") // a copy with data, beside the project's own base
	if _, out, _ := run(t, "base", "ls"); !strings.Contains(out, "\nshop\tdata\t") {
		t.Errorf("the copy with data is not listed:\n%s", out)
	}

	code, out, _ = run(t, "config", "view", "--json", "--timeout", "5m")
	var view map[string]any
	if err := json.Unmarshal([]byte(out), &view); code != ExitOK || err != nil {
		t.Fatalf("exit %d: %v", code, err)
	}
	if view["timeout"] != "5m0s" || view["platform"] != "8.3.25" {
		t.Errorf("flag over file, env over default: %v %v", view["timeout"], view["platform"])
	}

	bad := filepath.Join(h, "bad.yaml")
	if err := os.WriteFile(bad, []byte("bases:\n  x:\n    file: C:\\b\n    password: secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(t, "--config", bad, "base", "ls"); code != ExitError {
		t.Errorf("a password in the file: exit %d", code)
	}
}

// TestListsInPipe: the lists of bases and of platforms are tab-separated
// outside a terminal, the mark of the default platform a column of its own.
func TestListsInPipe(t *testing.T) {
	h := emptyHome(t)
	for _, f := range []string{"8.3.25.1/bin/1cv8c.exe", "8.3.27.2/bin/1cv8.exe"} {
		path := filepath.Join(h, "1cv8", filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ProgramFiles", h)
	t.Setenv("ProgramFiles(x86)", h)
	bin := func(v string) string { return filepath.Join(h, "1cv8", v, "bin") }
	want := "8.3.25.1\t\tthin\t" + bin("8.3.25.1") + "\n8.3.27.2\t*\tdesigner\t" + bin("8.3.27.2") + "\n\nV83.COMConnector: "
	if code, out, stderr := run(t, "platform"); code != ExitOK || !strings.HasPrefix(out, want) {
		t.Errorf("platform: exit %d\n%q\nwant\n%q\n%s", code, out, want, stderr)
	}
	var both platforms
	_, out, _ := run(t, "platform", "--json")
	if err := json.Unmarshal([]byte(out), &both); err != nil || len(both.Versions) != 2 || !both.Versions[1].Default ||
		both.COM.ProgID != "V83.COMConnector" || both.COM.Installed == nil {
		t.Errorf("platform --json: %v\n%s", err, out)
	}
	code, out, stderr := run(t, "base", "ls")
	if line, _, _ := strings.Cut(out, "\n"); code != ExitOK || strings.Count(line, "\t") != 3 {
		t.Errorf("base ls: exit %d\n%q\n%s", code, out, stderr)
	}
}
