// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"strings"
	"time"

	"github.com/assanoff/one/platform"
)

// maxRun is the longest a client run of enterprise.run may take.
const maxRun = 2 * time.Hour

// runArgs are enterprise.run's: the launch parameter, the processor, and
// how the client runs.
type runArgs struct {
	command     string
	name, path  string // the processor in the agent's files
	jobs, thick bool
	timeout     time.Duration
}

func parseRun(s *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("command", "file", "jobs", "thick", "timeout"); err != nil {
		return nil, err
	}
	var r runArgs
	var err error
	if r.command, err = a.str("command"); err != nil {
		return nil, err
	}
	if r.name, err = a.str("file"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(r.command) == "" && r.name == "" {
		return nil, errUsage("нужен command (параметр запуска, /C) или file (обработка, /Execute)")
	}
	if r.name != "" {
		if r.path, err = s.upload(req, r.name); err != nil {
			return nil, err
		}
	}
	if r.jobs, err = a.boolean("jobs"); err != nil {
		return nil, err
	}
	if r.thick, err = a.boolean("thick"); err != nil {
		return nil, err
	}
	if r.timeout, err = a.duration("timeout", maxRun); err != nil {
		return nil, err
	}
	if r.timeout == 0 || r.timeout > maxRun {
		return nil, errUsage("timeout: от 1s до %s", maxRun)
	}
	return r, nil
}

// enterpriseRun runs the client on the base in batch, as one run does: as
// its admin, with the launch parameter and the processor given. What the
// client wrote to its log is the result.
func enterpriseRun(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	a := op.args.(runArgs)
	b := s.cfg.Bases[op.Base]
	acc, err := s.account(b)
	if err != nil {
		return err
	}
	var opts []string
	if a.thick {
		opts = append(opts, "/RunModeOrdinaryApplication")
	}
	if !a.jobs {
		opts = append(opts, "/AllowExecuteScheduledJobs", "-Off")
	}
	if a.command != "" {
		opts = append(opts, "/C", a.command)
	}
	if a.path != "" {
		opts = append(opts, "/Execute", a.path)
	}
	r.Timeout, r.NoLog = a.timeout, true
	say(op, "клиент 1С на %s, предел %s", op.Base, a.timeout)
	res, err := r.Enterprise(ctx, connOf(b, acc), "enterprise-run", opts...)
	if op.Preview {
		return err
	}
	out := platform.Messages(res)
	say(op, "строк вывода клиента: %d; они – в result", len(out.Messages))
	s.ops.set(op, func(o *Op) { o.Result = out })
	return err
}
