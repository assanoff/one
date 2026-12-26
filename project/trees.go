// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/assanoff/one/git"
)

// ConfigDiff are the configuration files that differ between two trees.
func ConfigDiff(ctx context.Context, s *git.Repo, a, b string) ([]string, error) {
	lines, err := s.Lines(ctx, "diff", "--no-renames", "--name-only", a, b)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(lines, func(l string) bool {
		return !isConfigPath(l)
	}), nil
}

// LsTree maps the paths of a tree to their blobs.
func LsTree(ctx context.Context, s *git.Repo, rev string) (map[string]string, error) {
	lines, err := s.Lines(ctx, "ls-tree", "-r", "--full-tree", rev)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(lines))
	for _, l := range lines {
		// <mode> SP <type> SP <object> TAB <path>
		meta, path, ok := strings.Cut(l, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 3 {
			m[path] = f[2]
		}
	}
	return m, nil
}

// OrderOnly reports whether two blobs have the same lines in another order
// or with other indentation: the platform writes a .cf so, it is not an edit.
func OrderOnly(ctx context.Context, s *git.Repo, a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	da, errA := s.Bytes(ctx, "cat-file", "blob", a)
	db, errB := s.Bytes(ctx, "cat-file", "blob", b)
	return errA == nil && errB == nil && slices.Equal(sortedLines(da), sortedLines(db))
}

// noise reports whether two blobs of the file f differ only in how the
// platform writes XML. In a module the order of lines is the code.
func noise(ctx context.Context, s *git.Repo, f, a, b string) bool {
	return strings.HasSuffix(f, ".xml") && OrderOnly(ctx, s, a, b)
}

// OlderVersion is the commit of HEAD's history whose version of path is
// blob, described; "" when git never had it. A base or a .cf with such a
// version lost an edit (an old .cf over it); one git never had is a new
// edit, made past git.
func OlderVersion(ctx context.Context, s *git.Repo, path, blob string) (string, error) {
	if blob == "" {
		return "", nil
	}
	revs, err := s.Lines(ctx, "rev-list", "HEAD", "--", path)
	if err != nil {
		return "", err
	}
	for _, rev := range revs {
		b, err := s.Run(ctx, "rev-parse", "-q", "--verify", rev+":"+path)
		if err == nil && strings.TrimSpace(b) == blob {
			return s.Describe(ctx, rev)
		}
	}
	return "", nil
}

// WriteTree adds the snapshot's whole tree to its index, ConfigDumpInfo.xml
// left out, and returns the tree object of it.
func WriteTree(ctx context.Context, s *git.Repo) (string, error) {
	if _, err := s.Run(ctx, "add", "-A", "--", ".", ":(exclude)"+dumpInfoName); err != nil {
		return "", err
	}
	out, err := s.Run(ctx, "write-tree")
	return strings.TrimSpace(out), err
}

// DumpToFiles are the Designer options that dump the configuration into
// dir: only the objects changed since the last dump (update) when dir
// holds one.
func DumpToFiles(dir string) (opts []string, update bool) {
	opts = []string{"/DumpConfigToFiles", dir, "-Format", "Hierarchical"}
	if _, err := os.Stat(filepath.Join(dir, dumpInfoName)); err == nil {
		return append(opts, "-update", "-force"), true
	}
	return opts, false
}
