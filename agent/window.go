// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Event is a call the agent has answered, or an operation begun or ended:
// what one agent serve prints a line of.
type Event struct {
	Time    time.Time
	User    string // "" when the key is not known
	What    string // the operation, the tool of MCP, or the address
	Base    string
	State   string // of an operation: StateRunning when it has begun
	Outcome string
	Took    time.Duration // 0 of an operation begun
}

// routeParam is a parameter in the path of a route; the base has a place of
// its own in an Event.
var routeParam = regexp.MustCompile(`/?\{[^}]*\}`)

func (s *Server) event(e Event) {
	if s.Heard != nil {
		e.Time = time.Now()
		s.Heard(e)
	}
}

// answered tells of a call. The reading of the operations is left out: a
// client that waits for one reads it all the time, and the operation has
// lines of its own; so are the pages of the UI, which refresh themselves,
// and the greetings of MCP.
func (s *Server) answered(rt route, r *http.Request, rec Record, took time.Duration) {
	failed := rec.Error != ""
	switch {
	case failed:
	case strings.HasPrefix(rt.path, "/v1/ops"):
		return
	case strings.HasPrefix(rt.path, "/v1/"):
	case strings.HasPrefix(rt.path, "/mcp"):
		if !strings.HasPrefix(rec.Op, "tools/call") {
			return
		}
	case r.Method == http.MethodGet, rec.Op != "":
		return // a page, or an operation begun from one
	}
	what := rec.Op
	if what == "" {
		what = routeParam.ReplaceAllString(strings.TrimPrefix(rt.path, "/v1/"), "")
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			what = r.Method + " " + what
		}
	}
	outcome := "выполнено"
	switch {
	case failed:
		outcome = fmt.Sprintf("отказ %d: %s", rec.Status, firstLine(rec.Error))
	case strings.HasPrefix(rt.path, "/v1/files/"):
		outcome += ": " + rec.Detail
	case strings.HasPrefix(rt.path, "/mcp"):
		outcome = "отвечено" // with an error of the tool, maybe: MCP has it in the answer
	}
	s.event(Event{User: rec.User, What: what, Base: rec.Base, Outcome: outcome, Took: took})
}

// opEvent tells of an operation: StateRunning is that it has begun.
func (s *Server) opEvent(op *Op, state string, err error, took time.Duration) {
	what := op.Op
	if op.Preview {
		what += " -n"
	}
	outcome := map[string]string{
		StateRunning: "начата " + op.ID, StateDone: "выполнена", StateFailed: "ошибка", StateCanceled: "прервана",
	}[state]
	if err != nil {
		outcome += ": " + firstLine(err.Error())
	}
	s.event(Event{User: op.User, What: what, Base: op.Base, State: state, Outcome: outcome, Took: took})
}

// linger is how long the agent serves on after the operations it waited
// for: their clients take the end of the log and the files. A field of the
// Server for the tests.
const linger = 3 * time.Second

// finish lets the operations under way end before the agent stops, new ones
// refused; what Stopping gives cuts the wait.
func (s *Server) finish(ctx context.Context) {
	under := s.ops.close()
	if s.Stopping == nil || len(under) == 0 {
		return
	}
	now := s.Stopping(ctx, under)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for s.ops.under() > 0 {
		select {
		case <-tick.C:
		case <-now:
			return
		}
	}
	select {
	case <-time.After(s.linger):
	case <-now:
	}
}

// sweep removes the files older than limits.keep-files, not while an
// operation runs: the file may be its own.
func (s *Server) sweep(now time.Time) {
	keep := s.cfg.Limits.KeepFiles
	if keep <= 0 || s.ops.under() > 0 {
		return
	}
	entries, err := os.ReadDir(s.cfg.Path(FilesDir))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Error("keep-files", "err", err)
		}
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) <= time.Duration(keep) {
			continue
		}
		if err := os.Remove(s.cfg.Path(FilesDir + "/" + e.Name())); err != nil {
			s.log.Error("keep-files", "file", e.Name(), "err", err)
			continue
		}
		s.log.Info("file deleted", "file", e.Name(), "size", info.Size(),
			"modified", info.ModTime().Format(time.DateTime), "keep-files", keep.String())
	}
}

// Files is what the agent's files take: how many, in bytes and in words.
type Files struct {
	Count int    `json:"count"`
	Size  int64  `json:"size"`
	Text  string `json:"-"`
}

// FilesUsage counts the files of the agent, those of uploads broken off too.
func FilesUsage(cfg *Config) (Files, error) {
	var f Files
	entries, err := os.ReadDir(cfg.Path(FilesDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			f.Count++
			f.Size += info.Size()
		}
	}
	f.Text = fmtSize(f.Size)
	return f, nil
}
