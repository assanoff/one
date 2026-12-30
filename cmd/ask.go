// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/assanoff/one/config"
)

// asker asks a question and gives the answer; that to a secret one is not
// shown as it is typed.
type asker func(question string, secret bool) (string, error)

// person is who answers the questions of c, nil when nobody is there; the
// tests put their own here.
var person = atTerminal

// atTerminal asks on standard error and reads standard input, when both are a
// terminal. Ctrl+C at a question is context.Canceled, and the terminal shows
// what is typed again.
func atTerminal(c *cobra.Command) asker {
	in, ok := c.InOrStdin().(*os.File)
	if !ok || !isTerminal(in) || !isTerminal(c.ErrOrStderr()) {
		return nil
	}
	fd := int(in.Fd())
	return func(question string, secret bool) (string, error) {
		was, err := term.GetState(fd)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprint(c.ErrOrStderr(), question)
		type line struct {
			text string
			err  error
		}
		got := make(chan line, 1)
		go func() { // a read of a terminal cannot be cancelled, only left
			if secret {
				text, err := term.ReadPassword(fd)
				got <- line{string(text), err}
				return
			}
			text, err := bufio.NewReader(in).ReadString('\n')
			got <- line{strings.TrimRight(text, "\r\n"), err}
		}()
		select {
		case l := <-got:
			if secret || l.err != nil { // Enter was not shown
				_, _ = fmt.Fprintln(c.ErrOrStderr())
			}
			if l.err != nil { // Ctrl+C on Windows ends the read too, Ctrl+Z and Ctrl+D do
				return "", fmt.Errorf("ответа нет: %w", context.Canceled)
			}
			return l.text, nil
		case <-c.Context().Done():
			_ = term.Restore(fd, was)
			_, _ = fmt.Fprintln(c.ErrOrStderr())
			return "", fmt.Errorf("ответа нет: %w", context.Canceled)
		}
	}
}

// isTerminal reports whether a stream is a console rather than a pipe or a
// file.
func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// until asks until check, if there is one, takes the answer; ready is what
// Enter means, "" for nothing.
func (ask asker) until(question, ready string, check func(answer string) error) (string, error) {
	if ready != "" {
		question += " [" + ready + "]"
	}
	wrong := ""
	for {
		answer, err := ask(wrong+question+": ", false)
		if err != nil {
			return "", err
		}
		answer = cmp.Or(strings.TrimSpace(answer), ready)
		if check == nil {
			return answer, nil
		}
		if err := check(answer); err != nil {
			wrong = err.Error() + "\n"
			continue
		}
		return answer, nil
	}
}

// yes asks a question that No is the common answer to.
func (ask asker) yes(question string) (bool, error) {
	answer, err := ask(question+" [y/N] ", false)
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes", "д", "да":
		return true, err
	}
	return false, err
}

// confirm asks before what cannot be undone (cli-style #20): --yes says
// yes; at a terminal the person is asked; otherwise it is a usage error
// that names --yes, since nobody is there to answer.
func (a *app) confirm(c *cobra.Command, yes bool, format string, args ...any) error {
	if yes || a.preview {
		return nil
	}
	question := fmt.Sprintf(format, args...)
	ask := person(c)
	if ask == nil {
		return usageError{fmt.Errorf("%s Подтвердите флагом --yes", question)}
	}
	ok, err := ask.yes(question)
	if err == nil && !ok {
		err = config.Refused("не подтверждено")
	}
	return err
}
