// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// unasked is the line of a call without questions, as it is printed.
var unasked = regexp.MustCompile(`(?m)^==> без вопросов: one (.*)$`)

// pasted are the words of a line as PowerShell gives them to a program.
func pasted(line string) []string {
	words := regexp.MustCompile(`(?:'(?:[^']|'')*'|[^' ])+`).FindAllString(line, -1)
	for i, w := range words {
		if strings.HasPrefix(w, "'") {
			words[i] = strings.ReplaceAll(w[1:len(w)-1], "''", "'")
		}
	}
	return words
}

// TestQuestions: a person is asked for what the call lacks, among the words
// Tab offers, and told the call without questions, which does the same.
func TestQuestions(t *testing.T) {
	h := manyBases(t)
	t.Chdir(h)
	prod := filepath.Join(h, "prod")
	for _, name := range []string{"crm.cf", "erp.cf", "shop.cf"} {
		if err := os.MkdirAll(prod, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(prod, name), "")
	}
	const agents = "база: 1 a-prod (prod, агент srv1), 2 a-test (dev, агент srv1)\nномер в списке или имя: "
	const noKey = "ключ агента srv1"
	for _, tc := range []struct {
		call string
		asks []answer
		code int
		says string // on standard error
		line string // the call without questions, "" for none
	}{
		// The base: where the command refuses without -b.
		{"cluster lock", []answer{{agents, "2"}}, ExitRefused, noKey, "cluster lock -b a-test"},
		{"cluster lock --jobs --allow-prod", []answer{{agents, "a-prod"}}, ExitRefused, noKey, "cluster lock --jobs --allow-prod -b a-prod"},
		{"cluster session kill 12", []answer{{agents, "A-T"}}, ExitRefused, noKey, "cluster session kill 12 -b a-test"},
		{"cluster session kill -- 12", []answer{{agents, "2"}}, ExitRefused, noKey, "cluster session kill -b a-test -- 12"},
		{"describe Справочник.Товары", []answer{{"1 a-prod (prod, агент srv1), 2 a-test", "1"}}, ExitRefused, noKey, "describe Справочник.Товары -b a-prod"},
		{"query -", []answer{{"база: ", "a-prod"}}, ExitRefused, noKey, "query - -b a-prod"},
		{"cfg diff", []answer{{"база: ", "a-prod"}}, ExitRefused, noKey, "cfg diff -b a-prod"},
		{"cfg rollback", []answer{{"база: ", "a-prod"}}, ExitRefused, "--allow-prod", "cfg rollback -b a-prod"},

		// The answers: a wrong one is asked for again.
		{"cluster lock", []answer{
			{agents, ""},
			{"нужен номер или имя\n" + agents, "3"},
			{"3: такого нет\n" + agents, "a"},
			{"с a начинаются: a-prod, a-test\n" + agents, "a-t"},
		}, ExitRefused, noKey, "cluster lock -b a-test"},
		{"cluster lock", []answer{{agents, ctrlC}}, ExitInterrupt, "", ""},

		// An argument, and an argument with the base: one line for both.
		{"base rm -n", []answer{{"имя|каталог: 1 dev (dev, " + filepath.Join(h, "dev") + "), 2 temp (scratch, ", "2"}}, ExitOK, "Удаление базы " + filepath.Join(h, "temp"), "base rm -n temp"},
		{"base create -n", []answer{{"имя|каталог: 1 new (dev, " + filepath.Join(h, "new") + ")\nномер в списке или имя [new]: ", "x"}, {"x: такого нет", ctrlC}}, ExitInterrupt, "", ""},
		{"init --platform none", []answer{{"проект: 1 crm", "c"}}, ExitNotFound, "none", "init --platform none crm"},
		{"metadata", []answer{{"еще ", "Catalogs"}, {"база: ", "a-prod"}}, ExitRefused, noKey, "metadata Catalogs -b a-prod"},
		{"metadata -b a-prod", []answer{{"вид: 1 ", "Catalogs"}}, ExitRefused, noKey, "metadata -b a-prod Catalogs"},

		// Nothing to choose from: the call is refused as it was.
		{"query", nil, ExitUsage, "нужно указать <запрос|->\nвызов: one query <запрос|->\n", ""},
		{"base copy", nil, ExitUsage, "нужно указать <из> <в>", ""},
		{"agent trust", nil, ExitUsage, "нужно указать <имя> <url>", ""},
		{"ext rm", nil, ExitUsage, "нужен флаг --name", ""},
		{"job wait", nil, ExitUsage, "нужно указать <номер>", ""},
		// Another is lacking, or the command refuses for another reason.
		{"cfg merge vendor", nil, ExitUsage, "нужно указать, что взять", ""},
		{"cfg merge vendor --take Catalog.Товары", nil, ExitNotFound, "не в проекте", ""},
		{"deploy", nil, ExitNotFound, "не в проекте", ""},
		{"push", nil, ExitNotFound, "не в проекте", ""},
		{"cluster lock x", nil, ExitUsage, "лишний аргумент x", ""},
		// Quiet and JSON.
		{"cluster lock -q", []answer{{agents, "2"}}, ExitRefused, noKey, ""},
		{"cluster lock --json", nil, ExitUsage, `"code":"USAGE"`, ""},
		{"base rm --json", nil, ExitUsage, `"code":"USAGE"`, ""},
	} {
		t.Run(tc.call, func(t *testing.T) {
			answers(t, tc.asks...)
			code, out, stderr := run(t, strings.Fields(tc.call)...)
			lines := unasked.FindAllStringSubmatch(stderr, -1)
			if code != tc.code || out != "" || !strings.Contains(stderr, tc.says) || len(lines) > 1 ||
				(tc.line == "") != (len(lines) == 0) || tc.line != "" && lines[0][1] != tc.line {
				t.Fatalf("exit %d, want %d, %q and the line %q\n%s%s", code, tc.code, tc.says, tc.line, out, stderr)
			}
			if tc.line == "" {
				return
			}
			rest := strings.Replace(stderr, lines[0][0]+"\n", "", 1)
			answers(t) // none
			if again, _, stderr := run(t, pasted(lines[0][1])...); again != code || stderr != rest {
				t.Errorf("one %s: exit %d\n%s\nwant %d\n%s", lines[0][1], again, stderr, code, rest)
			}
		})
	}

	t.Run("in a project", func(t *testing.T) { // the base is by default, except where it has to be named
		t.Chdir(filepath.Join(h, "conf", "shop"))
		if code, _, stderr := run(t, "base", "open", "-n", "--platform", "none"); unasked.MatchString(stderr) {
			t.Errorf("base open: exit %d\n%s", code, stderr)
		}
		answers(t, answer{agents, "2"})
		if code, _, stderr := run(t, "cluster", "unlock"); !strings.Contains(stderr, noKey) {
			t.Errorf("cluster unlock: exit %d\n%s", code, stderr)
		}
	})
	t.Run("prod", func(t *testing.T) { // to choose it is not to allow it
		t.Setenv("NO_KEY", "one_k1_x")
		answers(t, answer{agents, "1"})
		code, _, stderr := run(t, "cluster", "lock")
		if code != ExitRefused || !strings.Contains(stderr, "база a-prod рабочая (role: prod): запрет входа работает только с --allow-prod") {
			t.Errorf("exit %d\n%s", code, stderr)
		}
	})
	t.Run("another folder", func(t *testing.T) { // -C is gone through once
		t.Chdir(filepath.Dir(h))
		answers(t, answer{agents, "2"})
		if code, _, stderr := run(t, "-C", filepath.Base(h), "cluster", "lock"); !strings.Contains(stderr, noKey) {
			t.Errorf("cluster lock: exit %d\n%s", code, stderr)
		}
	})
}

