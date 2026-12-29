// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package ib

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// What a repair does with a reference to an object that is not there.
const (
	BadRefsKeep   = "" // leave it
	BadRefsClear  = "clear"
	BadRefsCreate = "create" // make an empty object for it
)

// Problem is one line of the platform's check of a base.
type Problem struct {
	Where string `json:"where"` // Документ.Заказ.Реквизит.Склад Заказ 000000001 от ...
	What  string `json:"what"`  // what is wrong and, after a repair, what was done
}

func (p Problem) String() string {
	if p.What == "" {
		return p.Where
	}
	return p.Where + ": " + p.What
}

// Check tests the logical and the referential integrity of the base conn
// reaches and changes nothing in it. The base must be free: the platform
// checks it alone.
func Check(ctx context.Context, r *platform.Runner, conn platform.Conn) ([]Problem, error) {
	return checkAndRepair(ctx, r, conn, "ib-check", "-LogAndRefsIntegrity", "-TestOnly")
}

// Repair rebuilds the indexes and the totals and repairs the logical
// integrity. It looks at the references only when refs says what to do with
// the broken ones. It returns what it found; whether all of that is repaired
// a Check tells.
func Repair(ctx context.Context, r *platform.Runner, conn platform.Conn, refs string) ([]Problem, error) {
	opts := []string{"-ReIndex", "-LogIntegrity", "-RecalcTotals", "-BadRefNone"}
	switch refs {
	case BadRefsClear:
		opts = []string{"-ReIndex", "-LogAndRefsIntegrity", "-RecalcTotals", "-BadRefClear"}
	case BadRefsCreate:
		opts = []string{"-ReIndex", "-LogAndRefsIntegrity", "-RecalcTotals", "-BadRefCreate"}
	}
	return checkAndRepair(ctx, r, conn, "ib-repair", opts...)
}

// checkAndRepair is /IBCheckAndRepair. Its exit code is 0 whatever it finds,
// and a key it does not know it passes over: only the log tells.
func checkAndRepair(ctx context.Context, r *platform.Runner, conn platform.Conn, step string, opts ...string) (
	[]Problem, error,
) {
	quiet := *r
	quiet.NoLog = true // the problems are told by the caller
	res, err := quiet.Designer(ctx, conn, step, append([]string{"/IBCheckAndRepair"}, opts...)...)
	if err != nil {
		if res == nil {
			return nil, err
		}
		r.PrintLog(res)
		if conn.File != "" && damaged(res.Log) {
			err = fmt.Errorf("поврежден сам файл базы, такое эта проверка не исправляет: запустите на копии файла "+
				"chdbfl.exe из каталога платформы, или прежняя копия базы: %w", err)
		}
		return nil, err
	}
	if r.Preview {
		return nil, nil
	}
	found, done := parseCheck(res.Log)
	if !done {
		r.PrintLog(res)
		return nil, fmt.Errorf("проверка не дошла до конца (лог: %s)", res.LogFile)
	}
	return found, nil
}

// damaged tells the errors of a base file broken below its tables.
func damaged(log string) bool {
	return strings.Contains(log, "Файл базы данных поврежден") ||
		strings.Contains(log, "не является файлом базы данных")
}

// The log of a check:
//
//	Тестирование начато
//	Проверка логической целостности. Документ.Заказ.Реквизит.Склад Заказ 1 от ...
//		Объект, на который ссылается значение, отсутствует. Ссылка очищена.
//	Тестирование закончено
const (
	checkBegin  = "Тестирование начато"
	checkEnd    = "Тестирование закончено"
	checkPrefix = "Проверка логической целостности. "
)

// parseCheck are the problems in the log of a check, and whether it came to
// its end. A line it does not know counts as a problem: a base is not to be
// called sound for want of understanding.
func parseCheck(log string) (found []Problem, done bool) {
	for l := range strings.SplitSeq(log, "\n") {
		text := strings.TrimSpace(l)
		switch {
		case text == "" || text == checkBegin:
		case text == checkEnd:
			done = true
		case strings.HasPrefix(l, "\t") && len(found) > 0:
			p := &found[len(found)-1]
			p.What = strings.TrimSpace(p.What + " " + text)
		default:
			found = append(found, Problem{Where: strings.TrimPrefix(text, checkPrefix)})
		}
	}
	return found, done
}

// Backup copies the file of the base in dir into the same folder and
// returns the path of the copy. Its name is not of the platform's: Remove
// leaves it. An open base is refused, as by Copy.
func Backup(dir string, at time.Time) (string, error) {
	file := BackupFile(dir, at)
	if fileflow.Exists(file) {
		return "", config.Refused("копия %s уже есть", file)
	}
	return file, copyData(dir, file)
}

// BackupFile is where Backup puts the copy.
func BackupFile(dir string, at time.Time) string {
	return filepath.Join(dir, "before-repair-"+at.Format("20060102-150405")+".1CD")
}

// copyData copies the file of the base in dir as dst. Nobody may write the
// base meanwhile: an open base is refused, and writers are kept off until
// the copy is done.
func copyData(dir, dst string) error {
	src := filepath.Join(dir, dataFile)
	release, err := hold(src)
	if errors.Is(err, errInUse) {
		return inUseError(dir)
	}
	if err != nil {
		return err
	}
	defer release()
	got, err := fileflow.Copy(src, dst)
	if err != nil {
		return fmt.Errorf("копия %s в %s: %w", src, dst, err)
	}
	if got != dst {
		// fileflow picks another name when the file is there: someone made
		// it while this copy ran.
		_ = os.Remove(got)
		return config.Refused("%s появился, пока шло копирование", dst)
	}
	return nil
}

// Free refuses a base in dir that someone has open.
func Free(dir string) error {
	busy, err := InUse(dir)
	if err == nil && busy {
		err = inUseError(dir)
	}
	return err
}
