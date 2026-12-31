// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bufio"
	"os"
	"path/filepath"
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

// left is the mark of a step a load has left to do in the base: the file is
// there until the step is done.
func (p *Project) left(step string) string {
	return p.oneDir("state", p.Base.Name+"."+step)
}

func (p *Project) isLeft(step string) bool {
	return p.Root != "" && fileflow.Exists(p.left(step))
}

// setLeft keeps whether the step is left to do in the base.
func (p *Project) setLeft(step string, left bool) error {
	switch {
	case p.Preview || p.Root == "" || p.isLeft(step) == left:
		return nil
	case !left:
		return os.Remove(p.left(step))
	}
	if err := os.MkdirAll(p.state().dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(p.left(step), nil, 0o644)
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
