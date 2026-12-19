// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/project"
)

// TestFind: the .cf of a project is <name>.cf; no other name is guessed.
func TestFind(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"shop.cf", "prefix_crm.cf"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]Source{
		"shop":       {Path: filepath.Join(dir, "shop.cf"), Project: "shop"},
		"shop.cf":    {Path: filepath.Join(dir, "shop.cf"), Project: "shop"},
		"prefix_crm": {Path: filepath.Join(dir, "prefix_crm.cf"), Project: "prefix_crm"},
	} {
		if got, err := Find(dir, name); err != nil || got != want {
			t.Errorf("Find(%s) = %+v, %v", name, got, err)
		}
	}
	for _, name := range []string{"crm", "none"} {
		if _, err := Find(dir, name); !errors.Is(err, config.ErrNotFound) {
			t.Errorf("Find(%s): %v", name, err)
		}
	}
	all, err := All(dir)
	if err != nil || len(all) != 2 || all[0].Project != "prefix_crm" || all[1].Project != "shop" {
		t.Errorf("All = %+v, %v", all, err)
	}
}

func TestCopyHashed(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.cf")
	if err := os.WriteFile(src, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "prod", "prod.cf")
	sum, err := copyHashed(src, dst, 3)
	if err != nil || sum != "a9993e364706816aba3e25717850c26c9cd0d89d" {
		t.Fatalf("copyHashed = %s, %v", sum, err)
	}
	if _, err := copyHashed(src, dst, 4); err == nil {
		t.Error("a short copy is accepted")
	}
	if data, _ := os.ReadFile(dst); string(data) != "abc" {
		t.Errorf("a failed copy spoiled the old one: %q", data)
	}
}

func TestStamp(t *testing.T) {
	dir := t.TempDir()
	cf := filepath.Join(dir, "shop.cf")
	if err := os.WriteFile(cf, []byte("cf"), 0o644); err != nil {
		t.Fatal(err)
	}
	j := &Job{Src: Source{Path: cf, Project: "shop"}, P: &project.Project{Root: dir}}
	if err := os.MkdirAll(j.dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(cf)
	if err := j.writeStamp(stamp{Date: "2026-12-18", SHA1: "x", Size: st.Size(), Mod: st.ModTime()}); err != nil {
		t.Fatal(err)
	}
	old, ok := j.readStamp()
	if !ok || old.Date != "2026-12-18" {
		t.Fatalf("readStamp = %+v, %v", old, ok)
	}
	if same, err := j.unchanged(old); err != nil || !same {
		t.Errorf("unchanged = %v, %v", same, err)
	}
	at := time.Now().Add(time.Hour)
	if err := os.Chtimes(cf, at, at); err != nil {
		t.Fatal(err)
	}
	if same, _ := j.unchanged(old); same {
		t.Error("a newer .cf is the same")
	}
}

func TestReportSame(t *testing.T) {
	r := &Report{Noise: []string{"Configuration.xml"}}
	if !r.Same() {
		t.Error("noise is a difference")
	}
	r.Old = []Old{{Path: "x"}}
	if r.Same() {
		t.Error("a lost edit is no difference")
	}
}
