// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
	"github.com/assanoff/one/trace"
)

// progress is where the steps of the work go: stderr, nothing with -q.
func (a *app) progress(c *cobra.Command) io.Writer {
	if a.quiet {
		return io.Discard
	}
	return a.stderr(c)
}

// stderr is that of the command; with -n it notes that a plan is told, for its
// last line (endPlan).
func (a *app) stderr(c *cobra.Command) io.Writer {
	if a.preview {
		return planned{c.ErrOrStderr(), a}
	}
	return c.ErrOrStderr()
}

type planned struct {
	io.Writer
	a *app
}

func (p planned) Write(b []byte) (int, error) {
	p.a.planned = true
	return p.Writer.Write(b)
}

// endPlan ends a plan with what matters most of it.
func (a *app) endPlan(c *cobra.Command) {
	if a.planned {
		say(a, c, "ничего не изменено")
	}
}

// designer is the platform version the base wants (b may be nil), else
// --platform or the configuration, else the newest with a Designer.
func (a *app) designer(b *config.Base) (platform.Platform, error) {
	want := a.cfg.Platform
	if b != nil && b.Platform != "" && a.platform == "" {
		want = b.Platform
	}
	p, err := platform.FindDesigner(want)
	if err != nil {
		return p, config.NotFound("%v", err)
	}
	return p, nil
}

// newRunner runs exe as the global flags say, with its logs in logDir or,
// when that is "", in the state folder.
func (a *app) newRunner(c *cobra.Command, exe, logDir string) *platform.Runner {
	if logDir == "" {
		logDir = stateDir("logs")
	}
	return &platform.Runner{
		Exe: exe, LogDir: logDir, Preview: a.preview, Verbose: a.verbose,
		Quiet: a.quiet, Timeout: a.cfg.Timeout, Out: a.stderr(c),
	}
}

// runner starts the Designer of the platform the base wants.
func (a *app) runner(c *cobra.Command, b *config.Base, logDir string) (*platform.Runner, error) {
	p, err := a.designer(b)
	if err != nil {
		return nil, err
	}
	return a.newRunner(c, p.Designer(), logDir), nil
}

// runnerConn is the runner for the base and how the platform reaches it.
func (a *app) runnerConn(c *cobra.Command, b *config.Base, logDir string) (*platform.Runner, platform.Conn, error) {
	r, err := a.runner(c, b, logDir)
	if err != nil {
		return nil, platform.Conn{}, err
	}
	cn, err := conn(b)
	if err != nil {
		return nil, platform.Conn{}, err
	}
	return r, cn, nil
}

// resolve is the base a command works on, as config.Resolve finds it; --debug
// tells which one and by what. Without -b the base of another project of the
// same name is refused, to read too: nobody would see a warning of one mcp
// serve or with --json, and the answers look like the project's own.
func (a *app) resolve(name string, kind config.Kind) (*config.Base, error) {
	b, err := a.cfg.Resolve(name, ".", kind)
	if errors.Is(err, config.ErrUnnamed) {
		return nil, lackError{error: err, base: true}
	}
	if err == nil && name == "" && b.NotOwn != nil {
		return nil, b.NotOwn
	}
	return a.took(b), err
}

// baseOf is a base of a project, be it another's of the same name: the
// command that goes into it asks NotOwn.
func (a *app) baseOf(p *config.Project, kind config.Kind) (*config.Base, error) {
	b, err := a.cfg.BaseOf(p, kind)
	return a.took(b), err
}

// took tells --debug of the base a command takes, once.
func (a *app) took(b *config.Base) *config.Base {
	if b != nil && !a.taken[b.Name+b.Source] {
		a.taken[b.Name+b.Source] = true
		a.log.Log(context.Background(), trace.Level, "база "+b.Name, "соединение", b.Connection(),
			"роль", cmp.Or(string(b.Role), "не указана"), "откуда", b.Source)
	}
	return b
}

// conn is how the platform reaches the base; the password is read here.
func conn(b *config.Base) (platform.Conn, error) {
	pw, err := b.Password.Value()
	if err != nil {
		return platform.Conn{}, err
	}
	return platform.Conn{Name: b.Name, File: b.File, Server: b.Server, Ref: b.Ref, User: b.User, Password: pw}, nil
}

