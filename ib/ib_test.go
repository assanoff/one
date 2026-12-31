// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package ib

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/assanoff/one/config"
)

// fakeBase makes a folder that looks like a file base, with the files the
// platform keeps next to it and one file of somebody else's.
func fakeBase(t *testing.T, extra ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "base")
	for _, name := range append([]string{dataFile, "1Cv8Log/1Cv8.lgf", "1CHelpIndex/x"}, extra...) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCopy(t *testing.T) {
	from := fakeBase(t)
	to := filepath.Join(t.TempDir(), "copy")
	if err := Copy(from, to); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(to, dataFile))
	if err != nil || string(got) != dataFile {
		t.Fatalf("copy holds %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(to, "1Cv8Log")); err == nil {
		t.Error("the event log was copied")
	}
	if Made(from) || !Made(to) {
		t.Errorf("made by one: the original %v, the copy %v", Made(from), Made(to))
	}
	for _, tt := range []struct {
		name     string
		from, to string
		want     error
	}{
		{"into a base", from, to, config.ErrRefused},
		{"from nothing", t.TempDir(), filepath.Join(t.TempDir(), "x"), config.ErrNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := Copy(tt.from, tt.to); !errors.Is(err, tt.want) {
				t.Errorf("Copy: %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRemove(t *testing.T) {
	dir := fakeBase(t)
	if left, err := Remove(dir); err != nil || len(left) > 0 {
		t.Fatalf("Remove = %v, %v", left, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}

	dir = fakeBase(t, "заметки.txt", madeFile)
	left, err := Remove(dir)
	if err != nil || !slices.Equal(left, []string{"заметки.txt"}) {
		t.Fatalf("Remove = %v, %v; want the notes left", left, err)
	}
	if IsBase(dir) || Made(dir) {
		t.Error("the base file or the mark of one is still there")
	}
	if _, err := Remove(t.TempDir()); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("Remove of no base: %v, want not found", err)
	}
}

// The platform keeps the base file open for writing in every session; such
// a base is neither copied nor removed.
func TestOpenBase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the platform's locks are seen on Windows only")
	}
	dir := fakeBase(t)
	f, err := os.OpenFile(filepath.Join(dir, dataFile), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // end of test
	if err := Copy(dir, filepath.Join(t.TempDir(), "copy")); !errors.Is(err, config.ErrRefused) {
		t.Errorf("Copy of an open base: %v, want refused", err)
	}
	if _, err := Remove(dir); !errors.Is(err, config.ErrRefused) {
		t.Errorf("Remove of an open base: %v, want refused", err)
	}
	if !IsBase(dir) {
		t.Error("the open base was removed")
	}
}
