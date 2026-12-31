// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/agent"
)

// settings writes a settings file and points one at it.
func settings(t *testing.T, dir, text string) string {
	t.Helper()
	file := filepath.Join(dir, "one.yaml")
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", file)
	return file
}

// manyBases is a home with a base of every sort.
func manyBases(t *testing.T) string {
	t.Helper()
	h := emptyHome(t)
	for _, b := range []string{"dev", "data", "temp", "live", "shop-one"} {
		makeBase(t, h, b)
	}
	file := func(b string) string { return "'" + filepath.Join(h, b) + "'" }
	settings(t, h, `agents:
  srv1: {url: "https://1c.example.com:3230", fingerprint: AB, key: "env:NO_KEY"}
  srv2: {url: "https://2c.example.com:3230", fingerprint: AB, key: "env:NO_KEY"}
bases:
  a-prod: {agent: srv1, role: prod}
  a-test: {agent: srv1, role: dev}
  dev: {file: `+file("dev")+`, role: dev}
  data: {file: `+file("data")+`, role: data}
  temp: {file: `+file("temp")+`, role: scratch}
  live: {file: `+file("live")+`, role: prod}
  new: {file: `+file("new")+`, role: dev}
  srv: {server: 1c.example.com, ref: shop, role: data}
  srv-unsaid: {server: 1c.example.com, ref: other}
  vendor: {cf: 'C:\1C\vendor.cf'}
`)
	return h
}

// offered are the words Tab gives after a command line, without what is said
// of them, and whether files are offered too.
func offered(t *testing.T, line ...string) (words []string, files bool) {
	t.Helper()
	code, out, stderr := run(t, append([]string{"__complete"}, line...)...)
	if code != ExitOK {
		t.Fatalf("__complete %q: exit %d\n%s", line, code, stderr)
	}
	for l := range strings.Lines(out) {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, ":") {
			files = l == ":0"
			continue
		}
		word, _, _ := strings.Cut(l, "\t")
		words = append(words, word)
	}
	return words, files
}

