// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"errors"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestCollect fails when a module one imports has no licence file: better
// here than at a release.
func TestCollect(t *testing.T) {
	parts, err := collect("../..")
	if err != nil {
		t.Fatal(err)
	}
	text, err := render(parts)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\nGo 1.", "\nhtmx (", "\ngithub.com/spf13/cobra v", "Apache License", "Zero-Clause BSD",
		"\ngithub.com/go-ole/go-ole v",       // Windows alone
		"Copyright 2011-2016 Canonical Ltd.", // the NOTICE of yaml
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestNoLicence(t *testing.T) {
	if _, err := texts(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a module without a licence: %v", err)
	}
}

// TestTargets: a system added to a release only would go out without the
// licences of its modules.
func TestTargets(t *testing.T) {
	data, err := os.ReadFile("../../.goreleaser.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range regexp.MustCompile(`(?m)^ +- ([a-z]+)_([a-z0-9]+)\r?$`).FindAllStringSubmatch(string(data), -1) {
		got = append(got, m[1]+"/"+m[2])
	}
	if !slices.Equal(got, targets) {
		t.Errorf(".goreleaser.yaml has %v, licenses %v", got, targets)
	}
}
