// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestWrongCall: a wrong call is answered in Russian, with the right call
// and the help of the command itself.
func TestWrongCall(t *testing.T) {
	emptyHome(t)
	for _, tc := range []struct{ call, want string }{
		{"query", "нужно указать <запрос|->\nвызов: one query <запрос|->\nсправка: one query -h\n"},
		{"query a b", "лишний аргумент b\nвызов: one query <запрос|->\n"},
		{"base copy shop", "нужно указать <из> <в>, а есть только shop\nвызов: one base copy <из> <в>\n"},
		{"deploy extra", "лишний аргумент extra: команда работает без аргументов\nвызов: one deploy\n"},
		{"completion bash x", "лишний аргумент x"},
		{"deploy --full --merge", "--full и --merge вместе нельзя: нужен один из них\nвызов: one deploy\n"},
		{"deploy --bogus", "нет флага --bogus\nвызов: one deploy\nсправка: one deploy -h\n"},
		{"deploy -full", "нет флага -f (в -full)\n"},
		{"push -z", "нет флага -z\n"},
		{"deploy -b", "флагу --base нужно значение\n"},
		{"run --timeout soon", "--timeout soon: нужен срок"},
		{"query --limit x a", "--limit x: нужно целое число"},
		{"deploy --full=x", "--full x: нужно true или false"},
		{"deploy --=x", "так флаг не пишется: --=x"},
		{"ext rm", "нужен флаг --name\nвызов: one ext rm --name <имя>\nсправка: one ext rm -h\n"},
		{"ext apply", "нужен флаг --name"},
		{"base open --thin --thick", "--thin и --thick вместе нельзя"},
		{"run --command x --execute y.epf", "--command и --execute вместе нельзя: нужен один из них\nвызов: one run (--command <строка> | --execute <файл.epf>)\n"},
		{"base open --designer --jobs", "--designer и --jobs вместе нельзя"},
		{"status --all shop", "--all и имена проектов (shop) вместе нельзя: нужно одно из двух\nвызов: one status [--all | <проект>...]\n"},
		{"pull shop crm --all", "--all и имена проектов (shop, crm) вместе нельзя"},
		{"diff shop --all", "--all и имена проектов (shop) вместе нельзя"},
		{"diff --apply", "нет флага --apply\n"},
		{"pull --apply shop", "--apply не нужен: one pull переносит правки прода; только сверить – one diff\n" +
			"вызов: one pull [--all | <проект>...]\n"},
		{"cfg compare", "нет команды one cfg compare, вместо нее one cfg diff\nсправка: one cfg -h\n"},
		{"cfg compare -b shop-one --with main --json=false", "вместо нее one cfg diff\n"},
		{"help cfg compare", "вместо нее one cfg diff\n"},
		{"epf unpack x.epf -o src", "нет команды one epf unpack, вместо нее one epf export\n"},
		{"stauts", "нет команды one stauts; есть похожая: one status\nсправка: one -h\n"},
		{"stauts --all", "нет команды one stauts;"},
		{"stauts -h", "нет команды one stauts;"},
		{"-n bogus", "нет команды one bogus\n"},
		{"cfg chek", "нет команды one cfg chek; есть похожая: one cfg check\nсправка: one cfg -h\n"},
		{"cfg chek --baseline", "нет команды one cfg chek;"},
		{"cluster session kil 12", "есть похожая: one cluster session kill\n"},
		{"help bogus", "нет команды one bogus"},
		{"help cfg bogus", "нет команды one cfg bogus"},
	} {
		t.Run(tc.call, func(t *testing.T) {
			code, out, stderr := run(t, strings.Fields(tc.call)...)
			if code != ExitUsage || out != "" || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit %d, stdout %q, stderr:\n%s\nwant %q", code, out, stderr, tc.want)
			}
		})
	}
}

// TestRenamed: an old name is no command, and the new one it leads to is.
func TestRenamed(t *testing.T) {
	find := func(line string) (string, []string) {
		c, rest, _ := NewRootCmd().Find(strings.Fields(line)[1:])
		return c.CommandPath(), rest
	}
	for old, now := range renamed {
		if path, _ := find(old); path == old {
			t.Errorf("%s is still a command", old)
		}
		if path, rest := find(now); path != now || len(rest) > 0 {
			t.Errorf("%s: no command %s", old, now)
		}
	}
	if _, out, _ := run(t, "pull", "-h"); strings.Contains(out, "--apply") {
		t.Errorf("the help of one pull shows --apply:\n%s", out)
	}
}

// TestGroupHelp: a command that only holds others prints its help.
func TestGroupHelp(t *testing.T) {
	emptyHome(t)
	for _, call := range []string{"", "cfg", "cluster session", "completion", "help cfg", "help help"} {
		code, out, stderr := run(t, strings.Fields(call)...)
		if code != ExitOK || !strings.Contains(out, "Использование:") {
			t.Errorf("one %s: exit %d\n%s%s", call, code, out, stderr)
		}
		if strings.Contains(out, "[flags]\n  one") {
			t.Errorf("one %s offers to run a group alone:\n%s", call, out)
		}
	}
}

// TestWrongCallJSON: --json counts for the error wherever it stands, also
// when the flags are not read to it.
func TestWrongCallJSON(t *testing.T) {
	emptyHome(t)
	for _, call := range []string{
		"deploy --bogus --json", "--json deploy --bogus", "deploy --json=true --bogus", "deploy --bogus --json=true",
		"run --timeout soon --json", "stauts --json", "query --json", "cfg chek --json", "ext rm --json",
	} {
		_, out, stderr := run(t, strings.Fields(call)...)
		var e struct {
			Error struct {
				Code     string `json:"code"`
				ExitCode int    `json:"exit_code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(stderr), &e); err != nil || e.Error.Code != "USAGE" ||
			e.Error.ExitCode != ExitUsage || out != "" {
			t.Errorf("one %s: stdout %q, stderr %q: %v", call, out, stderr, err)
		}
	}
	for _, call := range []string{"deploy --bogus", "deploy --bogus --json=false", "deploy --bogus -- --json"} {
		if _, _, stderr := run(t, strings.Fields(call)...); !strings.HasPrefix(stderr, "one: ") {
			t.Errorf("one %s: stderr %q", call, stderr)
		}
	}
}

// TestHelpTexts: the help is in Russian to the last flag, a short text
// starts with a capital letter, and what runs has an example.
func TestHelpTexts(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		path := c.CommandPath()
		if first, _ := utf8.DecodeRuneInString(c.Short); unicode.IsLower(first) {
			t.Errorf("%s: %q starts with a small letter", path, c.Short)
		}
		if !c.HasSubCommands() && c.Name() != "help" && c.Example == "" {
			t.Errorf("%s has no example", path)
		}
		russian := regexp.MustCompile(`[а-я]`)
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if !russian.MatchString(f.Usage) {
				t.Errorf("%s --%s: %q", path, f.Name, f.Usage)
			}
		})
		if c.Name() != "help" && (!russian.MatchString(c.Short) || c.Long != "" && !russian.MatchString(c.Long)) {
			t.Errorf("%s: %q, %q", path, c.Short, c.Long)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewRootCmd())
}

// TestArgsChecked: every command that runs checks its arguments itself, so
// that no English text of cobra gets out.
func TestArgsChecked(t *testing.T) {
	free := map[string]bool{"one help": true, "one cluster session kill": true}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.HasParent() && c.Args == nil && !free[c.CommandPath()] {
			t.Errorf("%s takes any arguments", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewRootCmd())
}
