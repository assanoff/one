// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
)

// The words Tab offers come from the settings and the folders they name: no
// platform, no COM, no network. Only the numbers of operations are asked of the
// agents, see completeJob. When the settings are wrong there are none, and
// nothing is said: a person is in the middle of a line.

// complete offers the words list gives, once the settings are read.
func (a *app) complete(list func() []string) cobra.CompletionFunc {
	return func(c *cobra.Command, _ []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if a.setup(c) != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return begin(list(), typed), cobra.ShellCompDirectiveNoFileComp
	}
}

// begin are the words that begin as typed.
func begin(words []cobra.Completion, typed string) []cobra.Completion {
	return slices.DeleteFunc(words, func(w cobra.Completion) bool {
		return !strings.HasPrefix(w, typed)
	})
}

// A pick tells the bases a command takes: only they are offered.
type pick func(*config.Base) bool

func viaAgent(b *config.Base) bool { return b.Agent != nil }

// there reports whether a base is here for one to work on: a file base with
// its file, or a server base; whether it answers is not asked.
func there(b *config.Base) bool {
	return b.Agent == nil && b.CF == "" && (b.File == "" || ib.IsBase(b.File))
}

// here are the bases one itself may change.
func here(b *config.Base) bool { return there(b) && b.Writable(false) == nil }

// fileThere are the file bases that are there, fileHere those of them one
// may change.
func fileThere(b *config.Base) bool { return there(b) && b.File != "" }
func fileHere(b *config.Base) bool  { return here(b) && b.File != "" }

// readable are the bases whose data one reads: a prod base only through its
// agent.
func readable(b *config.Base) bool { return viaAgent(b) || readHere(b) }

func readHere(b *config.Base) bool {
	return there(b) && b.Role != config.RoleProd
}

// notProd are the bases where one runs code and loads a .cf.
func notProd(b *config.Base) bool {
	return b.Role != config.RoleProd && (viaAgent(b) || here(b))
}

// dumpable are the bases one saves as a .dt.
func dumpable(b *config.Base) bool { return viaAgent(b) || fileThere(b) }

// changeable are the bases whose changes nobody has accepted one drops: a
// prod base too, through its agent and with --allow-prod.
func changeable(b *config.Base) bool { return viaAgent(b) || here(b) }

// anyConfig are the bases that have a configuration to dump or compare.
func anyConfig(b *config.Base) bool { return viaAgent(b) || there(b) }

// removable are the bases one base rm removes: by their role, and those one
// made itself unless the settings give them another.
func removable(b *config.Base) bool {
	return fileHere(b) && (b.Role == config.RoleDev || b.Role == config.RoleScratch || !b.Stated && ib.Made(b.File))
}

// restorable are the file bases a .dt goes to, there or not yet.
func restorable(b *config.Base) bool {
	return b.File != "" && b.Agent == nil && b.Role != config.RoleProd
}

// absent are the file bases that are described and not made yet.
func absent(b *config.Base) bool { return restorable(b) && !ib.IsBase(b.File) }

// baseWords are the bases pick takes that begin as typed, each with its role
// and where it is.
func (a *app) baseWords(pick pick, typed string) []cobra.Completion {
	bases, _ := a.bases() // of a base that is described wrong the command will tell
	var words []cobra.Completion
	for _, b := range bases {
		if !pick(b) || !strings.HasPrefix(b.Name, typed) {
			continue
		}
		where := b.File
		switch {
		case b.Agent != nil:
			where = "агент " + b.Agent.Name
		case b.CF != "":
			where = b.CF
		case b.File == "":
			where = b.Ref + " на " + b.Server
		}
		if b.Role != "" {
			where = string(b.Role) + ", " + where
		}
		words = append(words, cobra.CompletionWithDesc(b.Name, where))
	}
	return words
}

// isPath reports whether a word half typed is a path or a connection string,
// not a name: the files are for the shell to offer.
func isPath(typed string) bool { return strings.ContainsAny(typed, `/\:=`) }

