// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/git"
)

// A module saved with LF, on Linux or by sed, comes back from the base with
// CRLF: 8.3.27 ends every line of a module so when it reads it from XML. Git
// would never have what the base has, and release would take it for an edit
// made there. So the modules of a load get CRLF in the tree before it, and
// the commit has what the base has. No other text is touched: a text
// template keeps its line ends in the base, and XML is compared without them.

// isModule reports whether the file of a dump is a module.
func isModule(file string) bool { return strings.HasSuffix(file, ".bsl") }

// crlf is the text of a module as the base gives it back: a CR alone stays.
func crlf(text []byte) []byte {
	return bytes.ReplaceAll(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
}

// unended reports whether the blob in the tree, work, is a module that the
// base has with other line ends and nothing else: the tree is to get them.
func unended(ctx context.Context, s *git.Repo, file, base, work string) bool {
	if !isModule(file) || base == "" || work == "" {
		return false
	}
	b, errB := s.Bytes(ctx, "cat-file", "blob", base)
	w, errW := s.Bytes(ctx, "cat-file", "blob", work)
	return errB == nil && errW == nil && !bytes.Equal(crlf(w), w) && bytes.Equal(crlf(b), crlf(w))
}

// endLines ends the lines of the modules with CRLF in the tree: those of the
// plan to load, and those the plan has found to differ in nothing else.
func (p *Project) endLines(pl *Plan) error {
	if p.Preview {
		return nil
	}
	files := slices.Concat(pl.LineEnds, pl.Files)
	if pl.Full != "" {
		var err error
		if files, err = configFiles(p.Root); err != nil {
			return err
		}
	}
	pl.LineEnds = nil
	for _, f := range files {
		if !isModule(f) {
			continue
		}
		path := filepath.Join(p.Root, filepath.FromSlash(f))
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		ended := crlf(text)
		if bytes.Equal(ended, text) {
			continue
		}
		if err := fileflow.ReplaceBytes(path, ended, 0o644); err != nil {
			return err
		}
		pl.LineEnds = append(pl.LineEnds, f)
	}
	if len(pl.LineEnds) > 0 && p.Runner.Verbose {
		p.Say("Концы строк приведены к CRLF, как их пишет 1С, файлов: %d", len(pl.LineEnds))
		p.Line("%s", strings.TrimSpace(firstLines(pl.LineEnds, 20)))
	}
	return nil
}
