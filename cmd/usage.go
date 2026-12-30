// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"errors"
	"fmt"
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

// groups has every command that only holds others answer a name it does not
// have; cobra would print its help and exit 0. The root is cobra's: see
// noCommand.
func groups(root *cobra.Command) {
	for _, c := range root.Commands() {
		groups(c)
		if !c.HasSubCommands() || c.Runnable() {
			continue
		}
		c.Args = func(c *cobra.Command, a []string) error {
			if len(a) == 0 {
				return pflag.ErrHelp // prints the help
			}
			return unknownCommand(c, a[0])
		}
		// Never reached: cobra checks Args only of what it can run.
		c.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	}
}

// renamed are the commands that go by another name now. The old name runs
// nothing: the error tells the new one.
var renamed = map[string]string{
	"one cfg compare": "one cfg diff",
	"one epf unpack":  "one epf export",
}

// unknownCommand is the error for a name c has no command of, with the name
// it has now or the commands that look like it.
func unknownCommand(c *cobra.Command, name string) error {
	call := c.CommandPath() + " " + name
	msg := "нет команды " + call
	if now := renamed[call]; now != "" {
		return usageError{fmt.Errorf("%s, вместо нее %s", msg, now)}
	}
	c.SuggestionsMinimumDistance = 2 // cobra's default, set only in its own error
	if like := c.SuggestionsFor(name); len(like) > 0 {
		slices.Sort(like)
		for i, n := range like {
			like[i] = c.CommandPath() + " " + n
		}
		msg += "; есть похожая: " + strings.Join(like, ", ")
	}
	return usageError{errors.New(msg)}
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
	return unknownCommand(root, root.Flags().Arg(0))
}

// flagError is the error of the flags of c in Russian.
func flagError(c *cobra.Command, err error) error {
	if a := c.Flags().Args(); c.HasSubCommands() && len(a) > 0 {
		return unknownCommand(c, a[0]) // the flag is of the command that is not there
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