// completeBase offers the bases pick takes; a folder of a base, once it
// looks like a path, the shell itself.
func (a *app) completeBase(pick pick) cobra.CompletionFunc {
	return func(c *cobra.Command, _ []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if isPath(typed) {
			return nil, cobra.ShellCompDirectiveDefault
		}
		if a.setup(c) != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return a.baseWords(pick, typed), cobra.ShellCompDirectiveNoFileComp
	}
}

// completeConfig offers what a configuration is taken from: the bases, those
// that are a .cf too, and the .cf files of the current folder.
func (a *app) completeConfig(c *cobra.Command, _ []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if isPath(typed) || a.setup(c) != nil {
		return nil, cobra.ShellCompDirectiveDefault
	}
	words := a.baseWords(func(b *config.Base) bool { return b.CF != "" || anyConfig(b) }, typed)
	entries, _ := os.ReadDir(".")
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && strings.EqualFold(filepath.Ext(n), ".cf") && strings.HasPrefix(n, typed) {
			words = append(words, cobra.CompletionWithDesc(n, "файл"))
		}
	}
	return words, cobra.ShellCompDirectiveDefault
}

// completeAgent offers the agents of the settings.
func (a *app) completeAgent(c *cobra.Command, _ []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if a.setup(c) != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var words []cobra.Completion
	for _, name := range slices.Sorted(maps.Keys(a.cfg.Agents)) {
		if s := a.cfg.Agents[name]; s != nil {
			words = append(words, cobra.CompletionWithDesc(name, s.URL))
		}
	}
	return begin(words, typed), cobra.ShellCompDirectiveNoFileComp
}

// anyFile leaves an argument to the shell: a folder or a file.
func anyFile(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveDefault
}

// noFiles has Tab offer nothing after a command that takes no arguments; the
// shell would offer the files of the folder.
func noFiles(root *cobra.Command) {
	for _, c := range root.Commands() {
		noFiles(c)
		if c.Args != nil && !c.HasSubCommands() && c.ValidArgsFunction == nil &&
			c.Args(c, []string{"x"}) != nil {
			c.ValidArgsFunction = cobra.NoFileCompletions
		}
	}
}

// operands offers for each argument its own words, and none past the last.
func operands(each ...cobra.CompletionFunc) cobra.CompletionFunc {
	return func(c *cobra.Command, argv []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(argv) >= len(each) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return each[len(argv)](c, argv, typed)
	}
}

// noBaseNamed is the refusal of a command that takes no base by itself.
func noBaseNamed(c *cobra.Command) error {
	return lackError{error: wrongCall(c, "не названа база"), base: true}
}

// byWord marks a command that works on a base and takes it as a word.
const byWord = "base by word"

// baseWord lets c take the base it works on as its argument; -b names it too.
func (a *app) baseWord(c *cobra.Command, p *string, pick pick) {
	a.baseFlagAs(c, p, pick, "то же, что база аргументом")
	c.Annotations = map[string]string{byWord: ""}
	c.Args = func(c *cobra.Command, words []string) error { return takeBase(c, p, words) }
	c.ValidArgsFunction = operands(a.completeBase(pick))
}

// takeBase puts the base words name into p, if they do.
func takeBase(c *cobra.Command, p *string, words []string) error {
	if err := args(0, 1)(c, words); err != nil || len(words) == 0 {
		return err
	}
	if c.Flags().Changed("base") {
		return wrongCall(c, "база названа дважды: %s и -b %s", words[0], *p)
	}
	*p = words[0]
	return nil
}

// baseFlag is -b of a command that works on the bases pick takes.
func (a *app) baseFlag(c *cobra.Command, p *string, pick pick) {
	a.baseFlagAs(c, p, pick, "база: имя, File=...; Srvr=...;Ref=...; каталог или "+
		"<база>@<каталог> (копия с учетной записью базы)")
}

// baseFlagAs is baseFlag with the help of its own.
func (a *app) baseFlagAs(c *cobra.Command, p *string, pick pick, usage string) {
	c.Flags().StringVarP(p, "base", "b", "", usage)
	_ = c.RegisterFlagCompletionFunc("base", a.completeBase(pick))
}
