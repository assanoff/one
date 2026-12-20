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
	env := "ONE_IB_PATH=D:\\bases\\shop-dev\nONE_USER=admin\nONE_PASSWORD=\"x\"\nONE_CHECK_MODES=Server\n"
	if err := os.WriteFile(filepath.Join(c.Conf, "shop", ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}

	dev, err := c.Resolve("", filepath.Join(c.Conf, "shop", "Catalogs"), KindDev)
	if err != nil {
		t.Fatal(err)
	}
	if dev.Name != "shop-dev" || dev.File != `D:\bases\shop-dev` || dev.User != "admin" || dev.Role != RoleDev {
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
		want string // "" — an error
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
		"ansi":          {[]byte{0xCF, 0xE0, 0xF0, 0xEE, 0xEB, 0xFC}, "", "не в UTF-8"}, // «Пароль» in cp1251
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

// TestNoBuiltInFolders: no folder has a default but conf, from home; one a
// command needs and no one set says how to set it.
func TestNoBuiltInFolders(t *testing.T) {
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
	if _, err := c.Resolve("shop-dev", t.TempDir(), KindDev); !errors.Is(err, ErrUnset) ||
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

	h := &Config{Home: `C:\1C\bases`}
	if err := h.Fill(); err != nil || h.Conf != `C:\1C\bases\conf` {
		t.Errorf("conf from home = %q, %v", h.Conf, err)
	}
}
