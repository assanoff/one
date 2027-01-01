// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package git runs the git command on a project's repository: status and
// history for the project commands, and a private index and object store
// over the repository, where a snapshot of prod is hashed without writing
// anything into the repository itself.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/assanoff/one/trace"
)

// Repo is a working tree with its .git.
type Repo struct {
	Dir    string   // the working tree, where git runs
	GitDir string   // the repository, when it is not Dir/.git
	Env    []string // extra environment, e.g. a private index
}

// Open returns the repository whose working tree is dir.
func Open(dir string) *Repo { return &Repo{Dir: dir} }

// Snapshot is git over the repository with another working tree, a
// private index and a private object store: objects are written into
// objects, the repository's own are read through the alternates. Nothing in
// the repository changes.
func (r *Repo) Snapshot(tree, index, objects string) *Repo {
	alt := filepath.Join(r.Dir, ".git", "objects")
	return &Repo{
		Dir:    tree,
		GitDir: filepath.Join(r.Dir, ".git"),
		Env: []string{
			"GIT_INDEX_FILE=" + filepath.ToSlash(index),
			"GIT_OBJECT_DIRECTORY=" + filepath.ToSlash(objects),
			"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + filepath.ToSlash(alt),
		},
	}
}

// Run runs git with args and returns its stdout.
func (r *Repo) Run(ctx context.Context, args ...string) (string, error) {
	out, err := r.run(ctx, nil, args...)
	return string(out), err
}

// Bytes is Run for output that is not text.
func (r *Repo) Bytes(ctx context.Context, args ...string) ([]byte, error) {
	return r.run(ctx, nil, args...)
}

// Lines runs git and splits its output into lines.
func (r *Repo) Lines(ctx context.Context, args ...string) ([]string, error) {
	out, err := r.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	return splitLines(out), nil
}

func (r *Repo) run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	// The repository is a 1C dump: CRLF, BOM and Cyrillic paths are kept
	// as they are, whatever the user's own git settings say. Its paths
	// pass 260 characters (templates of data processors), which Git for
	// Windows takes only with core.longpaths.
	full := []string{
		"-C", r.Dir, "-c", "core.autocrlf=false", "-c", "core.safecrlf=false",
		"-c", "core.quotePath=false", "-c", "core.longpaths=true",
	}
	if r.GitDir != "" {
		full = append(full, "--git-dir="+filepath.ToSlash(r.GitDir), "--work-tree="+filepath.ToSlash(r.Dir))
	}
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Env = append(os.Environ(), r.Env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	trace.Call(ctx, start, err, "git "+strings.Join(args, " "), "каталог", r.Dir)
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return stdout.Bytes(), &exitError{
				args: args, code: exit.ExitCode(), stderr: strings.TrimSpace(stderr.String()),
			}
		}
		return nil, fmt.Errorf("git: %w", err)
	}
	return stdout.Bytes(), nil
}

type exitError struct {
	args   []string
	code   int
	stderr string
}

func (e *exitError) Error() string {
	msg := fmt.Sprintf("git %s: код %d", strings.Join(e.args, " "), e.code)
	if e.stderr != "" {
		msg += ": " + e.stderr
	}
	return msg
}

// Version is the version of the git command, as it says it.
func Version(ctx context.Context) (string, error) {
	out, err := Open(".").Run(ctx, "--version")
	return strings.TrimPrefix(strings.TrimSpace(out), "git version "), err
}

// Init makes dir a new repository.
func Init(ctx context.Context, dir string) error {
	_, err := Open(dir).Run(ctx, "init", "-q")
	return err
}

// IsRepo reports whether dir is the top of a git working tree.
func IsRepo(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && st.IsDir()
}

// Head is the commit HEAD points at, "" when there is none yet.
func (r *Repo) Head(ctx context.Context) (string, error) {
	out, err := r.Run(ctx, "rev-parse", "-q", "--verify", "HEAD")
	if _, ok := errors.AsType[*exitError](err); ok {
		return "", nil
	}
	return strings.TrimSpace(out), err
}

// Short is the abbreviated hash of rev, 7 characters like the .cf names.
func (r *Repo) Short(ctx context.Context, rev string) (string, error) {
	out, err := r.Run(ctx, "rev-parse", "--short=7", rev)
	return strings.TrimSpace(out), err
}

// Status lists the changes of the working tree, `git status --porcelain`,
// limited to the pathspecs if any.
func (r *Repo) Status(ctx context.Context, pathspecs ...string) ([]string, error) {
	args := []string{"status", "--porcelain"}
	if len(pathspecs) > 0 {
		args = append(append(args, "--"), pathspecs...)
	}
	return r.Lines(ctx, args...)
}

// Describe is "<hash> <date> <subject>" of a commit, for reports.
func (r *Repo) Describe(ctx context.Context, rev string) (string, error) {
	out, err := r.Run(ctx, "log", "-1", "--format=%h %ad %s", "--date=short", rev)
	return strings.TrimSpace(out), err
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}
