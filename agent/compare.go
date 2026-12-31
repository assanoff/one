// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/assanoff/one/platform"
)

// compareSuffix ends the names of the .cf uploaded for cfg.compare: a key
// with read alone may upload them, no other operation takes them, and
// cfg.compare deletes them when it ends.
const compareSuffix = "-compare.cf"

// compareArgs are cfg.compare's: the configurations, each main, db or the
// path of a .cf, and whether to report the values too.
type compareArgs struct {
	first, second string
	upload        string // the .cf to delete after, if it is one uploaded for this
	full          bool
}

// parseCompare reads with, the second configuration: main (the default)
// against the database's: what F7 will change; db against the main one:
// what a rollback will; a .cf of the agent's files against the main one:
// what its load will.
func parseCompare(s *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("with", "full"); err != nil {
		return nil, err
	}
	with, err := a.str("with")
	if err != nil {
		return nil, err
	}
	c := compareArgs{second: cmp.Or(with, platform.MainCfg)}
	if c.full, err = a.boolean("full"); err != nil {
		return nil, err
	}
	c.first = compareWith(c.second)
	if c.second == platform.MainCfg || c.second == platform.DBCfg {
		return c, nil
	}
	if c.second, err = s.upload(req, with); err != nil {
		return nil, err
	}
	if uploadOp(with) == "cfg.compare" {
		c.upload = c.second
	}
	return c, nil
}

// compareWith is the first configuration of a comparison with second.
func compareWith(second string) string {
	if second == platform.MainCfg {
		return platform.DBCfg
	}
	return platform.MainCfg
}

// cfgCompare compares two configurations; the base is not changed.
func cfgCompare(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	a := op.args.(compareArgs)
	if a.upload != "" && !op.Preview {
		defer os.Remove(a.upload) //nolint:errcheck // files\ shows what stayed
	}
	conn, err := s.designerConn(ctx, op)
	if err != nil {
		return err
	}
	c, err := r.Compare(ctx, conn, "cfg-compare", a.first, a.second, a.full)
	if err != nil || op.Preview {
		return err
	}
	s.ops.set(op, func(o *Op) { o.Result = c })
	switch pending := a.second == platform.MainCfg; {
	case c.Same && pending: // one diff asks for it beside what differs from git
		say(op, "непринятых правок в %s нет", op.Base)
	case c.Same:
		say(op, "отличий нет")
	case pending:
		say(op, "в %s есть правки, которые ждут F7: отчет в result", op.Base)
	default:
		say(op, "строк отличий: %d; отчет в result", len(c.Lines()))
	}
	return nil
}

// RollbackResult is what a rollback leaves: what the main configuration
// lost, and the .cf with it.
type RollbackResult struct {
	Backup string               `json:"backup,omitempty"`
	Lost   *platform.Comparison `json:"lost,omitempty"`
}

// cfgRollback makes the main configuration the database's again: the
// changes nobody has accepted go, after they are shown and the main
// configuration is saved into the agent's files.
func cfgRollback(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	defer s.leave(op)
	conn, err := s.designerConn(ctx, op)
	if err != nil {
		return err
	}
	lost, err := r.Compare(ctx, conn, "rollback-check", platform.DBCfg, platform.MainCfg, false)
	if err != nil {
		return fmt.Errorf("конфигурации базы не сравнены, база не тронута: %w", err)
	}
	res := &RollbackResult{}
	if !op.Preview {
		res.Lost = lost
		defer s.ops.set(op, func(o *Op) { o.Result = res })
		if lost.Same {
			say(op, "непринятых правок нет: возвращать нечего")
			return nil
		}
		say(op, "будет потеряно:")
		writeReport(op, lost)
	}
	name := fmt.Sprintf("%s-%s-before-rollback.cf", op.Base, stamp())
	if err := s.dump(ctx, op, r, conn, "rollback-before", "/DumpCfg", name); err != nil {
		return fmt.Errorf("основная конфигурация не выгружена, база не тронута: %w", err)
	}
	if !op.Preview {
		res.Backup = name
	}
	if _, err := r.Designer(ctx, conn, "rollback", "/RollbackCfg"); err != nil {
		return fmt.Errorf("возврат не выполнен (прежняя основная конфигурация: %s): %w", name, err)
	}
	if !op.Preview {
		say(op, "основная конфигурация = конфигурация базы данных")
	}
	return nil
}

// writeReport writes a comparison to the log of an operation.
func writeReport(op *Op, c *platform.Comparison) {
	if c.Same {
		say(op, "F7 ничего не изменит")
		return
	}
	_, _ = fmt.Fprintln(op.log, c.Report)
}

// briefLines are how many lines of a comparison an error shows.
const briefLines = 40

// brief is a comparison for an error: its first lines, the legend among
// them.
func brief(c *platform.Comparison) string {
	lines := strings.Split(c.Report, "\n")
	if n := len(lines); n > briefLines {
		lines = append(lines[:briefLines:briefLines], fmt.Sprintf("\t... и еще строк: %d (все покажет one diff --pending)", n-briefLines))
	}
	return strings.Join(lines, "\n")
}