// project is the project of the current folder with the base -b names or,
// without -b, the project's X-one. need says the command works on the
// project files and cannot do without one.
func (a *app) project(c *cobra.Command, baseName string, need bool) (*project.Project, error) {
	cp, err := a.cfg.FindProject(".")
	if err != nil {
		return nil, err
	}
	if cp == nil && need {
		return nil, a.notInProject(strings.TrimPrefix(c.CommandPath(), "one "))
	}
	var b *config.Base
	switch {
	case baseName != "":
		b, err = a.resolve(baseName, config.KindDev)
	case cp != nil:
		if b, err = a.baseOf(cp, config.KindDev); err == nil {
			err = b.NotOwn
		}
	default:
		b, err = a.resolve("", config.KindDev)
	}
	if err != nil {
		return nil, err
	}
	if b.Agent != nil {
		if baseName == "" && c.Flags().Lookup("detach") != nil { // it does work through an agent
			return nil, config.Refused("база %s доступна через агента %s, такую базу нужно назвать: %s",
				b.Name, b.Agent.Name, callLine(a.withBase(c, b.Name)))
		}
		return nil, config.Refused("база %s доступна через агента %s, а %s работает только с базами этой машины, "+
			"их покажет one ls", b.Name, b.Agent.Name, c.CommandPath())
	}
	if b.CF != "" {
		return nil, config.Refused("%s это файл .cf, а команде нужна база", b.Name)
	}
	if b.File != "" && !a.preview && !ib.IsBase(b.File) {
		return nil, a.cfg.NoBase(b)
	}
	root, name := "", b.Name
	if cp != nil {
		root, name = cp.Dir, filepath.Base(cp.Dir)
	}
	return a.newProject(c, b, root, name)
}

// notInProject is the error of a command run outside a project; others are
// the ways it has besides being in one.
func (a *app) notInProject(command string, others ...string) error {
	where := "git с XML-выгрузкой конфигурации"
	if a.cfg.Conf != "" {
		where = filepath.Join(a.cfg.Conf, "<проект>")
	}
	ways := append([]string{"перейдите в каталог проекта (" + where + ")"}, others...)
	return config.NotFound("текущий каталог не в проекте: %s или укажите его: one -C <каталог> %s",
		strings.Join(ways, ", "), command)
}

// standsIn says which base a command on data took when none was named and the
// project has no copy with data. Not with --json: the error there is JSON, alone
// on standard error.
func (a *app) standsIn(c *cobra.Command, b *config.Base) {
	switch {
	case a.json || b.Instead == "":
	case b.Skipped != "":
		say(a, c, "база %s из .env проекта: %s (%s не беру: это копия с данными рядом с другой базой)",
			b.Name, cmp.Or(a.short(b.File), b.Connection()), a.short(b.Skipped))
	default:
		say(a, c, "база %s", b.Name)
	}
}

// short is a path for a person, from the project of the current folder or
// from ~.
func (a *app) short(path string) string {
	if path == "" {
		return ""
	}
	root := ""
	if cp, err := a.cfg.FindProject("."); err == nil && cp != nil {
		root = cp.Dir
	}
	return config.ShortPath(root, path)
}

// newProject is the project named name in the folder root ("" for no
// folder, the logs then go to the state folder) that works on the base.
func (a *app) newProject(c *cobra.Command, b *config.Base, root, name string) (*project.Project, error) {
	p := &project.Project{
		Root: root, Name: name, Base: b, Out: a.progress(c), Preview: a.preview,
		CheckModes: b.CheckModes,
	}
	logDir := ""
	if root != "" {
		logDir = p.LogDir()
	}
	var err error
	if p.Runner, p.Conn, err = a.runnerConn(c, b, logDir); err != nil {
		return nil, err
	}
	return p, nil
}

// printJSON writes v to stdout as JSON, a list with nothing in it as [], not
// null.
func printJSON(c *cobra.Command, v any) error {
	out, err := jsonv2.Marshal(v, json.DefaultOptionsV1(), jsonv2.FormatNilSliceAsNull(false), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	_, err = c.OutOrStdout().Write(append(out, '\n'))
	return err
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
		Args:    args(0, 0),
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
