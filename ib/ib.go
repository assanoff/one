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
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// dataFile is the file that is the base. The rest of its folder – the
// event log, the full-text index, caches – the platform keeps for itself.
const dataFile = "1Cv8.1CD"

// errInUse is what hold says of a base someone has open.
var errInUse = errors.New("база открыта")

// IsBase reports whether dir holds a file base.
func IsBase(dir string) bool {
	return fileflow.Exists(filepath.Join(dir, dataFile))
}

// InUse reports whether someone has the file base in dir open: the
// Designer, a client or a COM connection.
func InUse(dir string) (bool, error) {
	return inUse(filepath.Join(dir, dataFile))
}

// inUseError is the refusal for a base that is open.
func inUseError(dir string) error {
	return config.Refused("база %s открыта – Конфигуратором, клиентом или COM-соединением "+
		"(one mcp serve держит базу открытой до --idle-close): закройте её и повторите", dir)
}

// Create makes a file base in dir: an empty one, or one from from, a .cf or
// a .dt. It refuses a folder that already holds a base.
func Create(ctx context.Context, r *platform.Runner, dir, from string) error {
	if IsBase(dir) {
		return config.Refused("в %s уже есть база – другой каталог или one base rm", dir)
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
	if !r.Preview && !IsBase(dir) {
		return fmt.Errorf("база %s не создана: платформа завершилась без ошибки, но %s нет", dir, dataFile)
	}
	return nil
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
		return config.Refused("в %s уже есть база – другой каталог или сначала one base rm", to)
	}
	release, err := hold(filepath.Join(from, dataFile))
	if errors.Is(err, errInUse) {
		return inUseError(from)
	}
	if err != nil {
		return err
	}
	defer release()
	dst := filepath.Join(to, dataFile)
	got, err := fileflow.Copy(filepath.Join(from, dataFile), dst)
	if err != nil {
		return fmt.Errorf("копия %s → %s: %w", from, to, err)
	}
	if got != dst {
		// fileflow picks another name when the file is there: someone
		// made a base in to while this copy ran.
		_ = os.Remove(got)
		return config.Refused("в %s появилась база, пока шло копирование", to)
	}
	return nil
}

// Remove deletes the base in dir: the files the platform keeps there
// (1Cv8*, 1CHelpIndex) and the folder, if nothing else is left in it. It
// returns the names it left. An open base is refused.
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
	for _, e := range entries {
		if !platformFile(e.Name()) {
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

// platformFile reports whether a name in a base folder is the platform's:
// 1Cv8.1CD, 1Cv8Log, 1Cv8FTxt, 1Cv8JobScheduler, 1CHelpIndex and the like.
func platformFile(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), "1c")
}

// Dump writes the base conn reaches into a .dt file.
func Dump(ctx context.Context, r *platform.Runner, conn platform.Conn, file string) error {
	if !r.Preview {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
	}
	if _, err := r.Designer(ctx, conn, "dump-ib", "/DumpIB", file); err != nil {
		return err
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
	_, err := r.Designer(ctx, conn, "restore-ib", "/RestoreIB", file)
	return err
}
