// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package project carries out our flow on one project: a configuration
// kept in git as a Designer XML dump (Configuration.xml at the root) and
// its build base, X-one. Files go into the base (Deploy), the base into
// files (Export), a .cf is released from a commit (Release).
package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/fileflow/lock"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

// Project is a project with the base its configuration is built in.
type Project struct {
	Root    string       // the working tree, Configuration.xml in it
	Name    string       // conf\<Name>, and the prefix of a .cf released
	Base    *config.Base // the build base, X-one
	Conn    platform.Conn
	Runner  *platform.Runner
	Out     io.Writer // progress; nil = discard
	Preview bool      // say what would be done, change nothing

	// CheckModes are the module check modes; empty = from Configuration.xml.
	CheckModes []string
}

// Paths of the state kept in <root>/.one (gitignored).
func (p *Project) oneDir(parts ...string) string {
	return filepath.Join(append([]string{p.Root, ".one"}, parts...)...)
}

// LogDir is where the Designer logs of the project go.
func (p *Project) LogDir() string { return p.oneDir("logs") }

// Repo is the project's git repository.
func (p *Project) Repo() *git.Repo { return git.Open(p.Root) }

// Check fails unless Root holds a configuration dump.
func (p *Project) Check() error {
	if _, err := os.Stat(filepath.Join(p.Root, "Configuration.xml")); err != nil {
		return config.NotFound("нет Configuration.xml в %s: это не XML-выгрузка 1С", p.Root)
	}
	return nil
}

// Lock keeps two runs of one off one project: they would load into the
// same base and rewrite the same state. The lock is released by unlock.
func (p *Project) Lock() (unlock func(), err error) {
	if p.Preview {
		return func() {}, nil
	}
	l, err := lock.TryAcquire(p.oneDir("lock"))
	if errors.Is(err, lock.ErrLocked) {
		return nil, config.Refused("с проектом %s уже работает другой запуск one (%s)",
			p.Name, p.oneDir("lock"))
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = l.Unlock() }, nil
}

// Say reports a step of the work.
func (p *Project) Say(format string, args ...any) {
	if p.Out != nil {
		_, _ = fmt.Fprintf(p.Out, platform.Step(p.Preview)+format+"\n", args...)
	}
}

// planSay is Say of a plan alone: the work itself is told in other words.
func (p *Project) planSay(format string, args ...any) {
	if p.Preview {
		p.Say(format, args...)
	}
}

// Short is a path for a person, from the folder of the project or from ~.
func (p *Project) Short(path string) string { return config.ShortPath(p.Root, path) }

// Line is a detail under a step.
func (p *Project) Line(format string, args ...any) {
	if p.Out != nil {
		_, _ = fmt.Fprintf(p.Out, "    "+format+"\n", args...)
	}
}

// configPath matches the files of a configuration, relative to the root:
// Configuration.xml and everything in the metadata folders (Catalogs/,
// CommonModules/, Ext/, ...), which start with a capital letter. README,
// dot files and the service ConfigDumpInfo.xml are not configuration.
var configPath = regexp.MustCompile(`^(Configuration\.xml|[A-Z][^/]*/.+)$`)

// IsConfigPath reports whether rel (with /) is a configuration file.
func IsConfigPath(rel string) bool { return configPath.MatchString(rel) }

// configFiles lists the configuration files under root, relative with /,
// in byte order. Dot files and folders are skipped at every depth.
func configFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); IsConfigPath(rel) {
			files = append(files, rel)
		}
		return nil
	})
	slices.Sort(files)
	return files, err
}

// ClearConfigFiles removes the configuration from root before a full dump:
// Configuration.xml, ConfigDumpInfo.xml and the metadata folders. .git,
// .env, README and the other files stay.
func ClearConfigFiles(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		n := e.Name()
		meta := e.IsDir() && n[0] >= 'A' && n[0] <= 'Z'
		if n == "Configuration.xml" || n == "ConfigDumpInfo.xml" || meta {
			if err := os.RemoveAll(filepath.Join(root, n)); err != nil {
				return err
			}
		}
	}
	return nil
}

// winPath is a path as the Designer wants it in a list file.
func winPath(p string) string { return filepath.FromSlash(p) }

// writeList writes a -listFile for the Designer: UTF-8 with a BOM, CRLF.
func writeList(path string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return platform.WriteList(path, lines, 0o644)
}

// Dirty lists the uncommitted changes of the configuration.
func (p *Project) Dirty(ctx context.Context, pathspecs ...string) ([]string, error) {
	if !git.IsRepo(p.Root) {
		return nil, nil
	}
	return p.Repo().Status(ctx, pathspecs...)
}

func firstLines(lines []string, n int) string {
	if len(lines) > n {
		lines = append(lines[:n:n], fmt.Sprintf("... и еще %d", len(lines)-n))
	}
	return "    " + strings.Join(lines, "\n    ")
}
