// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package config

import (
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestUnknownKeys(t *testing.T) {
	const text = `home: C:\1C\bases
artefacts: C:\1C\artifacts
Timeout: 5m
common: &common {role: dev}
bases:
  shop: {file: C:\b, rol: prod}
  crm:
    <<: *common
    file: C:\c
    Password: env:X
projects:
  shop: {dirr: C:\p}
agents:
  srv1:
    url: https://1c.example.com:3230
    fingerprnt: AB
`
	var got []string
	for _, k := range UnknownKeys([]byte(text)) {
		got = append(got, k.Error())
	}
	want := []string{
		"artefacts (строка 2)", "common (строка 4)", "bases.shop.rol (строка 6)",
		"projects.shop.dirr (строка 12)", "agents.srv1.fingerprnt (строка 16)",
	}
	if len(got) != len(want) {
		t.Fatalf("UnknownKeys = %q, want %q", got, want)
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("%q, want %q", got[i], want[i])
		}
	}
	if !strings.Contains(got[4], "есть: fingerprint, key, url") {
		t.Errorf("%q does not name the keys there are", got[4])
	}
	for _, text := range []string{"", "# ничего\n", "[", "- a\n"} {
		if got := UnknownKeys([]byte(text)); got != nil {
			t.Errorf("UnknownKeys(%q) = %v", text, got)
		}
	}
}

// TestView: what config view prints goes back into the file: the keys are
// those of the file, and of a base only what is set is there.
func TestView(t *testing.T) {
	c := &Config{
		Home:     `C:\1C\bases`,
		Bases:    map[string]*BaseSpec{"shop": {File: `C:\b`, CheckModes: []string{"Server"}}},
		Projects: map[string]*ProjectSpec{"shop": {Dir: `C:\p`}},
		Agents:   map[string]*AgentSpec{"srv1": {URL: "https://x", Fingerprint: "AB", Key: "env:K"}},
	}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	out, err := yaml.Marshal(c.View())
	if err != nil {
		t.Fatal(err)
	}
	if bad := UnknownKeys(out); bad != nil {
		t.Errorf("the view has keys the file does not: %v", bad)
	}
	for _, want := range []string{"check-modes:", "srv1:", "fingerprint: AB", "timeout: 2h0m0s", "agent-wait: 5s", "tab-wait: 1s", "link-wait: 5m0s", "prod-dir: \"\""} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "password") {
		t.Errorf("a key nobody set:\n%s", out)
	}
}

// TestFillTellsAll: one mistake does not hide the others.
func TestFillTellsAll(t *testing.T) {
	c := &Config{
		Bases:   map[string]*BaseSpec{"a": {}, "b": nil, "c": {File: "x"}},
		Agents:  map[string]*AgentSpec{"srv1": {URL: "https://x", Key: "env:K"}},
		TabWait: -time.Second,
	}
	err := c.Fill()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"агент srv1: нет fingerprint", "база a: нужен file", "база b: пустое описание", "tab-wait: -1s: нужен срок"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
}

// TestUnstatedRole: a server base nobody gave a role may be prod, and one
// does not change it.
func TestUnstatedRole(t *testing.T) {
	for _, tc := range []struct {
		b  Base
		ok bool
	}{
		{Base{Server: "s", Ref: "r"}, false},
		{Base{Server: "s", Ref: "r", Role: RoleData}, true},
		{Base{File: `C:\b`}, true},
	} {
		if err := tc.b.Writable(false); (err == nil) != tc.ok {
			t.Errorf("Writable(%+v) = %v", tc.b, err)
		}
	}
}
