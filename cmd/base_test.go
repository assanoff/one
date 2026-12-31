// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/assanoff/one/git"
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

// TestPlaces: where a command writes without -o and with it.
func TestPlaces(t *testing.T) {
	h := ibHome(t)
	t.Chdir(h)
	const now = `-\d{8}-\d{6}`
	for line, want := range map[string]string{
		"cfg dump -b temp":                 `/DumpCfg \S+\\temp` + now + `\.cf`,
		"cfg dump -b temp --db -o x.cf":    `/DumpDBCfg \S+\\x\.cf`,
		"base dump -b temp":                `/DumpIB \S+\\temp` + now + `\.dt`,
		"ext export -b temp":               `/DumpConfigToFiles \S+\\temp-ext -Format Hierarchical -AllExtensions`,
		"ext export Обмен -b temp":         `/DumpConfigToFiles \S+\\Обмен -Format Hierarchical -Extension Обмен`,
		"ext export Обмен -b temp -o x":    `/DumpConfigToFiles \S+\\x -Format`,
		"ext export Обмен -b temp -o conf": `/DumpConfigToFiles \S+\\conf -Format`, // named, be it with files
	} {
		code, out, stderr := run(t, append(strings.Fields(line), "-n", "--debug")...)
		if code != ExitOK || out != "" || !regexp.MustCompile(want).MatchString(stderr) {
			t.Errorf("one %s -n: exit %d, no %s in\n%s%s", line, code, want, out, stderr)
		}
	}
	if code, _, stderr := run(t, "ext", "export", "conf", "-b", "temp", "-n"); code != ExitRefused || !strings.Contains(stderr, "не пуст") {
		t.Errorf("into a folder with files nobody named: exit %d\n%s", code, stderr)
	}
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
		{[]string{"ext", "export", "-b", "temp", "-n"}, ExitOK},
		{[]string{"ext", "load", filepath.Join(h, "x.cfe"), "-b", "temp"}, ExitUsage},
		// Removing asks first; without a terminal it takes --yes.
		{[]string{"base", "rm", "temp"}, ExitUsage},
		{[]string{"base", "rm", "gone", "--yes"}, ExitNotFound},
		{[]string{"base", "copy", "gone", filepath.Join(h, "new")}, ExitNotFound},
		{[]string{"base", "create", "temp", "--from", filepath.Join(h, "none.cf")}, ExitRefused},
		{[]string{"base", "create", filepath.Join(h, "new"), "--from", filepath.Join(h, "none.cf")}, ExitNotFound},
		{[]string{"base", "restore", "temp", "--from", filepath.Join(h, "none.dt")}, ExitNotFound},
		{[]string{"ext", "build", filepath.Join(h, "none"), "--for", filepath.Join(h, "conf", "shop")}, ExitNotFound},
		// Only bases one may lose: dev and scratch.
		{[]string{"base", "rm", "copy", "--yes"}, ExitRefused},
		{[]string{"base", "rm", "live", "--yes"}, ExitRefused},
		{[]string{"base", "copy", "build", "temp"}, ExitRefused},
		{[]string{"base", "copy", "build", "live"}, ExitRefused},
		{[]string{"base", "restore", "live", "--from", filepath.Join(h, "none.dt")}, ExitRefused},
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
	notes, dump := filepath.Join(h, "temp", "заметки.txt"), filepath.Join(h, "temp", "1Cv8.dt")
	if err := errors.Join(os.WriteFile(notes, nil, 0o644), os.WriteFile(dump, nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"-n", "--yes"} {
		if code, _, stderr := run(t, "base", "rm", "temp", flag); code != ExitOK || !strings.Contains(stderr, "не только файлы базы: 1Cv8.dt, заметки.txt") {
			t.Fatalf("%s: exit %d\n%s", flag, code, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(h, "temp", "1Cv8.1CD")); !os.IsNotExist(err) {
		t.Errorf("the base file is still there: %v", err)
	}
	for _, f := range []string{notes, dump} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("somebody's file was removed: %v", err)
		}
	}
}

// TestCreateHalf: a base the platform did not finish is one's own, and the error
// has the command that removes it.
func TestCreateHalf(t *testing.T) {
	h := ibHome(t)
	exe := filepath.Join(h, "1cv8.exe")
	buildPlatform(t, exe)
	t.Setenv("ONE_PLATFORM", exe)
	t.Setenv("XDG_STATE_HOME", filepath.Join(h, "state"))
	broken, dir := filepath.Join(h, "broken.cf"), filepath.Join(h, "my new")
	if err := os.WriteFile(broken, []byte("сбой"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"base", "create", dir, "--from", broken}, {"base", "restore", dir, "--from", broken},
	} {
		if code, _, stderr := run(t, args...); code != ExitError || !strings.Contains(stderr, "one base rm '"+dir+"'") {
			t.Errorf("one %q = %d\n%s", args, code, stderr)
		}
		if code, _, stderr := run(t, "base", "rm", dir, "--yes"); code != ExitOK {
			t.Errorf("base rm = %d\n%s", code, stderr)
		}
	}
}

// TestNamedByPlace: a role holds however the base is named; a connection string
// is one for the commands of file bases too.
func TestNamedByPlace(t *testing.T) {
	h := ibHome(t)
	fakePlatform(t)
	code := filepath.Join(h, "code.bsl")
	if err := os.WriteFile(code, []byte("Результат = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	live, build := filepath.Join(h, "live"), filepath.Join(h, "build")
	for _, base := range []string{"live", live, strings.ToUpper(live), "build@" + live, "File=" + live, `File="` + live + `";`} {
		for _, args := range [][]string{
			{"exec", code},
			{"call", "М.Ф"},
			{"run", "--command", "x"},
			{"cfg", "load", code},
			{"base", "open"},
			{"base", "restore", "--from", code, "--yes"},
		} {
			code, _, stderr := run(t, append(args, "-b", base)...)
			if code != ExitRefused || !strings.Contains(stderr, "рабочая (role: prod)") {
				t.Errorf("one %s -b %s = %d\n%s", args, base, code, stderr)
			}
		}
		if code, _, stderr := run(t, "base", "rm", base, "--yes"); code != ExitRefused || !strings.Contains(stderr, "роль prod") {
			t.Errorf("base rm %s = %d\n%s", base, code, stderr)
		}
	}
	for _, base := range []string{build, "File=" + build, `File="` + build + `";`} {
		for _, args := range [][]string{{"base", "dump", "-b"}, {"base", "open", "-b"}, {"base", "check", "-b"}, {"base", "rm"}} {
			code, _, stderr := run(t, append(args, base, "-n", "--debug")...)
			if code != ExitOK || !strings.Contains(stderr, build) {
				t.Errorf("one %s %s -n = %d\n%s", args, base, code, stderr)
			}
		}
	}
}

// TestEnvProd: a project whose .env names a prod base does nothing to it,
// neither by itself nor when the base is named by what the project calls it.
func TestEnvProd(t *testing.T) {
	h := ibHome(t)
	fakePlatform(t)
	shop := filepath.Join(h, "conf", "shop")
	if err := putFiles(h, map[string]string{
		"code.bsl": "Результат = 1;", "conf/shop/.gitignore": ".one/\n.env\n", "conf/shop/.env": "ONE_IB_PATH=" + filepath.Join(h, "live") + "\n", "prod/shop.cf": "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if err := git.Init(t.Context(), shop); err != nil {
		t.Skip("нет git:", err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"}} {
		if _, err := git.Open(shop).Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(shop)
	code := filepath.Join(h, "code.bsl")
	for _, args := range [][]string{
		{"load"},
		{"load", "--full"},
		{"release"},
		{"pull"},
		{"cfg", "load", code},
		{"exec", code},
		{"exec", code, "-b", "shop-one"},
		{"call", "М.Ф"},
		{"run", "--command", "x"},
		{"base", "open"},
		{"base", "open", "--designer"},
		{"base", "restore", "shop-one", "--from", code, "--yes"},
	} {
		if code, _, stderr := run(t, args...); code != ExitRefused || !strings.Contains(stderr, "рабочая (role: prod)") {
			t.Errorf("one %s = %d\n%s", args, code, stderr)
		}
	}
	if code, _, stderr := run(t, "base", "rm", "shop-one", "--yes"); code != ExitRefused {
		t.Errorf("base rm shop-one = %d\n%s", code, stderr)
	}
}

// TestBaseRmMade: the bases one made go without a role; a role of the
// settings is stronger, and a base neither made by one nor described stays.
func TestBaseRmMade(t *testing.T) {
	h := ibHome(t)
	exe := filepath.Join(h, "1cv8.exe")
	buildPlatform(t, exe)
	t.Setenv("ONE_PLATFORM", exe)
	t.Setenv("XDG_STATE_HOME", filepath.Join(h, "state"))
	work := filepath.Join(h, "work")
	at := func(name string) string { return filepath.Join(work, name) }
	if err := os.MkdirAll(at("byhand"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"byhand/1Cv8.1CD", "x.dt"} {
		if err := os.WriteFile(at(filepath.FromSlash(f)), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(work)
	for _, args := range [][]string{
		{"base", "copy", "copy", at("copied")},
		{"base", "copy", "copy", at("copied2")},
		{"base", "create", at("created")},
		{"base", "restore", "shop", "--from", at("x.dt")}, // the data of the project, by the conventions
		{"base", "create", filepath.Join(h, "gone")},      // described: scratch
	} {
		if code, _, stderr := run(t, args...); code != ExitOK {
			t.Fatalf("one %q = %d\n%s", args, code, stderr)
		}
	}
	// The base described as data was made by one all the same.
	if err := os.WriteFile(filepath.Join(h, "copy", ".one-base"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, offered, _ := run(t, "__complete", "base", "rm", ""); !strings.Contains(offered, "shop\t") || strings.Contains(offered, "copy\t") {
		t.Errorf("Tab offers\n%s", offered)
	}
	for _, tc := range []struct {
		base string
		code int
		gone string
	}{
		{at("byhand"), ExitRefused, ""},
		{"build@byhand", ExitRefused, ""},
		{"copy", ExitRefused, ""},
		{filepath.Join(h, "copy"), ExitRefused, ""},
		{"build@" + filepath.Join(h, "copy"), ExitRefused, ""}, // described by its folder
		{"build@nosuch", ExitNotFound, ""},
		{at("copied"), ExitOK, at("copied")},
		{"copy@../work/copied2", ExitOK, at("copied2")}, // from the current folder
		{at("created"), ExitOK, at("created")},
		{"shop", ExitOK, filepath.Join(h, "shop")},
	} {
		if code, _, stderr := run(t, "base", "rm", tc.base); tc.code == ExitOK && code != ExitUsage {
			t.Errorf("base rm %s without --yes = %d\n%s", tc.base, code, stderr)
		}
		code, _, stderr := run(t, "base", "rm", tc.base, "--yes")
		if code != tc.code {
			t.Errorf("base rm %s = %d, want %d\n%s", tc.base, code, tc.code, stderr)
		}
		if _, err := os.Stat(tc.gone); tc.gone != "" && !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", tc.gone, err)
		}
	}
}
