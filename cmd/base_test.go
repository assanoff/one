// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ibHome is emptyHome with file bases of every role, each a folder with an
// empty base file: enough for the commands to stop or go on as they would.
func ibHome(t *testing.T) string {
	t.Helper()
	h := emptyHome(t)
	var yml strings.Builder
	yml.WriteString("bases:\n")
	for name, role := range map[string]string{"live": "prod", "copy": "data", "build": "dev", "temp": "scratch"} {
		dir := filepath.Join(h, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "1Cv8.1CD"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		yml.WriteString("  " + name + ":\n    file: '" + dir + "'\n    role: " + role + "\n")
	}
	yml.WriteString("  gone:\n    file: '" + filepath.Join(h, "gone") + "'\n    role: scratch\n")
	file := filepath.Join(h, "config.yaml")
	if err := os.WriteFile(file, []byte(yml.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONE_CONFIG", file)
	return h
}

func TestIBExitCodes(t *testing.T) {
	h := ibHome(t)
	src := filepath.Join(h, "ext")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"ib", "rm", "-h"}, ExitOK},
		{[]string{"base", "rm"}, ExitUsage},
		{[]string{"base", "open", "-b", "temp", "--thin", "--designer"}, ExitUsage},
		{[]string{"base", "open", "-b", "temp", "--designer", "--jobs"}, ExitUsage},
		{[]string{"ext", "build", src}, ExitUsage},
		{[]string{"ext", "rm", "-b", "temp"}, ExitUsage},
		{[]string{"ext", "load", filepath.Join(h, "x.cfe"), "-b", "temp"}, ExitUsage},
		// Removing asks first; without a terminal it takes --yes.
		{[]string{"base", "rm", "temp"}, ExitUsage},
		{[]string{"base", "rm", "gone", "--yes"}, ExitNotFound},
		{[]string{"base", "copy", "gone", filepath.Join(h, "new")}, ExitNotFound},
		{[]string{"base", "create", "temp", "--from", filepath.Join(h, "none.cf")}, ExitRefused},
		{[]string{"base", "create", filepath.Join(h, "new"), "--from", filepath.Join(h, "none.cf")}, ExitNotFound},
		{[]string{"base", "restore", filepath.Join(h, "none.dt"), "-b", "temp"}, ExitNotFound},
		{[]string{"ext", "build", filepath.Join(h, "none"), "--for", filepath.Join(h, "conf", "shop")}, ExitNotFound},
		// Only bases one may lose: dev and scratch.
		{[]string{"base", "rm", "copy", "--yes"}, ExitRefused},
		{[]string{"base", "rm", "live", "--yes"}, ExitRefused},
		{[]string{"base", "copy", "build", "temp"}, ExitRefused},
		{[]string{"base", "copy", "build", "live"}, ExitRefused},
		{[]string{"base", "restore", filepath.Join(h, "none.dt"), "-b", "live"}, ExitRefused},
		{[]string{"base", "open", "-b", "live"}, ExitRefused},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			if got, _, stderr := run(t, tc.args...); got != tc.code {
				t.Errorf("exit %d, want %d\n%s", got, tc.code, stderr)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(h, "temp", "1Cv8.1CD")); err != nil {
		t.Errorf("a base was removed: %v", err)
	}
}

// A scratch base goes with --yes, and only the platform's files go.
func TestBaseRm(t *testing.T) {
	h := ibHome(t)
	notes := filepath.Join(h, "temp", "заметки.txt")
	if err := os.WriteFile(notes, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := run(t, "base", "rm", "temp", "--yes"); code != ExitOK {
		t.Fatalf("exit %d\n%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(h, "temp", "1Cv8.1CD")); !os.IsNotExist(err) {
		t.Errorf("the base file is still there: %v", err)
	}
	if _, err := os.Stat(notes); err != nil {
		t.Errorf("somebody's file was removed: %v", err)
	}
}
