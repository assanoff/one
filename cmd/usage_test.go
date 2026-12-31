// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// TestWrongCall: a wrong call is answered in Russian, with the right call
// and the help of the command itself.
// TestSecretsHidden: what a person has typed as a secret no error repeats, nor
// the ready call in one.
func TestSecretsHidden(t *testing.T) {
	fakeAgent(t)
	for _, args := range [][]string{
		{"query", "ВЫБРАТЬ 1", "-b", `Srvr="1c.example.com";Usr=a;Pwd="S3cr3t"`},
		{"exec", "x.bsl", "-b", `File=C:\no\base;Usr=a;Pwd=S3cr3t`},
		{"base", "rm", `File=C:\no\base;Usr=a;Pwd=S3cr3t;`},
		{"status", `Usr=a;Pwd=S3cr3t`},
		{"base", "lock", "shop-prod", "--code", "S3cr3t"},
		{"base", "lock", "shop-prod", "--code=S3cr3t 7", "--jobs"},
		{"base", "lock", "shop-prod", "shop-test", "--code", "S3cr3t"},
	} {
		for _, flag := range []string{"-q", "--json"} {
			code, out, stderr := run(t, append(args, flag)...)
			if code == ExitOK || stderr == "" || strings.Contains(out+stderr, "S3cr3t") {
				t.Errorf("one %q %s = %d\n%s%s", args, flag, code, out, stderr)
			}
		}
	}
}

// TestReadyCalls: the call an error gives is one that works as it is pasted.
func TestReadyCalls(t *testing.T) {
	h := emptyHome(t)
	settings(t, h, `agents:
  loc: {url: "https://127.0.0.1:1", fingerprint: "AA:BB", key: "env:LOC_KEY"}
bases:
  shop-one: {agent: loc, role: dev}
`)
	t.Chdir(filepath.Join(h, "conf", "shop"))
	if err := putFiles(h, map[string]string{"my files/a b.cf": "{}"}); err != nil {
		t.Fatal(err)
	}
	cf := filepath.Join(h, "my files", "a b.cf")
	for _, tc := range []struct {
		args []string
		says string
	}{
		{[]string{"diff", "--pending"}, "one diff --pending shop-one\n"},
		{[]string{"cfg", "dump", "--db"}, "one cfg dump --db -b shop-one\n"},
		{[]string{"diff", cf}, "one diff '" + cf + "' <вторая>"},
		{[]string{"diff", "--pending", cf}, "one diff '" + cf + "' <вторая>"},
	} {
		if code, _, stderr := run(t, tc.args...); code == ExitOK || !strings.Contains(stderr, tc.says) {
			t.Errorf("one %q = %d, want %q in\n%s", tc.args, code, tc.says, stderr)
		}
	}
}

