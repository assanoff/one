// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build !windows

package agent

import (
	"errors"
	"os"
)

// Protect leaves the agent's folder to its owner.
func Protect(dir string) error { return os.Chmod(dir, 0o700) }

// Access tells who may read the agent's folder besides its owner.
func Access(dir string) (open, named []string, err error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, nil, err
	}
	if st.Mode().Perm()&0o007 != 0 {
		open = append(open, "все")
	}
	if st.Mode().Perm()&0o070 != 0 {
		named = append(named, "группа каталога")
	}
	return open, append(named, "владелец"), nil
}

// DiskFree is Windows only.
func DiskFree(string) (uint64, error) { return 0, errors.ErrUnsupported }
