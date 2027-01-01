// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestDumpAfterAttribute: an attribute added since the last time does not make
// one dump the whole configuration: the platform gives the versions, the
// object is dumped by its name, and the rest goes by the versions.
func TestDumpAfterAttribute(t *testing.T) {
	const info = "ConfigDumpInfo.xml"
	versions := func(entries string) string {
		return "<ConfigDumpInfo>\n<ConfigVersions>\n" + entries + "</ConfigVersions>\n</ConfigDumpInfo>\n"
	}
	was := versions(`<Metadata name="Catalog.Товары" id="a" configVersion="1"/>` + "\n")
	now := versions(`<Metadata name="Catalog.Товары" id="a" configVersion="2"/>` + "\n" +
		`<Metadata name="Catalog.Товары.Attribute.Цена" id="b"/>` + "\n")
	first := map[string]string{rootFile: rootXML("1", "Товары"), goods: brand("1")}
	s := newShop(t, first)
	s.Exact = true
	s.pull(t, with(first, info, was))

	next := with(first, goods, brand("2"))
	s.commit(t, next)
	var dumps []string
	exec := s.P.Runner.Exec
	s.P.Runner.Exec = func(ctx context.Context, exe string, args []string) error {
		if slices.Contains(args, "/DumpConfigToFiles") {
			what := "by versions"
			if i := slices.Index(args, "-listFile"); i >= 0 {
				list, _ := os.ReadFile(args[i+1])
				what = strings.TrimSpace(strings.TrimPrefix(string(list), "\ufeff"))
			} else if slices.Contains(args, "-configDumpInfoOnly") {
				what = "versions"
			} else if !slices.Contains(args, "-update") {
				what = "everything"
			}
			dumps = append(dumps, what)
		}
		return exec(ctx, exe, args)
	}
	if r := s.pull(t, with(next, info, now)); !r.Same() {
		t.Errorf("the release differs: %+v", r)
	}
	if want := []string{"versions", "Catalog.Товары", "by versions"}; !slices.Equal(dumps, want) {
		t.Errorf("dumped %q, want %q", dumps, want)
	}
}
