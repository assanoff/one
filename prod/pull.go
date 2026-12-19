// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/project"
)

// Report is how prod differs from git.
type Report struct {
	Project    string `json:"project"`
	CF         string `json:"cf"`
	CFDate     string `json:"cf_date"`
	Base       string `json:"base"`         // the commit closest to prod: "<hash> <date> <subject>"
	BaseIsHead bool   `json:"base_is_head"` // nothing of ours waits for a release

	Prod      []string `json:"prod"`      // edits of prod that git does not have
	Old       []Old    `json:"old"`       // prod has an older version from git: our edit is lost there
	Conflicts []string `json:"conflicts"` // edited both here and on prod
	Ours      []string `json:"ours"`      // ours, not on prod yet
	Noise     []string `json:"noise"`     // only the order of lines and indentation
	Diff      string   `json:"diff,omitempty"`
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
// apply, prod's edits are carried into the working tree and X-dev, without
// a commit. With --preview the report is made only from a snapshot of the
// same .cf (the comparison only reads), and apply only says what it would do.
func Pull(ctx context.Context, j *Job, apply bool) (*Report, error) {
	p := j.P
	p.Say("%s: сверка %s с git (%s)", p.Name, j.subject().Of, j.Src.Name())
	if err := p.Check(); err != nil {
		return nil, err
	}
	date, reused, err := j.snapshot(ctx)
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
	r.Project, r.CF, r.CFDate = p.Name, j.Src.Name(), date
	if !p.Preview {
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

func (j *Job) snap() *git.Repo {
	return j.P.Repo().Snapshot(j.dir("files"), j.dir("index"), j.dir("objects"))
}

// snapshot makes .one/prod/files and the tree of it, unless the .cf is the
// one of the last snapshot. It returns the date of the .cf and whether the
// last snapshot is used.
func (j *Job) snapshot(ctx context.Context) (string, bool, error) {
	p := j.P
	old, ok := j.readStamp()
	_, errCfg := os.Stat(j.dir("files", "Configuration.xml"))
	_, errTree := os.Stat(j.dir("tree"))
	if ok && errCfg == nil && errTree == nil {
		same, err := j.unchanged(old)
		if err != nil {
			return "", false, err
		}
		if same {
			p.Say("%s не менялся с прошлой сверки (%s): сверяю по ней", j.Src.Name(), old.Date)
			if old.Mod.IsZero() && !p.Preview {
				// A snapshot of one-prod: remember the size and time from now on.
				st, err := os.Stat(j.Src.Path)
				if err != nil {
					return "", false, err
				}
				old.Size, old.Mod = st.Size(), st.ModTime()
				if err := j.writeStamp(old); err != nil {
					return "", false, err
				}
			}
			return old.Date, true, nil
		}
	}
	cf, st, err := j.fetch(ctx)
	if err != nil {
		return "", false, err
	}
	base := j.dir("base")
	if _, err := j.createBase(ctx, base); err != nil {
		return "", false, err
	}
	conn := p.Conn
	conn.File, conn.Server, conn.Ref, conn.User, conn.Password = base, "", "", "", ""
	if _, err := p.Runner.Designer(ctx, conn, "prod-load", "/LoadCfg", cf); err != nil {
		return "", false, fmt.Errorf("конфигурация %s не загружена в %s: %w", j.subject().Of, base, err)
	}
	dump := []string{"/DumpConfigToFiles", j.dir("files"), "-Format", "Hierarchical"}
	if _, err := os.Stat(j.dir("files", "ConfigDumpInfo.xml")); err == nil {
		dump = append(dump, "-update", "-force")
	}
	if _, err := p.Runner.Designer(ctx, conn, "prod-dump", dump...); err != nil {
		return "", false, fmt.Errorf("конфигурация %s не выгружена в %s: %w", j.subject().Of, j.dir("files"), err)
	}
	if p.Preview {
		return st.Date, false, nil
	}
	if err := os.Remove(j.dir("index")); err != nil && !os.IsNotExist(err) {
		return "", false, err
	}
	if err := os.MkdirAll(j.dir("objects"), 0o755); err != nil {
		return "", false, err
	}
	s := j.snap()
	if _, err := s.Run(ctx, "add", "-A", "--", ".", ":(exclude)ConfigDumpInfo.xml"); err != nil {
		return "", false, err
	}
	tree, err := s.Run(ctx, "write-tree")
	if err != nil {
		return "", false, err
	}
	if err := fileflow.ReplaceBytes(j.dir("tree"), []byte(tree), 0o644); err != nil {
		return "", false, err
	}
	return st.Date, false, j.writeStamp(st)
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
	for _, path := range prodDiff {
		if !slices.Contains(ours, path) {
			if project.OrderOnly(ctx, s, blobs[base][path], blobs[tree][path]) {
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
		if blobs[tree][path] != blobs[head][path] && !slices.Contains(r.Conflicts, path) {
			r.Ours = append(r.Ours, path)
		}
	}
	if len(r.Prod)+len(r.Conflicts)+len(r.Old) > 0 {
		paths := append(append(slices.Clone(r.Prod), r.Conflicts...), oldPaths(r.Old)...)
		diff, err := s.Bytes(ctx, append([]string{"diff", "--no-renames", base, tree, "--"}, paths...)...)
		if err != nil {
			return nil, err
		}
		if !j.P.Preview {
			r.Diff = j.dir("prod.diff")
			if err := fileflow.ReplaceBytes(r.Diff, diff, 0o644); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

func oldPaths(old []Old) []string {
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

// LastReport is the report of the last pull of the project in root.
func LastReport(root string) (*Report, error) {
	data, err := os.ReadFile(filepath.Join(root, ".one", "prod", "report.json"))
	if err != nil {
		return nil, err
	}
	r := &Report{}
	return r, json.Unmarshal(data, r)
}

// apply carries prod's edits into the working tree and X-dev, without a
// commit. With nothing of ours unreleased and nothing lost, the prod .cf is
// loaded into X-dev and dumped into the project: an exact copy of prod.
// Otherwise the prod files (but the old versions) are put over the working
// tree and deployed.
func (j *Job) apply(ctx context.Context, r *Report) error {
	p := j.P
	if len(r.Prod) == 0 {
		p.Say("Переносить нечего: новых правок прода нет")
		return nil
	}
	if len(r.Conflicts) > 0 {
		return config.Refused("--apply: есть конфликты (%d) — разберите их по %s",
			len(r.Conflicts), j.dir("prod.diff"))
	}
	dirty, err := p.Dirty(ctx, ".", ":(exclude)ConfigDumpInfo.xml")
	if err != nil {
		return err
	}
	if len(dirty) > 0 {
		return config.Refused("--apply: есть незакоммиченные изменения — закоммитьте или уберите их:\n    %s",
			strings.Join(dirty, "\n    "))
	}
	if len(r.Ours) == 0 && len(r.Old) == 0 {
		p.Say("Невыпущенного у нас нет: загружаю .cf прода в %s", p.Base.Name)
		if err := p.LoadCfg(ctx, j.dir("prod.cf"), true); err != nil {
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
			p.Say("Затем частичная загрузка этих объектов в %s и обновление конфигурации БД", p.Base.Name)
			return nil
		}
		for _, path := range r.Prod {
			dst := filepath.Join(p.Root, filepath.FromSlash(path))
			src := j.dir("files", filepath.FromSlash(path))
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
