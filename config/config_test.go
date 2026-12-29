// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package config

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		"a role":       {File: `C:\b`, Role: "test"},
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
	if s := hint(c); strings.Contains(s, "shop-dev") || !strings.Contains(s, "one base list") {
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
