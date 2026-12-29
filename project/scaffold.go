// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"
)

// gitignore keeps the passwords of the old .env and the logs and state of
// one out of git.
var gitignore = []string{".env", ".one/"}

// gitattributes: the platform writes the dump with CRLF, BOM and here and
// there mixed line ends, and reads it byte for byte; git converts nothing.
var gitattributes = []string{
	"# 1С пишет выгрузку с CRLF, BOM и местами смешанными окончаниями строк",
	"# и читает ее байт в байт: git ничего не конвертирует. cr-at-eol нужен, чтобы",
	"# git diff не подсвечивал CR в конце строк.",
	"* -text whitespace=cr-at-eol",
}

// Scaffold writes .gitignore and .gitattributes of a project, adding only
// the lines they lack. It returns the files it changed.
func Scaffold(root string) ([]string, error) {
	var changed []string
	for _, f := range []struct {
		name  string
		lines []string
	}{{".gitignore", gitignore}, {".gitattributes", gitattributes}} {
		ok, err := ensureLines(filepath.Join(root, f.name), f.lines)
		if err != nil {
			return changed, err
		}
		if ok {
			changed = append(changed, f.name)
		}
	}
	return changed, nil
}

// ensureLines appends to a file the lines it does not have yet.
func ensureLines(path string, lines []string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	have := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	text := string(data)
	added := false
	for _, l := range lines {
		if slices.Contains(have, l) {
			continue
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += l + "\n"
		added = true
	}
	if !added {
		return false, nil
	}
	return true, fileflow.ReplaceBytes(path, []byte(text), 0o644)
}
