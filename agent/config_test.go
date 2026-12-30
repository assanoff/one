// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
)

// TestReadConfig: all that is wrong with agent.yaml is told at once, what
// is right is read, and a value is never repeated: it may be a password.
func TestReadConfig(t *testing.T) {
	dir := t.TempDir()
	const text = `allow-from: [vpn, 10.0.0.0/8]
bogus: 1
limits: {rows: s3cret-word}
bases:
  both: {ref: a, file: b}
  good: {ref: good}
  open: {ref: open, data: {password: s3cret}}
  key: {ref: key, admin: {password: "secret:tls"}}
listen: "3230"
`
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	c, wrong := ReadConfig(dir)
	if c == nil || c.Bases["good"] == nil || c.Bases["good"].Role != config.RoleProd {
		t.Fatalf("what is right is not read: %+v", c)
	}
	all := errors.Join(wrong...).Error()
	for _, want := range []string{
		"строка 2: неизвестный ключ bogus", "строка 3: значение не того вида", `allow-from "vpn"`,
		"база both: file и ref вместе", "bases.open.data.password: только ссылкой",
		"bases.key.admin.password: имя secret:tls занято", `listen "3230": нужен порт`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if len(wrong) != 7 || strings.Contains(all, "s3cret") {
		t.Errorf("%d errors:\n%s", len(wrong), all)
	}
}

// TestOldAgent: an agent older than -v refuses the field it does not know,
// and the person reads why; without -v the field is not sent, and the agent
// works as before.
func TestOldAgent(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op      string         `json:"op"`
			Base    string         `json:"base"`
			Args    map[string]any `json:"args"`
			Preview bool           `json:"preview"`
		}
		if err := decodeJSON(r, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "USAGE", "message": err.Error()}})
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(Op{ID: "op_1"})
	}))
	defer srv.Close()
	cl := NewClient("old", srv.URL, Fingerprint(srv.Certificate().Raw), "k")
	if op, err := cl.Start(t.Context(), OpRequest{Op: "cfg.dump", Base: "shop"}); err != nil || op.ID != "op_1" {
		t.Errorf("without -v: %+v, %v", op, err)
	}
	_, err := cl.Start(t.Context(), OpRequest{Op: "cfg.dump", Base: "shop", Verbose: true})
	if !errors.Is(err, config.ErrRefused) || !strings.Contains(err.Error(), "еще не умеет -v") {
		t.Errorf("with -v: %v", err)
	}
	if _, err := cl.Start(t.Context(), OpRequest{Op: "", Args: map[string]any{"a": 1}, Verbose: false}); err != nil {
		t.Errorf("no field sent, and yet: %v", err)
	}
}
