// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package ib

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

const (
	brokenRef = "Проверка логической целостности. Документ.Заказ.Реквизит.Склад Заказ 000000001 от 27.12.2026 14:08:00 \r\n" +
		"\tОбъект, на который ссылается значение, отсутствует. "
	begin, end = "Тестирование начато\r\n", "Тестирование закончено\r\n"
)

func TestParseCheck(t *testing.T) {
	where := "Документ.Заказ.Реквизит.Склад Заказ 000000001 от 27.12.2026 14:08:00"
	for _, tc := range []struct {
		name, log string
		found     []Problem
		done      bool
	}{
		{"sound", begin + end, nil, true},
		{"a broken reference", begin + brokenRef + "\r\n" + end, []Problem{{where, "Объект, на который ссылается значение, отсутствует."}}, true},
		{"cleared", begin + brokenRef + "Ссылка очищена.\r\n" + end, []Problem{{where, "Объект, на который ссылается значение, отсутствует. Ссылка очищена."}}, true},
		{"a line not known", begin + "Нечто новое\r\n" + end, []Problem{{"Нечто новое", ""}}, true},
		{"cut short", begin + brokenRef, []Problem{{where, "Объект, на который ссылается значение, отсутствует."}}, false},
		{"nothing", "", nil, false},
	} {
		found, done := parseCheck(tc.log)
		if done != tc.done || !slices.Equal(found, tc.found) {
			t.Errorf("%s: %q, %v", tc.name, found, done)
		}
	}
}

// TestCheckKeys: a check only tests; a repair touches the references only
// when told how. A log cut short and a file broken are errors.
func TestCheckKeys(t *testing.T) {
	check := func(r *platform.Runner) ([]Problem, error) { return Check(t.Context(), r, platform.Conn{File: "b"}) }
	repair := func(refs string) func(*platform.Runner) ([]Problem, error) {
		return func(r *platform.Runner) ([]Problem, error) {
			return Repair(t.Context(), r, platform.Conn{File: "b"}, refs)
		}
	}
	for _, tc := range []struct {
		name, keys, log string
		do              func(*platform.Runner) ([]Problem, error)
		exit            error
		says            string // of the error, "" for none
	}{
		{"check", "-LogAndRefsIntegrity -TestOnly", begin + end, check, nil, ""},
		{"repair", "-ReIndex -LogIntegrity -RecalcTotals -BadRefNone", begin + end, repair(BadRefsKeep), nil, ""},
		{"clear", "-ReIndex -LogAndRefsIntegrity -RecalcTotals -BadRefClear", begin + end, repair(BadRefsClear), nil, ""},
		{"create", "-ReIndex -LogAndRefsIntegrity -RecalcTotals -BadRefCreate", begin + end, repair(BadRefsCreate), nil, ""},
		{"cut short", "-LogAndRefsIntegrity -TestOnly", begin, check, nil, "не дошла до конца"},
		{"broken", "-LogAndRefsIntegrity -TestOnly", "Файл базы данных поврежден 'b'\r\n", check, errors.New("код 1"), "chdbfl.exe"},
		{"locked", "-LogAndRefsIntegrity -TestOnly", "Ошибка исключительной блокировки\r\n", check, errors.New("код 1"), "код 1"},
	} {
		var got string
		r := &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir(), Exec: func(_ context.Context, _ string, args []string) error {
			out := slices.Index(args, "/Out") + 1
			got = strings.Join(args[out+1:], " ")
			if err := os.WriteFile(args[out], []byte("\ufeff"+tc.log), 0o600); err != nil {
				return err
			}
			return tc.exit
		}}
		_, err := tc.do(r)
		if got != "/IBCheckAndRepair "+tc.keys {
			t.Errorf("%s: 1cv8 %s", tc.name, got)
		}
		if (err == nil) != (tc.says == "") || err != nil && !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// TestBackup: the copy lies beside the base and outlives its removal; an
// open base is refused.
func TestBackup(t *testing.T) {
	dir := fakeBase(t)
	at := time.Date(2026, 12, 27, 14, 8, 0, 0, time.Local)
	file, err := Backup(dir, at)
	if err != nil || file != filepath.Join(dir, "before-repair-20261227-140800.1CD") {
		t.Fatalf("%s, %v", file, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != dataFile {
		t.Errorf("the copy holds %q, %v", got, err)
	}
	if _, err := Backup(dir, at); !errors.Is(err, config.ErrRefused) {
		t.Errorf("a second copy of the same second: %v, want refused", err)
	}
	if left, err := Remove(dir); err != nil || !slices.Equal(left, []string{filepath.Base(file)}) {
		t.Errorf("Remove left %q, %v", left, err)
	}
	if runtime.GOOS != "windows" {
		return
	}
	dir = fakeBase(t)
	f, err := os.OpenFile(filepath.Join(dir, dataFile), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // end of test
	if err := Free(dir); !errors.Is(err, config.ErrRefused) {
		t.Errorf("Free of an open base: %v, want refused", err)
	}
	if _, err := Backup(dir, at); !errors.Is(err, config.ErrRefused) {
		t.Errorf("Backup of an open base: %v, want refused", err)
	}
}
