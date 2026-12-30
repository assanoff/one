// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/agent"
)

// TestEditYAML: only the key asked for changes, whatever is around it.
func TestEditYAML(t *testing.T) {
	const text = "# top\nlisten: :1 # port\n# about bases\nbases:\n  shop: {role: prod}\n  # versioned\n  shop.v2:\n" +
		"    role: dev # build\n    data: {}\n# the end\n"
	set := func(path, value string) func(*yaml.Node) error {
		return func(root *yaml.Node) error {
			in, key := find(root, path, true)
			put(in, key, valueNode(value))
			return nil
		}
	}
	for _, tc := range []struct{ name, text, path, value, was, now string }{
		{"a value", text, "listen", ":2", "listen: :1 #", "listen: :2 #"},
		{"in {}", text, "bases.shop.role", "data", "{role: prod}", "{role: data}"},
		{"a name with a dot", text, "bases.shop.v2.role", "test", "role: dev #", "role: test #"},
		{"a new key of it", text, "bases.shop.v2.ref", "x", "    data: {}\n", "    data: {}\n    ref: x\n"},
		{"in an empty {}", text, "bases.shop.v2.data.user", "ro", "data: {}", "data:\n      user: ro"},
		{"in {} with a comment", "bases: {} # none\n", "bases.shop.ref", "x", " {} # none\n", " # none\n  shop:\n    ref: x\n"},
		{"a list", text, "bases.shop.role", "[a, b]", "{role: prod}", "{role: [a, b]}"},
		{"not YAML", text, "listen", "@shop", ":1 #", "'@shop' #"},
		{"a comment", text, "listen", "#shop", ":1 #", "'#shop' #"},
		{"text and a comment", text, "listen", "adm #1", ":1 #", "'adm #1' #"},
		{"a list and a comment", text, "listen", "[a] # b", ":1 #", "'[a] # b' #"},
		{"nothing", text, "listen", "", ":1 #", `"" #`},
		{"in an alias", "a: &x {user: ro, more: {k: v}}\nb: *x\n", "b.user", "rw", "b: *x", "b: {user: rw, more: {k: v}}"},
		{"deep in an alias", "a: &x {user: ro, more: {k: v}}\nb: *x\n", "b.more.k", "w", "b: *x", "b: {user: ro, more: {k: w}}"},
		{"an empty file", "", "limits.rows", "5", "", "limits:\n  rows: 5\n"},
		{"a value to a mapping", "limits: 5\n", "limits.rows", "5", "limits: 5\n", "limits:\n  rows: 5\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := editYAML([]byte(tc.text), set(tc.path, tc.value))
			want := strings.Replace(tc.text, tc.was, tc.now, 1)
			if err != nil || string(got) != want {
				t.Errorf("%v\n%s\nwant\n%s", err, got, want)
			}
		})
	}
	for _, path := range []string{"nope", "listen.x", "bases.nope.role", "bases.shop.v3"} {
		_, err := editYAML([]byte(text), func(root *yaml.Node) error {
			if in, key := find(root, path, false); index(in, key) >= 0 {
				return fmt.Errorf("%s is found", path)
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
	if _, err := editYAML([]byte("[a]"), set("a", "b")); err == nil {
		t.Error("a list is taken for settings")
	}
	// {} on a line after the comment would not be YAML.
	got, err := editYAML([]byte("bases: # ours\n  shop: {}\n"), func(root *yaml.Node) error {
		mapping(root, "bases").Content = nil
		return nil
	})
	if err != nil || string(got) != "bases: {} # ours\n" {
		t.Errorf("the last base gone: %v\n%s", err, got)
	}
	// The template of init is written as the commands write: a command changes
	// one line of it.
	template := fmt.Sprintf(agent.ConfigTemplate, ":3230", `"127.0.0.1/32"`)
	got, err = editYAML([]byte(template), set("allow-prod-writes", "true"))
	if want := template + "allow-prod-writes: true\n"; err != nil || string(got) != want {
		t.Errorf("%v\n%s\nwant\n%s", err, got, want)
	}
}
