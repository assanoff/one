// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// Report is how prod differs from git.
type Report struct {
	Project    string    `json:"project"`
	CF         string    `json:"cf"`
	CFDate     string    `json:"cf_date"`
	Agent      string    `json:"agent,omitempty"` // the agent that dumped the .cf from the base; "" for a file
	Checked    time.Time `json:"checked_at"`
	Base       string    `json:"base"`         // the commit closest to prod: "<hash> <date> <subject>"
	BaseIsHead bool      `json:"base_is_head"` // nothing of ours waits for a release

	Prod      []string `json:"prod"`      // edits of prod that git does not have
	Old       []Old    `json:"old"`       // prod has an older version from git: our edit is lost there or has not come yet
	Conflicts []string `json:"conflicts"` // edited both here and on prod
	Merged    []string `json:"merged"`    // edits of prod with no line git does not have: put together here by hand
	Ours      []string `json:"ours"`      // ours, not on prod yet
	Noise     []string `json:"noise"`     // the same in other words
	Diff      string   `json:"diff,omitempty"`

	// Reordered: the configuration lists its objects in another order than
	// git, which is no edit (Job.AnyOrder).
	Reordered bool `json:"reordered,omitempty"`

	// Narrowed are the files of Ours that are roles one push delivered without
	// a part of their rights, told to (--drop-rights).
	Narrowed []string `json:"narrowed,omitempty"`

	// Unaccepted is what of prod is in no part above: the changes in its main
	// configuration that wait for F7. one diff and one pull ask the agent;
	// nil: not asked or not answered.
	Unaccepted *platform.Comparison `json:"unaccepted,omitempty"`

	// Deleted are the files of Prod and Conflicts that were deleted there.
	Deleted []string `json:"deleted,omitempty"`

	// Unsure are the files of Ours the base does not have, and whether it had
	// them once is not known: they are not delivered yet or deleted there
	// before one looked.
	Unsure []string `json:"unsure,omitempty"`

	over  map[string]string // the commits with the versions the edits of Conflicts and Merged were made over
	asked bool              // some of Noise the Designer called the same
	root  []byte            // Configuration.xml with the edits of Prod in it, when it is not the base's own

	// Lost are the files of Prod and Conflicts a push would take away for
	// good; one push tells.
	Lost []string `json:"lost,omitempty"`
}

// Old is a file prod has in a version git had before.
type Old struct {
	Path   string `json:"path"`
	Commit string `json:"commit"` // "<hash> <date> <subject>" of that version
}

// Same reports that prod has what git has, the noise aside.
func (r *Report) Same() bool {
	return len(r.Prod)+len(r.Old)+len(r.Conflicts)+len(r.Merged)+len(r.Ours) == 0
}

// Pull compares the project with prod: the .cf is loaded into a scratch
// base, .one/prod/base, dumped into .one/prod/files (only the changed
// objects on a second run) and hashed in a private object store. With
// apply, prod's edits are carried into the working tree and X-one, without
// a commit. With --preview the report is made only from a snapshot of the
// same .cf file (the comparison only reads), and apply only says what it
// would do.
func Pull(ctx context.Context, j *Job, apply bool) (*Report, error) {
	p := j.P
	if j.Exact {
		p.Say("Сверка %s с git", j.subject().Of)
	} else {
		p.Say("%s: сверка %s с git (%s)", p.Name, j.subject().Of, j.Src.where())
	}
	if err := p.Check(); err != nil {
		return nil, err
	}
	if !j.Exact { // before a new snapshot takes the place of the last one
		was, err := j.recall()
		if err != nil {
			return nil, err
		}
		j.was = was
	}
	st, reused, err := j.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if p.Preview && !reused {
		p.Say("Отчета с -n нет: его дает выгрузка .cf, она не выполнялась")
		if apply {
			p.Say("Затем правки прода переносятся в файлы проекта и в %s, без коммита; какие, скажет one diff", p.Base.Name)
		}
		return nil, nil
	}
	r, err := j.compare(ctx)
	if err != nil {
		return nil, err
	}
	r.Project, r.CF, r.CFDate, r.Checked = p.Name, st.Name, st.Date, time.Now().Truncate(time.Second)
	if j.Src.Dump != nil {
		r.Agent = j.Src.Dump.Agent
	}
	if !p.Preview && !j.NoReport {
		if err := j.saveReport(r); err != nil {
			return nil, err
		}
	}
	if apply {
		if err := j.apply(ctx, r); err != nil {
			return r, err
		}
	}
	return r, nil
}

