// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"
)

// The tree's ConfigDumpInfo.xml holds the versions of the objects of the
// base as they were at the dump the commit came from. A load changes the
// versions of what it loads: written into the tree they would leave it
// dirty with nothing to commit, and release refuses a tree that is not
// clean. So the versions of the base after a load live in .one\state, and
// the tree's file stays as it was: a load and an incremental dump get the
// base's versions in the tree for the run of the Designer and give them
// back after it.

const dumpInfoName = "ConfigDumpInfo.xml"

func (s state) dumpInfo() string { return filepath.Join(s.dir, dumpInfoName) }

// BaseDumpInfo is the ConfigDumpInfo.xml with the versions of the base's
// objects, the one a dump compares the base with: the one
// in .one\state when the state is the base's, else the tree's.
func (p *Project) BaseDumpInfo() string {
	s := p.state()
	if _, err := os.Stat(s.dumpInfo()); err == nil {
		if _, ok := s.valid(p.Target()); ok {
			return s.dumpInfo()
		}
	}
	return filepath.Join(p.Root, dumpInfoName)
}

// ownDumpInfo is the tree's own ConfigDumpInfo.xml, to put back.
type ownDumpInfo struct {
	data []byte
	had  bool
}

// swapDumpInfo puts the versions of the base into the tree's
// ConfigDumpInfo.xml for a run of the Designer; it returns the tree's own.
func (p *Project) swapDumpInfo() (ownDumpInfo, error) {
	tree := filepath.Join(p.Root, dumpInfoName)
	var own ownDumpInfo
	data, err := os.ReadFile(tree)
	switch {
	case err == nil:
		own = ownDumpInfo{data: data, had: true}
	case !os.IsNotExist(err):
		return own, err
	}
	if base := p.BaseDumpInfo(); base != tree {
		data, err := os.ReadFile(base)
		if err != nil {
			return own, err
		}
		if err := fileflow.ReplaceBytes(tree, data, 0o644); err != nil {
			return own, err
		}
	}
	return own, nil
}

// putBackDumpInfo gives the tree its own ConfigDumpInfo.xml back.
func (p *Project) putBackDumpInfo(own ownDumpInfo) error {
	tree := filepath.Join(p.Root, dumpInfoName)
	if own.had {
		return fileflow.ReplaceBytes(tree, own.data, 0o644)
	}
	if err := os.Remove(tree); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// asideDumpInfo keeps the tree's ConfigDumpInfo.xml, the versions of the
// base after a run, in .one\state and gives the tree own instead. Call it
// after SaveState, which drops the one kept before.
func (p *Project) asideDumpInfo(own ownDumpInfo) error {
	data, err := os.ReadFile(filepath.Join(p.Root, dumpInfoName))
	switch {
	case err == nil:
		if err := os.MkdirAll(p.state().dir, 0o755); err != nil {
			return err
		}
		if err := fileflow.ReplaceBytes(p.state().dumpInfo(), data, 0o644); err != nil {
			return err
		}
	case !os.IsNotExist(err):
		return err
	}
	return p.putBackDumpInfo(own)
}

// settleDumpInfo follows a dump into the tree. When ConfigDumpInfo.xml is
// all that differs from the commit, the dump found nothing new: its
// versions go to .one\state and the tree gets the committed file back,
// clean. It reports whether it did.
func (p *Project) settleDumpInfo(ctx context.Context) (bool, error) {
	dirty, err := p.Dirty(ctx, ".", ":(exclude).*", ":(exclude)*.md")
	if err != nil || len(dirty) != 1 || !strings.HasSuffix(dirty[0], " "+dumpInfoName) {
		return false, err
	}
	committed, err := p.Repo().Bytes(ctx, "show", "HEAD:"+dumpInfoName)
	if err != nil {
		return false, nil //nolint:nilerr // not committed: nothing to give back
	}
	return true, p.asideDumpInfo(ownDumpInfo{data: committed, had: true})
}

// version is an entry of ConfigDumpInfo.xml, by its id: the name, and the
// version of what has files of its own. An attribute has none.
type version struct{ name, version string }

// readVersions reads the entries of a ConfigDumpInfo.xml, line by line: a big
// configuration has 140 thousand, 30 MB, and encoding/xml would take seconds
// for them, before every load. format is the version of the files, which a new
// platform may change.
func readVersions(file string) (all map[string]version, format string, err error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, "", err
	}
	defer f.Close() //nolint:errcheck // read only
	all = map[string]version{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if _, root, ok := strings.Cut(sc.Text(), "<ConfigDumpInfo "); ok {
			format = attr(root, "version")
		}
		for _, l := range strings.Split(sc.Text(), "<Metadata ")[1:] {
			l, _, _ = strings.Cut(l, ">")
			all[attr(l, "id")] = version{attr(l, "name"), attr(l, "configVersion")}
		}
	}
	return all, format, sc.Err()
}

// attr is an attribute of an XML element: names of 1C need no escapes.
func attr(element, name string) string {
	_, rest, _ := strings.Cut(" "+element, " "+name+`="`)
	value, _, _ := strings.Cut(rest, `"`)
	return value
}

// changedSince names what has got another version, or is new, since the
// ConfigDumpInfo.xml was. It cannot when something is gone or has another name,
// or the files have another format: listed is false then.
func changedSince(was, now string) (names []string, listed bool, err error) {
	old, format, err := readVersions(was)
	if err != nil {
		return nil, false, err
	}
	all, newFormat, err := readVersions(now)
	if err != nil || newFormat != format {
		return nil, false, err
	}
	for id, v := range old {
		if all[id].name != v.name {
			return nil, false, nil
		}
	}
	for id, v := range all {
		if v.version != old[id].version {
			names = append(names, v.name)
		}
	}
	slices.Sort(names)
	return names, true, nil
}
