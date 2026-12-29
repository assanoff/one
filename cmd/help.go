// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import "github.com/spf13/cobra"

// usageTemplate is cobra's own, in Russian, with the documentation at the end.
const usageTemplate = `Использование:{{if and .Runnable (not .HasAvailableSubCommands)}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} <команда>{{end}}{{if gt (len .Aliases) 0}}

Другие имена:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Примеры:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Команды:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Прочие команды:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Флаги:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Общие флаги:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Справка по команде: {{.CommandPath}} <команда> -h{{end}}
Документация: ` + docs + `
`

// completionHelp is the help and the examples of one completion <shell>.
var completionHelp = map[string][2]string{
	"bash": {
		`Печатает скрипт автодополнения для bash. В Git Bash больше ничего не нужно, в
Linux и macOS – ещё и пакет bash-completion. Чтобы дополнение работало всегда,
добавьте строку из первого примера в ~/.bashrc или положите скрипт в каталог,
который этот пакет читает.`,
		`  # в этом окне; для всех окон – та же строка в ~/.bashrc
  source <(one completion bash)

  # или файлом: Linux, затем macOS
  one completion bash > /etc/bash_completion.d/one
  one completion bash > $(brew --prefix)/etc/bash_completion.d/one`,
	},
	"zsh": {
		`Печатает скрипт автодополнения для zsh. Если автодополнение в zsh ещё не
включено, один раз добавьте в ~/.zshrc строку: autoload -U compinit; compinit`,
		`  # в этом окне
  source <(one completion zsh)

  # всегда: Linux, затем macOS
  one completion zsh > "${fpath[1]}/_one"
  one completion zsh > $(brew --prefix)/share/zsh/site-functions/_one`,
	},
	"fish": {
		`Печатает скрипт автодополнения для fish.`,
		`  # в этом окне
  one completion fish | source

  # всегда
  one completion fish > ~/.config/fish/completions/one.fish`,
	},
	"powershell": {
		`Печатает скрипт автодополнения для PowerShell. Чтобы оно работало всегда,
добавьте строку из первого примера в свой профиль ($PROFILE).`,
		`  one completion powershell | Out-String | Invoke-Expression
  one completion powershell --no-descriptions | Out-String | Invoke-Expression`,
	},
}

// russian puts the help of the tree into Russian: the template, the help
// and version flags, and the commands cobra adds by itself.
func russian(root *cobra.Command) {
	root.SetUsageTemplate(usageTemplate)
	root.PersistentFlags().BoolP("help", "h", false, "справка")
	root.Flags().Bool("version", false, "версия one")
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	for _, c := range root.Commands() {
		switch c.Name() {
		case "help":
			c.Short = "Справка по любой команде"
			c.RunE = help
		case "completion":
			c.Short = "Скрипт автодополнения для bash, zsh, fish, powershell"
			c.Long = "Печатает скрипт автодополнения one для оболочки. Как его подключить –\nв справке команды оболочки."
			c.Example = "  one completion powershell | Out-String | Invoke-Expression\n  one completion bash -h     как подключить в bash"
			for _, shell := range c.Commands() {
				shell.Args = args(0, 0)
				shell.Short = "Скрипт автодополнения для " + shell.Name()
				shell.Long, shell.Example = completionHelp[shell.Name()][0], completionHelp[shell.Name()][1]
				shell.Flags().Lookup("no-descriptions").Usage = "без пояснений к вариантам"
			}
		}
	}
	groups(root)
}

// help is the command help: the help of the command argv names.
func help(c *cobra.Command, argv []string) error {
	about, rest, err := c.Root().Find(argv)
	switch {
	case err != nil:
		return unknownCommand(c.Root(), argv[0])
	case len(rest) > 0 && about.HasSubCommands():
		return unknownCommand(about, rest[0])
	}
	about.InitDefaultHelpFlag()
	return about.Help()
}
