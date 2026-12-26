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
			for _, shell := range c.Commands() {
				shell.Args = args(0, 0)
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
