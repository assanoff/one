// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
)

// errUnknown is the end of the wait without an answer of the agent: how the
// operation ended, or whether it has, nobody told.
var errUnknown = errors.New("итог операции неизвестен")

// The pause before a link tries again: twice as long every time.
const (
	firstPause = 500 * time.Millisecond
	maxPause   = 15 * time.Second
)

// linkError is a request that got no answer of the agent about the
// operation: the link is gone, or something on the way answered instead.
type linkError struct{ err error }

func (e *linkError) Error() string { return e.err.Error() }
func (e *linkError) Unwrap() error { return e.err }

// unanswered marks err as a linkError unless it is an answer of the agent (no
// such operation, a refusal of the key) or shows that another one is there.
func unanswered(err error) error {
	m, ok := errors.AsType[marked](err)
	if err == nil || errors.Is(err, config.ErrNotFound) || errors.Is(err, config.ErrRefused) || ok && m.Usage() ||
		errors.Is(err, agent.ErrCertificate) {
		return err
	}
	return &linkError{err}
}

// link is a command's connection with an agent that it holds for as long as
// an operation runs. The operation does not end when it breaks off, so the
// command connects again, for link-wait at most.
type link struct {
	a     *app
	c     *cobra.Command
	lost  time.Time     // since when there is none; zero: there is
	why   error         // the last request that failed
	pause time.Duration // before the next one
}

// hold runs look, again after every linkError, until it is done or the agent
// answers with an error.
func (l *link) hold(ctx context.Context, look func() error) error {
	for {
		began := time.Now()
		err := look()
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if _, broken := errors.AsType[*linkError](err); !broken || errors.Is(err, config.ErrRefused) {
			if errors.Is(err, agent.ErrCertificate) && !l.lost.IsZero() {
				return fmt.Errorf("%w: %w", errUnknown, err)
			}
			return err
		}
		l.why = err
		if time.Since(began) > maxPause { // it held for a while: a new break
			l.pause = 0
		}
		limit := l.a.cfg.LinkWait
		if l.lost.IsZero() {
			l.lost = time.Now()
			say(l.a, l.c, "%s; подключаюсь снова, не дольше %s (link-wait)", strings.TrimRight(err.Error(), "."), limit)
		}
		left := limit - time.Since(l.lost)
		if left <= 0 {
			return fmt.Errorf("%w: связи с агентом нет дольше %s (link-wait): %w", errUnknown, limit, err)
		}
		l.pause = min(max(2*l.pause, firstPause), maxPause)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(l.pause, left)):
		}
	}
}

// back is called once the agent answers.
func (l *link) back(agentName string) {
	if !l.lost.IsZero() {
		l.lost = time.Time{}
		say(l.a, l.c, "связь с агентом %s восстановлена", agentName)
	}
}

// follow copies the log of the operation to w until the operation ends; j is
// then the operation as it ended. After a break the log goes on from where w
// has it.
func (l *link) follow(ctx context.Context, cl *agent.Client, j *job, w io.Writer) error {
	out := &resumed{w: w}
	return l.hold(ctx, func() error {
		if !l.lost.IsZero() {
			// A question with a short answer first: the log may be silent
			// for minutes with the link there and with it gone.
			ask, cancel := context.WithTimeout(ctx, l.a.cfg.AgentWait)
			defer cancel()
			if _, err := cl.Op(ask, j.ID); err != nil {
				return unanswered(err)
			}
			l.back(j.Agent)
		}
		done, err := cl.Follow(ctx, j.ID, out.again())
		switch {
		case out.err != nil: // w takes no more
			return out.err
		case err != nil:
			return unanswered(err)
		case done.Finished == nil: // whoever passes the log on has cut it short
			return &linkError{fmt.Errorf("агент %s: журнал прервался", j.Agent)}
		}
		j.Op = *done
		return nil
	})
}

// resumed writes a log that is sent from its beginning again: what w has had
// is left out.
type resumed struct {
	w         io.Writer
	had, skip int64
	err       error // of w
}

func (r *resumed) again() io.Writer {
	r.skip = r.had
	return r
}

func (r *resumed) Write(p []byte) (int, error) {
	old := int(min(int64(len(p)), r.skip))
	r.skip -= int64(old)
	if old == len(p) {
		return old, nil
	}
	n, err := r.w.Write(p[old:])
	r.had, r.err = r.had+int64(n), err
	return old + n, err
}
