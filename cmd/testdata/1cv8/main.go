// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Command 1cv8 passes for the Designer in the tests of one: its .cf is the
// JSON of the files of a configuration, a file base keeps two of them.
package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func main() {
	if err := designer(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// The main configuration of a base and the one of its database.
const (
	mainOf = "1Cv8.1CD"
	dbOf   = "db"
)

// spelled is what a merge writes into a new object, meaning nothing.
const spelled = "<StandardAttributes/>\n"

func designer(args []string) error {
	arg := func(key string) string {
		if i := slices.Index(args, key); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	if args[0] == "CREATEINFOBASE" {
		dir := strings.TrimPrefix(args[1], "File=")
		return errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, mainOf), []byte("{}"), 0o644))
	}
	// A line of noise, which one shows only with -v.
	if err := os.WriteFile(arg("/Out"), []byte("\ufeffНовый объект: Справочник.Шум\n"), 0o644); err != nil {
		return err
	}
	of := func(name string) string { return filepath.Join(arg("/F"), name) }
	opt := args[slices.Index(args, "/Out")+2:]
	switch opt[0] {
	case "/LoadCfg":
		return copyFile(of(mainOf), opt[1])
	case "/DumpCfg":
		return copyFile(opt[1], of(mainOf))
	case "/DumpDBCfg":
		return copyFile(opt[1], of(dbOf))
	case "/DumpConfigToFiles":
		files, err := cfFiles(of(mainOf))
		if err := errors.Join(err, os.RemoveAll(opt[1])); err != nil {
			return err
		}
		return putFiles(opt[1], files)
	case "/CompareCfg":
		side := func(which string) (map[string]string, error) {
			switch arg("-" + which + "ConfigurationType") {
			case "MainConfiguration":
				return cfFiles(of(mainOf))
			case "DBConfiguration":
				return cfFiles(of(dbOf))
			}
			return cfFiles(arg("-" + which + "File"))
		}
		a, errA := side("First")
		b, errB := side("Second")
		if err := errors.Join(errA, errB); err != nil {
			return err
		}
		return os.WriteFile(arg("-ReportFile"), []byte(compared(a, b)), 0o644)
	}
	return fmt.Errorf("fake 1cv8: %q", opt)
}

// compared is the Designer's report: the legend, then the objects that
// differ.
func compared(a, b map[string]string) string {
	all := maps.Clone(a)
	maps.Copy(all, b)
	var lines []string
	for _, f := range slices.Sorted(maps.Keys(all)) {
		if strings.ReplaceAll(a[f], spelled, "") == strings.ReplaceAll(b[f], spelled, "") {
			continue
		}
		l := "\t\t- Версия - Изменено"
		if name, ok := strings.CutPrefix(f, "Catalogs/"); ok {
			l = "\t\t- ***Справочник." + strings.TrimSuffix(name, ".xml")
		}
		lines = append(lines, l)
	}
	if len(lines) > 0 {
		lines = append([]string{"\t- ***Конфигурация.Магазин"}, lines...)
	}
	return "\ufeff\t***- Объект изменен\r\n\r\n" + strings.Join(lines, "\r\n")
}

func copyFile(dst, src string) error {
	b, err := os.ReadFile(src)
	return cmp.Or(err, os.WriteFile(dst, b, 0o644))
}

func cfFiles(cf string) (map[string]string, error) {
	b, err := os.ReadFile(cf)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	return files, json.Unmarshal(b, &files)
}

func putFiles(dir string, files map[string]string) error {
	for f, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			return err
		}
	}
	return nil
}
