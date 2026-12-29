// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// one push --merge brings an object to a base that has none, and the merge
// writes it there in other words than git has: the standard attributes
// spelled out, an ordinary form in the newer format. The file differs, the
// object does not, and only the Designer can tell. It is asked so: git's
// version of the file is loaded over the configuration of the base, in the
// scratch base, and the two configurations are compared. Whatever fails or
// is in doubt on the way leaves the file an edit.
//
// What it said is remembered by the content of both files, so it is asked
// once.

// answers are what the Designer said of a file of the base and one of git,
// by "<blob> <blob in git> <path>": whether they are the same.
type answers map[string]bool

func pair(blob, gits, path string) string {
	return blob + " " + gits + " " + path
}

// versions are the versions of git the file of the base is.
func (a answers) versions(blob, path string) []string {
	var list []string
	for k, same := range a {
		f := strings.SplitN(k, " ", 3)
		if same && f[0] == blob && f[2] == path {
			list = append(list, f[1])
		}
	}
	return list
}

// answersFile keeps the answers beside the snapshot, a line each: = or !,
// the blob of the base, the blob of git, the path.
func (j *Job) answersFile() string { return j.dir("same-files.txt") }

func (j *Job) readAnswers() (answers, error) {
	data, err := os.ReadFile(j.answersFile())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	known := answers{}
	for l := range strings.Lines(string(data)) {
		mark, key, ok := strings.Cut(strings.TrimRight(l, "\r\n"), " ")
		if ok && strings.Count(key, " ") >= 2 {
			known[key] = mark == "="
		}
	}
	return known, nil
}

func (j *Job) writeAnswers(known answers) error {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(known)) {
		mark := "!"
		if known[k] {
			mark = "="
		}
		b.WriteString(mark + " " + k + "\n")
	}
	return fileflow.ReplaceBytes(j.answersFile(), []byte(b.String()), 0o644)
}

// wording is a file of the base and the version of git it may be, a blob.
type wording struct{ path, gits string }

// unasked are those of the paths, edits by their files, that may be a version
// of git in other words, with the newest such version not asked about. Of an
// object just delivered from HEAD nobody could have edited anything, and
// every file is asked about; of the others only its own file, and only when
// it differs in what a merge spells out. An ordinary form is not: the
// Designer does not see all of its edits, a binding of a control moved, say.
// A role is never: it calls two roles equal when one has lost rights.
func (c *comparing) unasked(ctx context.Context, paths []string) ([]wording, error) {
	var ask []wording
	add := func(w wording) bool {
		key := pair(c.blobs[c.tree][w.path], w.gits, w.path)
		if _, asked := c.known[key]; asked || c.tried[key] || w.gits == "" {
			return false
		}
		ask = append(ask, w)
		return true
	}
	for _, path := range paths {
		blob, xml := c.blobs[c.tree][path], strings.HasSuffix(path, ".xml")
		if blob == "" || strings.HasPrefix(path, "Roles/") {
			continue
		}
		if c.j.FromHead && slices.Contains(c.j.Delivered, objectKey(path)) && (xml || strings.HasSuffix(path, ".bin")) &&
			add(wording{path, c.blobs[c.head][path]}) {
			continue
		}
		if !xml || strings.Count(path, "/") != 1 {
			continue
		}
		text, err := c.s.Bytes(ctx, "cat-file", "blob", blob)
		if err != nil {
			return nil, err
		}
		if !project.SpellsOut(text) {
			continue
		}
		versions, err := project.Versions(ctx, c.s, path)
		if err != nil {
			return nil, err
		}
		for _, gits := range versions {
			was, err := c.s.Bytes(ctx, "cat-file", "blob", gits)
			if err == nil && project.SameButSpelledOut(text, was) && add(wording{path, gits}) {
				break
			}
		}
	}
	return ask, nil
}

// objectKey is the object a file belongs to, Catalogs/Товары.
func objectKey(path string) string {
	folder, rest, _ := strings.Cut(path, "/")
	name, _, _ := strings.Cut(rest, "/")
	return folder + "/" + strings.TrimSuffix(name, ".xml")
}

// partName is the name a dump takes for the file: that of its object,
// Catalog.Товары, or of the part of it with files of its own,
// Catalog.Товары.Form.ФормаЭлемента.
func partName(object, path string) string {
	parts := strings.Split(strings.TrimSuffix(path, ".xml"), "/")
	for i := 2; i+1 < len(parts) && parts[i] != "Ext"; i += 2 {
		object += "." + strings.TrimSuffix(parts[i], "s") + "." + parts[i+1]
	}
	return object
}

