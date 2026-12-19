// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseExpires(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	for in, want := range map[string]time.Time{
		"90d":        now.AddDate(0, 0, 90),
		"36h":        now.Add(36 * time.Hour),
		"2027-03-01": time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local),
	} {
		got, err := parseExpires(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseExpires(%s) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"0d", "-5h", "2020-01-01", "yesterday", "d"} {
		if _, err := parseExpires(in, now); err == nil {
			t.Errorf("parseExpires(%s) took it", in)
		}
	}
}

func TestSetAgent(t *testing.T) {
	file := filepath.Join(t.TempDir(), "one", "config.yaml")
	if err := setAgent(file, "srv1", "https://a:3230", "AA:BB", "env:K"); err != nil {
		t.Fatal(err)
	}
	const before = "# мои базы\nhome: D:\\1C # дом\nagents:\n  srv1:\n    url: https://old\n    key: env:MINE\n"
	if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setAgent(file, "srv1", "https://b:3230", "CC:DD", "env:MINE"); err != nil {
		t.Fatal(err)
	}
	if err := setAgent(file, "srv2", "https://c:3230", "EE:FF", "env:K2"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(file)
	for _, want := range []string{
		"# мои базы", "home: D:\\1C # дом", "url: https://b:3230", "fingerprint: CC:DD",
		"key: env:MINE", "srv2:", "url: https://c:3230",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("config lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(string(got), "https://old") {
		t.Errorf("the old url stayed:\n%s", got)
	}
}

func TestAgentExitCodes(t *testing.T) {
	h := emptyHome(t)
	dir := filepath.Join(h, "agent")
	code, out, errOut := run(t, "agent", "init", "--dir", dir)
	if code != ExitOK || len(strings.TrimSpace(out)) != 95 {
		t.Fatalf("init = %d, %q, %s", code, out, errOut)
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"agent", "init", "--dir", dir}, ExitRefused},
		{[]string{"agent", "user", "add", "bob", "--dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "Bob", "--bases", "*", "--dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "bob", "--scope", "root", "--bases", "*", "--dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "bob", "--bases", "*", "--expires", "soon", "--dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "bob", "--bases", "*", "--dir", dir}, ExitOK},
		{[]string{"agent", "user", "add", "bob", "--bases", "*", "--dir", dir}, ExitRefused},
		{[]string{"agent", "user", "revoke", "nobody", "--dir", dir}, ExitNotFound},
		{[]string{"agent", "user", "revoke", "bob", "--dir", dir}, ExitOK},
		{[]string{"agent", "user", "rotate", "bob", "--dir", dir}, ExitOK},
		{[]string{"agent", "user", "list", "--dir", filepath.Join(h, "none")}, ExitNotFound},
		{[]string{"agent", "serve", "--dir", filepath.Join(h, "none")}, ExitNotFound},
		{[]string{"agent", "trust", "srv1", "http://a"}, ExitUsage},
		{[]string{"agent", "trust", "Srv", "https://a"}, ExitUsage},
		{[]string{"agent", "trust", "srv1", "https://a", "--key", "plain"}, ExitUsage},
	} {
		if code, _, errOut := run(t, tc.args...); code != tc.code {
			t.Errorf("one %s = %d, want %d: %s", strings.Join(tc.args, " "), code, tc.code, errOut)
		}
	}
	code, out, _ = run(t, "agent", "user", "list", "--dir", dir)
	if code != ExitOK || !strings.Contains(out, "bob") || !strings.Contains(out, "действует") {
		t.Errorf("user list = %d:\n%s", code, out)
	}
}
