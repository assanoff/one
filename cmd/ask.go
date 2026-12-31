// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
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

// listed is how many of the words a question lists.
const listed = 20

// choose asks which of the words it is, each as Tab has it: a name and, after
// a tab, what is said of it. The answer is a number of the list, a name or a
// beginning that only one name has; ready is what Enter means, the only word
// when there is one.
func (ask asker) choose(what, question, ready string, words []cobra.Completion) (chosen string, err error) {
	names, list := make([]string, len(words)), make([]string, len(words))
	for i, w := range words {
		name, about, _ := strings.Cut(w, "\t")
		names[i], list[i] = name, strconv.Itoa(i+1)+" "+name
		if about != "" {
			list[i] += " (" + about + ")"
		}
	}
	if len(names) == 1 {
		ready = names[0]
	}
	if more := len(list) - listed; more > 0 {
		list = append(list[:listed], fmt.Sprintf("еще %d, введите начало имени", more))
	}
	_, err = ask.until(what+": "+strings.Join(list, ", ")+"\n"+question, ready, func(answer string) (err error) {
		chosen, err = oneOf(names, answer)
		return err
	})
	return chosen, err
}

// oneOf is the name an answer to choose means.
func oneOf(names []string, answer string) (string, error) {
	if answer == "" {
		return "", errors.New("нужен номер или имя")
	}
	if n, err := strconv.Atoi(answer); err == nil && 1 <= n && n <= min(len(names), listed) {
		return names[n-1], nil
	}
	var like []string
	for _, name := range names {
		if strings.EqualFold(name, answer) {
			return name, nil
		}
		if strings.HasPrefix(strings.ToLower(name), strings.ToLower(answer)) {
			like = append(like, name)
		}
	}
	switch len(like) {
	case 0:
		return "", fmt.Errorf("%s: такого нет", answer)
	case 1:
		return like[0], nil
	}
	return "", fmt.Errorf("с %s начинаются: %s", answer, strings.Join(firstN(like, listed), ", "))
}

// yes asks a question that is answered with yes or no; ready is what Enter
// means, and any other word is no.
func (ask asker) yes(question string, ready bool) (bool, error) {
	mark := " [y/N] "
	if ready {
		mark = " [Y/n] "
	}
	answer, err := ask(question+mark, false)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "":
		return ready, nil
	case "y", "yes", "д", "да":
		return true, nil
	}
	return false, nil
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
		return betterCall("%s Спросить некого, подтверждает --yes: %s", question, a.callWith("--yes"))
	}
	ok, err := ask.yes(question, false)
	if err == nil && !ok {
		err = config.Refused("не подтверждено")
	}
	return err
}