// ask has the Designer tell whether the files are those versions of git in
// other words, and remembers it. Without an answer they stay edits: only a
// cancelled run is an error.
func (c *comparing) ask(ctx context.Context, files []wording) error {
	p := c.j.P
	key := func(w wording) string {
		return pair(c.blobs[c.tree][w.path], w.gits, w.path)
	}
	var objects []string
	for _, w := range files {
		if o := objectKey(w.path); !slices.Contains(objects, o) {
			objects = append(objects, o)
		}
		c.tried[key(w)] = true
	}
	if p.Preview {
		p.Say("может быть, те же, что в git, но записаны иначе – с -n Конфигуратором не проверяю: %s", strings.Join(objects, ", "))
		return nil
	}
	p.Say("может быть, те же, что в git, но записаны иначе – проверяю Конфигуратором: %s", strings.Join(objects, ", "))
	same, err := c.sameObjects(ctx, files, objects)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		p.Say("проверить не вышло, считаю правками: %v", err)
		return nil
	}
	for _, w := range files {
		c.known[key(w)] = slices.Contains(same, w)
	}
	return c.j.writeAnswers(c.known)
}

// sameObjects are those of the files that change nothing in their objects
// when git's versions come in place of the base's.
func (c *comparing) sameObjects(ctx context.Context, files []wording, objects []string) ([]wording, error) {
	j, p := c.j, c.j.P
	dir := j.dir("asked")
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a scratch folder
	ours, back := filepath.Join(dir, "git"), filepath.Join(dir, "base")
	var paths []string
	for _, w := range files {
		from := map[string]string{w.path: w.gits}
		if strings.Count(w.path, "/") > 1 { // a form is not read without its pictures, which lie in its folder
			for f, blob := range c.blobs[c.head] {
				if strings.HasPrefix(f, strings.TrimSuffix(w.path, ".xml")+"/") {
					from[f] = blob
				}
			}
		}
		for f, blob := range from {
			data, err := c.s.Bytes(ctx, "cat-file", "blob", blob)
			if err != nil {
				return nil, err
			}
			dst := filepath.Join(ours, filepath.FromSlash(f))
			if err := errors.Join(os.MkdirAll(filepath.Dir(dst), 0o755), os.WriteFile(dst, data, 0o644)); err != nil {
				return nil, err
			}
		}
		paths = append(paths, filepath.Join(ours, filepath.FromSlash(w.path)))
	}
	names := map[string]string{} // Catalogs/Товары: Catalog.Товары
	for _, o := range objects {
		var err error
		if names[o], err = project.ObjectAt(j.Files(), o); err != nil {
			return nil, err
		}
	}
	var parts []string
	for _, w := range files {
		if n := partName(names[objectKey(w.path)], w.path); !slices.Contains(parts, n) {
			parts = append(parts, n)
		}
	}
	list, dumped := filepath.Join(dir, "files.txt"), filepath.Join(dir, "objects.txt")
	if err := errors.Join(platform.WriteList(list, paths, 0o644), platform.WriteList(dumped, parts, 0o644)); err != nil {
		return nil, err
	}

	conn, err := j.loaded(ctx)
	if err != nil {
		return nil, err
	}
	if err := j.dropLoaded(); err != nil { // from here on the base is not the .cf
		return nil, err
	}
	if _, err := p.Runner.Designer(ctx, conn, "prod-ask-load", "/LoadConfigFromFiles", ours,
		"-Format", "Hierarchical", "-listFile", list, "-partial"); err != nil {
		return nil, fmt.Errorf("файлы из git не загружены в %s: %w", conn.File, err)
	}
	if _, err := p.Runner.Designer(ctx, conn, "prod-ask-dump", "/DumpConfigToFiles", back,
		"-Format", "Hierarchical", "-listFile", dumped); err != nil {
		return nil, fmt.Errorf("объекты не выгружены из %s: %w", conn.File, err)
	}
	res, err := p.Runner.Compare(ctx, conn, "prod-ask", j.CF(), platform.MainCfg, false)
	if err != nil {
		return nil, err
	}
	if !res.Same && !slices.ContainsFunc(slices.Collect(maps.Values(names)), res.Has) {
		return nil, nil // something differs, and what is not clear
	}
	return slices.DeleteFunc(slices.Clone(files), func(w wording) bool {
		// A file the load did not take would be compared with itself.
		a, errA := os.ReadFile(filepath.Join(ours, filepath.FromSlash(w.path)))
		b, errB := os.ReadFile(filepath.Join(back, filepath.FromSlash(w.path)))
		return errA != nil || errB != nil || !project.SameFile(w.path, a, b) || res.Has(names[objectKey(w.path)])
	}), nil
}

