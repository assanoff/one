// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/trace"
)

// Exit codes. Scripts and the agent tell "called wrong" from "failed" and
// from "refused" by them, so they are part of the interface.
const (
	ExitOK        = 0
	ExitError     = 1   // the work failed
	ExitUsage     = 2   // a wrong command, flag or argument
	ExitNotFound  = 4   // no such base, project or .cf
	ExitRefused   = 5   // a precondition does not hold: a dirty tree, a conflict, a prod base
	ExitWaited    = 124 // one job wait without the outcome: --for is over, or the agent is out of reach; as timeout(1) says it
	ExitInterrupt = 130 // Ctrl-C
)

// usageError is a caller's mistake rather than a failure.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// marked is an error that can say it is a usage error: the agent's answer
// USAGE.
type marked interface {
	error
	Usage() bool
}

// exitCode is the exit code for the error a command returned.
func exitCode(err error) int {
	_, usage := errors.AsType[usageError](err)
	m, ok := errors.AsType[marked](err)
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, context.Canceled):
		return ExitInterrupt
	case usage, ok && m.Usage(),
		errors.Is(err, config.ErrUnset):
		return ExitUsage
	case errors.Is(err, config.ErrNotFound):
		return ExitNotFound
	case errors.Is(err, config.ErrRefused):
		return ExitRefused
	case errors.Is(err, errStillRuns), errors.Is(err, errUnknown):
		return ExitWaited
	}
	return ExitError
}

// codes name the exit codes in the JSON form of an error.
var codes = map[int]string{
	ExitError: "FAILED", ExitUsage: "USAGE", ExitNotFound: "NOT_FOUND",
	ExitRefused: "REFUSED", ExitWaited: "STILL_RUNS", ExitInterrupt: "INTERRUPTED",
}

// canceled is Ctrl+C in an error, with the advice about a failure after it.
var canceled = regexp.MustCompile(regexp.QuoteMeta(context.Canceled.Error()) + `.*`)

// Report prints the error ExecuteContextC returned, once, and gives the exit
// code: as text, or as JSON when --json was given. c is the command that
// ran, argv what it was called with.
func Report(c *cobra.Command, err error, argv []string) int {
	if err == nil {
		return ExitOK
	}
	if _, usage := errors.AsType[usageError](err); !usage && !c.HasParent() {
		err = noCommand(c, err, argv)
	}
	code := exitCode(err)
	msg := trace.Hide(err.Error())
	if code == ExitInterrupt { // with what is left as it was, if the error tells
		msg = canceled.ReplaceAllLiteralString(msg, "прервано")
	}
	w := c.ErrOrStderr()
	if wantsJSON(c.Root(), argv) {
		name := codes[code]
		if errors.Is(err, errUnknown) {
			name = "UNKNOWN"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"code": name, "exit_code": code, "message": msg,
		}})
		return code
	}
	_, _ = fmt.Fprintf(w, "one: %s\n", msg)
	if _, ok := errors.AsType[better](err); code == ExitUsage && !ok {
		_, _ = fmt.Fprintln(w, "справка:", c.CommandPath(), "-h")
	}
	return code
}
