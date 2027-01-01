// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package git

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// packedRef holds the objects of the first commit until there is one.
const packedRef = "refs/one/first"

// FirstCommit commits everything git does not ignore in a repository without
// commits. git writes a file for every new object: for a big configuration of
// 1C that is 150 thousand, quarter of an hour on Windows. So the objects are
// packed first, straight into one file, and git finds them all there. The
// commit is made by git itself, with the hooks and the signature its user has
// set.
func (r *Repo) FirstCommit(ctx context.Context, message string) error {
	// Without the pack the commit is the same, only slower.
	_ = r.pack(ctx)
	if _, err := r.Run(ctx, "add", "-A"); err != nil {
		return err
	}
	if _, err := r.Run(ctx, "commit", "-q", "-m", message); err != nil {
		return err
	}
	_, err := r.Run(ctx, "update-ref", "-d", packedRef)
	return err
}

// pack writes the files git does not ignore, and their folders, into one pack.
func (r *Repo) pack(ctx context.Context) error {
	out, err := r.Run(ctx, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	from, to := io.Pipe()
	go func() {
		w := bufio.NewWriterSize(to, 1<<20)
		err := r.writeImport(w, strings.Split(strings.TrimRight(out, "\x00"), "\x00"))
		to.CloseWithError(errors.Join(err, w.Flush()))
	}()
	_, err = r.run(ctx, from, "fast-import", "--quiet", "--done")
	// git may end before it has read everything: the writer must not wait.
	return errors.Join(err, from.Close())
}

// writeImport writes the files as a commit on packedRef, in the words of git
// fast-import.
func (r *Repo) writeImport(w io.Writer, files []string) error {
	_, err := fmt.Fprintf(w, "commit %s\ncommitter one <one> 0 +0000\ndata 0\n", packedRef)
	if err != nil {
		return err
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(r.Dir, filepath.FromSlash(f)))
		if err != nil {
			return err
		}
		// A path is all to the end of the line, unless it begins with a quote.
		if _, err := fmt.Fprintf(w, "M 100644 inline %s\ndata %d\n", f, len(data)); err != nil {
			return err
		}
		if _, err := w.Write(append(data, '\n')); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w, "done\n")
	return err
}
