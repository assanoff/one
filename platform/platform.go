// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package platform runs the 1C:Enterprise platform: finds the installed versions
// and starts the Designer in batch mode with its log decoded and its noise
// filtered out.
package platform

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Platform is one installed version.
type Platform struct {
	Version string
	Bin     string // its bin folder
}

// Exe is a program of the platform, e.g. 1cv8.exe; "" when it is not there.
func (p Platform) Exe(name string) string {
	path := filepath.Join(p.Bin, name)
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// Designer is 1cv8.exe, the thick client that runs the Designer.
func (p Platform) Designer() string { return p.Exe("1cv8.exe") }

// Tools names what this version has, for "platform list".
func (p Platform) Tools() []string {
	var have []string
	for _, t := range []struct{ file, name string }{
		{"1cv8.exe", "designer"},
		{"1cv8c.exe", "thin"},
		{"comcntr.dll", "com"},
		{"ibcmd.exe", "ibcmd"},
		{"rac.exe", "rac"},
		{"ras.exe", "ras"},
		{"webinst.exe", "webinst"},
	} {
		if p.Exe(t.file) != "" {
			have = append(have, t.name)
		}
	}
	return have
}

// ConnectorVersion is the platform version a comcntr.dll belongs to:
// ...\1cv8\<version>\bin\comcntr.dll.
func ConnectorVersion(dll string) string {
	return filepath.Base(filepath.Dir(filepath.Dir(dll)))
}

// Roots are the folders the platforms are installed in.
func Roots() []string {
	var roots []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if v := os.Getenv(env); v != "" {
			roots = append(roots, filepath.Join(v, "1cv8"))
		}
	}
	if len(roots) == 0 {
		roots = append(roots, `C:\Program Files\1cv8`)
	}
	return slices.Compact(roots)
}

// Installed lists the versions in roots, oldest first.
func Installed(roots []string) []Platform {
	var ps []Platform
	for _, root := range roots {
		dirs, _ := os.ReadDir(root)
		for _, d := range dirs {
			bin := filepath.Join(root, d.Name(), "bin")
			if d.IsDir() && versionParts(d.Name()) != nil && dirExists(bin) {
				ps = append(ps, Platform{Version: d.Name(), Bin: bin})
			}
		}
	}
	slices.SortFunc(ps, func(a, b Platform) int {
		return CompareVersions(a.Version, b.Version)
	})
	return ps
}

// PickDesigner chooses the platform to run the Designer with: want is a
// version, its prefix (8.3.27) or a path to 1cv8.exe; "" is the newest that
// has the Designer.
func PickDesigner(ps []Platform, want string) (Platform, error) {
	if strings.HasSuffix(strings.ToLower(want), ".exe") {
		if _, err := os.Stat(want); err != nil {
			return Platform{}, fmt.Errorf("нет %s", want)
		}
		bin := filepath.Dir(want)
		return Platform{Version: filepath.Base(filepath.Dir(bin)), Bin: bin}, nil
	}
	var found []Platform
	for _, p := range ps {
		if p.Designer() == "" {
			continue
		}
		if want == "" || p.Version == want || strings.HasPrefix(p.Version, want+".") {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		if want == "" {
			return Platform{}, errors.New("не найден ни один 1cv8.exe (Конфигуратор) в " + strings.Join(Roots(), ", "))
		}
		return Platform{}, fmt.Errorf("нет Конфигуратора версии %s (есть: %s)", want, designerVersions(ps))
	}
	return found[len(found)-1], nil
}

func designerVersions(ps []Platform) string {
	var vs []string
	for _, p := range ps {
		if p.Designer() != "" {
			vs = append(vs, p.Version)
		}
	}
	if len(vs) == 0 {
		return "ни одного"
	}
	return strings.Join(vs, ", ")
}

// CompareVersions orders 8.3.25.1336 before 8.3.27.2342; versions that do
// not parse go first.
func CompareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := range min(len(pa), len(pb)) {
		if c := cmp.Compare(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(pa), len(pb))
}

func versionParts(v string) []int {
	fields := strings.Split(v, ".")
	if len(fields) < 2 {
		return nil
	}
	parts := make([]int, len(fields))
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil
		}
		parts[i] = n
	}
	return parts
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
