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

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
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

// TestRemoveOnlyBase: of a folder with a base goes what the platform makes there
// and nothing that is only called alike.
func TestRemoveOnlyBase(t *testing.T) {
	made := []string{
		"1Cv8.1CL", "1cv8.1cd.cfl", "1Cv8.1CL.cfl", "1Cv8.cgr.cfl", "1Cv8.cgr", "1Cv8.lck", "1Cv8.cdn", "1Cv8FTxt/x", "1Cv8JobScheduler/x",
		"1Cv8tmp.1CD", "1Cv8tmp.1CL", "1Cv8tmp.1CD.cfl", "1Cv8tmp.1CL.cfl", "1Cv8snc.1CD", "1Cv8snc.1CL", "1Cv8snc.1CD.cfl", "1Cv8snc.1CL.cfl",
		madeFile,
	}
	foreign := []string{
		"1C-обмен/правила.xml", "1Cv8.1CD.bak", "1Cv8.cf", "1Cv8.dt", "1cv8-2026.dt", "1Cv8.cfe", "1Cv8.epf", "1Cv8Log.zip", "1С.txt",
		"DoNotCopy.txt", "before-repair-20261227-140800.1CD",
	}
	dir := fakeBase(t, slices.Concat(made, foreign)...)
	want := make([]string, len(foreign))
	for i, f := range foreign {
		want[i], _, _ = strings.Cut(f, "/")
	}
	slices.Sort(want)
	stay, err := Foreign(dir)
	if err != nil || !slices.Equal(stay, want) || !IsBase(dir) {
		t.Errorf("Foreign = %q, %v, want %q", stay, err, want)
	}
	left, err := Remove(dir)
	if err != nil || !slices.Equal(left, want) {
		t.Errorf("Remove = %q, %v, want %q", left, err, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(want) {
		t.Errorf("in the folder: %v, %v, want %q", entries, err, want)
	}
	if text, err := os.ReadFile(filepath.Join(dir, "1C-обмен", "правила.xml")); err != nil || len(text) == 0 {
		t.Errorf("somebody's file: %q, %v", text, err)
	}
}

// TestCreateFailed: what a base that was not made leaves is one's own to remove;
// a base that was there before is not.
func TestCreateFailed(t *testing.T) {
	cf := filepath.Join(t.TempDir(), "x.cf")
	if err := os.WriteFile(cf, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, half := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "new")
		r := &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
		r.Exec = func(context.Context, string, []string) error {
			if half {
				_ = errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, dataFile), nil, 0o644))
			}
			return errors.New("код 1")
		}
		err := Create(t.Context(), r, dir, cf)
		if err == nil || Made(dir) != half {
			t.Errorf("half a base %v: %v, marked %v", half, err, Made(dir))
		}
	}
	there := fakeBase(t)
	r := &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
	if err := Create(t.Context(), r, there, cf); !errors.Is(err, config.ErrRefused) || Made(there) {
		t.Errorf("over a base: %v, marked %v", err, Made(there))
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
