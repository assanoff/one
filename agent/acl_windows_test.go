// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build windows

package agent

import (
	"os/exec"
	"strings"
	"testing"
)

// TestAccess: a folder agent init has made is nobody's but its own people's;
// let the users of the machine in, and it is told.
func TestAccess(t *testing.T) {
	dir := t.TempDir()
	if err := Protect(dir); err != nil {
		t.Fatal(err)
	}
	open, named, err := Access(dir)
	if err != nil || len(open) > 0 || len(named) != 3 {
		t.Fatalf("Access = %q, %q, %v", open, named, err)
	}
	// S-1-5-32-545: the users of the machine, whatever its language.
	out, err := exec.CommandContext(t.Context(), "icacls", dir, "/grant", "*S-1-5-32-545:(OI)(CI)R").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if open, named, err = Access(dir); err != nil || len(open) != 1 || strings.Contains(strings.Join(named, " "), open[0]) {
		t.Errorf("Access = %q, %q, %v", open, named, err)
	}
	if free, err := DiskFree(dir); err != nil || free == 0 {
		t.Errorf("DiskFree = %d, %v", free, err)
	}
}
