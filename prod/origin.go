// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"bytes"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/assanoff/one/project"
)

// The closest commit is the one with fewest files that differ, and that says
// little of one file. The base was released from P and F was edited there; we
// changed F too, in C. The edit differs from both commits in one file, F, and
// taken for an edit of C's it would go over ours. So of every file edited in
// the base its versions in the last commits are asked, which of them the edit
// was made over:
//
//  1. another than HEAD's, when it has fewer lines changed; HEAD's, when the
//     base has all that we changed. Fewer lines alone do not make it HEAD's:
//     a procedure added by each side has КонецПроцедуры in both;
//  2. when neither, the same line changed by both say, the version the base
//     was seen to have last (memory.last);
//  3. when nobody saw it, that of the closest commit; on a tie there too it
//     is not ours, for a conflict asks and an edit does not.
//
// Files with no lines, an ordinary form say, are always left to 2 and 3.

// origin is the version of git an edit of the base was made over.
type origin struct {
	ours   bool   // it is HEAD's
	seen   bool   // the base was seen to have HEAD's version last
	merged bool   // it is not HEAD's, but HEAD has all the lines of the edit
	rev    string // the commit with the closest version but HEAD's, "" when there is none
}

// version is a version of a file but HEAD's.
type version struct {
	blob, rev string // the newest commit that has it
	text      []byte
}

// text is a version of the file, a blob; of Configuration.xml without the
// list of its objects, which root sorts itself.
func (c *comparing) text(ctx context.Context, path, blob string) ([]byte, error) {
	text, err := c.s.Bytes(ctx, "cat-file", "blob", blob)
	if path == rootFile {
		objects, _ := project.Listed(text)
		text = project.Without(text, objects)
	}
	return text, err
}

// at is the file in the commit of d, a blob.
func (c *comparing) at(d delta, path string) string {
	if blob, differs := d.was[path]; differs {
		return blob
	}
	return c.blobs[c.tree][path]
}

// origin finds the version the edit of path was made over. The file is in
// the base, and git never had it so.
func (c *comparing) origin(ctx context.Context, path string) (origin, error) {
	blob := c.blobs[c.head][path]
	var head []byte
	var err error
	if blob != "" {
		if head, err = c.text(ctx, path, blob); err != nil {
			return origin{}, err
		}
	}
	ours := map[string]bool{blob: true} // HEAD's version, in whatever words
	var older []version
	for _, d := range c.diffs {
		b := c.at(d, path)
		if b == "" || ours[b] || slices.ContainsFunc(older, func(v version) bool { return v.blob == b }) {
			continue
		}
		text, err := c.text(ctx, path, b)
		if err != nil {
			return origin{}, err
		}
		if blob != "" && project.SameFile(path, noCR(text), noCR(head)) {
			ours[b] = true
			continue
		}
		older = append(older, version{b, d.rev, text})
	}
	if len(older) == 0 {
		return origin{ours: true}, nil
	}
	text, err := c.text(ctx, path, c.blobs[c.tree][path])
	if err != nil {
		return origin{}, err
	}

	last, sure := c.last(path, blob)
	o := origin{seen: last != "" && ours[last]}
	toHead, nearest, near := math.MaxInt, math.MaxInt, 0
	if blob != "" {
		toHead = changed(path, head, text)
	}
	for i, v := range older {
		// Of equally close ones the one seen last, else the newest.
		if n := changed(path, v.text, text); n < nearest || n == nearest && v.blob == last {
			nearest, near = n, i
		}
	}
	// The closest one was not there either when a change of it is missing.
	for nearest > 0 && near+1 < len(older) && (!sure || older[near].blob != last) &&
		!within(path, older[near+1].text, older[near].text, text) {
		near++
	}
	o.rev = older[near].rev
	switch {
	case !o.seen && blob != "" && min(toHead, nearest) > 0 && within(path, older[near].text, text, head):
		// Both edits put together here, or a part of ours put there by hand.
		o.merged = true
	case blob != "" && nearest > 0 && within(path, older[near].text, head, text):
		o.ours = true
	case toHead > nearest:
	case last == "":
		o.ours = c.closer(path, ours)
	default:
		o.ours = o.seen
	}
	return o, nil
}

