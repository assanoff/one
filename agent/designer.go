// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"cmp"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// The agent never updates the configuration of a database (/UpdateDBCfg)
// and never restores a .dt (/RestoreIB): the first is F7 in the Designer,
// a person's, the second is not done through an agent at all. That is held
// here, in one place: a run of the platform on a base of agent.yaml starts
// only if all of its options are listed below. The agent's own file bases,
// in work\ and exec\, are its scratch paper: there it may do anything.

// designerKeys are what the Designer may be started with on a base of
// agent.yaml: one of these keys a run, and of the options that start with
// a dash only the key's own.
var designerKeys = map[string][]string{
	"/DumpCfg":   nil,
	"/DumpDBCfg": nil,
	"/DumpIB":    nil,
	"/CompareCfg": {
		"-FirstConfigurationType", "-FirstFile", "-SecondConfigurationType", "-SecondFile",
		"-MappingRule", "-ReportType", "-ReportFormat", "-ReportFile",
	},
	"/LoadCfg":     nil,
	"/MergeCfg":    {"-Settings"},
	"/RollbackCfg": nil,
}

// clientKeys are the options of the client enterprise.run starts; it is
// never started on prod.
var clientKeys = []string{
	"/RunModeOrdinaryApplication", "/AllowExecuteScheduledJobs", "-Off", "/C", "/Execute",
}

// mayStart refuses to start the platform on a base of agent.yaml with
// anything but the listed options.
func (s *Server) mayStart(mode string, conn platform.Conn, opts []string) error {
	if s.scratch(conn) {
		return nil
	}
	switch mode {
	case "DESIGNER":
		return checkDesigner(opts)
	case "ENTERPRISE":
		return checkClient(opts)
	}
	return config.Refused("агент не запускает 1cv8 %s на базах из %s", mode, ConfigFile)
}

// scratch reports whether conn is a file base the agent made for itself.
func (s *Server) scratch(conn platform.Conn) bool {
	if conn.File == "" {
		return false
	}
	for _, b := range s.cfg.Bases {
		if b.File != "" && strings.EqualFold(filepath.Clean(b.File), filepath.Clean(conn.File)) {
			return false
		}
	}
	return slices.ContainsFunc([]string{"work", "exec"}, func(dir string) bool {
		rel, err := filepath.Rel(s.cfg.Path(dir), conn.File)
		return err == nil && rel != "." && filepath.IsLocal(rel)
	})
}

// checkDesigner refuses all but one key of designerKeys with its options.
// 1cv8 reads names in any case and takes a dash for a slash, so whatever
// starts with either is a name.
func checkDesigner(opts []string) error {
	if len(opts) == 0 {
		return config.Refused("агент не запускает Конфигуратор без ключа")
	}
	var own []string
	known := false
	for k, o := range designerKeys {
		if strings.EqualFold(k, opts[0]) {
			own, known = o, true
		}
	}
	if !known {
		return config.Refused("агент не запускает Конфигуратор с %s", cmp.Or(opts[0], "пустым ключом"))
	}
	for _, o := range opts[1:] {
		if isKey(o) && !contains(own, o) {
			return config.Refused("агент не запускает Конфигуратор с %s", o)
		}
	}
	return nil
}

// checkClient refuses all but clientKeys. What follows /C is the text the
// code of the base gets, not an option.
func checkClient(opts []string) error {
	text := false
	for _, o := range opts {
		if text {
			text = false
			continue
		}
		text = strings.EqualFold(o, "/C")
		if isKey(o) && !contains(clientKeys, o) {
			return config.Refused("агент не запускает клиента с %s", o)
		}
	}
	return nil
}

func isKey(opt string) bool {
	opt = strings.TrimSpace(opt)
	return strings.HasPrefix(opt, "/") || strings.HasPrefix(opt, "-")
}

func contains(keys []string, opt string) bool {
	return slices.ContainsFunc(keys, func(k string) bool {
		return strings.EqualFold(k, opt)
	})
}

// runner starts the platform for the agent, with its log going to out.
func (s *Server) runner(exe string, timeout time.Duration, out io.Writer) *platform.Runner {
	return &platform.Runner{
		Exe: exe, LogDir: s.cfg.Path("logs"), TempDir: s.cfg.Path("work"), Timeout: timeout, Out: out,
		LogFileHint: true, Check: s.mayStart,
	}
}
