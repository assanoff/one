// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package ib does what one does to whole file bases: creates, copies and
// removes them, dumps and restores .dt.
package ib

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// dataFile is the file that is the base. The rest of its folder, the
// event log, the full-text index, caches, the platform keeps for itself.
const dataFile = "1Cv8.1CD"

// madeFile in the folder of a base says that one made it.
const madeFile = ".one-base"

// errInUse is what hold says of a base someone has open.
var errInUse = errors.New("база открыта")

// IsBase reports whether dir holds a file base.
func IsBase(dir string) bool {
	return fileflow.Exists(filepath.Join(dir, dataFile))
}

// Made reports whether one made the base in dir: created, copied or restored
// it where there was none.
func Made(dir string) bool {
	return fileflow.Exists(filepath.Join(dir, madeFile))
}

// mark has Made know the base in dir.
func mark(dir string) error {
	return os.WriteFile(filepath.Join(dir, madeFile), []byte("Эту базу создал one, удаляет ее one base rm.\n"), 0o644)
}

// InUse reports whether someone has the file base in dir open: the
// Designer, a client or a COM connection.
func InUse(dir string) (bool, error) {
	return inUse(filepath.Join(dir, dataFile))
}

// inUseError is the refusal for a base that is open.
func inUseError(dir string) error {
	return config.Refused("база %s открыта в Конфигураторе, клиенте или через COM "+
		"(one mcp serve держит базу открытой до --idle-close): закройте ее и повторите", dir)
}

// Create makes a file base in dir: an empty one, or one from from, a .cf or
// a .dt. It refuses a folder that already holds a base.
func Create(ctx context.Context, r *platform.Runner, dir, from string) error {
	if IsBase(dir) {
		return config.Refused("в %s уже есть база: укажите другой каталог или удалите ее, one base rm", dir)
	}
	if from != "" && !fileflow.Exists(from) {
		return config.NotFound("нет файла %s", from)
	}
	if !r.Preview {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return err
		}
	}
	if _, err := r.CreateInfobase(ctx, dir, from); err != nil {
		return fmt.Errorf("база %s не создана: %w", dir, err)
	}
	if r.Preview {
		return nil
	}
	if !IsBase(dir) {
		return fmt.Errorf("база %s не создана: платформа завершилась без ошибки, но %s нет", dir, dataFile)
	}
	return mark(dir)
}

// Copy copies the base in from to the folder to, which must hold none. Only
// the base file is copied: the platform rebuilds the rest, and the event log
// of the original is not the copy's. Nobody may write the base meanwhile:
// an open base is refused, and writers are kept off until the copy is done.
func Copy(from, to string) error {
	if !IsBase(from) {
		return config.NotFound("нет файловой базы %s", from)
	}
	if IsBase(to) {
		return config.Refused("в %s уже есть база: укажите другой каталог или сначала удалите ее, one base rm", to)
	}
	if err := copyData(from, filepath.Join(to, dataFile)); err != nil {
		return err
	}
	return mark(to)
}

// Remove deletes the base in dir: the files the platform and one keep there
// (1Cv8*, 1CHelpIndex, madeFile) and the folder, if nothing else is left in
// it. It returns the names it left. An open base is refused.
func Remove(dir string) (left []string, err error) {
	if !IsBase(dir) {
		return nil, config.NotFound("нет файловой базы %s", dir)
	}
	busy, err := inUse(filepath.Join(dir, dataFile))
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, inUseError(dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range slices.Backward(entries) { // madeFile goes last: what is left by an error can be removed again
		if !ofBase(e.Name()) {
			left = append(left, e.Name())
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return nil, fmt.Errorf("база %s удалена не вся: %w", dir, err)
		}
	}
	if len(left) == 0 {
		return nil, os.Remove(dir)
	}
	return left, nil
}

// ofBase reports whether a name in a base folder is the platform's (1Cv8.1CD,
// 1Cv8Log, 1Cv8FTxt, 1Cv8JobScheduler, 1CHelpIndex and the like) or one's own.
func ofBase(name string) bool {
	return name == madeFile || strings.HasPrefix(strings.ToLower(name), "1c")
}

// Dump writes the base conn reaches into a .dt file.
func Dump(ctx context.Context, r *platform.Runner, conn platform.Conn, file string) error {
	if !r.Preview {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
	}
	if _, err := r.Designer(ctx, conn, "dump-ib", "/DumpIB", file); err != nil {
		return fmt.Errorf("база не выгружена: %w", err)
	}
	if !r.Preview && !fileflow.Exists(file) {
		return fmt.Errorf("выгрузка не записана: платформа завершилась без ошибки, но %s нет", file)
	}
	return nil
}

// Restore loads a .dt into the base conn reaches: its configuration, data
// and users are replaced by the file's.
func Restore(ctx context.Context, r *platform.Runner, conn platform.Conn, file string) error {
	if !fileflow.Exists(file) {
		return config.NotFound("нет файла %s", file)
	}
	if _, err := r.Designer(ctx, conn, "restore-ib", "/RestoreIB", file); err != nil {
		return fmt.Errorf("%s не загружен: %w", filepath.Base(file), err)
	}
	return nil
}
