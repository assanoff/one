// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build !windows

package agent

import "os"

// Protect leaves the agent's folder to its owner.
func Protect(dir string) error { return os.Chmod(dir, 0o700) }
