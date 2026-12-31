// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
)

// answer is a question a person is asked and what they type.
type answer struct{ question, text string }

// answers puts a person at the terminal who is asked exactly this.
func answers(t *testing.T, list ...answer) {
	t.Helper()
	was := person
	t.Cleanup(func() {
		person = was
		if len(list) > 0 {
			t.Errorf("not asked: %q", list)
		}
	})
	person = func(*cobra.Command) asker {
		return func(question string, _ bool) (string, error) {
			if len(list) == 0 || !strings.Contains(question, list[0].question) {
				return "", fmt.Errorf("asked %q, want %q", question, list)
			}
			a := list[0]
			list = list[1:]
			if a.text == ctrlC {
				return "", context.Canceled
			}
			return a.text, nil
		}
	}
}

const ctrlC = "\x03"

// local begins the agent.yaml of the tests.
const local = "allow-from: [127.0.0.1]\n"

// inDir runs a command of the agent in dir.
func inDir(t *testing.T, dir string, args ...string) (code int, out, errOut string) {
	t.Helper()
	return run(t, slices.Concat([]string{"agent"}, args, []string{"--agent-dir", dir})...)
}

// inited is the folder of a new agent whose secrets are kept so.
func inited(t *testing.T, mode agent.Mode) string {
	t.Helper()
	emptyHome(t)
	dir := filepath.Join(t.TempDir(), "ad")
	password, keep := "pw-1", mode == agent.ModeDisk
	if mode == agent.ModeOpen {
		password = ""
	}
	if code, _, errOut := inDir(t, dir, "init", "--no-encryption"); code != 0 {
		t.Fatal(errOut)
	}
	if _, err := agent.OpenSecrets(dir).Renew(t.Context(), password, keep, nil); err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// TestAgentInit: what init asks, what it leaves on the disk, and what it says
// to a script that gives too little.
func TestAgentInit(t *testing.T) {
	const pw, again, every, nets = "мастер-пароль (Enter: без шифрования)", "еще раз", "при каждом запуске", "кому можно"
	const base, key, start = "добавить базу сейчас? [Y/n]", "кому выдать ключ, имя (Enter: никому)", "запустить агента сейчас? [Y/n]"
	enough := []answer{{base, "n"}, {key, ""}, {start, "n"}}
	for _, tc := range []struct {
		name string
		env  string
		args []string
		asks []answer // nil: nobody is there
		code int
		says string
		mode agent.Mode
		from string // the networks in agent.yaml
	}{
		{
			name: "asked at start",
			asks: append([]answer{{pw, "a b"}, {again, "a b"}, {every, "y"}, {nets, "192.0.2.0/24, 198.51.100.7"}}, enough...),
			mode: agent.ModeAsk, from: `"127.0.0.1/32", "::1/128", "192.0.2.0/24", "198.51.100.7"`,
		},
		{
			name: "on the disk",
			asks: append([]answer{
				{pw, "a"}, {again, "b"}, {"не совпали", "a"}, {again, "a"}, {every, ""}, {nets, "x"}, {"\"x\": ни сеть, ни адрес", ""},
			}, enough...),
			mode: agent.ModeDisk, from: `"127.0.0.1/32", "::1/128"`,
		},
		{
			name: "not encrypted", args: []string{"--allow-from", "192.0.2.0/24"}, asks: append([]answer{{pw, ""}}, enough...),
			mode: agent.ModeOpen, from: `"127.0.0.1/32", "::1/128", "192.0.2.0/24"`,
		},
		{
			name: "with all of it", args: []string{"--no-encryption", "--allow-from", "192.0.2.0/24"}, asks: []answer{},
			mode: agent.ModeOpen, from: `"127.0.0.1/32", "::1/128", "192.0.2.0/24"`, says: "==> дальше: one agent base add",
		},
		{name: "a script", env: "a", mode: agent.ModeAsk, from: `"127.0.0.1/32", "::1/128"`, says: "==> дальше: one agent base add"},
		{name: "a script without encryption", args: []string{"--no-encryption"}, mode: agent.ModeOpen, from: `"127.0.0.1/32", "::1/128"`},
		{name: "a script with nothing", code: 5, says: "--no-encryption"},
		{name: "a wrong network", args: []string{"--no-encryption", "--allow-from", "x"}, code: 2, says: `allow-from "x": ни сеть, ни адрес`},
		{name: "Ctrl+C", asks: []answer{{pw, ctrlC}}, code: 130},
		{name: "preview", args: []string{"-n"}, asks: []answer{}, says: "создать"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emptyHome(t)
			t.Setenv(agent.PasswordEnv, tc.env)
			if tc.asks != nil {
				answers(t, tc.asks...)
			}
			dir := filepath.Join(t.TempDir(), "ad")
			code, out, errOut := inDir(t, dir, append([]string{"init"}, tc.args...)...)
			if code != tc.code || !strings.Contains(errOut, tc.says) {
				t.Fatalf("code %d, want %d\n%s", code, tc.code, errOut)
			}
			if tc.mode == "" {
				if _, err := os.Stat(filepath.Join(dir, agent.ConfigFile)); err == nil {
					t.Error("agent.yaml is there")
				}
				return
			}
			if fp, err := agent.CertFingerprint(filepath.Join(dir, agent.CertFile)); err != nil || out != fp+"\n" {
				t.Errorf("stdout: %q", out)
			}
			if mode, err := agent.OpenSecrets(dir).Mode(); err != nil || mode != tc.mode {
				t.Errorf("mode %s, %v; want %s", mode, err, tc.mode)
			}
			if got := text(t, filepath.Join(dir, agent.ConfigFile)); !strings.Contains(got, "\nallow-from: ["+tc.from+"]\n") {
				t.Errorf("agent.yaml:\n%s", got)
			}
			if _, wrong := agent.ReadConfig(dir); len(wrong) > 0 {
				t.Error(wrong)
			}
			answers(t) // init again is refused before any question
			if code, _, errOut := inDir(t, dir, "init"); code != 5 || !strings.Contains(errOut, "уже настроен") {
				t.Errorf("init again: code %d\n%s", code, errOut)
			}
		})
	}
}

