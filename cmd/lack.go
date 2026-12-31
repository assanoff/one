// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/trace"
)

// questions has every command of the tree ask a person for what the call lacks
// (lackError): its last argument or the base. The answers to choose from are
// the words Tab offers there, so a command with a completion has its question.
// Without them, without a terminal and with --json the call is refused.
func (a *app) questions(root *cobra.Command) {
	for _, c := range tree(root)[1:] {
		check, run := c.Args, c.RunE
		if run == nil { // a page of the help
			continue
		}
		if check == nil {
			check = cobra.ArbitraryArgs
		} else {
			c.Args = func(c *cobra.Command, argv []string) error {
				err := check(c, argv)
				if _, ok := errors.AsType[lackError](err); ok && a.whom(c) != nil && c.ValidArgsFunction != nil {
					return nil // for RunE to ask: the settings are not read yet
				}
				return err
			}
		}
		c.RunE = func(c *cobra.Command, argv []string) (err error) {
			if ask := a.whom(c); ask != nil {
				err = a.runAsking(c, ask, check, run, argv)
			} else {
				err = run(c, argv)
			}
			if err == nil {
				a.endPlan(c)
			}
			return err
		}
	}
}

// whom is who c asks for what the call lacks, nil for nobody.
func (a *app) whom(c *cobra.Command) asker {
	if a.json {
		return nil
	}
	return person(c)
}

// placeholder is an argument in the Use of a command: <проект>.
var placeholder = regexp.MustCompile(`<([^>]+)>`)

const whichOne = "номер в списке или имя"

// runAsking runs c and asks for what check or the command itself says is
// lacking, until nothing is. A command says so of its base before it has done
// or printed anything, for then it is run again. The call that asks nothing is
// told last: by then it is known to be whole.
func (a *app) runAsking(c *cobra.Command, ask asker, check, run cobra.PositionalArgs, argv []string) error {
	asked := false
	for {
		err := check(c, argv)
		if err == nil {
			err = run(c, argv)
		}
		var words []cobra.Completion
		lack, ok := errors.AsType[lackError](err)
		if ok {
			words = tabWords(c, lack, argv)
		}
		if len(words) == 0 {
			if asked {
				// Of the call, not of its plan.
				_, _ = fmt.Fprintf(a.progress(c), platform.Step(false)+"без вопросов: %s\n", a.callWith())
			}
			return err
		}
		what := "база"
		if !lack.base {
			what = placeholder.FindAllStringSubmatch(c.Use, -1)[len(argv)][1]
		}
		answer, err := ask.choose(what, whichOne, "", words)
		if err != nil {
			return err
		}
		asked = true
		if !lack.base {
			argv, a.line = append(argv, answer), append(a.callArgs(), answer)
			continue
		}
		a.line = a.withBase(c, answer)
		if _, word := c.Annotations[byWord]; word {
			argv = append(argv, answer)
		} else if err := c.Flags().Set("base", answer); err != nil {
			return err
		}
	}
}

// withBase is the call with the base named as c takes it, by a word or by -b.
func (a *app) withBase(c *cobra.Command, base string) []string {
	if _, word := c.Annotations[byWord]; word {
		return append(a.callArgs(), base)
	}
	return withFlag(a.callArgs(), "-b", base)
}

// callArgs are the words of the call, with what a person has answered.
func (a *app) callArgs() []string {
	if a.line == nil {
		return slices.Clone(os.Args[1:])
	}
	return slices.Clone(a.line)
}

// callWith is the call with one more flag, to be pasted: how to repeat one that
// was refused for want of it.
func (a *app) callWith(flag ...string) string {
	return callLine(withFlag(a.callArgs(), flag...))
}

// withFlag puts a flag into a call: before --, for what follows it is no flag.
func withFlag(line []string, flag ...string) []string {
	i := slices.Index(line, "--")
	if i < 0 {
		i = len(line)
	}
	return slices.Insert(line, i, flag...)
}

// tabWords are the words Tab offers for what c lacks.
func tabWords(c *cobra.Command, lack lackError, argv []string) []cobra.Completion {
	complete := c.ValidArgsFunction
	if lack.base && c.Flags().Lookup("base") != nil {
		complete, _ = c.GetFlagCompletionFunc("base")
	}
	if complete == nil || lack.base && c.Flags().Changed("base") {
		return nil
	}
	words, _ := complete(c, argv, "")
	return words
}

// callLine is a call of one to be pasted into PowerShell. A password in a
// connection string is not repeated.
func callLine(args []string) string {
	words := []string{"one"}
	for _, w := range trace.HideArgs(args) {
		words = append(words, quoted(w))
	}
	return strings.Join(words, " ")
}

var (
	// plainWord is what PowerShell passes on as it is written: it breaks a
	// flag with a dot in two and takes 1kb for a number.
	plainWord = regexp.MustCompile(`^(-[\p{L}\p{N}_=-]*|\d+|[\p{L}_.\\/][\p{L}\p{N}_.\\/:=+-]*)$`)
	// innerQuote is a double quote with the backslashes before it.
	innerQuote = regexp.MustCompile(`(\\*)"`)
)

// quoted is a word of a call for PowerShell. That of Windows, 5.1, passes the
// double quotes inside a word on without escaping them, puts a word with
// spaces into double quotes, which a backslash at its end would escape, and
// drops an empty word.
func quoted(w string) string {
	switch {
	case w == "":
		return `'""'`
	case plainWord.MatchString(w):
		return w
	}
	w = innerQuote.ReplaceAllString(w, `$1$1\"`)
	if strings.Contains(w, " ") {
		w += w[len(strings.TrimRight(w, `\`)):]
	}
	return "'" + strings.ReplaceAll(w, "'", "''") + "'"
}