// loaded is the scratch base with the .cf compared last in it. A question
// leaves git's files there, and the next one loads the .cf again.
func (j *Job) loaded(ctx context.Context) (platform.Conn, error) {
	conn := j.scratch()
	st, _ := j.readStamp()
	if sum, err := os.ReadFile(j.loadedFile()); err == nil && strings.TrimSpace(string(sum)) == st.SHA1 {
		return conn, nil
	}
	return conn, j.loadBase(ctx, conn, j.CF(), st.SHA1)
}

// scratch is .one/prod/base.
func (j *Job) scratch() platform.Conn {
	conn := j.P.Conn
	conn.File, conn.Server, conn.Ref, conn.User, conn.Password = j.dir("base"), "", "", "", ""
	return conn
}

// loadBase loads the .cf into the scratch base, made if there is none.
func (j *Job) loadBase(ctx context.Context, conn platform.Conn, cf, sum string) error {
	if _, err := j.createBase(ctx, conn.File); err != nil {
		return err
	}
	if !j.P.Preview {
		if err := j.dropLoaded(); err != nil {
			return err
		}
	}
	if _, err := j.P.Runner.Designer(ctx, conn, "prod-load", "/LoadCfg", cf); err != nil {
		return fmt.Errorf("конфигурация %s не загружена в %s: %w", j.subject().Of, conn.File, err)
	}
	if j.P.Preview {
		return nil
	}
	return fileflow.ReplaceBytes(j.loadedFile(), []byte(sum+"\n"), 0o644)
}

// loadedFile has the SHA-1 of the .cf the scratch base holds; there is none
// when it holds something else.
func (j *Job) loadedFile() string { return j.dir("base.sha1") }

func (j *Job) dropLoaded() error {
	if err := os.Remove(j.loadedFile()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// comparing is one comparison of the snapshot with the commits.
type comparing struct {
	j     *Job
	s     *git.Repo
	known answers
	tried map[string]bool // the pairs asked about now, with an answer or not

	diffs            []delta                      // from the last commits to the snapshot, the newest first
	base, head, tree string                       // the closest commit, HEAD, the tree of the snapshot
	blobs            map[string]map[string]string // of the three and others asked for, by path
	prodDiff, ours   []string                     // from base to the snapshot, to HEAD
	mem              *memory                      // what of HEAD the base does not have, and why
}

// delta is what of the snapshot differs from a commit.
type delta struct {
	rev   string
	paths []string
}

// is reports whether the file of the base is the one of the commit rev, maybe
// in other words.
func (c *comparing) is(ctx context.Context, path, rev string) bool {
	return c.same(ctx, path, c.blobs[c.tree][path], c.blobs[rev][path])
}

// pick finds the commit closest to the snapshot, the one with fewest files
// that differ, and what differs from it. Of equally close ones it is the one
// whose files the base has in other words, else the newest.
func (c *comparing) pick(ctx context.Context) error {
	best := slices.MinFunc(c.diffs, func(a, b delta) int {
		return len(a.paths) - len(b.paths)
	})
	if left := len(best.paths); len(c.known) > 0 && left > 0 {
		for _, d := range c.diffs {
			if len(d.paths) != len(best.paths) || left == 0 {
				continue
			}
			n, err := c.unlike(ctx, d)
			if err != nil {
				return err
			}
			if n < left {
				best, left = d, n
			}
		}
	}
	var err error
	c.base, c.prodDiff = best.rev, best.paths
	if c.ours, err = project.ConfigDiff(ctx, c.s, c.base, c.head); err != nil {
		return err
	}
	_, err = c.files(ctx, c.base)
	return err
}

// files are the files of a commit or a tree with their blobs, listed once.
func (c *comparing) files(ctx context.Context, rev string) (map[string]string, error) {
	if files, ok := c.blobs[rev]; ok {
		return files, nil
	}
	files, err := project.LsTree(ctx, c.s, rev)
	if err == nil {
		c.blobs[rev] = files
	}
	return files, err
}

// unlike is how many of the files of d are not the commit's in other words.
func (c *comparing) unlike(ctx context.Context, d delta) (int, error) {
	n := len(d.paths)
	asked := slices.DeleteFunc(slices.Clone(d.paths), func(path string) bool {
		return len(c.known.versions(c.blobs[c.tree][path], path)) == 0
	})
	if len(asked) == 0 {
		return n, nil
	}
	blobs, err := project.LsTree(ctx, c.s, d.rev, asked...)
	for _, path := range asked {
		if c.known[pair(c.blobs[c.tree][path], blobs[path], path)] {
			n--
		}
	}
	return n, err
}
