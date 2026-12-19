// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package ext builds configuration extensions for the configuration they
// extend and puts them into bases, takes them out and removes them.
package ext

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/assanoff/one/config"
)

// adminRole is the role an extension borrows to give administrators its
// rights; a configuration without it simply gets no such role.
const adminRole = "ПолныеПрава"

// BuildOptions say what to build and for whom.
type BuildOptions struct {
	Src    string // the extension's XML source: Configuration.xml at its root
	Target string // the XML dump of the configuration it extends (or the part Borrowed lists)
	Out    string // the folder to write; it is replaced
	Users  []string
	Roles  []string
	// Open says on purpose that every user may call the HTTP services of an
	// extension that can have no roles (compatibility 8.3.8 and below).
	Open bool
}

// Built is what Build made.
type Built struct {
	Out    string   `json:"out"`
	For    string   `json:"for"`    // the configuration's name
	Compat string   `json:"compat"` // the extension's compatibility mode
	Legacy bool     `json:"legacy"` // 8.3.8 and below: no common modules, no roles
	Admin  bool     `json:"admin"`  // ПолныеПрава borrowed
	Users  []string `json:"users,omitempty"`
	Roles  []string `json:"roles,omitempty"`
	Inline []string `json:"inline,omitempty"` // common modules moved into HTTP services
}

// Build writes the extension in o.Src, made for the configuration in
// o.Target, into o.Out. An extension repeats a few properties of the
// configuration it extends — its run mode and interface compatibility
// mode, the UUIDs of the objects it borrows — and may not have a
// compatibility mode above the configuration's; everything else, the UUIDs
// of its own objects included, stays as in the source, so a role given to
// users survives a rebuild.
//
// At compatibility 8.3.8 and below an extension may hold neither common
// modules nor roles. Then the code of each common module moves into the
// HTTP services that call it, and the roles go; the services are then open
// to every user of the base, so Users or Roles (checked by the service
// module, in its lines РазрешённыеПользователи and РазрешённыеРоли), or
// Open, must be given.
//
// It is the build step of conf\mcp (build.py), for any extension.
func Build(o BuildOptions) (*Built, error) {
	ext, err := readSource(o.Src)
	if err != nil {
		return nil, err
	}
	target, err := readTarget(o.Target)
	if err != nil {
		return nil, err
	}
	// Neither above the configuration's own mode nor above the one it sets
	// for its extensions.
	compat := target.extCompat
	if target.compat != "DontUse" && slices.Compare(version(target.compat), version(compat)) < 0 {
		compat = target.compat
	}
	legacy := slices.Compare(version(compat), []int{8, 3, 8}) <= 0
	b := &Built{Out: o.Out, For: target.name, Compat: compat, Legacy: legacy, Users: o.Users, Roles: o.Roles}
	for _, r := range o.Roles {
		if r != adminRole && !slices.Contains(ext.roles, r) && target.uuid("Role", r) == "" {
			return nil, config.NotFound("в конфигурации %s нет роли %s", target.name, r)
		}
	}
	if b.Legacy && len(ext.services) > 0 && len(o.Users)+len(o.Roles) == 0 && !o.Open {
		return nil, config.Refused("%s в режиме совместимости %s: ролей в расширении тогда быть не может, "+
			"и HTTP-сервисы будут открыты любому пользователю базы — укажите --users и/или --roles, "+
			"кому можно, или --open, чтобы разрешить всем", target.name, compat)
	}
	// Every borrowed object must be in the configuration; a role may be
	// missing (it is then dropped), anything else may not.
	uuids := map[string]string{}
	for _, obj := range ext.borrowed {
		u := target.uuid(obj.kind, obj.name)
		switch {
		case u != "":
			uuids[obj.file] = u
		case obj.kind != "Role":
			return nil, config.NotFound("в конфигурации %s нет %s.%s, а расширение его заимствует",
				target.name, obj.kind, obj.name)
		}
	}
	if err := replaceOut(o.Out); err != nil {
		return nil, err
	}
	if err := os.CopyFS(o.Out, os.DirFS(o.Src)); err != nil {
		return nil, fmt.Errorf("копия %s → %s: %w", o.Src, o.Out, err)
	}
	cfgPath := filepath.Join(o.Out, "Configuration.xml")
	cfg, err := read(cfgPath)
	if err != nil {
		return nil, err
	}
	for name, value := range map[string]string{
		"ConfigurationExtensionCompatibilityMode": compat,
		"DefaultRunMode":             target.runMode,
		"InterfaceCompatibilityMode": target.uiMode,
	} {
		if cfg, err = setProp(cfg, name, value); err != nil {
			return nil, err
		}
	}
	for _, obj := range ext.borrowed {
		u, ok := uuids[obj.file]
		if !ok || b.Legacy && obj.kind == "Role" {
			cfg = dropObject(o.Out, cfg, obj.kind, obj.name)
			continue
		}
		if err := rewrite(filepath.Join(o.Out, obj.file), func(s string) (string, error) {
			return setProp(s, "ExtendedConfigurationObject", u)
		}); err != nil {
			return nil, err
		}
		b.Admin = b.Admin || obj.kind == "Role" && obj.name == adminRole
	}
	if err := allow(o.Out, ext.services, o.Users, o.Roles); err != nil {
		return nil, err
	}
	if b.Legacy {
		if cfg, err = inline(o.Out, cfg, ext); err != nil {
			return nil, err
		}
		b.Inline = ext.modules
		for _, r := range ext.roles {
			cfg = dropObject(o.Out, cfg, "Role", r)
		}
	}
	removeIfEmpty(filepath.Join(o.Out, "Roles"))
	return b, write(cfgPath, cfg)
}

