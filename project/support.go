// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// Locked reports whether the configuration dumped into root is on support
// of its vendor with changes closed: the platform then loads no edit into
// it. Ext/ParentConfigurations.bin says so in its second value: {6,1,...
// closed, {6,0,... open or without support.
func Locked(root string) bool {
	f, err := os.Open(filepath.Join(root, "Ext", "ParentConfigurations.bin"))
	if err != nil {
		return false
	}
	defer f.Close() //nolint:errcheck // read only
	head := make([]byte, 32)
	n, _ := f.Read(head)
	_, rest, ok := bytes.Cut(head[:n], []byte(","))
	return ok && bytes.HasPrefix(rest, []byte("1,"))
}

// OpenSupport says how changes are opened, and what has to follow for git to
// have it too.
const OpenSupport = "one base open --designer, меню Конфигурация > Поддержка > Настройка поддержки, " +
	"\"Включить возможность изменения\", затем one cfg export и коммит"

// closedObject reports whether the platform has refused a load for an object
// closed to changes by the vendor's support.
func closedObject(lines []string) bool {
	for _, l := range lines {
		if strings.Contains(l, "редактирование объекта метаданных") && strings.Contains(l, "запрещено") {
			return true
		}
	}
	return false
}
