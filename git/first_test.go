// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFirstCommit: the first commit is what git add and git commit make of
// the same files, but its objects are in one pack, and nothing else is left.
func TestFirstCommit(t *testing.T) {
	ctx := t.Context()
	who := []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
	repo := func() *Repo {
		dir := t.TempDir()
		if err := Init(ctx, dir); err != nil {
			t.Skip("нет git:", err)
		}
		for f, text := range map[string]string{
			".gitignore":               ".env\n.one/\n",
			".env":                     "ONE_PASSWORD=secret",
			".one/state/files.txt":     "service",
			"Configuration.xml":        "\ufeff<a/>\r\n",
			"Catalogs/Товары.xml":      "\ufeff<b/>\r\nсмешанные\nстроки",
			"Catalogs/Товары/Ext/a.b":  "",
			"Templates/Имя 1/data.bin": "\x00\x01done\n",
		} {
			path := filepath.Join(dir, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		r := Open(dir)
		r.Env = who
		return r
	}
	must := func(r *Repo, args ...string) string {
		t.Helper()
		out, err := r.Run(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}

	usual := repo()
	must(usual, "add", "-A")
	must(usual, "commit", "-q", "-m", "init")
	packed := repo()
	if err := packed.pack(ctx); err != nil {
		t.Fatalf("not packed: %v", err)
	}
	if err := packed.FirstCommit(ctx, "init"); err != nil {
		t.Fatal(err)
	}
	if got, want := must(packed, "rev-parse", "HEAD^{tree}"), must(usual, "rev-parse", "HEAD^{tree}"); got != want {
		t.Errorf("another tree: %s, want %s\n%s", got, want, must(packed, "ls-tree", "-r", "HEAD"))
	}
	if got := must(packed, "status", "--porcelain"); got != "" {
		t.Errorf("not clean: %s", got)
	}
	if got := must(packed, "for-each-ref", "--format=%(refname)"); strings.Count(got, "\n") != 0 || strings.Contains(got, packedRef) {
		t.Errorf("refs left: %s", got)
	}
	if got := must(packed, "log", "--format=%an %s"); got != "t init" {
		t.Errorf("log: %s", got)
	}

	// Without the pack the commit is made all the same.
	slow := repo()
	if err := os.WriteFile(filepath.Join(slow.Dir, ".git", "refs", "one"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := slow.pack(ctx); err == nil {
		t.Error("packed under a ref that cannot be")
	}
	if err := os.Remove(filepath.Join(slow.Dir, ".git", "refs", "one")); err != nil {
		t.Fatal(err)
	}
	if err := slow.FirstCommit(ctx, "init"); err != nil {
		t.Error(err)
	}
}