// source is what Build needs to know of the extension.
type source struct {
	borrowed []object // objects with ExtendedConfigurationObject
	roles    []string // its own roles
	modules  []string // its common modules
	services []string // its HTTP services
}

type object struct{ kind, name, file string } // file: relative, e.g. Roles/ПолныеПрава.xml

var (
	rootTag  = regexp.MustCompile(`<MetaDataObject[^>]*>\s*<(\w+) uuid="([^"]+)"`)
	adopted  = regexp.MustCompile(`<ObjectBelonging>Adopted</ObjectBelonging>`)
	extended = regexp.MustCompile(`<ExtendedConfigurationObject>`)
	nameProp = regexp.MustCompile(`<Name>([^<]*)</Name>`)
)

func readSource(dir string) (*source, error) {
	if _, err := os.Stat(filepath.Join(dir, "Configuration.xml")); err != nil {
		return nil, config.NotFound("нет %s: укажите каталог XML-выгрузки расширения",
			filepath.Join(dir, "Configuration.xml"))
	}
	files, err := filepath.Glob(filepath.Join(dir, "*", "*.xml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	s := &source{}
	for _, f := range files {
		text, err := read(f)
		if err != nil {
			return nil, err
		}
		m := rootTag.FindStringSubmatch(text)
		n := nameProp.FindStringSubmatch(text)
		if m == nil || n == nil {
			continue
		}
		rel, err := filepath.Rel(dir, f)
		if err != nil {
			return nil, err
		}
		obj := object{kind: m[1], name: n[1], file: filepath.ToSlash(rel)}
		if adopted.MatchString(text) && extended.MatchString(text) {
			s.borrowed = append(s.borrowed, obj)
			continue
		}
		switch obj.kind {
		case "Role":
			s.roles = append(s.roles, obj.name)
		case "CommonModule":
			s.modules = append(s.modules, obj.name)
		case "HTTPService":
			s.services = append(s.services, obj.name)
		}
	}
	return s, nil
}

// Borrowed lists the objects of the configuration the extension in src
// borrows, as Kind.Name: what a dump of the configuration for Build must
// hold besides Configuration.
func Borrowed(src string) ([]string, error) {
	s, err := readSource(src)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, o := range s.borrowed {
		names = append(names, o.kind+"."+o.name)
	}
	return names, nil
}

// target is what Build needs to know of the configuration it extends.
type target struct {
	dir                     string
	name, extCompat, compat string
	runMode, uiMode         string
}

func readTarget(dir string) (*target, error) {
	path := filepath.Join(dir, "Configuration.xml")
	text, err := read(path)
	if err != nil {
		return nil, config.NotFound("нет %s: укажите каталог XML-выгрузки конфигурации или базу", path)
	}
	t := &target{dir: dir}
	for _, p := range []struct {
		name string
		to   *string
	}{
		{"Name", &t.name},
		{"ConfigurationExtensionCompatibilityMode", &t.extCompat},
		{"CompatibilityMode", &t.compat},
		{"DefaultRunMode", &t.runMode},
		{"InterfaceCompatibilityMode", &t.uiMode},
	} {
		m := regexp.MustCompile(`<` + p.name + `>([^<]*)</` + p.name + `>`).FindStringSubmatch(text)
		if m == nil {
			return nil, fmt.Errorf("нет <%s> в %s", p.name, path)
		}
		*p.to = m[1]
	}
	return t, nil
}

// folder is the folder of a dump that holds objects of a kind: the plural,
// irregular for a few.
func folder(kind string) string {
	switch kind {
	case "ChartOfAccounts", "ChartOfCharacteristicTypes", "ChartOfCalculationTypes":
		return strings.Replace(kind, "ChartOf", "ChartsOf", 1)
	case "BusinessProcess":
		return "BusinessProcesses"
	}
	return kind + "s"
}

// uuid is the UUID of an object of the configuration, "" if it has none.
func (t *target) uuid(kind, name string) string {
	text, err := read(filepath.Join(t.dir, folder(kind), name+".xml"))
	if err != nil {
		return ""
	}
	m := rootTag.FindStringSubmatch(text)
	if m == nil || m[1] != kind {
		return ""
	}
	return m[2]
}

// version reads Version8_3_12 as [8 3 12], so that modes compare.
func version(mode string) []int {
	var v []int
	for _, p := range digits.FindAllString(mode, -1) {
		n, _ := strconv.Atoi(p)
		v = append(v, n)
	}
	return v
}

var digits = regexp.MustCompile(`\d+`)

// setProp replaces the value of the one <name> element in s.
func setProp(s, name, value string) (string, error) {
	re := regexp.MustCompile(`<` + name + `>[^<]*</` + name + `>`)
	if n := len(re.FindAllStringIndex(s, -1)); n != 1 {
		return "", fmt.Errorf("в исходниках расширения ожидался один <%s>, найдено %d", name, n)
	}
	return re.ReplaceAllLiteralString(s, "<"+name+">"+value+"</"+name+">"), nil
}

// dropObject removes an object of the extension: its file, its folder and
// its line in Configuration.xml.
func dropObject(out, cfg, kind, name string) string {
	dir := filepath.Join(out, folder(kind))
	_ = os.Remove(filepath.Join(dir, name+".xml"))
	_ = os.RemoveAll(filepath.Join(dir, name))
	return regexp.MustCompile(`\s*<`+kind+`>`+regexp.QuoteMeta(name)+`</`+kind+`>`).ReplaceAllString(cfg, "")
}

// allow puts the users and roles allowed in into the lines
// РазрешённыеПользователи and РазрешённыеРоли of the HTTP service modules.
func allow(out string, services, users, roles []string) error {
	found := false
	for _, svc := range services {
		path := filepath.Join(out, "HTTPServices", svc, "Ext", "Module.bsl")
		text, err := read(path)
		if err != nil {
			continue
		}
		changed := text
		for _, v := range []struct {
			name   string
			values []string
		}{{"РазрешённыеПользователи", users}, {"РазрешённыеРоли", roles}} {
			line := "\t" + v.name + ` = "";`
			switch strings.Count(changed, line) {
			case 0:
				continue
			case 1:
				found = true
				lit := strings.ReplaceAll(strings.Join(v.values, ","), `"`, `""`)
				changed = strings.Replace(changed, line, "\t"+v.name+` = "`+lit+`";`, 1)
			default:
				return fmt.Errorf("в %s строка %q не одна", path, line)
			}
		}
		if changed != text {
			if err := write(path, changed); err != nil {
				return err
			}
		}
	}
	if !found && len(users)+len(roles) > 0 {
		return config.Refused("в HTTP-сервисах расширения нет строк РазрешённыеПользователи = \"\" и " +
			"РазрешённыеРоли = \"\": --users и --roles задать некуда")
	}
	return nil
}

// inline moves the code of every common module into the HTTP service
// modules that call it: at 8.3.8 and below an extension may hold no common
// modules, but may hold HTTP services.
func inline(out, cfg string, ext *source) (string, error) {
	for _, m := range ext.modules {
		code, err := read(filepath.Join(out, "CommonModules", m, "Ext", "Module.bsl"))
		if err != nil {
			return "", err
		}
		code = strings.ReplaceAll(code, ") Экспорт\r\n", ")\r\n")
		note := "// Собрано one ext build для режима совместимости 8.3.8 и ниже: общих модулей\r\n" +
			"// в расширении тогда быть не может, и код модуля " + m + " встроен сюда.\r\n\r\n"
		used := false
		for _, svc := range ext.services {
			path := filepath.Join(out, "HTTPServices", svc, "Ext", "Module.bsl")
			text, err := read(path)
			if err != nil || !strings.Contains(text, m+".") {
				continue
			}
			used = true
			text = strings.ReplaceAll(text, "в общем модуле "+m+".", "ниже в этом же модуле.")
			text = strings.ReplaceAll(text, m+".", "")
			text = strings.TrimRight(text, "\r\n") + "\r\n\r\n" + note + code
			if err := write(path, text); err != nil {
				return "", err
			}
		}
		if !used {
			return "", config.Refused("общий модуль %s расширения не вызывается из HTTP-сервисов: "+
				"при режиме совместимости 8.3.8 и ниже его некуда встроить", m)
		}
		cfg = dropObject(out, cfg, "CommonModule", m)
	}
	removeIfEmpty(filepath.Join(out, "CommonModules"))
	return cfg, nil
}

// replaceOut clears the output folder: only an earlier build (a dump of
// an extension) or an empty folder, never anything else by mistake.
func replaceOut(out string) error {
	entries, err := os.ReadDir(out)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		cfg, err := read(filepath.Join(out, "Configuration.xml"))
		if err != nil || !adopted.MatchString(cfg) {
			return config.Refused("%s не пуст и не сборка расширения — укажите другой каталог -o", out)
		}
	}
	return os.RemoveAll(out)
}

func removeIfEmpty(dir string) {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		_ = os.Remove(dir)
	}
}

const bom = "\ufeff"

// read reads a source file without its BOM.
func read(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(string(data), bom), nil
}

// write writes a file the way the Designer does: UTF-8 with a BOM.
func write(path, text string) error {
	return os.WriteFile(path, []byte(bom+text), 0o644)
}

// rewrite changes a file in place.
func rewrite(path string, f func(string) (string, error)) error {
	text, err := read(path)
	if err != nil {
		return err
	}
	if text, err = f(text); err != nil {
		return err
	}
	return write(path, text)
}
