// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/assanoff/one/git"
)

// The snapshot of the base is what the base really holds, as files: its
// main configuration dumped into .one\base\files, after the first time
// only the objects whose versions changed (Dump), hashed in a private object
// store like the snapshot of prod. A deploy loads what differs between it and the working tree, so a
// .cf or a .dt loaded into the base past one, or an edit in its Designer,
// is seen: the stamp of the state knows only what one did.

func (p *Project) snapDir(parts ...string) string {
	return p.oneDir(append([]string{"base"}, parts...)...)
}

// snap is git over a tree, with the private index and the object store of
// the snapshot; the repository's own objects are read through them.
func (p *Project) snap(tree, index string) *git.Repo {
	return p.Repo().Snapshot(tree, p.snapDir(index), p.snapDir("objects"))
}

// trees dumps the base into the snapshot and returns the tree of the base
// and the tree of the working tree, ConfigDumpInfo.xml left out of both.
func (p *Project) trees(ctx context.Context) (base, work string, err error) {
	target := p.snapDir("target.txt")
	if !isTarget(target, p.Target()) {
		// Another base, or none yet: a snapshot of its own from scratch.
		if err := os.RemoveAll(p.snapDir()); err != nil {
			return "", "", err
		}
	}
	files := p.snapDir("files")
	step := "base-dump"
	if _, err := os.Stat(filepath.Join(files, dumpInfoName)); err != nil {
		step = "base-dump-full"
	}
	if err := os.MkdirAll(p.snapDir("objects"), 0o755); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(target, []byte(p.Target()+"\n"), 0o644); err != nil {
		return "", "", err
	}
	if err := Dump(ctx, p.Runner, p.Conn, step, files); err != nil {
		// A dump broken halfway is no snapshot: the next one starts over.
		_ = os.RemoveAll(files)
		return "", "", fmt.Errorf("база %s не сверена с файлами: %w. Если она открыта в Конфигураторе, закройте его",
			p.Base.Name, err)
	}
	if base, err = WriteTree(ctx, p.snap(files, "index")); err != nil {
		return "", "", err
	}
	if work, err = WriteTree(ctx, p.snap(p.Root, "work.index")); err != nil {
		return "", "", err
	}
	return base, work, nil
}

// KeepSnapshot makes the tree, which has just been dumped whole from the
// base, the snapshot of the base too: the first comparison then asks the base
// only for what has changed since, not for everything again. Without the
// versions of a dump there is nothing to go by, and none is kept.
func (p *Project) KeepSnapshot() error {
	if _, err := os.Stat(filepath.Join(p.Root, dumpInfoName)); err != nil {
		return nil //nolint:nilerr // the first comparison makes one
	}
	files, err := configFiles(p.Root)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(p.snapDir()); err != nil {
		return err
	}
	if err := copyFiles(p.snapDir("files"), p.Root, files); err != nil {
		return errors.Join(err, os.RemoveAll(p.snapDir()))
	}
	if err := os.WriteFile(p.snapDir("target.txt"), []byte(p.Target()+"\n"), 0o644); err != nil {
		return err
	}
	// The last: without the versions it is no snapshot (Dump).
	return copyFiles(p.snapDir("files"), p.Root, []string{dumpInfoName})
}

// copyFiles copies the files, relative with /, from one folder to another.
func copyFiles(to, from string, files []string) error {
	return inParallel(files, func(f string) error {
		f = filepath.FromSlash(f)
		return copyFile(filepath.Join(to, f), filepath.Join(from, f))
	})
}

func copyFile(to, from string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o644)
}

// diff is how the base differs from the working tree.
type diff struct {
	load  []string // files to load: changed in the tree, or what the base lacks of git
	old   []string // of load, those the base has older (or none) while the file did not change
	edits []string // edits made in the base itself: a version git never had, or a file only there
	gone  []string // files deleted from the tree since the last sync that the base still has
	lines []string // modules the tree has with other line ends and nothing else (lines.go)
}