// TestPasswd: the modes from one to another, a forgotten password, and the
// refusals.
func TestPasswd(t *testing.T) {
	const now, pw, again, every = "мастер-пароль:", "новый мастер-пароль", "еще раз", "при каждом запуске"
	dir, run := configured(t, agent.ModeOpen, local+"cluster: {user: a, password: secret:cluster}\nbases:\n  shop:\n"+
		"    file: C:\\nowhere\\shop\n    role: dev\n    data: {user: ro, password: 'file:secrets\\ro.txt'}\n")
	if err := agent.OpenSecrets(dir).Set(t.Context(), map[string]string{"cluster": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	try := func(code int, mode agent.Mode, says string, args []string, asks ...answer) string {
		t.Helper()
		answers(t, asks...)
		out := run(code, says, append([]string{"passwd"}, args...)...)
		if m, err := agent.OpenSecrets(dir).Mode(); err != nil || m != mode {
			t.Errorf("passwd %q: %s, %v; want %s", args, m, err, mode)
		}
		return out
	}
	reset := []string{"--reset"}
	try(0, agent.ModeOpen, "сейчас секреты без шифрования", []string{"-n"})
	if errOut := text(t, filepath.Join(dir, agent.SecretsFile)); !strings.Contains(errOut, "s3cret") {
		t.Errorf("secrets.yaml:\n%s", errOut)
	}
	try(0, agent.ModeDisk, "остались открытыми: bases.shop.data.password", nil, answer{pw, "a"}, answer{again, "a"}, answer{every, "n"})
	try(0, agent.ModeAsk, "спрашивается при запуске", nil, answer{pw, "b"}, answer{again, "b"}, answer{every, "y"})
	try(130, agent.ModeAsk, "", nil, answer{now, ctrlC})
	try(5, agent.ModeAsk, "неверный мастер-пароль", nil, answer{now, "a"}, answer{"не подходит", "a"}, answer{"не подходит", "a"})
	try(0, agent.ModeOpen, "без шифрования", nil, answer{now, "b"}, answer{pw, ""})
	if v, err := agent.OpenSecrets(dir).Get("cluster"); err != nil || v != "s3cret" {
		t.Errorf("after all of it: %q, %v", v, err)
	}

	try(0, agent.ModeAsk, "спрашивается при запуске", nil, answer{pw, "b"}, answer{again, "b"}, answer{every, "y"})
	try(0, agent.ModeAsk, "стереть секреты", []string{"--reset", "-n"})
	try(5, agent.ModeAsk, "не подтверждено", reset, answer{"будут стерты", ""})
	cert := filepath.Join(dir, "tls", "cert.pem")
	was := agent.CertHosts(cert)
	if out := try(0, agent.ModeDisk, "one agent connect", reset, answer{"будут стерты", "y"}, answer{pw, "c"}, answer{again, "c"}, answer{every, ""}); strings.Count(out, ":") != 31 {
		t.Errorf("passwd --reset printed %q", out)
	}
	if now := agent.CertHosts(cert); !slices.Equal(now, was) {
		t.Errorf("the certificate is for %v, was for %v", now, was)
	}
	if _, err := agent.OpenSecrets(dir).Get("cluster"); !errors.Is(err, config.ErrNotFound) {
		t.Errorf("a secret after --reset: %v", err)
	}

	nobody(t)
	run(5, "запустите его в терминале", "passwd")
	run(5, "запустите его в терминале", "passwd", "--reset")
	write(t, filepath.Join(dir, agent.SecretsFile), "secrets: [")
	answers(t)
	run(1, "one agent passwd --reset", "passwd")
	try(0, agent.ModeOpen, "секреты стерты", reset, answer{"будут стерты", "y"}, answer{pw, ""})
}

// TestLockedAgent: what serve, install, status, doctor and notify make
// of a master password that is not on the disk.
func TestLockedAgent(t *testing.T) {
	dir, try := configured(t, agent.ModeAsk, local+"listen: 127.0.0.1:0\ncluster: {user: a, password: secret:cluster}\n"+
		"notify: {ci: {type: http, url: secret:hook}}\n")
	if err := agent.OpenSecrets(dir).Set(t.Context(), map[string]string{"cluster": "s3cret", "hook": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	try(5, "мастер-пароль спросить некого", "serve")
	try(5, "one agent passwd", "install")
	try(5, "мастер-пароль спросить некого", "notify", "ci")
	try(0, "мастер-пароль спрашивается при запуске", "status")
	doctor := func(code int, says string) {
		t.Helper()
		got, out, errOut := run(t, "doctor", "--agent-dir", dir)
		if got != code || strings.Count(out, "мастер-пароль") != strings.Count(says, "мастер-пароль") || !strings.Contains(out, says) {
			t.Errorf("doctor: code %d, want %d and %q\n%s%s", got, code, says, out, errOut)
		}
	}
	doctor(1, "внимание\tсекреты\tне проверены, нужен мастер-пароль")
	t.Setenv(agent.PasswordEnv, "wrong")
	doctor(1, "неверный мастер-пароль в переменной")
	const ask, again = "мастер-пароль:", "не подходит, еще раз:"
	answers(t, answer{ask, "1"}, answer{again, "2"}, answer{again, "3"})
	doctor(1, "неверный мастер-пароль; если он забыт") // and the rest is checked all the same
	answers(t, answer{ask, ctrlC})
	doctor(130, "")
}
