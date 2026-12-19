// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// progress is where the steps of the work go: stderr, nothing with -q.
func (a *app) progress(c *cobra.Command) io.Writer {
	if a.quiet {
		return io.Discard
	}
	return c.ErrOrStderr()
}

// runner starts the platform version the base wants, else --platform or
// the configuration, else the newest with a Designer.
func (a *app) runner(c *cobra.Command, b *config.Base, logDir string) (*platform.Runner, error) {
	want := a.cfg.Platform
	if b != nil && b.Platform != "" && a.platform == "" {
		want = b.Platform
	}
	p, err := platform.PickDesigner(platform.Installed(platform.Roots()), want)
	if err != nil {
		return nil, config.NotFound("%v", err)
	}
	if logDir == "" {
		logDir = stateDir("logs")
	}
	return &platform.Runner{
		Exe: p.Designer(), LogDir: logDir, Preview: a.preview, Verbose: a.verbose,
		Quiet: a.quiet, Timeout: a.cfg.Timeout, Out: c.ErrOrStderr(),
	}, nil
}

// conn is how the platform reaches the base; the password is read here.
func conn(b *config.Base) (platform.Conn, error) {
	pw, err := b.Password.Value()
	if err != nil {
		return platform.Conn{}, err
	}
	return platform.Conn{File: b.File, Server: b.Server, Ref: b.Ref, User: b.User, Password: pw}, nil
}

// project is the project of the current folder with the base -b names or,
// without -b, the project's base for kind. need says the command works on
// the project files and cannot do without one.
func (a *app) project(c *cobra.Command, baseName string, kind config.Kind, need bool) (*project.Project, error) {
	cp, err := a.cfg.FindProject(".")
	if err != nil {
		return nil, err
	}
	if cp == nil && need {
		return nil, config.NotFound("текущий каталог не в проекте — перейдите в каталог проекта (%s\\<проект>) "+
			"или укажите его: one -C <каталог> %s", a.cfg.Conf, c.Name())
	}
	var b *config.Base
	switch {
	case baseName != "":
		b, err = a.cfg.Resolve(baseName, ".", kind)
	case cp != nil:
		b, err = a.cfg.BaseOf(cp, kind)
	default:
		b, err = a.cfg.Resolve("", ".", kind)
	}
	if err != nil {
		return nil, err
	}
	if b.Agent != nil {
		return nil, config.Refused("%s — база через агента %s: через агента %s пока не работает "+
			"(работают query, metadata, describe, mcp serve, cfg dump)", b.Name, b.Agent.Name, c.CommandPath())
	}
	if b.CF != "" {
		return nil, config.Refused("%s — файл .cf, а команде нужна база", b.Name)
	}
	if b.File != "" && !a.preview {
		if _, err := os.Stat(filepath.Join(b.File, "1Cv8.1CD")); err != nil {
			return nil, config.NotFound("нет файловой базы %s (%s)", b.File, b.Source)
		}
	}
	p := &project.Project{Base: b, Out: a.progress(c), Preview: a.preview, CheckModes: b.CheckModes}
	logDir := ""
	if cp != nil {
		p.Root, p.Name = cp.Dir, filepath.Base(cp.Dir)
		logDir = p.LogDir()
	} else {
		p.Name = b.Name
	}
	if p.Runner, err = a.runner(c, b, logDir); err != nil {
		return nil, err
	}
	if p.Conn, err = conn(b); err != nil {
		return nil, err
	}
	return p, nil
}

// printJSON writes v to stdout as JSON.
func printJSON(c *cobra.Command, v any) error {
	enc := json.NewEncoder(c.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// stateDir is where one keeps what belongs to no project: logs.
// $XDG_STATE_HOME/one, else the platform's cache folder.
func stateDir(parts ...string) string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		var err error
		if dir, err = os.UserCacheDir(); err != nil {
			dir = os.TempDir()
		}
	}
	return filepath.Join(append([]string{dir, "one"}, parts...)...)
}

// version is the module version, or the commit of a build from the tree.
func version() string {
	if Version != "" {
		return Version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(devel)"
	}
	v := info.Main.Version
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 && (v == "" || v == "(devel)") {
			v = "(devel) " + s.Value[:7]
		}
	}
	return v
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Версия one",
		Args:    cobra.NoArgs,
		Example: "  one version\n  one version --json",
		RunE: func(c *cobra.Command, _ []string) error {
			if c.Flag("json").Value.String() == "true" {
				return printJSON(c, map[string]string{"version": version()})
			}
			_, err := fmt.Fprintln(c.OutOrStdout(), "one", version())
			return err
		},
	}
}
