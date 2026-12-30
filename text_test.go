// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// otherWords are the words that keep a letter the rule of TestKeyboardOnly
// forbids, by file. Give a reason for each.
var otherWords = map[string][]string{
	// Names of variables that one ext build looks for in the modules people
	// have already written: the page must give them letter by letter.
	"docs/extensions.md": {"Разреш\u0451нныеПользователи", "Разреш\u0451нныеРоли"},
	// A licence is given word for word.
	"agent/ui/htmx.LICENSE": {"\u201cAS IS\u201d"},
}

// TestKeyboardOnly holds every text of the repository to what a Russian
// keyboard types: ASCII, the Russian letters without \u0451 and the sign №.
// No long dashes, angle quotes, arrows, ellipses or frames. Code that has to
// know such a character writes it as an escape.
func TestKeyboardOnly(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".one", "bin":
				return filepath.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(data, 0) >= 0 { // binary
			return nil
		}
		text := strings.TrimPrefix(string(data), "\ufeff")
		for _, w := range otherWords[filepath.ToSlash(path)] {
			text = strings.ReplaceAll(text, w, "")
		}
		n := 0
		for line := range strings.Lines(text) {
			n++
			for _, r := range line {
				if !onKeyboard(r) {
					t.Errorf("%s:%d: %q (%U) in %q", path, n, r, r, strings.TrimSpace(line))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func onKeyboard(r rune) bool {
	return r < utf8.RuneSelf || r >= 'А' && r <= 'я' || r == '№'
}

func TestOnKeyboard(t *testing.T) {
	for _, r := range "aZ~\t\"-АЯаяйЙ№" {
		if !onKeyboard(r) {
			t.Errorf("%q is refused", r)
		}
	}
	for _, r := range "\u0451\u0401\u2013\u2014\u00ab\u00bb\u201d\u2026\u2190\u2192\u2194\u25b6\u2500\u2502\u2514\u00b7\u2212\u2260\ufffd" {
		if onKeyboard(r) {
			t.Errorf("%q is let through", r)
		}
	}
}
