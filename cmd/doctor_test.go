// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/cluster"
)

// doctor runs a doctor and returns its exit code and its findings by check;
// of several of one check, those that are not in order.
func doctor(t *testing.T, args ...string) (int, map[string]finding) {
	t.Helper()
	code, out, stderr := run(t, append(args, "--json")...)
	var list []finding
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("%v: %v\n%s%s", args, err, out, stderr)
	}
	found := map[string]finding{}
	for _, f := range list {
		if _, there := found[f.Check]; !there || f.Status != statusOK {
			found[f.Check] = f
		}
	}
	return code, found
}

// is fails unless the check came to status and found or its fix says word.
func is(t *testing.T, found map[string]finding, check, status, word string) {
	t.Helper()
	f, ok := found[check]
	if !ok || f.Status != status || !strings.Contains(f.Found+f.Fix, word) {
		t.Errorf("%s = %+v, want %s with %q", check, f, status, word)
	}
}

// asOne makes one the version of the stand's agent.
func asOne(t *testing.T) {
	t.Helper()
	was := Version
	Version = "test"
	t.Cleanup(func() { Version = was })
}

func TestDoctor(t *testing.T) {
	s := newStand(t)
	asOne(t)
	makeBase(t, s.home, "shop-one")
	for _, dir := range []string{"art", "prod"} {
		if err := os.MkdirAll(filepath.Join(s.home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.commit(t, conf("<a>1</a>\n"))
	t.Setenv("ONE_AGENT_DIR", filepath.Join(s.home, "none")) // the agent is on another machine
	_, found := doctor(t, "doctor")
	delete(found, "COM-коннектор") // of the machine the test runs on
	for check, f := range found {
		if f.Status != statusOK {
			t.Errorf("%s = %+v on a stand in order", check, f)
		}
	}
	is(t, found, "агент loc", statusOK, "версия test")
	is(t, found, "ключ агента loc", statusOK, "read,act,prod-act")
	is(t, found, "база shop-prod", statusOK, "агент")
	is(t, found, "проект shop", statusOK, "shop-one")

	key := os.Getenv("LOC_KEY")
	code, out, stderr := run(t, "doctor")
	if strings.Contains(out+stderr, key) || !strings.Contains(out, "в порядке\tgit\t") {
		t.Errorf("doctor = %d\n%s%s", code, out, stderr)
	}

	Version = "other"
	_, found = doctor(t, "doctor")
	is(t, found, "агент loc", statusWarning, "other")
	Version = "test"

	t.Setenv("LOC_KEY", "one_k1_wrong")
	code, found = doctor(t, "doctor")
	is(t, found, "ключ агента loc", statusError, "ключ неверен")
	is(t, found, "база shop-prod", statusWarning, "не проверена")
	if code != ExitError {
		t.Errorf("exit %d with an error found", code)
	}
	if err := os.Unsetenv("LOC_KEY"); err != nil {
		t.Fatal(err)
	}
	_, found = doctor(t, "doctor")
	is(t, found, "ключ агента loc", statusError, "LOC_KEY")
	t.Setenv("LOC_KEY", key)

	s.srv.Close()
	_, found = doctor(t, "doctor")
	is(t, found, "агент loc", statusError, "не отвечает")
}

// TestDoctorSettings: whatever is wrong with the settings, doctor runs and
// tells all of it.
func TestDoctorSettings(t *testing.T) {
	h := emptyHome(t)
	settings(t, h, "home: [\n")
	code, found := doctor(t, "doctor")
	is(t, found, "настройки", statusError, "one.yaml")
	if code != ExitError {
		t.Errorf("exit %d", code)
	}

	file := settings(t, h, `artefacts: x
artifacts: `+filepath.Join(h, "none")+`
prod-dir: \\nas\prod
platform: "1.2"
projects:
  gone: {dir: '`+filepath.Join(h, "gone")+`'}
agents:
  srv1: {url: "https://1c.example.com:3230", key: "env:K"}
bases:
  half: {server: s}
  lost: {agent: nosuch}
  typo: {file: '`+filepath.Join(h, "typo")+`', rol: prod, password: env:NO_SUCH_PW, platform: "1.3"}
  far: {file: '\\nas\bases\far'}
  srv: {server: s, ref: r}
  vendor: {cf: '`+filepath.Join(h, "vendor.cf")+`'}
`)
	t.Setenv("ONE_PROD_DIR", "")
	code, found = doctor(t, "doctor")
	if code != ExitError {
		t.Errorf("exit %d", code)
	}
	for check, want := range map[string][2]string{
		"настройки":           {statusOK, file},
		"ключ artefacts":      {statusError, "artifacts"},
		"ключ bases.typo.rol": {statusError, "role"},
		"artifacts":           {statusError, "нет каталога"},
		"prod-dir":            {statusOK, "не проверялся"},
		"платформа":           {statusError, "1.2"},
		"проект gone":         {statusError, "Configuration.xml"},
		"проект shop":         {statusError, "не репозиторий"},
		"агент srv1":          {statusError, "fingerprint"},
		"база half":           {statusError, "server, и ref"},
		"база lost":           {statusError, "nosuch"},
		"база far":            {statusOK, "не проверялся"},
		"база srv":            {statusWarning, "role"},
		"база vendor":         {statusError, "нет файла"},
		"база shop-one":       {statusError, "нет файловой базы"},
	} {
		is(t, found, check, want[0], want[1])
	}
	_, out, _ := run(t, "doctor")
	for _, want := range []string{"нет файловой базы " + filepath.Join(h, "typo"), "NO_SUCH_PW", "версии 1.3"} {
		if !strings.Contains(out, "база typo\t") || !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// TestDoctorPin: an agent with another certificate is told of, and never
// gets the key; one that keeps silent holds the others up no longer than
// the limit.
func TestDoctorPin(t *testing.T) {
	h := emptyHome(t)
	asOne(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the key went to an agent with a wrong certificate")
		}
		_, _ = w.Write([]byte(`{"version":"test"}`))
	}))
	defer srv.Close()
	silent, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close() //nolint:errcheck // a test's listener
	was := agentLimit
	agentLimit = time.Second
	defer func() { agentLimit = was }()
	t.Setenv("K", "one_k1_x")
	settings(t, h, `agents:
  other: {url: "`+srv.URL+`", fingerprint: "AB:CD", key: "env:K"}
  silent: {url: "https://`+silent.Addr().String()+`", fingerprint: "AB:CD", key: "env:K"}
`)
	start := time.Now()
	_, found := doctor(t, "doctor")
	is(t, found, "агент other", statusError, agent.Fingerprint(srv.Certificate().Raw))
	is(t, found, "агент silent", statusError, "не ответил")
	if took := time.Since(start); took > agentLimit+3*time.Second {
		t.Errorf("doctor took %s", took)
	}
}

// TestDoctorServer: where an agent is set up, doctor checks it too, and what
// both need once.
func TestDoctorServer(t *testing.T) {
	s := newStand(t)
	if _, err := agent.OpenSecrets(s.agentDir).Renew(t.Context(), "", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := agent.Protect(s.agentDir); err != nil {
		t.Fatal(err)
	}
	s.set(t, "shop-prod", nil)
	s.set(t, "shop-test", nil)
	_, found := doctor(t, "doctor")
	for check, status := range map[string]string{
		"agent.yaml": statusOK, "права на каталог агента": statusOK, "пароли агента": statusOK, "сертификат агента": statusOK,
		"порт 127.0.0.1:0": statusWarning, "платформа": statusOK, "база агента shop-prod": statusOK,
		"кластер": statusOK, "ключи агента": statusOK, "база shop-prod": statusOK, "агент loc": statusWarning,
	} {
		is(t, found, check, status, "")
	}

	was := infobases
	defer func() { infobases = was }()
	infobases = func(_ context.Context, o cluster.Options) (map[string]string, error) {
		if o.Agent != "srv:1540" {
			return nil, errors.New("не тот агент сервера")
		}
		return map[string]string{"shop": "Shop"}, nil
	}
	const bad = `listen: 127.0.0.1:0
allow-from: [127.0.0.1, vpn]
bogus: 1
cluster: {agent: "srv:1540"}
bases:
  shop: {ref: shop, data: {password: file:secrets\none.txt}}
  crm: {ref: crm, admin: {password: env:NO_SUCH_PW}}
  plain: {file: 'C:\nowhere\x', data: {password: qwerty}}
`
	if err := os.WriteFile(filepath.Join(s.agentDir, agent.ConfigFile), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.agentDir, agent.UsersFile), []byte("users: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := run(t, "doctor")
	if code != ExitError || strings.Contains(out, "qwerty") {
		t.Errorf("exit %d\n%s", code, out)
	}
	for _, want := range []string{
		"ошибка\tagent.yaml\tстрока 3: неизвестный ключ bogus\n", `allow-from "vpn"`, "bases.plain.data.password: только ссылкой",
		"ошибка\tпароли агента\tbases.shop.data.password:", "внимание\tпароли агента\tbases.crm.admin.password:", "в порядке\tкластер\tsrv:1540",
		"в порядке\tбаза агента shop\t", "ошибка\tбаза агента crm\tв кластере нет базы crm", "ошибка\tбаза агента plain\tнет файловой базы",
		"внимание\tключи агента\t",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}

	code, found = doctor(t, "doctor", "--agent-dir", t.TempDir())
	is(t, found, "agent.yaml", statusError, "one agent init")
	if code != ExitError {
		t.Errorf("exit %d without an agent", code)
	}
}

// TestUnknownKeyStops: a key one does not know stops the commands that work
// by the settings, not those that show or check them.
func TestUnknownKeyStops(t *testing.T) {
	h := emptyHome(t)
	settings(t, h, "artefacts: x\nagents:\n  srv1: {url: https://1c.example.com:3230, key: env:K}\n")
	for line, want := range map[string]int{
		"base ls": ExitUsage, "status": ExitUsage, "platform": ExitUsage,
		"config view": ExitOK, "config view --json": ExitOK, "version": ExitOK, "help ls": ExitOK, "ls -h": ExitOK,
		"doctor": ExitError,
	} {
		code, out, stderr := run(t, strings.Fields(line)...)
		if code != want {
			t.Errorf("one %s: exit %d, want %d\n%s", line, code, want, stderr)
		}
		switch {
		case want == ExitUsage && !strings.Contains(stderr, "неизвестный ключ artefacts (строка 1)"):
			t.Errorf("one %s:\n%s", line, stderr)
		case strings.HasPrefix(line, "config view") &&
			(!strings.Contains(out, "srv1") || !strings.Contains(stderr, "нет fingerprint") || !strings.Contains(stderr, "artefacts")):
			t.Errorf("one %s:\n%s%s", line, out, stderr)
		}
	}
}

// TestConfigPlace: which file is read, and what says so.
func TestConfigPlace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ONE_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	if file, from := configPath(); file != filepath.Join(dir, "one", "config.yaml") || from != "$XDG_CONFIG_HOME" {
		t.Errorf("configPath = %s, %s", file, from)
	}
	t.Setenv("ONE_CONFIG", "x.yaml")
	if file, from := configPath(); file != "x.yaml" || from != "$ONE_CONFIG" {
		t.Errorf("configPath = %s, %s", file, from)
	}
}

// TestCfgLoadUnstated: a server base with no role may be prod: no .cf goes
// into it.
func TestCfgLoadUnstated(t *testing.T) {
	h := emptyHome(t)
	settings(t, h, "bases:\n  srv: {server: 1c.example.com, ref: shop}\n")
	if err := os.WriteFile(filepath.Join(h, "x.cf"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := run(t, "cfg", "load", filepath.Join(h, "x.cf"), "-b", "srv", "-n")
	if code != ExitRefused || !strings.Contains(stderr, "роль не указана") {
		t.Errorf("exit %d\n%s", code, stderr)
	}
}

// TestDebug: --debug tells what one calls, on standard error alone, with -q
// too, and tells no secret; -v does not turn it on.
func TestDebug(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf("<a>1</a>\n"))
	s.set(t, "shop-prod", conf("<a>1</a>\n"))
	makeBase(t, s.home, "local")
	t.Setenv("LOCAL_PW", "S3cr3t")
	f, err := os.OpenFile(filepath.Join(s.home, "one.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("  local: {file: '" + filepath.Join(s.home, "local") + "', role: dev, user: admin, password: env:LOCAL_PW}\n")
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	cf := filepath.Join(s.home, "out.cf")
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"status --debug", []string{"настройки  файл=", "откуда=$ONE_CONFIG", "база shop-one", "git status --porcelain", "заняло="}},
		{"cfg dump -o " + cf + " -b shop-prod --debug -q", []string{"запрос к агенту  метод=POST", "/v1/ops", "код=202"}},
		{"cfg dump -o " + cf + " -b local --debug", []string{"1cv8  шаг=dump-cf", "/P ***"}},
	} {
		code, out, stderr := run(t, strings.Fields(tc.line)...)
		if code != ExitOK || strings.Contains(out, "debug ") {
			t.Errorf("one %s: exit %d\n%s%s", tc.line, code, out, stderr)
		}
		for _, want := range tc.want {
			if !strings.Contains(stderr, want) {
				t.Errorf("one %s: no %q in\n%s", tc.line, want, stderr)
			}
		}
		if strings.Contains(stderr, "S3cr3t") || strings.Contains(stderr, os.Getenv("LOC_KEY")) {
			t.Errorf("one %s tells a secret:\n%s", tc.line, stderr)
		}
		plain := strings.Fields(strings.ReplaceAll(tc.line, "--debug", "-v"))
		if _, _, stderr := run(t, plain...); strings.Contains(stderr, "debug ") {
			t.Errorf("-v without --debug:\n%s", stderr)
		}
	}
	for v, want := range map[string]bool{"1": true, "0": false} {
		t.Setenv("ONE_DEBUG", v)
		if _, _, stderr := run(t, "status"); strings.Contains(stderr, "debug ") != want {
			t.Errorf("ONE_DEBUG=%s:\n%s", v, stderr)
		}
	}
}

// TestVerboseAndPreviewAgent: through an agent -v brings the whole log of
// the Designer, and -n the command line of the server, leaving nothing.
func TestVerboseAndPreviewAgent(t *testing.T) {
	s := newStand(t)
	s.commit(t, conf("<a>1</a>\n"))
	s.set(t, "shop-prod", conf("<a>1</a>\n"))
	s.set(t, "shop-test", conf("<a>1</a>\n"))
	cf := filepath.Join(s.home, "out.cf")
	const noise = "Новый объект: Справочник.Шум"
	for _, v := range []bool{false, true} {
		args := []string{"cfg", "dump", "-o", cf, "-b", "shop-prod"}
		if v {
			args = append(args, "-v")
		}
		if code, _, stderr := run(t, args...); code != ExitOK || strings.Contains(stderr, noise) != v {
			t.Errorf("%q: exit %d\n%s", args, code, stderr)
		}
	}
	if err := os.Remove(cf); err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]string{
		"cfg dump -o " + cf + " -b shop-prod":        "/DumpCfg",
		"cfg dump -o " + cf + " -b shop-prod --db":   "/DumpDBCfg",
		"base dump -b shop-test":                     "/DumpIB",
		"diff shop-prod shop-test":                   "/DumpCfg",
		"diff --pending shop-prod":                   "/CompareCfg",
		"diff --pending shop-prod --full":            "/CompareCfg",
		"cfg rollback -b shop-test":                  "/RollbackCfg",
		"diff shop":                                  "/DumpDBCfg",
		"pull shop":                                  "/DumpDBCfg",
		"push shop-test":                             "/LoadCfg",
		"push shop-prod":                             "/DumpDBCfg",
		"cfg rollback -b shop-prod":                  "/RollbackCfg",
		"run -b shop-test --command x":               "ENTERPRISE",
		"cfg load " + s.release(t) + " -b shop-test": "/LoadCfg",
	} {
		code, _, stderr := run(t, append(strings.Fields(line), "--dry-run", "--debug")...)
		if code != ExitOK || !strings.Contains(stderr, want) || !strings.Contains(stderr, s.agentDir) {
			t.Errorf("one %s -n --debug: exit %d, no %s of the server in\n%s", line, code, want, stderr)
		}
		// Without --debug there is nothing one would look for as running.
		code, _, stderr = run(t, append(strings.Fields(line), "--dry-run")...)
		if code != ExitOK || strings.Contains(stderr, "1cv8") || strings.Contains(stderr, "op_") || strings.Count(stderr, "\n") < 2 ||
			!strings.HasSuffix(stderr, "\n==> план: ничего не изменено\n") {
			t.Errorf("one %s -n: exit %d\n%s", line, code, stderr)
		}
		for l := range strings.Lines(stderr) {
			if !strings.HasPrefix(l, "==> план: ") {
				t.Errorf("one %s -n: a line that does not say it is a plan: %s", line, l)
			}
		}
	}
	if left := s.left(t); len(left) > 0 {
		t.Errorf("left on the agent: %q", left)
	}
	if _, err := os.Stat(cf); err == nil {
		t.Error("a preview wrote the file")
	}
}

// release is the .cf commit has made.
func (s *stand) release(t *testing.T) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(s.home, "art", "*.cf"))
	if err != nil || len(found) == 0 {
		t.Fatal("no release", err)
	}
	return found[0]
}