// TestComplete: Tab offers a command the bases it takes, and no others.
func TestComplete(t *testing.T) {
	h := manyBases(t)
	t.Chdir(h)
	if err := os.WriteFile("our.cf", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const readable = "a-prod a-test data dev srv srv-unsaid temp shop-one"
	const changed = "data dev srv temp shop-one"
	for _, tc := range []struct {
		line, want string
		files      bool
	}{
		{"query -b ", readable, false},
		{"mcp serve -b ", readable, false},
		{"exec -b ", "a-test " + changed, false},
		{"run -b ", "a-test " + changed, false},
		{"cfg load x.cf -b ", "a-test " + changed, false},
		{"load -b ", changed, false},
		{"cfg merge x.cf -b ", changed, false},
		{"base check ", changed, false},
		{"ext ls -b ", "data dev srv srv-unsaid temp shop-one", false},
		{"session ls ", "a-prod a-test", false},
		{"session kill ", "a-prod a-test", false},
		{"base lock ", "a-prod a-test", false},
		{"push -b ", "a-prod a-test", false},
		{"push ", "a-prod a-test", false},
		{"push a-prod ", "", false},
		{"base rm ", "dev temp shop-one", false},
		{"base rm d", "dev", false},
		{"base create ", "new", false},
		{"base copy ", "data dev live temp shop-one", false},
		{"base copy dev ", "", true},
		{"base open ", "data dev temp shop-one", false},
		{"base dump -b ", "a-prod a-test data dev live temp shop-one", false},
		{"base restore ", "--from data dev new temp shop-one", false},
		{"diff ", "shop a-prod a-test data dev live srv srv-unsaid temp vendor shop-one our.cf", true},
		{"diff dev v", "vendor", true},
		{"diff dev vendor ", "", false},
		{"diff --pending ", "a-prod a-test data dev live srv srv-unsaid temp shop-one", false},
		{"diff --pending dev ", "", false},
		{"diff --all ", "", false},
		{"cfg c", "check", false},
		{"epf ", "build export", false},
		{"pull ", "shop", false},
		{"pull --a", "--all", false},
		{"cfg merge o", "our.cf", true},
		{`query -b C:\1C\`, "", true},
		{"agent connect ", "srv1 srv2", false},
		{"agent connect srv1 ", "", false},
		{"ls --agent ", "srv1 srv2", false},
		{"base ls --agent=srv2", "srv2", false},
		{"ls ", "", false},
	} {
		words, files := offered(t, strings.Split(tc.line, " ")...)
		if got := strings.Join(words, " "); got != tc.want || files != tc.files {
			t.Errorf("one %s<Tab>: %s, files %v; want %s, %v", tc.line, got, files, tc.want, tc.files)
		}
	}
	_, out, _ := run(t, "__complete", "query", "-b", "a-p")
	if !strings.Contains(out, "a-prod\tprod, агент srv1\n") {
		t.Errorf("no role and place of a base:\n%s", out)
	}
}

// TestCompleteNoSettings: when the settings are wrong Tab offers nothing and
// says nothing.
func TestCompleteNoSettings(t *testing.T) {
	h := emptyHome(t)
	for _, text := range []string{"bases: [", "bogus: 1\n", "bases: {x: {role: dev}}\n"} {
		settings(t, h, text)
		words, _ := offered(t, "query", "-b", "")
		if _, _, stderr := run(t, "__complete", "query", "-b", ""); len(words) > 0 || strings.Contains(stderr, "one:") {
			t.Errorf("%q: %q\n%s", text, words, stderr)
		}
	}
}

// TestLsBases: every name of the list is the same list.
func TestLsBases(t *testing.T) {
	h := manyBases(t)
	t.Chdir(filepath.Join(h, "conf", "shop"))
	_, want, _ := run(t, "base", "ls")
	if lines := strings.Count(want, "\n"); lines != 11 || strings.Contains(want, "ИМЯ") {
		t.Errorf("base ls in a pipe:\n%s", want)
	}
	for _, name := range []string{"ls", "list", "base ls", "ib ls"} {
		if code, out, stderr := run(t, strings.Fields(name)...); code != ExitOK || out != want {
			t.Errorf("one %s: exit %d\n%s%s", name, code, out, stderr)
		}
	}
	_, out, _ := run(t, "ls", "--json")
	var rows []baseRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Current != (r.Name == "shop-one") {
			t.Errorf("%s: current = %v in the project shop", r.Name, r.Current)
		}
		if want := map[bool]string{true: "srv1"}[strings.HasPrefix(r.Name, "a-")]; r.Agent != want {
			t.Errorf("%s: agent = %q", r.Name, r.Agent)
		}
	}
	if code, _, stderr := run(t, "ls", "extra"); code != ExitUsage {
		t.Errorf("ls extra: exit %d\n%s", code, stderr)
	}
	if code, _, stderr := run(t, "ls", "--agent"); code != ExitUsage || !strings.Contains(stderr, "srv1, srv2") {
		t.Errorf("ls --agent with two agents: exit %d\n%s", code, stderr)
	}
	if code, _, stderr := run(t, "ls", "--agent", "srv3"); code != ExitNotFound || !strings.Contains(stderr, "srv1, srv2") {
		t.Errorf("ls --agent srv3: exit %d\n%s", code, stderr)
	}
}

// TestLsAgent: what the agent has, and the lines for the settings of what
// they do not have.
func TestLsAgent(t *testing.T) {
	s := newStand(t)
	s.key(t, "reader", "read")
	settings(t, s.home, `agents:
  loc: {url: "`+s.srv.URL+`", fingerprint: "`+agent.Fingerprint(s.srv.Certificate().Raw)+`", key: "env:LOC_KEY"}
bases:
  shop-prod: {agent: loc, role: prod}
`)
	for _, call := range [][]string{{"ls", "--agent"}, {"ls", "--agent", "loc"}, {"base", "ls", "--agent=loc"}} {
		code, out, stderr := run(t, call...)
		if code != ExitOK || out != "shop-prod\tprod\tда\nshop-test\tdev\tнет\n" ||
			!strings.Contains(stderr, "\n  shop-test: {agent: loc, role: dev}\n") {
			t.Errorf("%q: exit %d\n%s%s", call, code, out, stderr)
		}
	}
	_, out, _ := run(t, "ls", "--agent", "--json")
	var rows []agentRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(rows, func(r agentRow) bool { return !r.Described }); i != 1 || rows[1].Line == "" || rows[0].Line != "" {
		t.Errorf("rows = %+v", rows)
	}
}
