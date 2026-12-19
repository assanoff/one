// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/assanoff/one/config"
)

func TestExternalRoot(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	epf := write("epf/Цены.xml", `<MetaDataObject><ExternalDataProcessor uuid="1">`)
	write("epf/Цены/Ext/ObjectModule.bsl", "")
	erf := write("erf/Отчёт.xml", `<MetaDataObject><ExternalReport uuid="2">`)
	write("two/a.xml", "")
	write("two/b.xml", "")
	cfg := write("cfg/Configuration.xml", `<MetaDataObject><Configuration uuid="3">`)
	for _, tt := range []struct {
		path, root, ext string
		err             error
	}{
		{filepath.Join(dir, "epf"), epf, ".epf", nil},
		{epf, epf, ".epf", nil},
		{filepath.Join(dir, "erf"), erf, ".erf", nil},
		{filepath.Join(dir, "two"), "", "", config.ErrNotFound},
		{filepath.Join(dir, "none"), "", "", config.ErrNotFound},
		{cfg, "", "", config.ErrRefused},
	} {
		t.Run(filepath.Base(tt.path), func(t *testing.T) {
			root, ext, err := externalRoot(tt.path)
			if root != tt.root || ext != tt.ext || !errors.Is(err, tt.err) || (tt.err == nil) != (err == nil) {
				t.Errorf("externalRoot = %q, %q, %v; want %q, %q, %v", root, ext, err, tt.root, tt.ext, tt.err)
			}
		})
	}
}
