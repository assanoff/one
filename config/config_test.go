// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package config

import (
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// home makes a home with conf\<projects>, each with Configuration.xml.
func home(t *testing.T, projects ...string) *Config {
	t.Helper()
	h := t.TempDir()
	for _, p := range projects {
		dir := filepath.Join(h, "conf", p)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Configuration.xml"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := &Config{Home: h}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResolveConventions(t *testing.T) {
	c := home(t, "shop")
	env := "ONE_IB_PATH=D:\\bases\\shop-one\nONE_USER=admin\nONE_PASSWORD=\"x\"\nONE_CHECK_MODES=Server\n"
	if err := os.WriteFile(filepath.Join(c.Conf, "shop", ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}

	dev, err := c.Resolve("", filepath.Join(c.Conf, "shop", "Catalogs"), KindDev)
	if err != nil {
		t.Fatal(err)
	}
	if dev.Name != "shop-one" || dev.File != `D:\bases\shop-one` || dev.User != "admin" || dev.Role != RoleDev {
		t.Errorf("dev = %+v", dev)
	}
	if pw, _ := dev.Password.Value(); pw != "x" || dev.Password.String() != ".env проекта" {
		t.Errorf("password %q from %s", pw, dev.Password)
	}
	if len(dev.CheckModes) != 1 || dev.CheckModes[0] != "Server" {
		t.Errorf("check modes %q", dev.CheckModes)
	}

	data, err := c.Resolve("shop", ".", KindDev)
	if err != nil {
		t.Fatal(err)
	}
	if data.File != filepath.Join(c.Home, "shop") || data.Role != RoleData || data.User != "" {
		t.Errorf("data = %+v", data)
	}

	if _, err := c.Resolve("shop-prod", ".", KindProd); !errors.Is(err, ErrNotFound) {
		t.Errorf("an undescribed prod base: %v", err)
	}
	if _, err := c.Resolve("", t.TempDir(), KindDev); !errors.Is(err, ErrNotFound) {
		t.Errorf("outside a project: %v", err)
	}
}

func TestResolveForms(t *testing.T) {
	c := home(t)
	c.Bases = map[string]*BaseSpec{
		"shop-prod": {Server: "1c.example.com", Ref: "shop", Role: RoleProd, Password: "env:SHOP_PW"},
	}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	b, err := c.Resolve("shop-prod", ".", KindProd)
	if err != nil {
		t.Fatal(err)
	}
	if b.Connection() != `Srvr="1c.example.com";Ref="shop";` || b.Writable(false) == nil {
		t.Errorf("prod = %s, writable", b.Connection())
	}
	t.Setenv("SHOP_PW", "secret")
	if pw, err := b.Password.Value(); err != nil || pw != "secret" {
		t.Errorf("env password %q, %v", pw, err)
	}

	// base@folder: a copy of shop-prod's files with its account.
	copyDir := filepath.Join(t.TempDir(), "shop-copy")
	if err := os.MkdirAll(copyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copyDir, "1Cv8.1CD"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err = c.Resolve("shop-prod@"+copyDir, ".", KindData)
	if err != nil || b.File != copyDir || b.Server != "" || b.Role != "" || b.Name != "shop-copy" {
		t.Errorf("base@folder = %+v, %v", b, err)
	}
	if pw, err := b.Password.Value(); err != nil || pw != "secret" {
		t.Errorf("base@folder password %q, %v", pw, err)
	}
	if _, err := c.Resolve("nosuch-prod@"+copyDir, ".", KindData); err == nil {
		t.Error("base@folder of an unknown base: no error")
	}
	if _, err := c.Resolve("shop-prod@"+t.TempDir(), ".", KindData); err == nil {
		t.Error("base@folder of a folder with no base: no error")
	}

	b, err = c.Resolve(`File="C:\b\x";Usr=admin;`, ".", KindDev)
	if err != nil || b.File != `C:\b\x` || b.User != "admin" || b.Name != "x" {
		t.Errorf("connection string = %+v, %v", b, err)
	}
	b, err = c.Resolve("prod.cf", ".", KindDev)
	if err != nil || b.CF == "" || b.Writable(true) == nil {
		t.Errorf(".cf = %+v, %v", b, err)
	}
}

func TestBaseSpecCheck(t *testing.T) {
	for name, s := range map[string]*BaseSpec{
		"a password":   {File: `C:\b`, Password: "secret"},
		"file+server":  {File: `C:\b`, Server: "s", Ref: "r"},
		"server alone": {Server: "s"},
		"nothing":      {},
		"a role":       {File: `C:\b`, Role: "pord"},
	} {
		c := &Config{Home: t.TempDir(), Bases: map[string]*BaseSpec{"x": s}}
		if err := c.Fill(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAgents(t *testing.T) {
	ok := &AgentSpec{URL: "https://192.0.2.10:3230", Fingerprint: "AA:BB", Key: "env:K"}
	for _, tc := range []struct {
		name  string
		cfg   Config
		error string
	}{
		{"fine", Config{
			Agents: map[string]*AgentSpec{"srv1": ok},
			Bases:  map[string]*BaseSpec{"shop-prod": {Agent: "srv1", Ref: "shop", Role: RoleProd}},
		}, ""},
		{"agent and file", Config{
			Agents: map[string]*AgentSpec{"srv1": ok},
			Bases:  map[string]*BaseSpec{"x": {Agent: "srv1", File: `C:\x`}},
		}, "agent и file"},
		{"http", Config{Agents: map[string]*AgentSpec{"srv1": {URL: "http://a", Fingerprint: "A", Key: "env:K"}}}, "https"},
		{"plain key", Config{Agents: map[string]*AgentSpec{"srv1": {URL: "https://a", Fingerprint: "A", Key: "one_k1_x"}}}, "ссылка"},
		{"no fingerprint", Config{Agents: map[string]*AgentSpec{"srv1": {URL: "https://a", Key: "env:K"}}}, "fingerprint"},
	} {
		err := tc.cfg.Fill()
		switch {
		case tc.error == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.error != "" && (err == nil || !strings.Contains(err.Error(), tc.error)):
			t.Errorf("%s: %v, want an error about %s", tc.name, err, tc.error)
		}
	}
	c := Config{
		Agents: map[string]*AgentSpec{"srv1": ok},
		Bases:  map[string]*BaseSpec{"shop-prod": {Agent: "srv1", Ref: "shop", Role: RoleProd}},
	}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	b, err := c.Resolve("shop-prod", t.TempDir(), KindData)
	if err != nil {
		t.Fatal(err)
	}
	if b.Agent == nil || b.Agent.URL != ok.URL || b.Agent.Key.String() != "env:K" {
		t.Errorf("Resolve = %+v", b.Agent)
	}
	// A base whose agent is not described loads (trust must run to describe
	// it), and fails when used.
	c = Config{Bases: map[string]*BaseSpec{"x": {Agent: "srv2"}}}
	if err := c.Fill(); err != nil {
		t.Errorf("a base of an agent not trusted yet: %v", err)
	}
	if _, err := c.Resolve("x", t.TempDir(), KindData); err == nil || !strings.Contains(err.Error(), "не описан") {
		t.Errorf("Resolve of a base whose agent is not described = %v", err)
	}
	if err := b.Writable(true); !errors.Is(err, ErrRefused) {
		t.Errorf("Writable of a base through an agent = %v", err)
	}
}

// TestFileSecret: a password file as Notepad and PowerShell write it.
func TestFileSecret(t *testing.T) {
	dir := t.TempDir()
	utf16le := func(s string) []byte {
		b := []byte{0xFF, 0xFE}
		for _, u := range utf16.Encode([]rune(s)) {
			b = binary.LittleEndian.AppendUint16(b, u)
		}
		return b
	}
	for name, tc := range map[string]struct {
		data []byte
		want string // "" for an error
		err  string
	}{
		"plain":         {[]byte("Пароль1"), "Пароль1", ""},
		"crlf":          {[]byte("Пароль1\r\n"), "Пароль1", ""},
		"bom":           {[]byte("\xEF\xBB\xBFПароль1\r\n"), "Пароль1", ""},
		"spaces":        {[]byte("Пароль1  \t\r\n\r\n"), "Пароль1", ""},
		"inner space":   {[]byte("Па роль\n"), "Па роль", ""},
		"utf-16":        {utf16le("Пароль1\r\n"), "Пароль1", ""},
		"empty":         {nil, "", "пуст"},
		"bom only":      {[]byte("\xEF\xBB\xBF\r\n"), "", "пуст"},
		"ansi":          {[]byte{0xCF, 0xE0, 0xF0, 0xEE, 0xEB, 0xFC}, "", "не в UTF-8"}, // the word Пароль in cp1251
		"utf-16 broken": {append(utf16le("П"), 0x41), "", "обрезан"},
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".txt")
		if err := os.WriteFile(path, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := SecretRef("file:" + path).Value()
		switch {
		case tc.err == "" && (err != nil || got != tc.want):
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: %q, %v; want an error with %q", name, got, err, tc.err)
		}
	}
}

// TestCheckRef: what is not a reference here is refused, the value unsaid;
// secret: is explained, it is there on the server only.
func TestCheckRef(t *testing.T) {
	for ref, want := range map[string]string{
		"env:SHOP_PW": "", `file:C:\keys\ro.txt`: "",
		"secret:shop.ro": "только в agent.yaml на сервере", "s3cret": "нужна ссылка env:ИМЯ", "": "нужна ссылка env:ИМЯ",
	} {
		err := CheckRef(ref)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("CheckRef(%q) = %v, want %q", ref, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret") {
			t.Errorf("the value is told: %v", err)
		}
	}
	for what, err := range map[string]error{
		"base":  (&BaseSpec{File: "x", Password: "secret:shop.ro"}).Check(),
		"agent": (&AgentSpec{URL: "https://1c.example.com:3230", Fingerprint: "AB", Key: "secret:key"}).Check(),
	} {
		if err == nil || !strings.Contains(err.Error(), "только в agent.yaml на сервере") {
			t.Errorf("%s with secret: = %v", what, err)
		}
	}
}

// userHome makes dir the home folder of the user, "" none at all.
func userHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
}

// TestDefaultFolders: the folders nobody set are in ~/one, a set home takes
// conf and artifacts along, and what is set stays. Nothing is made.
func TestDefaultFolders(t *testing.T) {
	user := t.TempDir()
	userHome(t, user)
	one := filepath.Join(user, "one")
	for _, tc := range []struct {
		name            string
		set             Config
		home, conf, art string
		byDefault       string
	}{
		{"nothing", Config{}, one, filepath.Join(one, "conf"), filepath.Join(one, "artifacts"), "home conf artifacts"},
		{"home", Config{Home: "b"}, "b", filepath.Join("b", "conf"), filepath.Join("b", "artifacts"), "conf artifacts"},
		{"conf", Config{Conf: "p"}, one, "p", filepath.Join(one, "artifacts"), "home artifacts"},
		{"all", Config{Home: "b", Conf: "p", Artifacts: "a"}, "b", "p", "a", ""},
	} {
		c := tc.set
		if err := c.Fill(); err != nil {
			t.Fatal(err)
		}
		if c.Home != tc.home || c.Conf != tc.conf || c.Artifacts != tc.art || c.ProdDir != "" {
			t.Errorf("%s: %s, %s, %s, prod-dir %q", tc.name, c.Home, c.Conf, c.Artifacts, c.ProdDir)
		}
		var byDefault []string
		for _, key := range []string{"home", "conf", "artifacts", "prod-dir"} {
			if c.IsDefault(key) {
				byDefault = append(byDefault, key)
			}
		}
		if got := strings.Join(byDefault, " "); got != tc.byDefault {
			t.Errorf("%s: by default %q, want %q", tc.name, got, tc.byDefault)
		}
	}
	if _, err := os.Stat(one); err == nil {
		t.Errorf("%s is made", one)
	}
}

// TestUnsetFolders: who has no home folder has no default folders, and
// prod-dir has none at all: one a command needs says how to set it.
func TestUnsetFolders(t *testing.T) {
	userHome(t, "")
	c := &Config{File: `C:\cfg\config.yaml`}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	if c.Home != "" || c.Conf != "" || c.Artifacts != "" || c.ProdDir != "" {
		t.Errorf("defaults: %+v", c)
	}
	for _, tc := range []struct {
		key  string
		ways []string
		want string
	}{
		{"prod-dir", nil, `не задан prod-dir (каталог .cf рабочих баз): задайте --prod-dir, ONE_PROD_DIR или prod-dir в C:\cfg\config.yaml`},
		{"artifacts", []string{"каталог аргументом"}, "задайте каталог аргументом, ONE_ARTIFACTS или artifacts в"},
		{"home", nil, "задайте ONE_HOME или home в"},
	} {
		_, err := c.Need(tc.key, tc.ways...)
		if !errors.Is(err, ErrUnset) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Need(%s) = %v, want %q", tc.key, err, tc.want)
		}
	}
	if _, err := c.Resolve("shop-one", t.TempDir(), KindDev); !errors.Is(err, ErrUnset) ||
		!strings.Contains(err.Error(), "ONE_IB_PATH в .env проекта") {
		t.Errorf("a base by the conventions with no home: %v", err)
	}
	abs := filepath.Join(t.TempDir(), "shop.cf")
	if got, err := c.ProdCF(abs); err != nil || got != abs {
		t.Errorf("ProdCF(a path) = %q, %v", got, err)
	}
	if _, err := c.ProdCF("shop.cf"); !errors.Is(err, ErrUnset) {
		t.Errorf("ProdCF(a name) with no prod-dir: %v", err)
	}
	c.ProdDir = `C:\prod`
	if got, err := c.ProdCF("shop.cf"); err != nil || got != `C:\prod\shop.cf` {
		t.Errorf("ProdCF(a name) = %q, %v", got, err)
	}
}

// TestOneBase: a project has one base, X-one, and the commands on data take
// it unless there is a copy with data X; what the configuration names is
// taken, there or not.
func TestOneBase(t *testing.T) {
	for _, tc := range []struct {
		name          string
		bases         []string // in home
		project       *ProjectSpec
		described     string // in bases
		base, instead string
	}{
		{"nothing", nil, nil, "", "shop-one", "shop"},
		{"its own", []string{"shop-one"}, nil, "", "shop-one", "shop"},
		{"both", []string{"shop-one", "shop"}, nil, "", "shop", ""},
		{"a described copy that is not there", []string{"shop-one"}, nil, "shop", "shop", ""},
		{"a named copy that is not there", []string{"shop-one"}, &ProjectSpec{Data: "shop-live"}, "", "shop-live", ""},
		{"X itself named, not there", []string{"shop-one"}, &ProjectSpec{Data: "shop"}, "", "shop", ""},
		{"its own under another name", []string{"shop-dev"}, &ProjectSpec{Dev: "shop-dev"}, "", "shop-dev", "shop"},
		{"the old name is not taken", []string{"shop-dev"}, nil, "", "shop-one", "shop"},
	} {
		c := home(t, "shop")
		for _, b := range tc.bases {
			makeBase(t, c.Home, b)
		}
		if tc.project != nil {
			c.Projects = map[string]*ProjectSpec{"shop": tc.project}
		}
		if tc.described != "" {
			c.Bases = map[string]*BaseSpec{tc.described: {File: filepath.Join(c.Home, tc.described)}}
		}
		dir := filepath.Join(c.Conf, "shop")
		b, err := c.Resolve("", dir, KindData)
		if err != nil || b.Name != tc.base || b.Instead != tc.instead {
			t.Errorf("%s: %+v, %v; want %s instead of %q", tc.name, b, err, tc.base, tc.instead)
		}
		if b, err := c.Resolve("shop", dir, KindData); err != nil || b.Instead != "" ||
			(tc.project == nil || tc.project.Data != "shop-live") && b.Name != "shop" {
			t.Errorf("%s: -b shop = %+v, %v", tc.name, b, err)
		}
	}

	// A name the configuration gives a base keeps its place in the project.
	c := home(t, "shop")
	c.Projects = map[string]*ProjectSpec{"shop": {Dev: "shop-dev"}}
	if b, err := c.Resolve("shop-dev", ".", KindData); err != nil || b.Role != RoleDev || b.Project != "shop" {
		t.Errorf("-b shop-dev, the project's own base = %+v, %v", b, err)
	}
}

// elsewhere makes a project name out of conf, with this .env.
func elsewhere(t *testing.T, name, env string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, text := range map[string]string{"Configuration.xml": "", ".env": env} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestNotOwn: the bases of a name are of the project conf or the
// configuration has under it. A project out of there takes them only when
// there is no such one, or a person said so.
func TestNotOwn(t *testing.T) {
	c := home(t, "shop")
	theirs := filepath.Join(c.Conf, "shop")
	for _, b := range []string{"shop-one", "shop"} {
		makeBase(t, c.Home, b)
	}
	there := t.TempDir()
	for _, tc := range []struct {
		name, project, env string
		projects           map[string]*ProjectSpec
		bases              map[string]*BaseSpec
		owner              string
	}{
		{name: "one of conf", project: "shop", owner: theirs},
		{name: "in another case", project: "SHOP", owner: filepath.Join(c.Conf, "SHOP")},
		{name: "none in conf, a clone of CI", project: "crm"},
		{name: "a base in .env", project: "shop", env: `ONE_IB_PATH=D:\bases\build`},
		{name: "that very base in .env", project: "shop", env: "ONE_IB_PATH=" + filepath.Join(c.Home, "shop-one")},
		{name: "a server base in .env", project: "shop", env: "ONE_IB_SERVER=srv\nONE_IB_NAME=build"},
		{name: "only a user in .env", project: "shop", env: "ONE_USER=admin", owner: theirs},
		{
			name: "one the configuration puts elsewhere", project: "crm",
			projects: map[string]*ProjectSpec{"crm": {Dir: there}}, owner: there,
		},
		{
			name: "the same, the folder is not there", project: "crm",
			projects: map[string]*ProjectSpec{"crm": {Dir: filepath.Join(there, "no")}},
		},
		{
			name: "described bases", project: "shop",
			bases: map[string]*BaseSpec{"shop-one": {File: `D:\bases\a`}, "shop": {File: `D:\bases\b`}},
		},
	} {
		c.Projects, c.Bases = tc.projects, tc.bases
		dir := elsewhere(t, tc.project, tc.env)
		for _, kind := range []Kind{KindDev, KindData} {
			b, err := c.Resolve("", dir, kind)
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
				continue
			}
			if (b.NotOwn != nil) != (tc.owner != "") || tc.owner != "" && (!errors.Is(b.NotOwn, ErrRefused) ||
				!strings.Contains(b.NotOwn.Error(), tc.owner)) {
				t.Errorf("%s: kind %d: %v, want the owner %q", tc.name, kind, b.NotOwn, tc.owner)
			}
		}
	}

	// The setting that says where the project is makes the bases its own, and
	// takes them from the one in conf.
	c.Bases = nil
	dir := elsewhere(t, "shop", "")
	c.Projects = map[string]*ProjectSpec{"shop": {Dir: dir}}
	for d, own := range map[string]bool{dir: true, theirs: false} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if b, err := c.Resolve("", d, KindDev); err != nil || (b.NotOwn == nil) != own {
			t.Errorf("projects.shop.dir, from %s: %+v, %v", d, b, err)
		}
	}
	// Another name gives it bases of that name.
	c.Projects = map[string]*ProjectSpec{"shop-ci": {Dir: dir}}
	if b, err := c.Resolve("", dir, KindDev); err != nil || b.NotOwn != nil || b.Name != "shop-ci-one" {
		t.Errorf("projects.shop-ci.dir: %+v, %v", b, err)
	}
	// The folder in conf may be a link to the project.
	link := filepath.Join(c.Conf, "linked")
	if err := os.Symlink(elsewhere(t, "linked", ""), link); err != nil {
		t.Logf("no links here: %v", err)
		return
	}
	to, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := c.Resolve("", to, KindDev); err != nil || b.NotOwn != nil {
		t.Errorf("a link in conf: %+v, %v", b, err)
	}
}

// TestEnvBase: with the base .env names out of its place in Home the base X
// there is not the project's copy with data. A path to that very place is
// no other base, however it is written.
func TestEnvBase(t *testing.T) {
	c := home(t, "shop")
	for _, b := range []string{"shop-one", "shop"} {
		makeBase(t, c.Home, b)
	}
	own, copied := filepath.Join(c.Home, "shop-one"), filepath.Join(c.Home, "shop")
	build := filepath.Join(t.TempDir(), "build")
	named := map[string]*ProjectSpec{"shop": {Data: "shop"}}
	for _, tc := range []struct {
		name, env string
		projects  map[string]*ProjectSpec
		bases     map[string]*BaseSpec
		file      string
		skipped   string
	}{
		{name: "no .env", file: copied},
		{name: "a user", env: "ONE_USER=admin", file: copied},
		{name: "its place", env: "ONE_IB_PATH=" + own, file: copied},
		{name: "in another case, with a slash", env: "ONE_IB_PATH=" + strings.ToUpper(filepath.ToSlash(own)) + "/", file: copied},
		{name: "through a folder and back", env: "ONE_IB_PATH=" + own + `\..\shop-one`, file: copied},
		{name: "elsewhere", env: "ONE_IB_PATH=" + build, file: build, skipped: copied},
		{name: "a server base", env: "ONE_IB_SERVER=srv\nONE_IB_NAME=build", skipped: copied},
		{name: "elsewhere, the copy named in projects", env: "ONE_IB_PATH=" + build, projects: named, file: copied},
		{
			name: "elsewhere, the copy described in bases", env: "ONE_IB_PATH=" + build,
			bases: map[string]*BaseSpec{"shop": {File: copied}}, file: copied,
		},
		{
			name: "X-one described, .env says nothing of it", env: "ONE_IB_PATH=" + build,
			bases: map[string]*BaseSpec{"shop-one": {File: own}}, file: copied,
		},
	} {
		if err := os.WriteFile(filepath.Join(c.Conf, "shop", ".env"), []byte(tc.env+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		c.Projects, c.Bases = tc.projects, tc.bases
		b, err := c.Resolve("", filepath.Join(c.Conf, "shop"), KindData)
		if err != nil || b.File != tc.file || b.Skipped != tc.skipped || (tc.skipped != "") != (b.Role == RoleDev) {
			t.Errorf("%s: %+v, %v; want %q", tc.name, b, err, tc.file)
		}
		if b, err := c.Resolve("shop", ".", KindData); err != nil || b.File != copied {
			t.Errorf("%s: -b shop = %+v, %v", tc.name, b, err)
		}
	}
}

// TestPlace: a base named by its folder, by base@folder or by a connection
// string is the one the settings describe there: its role goes with it.
func TestPlace(t *testing.T) {
	c := home(t, "shop")
	makeBase(t, c.Home, "live")
	makeBase(t, c.Home, "shop-one")
	makeBase(t, c.Home, "other")
	live := filepath.Join(c.Home, "live")
	c.Bases = map[string]*BaseSpec{
		"shop-prod": {File: live, Role: RoleProd, User: "admin", Password: "env:SHOP_PW"},
		"a-live":    {File: live, Role: RoleData}, // the same base twice: prod is stronger
		"crm-prod":  {Server: "1c.example.com", Ref: "crm", Role: RoleProd, Agent: "srv1"},
		"crm-test":  {Server: "1c.example.com", Ref: "crm_test", Role: RoleTest},
		"far":       {Agent: "srv1", Role: RoleProd},
	}
	t.Chdir(c.Home)
	for _, tc := range []struct {
		name, base, user string
		role             Role
	}{
		{live, "shop-prod", "admin", RoleProd},
		{strings.ToUpper(live) + `\`, "shop-prod", "admin", RoleProd},
		{`.\live`, "shop-prod", "admin", RoleProd},
		{"crm-test@live", "shop-prod", "admin", RoleProd},
		{`File="` + live + `";`, "shop-prod", "admin", RoleProd},
		{"file=" + strings.ToUpper(live), "shop-prod", "admin", RoleProd},
		{"File=" + live + ";Usr=guest;", "shop-prod", "guest", RoleProd},
		{`Srvr="1c.example.com";Ref="crm";`, "crm-prod", "", RoleProd},
		{"Srvr=1C.EXAMPLE.COM:1541;Ref=CRM", "crm-prod", "", RoleProd},
		{"Srvr=1c.example.com;Ref=crm_test", "crm-test", "", RoleTest},
		{"Srvr=1c.example.com;Ref=other", "other", "", ""},
		{"Srvr=1c.example.com:2541;Ref=crm", "crm", "", ""}, // another cluster
		{filepath.Join(c.Home, "shop-one"), "shop-one", "", RoleDev},
		{"File=" + filepath.Join(c.Home, "shop-one"), "shop-one", "", RoleDev},
	} {
		b, err := c.Resolve(tc.name, ".", KindData)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if b.Name != tc.base || b.Role != tc.role || b.User != tc.user || b.Agent != nil || b.Stated != (c.Bases[tc.base] != nil) {
			t.Errorf("%s = %+v, want %s, role %q, user %q", tc.name, b, tc.base, tc.role, tc.user)
		}
		if ref := b.Password.String(); (ref == "env:SHOP_PW") != (tc.user == "admin") {
			t.Errorf("%s: password %s of the user %s", tc.name, ref, b.User)
		}
	}
	if b, err := c.Resolve(t.TempDir(), ".", KindData); !errors.Is(err, ErrNotFound) {
		t.Errorf("a folder with no base = %+v, %v", b, err)
	}
}

func TestSamePath(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	at := func(parts ...string) string { return filepath.Join(append([]string{dir}, parts...)...) }
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{at("a"), at("a") + `\`, true},
		{at("a"), at("b"), false},
		{at("a"), at("no"), false},
		{at("a", "no"), at("A", "NO"), true}, // not there yet
		{at("a", "no"), at("b", "no"), false},
		{at("a", "no"), at("a", "other"), false},
		{`\\nosuchserver.invalid\x`, at("a"), false},
		{`\\nosuchserver.invalid\x\a`, `\\NoSuchServer.invalid\X\a`, true},
		{`\\?\` + at("a"), at("a"), true},
		{`\\?\` + at("a"), at("b"), false},
		{`\\?\` + at("no"), at("a"), false},
	} {
		start := time.Now()
		if got := samePath(tc.a, tc.b); got != tc.want {
			t.Errorf("samePath(%s, %s) = %v", tc.a, tc.b, got)
		}
		if took := time.Since(start); took > 2*shareWait {
			t.Errorf("samePath(%s, %s) has waited %s for a server that is away", tc.a, tc.b, took)
		}
	}
	// This machine by its network name, if it lets in.
	if shared := `\\localhost\` + strings.Replace(at("a"), ":", "$", 1); exists(shared) && !samePath(shared, at("a")) {
		t.Errorf("%s is not its folder", shared)
	}
	link := at("link")
	if err := os.Symlink(at("a"), link); err != nil { // Windows wants a right for it, not for a junction
		if err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, at("a")).Run(); err != nil {
			t.Fatal(err)
		}
	}
	if !samePath(link, at("a")) || !samePath(filepath.Join(link, "no"), at("a", "no")) || samePath(link, at("b")) {
		t.Error("a link is not its folder")
	}
}

// TestDescribedElsewhere: a base the project takes by its .env, or by its name, has the
// role the settings give it under another: prod is not dev by that.
func TestDescribedElsewhere(t *testing.T) {
	c := home(t, "shop", "crm", "erp")
	makeBase(t, c.Home, "live")
	makeBase(t, c.Home, "erp")
	live := filepath.Join(c.Home, "live")
	c.Bases = map[string]*BaseSpec{
		"shop-prod": {File: live, Role: RoleProd},
		"crm-prod":  {Server: "1c.example.com", Ref: "crm", Role: RoleProd},
		"erp-prod":  {File: filepath.Join(c.Home, "erp"), Role: RoleProd},
		"plain":     {File: filepath.Join(c.Home, "plain")},
	}
	env := func(project, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(c.Conf, project, ".env"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		project, env string
		kind         Kind
		role         Role
	}{
		{"shop", "ONE_IB_PATH=" + strings.ToUpper(live), KindDev, RoleProd},
		{"shop", "ONE_IB_PATH=" + filepath.Join(c.Home, "plain"), KindDev, RoleDev}, // no role there
		{"shop", "ONE_IB_PATH=" + filepath.Join(c.Home, "other"), KindDev, RoleDev},
		{"crm", "ONE_IB_SERVER=1C.example.com:1541\nONE_IB_NAME=CRM", KindDev, RoleProd},
		{"crm", "ONE_IB_SERVER=1c.example.com\nONE_IB_NAME=crm_dev", KindDev, RoleDev},
		{"erp", "", KindData, RoleProd}, // by the conventions it is a copy with data
		{"erp", "", KindDev, RoleDev},
	} {
		env(tc.project, tc.env)
		byDir, errDir := c.Resolve("", filepath.Join(c.Conf, tc.project), tc.kind)
		p := c.Project(tc.project)
		byName, errName := c.Resolve(p.BaseName(tc.kind), ".", tc.kind)
		for _, b := range []*Base{byDir, byName} {
			if err := errors.Join(errDir, errName); err != nil || b.Name != p.BaseName(tc.kind) || b.Role != tc.role ||
				(b.Writable(false) == nil) != (tc.role != RoleProd) {
				t.Errorf("%s, %q = %+v, %v, want the role %s", tc.project, tc.env, b, err, tc.role)
			}
		}
	}
}

// TestOldDev: with X-one missing and X-dev there the error gives both ways
// out; when the configuration or .env say where the base is, it does not.
func TestOldDev(t *testing.T) {
	hint := func(c *Config) string {
		t.Helper()
		b, err := c.Resolve("", filepath.Join(c.Conf, "shop"), KindDev)
		if err != nil {
			return err.Error()
		}
		err = c.NoBase(b)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("NoBase = %v", err)
		}
		return err.Error()
	}
	c := home(t, "shop")
	c.File = `C:\cfg\config.yaml`
	if s := hint(c); strings.Contains(s, "shop-dev") || !strings.Contains(s, "создать: one base create shop-one; какие есть: one ls") {
		t.Errorf("no old base: %s", s)
	}
	makeBase(t, c.Home, "shop-dev")
	if s := hint(c); !strings.Contains(s, filepath.Join(c.Home, "shop-dev")) ||
		!strings.Contains(s, "переименуйте каталог в shop-one или назовите ее в "+c.File+": projects.shop.dev: shop-dev") {
		t.Errorf("the old folder: %s", s)
	}
	c.Projects = map[string]*ProjectSpec{"shop": {Dev: "shop-build"}}
	if s := hint(c); strings.Contains(s, "shop-dev") {
		t.Errorf("a base the configuration names: %s", s)
	}
	c.Projects = nil
	env := filepath.Join(c.Conf, "shop", ".env")
	if err := os.WriteFile(env, []byte("ONE_IB_PATH=D:\\bases\\x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := hint(c); strings.Contains(s, "shop-dev") {
		t.Errorf("a base .env names: %s", s)
	}

	c = home(t, "shop")
	c.Bases = map[string]*BaseSpec{"shop-dev": {File: `D:\bases\shop`}}
	if s := hint(c); !strings.Contains(s, "переименуйте bases.shop-dev в bases.shop-one или назовите") {
		t.Errorf("the old name described: %s", s)
	}
	c.Home = ""
	if s := hint(c); !strings.Contains(s, "не задан home") || !strings.Contains(s, "projects.shop.dev: shop-dev") {
		t.Errorf("the old name described, no home: %s", s)
	}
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

// TestShortPath: a path is from the project inside it, from ~ inside the home
// folder; a neighbour with a like name is neither.
func TestShortPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	root := filepath.Join(home, "one", "conf", "shop")
	other := filepath.Join(filepath.Dir(home), "other")
	for _, tc := range []struct{ root, path, want string }{
		{root, filepath.Join(root, ".one", "logs", "x.log"), filepath.Join(".one", "logs", "x.log")},
		{root, root, filepath.Join("~", "one", "conf", "shop")},
		{root, root + "2", filepath.Join("~", "one", "conf", "shop2")},
		{"", filepath.Join(root, "x"), filepath.Join("~", "one", "conf", "shop", "x")},
		{root, home, home},
		{root, other, other},
	} {
		if got := ShortPath(tc.root, tc.path); got != tc.want {
			t.Errorf("ShortPath(%q, %q) = %q, want %q", tc.root, tc.path, got, tc.want)
		}
	}
}