// rootFile is the file of the configuration itself, with the list of its
// objects.
const rootFile = "Configuration.xml"

func (j *Job) snap() *git.Repo {
	return j.P.Repo().Snapshot(j.dir("files"), j.dir("index"), j.dir("objects"))
}

// snapshot makes .one/prod/files and the tree of it, unless the .cf is the
// one of the last snapshot: a file by its time, a base's dump by its hash. It
// returns what the .cf is and whether the last snapshot is used.
func (j *Job) snapshot(ctx context.Context) (stamp, bool, error) {
	p := j.P
	old, ok := j.readStamp()
	_, errCfg := os.Stat(j.dir("files", "Configuration.xml"))
	_, errTree := os.Stat(j.dir("tree"))
	ok = ok && errCfg == nil && errTree == nil
	if ok && j.Src.Dump == nil {
		same, err := j.unchanged(old)
		if err != nil {
			return stamp{}, false, err
		}
		if same {
			p.Say("%s не менялся с прошлой сверки (%s)", j.Src.Name(), old.Date)
			if old.Mod.IsZero() && !p.Preview {
				// An older snapshot with no cf.stat: remember the size and time
				// from now on.
				st, err := os.Stat(j.Src.Path)
				if err != nil {
					return stamp{}, false, err
				}
				old.Size, old.Mod = st.Size(), st.ModTime()
				if err := j.writeStamp(old); err != nil {
					return stamp{}, false, err
				}
			}
			return old, true, nil
		}
	}
	cf, st, err := j.fetch(ctx)
	if err != nil {
		return stamp{}, false, err
	}
	if ok && st.SHA1 == old.SHA1 {
		if !j.Exact {
			p.Say("Конфигурация %s та же, что в прошлой сверке", j.subject().Of)
		}
		return st, true, j.writeStamp(st)
	}
	conn := j.scratch()
	if err := j.loadBase(ctx, conn, cf, st.SHA1); err != nil {
		return stamp{}, false, err
	}
	if err := p.CatchUp(ctx, conn, "prod-dump", j.Files(), ""); err != nil {
		return stamp{}, false, err
	}
	dump, _ := project.DumpToFiles(j.Files())
	if _, err := p.Runner.Designer(ctx, conn, "prod-dump", dump...); err != nil {
		return stamp{}, false, fmt.Errorf("конфигурация %s не выгружена в %s: %w", j.subject().Of, j.Files(), err)
	}
	if p.Preview {
		return st, false, nil
	}
	if err := os.Remove(j.dir("index")); err != nil && !os.IsNotExist(err) {
		return stamp{}, false, err
	}
	if err := os.MkdirAll(j.dir("objects"), 0o755); err != nil {
		return stamp{}, false, err
	}
	tree, err := project.WriteTree(ctx, j.snap())
	if err != nil {
		return stamp{}, false, err
	}
	if err := fileflow.ReplaceBytes(j.dir("tree"), []byte(tree+"\n"), 0o644); err != nil {
		return stamp{}, false, err
	}
	return st, false, j.writeStamp(st)
}