// TestPlaceholders: every argument a command needs has a name in its Use, for
// the question.
func TestPlaceholders(t *testing.T) {
	emptyHome(t)
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		if c.Args == nil || c.HasSubCommands() {
			return
		}
		names := len(placeholder.FindAllString(c.Use, -1))
		for n := range 3 {
			if _, ok := errors.AsType[lackError](c.Args(c, make([]string, n))); ok && names <= n {
				t.Errorf("%s needs %d arguments and names %d", c.UseLine(), n+1, names)
			}
		}
	}
	walk(NewRootCmd())
}

// TestNothingBeforeBase: a command that asks for its base runs twice, so by
// then it has printed and made nothing. It holds for every command with -b.
func TestNothingBeforeBase(t *testing.T) {
	h := manyBases(t)
	t.Chdir(h)
	write(t, filepath.Join(h, "x.epf"), "")
	files := func() (list []string) {
		_ = filepath.WalkDir(h, func(path string, _ os.DirEntry, _ error) error {
			list = append(list, path)
			return nil
		})
		return list
	}
	was := files()
	lines := map[string]string{ // what the check of the arguments lets through
		"base restore": "x.dt", "call": "Модуль.Функция 1", "cfg dump": "x.cf", "cfg load": "x.cf", "describe": "Справочник.Товары",
		"exec": "x.bsl", "ext apply": "--name x", "ext export": "x", "ext load": "x.cfe --name x", "ext rm": "--name x", "metadata": "Catalogs",
		"query": "-", "run": "--execute x.epf",
	}
	// These take the base of a project only, or need none.
	free := []string{"cfg changes", "cfg export", "cfg merge", "cfg roles", "deploy", "job list", "push", "release"}
	asked := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		path := strings.TrimPrefix(c.CommandPath(), "one ")
		if c.Flags().Lookup("base") == nil || slices.Contains(free, path) {
			return
		}
		asked++
		answers(t, answer{"база: ", ctrlC})
		code, out, stderr := run(t, strings.Fields(path+" "+lines[path])...)
		if code != ExitInterrupt || out != "" || !strings.HasPrefix(stderr, "one: ") {
			t.Errorf("one %s: exit %d\n%s%s", path, code, out, stderr)
		}
	}
	walk(NewRootCmd())
	if now := files(); !slices.Equal(now, was) {
		t.Errorf("made: %q", now)
	}
	if asked < 15 {
		t.Errorf("%d commands asked", asked)
	}
}

