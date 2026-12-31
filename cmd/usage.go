// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// A wrong call is answered here, in Russian and with the right call named.
// The checks run in Args, before cobra's own of the same, whose errors are
// English text.

// wrongCall is a usage error of c with the line that calls it right.
func wrongCall(c *cobra.Command, format string, args ...any) error {
	call := c.CommandPath()
	if c.HasParent() {
		call = c.Parent().CommandPath() + " " + c.Use
	}
	return usageError{fmt.Errorf("%s\nвызов: %s", fmt.Sprintf(format, args...), call)}
}

// better is a usage error that has the call or the command to use instead: with
// it the way to the help is needless.
type better struct{ error }

func (e better) Unwrap() error { return e.error }

func betterCall(format string, args ...any) error {
	return usageError{better{fmt.Errorf(format, args...)}}
}

// lackError is the error of a call that lacks one thing a person can be asked
// for (questions): its last argument or the base.
type lackError struct {
	error
	base bool
}

func (e lackError) Unwrap() error { return e.error }

// args checks the number of arguments: from least to most, most < 0 for any
// number. What the arguments are is told by the Use of the command.
func args(least, most int) cobra.PositionalArgs {
	return func(c *cobra.Command, a []string) error {
		switch {
		case len(a) < least:
			_, need, _ := strings.Cut(c.Use, " ")
			need, _, _ = strings.Cut(strings.ReplaceAll(need, " [-", " -"), " -") // the flags after them
			err := wrongCall(c, "нужно указать %s", need)
			if len(a) > 0 {
				err = wrongCall(c, "нужно указать %s, а есть только %s", need, strings.Join(a, " "))
			}
			if least-len(a) > 1 {
				return err
			}
			return lackError{error: err}
		case most == 0 && len(a) > 0:
			return wrongCall(c, "лишний аргумент %s: команда работает без аргументов", a[0])
		case most > 0 && len(a) > most:
			return wrongCall(c, "лишний аргумент %s", a[most])
		}
		return nil
	}
}

// outputFlag is -o of a command that writes a file or a folder. When the call
// names that place as a word, the error has the call as it should be.
func outputFlag(c *cobra.Command, p *string, usage string) {
	c.Flags().StringVarP(p, "output", "o", "", usage)
	check := c.Args
	c.Args = func(c *cobra.Command, words []string) error {
		err := check(c, words)
		if len(words) == 0 || c.Flags().Changed("output") {
			return err
		}
		place := words[len(words)-1]
		// A .dt is never what a command with -o reads: base dump would take it for a base.
		if !isDT(place) && (err == nil || !isPath(place) && filepath.Ext(place) == "") {
			return err
		}
		return betterCall("куда писать, говорит -o: %s", asFlag(place, "-o"))
	}
}

// asFlag is the call of the person with a word of it as the value of flag.
func asFlag(word, flag string) string {
	line := slices.Clone(os.Args[1:])
	if i := slices.Index(line, word); i >= 0 {
		line = slices.Insert(line, i, flag)
	}
	return callLine(line)
}

func isDT(word string) bool { return strings.EqualFold(filepath.Ext(word), ".dt") }

// allOrNamed checks the arguments of a command that takes projects or --all.
func allOrNamed(all *bool) cobra.PositionalArgs {
	return func(c *cobra.Command, names []string) error {
		if *all && len(names) > 0 {
			return wrongCall(c, "--all и имена проектов (%s) вместе нельзя: нужно одно из двух", strings.Join(names, ", "))
		}
		return nil
	}
}

// alsoCheck adds a check of the flags to the check of the arguments.
func alsoCheck(c *cobra.Command, check func() error) {
	count := c.Args
	c.Args = func(c *cobra.Command, a []string) error {
		if err := count(c, a); err != nil {
			return err
		}
		return check()
	}
}

// required makes a flag of c required. The mark of cobra stays for the
// completion.
func required(c *cobra.Command, name string) {
	_ = c.MarkFlagRequired(name)
	alsoCheck(c, func() error {
		if c.Flags().Changed(name) {
			return nil
		}
		return wrongCall(c, "нужен флаг --%s", name)
	})
}

// exclusive lets c take at most one of the flags. The mark of cobra stays
// for the completion.
func exclusive(c *cobra.Command, names ...string) {
	c.MarkFlagsMutuallyExclusive(names...)
	alsoCheck(c, func() error {
		var given []string
		for _, n := range names {
			if c.Flags().Changed(n) {
				given = append(given, "--"+n)
			}
		}
		if len(given) < 2 {
			return nil
		}
		return wrongCall(c, "%s вместе нельзя: нужен один из них", strings.Join(given, " и "))
	})
}

// tree is c and all the commands under it, a group before its own.
func tree(c *cobra.Command) []*cobra.Command {
	all := []*cobra.Command{c}
	for _, sub := range c.Commands() {
		all = append(all, tree(sub)...)
	}
	return all
}

// groups has every command that only holds others answer a name it does not
// have; cobra would print its help and exit 0. The root is cobra's: see
// noCommand.
func groups(root *cobra.Command) {
	for _, c := range tree(root)[1:] {
		if !c.HasSubCommands() || c.Runnable() {
			continue
		}
		c.Args = func(c *cobra.Command, a []string) error {
			if len(a) == 0 {
				return pflag.ErrHelp // prints the help
			}
			return unknownCommand(c, a)
		}
		// Never reached: cobra checks Args only of what it can run.
		c.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	}
}

