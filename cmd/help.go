// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// docs is where the help points for the rest.
const docs = "https://github.com/assanoff/one"

// pages are the pages of docs with the rest about a command, or about all the
// commands of a group. The help has what one must know before a call and fits
// on a screen (TestHelpSize); everything else is there.
var pages = map[string]string{
	"one status": "commands.md", "one version": "commands.md", "one help": "commands.md",
	"one load": "workflow.md", "one release": "workflow.md", "one push": "workflow.md",
	"one diff": "workflow.md", "one pull": "workflow.md", "one cfg merge": "workflow.md",
	"one init": "project.md", "one bases": "project.md",
	"one ls": "settings.md", "one doctor": "settings.md", "one config": "settings.md", "one completion": "settings.md",
	"one query": "data.md", "one describe": "data.md", "one exec": "data.md", "one call": "data.md",
	"one run": "data.md", "one mcp": "data.md", "one platform": "data.md",
	"one cfg": "designer.md", "one base": "designer.md",
	"one ext": "extensions.md", "one epf": "extensions.md",
	"one agent": "agent.md", "one session": "agent.md", "one job": "agent.md",
	"one base lock": "agent.md", "one base unlock": "agent.md",
}

// page is the address of the page about c.
func page(c *cobra.Command) string {
	for ; c.HasParent(); c = c.Parent() {
		if p := pages[c.CommandPath()]; p != "" {
			return docs + "/blob/master/docs/" + p
		}
	}
	return docs
}

// usageTemplate is cobra's own, in Russian and shorter: the flags all the
// commands have are told of once, in the help of one itself.
const usageTemplate = `Использование: {{if .HasAvailableSubCommands}}{{.CommandPath}} <команда>{{else}}{{.UseLine}}{{end}}` +
	`{{if .HasExample}}

Примеры:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Команды:{{range $cmds}}{{if .IsAvailableCommand}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand .IsAdditionalHelpTopicCommand))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{flags .}}
Подробнее: {{page .}}
`

// common are the flags of every command, as the help of one shows them; the
// others are on the page of the commands.
var common = []string{"preview", "json", "verbose", "debug"}

// flags are the flags of c, a line each, and a word of the common ones.
func flags(c *cobra.Command) string {
	if !c.HasParent() {
		return "\n\nОбщие флаги:\n" + flagLines(c.PersistentFlags(), func(f *pflag.Flag) bool { return slices.Contains(common, f.Name) }) +
			"  -q, -C, --config, --platform, --timeout: тише, каталог, файл настроек, платформа, предел времени\n\n" +
			"Справка по команде: one <команда> -h"
	}
	if c.HasAvailableSubCommands() {
		return "\n\nСправка по команде: " + c.CommandPath() + " <команда> -h"
	}
	own := ""
	if c.HasAvailableLocalFlags() {
		own = "\n\nФлаги:\n" + strings.TrimSuffix(flagLines(c.LocalFlags(), func(f *pflag.Flag) bool { return !f.Hidden }), "\n")
	}
	return own + "\n\nОбщие флаги (one -h): -n план, --json, -q, -v, --debug, -C, --config, --platform, --timeout"
}

// flagLines are the flags of a set that pick takes. The text of a flag with a
// value begins with a word for it: "файл: .cf, из которого создать".
func flagLines(set *pflag.FlagSet, pick func(*pflag.Flag) bool) string {
	var names, about []string
	widest := 0
	set.VisitAll(func(f *pflag.Flag) {
		if !pick(f) {
			return
		}
		name := "      --" + f.Name
		if f.Shorthand != "" {
			name = "  -" + f.Shorthand + ", --" + f.Name
		}
		text := f.Usage
		if f.Value.Type() != "bool" {
			var value string
			value, text, _ = strings.Cut(text, ": ")
			name += " " + value
		}
		names, about = append(names, name), append(about, text)
		widest = max(widest, utf8.RuneCountInString(name))
	})
	var b strings.Builder
	for i, name := range names {
		_, _ = fmt.Fprintf(&b, "%-*s   %s\n", widest, name, about[i])
	}
	return b.String()
}

// completionHelp is the help and the examples of one completion <shell>.
var completionHelp = map[string][2]string{
	"bash": {
		`Печатает скрипт дополнения для bash. В Linux и macOS нужен еще пакет bash-completion. Чтобы
дополнение было в каждом окне, добавьте строку примера в ~/.bashrc.`,
		`  source <(one completion bash)`,
	},
	"zsh": {
		`Печатает скрипт дополнения для zsh. Чтобы дополнение было в каждом окне, добавьте строку примера в
~/.zshrc, после autoload -U compinit; compinit.`,
		`  source <(one completion zsh)`,
	},
	"fish": {
		`Печатает скрипт дополнения для fish. Чтобы дополнение было в каждом окне, добавьте строку примера в
~/.config/fish/config.fish.`,
		`  one completion fish | source`,
	},
	"powershell": {
		`Печатает скрипт дополнения для PowerShell. Чтобы дополнение было в каждом окне, добавьте строку
примера в профиль, $PROFILE.`,
		`  one completion powershell | Out-String | Invoke-Expression`,
	},
}

// russian puts the help of the tree into Russian: the template, the help
// and version flags, and the commands cobra adds by itself.
func russian(root *cobra.Command) {
	cobra.AddTemplateFunc("flags", flags)
	cobra.AddTemplateFunc("page", page)
	root.SetUsageTemplate(usageTemplate)
	root.PersistentFlags().BoolP("help", "h", false, "справка")
	root.Flags().Bool("version", false, "версия one")
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	for _, c := range root.Commands() {
		switch c.Name() {
		case "help":
			c.Use, c.Short, c.Long = "help <команда>", "Справка по команде", ""
			c.RunE = help
		case "completion":
			c.Short = "Дополнение команд по Tab"
			c.Long = "Печатает скрипт дополнения по Tab. Как его подключить, описано в справке команды оболочки."
			for _, shell := range c.Commands() {
				shell.Args = args(0, 0)
				shell.Short = "Скрипт дополнения для " + shell.Name()
				shell.Long, shell.Example = completionHelp[shell.Name()][0], completionHelp[shell.Name()][1]
				shell.Flags().Lookup("no-descriptions").Usage = "без пояснений к вариантам"
			}
		}
	}
	groups(root)
	plainUsage(root)
}

// plainUsage has the help of every command show its flags in the order they are
// added, the ones people need first, and no "[flags]" of cobra.
func plainUsage(c *cobra.Command) {
	c.DisableFlagsInUseLine, c.Flags().SortFlags = true, false
	for _, sub := range c.Commands() {
		plainUsage(sub)
	}
}

// help is the command help: the help of the command argv names.
func help(c *cobra.Command, argv []string) error {
	about, rest, err := c.Root().Find(argv)
	switch {
	case err != nil:
		return unknownCommand(c.Root(), argv)
	case len(rest) > 0 && about.HasSubCommands():
		return unknownCommand(about, rest)
	}
	about.InitDefaultHelpFlag()
	return about.Help()
}
