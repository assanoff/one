// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/config"
)

func TestCRLF(t *testing.T) {
	for text, want := range map[string]string{
		"":                  "",
		"a\nb\n":            "a\r\nb\r\n",
		"a\r\nb\nc":         "a\r\nb\r\nc",
		"a\rb\r\n":          "a\rb\r\n",
		"a\r\r\nb\r\n\r\n":  "a\r\r\nb\r\n\r\n",
		"\n\r\n\n":          "\r\n\r\n\r\n",
		"\ufeffa\r\nb\r\nc": "\ufeffa\r\nb\r\nc",
	} {
		if got := string(crlf([]byte(text))); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func text(t *testing.T, root, f string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestDeployLines: the modules loaded, and those that differ from the base
// in line ends alone, get CRLF in the tree, and no other file does.
func TestDeployLines(t *testing.T) {
	t.Parallel()
	const (
		module  = "Catalogs/Товары/Ext/ObjectModule.bsl"
		of      = "Catalogs/Товары/Ext/ManagerModule.bsl" // of the same object
		of2     = "Catalogs/Цены/Ext/ObjectModule.bsl"    // of a new one, built in the scratch base
		text1C  = "Catalogs/Товары/Templates/Макет/Ext/Template.txt"
		partial = "shop-one /LoadConfigFromFiles"
	)
	plain := func(s *shop) { // no new object
		put(t, s.Root, "Configuration.xml", conf("Language.Русский", "Catalog.Товары", "Role.Админ"), time.Now().Add(-time.Hour))
		_ = os.Remove(filepath.Join(s.Root, "Catalogs", "Цены.xml"))
	}
	later := time.Now().Add(time.Minute)
	for _, tc := range []struct {
		name       string
		tree, base map[string]string
		o          DeployOptions
		merge      bool
		want       map[string]string // the files of the tree after
		ends       []string
		load       string // the run that loads, "" for none
	}{
		{
			name: "loaded", load: partial, ends: []string{of, module},
			tree: map[string]string{module: "a\nb\n", of: "c\r\nd\n", text1C: "x\ny"},
			base: map[string]string{module: "a\r\n", of: "c\r\n", text1C: "x"},
			want: map[string]string{module: "a\r\nb\r\n", of: "c\r\nd\r\n", text1C: "x\ny"},
		},
		{
			name: "line ends alone", ends: []string{module},
			tree: map[string]string{module: "a\nb\n", text1C: "x\ny\r\n"},
			base: map[string]string{module: "a\r\nb\r\n", text1C: "x\ny\r\n"},
			want: map[string]string{module: "a\r\nb\r\n", text1C: "x\ny\r\n"},
		},
		{
			name: "the base has LF", load: partial,
			tree: map[string]string{module: "a\r\nb\r\n"},
			base: map[string]string{module: "a\nb\r\n"},
			want: map[string]string{module: "a\r\nb\r\n"},
		},
		{
			name: "built in a scratch base", merge: true, load: "shop-one /LoadCfg", ends: []string{of2},
			tree: map[string]string{of2: "a\nb"},
			want: map[string]string{of2: "a\r\nb"},
		},
		{
			name: "--full", o: DeployOptions{Full: true}, load: partial, ends: []string{module},
			tree: map[string]string{module: "a\n", text1C: "x\n"},
			want: map[string]string{module: "a\r\n", text1C: "x\n"},
		},
	} {
		s := newShop(t)
		if !tc.merge {
			plain(s)
		}
		for f, body := range tc.tree {
			put(t, s.Root, f, body, later)
		}
		for f, body := range tc.base {
			put(t, s.snapDir("files"), f, body, later)
		}
		pl, err := s.run(t, tc.o, nil)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		for f, want := range tc.want {
			if got := text(t, s.Root, f); got != want {
				t.Errorf("%s: %s = %q, want %q", tc.name, f, got, want)
			}
		}
		if !slices.Equal(pl.LineEnds, tc.ends) ||
			strings.Contains(s.out.String(), "Концы строк приведены к CRLF") != (len(tc.ends) > 0) {
			t.Errorf("%s: line ends of %q, want %q; it said\n%s", tc.name, pl.LineEnds, tc.ends, s.out.String())
		}
		if loads := slices.Contains(s.runs, partial) || slices.Contains(s.runs, "shop-one /LoadCfg"); loads != (tc.load != "") ||
			loads && !slices.Contains(s.runs, tc.load) {
			t.Errorf("%s: ran %q, want %q", tc.name, s.runs, tc.load)
		}
	}
}

// TestReleaseLines: a release of a commit whose modules have LF mends the
// files and asks for a commit.
func TestReleaseLines(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	const module = "CommonModules/Общий/Ext/Module.bsl"
	put(t, b.Root, module, "a\nb\n", time.Now().Add(-time.Hour))
	put(t, b.snapDir("files"), module, "a\r\nb\r\n", time.Now())
	b.commit(t)
	_, err := b.Release(t.Context(), ReleaseOptions{Target: t.TempDir(), NoCheck: true})
	if !errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), "закоммитьте их и повторите") ||
		!strings.Contains(err.Error(), module) || b.status(t) != " M "+module || b.loaded {
		t.Errorf("release = %v\ngit status: %s", err, b.status(t))
	}
	b.commit(t)
	if _, err = b.Release(t.Context(), ReleaseOptions{Target: t.TempDir(), NoCheck: true}); err != nil {
		t.Errorf("after the commit: %v", err)
	}
}

// TestTakeLines: line ends are no difference to a merge, which leaves the
// files as they are when it is a plan and mends them with those it writes.
func TestTakeLines(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	const module = "CommonModules/Общий/Ext/Module.bsl"
	put(t, b.Root, module, "a\nb\n", time.Now().Add(-time.Hour))
	put(t, b.snapDir("files"), module, "a\r\nb\r\n", time.Now())
	b.commit(t)
	b.source["Catalog.Товары"] = "50"
	if _, err := b.take(t, TakeOptions{Plan: true}, "Catalog.Товары"); err != nil || b.status(t) != "" {
		t.Errorf("a plan: %v\ngit status: %s", err, b.status(t))
	}
	got, err := b.take(t, TakeOptions{}, "Catalog.Товары")
	if err != nil || !slices.Equal(got.Files, []string{"Catalogs/Товары.xml"}) || text(t, b.Root, module) != "a\r\nb\r\n" ||
		!strings.Contains(b.out.String(), "Концы строк приведены к CRLF, как их пишет 1С, файлов: 1") {
		t.Errorf("a merge: %+v, %v, the module %q; it said\n%s", got, err, text(t, b.Root, module), b.out.String())
	}
}
