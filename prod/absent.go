// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/project"
)

// A file of HEAD the base does not have was deleted there or has not come
// yet, and git cannot tell. The comparisons can: what one of them saw in the
// base and the next one did not, and no commit deleted, somebody deleted
// there. That is an edit of the base. Everything else is ours, to be
// delivered: brought once more it does no harm, deleted here it would.
//
// Only the configuration of the database counts. The one a push leaves is
// the main configuration, which the database gets with F7 or never.

// memory is what the comparisons of a base remember of it.
type memory struct {
	head, tree string // HEAD and the files of the base at the last comparison
	agent      bool   // the files came from the base itself, not from a .cf file

	gone   map[string]string // deleted there: the version seen last
	cut    map[string]string // the files of objects that lost a part so, a form say: the version before
	unsure map[string]bool   // not there, and nobody saw it there: not delivered or deleted before
	taken  map[string]bool   // a push took it away: gone after F7, it was not deleted there
	last   map[string]string // which of the versions git had lately the base had last (origin.go)
}

// memoryFile keeps it beside the snapshot, a line each:
//
//	head <commit>
//	tree <tree of the snapshot>
//	from agent
//	- <blob> <path>    gone
//	^ <blob> <path>    cut
//	? <path>           unsure
//	~ <path>           taken
//	= <blob> <path>    last
func (j *Job) memoryFile() string { return j.dir("absent-files.txt") }

func newMemory() *memory {
	return &memory{
		gone: map[string]string{}, cut: map[string]string{},
		unsure: map[string]bool{}, taken: map[string]bool{}, last: map[string]string{},
	}
}

func (m *memory) String() string {
	var b strings.Builder
	b.WriteString("head " + m.head + "\ntree " + m.tree + "\n")
	if m.agent {
		b.WriteString("from agent\n")
	}
	for _, p := range slices.Sorted(maps.Keys(m.gone)) {
		b.WriteString("- " + m.gone[p] + " " + p + "\n")
	}
	for _, p := range slices.Sorted(maps.Keys(m.cut)) {
		b.WriteString("^ " + m.cut[p] + " " + p + "\n")
	}
	for _, p := range slices.Sorted(maps.Keys(m.unsure)) {
		b.WriteString("? " + p + "\n")
	}
	for _, p := range slices.Sorted(maps.Keys(m.taken)) {
		b.WriteString("~ " + p + "\n")
	}
	for _, p := range slices.Sorted(maps.Keys(m.last)) {
		b.WriteString("= " + m.last[p] + " " + p + "\n")
	}
	return b.String()
}

func parseMemory(text string) *memory {
	m := newMemory()
	for l := range strings.Lines(text) {
		mark, rest, _ := strings.Cut(strings.TrimRight(l, "\r\n"), " ")
		blob, path, _ := strings.Cut(rest, " ")
		switch mark {
		case "head":
			m.head = rest
		case "tree":
			m.tree = rest
		case "from":
			m.agent = rest == "agent"
		case "-":
			m.gone[path] = blob
		case "^":
			m.cut[path] = blob
		case "?":
			m.unsure[rest] = true
		case "~":
			m.taken[rest] = true
		case "=":
			m.last[path] = blob
		}
	}
	return m
}

