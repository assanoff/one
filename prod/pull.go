// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	Agent      string    `json:"agent,omitempty"` // the agent that dumped the .cf from the base; "" – a file
	Checked    time.Time `json:"checked_at"`
	Base       string    `json:"base"`         // the commit closest to prod: "<hash> <date> <subject>"
	BaseIsHead bool      `json:"base_is_head"` // nothing of ours waits for a release

	Prod      []string `json:"prod"`      // edits of prod that git does not have
	Old       []Old    `json:"old"`       // prod has an older version from git: our edit is lost there
	Conflicts []string `json:"conflicts"` // edited both here and on prod
	Ours      []string `json:"ours"`      // ours, not on prod yet
	Noise     []string `json:"noise"`     // only the order of lines and indentation
	Diff      string   `json:"diff,omitempty"`

	// Reordered: the configuration lists its objects in another order than
	// git, which is no edit (Job.AnyOrder).
	Reordered bool `json:"reordered,omitempty"`

	// Narrowed are the files of Ours that are roles one push delivered without
	// a part of their rights, told to (--drop-rights).
	Narrowed []string `json:"narrowed,omitempty"`

	// Unaccepted is what of prod is in no part above: the changes in its main
	// configuration that wait for F7. one pull asks the agent; nil: not asked
	// or not answered.
	Unaccepted *platform.Comparison `json:"unaccepted,omitempty"`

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
	return len(r.Prod)+len(r.Old)+len(r.Conflicts)+len(r.Ours) == 0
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
	p.Say("%s: сверка %s с git (%s)", p.Name, j.subject().Of, j.Src.where())
	if err := p.Check(); err != nil {
		return nil, err
	}
	st, reused, err := j.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if p.Preview && !reused {
		p.Say("Отчёта в предпросмотре нет: его даёт выгрузка .cf, она не выполнялась")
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
			p.Say("%s не менялся с прошлой сверки (%s): сверяю по ней", j.Src.Name(), old.Date)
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
		p.Say("Конфигурация %s та же, что в прошлой сверке: сверяю по ней", j.subject().Of)
		return st, true, j.writeStamp(st)
	}
	base := j.dir("base")
	if _, err := j.createBase(ctx, base); err != nil {
		return stamp{}, false, err
	}
	conn := p.Conn
	conn.File, conn.Server, conn.Ref, conn.User, conn.Password = base, "", "", "", ""
	if _, err := p.Runner.Designer(ctx, conn, "prod-load", "/LoadCfg", cf); err != nil {
		return stamp{}, false, fmt.Errorf("конфигурация %s не загружена в %s: %w", j.subject().Of, base, err)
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
// the commit of the last 40 closest to prod: the last one released.
func (j *Job) compare(ctx context.Context) (*Report, error) {
	s := j.snap()
	data, err := os.ReadFile(j.dir("tree"))
	if err != nil {
		return nil, err
	}
	tree := strings.TrimSpace(string(data))
	head, err := s.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	head = strings.TrimSpace(head)
	revs, err := s.Lines(ctx, "rev-list", "-n", "40", "HEAD")
	if err != nil {
		return nil, err
	}
	var base string
	var prodDiff []string
	for _, rev := range revs {
		d, err := project.ConfigDiff(ctx, s, rev, tree)
		if err != nil {
			return nil, err
		}
		if base == "" || len(d) < len(prodDiff) {
			base, prodDiff = rev, d
		}
		if len(d) == 0 {
			break
		}
	}
	ours, err := project.ConfigDiff(ctx, s, base, head)
	if err != nil {
		return nil, err
	}
	blobs := map[string]map[string]string{}
	for _, rev := range []string{base, head, tree} {
		if blobs[rev], err = project.LsTree(ctx, s, rev); err != nil {
			return nil, err
		}
	}
	r := &Report{BaseIsHead: base == head}
	if r.Base, err = s.Describe(ctx, base); err != nil {
		return nil, err
	}
	if r.Narrowed, err = j.narrowed(ctx, s, blobs[head], blobs[tree]); err != nil {
		return nil, err
	}
	delivered := false // our Configuration.xml is there, in another order
	if j.AnyOrder {
		if delivered, err = project.Reordered(ctx, s, blobs[head][rootFile], blobs[tree][rootFile]); err != nil {
			return nil, err
		}
		was, err := project.Reordered(ctx, s, blobs[base][rootFile], blobs[tree][rootFile])
		if err != nil {
			return nil, err
		}
		r.Reordered = delivered || was
	}
	for _, path := range prodDiff {
		if path == rootFile && r.Reordered || slices.Contains(r.Narrowed, path) {
			continue
		}
		if !slices.Contains(ours, path) {
			if project.Noise(ctx, s, path, blobs[base][path], blobs[tree][path]) {
				r.Noise = append(r.Noise, path)
				continue
			}
			old, err := project.OlderVersion(ctx, s, path, blobs[tree][path])
			if err != nil {
				return nil, err
			}
			if old != "" {
				r.Old = append(r.Old, Old{Path: path, Commit: old})
			} else {
				r.Prod = append(r.Prod, path)
			}
			continue
		}
		// Edited by us after the base; prod has another version than ours.
		if blobs[tree][path] != blobs[head][path] {
			r.Conflicts = append(r.Conflicts, path)
		}
	}
	for _, path := range ours {
		if blobs[tree][path] != blobs[head][path] && !slices.Contains(r.Conflicts, path) &&
			!slices.Contains(r.Narrowed, path) && (path != rootFile || !delivered) {
			r.Ours = append(r.Ours, path)
		}
	}
	r.Ours = append(r.Ours, r.Narrowed...)
	if len(r.Prod)+len(r.Conflicts)+len(r.Old) > 0 {
		paths := slices.Concat(r.Prod, r.Conflicts, r.OldPaths())
		diff, err := s.Bytes(ctx, append([]string{"diff", "--no-renames", base, tree, "--"}, paths...)...)
		if err != nil {
			return nil, err
		}
		if !j.P.Preview {
			r.Diff = j.patch()
			if err := fileflow.ReplaceBytes(r.Diff, diff, 0o644); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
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
// since, nor is one written in other words. A file the base does not have is
// unknown: it was deleted there, or never delivered, and git cannot tell.
func (j *Job) Unknown(ctx context.Context, paths []string) ([]string, error) {
	data, err := os.ReadFile(j.dir("tree"))
	if err != nil {
		return nil, err
	}
	s := j.snap()
	blobs, err := project.LsTree(ctx, s, strings.TrimSpace(string(data)))
	if err != nil {
		return nil, err
	}
	var unknown []string
	for _, path := range paths {
		had, err := project.Had(ctx, s, path, blobs[path])
		if err != nil {
			return nil, err
		}
		if !had {
			unknown = append(unknown, path)
		}
	}
	return unknown, nil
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
// prod: of one pull, or of one push before it delivered.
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
// loaded into X-one and dumped into the project: an exact copy of prod.
// Otherwise the prod files (but the old versions) are put over the working
// tree and deployed.
func (j *Job) apply(ctx context.Context, r *Report) error {
	p := j.P
	if len(r.Prod) == 0 {
		p.Say("Переносить нечего: новых правок прода нет")
		return nil
	}
	if len(r.Conflicts) > 0 {
		return config.Refused("--apply: есть конфликты (%d) – разберите их по %s",
			len(r.Conflicts), j.patch())
	}
	dirty, err := p.Dirty(ctx, ".", ":(exclude)ConfigDumpInfo.xml")
	if err != nil {
		return err
	}
	if len(dirty) > 0 {
		return config.Refused("--apply: есть незакоммиченные изменения – закоммитьте или уберите их:\n    %s",
			strings.Join(dirty, "\n    "))
	}
	if len(r.Ours) == 0 && len(r.Old) == 0 {
		p.Say("Невыпущенного у нас нет: загружаю .cf прода в %s", p.Base.Name)
		if err := p.LoadCfg(ctx, j.CF(), true); err != nil {
			return err
		}
		if err := p.Export(ctx, project.ExportOptions{Full: true, Overwrite: true}); err != nil {
			return err
		}
	} else {
		p.Say("Кладу файлы прода (%d) поверх рабочего дерева; старые версии с прода (%d) не беру",
			len(r.Prod), len(r.Old))
		if p.Preview {
			for _, path := range r.Prod {
				p.Line("    %s", path)
			}
			p.Say("Затем загрузка этих объектов в %s, как в one deploy, и обновление конфигурации БД", p.Base.Name)
			return nil
		}
		for _, path := range r.Prod {
			dst := filepath.Join(p.Root, filepath.FromSlash(path))
			src := filepath.Join(j.Files(), filepath.FromSlash(path))
			if _, err := os.Stat(src); os.IsNotExist(err) {
				if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
					return err
				}
				continue
			}
			data, err := os.ReadFile(src)
			if err != nil {
				return err
			}
			if err := fileflow.ReplaceBytes(dst, data, 0o644); err != nil {
				return err
			}
		}
		// Old prod bases carry hundreds of old module check errors: the check
		// would stop before the database update (run one cfg check yourself).
		if _, err := p.Deploy(ctx, project.DeployOptions{UpdateDB: true, NoCheck: true}); err != nil {
			return err
		}
	}
	if !p.Preview {
		p.Say("Правки прода в рабочем дереве и в %s: проверьте git diff и закоммитьте", p.Base.Name)
	}
	return nil
}
