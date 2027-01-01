// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Command 1cv8 passes for the Designer in the tests of one: its .cf is the
// JSON of the files of a configuration, a file base keeps two of them.
package main

import (
	"cmp"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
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
	dbOf   = "1Cv8.1CL"
)

// emptyConf is the configuration of a base just made.
const emptyConf = "<MetaDataObject><Configuration><Properties><Name>Конфигурация</Name></Properties>" +
	"<ChildObjects><Language>Русский</Language></ChildObjects></Configuration></MetaDataObject>\n"

// hold is a file of a base: while it is there the platform goes on working.
const hold = "hold"

// spelled is what a merge writes into a new object, meaning nothing.
const spelled = "<StandardAttributes>как было</StandardAttributes>\n"

func designer(args []string) error {
	arg := func(key string) string {
		if i := slices.Index(args, key); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	if args[0] == "CREATEINFOBASE" {
		dir := strings.Trim(strings.TrimPrefix(args[1], "File="), "'")
		cf, _ := json.Marshal(map[string]string{root: emptyConf})
		if from := arg("/UseTemplate"); from != "" {
			var err error
			if cf, err = os.ReadFile(from); err != nil {
				return err
			}
		}
		var broken error
		if string(cf) == "сбой" { // it breaks off halfway
			broken = errors.New("fake 1cv8: the file is broken")
		}
		return errors.Join(broken, os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, mainOf), cf, 0o644),
			os.WriteFile(filepath.Join(dir, dbOf), cf, 0o644))
	}
	of := func(name string) string { return filepath.Join(arg("/F"), name) }
	for _, err := os.Stat(of(hold)); err == nil; _, err = os.Stat(of(hold)) {
		time.Sleep(10 * time.Millisecond)
	}
	if args[0] == "ENTERPRISE" { // /C is what the code says; "сбой" is how it fails
		if err := os.WriteFile(arg("/Out"), []byte("\ufeff"+arg("/C")+"\n"), 0o644); err != nil || arg("/C") != "сбой" {
			return err
		}
		return errors.New("fake 1cv8: the client failed")
	}
	// A line of noise, which one shows only with -v.
	if err := os.WriteFile(arg("/Out"), []byte("\ufeffНовый объект: Справочник.Шум\n"), 0o644); err != nil {
		return err
	}
	opt := args[slices.Index(args, "/Out")+2:]
	if slices.Contains(opt, "-Extension") { // a base does not keep them
		return nil
	}
	switch opt[0] {
	case "/CheckModules", "/IBCheckAndRepair":
		return nil
	case "/RestoreIB":
		return errors.Join(copyFile(of(mainOf), opt[1]), copyFile(of(dbOf), opt[1]))
	case "/RollbackCfg":
		return copyFile(of(mainOf), of(dbOf))
	case "/LoadCfg":
		return errors.Join(copyFile(of(mainOf), opt[1]), updated(opt, of))
	case "/DumpCfg", "/DumpIB":
		return copyFile(opt[1], of(mainOf))
	case "/DumpDBCfg":
		return copyFile(opt[1], of(dbOf))
	case "/UpdateDBCfg":
		return copyFile(of(dbOf), of(mainOf))
	case "/LoadConfigFromFiles":
		if arg("-listFile") == "" {
			return loadAll(of(mainOf), opt[1])
		}
		files, errCF := cfFiles(of(mainOf))
		list, errList := os.ReadFile(arg("-listFile"))
		if err := errors.Join(errCF, errList); err != nil {
			return err
		}
		for _, p := range strings.Fields(strings.TrimPrefix(string(list), "\ufeff")) {
			f, errRel := filepath.Rel(opt[1], p)
			text, errText := os.ReadFile(p)
			if err := errors.Join(errRel, errText); err != nil {
				return err
			}
			files[filepath.ToSlash(f)] = string(text)
		}
		b, err := json.Marshal(files)
		return errors.Join(err, os.WriteFile(of(mainOf), b, 0o644))
	case "/DumpConfigToFiles":
		files, err := cfFiles(of(mainOf))
		if err != nil {
			return err
		}
		if slices.Contains(opt, "-configDumpInfoOnly") {
			return putFiles(opt[1], map[string]string{"ConfigDumpInfo.xml": info(files)})
		}
		if list := arg("-listFile"); list != "" {
			names, err := os.ReadFile(list)
			maps.DeleteFunc(files, func(f, _ string) bool {
				return !slices.Contains(strings.Fields(strings.TrimPrefix(string(names), "\ufeff")), objectOf(f))
			})
			return errors.Join(err, putFiles(opt[1], files))
		}
		if strings.Contains(opt[1], ".one") { // the tests of a project count its own files
			files["ConfigDumpInfo.xml"] = info(files)
		}
		return errors.Join(clearDump(opt[1]), putFiles(opt[1], files))
	case "/MergeCfg":
		return merge(of(mainOf), opt[1], arg("-Settings"))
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

// updated updates the database in the run of another key, if told to.
func updated(opt []string, of func(string) string) error {
	if !slices.Contains(opt, "/UpdateDBCfg") {
		return nil
	}
	return copyFile(of(dbOf), of(mainOf))
}

// loadAll makes the main configuration the .xml files of dir.
func loadAll(base, dir string) error {
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() && strings.HasPrefix(d.Name(), ".") {
			return cmp.Or(err, filepath.SkipDir)
		}
		if filepath.Ext(path) != ".xml" || d.Name() == "ConfigDumpInfo.xml" {
			return nil
		}
		text, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = string(text)
		return err
	})
	b, _ := json.Marshal(files)
	return errors.Join(err, os.WriteFile(base, b, 0o644))
}

