// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDecodeLog(t *testing.T) {
	utf := append([]byte{0xEF, 0xBB, 0xBF}, []byte("Загрузка завершена\r\n")...)
	if got := DecodeLog(utf); got != "Загрузка завершена\n" {
		t.Errorf("UTF-8 with BOM: %q", got)
	}
	// "Ошибка №1" in Windows-1251.
	cp := []byte{0xCE, 0xF8, 0xE8, 0xE1, 0xEA, 0xE0, ' ', 0xB9, '1'}
	if got := DecodeLog(cp); got != "Ошибка №1" {
		t.Errorf("Windows-1251: %q", got)
	}
}

func TestFilter(t *testing.T) {
	log := strings.Join([]string{
		"Реструктуризация информационной базы",
		"Новый объект: Справочник.Номенклатура",
		"Конфигурация содержит объекты метаданных, длина имен которых превышает 80 символов",
		"ОченьДлинноеИмяРеквизита_1",
		"Возможны проблемы при работе",
		"ОбщаяКартинка.Лого: Имя не уникально!",
		"{Документ.Заказ.МодульОбъекта(10,5)}: Переменная не определена (Х)",
		"",
	}, "\n")
	kept, hidden := filter(log)
	want := []string{"{Документ.Заказ.МодульОбъекта(10,5)}: Переменная не определена (Х)"}
	if !slices.Equal(kept, want) || hidden != 6 {
		t.Errorf("Filter = %q, %d hidden; want %q, 6", kept, hidden, want)
	}
}

func TestCompareVersions(t *testing.T) {
	vs := []string{"8.3.27.2342", "8.3.25.1336", "8.3.27.1859", "bad"}
	slices.SortFunc(vs, compareVersions)
	want := []string{"bad", "8.3.25.1336", "8.3.27.1859", "8.3.27.2342"}
	if !slices.Equal(vs, want) {
		t.Errorf("sorted %q, want %q", vs, want)
	}
}

func TestRenderHidesPassword(t *testing.T) {
	args := Conn{File: `C:\b`, User: "admin", Password: "s3cret"}.args()
	got := render(`C:\Program Files\1cv8\1cv8.exe`, args)
	if strings.Contains(got, "s3cret") || !strings.Contains(got, "/P ***") {
		t.Errorf("render = %s", got)
	}
	if !strings.HasPrefix(got, `"C:\Program Files\1cv8\1cv8.exe" /F C:\b /N admin`) {
		t.Errorf("render = %s", got)
	}
}

func TestConnServer(t *testing.T) {
	args := Conn{Server: "srv", Ref: "shop", User: "admin", Password: "s3cret"}.args()
	want := []string{"/S", `srv\shop`, "/N", "admin", "/P", "s3cret"}
	if !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q: the password last, for Render to hide", args, want)
	}
}

// TestConnUC: the permission code of a lock goes to 1cv8 and shows nowhere.
func TestConnUC(t *testing.T) {
	args := Conn{Server: "srv", Ref: "shop", User: "admin", UC: "c0de 1"}.args()
	if want := []string{"/S", `srv\shop`, "/UCc0de 1", "/N", "admin"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
	if got := render("1cv8.exe", args); got != `1cv8.exe /S srv\shop /UC*** /N admin` {
		t.Errorf("render = %s", got)
	}
}

func TestPickDesigner(t *testing.T) {
	root := t.TempDir()
	for _, v := range []string{"8.3.25.1336", "8.3.27.2342"} {
		bin := filepath.Join(root, v, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "1cv8.exe"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ps := Installed([]string{root})
	if p, err := PickDesigner(ps, ""); err != nil || p.Version != "8.3.27.2342" {
		t.Errorf("newest = %v, %v", p.Version, err)
	}
	if p, err := PickDesigner(ps, "8.3.25"); err != nil || p.Version != "8.3.25.1336" {
		t.Errorf("by prefix = %v, %v", p.Version, err)
	}
	if _, err := PickDesigner(ps, "8.3.24"); err == nil {
		t.Error("a missing version is found")
	}
}

func TestRunner(t *testing.T) {
	dir := t.TempDir()
	var ran [][]string
	var out bytes.Buffer
	r := &Runner{Exe: "1cv8.exe", LogDir: dir, Out: &out}
	r.Exec = func(_ context.Context, _ string, args []string) error {
		ran = append(ran, args)
		log := args[slices.Index(args, "/Out")+1]
		return os.WriteFile(log, []byte("Новое поле: X\nОшибка загрузки\n"), 0o644)
	}
	res, err := r.Designer(t.Context(), Conn{File: `C:\b`, Password: "p"}, "load", "/LoadCfg", "x.cf")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Lines, []string{"Ошибка загрузки"}) || res.Hidden != 1 {
		t.Errorf("lines %q, hidden %d", res.Lines, res.Hidden)
	}
	if strings.Contains(out.String(), " p ") || !strings.Contains(out.String(), "Ошибка загрузки") ||
		!strings.Contains(out.String(), "все покажет -v") {
		t.Errorf("output:\n%s", out.String())
	}
	r.LogFileHint = true
	out.Reset()
	if res, _ = r.Designer(t.Context(), Conn{File: `C:\b`}, "load"); !strings.Contains(out.String(),
		"все покажет -v или в "+res.LogFile) {
		t.Errorf("an agent's run points at -v:\n%s", out.String())
	}
	r.LogFileHint = false

	r.Preview = true
	if _, err := r.Designer(t.Context(), Conn{File: `C:\b`}, "load"); err != nil || len(ran) != 2 {
		t.Errorf("preview ran the platform: %v, %d runs", err, len(ran))
	}

	r.Preview, r.Quiet = false, true
	out.Reset()
	r.Exec = func(context.Context, string, []string) error {
		return errors.New("код 1")
	}
	if _, err := r.Designer(t.Context(), Conn{File: `C:\b`}, "load"); err == nil {
		t.Error("a failed run is not an error")
	}
	if strings.Contains(out.String(), "==>") {
		t.Errorf("quiet printed the steps:\n%s", out.String())
	}
}