// compare classifies how the snapshot differs from the commits. The base is
// the commit of the last 40 closest to prod: the last one released. What
// differs by its files but may be the same is asked about (words.go).
func (j *Job) compare(ctx context.Context) (*Report, error) {
	data, err := os.ReadFile(j.dir("tree"))
	if err != nil {
		return nil, err
	}
	c := &comparing{
		j: j, s: j.snap(), tree: strings.TrimSpace(string(data)),
		tried: map[string]bool{}, blobs: map[string]map[string]string{},
	}
	if c.known, err = j.readAnswers(); err != nil {
		return nil, err
	}
	if _, err = c.files(ctx, c.tree); err != nil {
		return nil, err
	}
	head, err := c.s.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	c.head = strings.TrimSpace(head)
	revs, err := c.s.Lines(ctx, "rev-list", "-n", "40", "HEAD")
	if err != nil {
		return nil, err
	}
	for _, rev := range revs {
		was, err := project.Changed(ctx, c.s, rev, c.tree)
		if err != nil {
			return nil, err
		}
		c.diffs = append(c.diffs, delta{rev: rev, paths: slices.Sorted(maps.Keys(was)), was: was})
		if len(was) == 0 {
			break
		}
	}
	if _, err = c.files(ctx, c.head); err != nil {
		return nil, err
	}
	if err := c.remember(ctx); err != nil {
		return nil, err
	}
	r, err := c.report(ctx)
	if err != nil {
		return nil, err
	}
	for !j.Exact {
		ask, err := c.unasked(ctx, slices.Concat(r.Prod, r.Conflicts, r.Merged))
		if err != nil {
			return nil, err
		}
		if len(ask) == 0 {
			break
		}
		if err := c.ask(ctx, ask); err != nil {
			return nil, err
		}
		if r, err = c.report(ctx); err != nil {
			return nil, err
		}
	}
	if err := c.note(ctx); err != nil {
		return nil, err
	}
	if len(r.Prod)+len(r.Conflicts)+len(r.Merged)+len(r.Old) > 0 && !j.P.Preview {
		diff, err := c.diff(ctx, r)
		if err != nil {
			return nil, err
		}
		r.Diff = j.patch()
		if err := fileflow.ReplaceBytes(r.Diff, diff, 0o644); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// diff is the patch of the edits of the base: from HEAD, and of a conflict
// from the version the edit was made over, or it would take ours away.
func (c *comparing) diff(ctx context.Context, r *Report) ([]byte, error) {
	tree := c.tree
	if r.root != nil {
		var err error
		if tree, err = c.withRoot(ctx, r.root); err != nil {
			return nil, err
		}
	}
	conflicts := slices.DeleteFunc(slices.Clone(r.Conflicts), func(path string) bool {
		return slices.Contains(r.Deleted, path)
	})
	edits := slices.DeleteFunc(slices.Concat(r.Prod, r.OldPaths(), r.Deleted), func(path string) bool {
		return slices.Contains(conflicts, path)
	})
	slices.Sort(edits)
	parts := []delta{{rev: c.head, paths: slices.Compact(edits)}}
	for _, path := range slices.Concat(conflicts, r.Merged) {
		rev := cmp.Or(r.over[path], c.base)
		i := slices.IndexFunc(parts[1:], func(p delta) bool { return p.rev == rev }) + 1
		if i == 0 {
			i, parts = len(parts), append(parts, delta{rev: rev})
		}
		parts[i].paths = append(parts[i].paths, path)
	}
	var patch []byte
	for _, part := range parts {
		if len(part.paths) == 0 {
			continue
		}
		diff, err := c.s.Bytes(ctx, append([]string{"diff", "--no-renames", part.rev, tree, "--"}, part.paths...)...)
		if err != nil {
			return nil, err
		}
		patch = append(patch, diff...)
	}
	return patch, nil
}

// withRoot is the tree of the snapshot with this Configuration.xml.
func (c *comparing) withRoot(ctx context.Context, text []byte) (string, error) {
	j := c.j
	file, index := j.dir("root.xml"), j.dir("root.index")
	defer os.Remove(file)  //nolint:errcheck // a scratch file
	defer os.Remove(index) //nolint:errcheck // a scratch file
	if err := os.WriteFile(file, text, 0o644); err != nil {
		return "", err
	}
	s := j.P.Repo().Snapshot(j.dir("files"), index, j.dir("objects"))
	blob, err := s.Run(ctx, "hash-object", "-w", "--no-filters", file)
	if err != nil {
		return "", err
	}
	if _, err := s.Run(ctx, "read-tree", c.tree); err != nil {
		return "", err
	}
	if _, err := s.Run(ctx, "update-index", "--cacheinfo", "100644,"+strings.TrimSpace(blob)+","+rootFile); err != nil {
		return "", err
	}
	tree, err := s.Run(ctx, "write-tree")
	return strings.TrimSpace(tree), err
}

// report sorts what differs, by the answers there are.
func (c *comparing) report(ctx context.Context) (*Report, error) {
	if err := c.pick(ctx); err != nil {
		return nil, err
	}
	j, s := c.j, c.s
	head, tree := c.blobs[c.head], c.blobs[c.tree]
	r := &Report{BaseIsHead: c.base == c.head, over: map[string]string{}}
	var err error
	if r.Base, err = s.Describe(ctx, c.base); err != nil {
		return nil, err
	}
	if r.Narrowed, err = j.narrowed(ctx, s, head, tree); err != nil {
		return nil, err
	}
	delivered := map[string]bool{} // what of ours is there, in other words
	for _, path := range c.prodDiff {
		if path == rootFile || c.absent(path) || slices.Contains(r.Narrowed, path) {
			continue
		}
		mine := slices.Contains(c.ours, path)
		if mine && tree[path] == head[path] {
			continue // delivered
		}
		if c.is(ctx, path, c.head) {
			delivered[path] = true
			r.Noise = append(r.Noise, path)
			r.asked = r.asked || c.known[pair(tree[path], head[path], path)]
			continue
		}
		if mine && c.is(ctx, path, c.base) {
			continue // not delivered
		}
		if err := c.edited(ctx, r, path, mine); err != nil {
			return nil, err
		}
	}
	for _, path := range c.ours {
		if path != rootFile && !c.absent(path) && tree[path] != head[path] && !delivered[path] &&
			!slices.Contains(slices.Concat(r.Prod, r.Conflicts, r.Merged, r.Narrowed), path) {
			r.Ours = append(r.Ours, path)
		}
	}
	if err := c.missing(ctx, r); err != nil {
		return nil, err
	}
	if err := c.root(ctx, r); err != nil {
		return nil, err
	}
	r.Ours = append(r.Ours, r.Narrowed...)
	return r, nil
}

// edited puts a file the base has in a version HEAD has not to the edits, to
// the conflicts, or to the versions git had before. mine: we changed it since
// the closest commit, so the base has another version than we had there.
func (c *comparing) edited(ctx context.Context, r *Report, path string, mine bool) error {
	blob, versions := c.blobs[c.tree][path], []string(nil)
	if !mine {
		versions = append(c.known.versions(blob, path), blob)
	}
	for _, b := range versions {
		old, err := project.OlderVersion(ctx, c.s, path, b)
		if err != nil {
			return err
		}
		if old != "" {
			r.Old = append(r.Old, Old{Path: path, Commit: old})
			return nil
		}
	}
	o := origin{ours: !mine}
	if !c.j.Exact && path != rootFile {
		var err error
		if o, err = c.origin(ctx, path); err != nil {
			return err
		}
	}
	r.over[path] = o.rev
	switch {
	case o.merged:
		r.Merged = append(r.Merged, path)
	case o.ours && (o.seen || !mine):
		r.Prod = append(r.Prod, path)
	default:
		r.Conflicts = append(r.Conflicts, path)
	}
	return nil
}

// narrowed are the files of the roles that differ from HEAD because one push
// left out of them, told to, the rights on what the base does not have: those
// of j.Lost, just delivered, and the ones delivered before. What came is
// remembered beside the snapshot: once the objects are in the base too, the
// role looks like one somebody took the rights out of.
func (j *Job) narrowed(ctx context.Context, s *git.Repo, head, tree map[string]string) ([]string, error) {
	file := j.dir("narrowed-roles.txt")
	data, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	known := strings.Split(strings.TrimSpace(string(data)), "\n")
	was := len(known)
	for _, l := range j.Lost {
		path := project.RightsPath(l.Role)
		line := tree[path] + " " + path
		if tree[path] == "" || head[path] == "" || slices.Contains(known, line) {
			continue
		}
		full, errA := s.Bytes(ctx, "cat-file", "blob", head[path])
		rights, errB := s.Bytes(ctx, "cat-file", "blob", tree[path])
		if err := errors.Join(errA, errB); err != nil {
			return nil, err
		}
		if project.Narrowed(l.Role, full, rights, j.Lost) {
			known = append(known, line)
		}
	}
	if len(known) > was {
		if err := fileflow.ReplaceBytes(file, []byte(strings.TrimSpace(strings.Join(known, "\n"))+"\n"), 0o644); err != nil {
			return nil, err
		}
	}
	var paths []string
	for _, line := range known {
		blob, path, _ := strings.Cut(line, " ")
		if path != "" && tree[path] == blob && head[path] != blob {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// Unknown are those of the paths, files the base differs in from git, whose
// version there git never had: what a .cf loaded over it would take away for
// good. An older version from git is no loss, whatever was changed here
// since, nor is one written in other words. Of the files the base does not
// have only those deleted there are asked about, and git cannot bring that
// back.
func (j *Job) Unknown(ctx context.Context, paths []string) ([]string, error) {
	data, err := os.ReadFile(j.dir("tree"))
	if err != nil {
		return nil, err
	}
	s := j.snap()
	blobs, errB := project.LsTree(ctx, s, strings.TrimSpace(string(data)))
	known, errK := j.readAnswers()
	if err := errors.Join(errB, errK); err != nil {
		return nil, err
	}
	var unknown []string
	for _, path := range paths {
		had, err := project.Had(ctx, s, path, blobs[path])
		if err != nil {
			return nil, err
		}
		if !had && len(known.versions(blobs[path], path)) == 0 {
			unknown = append(unknown, path)
		}
	}
	return unknown, nil
}

// Edited are the edits of Prod but the files deleted there, and those.
func (r *Report) Edited() (edited, deleted []string) {
	for _, path := range r.Prod {
		if slices.Contains(r.Deleted, path) {
			deleted = append(deleted, path)
		} else {
			edited = append(edited, path)
		}
	}
	return edited, deleted
}

// OldPaths are the paths of r.Old.
func (r *Report) OldPaths() []string {
	old := r.Old
	paths := make([]string, len(old))
	for i, o := range old {
		paths[i] = o.Path
	}
	return paths
}

// saveReport keeps the report for one status.
func (j *Job) saveReport(r *Report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return fileflow.ReplaceBytes(j.dir("report.json"), append(data, '\n'), 0o644)
}

// LastReport is the report of the last comparison of the project in root with
// prod: of one diff, one pull or one push before it delivered.
func LastReport(root string) (*Report, error) {
	file := filepath.Join(stateDir(root), "report.json")
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	r := &Report{}
	if err := json.Unmarshal(data, r); err != nil {
		return nil, err
	}
	if r.Checked.IsZero() { // made before the report had the time
		if st, err := os.Stat(file); err == nil {
			r.Checked = st.ModTime().Truncate(time.Second)
		}
	}
	return r, nil
}

// apply carries prod's edits into the working tree and X-one, without a
// commit. With nothing of ours unreleased and nothing lost, the prod .cf is
// loaded into X-one and dumped into the project: an exact copy of prod. Not
// when it has objects in the words of a merge: they would come as changes.
// Otherwise the prod files (but the old versions) are put over the working
// tree and deployed.
func (j *Job) apply(ctx context.Context, r *Report) error {
	p := j.P
	if len(r.Conflicts) > 0 {
		return config.Refused("правки прода не перенесены, есть конфликты (%d), эти файлы правили и у нас, и на проде:\n    %s\n"+
			"правки прода: %s\nнужны обе правки: перенесите правку прода из патча в файл руками и закоммитьте; "+
			"если наша версия на проде уже была и там правили ее, возьмите из патча правку прода вместо нашей",
			len(r.Conflicts), strings.Join(r.Conflicts, "\n    "), j.patch())
	}
	if len(r.Prod) == 0 {
		return nil
	}
	dirty, err := p.Dirty(ctx, ".", ":(exclude)ConfigDumpInfo.xml")
	if err != nil {
		return err
	}
	if len(dirty) > 0 {
		return config.Refused("правки прода не перенесены, есть незакоммиченные изменения, закоммитьте или уберите их:\n    %s",
			strings.Join(dirty, "\n    "))
	}
	if len(r.Ours)+len(r.Old)+len(r.Merged) == 0 && !r.asked {
		p.Say("Невыпущенного у нас нет: %s и файлы станут как на проде", p.Base.Name)
		if err := p.LoadCfg(ctx, j.CF(), true); err != nil {
			return err
		}
		if err := p.Export(ctx, project.ExportOptions{Full: true, Overwrite: true}); err != nil {
			return err
		}
	} else {
		p.Say("Файлы прода (%d) заменяют файлы проекта; старые версии с прода (%d) и файлы, "+
			"правки которых уже в git (%d), не берутся", len(r.Prod), len(r.Old), len(r.Merged))
		if p.Preview {
			for _, path := range r.Prod {
				if slices.Contains(r.Deleted, path) {
					path += ": удалить"
				}
				p.Line("    %s", path)
			}
			p.Say("Затем загрузка этих объектов в %s, как в one load, и обновление конфигурации базы данных", p.Base.Name)
			return nil
		}
		if err := j.put(r); err != nil {
			return err
		}
		// Old prod bases carry hundreds of old module check errors: the check
		// would stop before the database update (run one cfg check yourself).
		if _, err := p.Deploy(ctx, project.DeployOptions{UpdateDB: true, NoCheck: true}); err != nil {
			return err
		}
	}
	return nil
}

// put lays the edits of prod over the working tree and takes away what was
// deleted there.
func (j *Job) put(r *Report) error {
	for _, path := range r.Prod {
		dst := filepath.Join(j.P.Root, filepath.FromSlash(path))
		if slices.Contains(r.Deleted, path) {
			if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		text := r.root
		if path != rootFile || text == nil {
			var err error
			if text, err = os.ReadFile(filepath.Join(j.Files(), filepath.FromSlash(path))); err != nil {
				return err
			}
		}
		if err := fileflow.ReplaceBytes(dst, text, 0o644); err != nil {
			return err
		}
	}
	return nil
}
