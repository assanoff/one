// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
)

// Exit codes. Scripts and the agent tell "called wrong" from "failed" and
// from "refused" by them, so they are part of the interface.
const (
	ExitOK        = 0
	ExitError     = 1   // the work failed
	ExitUsage     = 2   // a wrong command, flag or argument
	ExitNotFound  = 4   // no such base, project or .cf
	ExitRefused   = 5   // a precondition does not hold: a dirty tree, a conflict, a prod base
	ExitInterrupt = 130 // Ctrl-C
)

// usageError is a caller's mistake rather than a failure.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// args wraps a cobra argument check so that its error is a usage error.
func args(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(c *cobra.Command, a []string) error {
		if err := check(c, a); err != nil {
			return usageError{err}
		}
		return nil
	}
}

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
	case usage, isCobraUsage(err), ok && m.Usage(),
		errors.Is(err, config.ErrUnset):
		return ExitUsage
	case errors.Is(err, config.ErrNotFound):
		return ExitNotFound
	case errors.Is(err, config.ErrRefused):
		return ExitRefused
	}
	return ExitError
}

// isCobraUsage catches the mistakes cobra reports with plain errors.
func isCobraUsage(err error) bool {
	msg := err.Error()
	for _, prefix := range []string{
		"unknown command", "unknown flag", "unknown shorthand flag",
		"required flag(s)", "if any flags in the group", // checked after parsing: flag groups
		"at least one of the flags in the group",
	} {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

// codes name the exit codes in the JSON form of an error.
var codes = map[int]string{
	ExitError: "FAILED", ExitUsage: "USAGE", ExitNotFound: "NOT_FOUND",
	ExitRefused: "REFUSED", ExitInterrupt: "INTERRUPTED",
}

// Report prints the error a run of root returned, once, and gives the exit
// code: as text, or as JSON when --json was given.
func Report(root *cobra.Command, err error) int {
	code := exitCode(err)
	if err == nil {
		return code
	}
	w := root.ErrOrStderr()
	if f := root.PersistentFlags().Lookup("json"); f != nil && f.Value.String() == "true" {
		msg := map[string]any{"error": map[string]any{
			"code": codes[code], "exit_code": code, "message": err.Error(),
		}}
		_ = json.NewEncoder(w).Encode(msg)
		return code
	}
	_, _ = fmt.Fprintf(w, "one: %v\n", err)
	if code == ExitUsage {
		_, _ = fmt.Fprintln(w, "справка: one <команда> -h")
	}
	return code
}
