// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/fileflow"
)

// state is what one remembers of the last time the files and the base
// matched: when (the stamp), which files there were, and which base it was.
// A file changed after the stamp is a change to load.
type state struct {
	dir string
}

func (p *Project) state() state { return state{dir: p.oneDir("state")} }

func (s state) stamp() string {
	return filepath.Join(s.dir, "last-sync.stamp")
}

func (s state) files() string  { return filepath.Join(s.dir, "files.txt") }
func (s state) target() string { return filepath.Join(s.dir, "target.txt") }

// left are the steps a load has left to do, a line each with its base:
// "check File=C:\1C\bases\shop-one".
func (s state) left() string { return filepath.Join(s.dir, "left.txt") }

// The steps after a load.
const (
	stepCheck    = "check"     // of the modules, to pass
	stepUpdateDB = "update-db" // of the database
)

// Target is the key that ties the state to a base: File=<folder> or
// Srvr=<server>;Ref=<name>.
func (p *Project) Target() string {
	if p.Base.File != "" {
		return "File=" + filepath.Clean(p.Base.File)
	}
	return "Srvr=" + p.Base.Server + ";Ref=" + p.Base.Ref
}

// valid reports whether the saved state belongs to target, and its time.
func (s state) valid(target string) (time.Time, bool) {
	st, err := os.Stat(s.stamp())
	if err != nil {
		return time.Time{}, false
	}
	if _, err := os.Stat(s.files()); err != nil {
		return time.Time{}, false
	}
	if !isTarget(s.target(), target) {
		return time.Time{}, false
	}
	return st.ModTime(), true
}

// isTarget reports whether the file names target, the base a state or a
// snapshot belongs to.
func isTarget(file, target string) bool {
	data, err := os.ReadFile(file)
	return err == nil && strings.EqualFold(strings.TrimSpace(string(data)), target)
}

// saved are the files of the last sync.
func (s state) saved() ([]string, error) {
	f, err := os.Open(s.files())
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read only
	var files []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if l := strings.TrimSuffix(sc.Text(), "\r"); l != "" {
			files = append(files, l)
		}
	}
	return files, sc.Err()
}

// SaveState remembers that the files of the project and the base match now.
func (p *Project) SaveState() error {
	if p.Preview {
		return nil
	}
	s := p.state()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	files, err := configFiles(p.Root)
	if err != nil {
		return err
	}
	list := strings.Join(files, "\n")
	if list != "" {
		list += "\n"
	}
	if err := os.WriteFile(s.files(), []byte(list), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(s.target(), []byte(p.Target()+"\n"), 0o644); err != nil {
		return err
	}
	// The versions of the base kept before: the run that saves the state
	// keeps its own after it (dumpinfo.go), or the tree's are the base's.
	if err := os.Remove(s.dumpInfo()); err != nil && !os.IsNotExist(err) {
		return err
	}
	now := time.Now()
	if err := os.WriteFile(s.stamp(), nil, 0o644); err != nil {
		return err
	}
	return os.Chtimes(s.stamp(), now, now)
}

// DBBehind reports whether one has loaded a configuration into the base and
// not updated its database since. An update made past one it does not know of.
func (p *Project) DBBehind() bool { return p.isLeft(stepUpdateDB) }

// Unchecked reports whether the modules of the base have not passed a check
// since a deploy loaded them, or failed the last one.
func (p *Project) Unchecked() bool { return p.isLeft(stepCheck) }

func (p *Project) isLeft(step string) bool {
	lines, _ := p.stepsLeft()
	return slices.ContainsFunc(lines, p.lineOf(step))
}

// lineOf picks the line of the step in the file left.
func (p *Project) lineOf(step string) func(string) bool {
	return func(l string) bool {
		return strings.EqualFold(l, step+" "+p.Target())
	}
}

// stepsLeft are the lines of the file left, none when there is no file.
func (p *Project) stepsLeft() ([]string, error) {
	if p.Root == "" {
		return nil, nil
	}
	data, err := os.ReadFile(p.state().left())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return strings.FieldsFunc(string(data), func(r rune) bool {
		return r == '\n' || r == '\r'
	}), nil
}

// setLeft keeps whether the step is left to do in the base.
func (p *Project) setLeft(step string, left bool) error {
	if p.Preview || p.Root == "" || p.isLeft(step) == left {
		return nil
	}
	lines, err := p.stepsLeft()
	if err != nil {
		return err
	}
	if left {
		lines = append(lines, step+" "+p.Target())
	} else {
		lines = slices.DeleteFunc(lines, p.lineOf(step))
	}
	if err := os.MkdirAll(p.state().dir, 0o755); err != nil {
		return err
	}
	return fileflow.ReplaceBytes(p.state().left(), []byte(strings.Join(lines, "\n")), 0o644)
}

// ForgetState drops the state: the base no longer matches the files (a .cf
// was loaded into it), so the next deploy loads everything. A check that has
// not passed is still to pass.
func (p *Project) ForgetState() error {
	if p.Preview {
		return nil
	}
	for _, f := range []string{p.state().target(), p.state().dumpInfo()} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return p.setLeft(stepUpdateDB, false)
}