func TestWrongCall(t *testing.T) {
	emptyHome(t)
	for _, tc := range []struct{ call, want string }{
		{"query", "нужно указать <запрос|->\nвызов: one query <запрос|->\nсправка: one query -h\n"},
		{"query a b", "лишний аргумент b\nвызов: one query <запрос|->\n"},
		{"base copy shop", "нужно указать <из> <в>, а есть только shop\nвызов: one base copy <из> <в>\n"},
		{"load extra", "лишний аргумент extra: команда работает без аргументов\nвызов: one load\n"},
		{"completion bash x", "лишний аргумент x"},
		{"load --full --merge", "--full и --merge вместе нельзя: нужен один из них\nвызов: one load\n"},
		{"load --bogus", "нет флага --bogus\nвызов: one load\nсправка: one load -h\n"},
		{"load -full", "нет флага -f (в -full)\n"},
		{"push -z", "нет флага -z\n"},
		{"load -b", "флагу --base нужно значение\n"},
		{"run --timeout soon", "--timeout soon: нужен срок"},
		{"query --limit x a", "--limit x: нужно целое число"},
		{"load --full=x", "--full x: нужно true или false"},
		{"load --=x", "так флаг не пишется: --=x"},
		{"ext rm", "нужно указать <имя>\nвызов: one ext rm <имя>\nсправка: one ext rm -h\n"},
		{"ext build", "нужно указать <src>\nвызов: one ext build <src> --for <каталог|база> [-o <каталог>]\n"},
		{"ext build src", "нужен флаг --for\nвызов: one ext build <src> --for <каталог|база> [-o <каталог>]\n"},
		{"ext rm --name x", "нет флага --name\nвызов: one ext rm <имя>\n"},
		{"base restore C:\\1C\\shop.dt -b shop --yes", "файл задает --from: one base restore shop --from C:\\1C\\shop.dt\n"},
		{"base restore shop.dt", "файл задает --from: one base restore БАЗА --from shop.dt\n"},
		{"base restore shop", "нужен флаг --from\n"},
		{"release C:\\1C\\shop.cf --no-check", "куда писать, говорит -o: one release -o C:\\1C\\shop.cf --no-check\n"},
		{"release shop", "лишний аргумент shop: команда работает без аргументов\nвызов: one release [-o <файл.cf|каталог>]\n"},
		{"release -o nosuch", "каталога nosuch нет. Создать его и положить .cf туда: one release -o nosuch/\n"},
		{"cfg dump -b shop x.cf", "куда писать, говорит -o: one cfg dump -b shop -o x.cf\n"},
		{"base dump x.dt", "куда писать, говорит -o: one base dump -o x.dt\n"},
		{"base dump shop C:/Temp/x.dt", "куда писать, говорит -o: one base dump shop -o C:/Temp/x.dt\n"},
		{"base dump shop crm", "лишний аргумент crm\n"},
		{"epf build src x.epf", "куда писать, говорит -o: one epf build src -o x.epf\n"},
		{"epf build", "нужно указать <каталог|файл.xml>\nвызов: one epf build <каталог|файл.xml> [-o <файл.epf>]\n"},
		{"describe Catalogs.Items --contains x", "--contains отбирает из списка"},
		{"base open --thin --thick", "--thin и --thick вместе нельзя"},
		{"run --command x y.epf", "обработка y.epf и --command вместе нельзя: нужно одно из двух\nвызов: one run (<файл.epf> | --command <строка>)\n"},
		{"run", "нужна обработка или --command"},
		{"run --execute y.epf", "нет флага --execute\nвызов: one run (<файл.epf> | --command <строка>)\n"},
		{"base open --designer --jobs", "--designer и --jobs вместе нельзя"},
		{"status --all shop", "--all и имена проектов (shop) вместе нельзя: нужно одно из двух\nвызов: one status [--all | <проект>...]\n"},
		{"pull shop crm --all", "--all и имена проектов (shop, crm) вместе нельзя"},
		{"diff shop --all", "--all и имена проектов (shop) вместе нельзя"},
		{"diff --apply", "нет флага --apply\n"},
		{"pull --apply shop", "--apply не нужен: one pull переносит правки прода; только сверить: one diff\n"},
		{"cfg compare -b shop-one --with main --json=false", "нет команды one cfg compare, вместо нее one diff\n"},
		{"epf unpack x.epf -o src", "нет команды one epf unpack, вместо нее one epf export\n"},
		{"deploy --update-db", "нет команды one deploy, вместо нее one load\n"},
		{"cluster lock -b shop --code x", "нет команды one cluster lock, вместо нее one base lock\n"},
		{"cluster session list", "нет команды one cluster session list, вместо нее one session ls\n"},
		{"cluster", "нет команды one cluster, вместо нее one session ("},
		{"help cluster unlock", "нет команды one cluster unlock, вместо нее one base unlock\n"},
		{"agent user add alice --scope read", "нет команды one agent user add, вместо нее one agent key add\n"},
		{"agent user", "нет команды one agent user, вместо нее one agent key\n"},
		{"agent user bogus", "нет команды one agent user, вместо нее one agent key\n"},
		{"ext apply --name x", "вместо нее one ext load --update-db\n"},
		{"agent notify test ci", "лишний аргумент ci\nвызов: one agent notify <получатель>\n"},
		{"platform com", "лишний аргумент com: команда работает без аргументов\nвызов: one platform\n"},
		{"stauts", "нет команды one stauts; есть похожая: one status\n"},
		{"stauts --all", "нет команды one stauts;"},
		{"stauts -h", "нет команды one stauts;"},
		{"-n bogus", "нет команды one bogus\n"},
		{"copy a b", "нет команды one copy; есть one base copy\n"},
		{"lock shop --code x", "нет команды one lock; есть one base lock\n"},
		{"ps", "есть one session ls\n"},
		{"backup", "есть one base dump\n"},
		{"build", "есть one release, one ext build, one epf build\n"},
		{"logs", "есть one job log\n"},
		{"get", "есть one describe, one job get\n"},
		{"apply", "есть one load\n"},
		{"plan", "нет команды one plan; что сделает команда, покажет ее флаг -n: one load -n\n"},
		{"cfg ls", "нет команды one cfg ls; есть one ls, one base ls, one ext ls\n"},
		{"base sesion", "нет команды one base sesion; есть похожая: one session\n"},
		{"chek", "есть похожая: one base check, one cfg check\n"},
		{"cfg chek", "нет команды one cfg chek; есть похожая: one cfg check\n"},
		{"cfg chek --baseline", "нет команды one cfg chek;"},
		{"session kil 12", "есть похожая: one session kill\n"},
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

// TestBetterCall: an error with the right call in it says nothing more: neither
// how the command is called nor where its help is.
func TestBetterCall(t *testing.T) {
	h := emptyHome(t)
	makeBase(t, h, "shop-one")
	for call, want := range map[string]string{
		"deploy":                       "one load",
		"copy a b":                     "one base copy",
		"stauts":                       "one status",
		"plan":                         "one load -n",
		"release C:/Temp/shop.cf":      "one release -o C:/Temp/shop.cf",
		"release -o nosuch":            "one release -o nosuch/",
		"base restore shop.dt -b shop": "one base restore shop --from shop.dt",
		"cfg dump -d -o x.cf":          "one job get <номер> -o x.cf",
		"pull --apply":                 "one diff",
		"base rm shop-one":             "one base rm shop-one --yes",
	} {
		code, _, stderr := run(t, strings.Fields(call)...)
		if code != ExitUsage || !strings.HasSuffix(stderr, want+"\n") || strings.Count(stderr, "\n") != 1 {
			t.Errorf("one %s: exit %d\n%s\nwant one line with %s", call, code, stderr, want)
		}
	}
	if _, _, stderr := run(t, "bogus"); !strings.HasSuffix(stderr, "\nсправка: one -h\n") {
		t.Errorf("one bogus:\n%s", stderr)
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
		now, _, _ = strings.Cut(now, " (") // the difference
		now, flag, _ := strings.Cut(now, " --")
		path, rest := find(now)
		c, _, _ := NewRootCmd().Find(strings.Fields(now)[1:])
		if path != now || len(rest) > 0 || flag != "" && c.Flags().Lookup(flag) == nil {
			t.Errorf("%s: no command %s --%s", old, now, flag)
		}
	}
	if _, out, _ := run(t, "pull", "-h"); strings.Contains(out, "--apply") {
		t.Errorf("the help of one pull shows --apply:\n%s", out)
	}
}

// TestGroupHelp: a command that only holds others prints its help.
func TestGroupHelp(t *testing.T) {
	emptyHome(t)
	for _, call := range []string{"", "cfg", "session", "completion", "help cfg", "help help"} {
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
		"load --bogus --json", "--json load --bogus", "load --json=true --bogus", "load --bogus --json=true",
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
	for _, call := range []string{"load --bogus", "load --bogus --json=false", "load --bogus -- --json"} {
		if _, _, stderr := run(t, strings.Fields(call)...); !strings.HasPrefix(stderr, "one: ") {
			t.Errorf("one %s: stderr %q", call, stderr)
		}
	}
}

// TestHelpTexts: the help is in Russian to the last flag, a short text
// starts with a capital letter, and what runs has an example.
func TestHelpTexts(t *testing.T) {
	for _, c := range tree(NewRootCmd()) {
		path := c.CommandPath()
		if first, _ := utf8.DecodeRuneInString(c.Short); unicode.IsLower(first) {
			t.Errorf("%s: %q starts with a small letter", path, c.Short)
		}
		if !c.HasSubCommands() && c.Runnable() && c.Name() != "help" && c.Example == "" {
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
	}
}

// TestArgsChecked: every command that runs checks its arguments itself, so
// that no English text of cobra gets out.
func TestArgsChecked(t *testing.T) {
	free := map[string]bool{"one help": true}
	for _, c := range tree(NewRootCmd()) {
		if c.HasParent() && c.Runnable() && c.Args == nil && !free[c.CommandPath()] {
			t.Errorf("%s takes any arguments", c.CommandPath())
		}
	}
}

// TestHelpStyle holds the help of every command to one style: no hyphen in
// the place of a dash; Short is a phrase without a dot at the end that fits
// in its line of the list. The characters are the matter of
// TestKeyboardOnly.
func TestHelpStyle(t *testing.T) {
	const longest = 70
	noHyphen := func(where, text string) {
		for _, h := range []string{" - ", " -- "} {
			if strings.Contains(text, h) {
				t.Errorf("%s: %q in place of a dash: %q", where, h, text)
			}
		}
	}
	for _, c := range tree(NewRootCmd()) {
		path := c.CommandPath()
		noHyphen(path+" Short", c.Short)
		noHyphen(path+" Long", c.Long)
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			noHyphen(path+" --"+f.Name, f.Usage)
		})
		if n := utf8.RuneCountInString(c.Short); n == 0 || n > longest {
			t.Errorf("%s: %d characters in %q, want 1 to %d", path, n, c.Short, longest)
		}
		if strings.HasSuffix(c.Short, ".") {
			t.Errorf("%s: a dot at the end of %q", path, c.Short)
		}
	}
}

// TestHelpSize: the help of a command is read at a glance, on a narrow
// terminal too: 25 lines, 32 when it has more than six flags, 50 for one
// itself. What does not fit is on the page the last line names, so the page
// must be there. A flag with a value has a word for it.
func TestHelpSize(t *testing.T) {
	emptyHome(t)
	for _, c := range tree(NewRootCmd()) {
		path := c.CommandPath()
		own := 0
		c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden || f.Name == "version" {
				return
			}
			own++
			word, _, ok := strings.Cut(f.Usage, ": ")
			if f.Value.Type() != "bool" && (!ok || word == "" || strings.Contains(word, " ")) {
				t.Errorf("%s --%s: no word for the value: %q", path, f.Name, f.Usage)
			}
		})
		most := 25
		if own > 6 {
			most = 32
		}
		if !c.HasParent() {
			most = 50
		}
		_, out, _ := run(t, append(strings.Fields(path)[1:], "-h")...)
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if len(lines) > most {
			t.Errorf("%s: %d lines of help, want %d", path, len(lines), most)
		}
		for _, l := range lines {
			if n := utf8.RuneCountInString(l); n > 100 {
				t.Errorf("%s: %d characters in %q", path, n, l)
			}
		}
		for _, english := range []string{"[flags]", "(default", " string ", " duration "} {
			if strings.Contains(out, english) {
				t.Errorf("%s: %q in the help", path, english)
			}
		}
		if c.Runnable() || c.HasSubCommands() {
			where, ok := strings.CutPrefix(lines[len(lines)-1], "Подробнее: "+docs)
			where, inDocs := strings.CutPrefix(where, "/blob/master/")
			if _, err := os.Stat(filepath.Join("..", filepath.FromSlash(where))); !ok || err != nil || c.HasParent() != inDocs {
				t.Errorf("%s: the last line is %q", path, lines[len(lines)-1])
			}
		}
	}
	for path := range pages {
		if c, _, err := NewRootCmd().Find(strings.Fields(path)[1:]); err != nil || c.CommandPath() != path {
			t.Errorf("pages has %q, which is no command", path)
		}
	}
}

