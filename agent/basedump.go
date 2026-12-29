// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
)

// The connections of a session just ended live for some seconds more, and
// /DumpIB needs the base alone: base.dump waits for them so long, asking so
// often. For a session it does not wait at all: that is a person.
const (
	leaveWait  = 30 * time.Second
	leavePause = 2 * time.Second
)

// baseDump saves the base, configuration and data, into a .dt of the
// agent's files.
func baseDump(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	b := s.cfg.Bases[op.Base]
	conn, release, err := s.takeBase(ctx, op)
	if err != nil {
		return err
	}
	defer release()
	name := fmt.Sprintf("%s-%s.dt", op.Base, stamp())
	for end := time.Now().Add(s.leaveWait); ; {
		res, err := s.dumpRun(ctx, op, r, conn, "base-dump", "/DumpIB", name)
		if err == nil || res == nil || ctx.Err() != nil {
			return err
		}
		sessions, conns := holders(res.Log)
		if len(sessions)+len(conns) == 0 {
			return err // not a base in use
		}
		if left := s.sessionsLeft(ctx, b, sessions); len(left) > 0 {
			return busyBase(b, left)
		}
		if time.Now().After(end) {
			return fmt.Errorf("база %s занята, .dt не выгружен: сеансов в ней нет, но за %s их соединения "+
				"не закрылись:\n    %s", b.Name, s.leaveWait, strings.Join(append(sessions, conns...), "\n    "))
		}
		pause := min(leavePause, s.leaveWait)
		say(op, "сеансов в базе нет, их соединения еще закрываются, повтор через %s", pause)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
}

// busyBase is the refusal for a base with sessions in it.
func busyBase(b *Base, sessions []string) error {
	hint := "закройте их и повторите"
	if b.Ref != "" {
		hint = fmt.Sprintf("все сеансы: one cluster session list -b %s; завершить: one cluster session kill -b %s%s",
			b.Name, b.Name, allowProd(b))
	}
	return config.Refused("база %s занята, .dt не выгружен:\n    %s\n%s", b.Name, strings.Join(sessions, "\n    "), hint)
}

// sessionsLeft are the sessions still in the base after the Designer could
// not have it alone; said are those its log names. The cluster knows better,
// if it answers: a session may have ended meanwhile.
func (s *Server) sessionsLeft(ctx context.Context, b *Base, said []string) []string {
	if b.File != "" {
		if open, err := ib.InUse(b.File); err == nil && !open {
			return nil
		}
		return said
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, id, err := s.infobase(ctx, b)
	if err != nil {
		return said
	}
	ss, err := c.Sessions(ctx, id)
	if err != nil {
		return said
	}
	var left []string
	for _, x := range ss {
		if !cluster.Service(x.App) {
			left = append(left, "сеанс "+sessionLine(x))
		}
	}
	if len(left) > 0 && len(said) > 0 {
		return said // with the time they began
	}
	return left
}

// holder is a line of a Designer's log that names who keeps the base:
// "компьютер: srv1, сеанс : 1, начат: ..., приложение: COM-соединение".
var holder = regexp.MustCompile(`^компьютер: .*?, (сеанс|соединение) ?: \d+, .*`)

// holders are the sessions, and the connections without one, that a log of
// the Designer names as keeping the base from it.
func holders(log string) (sessions, conns []string) {
	for l := range strings.SplitSeq(log, "\n") {
		l = strings.TrimRight(strings.TrimSpace(l), ";")
		m := holder.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		l = strings.ReplaceAll(l, " : ", ": ")
		if m[1] == "сеанс" {
			sessions = append(sessions, l)
		} else {
			conns = append(conns, l)
		}
	}
	return sessions, conns
}
