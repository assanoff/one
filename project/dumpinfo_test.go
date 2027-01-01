// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/platform"
)

// versionsXML is a ConfigDumpInfo.xml of entries "name id version".
func versionsXML(entries ...string) string {
	var b strings.Builder
	b.WriteString("\ufeff<?xml version=\"1.0\"?>\r\n<ConfigDumpInfo version=\"2.20\">\r\n\t<ConfigVersions>\r\n")
	for _, e := range entries {
		f := strings.Fields(e)
		b.WriteString("\t\t<Metadata name=\"" + f[0] + "\" id=\"" + f[1] + "\"")
		if len(f) > 2 {
			b.WriteString(" configVersion=\"" + f[2] + "\"")
		}
		b.WriteString("/>\r\n")
	}
	return b.String() + "\t</ConfigVersions>\r\n</ConfigDumpInfo>"
}

var (
	goods     = []string{"Catalog.Товары a v1", "Catalog.Товары.Attribute.Вес b", "Catalog.Товары.ObjectModule a.0 m1", "Role.Все c r1"}
	withPrice = []string{"Catalog.Товары a v2", "Catalog.Товары.Attribute.Вес b", "Catalog.Товары.Attribute.Цена d", "Catalog.Товары.ObjectModule a.0 m2", "Role.Все c r1"}
)

func TestChangedSince(t *testing.T) {
	for _, tc := range []struct {
		name     string
		was, now []string
		want     []string
		listed   bool
	}{
		{"the same", goods, goods, nil, true},
		{"a module", goods, []string{"Catalog.Товары a v1", "Catalog.Товары.Attribute.Вес b", "Catalog.Товары.ObjectModule a.0 m2", "Role.Все c r1"}, []string{"Catalog.Товары.ObjectModule"}, true},
		{"a new attribute", goods, withPrice, []string{"Catalog.Товары", "Catalog.Товары.ObjectModule"}, true},
		{"a new object", goods, append([]string{"Catalog.Склады e x1"}, goods...), []string{"Catalog.Склады"}, true},
		// The rights of a role name attributes, and its version stays.
		{"an attribute removed", withPrice, goods, nil, false},
		{"an attribute renamed", goods, []string{"Catalog.Товары a v2", "Catalog.Товары.Attribute.Масса b", "Catalog.Товары.ObjectModule a.0 m1", "Role.Все c r1"}, nil, false},
		{"an object removed", withPrice, []string{"Role.Все c r1"}, nil, false},
	} {
		dir := t.TempDir()
		put(t, dir, "was.xml", versionsXML(tc.was...), time.Now())
		put(t, dir, "now.xml", versionsXML(tc.now...), time.Now())
		got, listed, err := changedSince(filepath.Join(dir, "was.xml"), filepath.Join(dir, "now.xml"))
		if err != nil || listed != tc.listed || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, %v, %v, want %q", tc.name, got, listed, err, tc.want)
		}
	}
	dir := t.TempDir()
	put(t, dir, "was.xml", versionsXML(goods...), time.Now())
	put(t, dir, "now.xml", strings.Replace(versionsXML(goods...), "2.20", "2.21", 1), time.Now())
	if _, listed, err := changedSince(filepath.Join(dir, "was.xml"), filepath.Join(dir, "now.xml")); listed || err != nil {
		t.Errorf("another format of the files: %v, %v", listed, err)
	}
}

// TestDump: a folder with a dump gets what the platform says has changed since,
// by names; what it cannot name is left to -update.
func TestDump(t *testing.T) {
	for _, tc := range []struct {
		name     string
		was, now []string
		want     []string // the runs after the one for the versions
	}{
		{"no dump", nil, goods, nil},
		{"the same", goods, goods, nil},
		{"a new attribute", goods, withPrice, []string{"Catalog.Товары Catalog.Товары.ObjectModule"}},
		{"an attribute removed", withPrice, goods, []string{"-update"}},
	} {
		dir := t.TempDir()
		info := filepath.Join(dir, dumpInfoName)
		if tc.was != nil {
			put(t, dir, dumpInfoName, versionsXML(tc.was...), time.Now())
		}
		var runs []string
		r := &platform.Runner{Exe: "1cv8.exe", LogDir: t.TempDir()}
		r.Exec = func(_ context.Context, _ string, args []string) error {
			to := args[slices.Index(args, "/DumpConfigToFiles")+1]
			switch {
			case slices.Contains(args, "-configDumpInfoOnly"):
				if to == dir {
					t.Errorf("%s: the versions are written over the old ones", tc.name)
				}
			case slices.Contains(args, "-listFile"):
				list, err := os.ReadFile(args[slices.Index(args, "-listFile")+1])
				runs = append(runs, strings.Join(strings.Fields(strings.TrimPrefix(string(list), "\ufeff")), " "))
				return err
			case slices.Contains(args, "-update"):
				runs = append(runs, "-update")
			case tc.was != nil:
				t.Errorf("%s: a whole dump", tc.name)
			}
			put(t, to, dumpInfoName, versionsXML(tc.now...), time.Now())
			return nil
		}
		if err := Dump(t.Context(), r, platform.Conn{File: "base"}, "base-dump", dir); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(info)
		if got, want := string(data), versionsXML(tc.now...); got != want || !slices.Equal(runs, tc.want) {
			t.Errorf("%s: runs %q, want %q; the versions\n%s\nwant\n%s", tc.name, runs, tc.want, got, want)
		}
	}
}