// recall reads the memory. A snapshot of an older version of one has none,
// and its files serve: all of them after a comparison of the database. After
// a push it is of the main configuration, and what the report before the
// push has as different may have come with it and wait for F7.
func (j *Job) recall() (*memory, error) {
	data, err := os.ReadFile(j.memoryFile())
	if err == nil {
		return parseMemory(string(data)), nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	m := newMemory()
	tree, err := os.ReadFile(j.dir("tree"))
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	m.tree = strings.TrimSpace(string(tree))
	var r Report
	if data, err = os.ReadFile(j.dir("report.json")); err != nil || json.Unmarshal(data, &r) != nil {
		return m, nil //nolint:nilerr // no report: the snapshot is all there is
	}
	m.agent = r.Agent != ""
	made, errTree := os.Stat(j.dir("tree"))
	told, errTold := os.Stat(j.dir("report.json"))
	if err := errors.Join(errTree, errTold); err != nil {
		return nil, err
	}
	if made.ModTime().After(told.ModTime()) {
		for _, p := range slices.Concat(r.Prod, r.Conflicts, r.Merged, r.Ours) {
			m.taken[p] = true
		}
	}
	return m, nil
}

func (j *Job) keep(m *memory) error {
	if data, err := os.ReadFile(j.memoryFile()); err == nil && string(data) == m.String() {
		return nil
	}
	return fileflow.ReplaceBytes(j.memoryFile(), []byte(m.String()), 0o644)
}

// remember brings the memory up to this comparison and keeps it.
func (c *comparing) remember(ctx context.Context) error {
	j := c.j
	if j.Exact {
		c.mem = newMemory()
		return nil
	}
	was := j.was
	if was == nil {
		var err error
		if was, err = j.recall(); err != nil {
			return err
		}
	}
	c.was = was
	seen := map[string]string{} // in the base at the last comparison
	if was.tree != "" {
		files, err := c.files(ctx, was.tree)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil { // the snapshot is lost
			was = newMemory()
		}
		for path, blob := range files {
			if project.IsConfigPath(path) { // the tree of init's commit has others
				seen[path] = blob
			}
		}
	}
	if j.NoReport { // the main configuration after a push
		c.mem = was
		return c.take(seen)
	}
	m, err := c.update(ctx, was, seen)
	if err != nil {
		return err
	}
	c.mem = m
	if j.P.Preview || was.agent && !m.agent {
		return nil
	}
	return j.keep(m)
}

// take marks what the base had and does not have after a push: it was the
// push, not somebody there. What was deleted there and came again over that
// is no longer an edit: the database gets it with F7, or it is rolled back.
func (c *comparing) take(seen map[string]string) error {
	m, after := c.mem, c.blobs[c.tree]
	for path := range m.taken {
		if after[path] != "" {
			delete(m.taken, path)
		}
	}
	for path := range seen {
		whole := len(c.j.Delivered) == 0
		if after[path] == "" && (whole || slices.Contains(c.j.Delivered, objectKey(path))) {
			m.taken[path] = true
		}
	}
	for path := range m.gone {
		if after[path] != "" {
			delete(m.gone, path)
			m.unsure[path] = true
		}
	}
	if c.j.P.Preview {
		return nil
	}
	return c.j.keep(m)
}

// update is the memory after a comparison of the database.
func (c *comparing) update(ctx context.Context, was *memory, seen map[string]string) (*memory, error) {
	head, tree := c.blobs[c.head], c.blobs[c.tree]
	m := newMemory()
	m.head, m.tree, m.agent, m.last = c.head, c.tree, c.j.Src.Dump != nil, was.last

	// What the commits since deleted, the base lost by a delivery of them.
	known := false // the commit of the last comparison is there to be asked
	var before map[string]string
	var since map[string]bool
	if was.head != "" {
		var errTree, errLog error
		before, errTree = c.files(ctx, was.head)
		since, errLog = project.Deleted(ctx, c.s, was.head, c.head)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		known = errTree == nil && errLog == nil
	}

	for path, blob := range was.gone {
		if tree[path] == "" && !since[path] {
			m.gone[path] = blob
		}
	}
	for path, blob := range seen {
		if tree[path] != "" || was.taken[path] || since[path] {
			continue
		}
		switch {
		case was.agent && !m.agent: // a .cf file, maybe older than what the base gave
			if head[path] != "" && m.gone[path] == "" {
				m.unsure[path] = true
			}
			continue
		case known && before[path] != "": // git's own
		case head[path] == "" || known && head[path] != blob:
			continue
		default:
			// Not git's when it was seen, or nobody knows. It is what git has
			// now, unless git deleted it once and has it again.
			ever, err := project.EverDeleted(ctx, c.s, path)
			if err != nil {
				return nil, err
			}
			if ever {
				continue
			}
		}
		m.gone[path] = blob
	}
	for path := range m.gone {
		if parent := parentOf(path); parent != "" && tree[parent] != "" {
			if blob := was.cut[parent]; blob != "" {
				m.cut[parent] = blob
			} else if was.gone[path] == "" {
				m.cut[parent] = seen[parent]
			}
		}
	}
	for path := range was.unsure {
		if tree[path] == "" && !since[path] {
			m.unsure[path] = true
		}
	}
	if !known {
		for path := range head {
			if tree[path] == "" && m.gone[path] == "" && project.IsConfigPath(path) {
				m.unsure[path] = true
			}
		}
	}
	for path := range was.taken {
		// Still there: F7 is not pressed yet. Of a snapshot with no memory it
		// was a guess, and the database has answered it.
		if tree[path] != "" && was.head != "" {
			m.taken[path] = true
		}
	}
	return m, nil
}

// absent reports whether HEAD has the file and the base has not.
func (c *comparing) absent(path string) bool {
	return !c.j.Exact && c.blobs[c.head][path] != "" && c.blobs[c.tree][path] == ""
}

// same reports whether two versions of a file say the same.
func (c *comparing) same(ctx context.Context, path, blob, gits string) bool {
	return blob == gits || c.known[pair(blob, gits, path)] || project.Noise(ctx, c.s, path, gits, blob)
}

// parentOf is the file of the object, or of the part of one, that lists the
// part whose own file path is: Catalogs/Товары.xml of
// Catalogs/Товары/Forms/Список.xml; "" when path is no file of a part.
func parentOf(path string) string {
	parts := strings.Split(strings.TrimSuffix(path, ".xml"), "/")
	if !strings.HasSuffix(path, ".xml") || len(parts) < 4 || len(parts)%2 != 0 || slices.Contains(parts, "Ext") {
		return ""
	}
	return strings.Join(parts[:len(parts)-2], "/") + ".xml"
}

// missing sorts the files of HEAD the base does not have, and the files that
// listed them.
func (c *comparing) missing(ctx context.Context, r *Report) error {
	head, tree := c.blobs[c.head], c.blobs[c.tree]
	unlisted := map[string]bool{} // the files of objects there whose parts have not come
	var paths []string
	for _, path := range slices.Concat(c.prodDiff, c.ours) {
		if c.absent(path) {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		blob, gone := c.mem.gone[path]
		switch {
		case !gone:
			r.Ours = append(r.Ours, path)
			if c.mem.unsure[path] && !c.j.NoReport {
				r.Unsure = append(r.Unsure, path)
			}
			if parent := parentOf(path); parent != "" && tree[parent] != "" {
				unlisted[parent] = true
			}
			continue
		case slices.Contains(c.ours, path) && !c.same(ctx, path, blob, head[path]):
			r.Conflicts = append(r.Conflicts, path) // we changed it, and that did not come
		default:
			r.Prod = append(r.Prod, path)
		}
		r.Deleted = append(r.Deleted, path)
	}
	// An edit of the object that does not list our part yet: taken as it is,
	// it would drop the part here.
	for _, path := range slices.Sorted(maps.Keys(unlisted)) {
		if i := slices.Index(r.Prod, path); i >= 0 {
			r.Prod = slices.Delete(r.Prod, i, i+1)
			r.Conflicts = append(r.Conflicts, path)
		}
	}
	// The object that lost a part was edited, be it a version git had once.
	for _, path := range slices.Sorted(maps.Keys(c.mem.cut)) {
		if tree[path] == "" || c.is(ctx, path, c.head) || slices.Contains(slices.Concat(r.Prod, r.Conflicts, r.Merged), path) {
			continue
		}
		r.notOld(path)
		r.Ours = slices.DeleteFunc(r.Ours, func(p string) bool {
			return p == path
		})
		if !unlisted[path] && c.same(ctx, path, c.mem.cut[path], head[path]) {
			r.Prod = append(r.Prod, path)
		} else {
			r.Conflicts = append(r.Conflicts, path)
		}
	}
	return nil
}

// notOld takes the file from the older versions.
func (r *Report) notOld(path string) {
	r.Old = slices.DeleteFunc(r.Old, func(o Old) bool {
		return o.Path == path
	})
}

// root sorts Configuration.xml: the objects that have not come are not on
// its list, and that is no edit, while those deleted there are one, which
// takes them off our list and nothing else.
func (c *comparing) root(ctx context.Context, r *Report) error {
	blobs := [3]string{c.blobs[c.tree][rootFile], c.blobs[c.head][rootFile], c.blobs[c.base][rootFile]}
	if blobs[0] == blobs[1] {
		return nil
	}
	had := slices.ContainsFunc(c.diffs, func(d delta) bool { return c.at(d, rootFile) == blobs[0] })
	if !c.j.Exact && !had && blobs[0] != "" && blobs[1] == blobs[2] {
		// The closest commit has our changes of the configuration itself:
		// were they there when it was edited?
		o, err := c.origin(ctx, rootFile)
		if err != nil {
			return err
		}
		if !o.ours {
			i := slices.IndexFunc(c.diffs, func(d delta) bool { return d.rev == o.rev })
			blobs[2], r.over[rootFile] = c.at(c.diffs[i], rootFile), o.rev
		}
	}
	var texts [3][]byte
	for i, b := range blobs {
		if b == "" { // no configuration at all in one of them
			r.Prod = append(r.Prod, rootFile)
			return nil
		}
		var err error
		if texts[i], err = c.s.Bytes(ctx, "cat-file", "blob", b); err != nil {
			return err
		}
	}
	tree, head, base := texts[0], texts[1], texts[2]
	var late, gone []string
	has, _ := project.Listed(tree)
	objects, files := project.Listed(head)
	for _, o := range objects {
		if slices.Contains(has, o) || !c.absent(files[o]) {
			continue
		}
		if _, deleted := c.mem.gone[files[o]]; deleted {
			gone = append(gone, o)
		} else {
			late = append(late, o)
		}
	}
	missing := slices.Concat(late, gone)
	ours, was := project.Without(head, missing), project.Without(base, missing)
	mine := blobs[1] != blobs[2]

	ordered := c.j.AnyOrder && project.OnlyOrder(tree, ours)
	r.Reordered = ordered || c.j.AnyOrder && project.OnlyOrder(tree, was)
	asOurs := ordered || project.SameFile(rootFile, tree, ours)
	explained := asOurs || r.Reordered || mine && c.same(ctx, rootFile, blobs[0], blobs[2])
	if !explained && mine {
		var err error
		if explained, err = project.Mixed(tree, ours, was); err != nil {
			return err
		}
	}
	switch {
	case explained && len(gone) > 0:
		r.Prod, r.root = append(r.Prod, rootFile), project.Without(head, gone)
	case asOurs && len(missing) == 0:
		if !ordered {
			r.Noise = append(r.Noise, rootFile)
		}
	case explained:
		r.Ours = append(r.Ours, rootFile)
	case mine:
		r.Conflicts, r.root = append(r.Conflicts, rootFile), project.With(tree, base, late)
	default:
		if err := c.edited(ctx, r, rootFile, false); err != nil {
			return err
		}
		if slices.Contains(r.Prod, rootFile) {
			r.root = project.With(tree, head, late)
		} else if len(gone) > 0 { // a version git had, less what was deleted there
			r.notOld(rootFile)
			r.Prod, r.root = append(r.Prod, rootFile), project.Without(head, gone)
		}
	}
	return nil
}
