// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/one/git"
)

// The snapshot of the base is what the base really holds, as files: its
// main configuration dumped into .one\base\files, after the first time
// only the objects whose versions changed (-update, by the ConfigDumpInfo.xml
// of the snapshot), hashed in a private object store like the snapshot of
// prod. A deploy loads what differs between it and the working tree, so a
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
	if data, err := os.ReadFile(target); err != nil || !strings.EqualFold(strings.TrimSpace(string(data)), p.Target()) {
		// Another base, or none yet: a snapshot of its own from scratch.
		if err := os.RemoveAll(p.snapDir()); err != nil {
			return "", "", err
		}
	}
	files := p.snapDir("files")
	dump := []string{"/DumpConfigToFiles", files, "-Format", "Hierarchical"}
	if _, err := os.Stat(filepath.Join(files, "ConfigDumpInfo.xml")); err == nil {
		dump = append(dump, "-update", "-force")
		p.Say("Что в %s на самом деле: выгрузка объектов, изменённых с прошлого раза", p.Base.Name)
	} else {
		p.Say("Что в %s на самом деле: выгрузка в %s — первый раз полная, дальше только изменённых объектов",
			p.Base.Name, p.snapDir())
	}
	if err := os.MkdirAll(p.snapDir("objects"), 0o755); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(target, []byte(p.Target()+"\n"), 0o644); err != nil {
		return "", "", err
	}
	if _, err := p.Runner.Designer(ctx, p.Conn, "base-dump", dump...); err != nil {
		// A dump broken halfway is no snapshot: the next one starts over.
		_ = os.RemoveAll(files)
		return "", "", fmt.Errorf("база %s не выгружена в снимок: %w. Конфигуратор базы должен быть закрыт",
			p.Base.Name, err)
	}
	for _, t := range []struct {
		dir, index string
		tree       *string
	}{{files, "index", &base}, {p.Root, "work.index", &work}} {
		s := p.snap(t.dir, t.index)
		if _, err := s.Run(ctx, "add", "-A", "--", ".", ":(exclude)ConfigDumpInfo.xml"); err != nil {
			return "", "", err
		}
		out, err := s.Run(ctx, "write-tree")
		if err != nil {
			return "", "", err
		}
		*t.tree = strings.TrimSpace(out)
	}
	return base, work, nil
}

// diff is how the base differs from the working tree.
type diff struct {
	load  []string // files to load: changed in the tree, or what the base lacks of git
	old   []string // of load, those the base has older (or none) while the file did not change
	edits []string // edits made in the base itself: a version git never had, or a file only there
	gone  string   // a file deleted from the tree since the last sync that the base still has
}

// classify sorts the files that differ between the trees base and work. A
// file is loaded when it changed since the last sync (at; zero: there is
// none), or when the base has a version git had before or lacks it. Order
// only differences are noise. What is left is an edit in the base.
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
		case OrderOnly(ctx, s, b, w):
		case w == "":
			if _, found := slices.BinarySearch(saved, f); found && d.gone == "" {
				d.gone = f
			} else if !found {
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
	at, ok := p.state().valid(p.Target())
	var saved []string
	if ok {
		if saved, err = p.state().saved(); err != nil {
			return nil, err
		}
	} else {
		at = time.Time{}
	}
	d, err := p.classify(ctx, p.snap(p.Root, "work.index"), base, work, at, saved)
	if err != nil {
		return nil, err
	}
	if len(d.edits) > 0 && !overwrite {
		return nil, refused("в %s правки, которых нет ни в рабочем дереве, ни в git (файлов: %d):\n%s\n"+
			"нужны — one cfg export и коммит; не нужны — one deploy --overwrite",
			p.Base.Name, len(d.edits), firstLines(d.edits, 20))
	}
	if len(d.old) > 0 {
		p.Say("%s менялась мимо one: в ней нет того, что есть в git (файлов: %d) — загружаю из рабочего дерева",
			p.Base.Name, len(d.old))
		if p.Out != nil {
			_, _ = fmt.Fprintln(p.Out, firstLines(d.old, 20))
		}
	}
	if d.gone != "" {
		return &Plan{Full: "удалены файлы, например " + d.gone, fact: true}, nil
	}
	for _, f := range d.edits { // overwrite
		if !slices.Contains(d.load, f) {
			if _, err := os.Stat(filepath.Join(p.Root, filepath.FromSlash(f))); err != nil {
				return &Plan{Full: "в базе есть файлы, которых нет в рабочем дереве, например " + f, fact: true}, nil
			}
			d.load = append(d.load, f)
		}
	}
	files, err := ConfigFiles(p.Root)
	if err != nil {
		return nil, err
	}
	slices.Sort(d.load)
	pl := p.planOf(d.load, files)
	pl.fact = true
	return pl, nil
}