// classify sorts the files that differ between the trees base and work. A
// file is loaded when it changed since the last sync (at; zero: there is
// none), or when the base has a version git had before or lacks it. The
// noise of a dump is no difference, and neither are line ends. What is left
// is an edit in the base.
func (p *Project) classify(ctx context.Context, s *git.Repo, base, work string, at time.Time, saved []string) (*diff, error) {
	paths, err := ConfigDiff(ctx, s, base, work)
	if err != nil || len(paths) == 0 {
		return &diff{}, err
	}
	bb, err := LsTree(ctx, s, base)
	if err != nil {
		return nil, err
	}
	wb, err := LsTree(ctx, s, work)
	if err != nil {
		return nil, err
	}
	d := &diff{}
	for _, f := range paths {
		b, w := bb[f], wb[f]
		switch {
		case Noise(ctx, s, f, b, w):
		case unended(ctx, s, f, b, w):
			d.lines = append(d.lines, f)
		case w == "":
			if _, found := slices.BinarySearch(saved, f); found {
				d.gone = append(d.gone, f)
			} else {
				d.edits = append(d.edits, f)
			}
		case at.IsZero() || p.changedSince(f, at):
			d.load = append(d.load, f)
		case b == "":
			d.load, d.old = append(d.load, f), append(d.old, f)
		default:
			v, err := OlderVersion(ctx, s, f, b)
			if err != nil {
				return nil, err
			}
			if v != "" {
				d.load, d.old = append(d.load, f), append(d.old, f)
			} else {
				d.edits = append(d.edits, f)
			}
		}
	}
	return d, nil
}

func (p *Project) changedSince(f string, at time.Time) bool {
	st, err := os.Stat(filepath.Join(p.Root, filepath.FromSlash(f)))
	return err != nil || st.ModTime().After(at)
}

// planByFact is the load of what the base differs in from the working
// tree. Edits made in the base itself are refused, unless overwrite: a load
// would lose them, and they may be someone's work not yet exported.
func (p *Project) planByFact(ctx context.Context, overwrite bool) (*Plan, error) {
	base, work, err := p.trees(ctx)
	if err != nil {
		return nil, err
	}
	if empty, err := noObjects(p.snapDir("files")); err != nil {
		return nil, err
	} else if empty {
		return &Plan{Full: "в базе " + p.Base.Name + " еще нет конфигурации", fact: true}, nil
	}
	at, ok := p.state().valid(p.Target())
	var saved []string
	if ok {
		if saved, err = p.state().saved(); err != nil {
			return nil, err
		}
	}
	d, err := p.classify(ctx, p.snap(p.Root, "work.index"), base, work, at, saved)
	if err != nil {
		return nil, err
	}
	if len(d.edits) > 0 && !overwrite {
		return nil, refused("в %s правки, которых нет ни в рабочем дереве, ни в git (файлов: %d):\n%s\n"+
			"если они нужны: one cfg export и коммит; если не нужны: one load --overwrite",
			p.Base.Name, len(d.edits), firstLines(d.edits, 20))
	}
	if len(d.old) > 0 {
		p.Say("%s менялась мимо one: в ней нет того, что есть в git (файлов: %d); загружаю из файлов проекта",
			p.Base.Name, len(d.old))
		if p.Out != nil {
			_, _ = fmt.Fprintln(p.Out, firstLines(d.old, 20))
		}
	}
	files, err := configFiles(p.Root)
	if err != nil {
		return nil, err
	}
	extra := missing(d.edits, files) // of edits here, which overwrite loses
	for _, f := range d.edits {
		if !slices.Contains(extra, f) {
			d.load = append(d.load, f)
		}
	}
	slices.Sort(d.load)
	pl := p.planOf(d.load, slices.Concat(d.gone, extra), files)
	// With changes open in git the load brings that too, or the platform says no.
	if !pl.Empty() && Locked(p.snapDir("files")) && Locked(p.Root) {
		return nil, refused("%s на поддержке поставщика, изменения закрыты: платформа не загрузит ни одной правки.\n"+
			"Правки уберите (git stash) и откройте изменения: %s. Потом git stash pop и one load", p.Base.Name, OpenSupport)
	}
	pl.fact, pl.LineEnds = true, d.lines
	return pl, nil
}