// last is the version of path the base was seen to have last, "" when nobody
// knows; head is HEAD's. It is not sure when all that is known is that it was
// not HEAD's.
func (c *comparing) last(path, head string) (blob string, sure bool) {
	if blob := c.mem.last[path]; blob != "" {
		return blob, true
	}
	// There was one version of it then, and no need to note it.
	seen, was := c.blobs[c.was.tree][path], c.blobs[c.was.head][path]
	if seen != "" && slices.ContainsFunc(c.diffs, func(d delta) bool { return c.at(d, path) == seen }) {
		return seen, true
	}
	if seen != "" && was != head { // edited then already, and we changed it after
		return was, false
	}
	return "", false
}

// closer reports whether a commit with one of the versions ours of path is
// closer to the base, by its files, than any with another.
func (c *comparing) closer(path string, ours map[string]bool) bool {
	mine, other := math.MaxInt, math.MaxInt
	for _, d := range c.diffs {
		if ours[c.at(d, path)] {
			mine = min(mine, c.unlike(d))
		} else {
			other = min(other, c.unlike(d))
		}
	}
	return mine < other
}

// note remembers the versions of git the base has now, of the files with
// more than one in the last commits: the others need no telling apart. After
// a push it is what came, too: the snapshot kept is of the database.
func (c *comparing) note(ctx context.Context) error {
	if c.j.Exact {
		return nil
	}
	tree := c.blobs[c.tree]
	paths := map[string]bool{} // whether what came with a push
	for _, d := range c.diffs {
		for path := range d.was {
			paths[path] = false
		}
	}
	if seen := c.blobs[c.was.tree]; c.j.NoReport && len(seen) > 0 {
		for path, blob := range tree {
			if seen[path] != blob {
				paths[path] = true
			}
		}
	}
	last := map[string]string{}
	for path, came := range paths {
		var versions []string // HEAD's first
		for _, d := range c.diffs {
			if b := c.at(d, path); b != "" && !slices.Contains(versions, b) {
				versions = append(versions, b)
			}
		}
		if len(versions) < 2 && !came {
			continue
		}
		blob := tree[path]
		i := slices.Index(versions, blob)
		if i < 0 && blob != "" {
			i = slices.IndexFunc(versions, func(v string) bool { return c.same(ctx, path, blob, v) })
		}
		if i >= 0 {
			last[path] = versions[i]
		} else if was, sure := c.last(path, c.blobs[c.head][path]); sure {
			last[path] = was
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.mem.last = last
	if c.j.P.Preview || c.was.agent && !c.mem.agent { // as in remember
		return nil
	}
	return c.j.keep(c.mem)
}

func noCR(text []byte) []byte {
	return bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
}

// counted are the lines of the text with how many times each is there. In
// XML the indentation means nothing.
func counted(path string, text []byte) map[string]int {
	n := map[string]int{}
	for l := range bytes.Lines(text) {
		if strings.HasSuffix(path, ".xml") {
			l = bytes.TrimSpace(l)
		}
		n[strings.TrimRight(string(l), "\r\n")]++
	}
	return n
}

// changed is how many lines were added and deleted between two texts of the
// file, wherever they are: the platform writes parts of XML in an order of
// its own. Of files with no lines nobody can tell, and they are all as far.
func changed(path string, a, b []byte) int {
	if slices.Contains(a, 0) || slices.Contains(b, 0) {
		return 0
	}
	n := 0
	was, now := counted(path, a), counted(path, b)
	for l := range was {
		n += max(was[l]-now[l], now[l]-was[l])
	}
	for l := range now {
		if was[l] == 0 {
			n += now[l]
		}
	}
	return n
}

// within reports whether every line added or deleted from was to now is so
// from was to head too.
func within(path string, was, now, head []byte) bool {
	from, to, ours := counted(path, was), counted(path, now), counted(path, head)
	for l := range to {
		if d := to[l] - from[l]; d > 0 && ours[l]-from[l] < d {
			return false
		}
	}
	for l := range from {
		if d := from[l] - to[l]; d > 0 && from[l]-ours[l] < d {
			return false
		}
	}
	return true
}