// clearDump removes the last dump from dir, but not what a project has there
// besides: .git, .one.
func clearDump(dir string) error {
	old, err := filepath.Glob(filepath.Join(dir, "[^.]*"))
	for _, f := range old {
		err = errors.Join(err, os.RemoveAll(f))
	}
	return err
}

// root is the file of the configuration itself.
const root = "Configuration.xml"

// objectOf is the object a file belongs to, Catalog.Товары.
func objectOf(file string) string {
	for dir, kind := range map[string]string{"Catalogs/": "Catalog.", "Roles/": "Role."} {
		if rest, ok := strings.CutPrefix(file, dir); ok {
			name, _, _ := strings.Cut(rest, "/")
			return kind + strings.TrimSuffix(name, ".xml")
		}
	}
	return "Configuration"
}

// info is the ConfigDumpInfo.xml of the files.
func info(files map[string]string) string {
	texts := map[string]string{}
	for _, f := range slices.Sorted(maps.Keys(files)) {
		texts[objectOf(f)] += files[f]
	}
	var b strings.Builder
	for _, o := range slices.Sorted(maps.Keys(texts)) {
		fmt.Fprintf(&b, "<Metadata name=\"%s\" id=\"%s\" configVersion=\"%x\"/>\n", o, o, sha1.Sum([]byte(texts[o])))
	}
	return "<ConfigDumpInfo><ConfigVersions>\n" + b.String() + "</ConfigVersions></ConfigDumpInfo>"
}

var (
	taken = regexp.MustCompile(`"([^"]+)">\s*<MergeRule>GetFromSecond`)
	right = regexp.MustCompile(`<object>\s*<name>([^<]+)</name>[^/]*</right>\s*</object>\n`)
)

// merge takes the objects of the settings from the .cf, new ones to the end
// of the list, or everything in the order of the .cf. A right on an object
// that is not there goes without a word.
func merge(base, cf, settings string) error {
	to, errTo := cfFiles(base)
	from, errFrom := cfFiles(cf)
	how, err := os.ReadFile(settings)
	if err := errors.Join(errTo, errFrom, err); err != nil {
		return err
	}
	var names []string
	for _, m := range taken.FindAllStringSubmatch(string(how), -1) {
		names = append(names, m[1])
	}
	for f, text := range from {
		kind, name, _ := strings.Cut(objectOf(f), ".")
		if !slices.Contains(names, kind+"."+name) {
			continue
		}
		if line := "<" + kind + ">" + name + "</" + kind + ">"; !strings.Contains(to[root], line) {
			to[root] = strings.Replace(to[root], "</ChildObjects>", line+"</ChildObjects>", 1)
			text += spelled
		}
		to[f] = text
	}
	if !strings.Contains(string(how), "<ObjectOrder>GetFromMainConfiguration<") {
		to[root] = from[root]
	}
	for f, text := range to {
		to[f] = right.ReplaceAllStringFunc(text, func(item string) string {
			kind, name, _ := strings.Cut(right.FindStringSubmatch(item)[1], ".")
			if !strings.Contains(to[root], "<"+kind+">"+name+"</"+kind+">") {
				return ""
			}
			return item
		})
	}
	b, err := json.Marshal(to)
	return errors.Join(err, os.WriteFile(base, b, 0o644))
}

// compared is the Designer's report: the legend, then the objects that
// differ.
func compared(a, b map[string]string) string {
	listed := regexp.MustCompile(`<ChildObjects>.*</ChildObjects>`)
	all := maps.Clone(a)
	maps.Copy(all, b)
	var lines []string
	for _, f := range slices.Sorted(maps.Keys(all)) {
		if strings.ReplaceAll(a[f], spelled, "") == strings.ReplaceAll(b[f], spelled, "") {
			continue
		}
		kind, name, _ := strings.Cut(objectOf(f), ".")
		l := map[string]string{"Catalog": "Справочник.", "Role": "Роль."}[kind] + name
		switch _, here := a[f]; {
		case f == root && listed.ReplaceAllString(a[f], "") == listed.ReplaceAllString(b[f], ""):
			continue // told by the objects
		case f == root:
			l = "Версия - Изменено"
		case !here:
			l = "<--" + l
		case b[f] == "":
			l = "-->" + l
		default:
			l = "***" + l
		}
		lines = append(lines, "\t\t- "+l)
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
