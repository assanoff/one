// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestBehind(t *testing.T) {
	for _, tc := range []struct {
		name     string
		was, now []string
		want     []string
	}{
		{"the same", goods, goods, nil},
		{"only versions", goods, []string{"Catalog.Товары a v1", "Catalog.Товары.Attribute.Вес b", "Catalog.Товары.ObjectModule a.0 m2", "Role.Все c r1"}, nil},
		{"a new attribute", goods, withPrice, []string{"Catalog.Товары", "Catalog.Товары.ObjectModule"}},
		{"an attribute removed", withPrice, goods, []string{"Catalog.Товары", "Catalog.Товары.ObjectModule"}},
		{"a file to delete", withPrice, []string{"Catalog.Товары a v3", "Role.Все c r1"}, nil},
		{"a new object", goods, append([]string{"Catalog.Склады e x1"}, goods...), []string{"Catalog.Склады"}},
	} {
		dir := t.TempDir()
		put(t, dir, "was.xml", versionsXML(tc.was...), time.Now())
		put(t, dir, "now.xml", versionsXML(tc.now...), time.Now())
		was, errWas := readVersions(filepath.Join(dir, "was.xml"))
		now, errNow := readVersions(filepath.Join(dir, "now.xml"))
		if err := errors.Join(errWas, errNow); err != nil {
			t.Fatal(err)
		}
		if got := behind(was, now); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestCatchUp: after a load that has added an attribute the snapshot gets the
// object from the base and the versions of the load; when that fails, or is
// broken off, the next dump is a whole one.
func TestCatchUp(t *testing.T) {
	for _, fails := range []bool{false, true} {
		p, _, _, _ := snapBench(t, opened)
		info := p.snapDir("files", dumpInfoName)
		catchUp := func() error {
			return p.CatchUp(t.Context(), p.Conn, "base-dump-last", p.snapDir("files"), p.state().dumpInfo())
		}
		put(t, p.snapDir("files"), dumpInfoName, versionsXML(goods...), time.Now())
		put(t, p.oneDir("state"), dumpInfoName, versionsXML(withPrice...), time.Now())
		listed := ""
		p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
			if _, err := os.Stat(info); err == nil {
				t.Error("the old versions are there while the objects are dumped")
			}
			data, err := os.ReadFile(args[slices.Index(args, "-listFile")+1])
			if listed = string(data); fails {
				err = errors.New("код 1")
			}
			return err
		}
		if err := catchUp(); err != nil {
			t.Fatal(err)
		}
		if want := "\ufeffCatalog.Товары\r\nCatalog.Товары.ObjectModule\r\n"; listed != want {
			t.Errorf("dumped %q, want %q", listed, want)
		}
		data, _ := os.ReadFile(info)
		if got, want := string(data), versionsXML(withPrice...); !fails && got != want {
			t.Errorf("versions of the snapshot\n%s\nwant\n%s", got, want)
		}
		if _, update := DumpToFiles(p.snapDir("files")); update == fails {
			t.Errorf("failed %v: the next dump is by the versions: %v", fails, update)
		}
		p.Runner.Exec = func(context.Context, string, []string) error {
			t.Error("caught up, and something is dumped again")
			return nil
		}
		if err := catchUp(); err != nil {
			t.Fatal(err)
		}
	}
}