// renamed are the commands and the groups that go by another name now, with a
// word on the difference in brackets; the longest of the call counts. The old
// name runs nothing: the error tells the new one.
var renamed = map[string]string{
	"one agent doctor":    "one doctor",
	"one agent trust":     "one agent connect",
	"one agent user":      "one agent key",
	"one cfg changes":     "one load (сам находит правки в базе)",
	"one cfg compare":     "one diff",
	"one cfg diff":        "one diff (правки одной базы, которые ждут F7: one diff --pending)",
	"one cluster":         "one session (запрет входа: one base lock)",
	"one cluster lock":    "one base lock",
	"one cluster session": "one session",
	"one cluster unlock":  "one base unlock",
	"one deploy":          "one load",
	"one epf unpack":      "one epf export",
	"one ext apply":       "one ext load --update-db",
	"one metadata":        "one describe",
}

// newName is the name of today for the command words begin with, and the words
// that are its old name; "" when it was never renamed.
func newName(root *cobra.Command, words []string) (old, now string) {
	for n := len(words); n > 0; n-- {
		old = strings.Join(words[:n], " ")
		if now = renamed[old]; now == "" {
			continue
		}
		// The command of a renamed group goes with it: agent user add.
		if c, _, err := root.Find(append(strings.Fields(now)[1:], words[n:]...)); err == nil && c.CommandPath() != now &&
			strings.HasPrefix(c.CommandPath(), now) {
			return strings.Join(words[:n+1], " "), c.CommandPath()
		}
		return old, now
	}
	return "", ""
}

// unknownCommand is the error for words that c has no command of, with the
// name it has now or the commands that look like it.
func unknownCommand(c *cobra.Command, words []string) error {
	name := words[0]
	if old, now := newName(c.Root(), append(strings.Fields(c.CommandPath()), words...)); now != "" {
		return betterCall("нет команды %s, вместо нее %s", old, now)
	}
	msg := "нет команды " + c.CommandPath() + " " + name
	paths, sure := meant(c, name)
	switch paths = paths[:min(len(paths), 3)]; {
	case name == "plan":
		return betterCall("%s; что сделает команда, покажет ее флаг -n: one load -n", msg)
	case sure:
		return betterCall("%s; есть %s", msg, strings.Join(paths, ", "))
	case len(paths) > 0:
		return betterCall("%s; есть похожая: %s", msg, strings.Join(paths, ", "))
	}
	return usageError{errors.New(msg)}
}

// meant are the commands one may mean by a name c has no command of: those
// of the whole tree called so or that are to be suggested for it, then sure is
// true, else those spelled like it, of c if it has any.
func meant(c *cobra.Command, name string) (paths []string, sure bool) {
	var called, own, spelled []string
	for _, sub := range tree(c.Root())[1:] {
		in := sub.Parent()
		in.SuggestionsMinimumDistance = 1
		if in == c {
			in.SuggestionsMinimumDistance = 2 // as cobra has it
		}
		switch path := sub.CommandPath(); {
		case sub.Name() == name, sub.HasAlias(name), slices.Contains(sub.SuggestFor, name):
			called = append(called, path)
		case !slices.Contains(in.SuggestionsFor(name), sub.Name()):
		case in == c:
			own = append(own, path)
		default:
			spelled = append(spelled, path)
		}
	}
	switch {
	case len(called) > 0:
		return called, true
	case len(own) > 0:
		return own, false
	}
	return spelled, false
}

// noCommand is what an error of the root means when there is an argument: the
// root takes none, so cobra has found no such command, before it read the
// flags.
func noCommand(root *cobra.Command, err error, argv []string) error {
	root.FParseErrWhitelist.UnknownFlags = true // of the command that is not there
	_ = root.ParseFlags(argv)
	if root.Flags().NArg() == 0 {
		return err
	}
	return unknownCommand(root, root.Flags().Args())
}

// flagError is the error of the flags of c in Russian.
func flagError(c *cobra.Command, err error) error {
	if a := c.Flags().Args(); c.HasSubCommands() && len(a) > 0 {
		return unknownCommand(c, a) // the flag is of the command that is not there
	}
	if e, ok := errors.AsType[*pflag.NotExistError](err); ok {
		if all := e.GetSpecifiedShortnames(); all == e.GetSpecifiedName() {
			return wrongCall(c, "нет флага -%s", all)
		} else if all != "" {
			return wrongCall(c, "нет флага -%s (в -%s)", e.GetSpecifiedName(), all)
		}
		return wrongCall(c, "нет флага --%s", e.GetSpecifiedName())
	}
	if e, ok := errors.AsType[*pflag.ValueRequiredError](err); ok {
		return wrongCall(c, "флагу --%s нужно значение", e.GetFlag().Name)
	}
	if e, ok := errors.AsType[*pflag.InvalidValueError](err); ok {
		need := map[string]string{
			"duration": "нужен срок, например 30s, 15m, 2h", "int": "нужно целое число", "bool": "нужно true или false",
		}[e.GetFlag().Value.Type()]
		return wrongCall(c, "--%s %s: %s", e.GetFlag().Name, e.GetValue(), cmp.Or(need, "такое значение не подходит"))
	}
	if e, ok := errors.AsType[*pflag.InvalidSyntaxError](err); ok {
		return wrongCall(c, "так флаг не пишется: %s", e.GetSpecifiedFlag())
	}
	return usageError{err}
}

// wantsJSON reports whether --json is given. When the parsing stopped at a
// wrong flag or command before it, the arguments tell.
func wantsJSON(root *cobra.Command, argv []string) bool {
	f := root.PersistentFlags().Lookup("json")
	if f.Changed {
		return f.Value.String() == "true"
	}
	for _, a := range argv {
		if a == "--" {
			return false
		}
		if a == "--json" {
			return true
		}
		if v, ok := strings.CutPrefix(a, "--json="); ok {
			on, _ := strconv.ParseBool(v)
			return on
		}
	}
	return false
}
