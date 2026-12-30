// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/assanoff/one/agent"
)

func TestParseExpires(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
	for in, want := range map[string]time.Time{
		"90d":        now.AddDate(0, 0, 90),
		"36h":        now.Add(36 * time.Hour),
		"2027-03-01": time.Date(2027, 3, 1, 0, 0, 0, 0, time.Local),
	} {
		got, err := parseExpires(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseExpires(%s) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"0d", "-5h", "2020-01-01", "yesterday", "d"} {
		if _, err := parseExpires(in, now); err == nil {
			t.Errorf("parseExpires(%s) took it", in)
		}
	}
}

func TestSetAgent(t *testing.T) {
	file := filepath.Join(t.TempDir(), "one", "config.yaml")
	if err := setAgent(file, "srv1", "https://a:3230", "AA:BB", "env:K"); err != nil {
		t.Fatal(err)
	}
	const before = "# мои базы\nhome: D:\\1C # дом\nagents:\n  srv1:\n    url: https://old\n    key: env:MINE\n"
	if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setAgent(file, "srv1", "https://b:3230", "CC:DD", "env:MINE"); err != nil {
		t.Fatal(err)
	}
	if err := setAgent(file, "srv2", "https://c:3230", "EE:FF", "env:K2"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(file)
	for _, want := range []string{
		"# мои базы", "home: D:\\1C # дом", "url: https://b:3230", "fingerprint: CC:DD",
		"key: env:MINE", "srv2:", "url: https://c:3230",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("config lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(string(got), "https://old") {
		t.Errorf("the old url stayed:\n%s", got)
	}
}

func TestAgentExitCodes(t *testing.T) {
	h := emptyHome(t)
	dir := filepath.Join(h, "agent")
	code, out, errOut := run(t, "agent", "init", "--no-encryption", "--agent-dir", dir)
	if code != ExitOK || len(strings.TrimSpace(out)) != 95 {
		t.Fatalf("init = %d, %q, %s", code, out, errOut)
	}
	if !strings.Contains(errOut, "дальше: one agent base add") {
		t.Errorf("what to do after init: %s", errOut)
	}
	if code, out, errOut := run(t, "agent", "status", "--agent-dir", dir); code != ExitOK ||
		!strings.Contains(out, "0, 0 Б, не удаляются (limits.keep-files)") {
		t.Errorf("status = %d, %s\n%s", code, errOut, out)
	}
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"agent", "init", "--agent-dir", dir}, ExitRefused},
		{[]string{"agent", "user", "add", "bob", "--agent-dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "Bob", "--bases", "*", "--agent-dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "bob", "--scope", "root", "--bases", "*", "--agent-dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "bob", "--bases", "*", "--expires", "soon", "--agent-dir", dir}, ExitUsage},
		{[]string{"agent", "user", "add", "bob", "--bases", "*", "--agent-dir", dir}, ExitOK},
		{[]string{"agent", "user", "add", "bob", "--bases", "*", "--agent-dir", dir}, ExitRefused},
		{[]string{"agent", "user", "revoke", "nobody", "--agent-dir", dir}, ExitNotFound},
		{[]string{"agent", "user", "revoke", "bob", "--agent-dir", dir}, ExitOK},
		{[]string{"agent", "user", "rotate", "bob", "--agent-dir", dir}, ExitOK},
		{[]string{"agent", "user", "list", "--agent-dir", filepath.Join(h, "none")}, ExitNotFound},
		{[]string{"agent", "serve", "--agent-dir", filepath.Join(h, "none")}, ExitNotFound},
		{[]string{"agent", "trust", "srv1", "http://a"}, ExitUsage},
		{[]string{"agent", "trust", "Srv", "https://a"}, ExitUsage},
		{[]string{"agent", "trust", "srv1", "https://a", "--key", "plain"}, ExitUsage},
	} {
		if code, _, errOut := run(t, tc.args...); code != tc.code {
			t.Errorf("one %s = %d, want %d: %s", strings.Join(tc.args, " "), code, tc.code, errOut)
		}
	}
	code, out, _ = run(t, "agent", "user", "list", "--agent-dir", dir)
	if code != ExitOK || !strings.Contains(out, "bob") || !strings.Contains(out, "действует") {
		t.Errorf("user list = %d:\n%s", code, out)
	}
}

// TestDirIsGlobal: -C/--dir works in every command, no command has a flag
// of its own under its name or the name of another global flag; the agent
// takes its folder from --agent-dir, and so does the service.
func TestDirIsGlobal(t *testing.T) {
	root := NewRootCmd()
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			if g := root.PersistentFlags().Lookup(f.Name); g != nil && f != g {
				t.Errorf("%s has its own --%s", c.CommandPath(), f.Name)
			}
			if f.Shorthand != "" && f.Name != "help" && root.PersistentFlags().ShorthandLookup(f.Shorthand) != nil {
				t.Errorf("%s has its own -%s", c.CommandPath(), f.Shorthand)
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)

	c, rest, err := root.Find(agent.ServeArgs(`D:\one-agent`))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ParseFlags(rest); err != nil {
		t.Fatal(err)
	}
	if dir := c.Flag("agent-dir"); c.CommandPath() != "one agent serve" || dir.Value.String() != `D:\one-agent` {
		t.Errorf("the service runs %s with --agent-dir %s", c.CommandPath(), dir.Value)
	}

	h := emptyHome(t)
	t.Chdir(h)
	if code, out, stderr := run(t, "agent", "init", "--no-encryption", "-C", h, "--agent-dir", "srv"); code != ExitOK {
		t.Fatalf("exit %d: %s%s", code, out, stderr)
	}
	if _, err := os.Stat(filepath.Join(h, "srv", agent.ConfigFile)); err != nil {
		t.Errorf("--agent-dir is not taken from the folder of -C: %v", err)
	}
}

func TestWindowAddr(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	named := &agent.Config{Dir: t.TempDir()}
	if _, err := agent.OpenSecrets(named.Dir).Renew(t.Context(), "", false, []string{"1c.example.com", "192.0.2.10"}); err != nil {
		t.Fatal(err)
	}
	if got := windowAddr(named, "[::]:3230"); got != "https://1c.example.com:3230 (на всех адресах сервера)" {
		t.Errorf("windowAddr of an agent that has a name = %s", got)
	}
	for in, want := range map[string]string{
		"127.0.0.1:3230": "https://127.0.0.1:3230",
		"[::]:3230":      "https://" + host + ":3230 (на всех адресах сервера)",
		"0.0.0.0:3230":   "https://" + host + ":3230 (на всех адресах сервера)",
	} {
		if got := windowAddr(&agent.Config{Dir: t.TempDir()}, in); got != want {
			t.Errorf("windowAddr(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestEventLine(t *testing.T) {
	at := time.Date(2026, 12, 19, 15, 4, 5, 0, time.Local)
	for _, tc := range []struct {
		e    agent.Event
		want string
	}{
		{
			agent.Event{Time: at, User: "alice", What: "push", Base: "shop-prod", Outcome: "выполнена", Took: 65432 * time.Millisecond},
			"15:04:05 alice push shop-prod выполнена 1m5.4s",
		},
		{agent.Event{Time: at, What: "info", Outcome: "отказ 401: нужен ключ", Took: 1234567}, "15:04:05 - info - отказ 401: нужен ключ 1ms"},
		{agent.Event{Time: at, User: "alice", What: "push", Base: "shop", Outcome: "начата op_1"}, "15:04:05 alice push shop начата op_1"},
	} {
		line := eventLine(tc.e)
		if got := strings.Join(strings.Fields(line), " "); got != tc.want || strings.Count(line, "\n") != 1 {
			t.Errorf("eventLine = %q, want %q", got, tc.want)
		}
	}
}

// TestStopping: an operation is waited for after Ctrl+C, not when the
// window is closed; what was cut by the stop is remembered.
func TestStopping(t *testing.T) {
	under := []agent.Op{{Op: "push", Base: "shop-prod"}}
	for cause, waits := range map[string]bool{"interrupt signal received": true, "terminated signal received": false} {
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(errors.New(cause))
		var out strings.Builder
		w := &window{out: &out}
		w.heard(agent.Event{What: "cfg.dump", Base: "shop-prod", State: agent.StateCanceled}) // by its client
		now := w.stopping(ctx, under)
		cut := false
		select {
		case <-now:
			cut = true
		default:
		}
		if cut == waits || !strings.Contains(out.String(), "push shop-prod") {
			t.Errorf("%s: cut %v: %s", cause, cut, out.String())
		}
		w.heard(agent.Event{What: "push", Base: "shop-prod", State: agent.StateCanceled})
		if strings.Join(w.cut, ",") != "push shop-prod" {
			t.Errorf("%s: cut short %q", cause, w.cut)
		}
	}
}
