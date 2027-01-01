// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/trace"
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

// TestRunner: a person sees what a step does and not how: the command line is
// for --debug. The log is printed without what says nothing, of a
// failed run its end.
func TestRunner(t *testing.T) {
	base := Conn{Name: "shop-one", File: `C:\b`, Password: "s3cret"}
	var long strings.Builder
	for i := range lastLines + 5 {
		_, _ = fmt.Fprintf(&long, "Ошибка %d\n", i)
	}
	for _, tc := range []struct {
		name  string
		r     Runner
		debug bool
		log   string
		fail  bool
		want  string // printed; <1cv8> is the command line, <log> the file
		err   string
	}{
		{name: "it says nothing", log: "Новое поле: X\nЗагрузка конфигурации успешно завершена\n", want: "==> Загрузка .cf в shop-one\n"},
		{name: "a warning", log: "Новое поле: X\nНеизвестное свойство\n", want: "==> Загрузка .cf в shop-one\n    Неизвестное свойство\n"},
		{
			name: "-v", r: Runner{Verbose: true}, log: "Новое поле: X\nНеизвестное свойство\n",
			want: "==> Загрузка .cf в shop-one\nНовое поле: X\nНеизвестное свойство\n",
		},
		{name: "-q", r: Runner{Quiet: true}, log: "Неизвестное свойство\n"},
		{name: "-n", r: Runner{Preview: true}, want: "==> план: Загрузка .cf в shop-one\n"},
		{name: "-n -v", r: Runner{Preview: true, Verbose: true}, want: "==> план: Загрузка .cf в shop-one\n"},
		{name: "-n on an agent", r: Runner{Preview: true, OnAgent: true}, want: "==> план: Загрузка .cf в shop-one\n"},
		{
			name: "-n --debug on an agent", r: Runner{Preview: true, OnAgent: true, Verbose: true},
			want: "==> план: Загрузка .cf в shop-one\n==> план: <1cv8>\n",
		},
		{
			name: "it fails", fail: true, log: "Новое поле: X\nНет места\n",
			want: "==> Загрузка .cf в shop-one\n    Нет места\n    (скрыто строк лога: 1, все покажет -v)\n",
			err:  "код 1 (лог: <log>; вызов 1cv8 покажет --debug)",
		},
		{
			name: "it fails with -q", r: Runner{Quiet: true}, fail: true, log: "Нет места\n", want: "    Нет места\n",
			err: "код 1 (лог: <log>; вызов 1cv8 покажет --debug)",
		},
		{name: "it fails with --debug", debug: true, fail: true, want: "==> Загрузка .cf в shop-one\n", err: "код 1 (лог: <log>)"},
		{
			name: "it fails on an agent", r: Runner{OnAgent: true}, fail: true, log: "Новое поле: X\n",
			want: "==> Загрузка .cf в shop-one\n    (скрыто строк лога: 1, все покажет -v или в <log>)\n",
			err:  "код 1 (лог: <log>)",
		},
		{
			name: "a long log", fail: true, log: long.String(),
			want: "==> Загрузка .cf в shop-one\n    Ошибка 5\n", err: "код 1 (лог: <log>; вызов 1cv8 покажет --debug)",
		},
	} {
		ran := 0
		var out bytes.Buffer
		r := tc.r
		r.Exe, r.LogDir, r.Out = "1cv8.exe", t.TempDir(), &out
		file := ""
		r.Exec = func(_ context.Context, _ string, args []string) error {
			ran++
			file = args[slices.Index(args, "/Out")+1]
			if err := os.WriteFile(file, []byte(tc.log), 0o644); err != nil || !tc.fail {
				return err
			}
			return errors.New("код 1")
		}
		ctx := t.Context()
		if tc.debug {
			ctx = trace.With(ctx, slog.New(trace.NewLines(io.Discard)))
		}
		_, err := r.Designer(ctx, base, "load-cf", "/LoadCfg", "x.cf")
		got := out.String()
		if _, rest, ok := strings.Cut(got, "1cv8.exe DESIGNER"); ok && strings.Contains(rest, "/P *** ") {
			got = strings.Replace(got, "1cv8.exe DESIGNER"+rest, "<1cv8>\n", 1)
		}
		if file != "" {
			got = strings.ReplaceAll(got, file, "<log>")
		}
		if got != tc.want && (tc.name != "a long log" || !strings.HasPrefix(got, tc.want) || !strings.Contains(got, "скрыто строк лога: 5,")) {
			t.Errorf("%s: printed\n%s\nwant\n%s", tc.name, got, tc.want)
		}
		if said := strings.ReplaceAll(fmt.Sprint(err), file+")", "<log>)"); tc.err == "" && err != nil ||
			tc.err != "" && strings.ReplaceAll(said, file, "<log>") != tc.err {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
		if (ran == 0) != tc.r.Preview {
			t.Errorf("%s: 1cv8 ran %d times", tc.name, ran)
		}
	}
}

// TestRunStopped: 1cv8 stopped by Ctrl+C is not one that failed.
func TestRunStopped(t *testing.T) {
	var out bytes.Buffer
	ctx, stop := context.WithCancel(t.Context())
	r := &Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Out: &out, Exec: func(context.Context, string, []string) error {
		stop()
		return errors.New("1cv8 завершился с кодом 1")
	}}
	if _, err := r.Designer(ctx, Conn{Name: "shop-one"}, "load-cf"); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "код") {
		t.Errorf("stopped: %v", err)
	}
	if out.String() != "==> Загрузка .cf в shop-one\n" {
		t.Errorf("printed\n%s", out.String())
	}
}

var (
	// stepCall is a run of the platform with the name of its step.
	stepCall = regexp.MustCompile(`(?:Designer|Enterprise|[Cc]ompare\w*|designer|dump|dumpRun|checkAndRepair)` +
		`\((?:[^()"]|\([^()]*\))*"([a-z][a-z-]*[a-z])"`)
	// stepNamed is one kept in a variable or a list before the run.
	stepNamed = regexp.MustCompile(`(?:step :?= |step\{[\w.]+, |p\.load\(ctx, |p\.CatchUp\(ctx, [\w.]+, |r\.run\(ctx, conn, )"([a-z-]+)"`)
)

// TestSteps: every step has its line in the table, be it an empty one, or a run
// of minutes would begin without a word.
func TestSteps(t *testing.T) {
	seen := map[string]bool{}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return err
		}
		text, err := os.ReadFile(path)
		for _, re := range []*regexp.Regexp{stepCall, stepNamed} {
			for _, m := range re.FindAllStringSubmatch(string(text), -1) {
				if seen[m[1]] = true; steps[m[1]] == "" {
					if _, ok := steps[m[1]]; !ok {
						t.Errorf("%s: step %q is not in steps", path, m[1])
					}
				}
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for step := range steps {
		if !seen[step] {
			t.Errorf("step %q is nobody's", step)
		}
	}
}

// TestFileOf: the platform takes a folder with a space only in single quotes.
func TestFileOf(t *testing.T) {
	for dir, want := range map[string]string{
		`C:\1C\shop`:          `C:\1C\shop`,
		`C:\my bases\shop`:    `'C:\my bases\shop'`,
		`C:\it's here\shop`:   `C:\it's here\shop`,
		`C:\Мои базы\Магазин`: `'C:\Мои базы\Магазин'`,
	} {
		if got := fileOf(dir); got != want {
			t.Errorf("fileOf(%s) = %s, want %s", dir, got, want)
		}
	}
}