// TestHelpOrder: the help and Tab begin with the commands of every day, and
// those of one agent with the ones that set it up.
func TestHelpOrder(t *testing.T) {
	root := NewRootCmd()
	ag, _, err := root.Find([]string{"agent"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		c     *cobra.Command
		title string
		want  string
	}{
		{root, "Каждый день:", "status load release push query ls init diff pull"},
		{ag, "Начало:", "init base key serve connect status config"},
	} {
		var got []string
		for _, c := range tc.c.Commands() {
			got = append(got, c.Name())
		}
		if all := strings.Join(got, " "); !strings.HasPrefix(all, tc.want+" ") || tc.c.Groups()[0].Title != tc.title {
			t.Errorf("%s: %s\nwant %s", tc.c.Groups()[0].Title, all, tc.want)
		}
	}
}

// TestLs: every list is ls and answers to list too.
func TestLs(t *testing.T) {
	for _, c := range tree(NewRootCmd()) {
		if c.Name() == "list" || c.Name() == "ls" && !slices.Equal(c.Aliases, []string{"list"}) {
			t.Errorf("%s, other names %q", c.CommandPath(), c.Aliases)
		}
	}
}

// TestCommandsPage: docs/commands.md has every command, described by its
// Short.
func TestCommandsPage(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "docs", "commands.md"))
	if err != nil {
		t.Fatal(err)
	}
	root := NewRootCmd()
	name := regexp.MustCompile("`(one(?: [a-z]+)+)")
	shown := map[string]bool{}
	for line := range strings.Lines(string(page)) {
		// \| in a cell is a bar of the text, not of the table.
		cells := strings.Split(strings.ReplaceAll(line, `\|`, "/"), "|")
		if len(cells) < 4 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`one ") {
			continue
		}
		for _, m := range name.FindAllStringSubmatch(cells[1], -1) {
			c, rest, err := root.Find(strings.Fields(m[1])[1:])
			if err != nil || len(rest) > 0 {
				t.Errorf("docs/commands.md: no command %s", m[1])
				continue
			}
			shown[c.CommandPath()] = true
			if got := strings.TrimSpace(cells[2]); got != c.Short {
				t.Errorf("docs/commands.md: %s is %q, its Short is %q", m[1], got, c.Short)
			}
		}
	}
	for _, c := range tree(root)[1:] {
		if path := c.CommandPath(); shown[path] || shown[c.Parent().CommandPath()] || path == "one help" || path == "one bases" {
			continue
		}
		if !c.HasSubCommands() {
			t.Errorf("docs/commands.md has no %s", c.CommandPath())
		}
	}
}
