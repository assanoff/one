// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package ext

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
)

const head = `<?xml version="1.0" encoding="UTF-8"?>` + "\r\n" +
	`<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" version="2.20">` + "\r\n"

// files writes name → content under dir, each with a BOM, as the Designer.
func files(t *testing.T, dir string, fs map[string]string) {
	t.Helper()
	for name, text := range fs {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(bom+text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func obj(kind, uuid, name, props string) string {
	return head + "\t<" + kind + ` uuid="` + uuid + `">` + "\r\n\t\t<Properties>\r\n" + props +
		"\t\t\t<Name>" + name + "</Name>\r\n\t\t</Properties>\r\n\t</" + kind + ">\r\n</MetaDataObject>"
}

func borrowed(kind, uuid, name string) string {
	return obj(kind, uuid, name, "\t\t\t<ObjectBelonging>Adopted</ObjectBelonging>\r\n"+
		"\t\t\t<ExtendedConfigurationObject>00000000-0000-0000-0000-000000000000</ExtendedConfigurationObject>\r\n")
}

// extension is an extension with an HTTP API: borrowed Русский and
// ПолныеПрава, an own role, a common module and an HTTP service calling it.
func extension(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files(t, dir, map[string]string{
		"Configuration.xml": head + "\t<Configuration uuid=\"e0\">\r\n\t\t<Properties>\r\n" +
			"\t\t\t<ObjectBelonging>Adopted</ObjectBelonging>\r\n\t\t\t<Name>MCP</Name>\r\n" +
			"\t\t\t<ConfigurationExtensionCompatibilityMode>Version8_3_12</ConfigurationExtensionCompatibilityMode>\r\n" +
			"\t\t\t<DefaultRunMode>ManagedApplication</DefaultRunMode>\r\n" +
			"\t\t\t<InterfaceCompatibilityMode>TaxiEnableVersion8_2</InterfaceCompatibilityMode>\r\n" +
			"\t\t</Properties>\r\n\t\t<ChildObjects>\r\n\t\t\t<Language>Русский</Language>\r\n" +
			"\t\t\t<Role>ПолныеПрава</Role>\r\n\t\t\t<Role>api_Чтение</Role>\r\n" +
			"\t\t\t<CommonModule>api_Сервер</CommonModule>\r\n\t\t\t<HTTPService>api_Сервис</HTTPService>\r\n" +
			"\t\t</ChildObjects>\r\n\t</Configuration>\r\n</MetaDataObject>",
		"Languages/Русский.xml":            borrowed("Language", "e1", "Русский"),
		"Roles/ПолныеПрава.xml":            borrowed("Role", "e2", "ПолныеПрава"),
		"Roles/ПолныеПрава/Ext/Rights.xml": "<Rights/>",
		"Roles/api_Чтение.xml":             obj("Role", "e3", "api_Чтение", ""),
		"Roles/api_Чтение/Ext/Rights.xml":  "<Rights/>",
		"CommonModules/api_Сервер.xml":     obj("CommonModule", "e4", "api_Сервер", ""),
		"CommonModules/api_Сервер/Ext/Module.bsl": "Функция ОбработатьЗапрос(Тело) Экспорт\r\n" +
			"\tВозврат Тело;\r\nКонецФункции\r\n",
		"HTTPServices/api_Сервис.xml": obj("HTTPService", "e5", "api_Сервис", ""),
		"HTTPServices/api_Сервис/Ext/Module.bsl": "// Разбор – в общем модуле api_Сервер.\r\n" +
			"Функция ОбработатьPOST(Запрос)\r\n\tВозврат api_Сервер.ОбработатьЗапрос(Запрос);\r\nКонецФункции\r\n" +
			"Функция ДоступРазрешен()\r\n\tРазрешённыеПользователи = \"\";\r\n\tРазрешённыеРоли = \"\";\r\n" +
			"КонецФункции\r\n",
	})
	return dir
}

// configuration is a dump of a configuration in compatibility mode compat;
// admin says whether it has the role ПолныеПрава.
func configuration(t *testing.T, compat string, admin bool) string {
	t.Helper()
	dir := t.TempDir()
	fs := map[string]string{
		"Configuration.xml": head + "\t<Configuration uuid=\"c0\">\r\n\t\t<Properties>\r\n" +
			"\t\t\t<Name>Торговля</Name>\r\n" +
			"\t\t\t<ConfigurationExtensionCompatibilityMode>Version8_3_27</ConfigurationExtensionCompatibilityMode>\r\n" +
			"\t\t\t<DefaultRunMode>OrdinaryApplication</DefaultRunMode>\r\n" +
			"\t\t\t<InterfaceCompatibilityMode>Version8_2</InterfaceCompatibilityMode>\r\n" +
			"\t\t\t<CompatibilityMode>" + compat + "</CompatibilityMode>\r\n" +
			"\t\t</Properties>\r\n\t</Configuration>\r\n</MetaDataObject>",
		"Languages/Русский.xml": obj("Language", "c1-lang", "Русский", ""),
		"Roles/Бухгалтер.xml":   obj("Role", "c3-acc", "Бухгалтер", ""),
	}
	if admin {
		fs["Roles/ПолныеПрава.xml"] = obj("Role", "c2-admin", "ПолныеПрава", "")
	}
	files(t, dir, fs)
	return dir
}

func readOut(t *testing.T, out, name string) string {
	t.Helper()
	s, err := read(filepath.Join(out, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func exists(out, name string) bool {
	_, err := os.Stat(filepath.Join(out, filepath.FromSlash(name)))
	return err == nil
}

// TestTargetUUID finds objects of the configuration in their folders, the
// irregular plurals among them.
func TestTargetUUID(t *testing.T) {
	objects := []struct{ folder, kind, name, uuid string }{
		{"FilterCriteria", "FilterCriterion", "ПоДате", "f1"},
		{"ChartsOfAccounts", "ChartOfAccounts", "Основной", "a1"},
		{"BusinessProcesses", "BusinessProcess", "Задание", "b1"},
		{"CommonModules", "CommonModule", "Общий", "m1"},
	}
	dir := t.TempDir()
	for _, o := range objects {
		files(t, dir, map[string]string{o.folder + "/" + o.name + ".xml": obj(o.kind, o.uuid, o.name, "")})
	}
	tg := &target{dir: dir}
	for _, o := range objects {
		if got := tg.uuid(o.kind, o.name); got != o.uuid {
			t.Errorf("uuid(%s, %s) = %q, want %q", o.kind, o.name, got, o.uuid)
		}
	}
}

func TestBuildModern(t *testing.T) {
	for _, tt := range []struct {
		name   string
		compat string
		admin  bool
		want   string // the extension's compatibility mode
	}{
		{"mode of the configuration", "Version8_3_15", true, "Version8_3_15"},
		{"mode for extensions", "DontUse", true, "Version8_3_27"},
		{"two-digit part", "Version8_3_9", true, "Version8_3_9"},
		{"no admin role", "Version8_3_15", false, "Version8_3_15"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			b, err := Build(BuildOptions{Src: extension(t), Target: configuration(t, tt.compat, tt.admin), Out: out})
			if err != nil {
				t.Fatal(err)
			}
			if b.Compat != tt.want || b.Legacy || b.Admin != tt.admin || b.For != "Торговля" {
				t.Errorf("Build = %+v, want compat %s, not legacy, admin %v", b, tt.want, tt.admin)
			}
			cfg := readOut(t, out, "Configuration.xml")
			for _, want := range []string{
				"<ConfigurationExtensionCompatibilityMode>" + tt.want + "<",
				"<DefaultRunMode>OrdinaryApplication<", "<InterfaceCompatibilityMode>Version8_2<",
				"<CommonModule>api_Сервер<", "<Role>api_Чтение<",
			} {
				if !strings.Contains(cfg, want) {
					t.Errorf("Configuration.xml has no %s", want)
				}
			}
			if lang := readOut(t, out, "Languages/Русский.xml"); !strings.Contains(lang, ">c1-lang<") {
				t.Errorf("Русский borrows not the configuration's language:\n%s", lang)
			}
			if got := strings.Contains(cfg, "<Role>ПолныеПрава<"); got != tt.admin {
				t.Errorf("ПолныеПрава in Configuration.xml = %v, want %v", got, tt.admin)
			}
			if got := exists(out, "Roles/ПолныеПрава"); got != tt.admin {
				t.Errorf("Roles/ПолныеПрава = %v, want %v", got, tt.admin)
			}
			if tt.admin && !strings.Contains(readOut(t, out, "Roles/ПолныеПрава.xml"), ">c2-admin<") {
				t.Error("ПолныеПрава borrows not the configuration's role")
			}
		})
	}
}

func TestBuildLegacy(t *testing.T) {
	src := extension(t)
	out := filepath.Join(t.TempDir(), "out")
	b, err := Build(BuildOptions{
		Src: src, Target: configuration(t, "Version8_3_7", true), Out: out,
		Users: []string{"api", `a"b`}, Roles: []string{"Бухгалтер"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !b.Legacy || b.Compat != "Version8_3_7" || b.Admin {
		t.Errorf("Build = %+v, want legacy 8.3.7 without admin", b)
	}
	cfg := readOut(t, out, "Configuration.xml")
	for _, gone := range []string{"<Role>", "<CommonModule>"} {
		if strings.Contains(cfg, gone) {
			t.Errorf("Configuration.xml still has %s:\n%s", gone, cfg)
		}
	}
	for _, gone := range []string{"Roles", "CommonModules"} {
		if exists(out, gone) {
			t.Errorf("%s left in the build", gone)
		}
	}
	svc := readOut(t, out, "HTTPServices/api_Сервис/Ext/Module.bsl")
	for _, want := range []string{
		"Возврат ОбработатьЗапрос(Запрос);", "// Разбор – ниже в этом же модуле.",
		"Функция ОбработатьЗапрос(Тело)\r\n", `РазрешённыеПользователи = "api,a""b";`,
		`РазрешённыеРоли = "Бухгалтер";`,
	} {
		if !strings.Contains(svc, want) {
			t.Errorf("service module has no %q:\n%s", want, svc)
		}
	}
	if strings.Contains(svc, "Экспорт") || strings.Contains(svc, "api_Сервер.") {
		t.Errorf("service module still calls or exports the common module:\n%s", svc)
	}
	if _, err := os.Stat(filepath.Join(src, "Roles")); err != nil {
		t.Error("the source was changed")
	}
}

func TestBuildRefuses(t *testing.T) {
	noLang := configuration(t, "Version8_3_15", true)
	if err := os.Remove(filepath.Join(noLang, "Languages", "Русский.xml")); err != nil {
		t.Fatal(err)
	}
	stranger := t.TempDir()
	files(t, stranger, map[string]string{"notes.txt": "чужое"})
	earlier := filepath.Join(t.TempDir(), "out")
	if _, err := Build(BuildOptions{Src: extension(t), Target: configuration(t, "DontUse", true), Out: earlier}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		o    BuildOptions
		want error
	}{
		{"legacy without users", BuildOptions{Target: configuration(t, "Version8_3_7", true)}, config.ErrRefused},
		{"no such role", BuildOptions{Roles: []string{"Нет"}}, config.ErrNotFound},
		{"borrowed language missing", BuildOptions{Target: noLang}, config.ErrNotFound},
		{"out is somebody's folder", BuildOptions{Out: stranger}, config.ErrRefused},
		{"no source", BuildOptions{Src: t.TempDir()}, config.ErrNotFound},
		{"earlier build is replaced", BuildOptions{Out: earlier}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := tt.o
			if o.Src == "" {
				o.Src = extension(t)
			}
			if o.Target == "" {
				o.Target = configuration(t, "Version8_3_15", true)
			}
			if o.Out == "" {
				o.Out = filepath.Join(t.TempDir(), "out")
			}
			_, err := Build(o)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Fatalf("Build: %v, want %v", err, tt.want)
			}
			if tt.name == "out is somebody's folder" && !exists(stranger, "notes.txt") {
				t.Error("somebody's file was removed")
			}
		})
	}
}