// TestChoose: the list of a question and what an answer means.
func TestChoose(t *testing.T) {
	var many []cobra.Completion
	for i := range 25 {
		many = append(many, fmt.Sprintf("base%02d\tтест", i+1))
	}
	answers(t,
		answer{"19 base19 (тест), 20 base20 (тест), еще 5, введите начало имени\nкакая: ", "21"},
		answer{"21: такого нет\n", "BASE2"},
		answer{"с BASE2 начинаются: base20, base21, base22, base23, base24, base25\n", "base25"},
		answer{"база: 1 shop\nкакая [shop]: ", ""},
		answer{"база: 1 1c, 2 shop, 3 shop-one\nкакая: ", "1"},
		answer{"3 shop-one\nкакая [1c]: ", "shop"},
	)
	ask := person(nil)
	for _, tc := range []struct {
		words       []cobra.Completion
		ready, want string
	}{
		{many, "", "base25"},
		{[]cobra.Completion{"shop"}, "", "shop"},
		{[]cobra.Completion{"1c", "shop", "shop-one"}, "", "1c"},
		{[]cobra.Completion{"1c", "shop", "shop-one"}, "1c", "shop"},
	} {
		if got, err := ask.choose("база", "какая", tc.ready, tc.words); err != nil || got != tc.want {
			t.Errorf("choose: %q, %v; want %q", got, err, tc.want)
		}
	}
}

// TestCallLine: a call as it is pasted into PowerShell, with no password.
func TestCallLine(t *testing.T) {
	for _, tc := range []struct{ word, want string }{
		{"shop-prod", "shop-prod"},
		{"Справочник.Товары", "Справочник.Товары"},
		{`C:\1C\shop.cf`, `C:\1C\shop.cf`},
		{"-b", "-b"},
		{"--limit=5", "--limit=5"},
		{"500", "500"},
		{"", `'""'`},
		{"1kb", "'1kb'"},
		{"--take=Catalog.Товары", "'--take=Catalog.Товары'"},
		{"a,b", "'a,b'"},
		{"$x", "'$x'"},
		{"ВЫБРАТЬ 1", "'ВЫБРАТЬ 1'"},
		{"it's", "'it''s'"},
		{`shop@C:\Temp\a`, `'shop@C:\Temp\a'`},
		{`C:\1C bases\`, `'C:\1C bases\\'`},
		{`File="C:\1C\";`, `'File=\"C:\1C\\\";'`},
		{`Srvr=srv;Ref=shop;Usr=a;Pwd=s3cret`, `'Srvr=srv;Ref=shop;Usr=a;Pwd=\"***\"'`},
	} {
		if got := callLine([]string{tc.word}); got != "one "+tc.want {
			t.Errorf("%s: %s, want one %s", tc.word, got, tc.want)
		}
	}
}

// TestNoFiles: Tab offers files only where a command takes one.
func TestNoFiles(t *testing.T) {
	emptyHome(t)
	for line, want := range map[string]bool{
		"base dump ": false, "platform list ": false, "deploy ": false, "agent serve ": false, "ext rm ": false,
		"query ": true, "cfg dump ": true, "release ": true, "epf build ": true,
	} {
		if _, files := offered(t, strings.Split(line, " ")...); files != want {
			t.Errorf("one %s<Tab>: files %v, want %v", line, files, want)
		}
	}
}
