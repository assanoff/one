// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/cluster"
)

// agentYAML is that of a person: with comments and an order.
const agentYAML = `# our agent
listen: 127.0.0.1:0 # port
allow-from: [127.0.0.1]
# the bases
bases:
  shop: # the shop
    file: C:\nowhere\shop
    role: dev
    data: {user: ro, password: 'secret:bases.shop.data.password'} # reads
    admin: {user: admin, password: 'env:NO_SUCH_PW'}
limits: {rows: 100} # few
`

// configured is the folder of an agent with this agent.yaml; a try is a command of
// it that must end with code and say it all, and tell no secret.
func configured(t *testing.T, mode agent.Mode, text string) (dir string, try func(code int, says string, args ...string) string) {
	t.Helper()
	dir = inited(t, mode)
	write(t, filepath.Join(dir, agent.ConfigFile), text)
	return dir, func(code int, says string, args ...string) string {
		t.Helper()
		got, out, errOut := inDir(t, dir, args...)
		if got != code || !strings.Contains(out+errOut, says) || strings.Contains(errOut, "s3cret") {
			t.Errorf("%q: code %d, want %d and %q\n%s%s", args, got, code, says, out, errOut)
		}
		return out
	}
}

func nobody(t *testing.T) {
	t.Helper()
	was := person
	t.Cleanup(func() { person = was })
	person = func(*cobra.Command) asker { return nil }
}

// TestAgentConfigSet: a value, a secret, all that is missing; only the key
// asked for changes, and nothing when the agent would not start with it.
func TestAgentConfigSet(t *testing.T) {
	dir, try := configured(t, agent.ModeAsk, agentYAML)
	file := filepath.Join(dir, agent.ConfigFile)
	is := func(was, now string) {
		t.Helper()
		want := strings.Replace(agentYAML, was, now, 1)
		if got := text(t, file); got != want {
			t.Errorf("agent.yaml:\n%s\nwant\n%s", got, want)
		}
		write(t, file, agentYAML)
	}

	try(0, "записано: limits.rows", "config", "set", "limits.rows", "500")
	is("rows: 100", "rows: 500")
	try(0, "записано: allow-from", "config", "set", "allow-from", "[127.0.0.1, 192.0.2.0/24]")
	is("[127.0.0.1]", "[127.0.0.1, 192.0.2.0/24]")
	try(0, "записать limits.rows: 500", "config", "set", "limits.rows", "500", "-n")
	is("", "")

	try(5, "limits.rows: agent.yaml не изменен: строка", "config", "set", "limits.rows", "many")
	try(5, "неизвестный ключ bogus", "config", "set", "bogus", "1")
	try(5, `listen "3230": нужен порт`, "config", "set", "listen", "3230")
	try(5, "неизвестная роль", "config", "set", "bases.shop.role", "pord")
	try(5, "база shop2: нужен ref", "config", "set", "bases.shop2.role", "dev")
	try(5, "bases.shop.admin.password: agent.yaml не изменен: только ссылкой", "config", "set", "bases.shop.admin.password", "s3cret")
	try(5, "спросит и запишет one agent config set cluster.password", "config", "set", "cluster.password", "s3cret")
	try(5, "значение не того вида", "config", "set", "cluster.password", "{s3cret: s3cret}")
	try(2, "нужны ключ и значение", "config", "set", "cluster.password", "my", "s3cret")
	is("", "")

	// A secret: by the key only.
	nobody(t)
	try(2, "limits.rows не секрет, нужно значение", "config", "set", "limits.rows")
	try(2, "name не секрет, нужно значение", "config", "set", "name")
	try(5, "неизвестный ключ bogus", "config", "set", "bogus")
	try(1, "bases.shop.data.password: пароль: stdin пуст", "config", "set", "bases.shop.data.password")
	try(0, "спросить cluster.password", "config", "set", "cluster.password", "-n")
	try(5, "    one agent config set bases.shop.data.password --agent-dir", "config", "set")
	try(0, "записать в secrets.yaml: bases.shop.data.password", "config", "set", "-n")
	is("", "")
	if code, out, errOut := runIn(t, "s3cret-1\r\n", "agent", "config", "set", "bases.shop.data.password", "--agent-dir", dir); code != 0 || strings.Contains(out+errOut, "s3cret") {
		t.Errorf("from stdin: code %d\n%s%s", code, out, errOut)
	}
	is("", "") // the reference is there: agent.yaml is not touched
	answers(t)
	try(0, "заданы", "config", "set")
	answers(t, answer{"bases.shop.admin.password:", "s3cret-2"})
	try(0, "записано: bases.shop.admin.password в secrets.yaml", "config", "set", "bases.shop.admin.password")
	is("password: 'env:NO_SUCH_PW'", "password: 'secret:bases.shop.admin.password'")
	answers(t, answer{"cluster.password:", ""})
	try(2, "пустое значение не записано", "config", "set", "cluster.password")
	is("", "")
	answers(t, answer{"cluster.password:", ctrlC})
	try(130, "", "config", "set", "cluster.password")
	is("", "")
	write(t, file, agentYAML+"cluster: {password: secret:cluster.password}\n")
	answers(t, answer{"cluster.password:", "s3cret-3"})
	try(0, "записано: cluster.password", "config", "set")

	s := agent.OpenSecrets(dir)
	if err := s.Unlock(func(string, bool) (string, error) { return "pw-1", nil }); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"bases.shop.data.password": "s3cret-1", "bases.shop.admin.password": "s3cret-2", "cluster.password": "s3cret-3",
	} {
		if v, err := s.Get(name); err != nil || v != want {
			t.Errorf("%s = %q, %v", name, v, err)
		}
	}
	// Changed by another while the question was on the screen.
	write(t, file, agentYAML)
	other := strings.Replace(agentYAML, "rows: 100", "rows: 7", 1)
	person = func(*cobra.Command) asker {
		return func(string, bool) (string, error) {
			write(t, file, other)
			return "s3cret-4", nil
		}
	}
	try(5, "agent.yaml изменился, повторите", "config", "set", "bases.shop.admin.password")
	if got := text(t, file); got != other {
		t.Errorf("agent.yaml of another is gone:\n%s", got)
	}
	// A mistake that is there already is put right by a command.
	write(t, file, strings.Replace(agentYAML, "role: dev", "role: pord", 1))
	try(5, "неизвестная роль", "config", "set", "limits.rows", "5")
	try(0, "записано", "config", "set", "bases.shop.role", "test")
	if code, _, errOut := inDir(t, filepath.Join(dir, "none"), "config", "set", "limits.rows", "5"); code != 4 || !strings.Contains(errOut, "one agent init") {
		t.Errorf("config set without an agent: code %d\n%s", code, errOut)
	}
}

// TestAgentConfigMistakes: of two mistakes each is put right by a command, and
// no command adds one.
func TestAgentConfigMistakes(t *testing.T) {
	const two = "allow-from: [127.0.0.1]\nbases:\n  a: {ref: a, role: x}\n  b: {ref: b, role: y}\n"
	dir, try := configured(t, agent.ModeOpen, two)
	try(5, "agent.yaml не изменен", "config", "set", "limits.rows", "many")
	try(5, "agent.yaml не изменен", "config", "set", "bases.a.role", "z")
	try(0, "записано: bases.a.role\n==> в agent.yaml осталось исправить: база b: неизвестная роль", "config", "set", "bases.a.role", "dev")
	try(0, "убрано: bases.b", "base", "rm", "b")
	if _, wrong := agent.ReadConfig(dir); len(wrong) > 0 {
		t.Error(wrong)
	}
}

// TestAgentConfigUnset: a key goes with the secret of its own, not with one
// that another key has too.
func TestAgentConfigUnset(t *testing.T) {
	shared := strings.Replace(agentYAML, "'env:NO_SUCH_PW'", "'secret:bases.shop.data.password'", 1)
	dir, try := configured(t, agent.ModeOpen, shared)
	s := agent.OpenSecrets(dir)
	if err := s.Set(t.Context(), map[string]string{"bases.shop.data.password": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	try(4, "нет ключа limits.timeout", "config", "unset", "limits.timeout")
	try(5, "база shop: нужен ref", "config", "unset", "bases.shop.file")
	try(0, "убрать limits.rows", "config", "unset", "limits.rows", "-n")
	if got := text(t, filepath.Join(dir, agent.ConfigFile)); got != shared {
		t.Errorf("agent.yaml:\n%s", got)
	}
	try(0, "убрано: limits.rows", "config", "unset", "limits.rows")
	want := strings.Replace(shared, "{rows: 100}", "{}", 1)
	if got := text(t, filepath.Join(dir, agent.ConfigFile)); got != want {
		t.Errorf("agent.yaml:\n%s", got)
	}
	for i, key := range []string{"bases.shop.data.password", "bases.shop.admin.password"} {
		try(0, "убрано", "config", "unset", key)
		if there, err := s.Has("bases.shop.data.password"); err != nil || there != (i == 0) {
			t.Errorf("after unset %s the secret is there: %v, %v", key, there, err)
		}
	}
}

// TestAgentConfigView: what works, the defaults marked, and a secret only
// with --secrets and the master password.
func TestAgentConfigView(t *testing.T) {
	dir, try := configured(t, agent.ModeAsk, agentYAML+"cluster: {user: a, password: secret:cluster}\n")
	if err := agent.OpenSecrets(dir).Set(t.Context(), map[string]string{"bases.shop.data.password": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	nobody(t)
	out := try(0, "", "config", "view")
	for _, want := range []string{
		"  rows: 100\n", "  timeout: 1m0s # по умолчанию\n", "allow-prod-writes: false # по умолчанию\n",
		"      password: задан\n", "      password: env:NO_SUCH_PW\n", "  password: не задан\n", "listen: 127.0.0.1:0\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("config view has no %q:\n%s", want, out)
		}
	}
	var v struct {
		Bases map[string]struct{ Data map[string]string }
	}
	if err := json.Unmarshal([]byte(try(0, "", "config", "view", "--json")), &v); err != nil || v.Bases["shop"].Data["password"] != "задан" {
		t.Errorf("config view --json: %v, %+v", err, v)
	}
	try(5, "мастер-пароль спросить некого", "config", "view", "--secrets")
	write(t, filepath.Join(dir, agent.ConfigFile), strings.Replace(agentYAML, "secret:bases.shop.data.password", "s3cret", 1))
	for _, args := range [][]string{{"config", "view"}, {"config", "view", "--json"}} {
		if out := try(0, "bases.shop.data.password: только ссылкой", args...); strings.Contains(out, "s3cret") || !strings.Contains(out, "записан открыто") {
			t.Errorf("%q with a password in agent.yaml:\n%s", args, out)
		}
	}
	write(t, filepath.Join(dir, agent.ConfigFile), agentYAML+"cluster: {user: a, password: secret:cluster}\n")
	answers(t, answer{"мастер-пароль:", "x"}, answer{"не подходит", "pw-1"})
	if out := try(0, "", "config", "view", "--secrets"); !strings.Contains(out, "password: s3cret\n") || !strings.Contains(out, "password: не задан\n") {
		t.Errorf("config view --secrets:\n%s", out)
	}
	answers(t, answer{"мастер-пароль:", "x"}, answer{"не подходит", "y"}, answer{"не подходит", "z"})
	try(5, "неверный мастер-пароль", "config", "view", "--secrets")
	write(t, filepath.Join(dir, agent.ConfigFile), strings.Replace(agentYAML, "role: dev", "role: pord", 1))
	if out := try(0, "неизвестная роль", "config", "view"); !strings.Contains(out, "rows: 100") {
		t.Errorf("config view of agentYAML with a mistake:\n%s", out)
	}
}

// TestAgentBase: base add with a person and without one, what it says of the
// sign-in, base list and base rm.
func TestAgentBase(t *testing.T) {
	const start = "allow-from: [127.0.0.1]\nlisten: 127.0.0.1:0\n# all of them\nbases: {} # none\n"
	var tried []string
	refuse := ""
	wasIn, wasBases := signIn, infobases
	t.Cleanup(func() { signIn, infobases = wasIn, wasBases })
	signIn = func(_ *agent.Config, _ context.Context, b *agent.Base, user, password string) error {
		tried = append(tried, fmt.Sprintf("%s%s %s:%s", b.Ref, b.File, user, password))
		if refuse != "" && user == refuse {
			return errors.New(`Srvr="srv";Pwd="` + password + `" не идентифицирован`)
		}
		return nil
	}
	inCluster := map[string]string{"shop": "Shop", "crm": "crm"}
	infobases = func(context.Context, cluster.Options) (map[string]string, error) {
		if inCluster == nil {
			return nil, errors.New("нет связи")
		}
		return inCluster, nil
	}
	dir, try := configured(t, agent.ModeDisk, start)
	file := filepath.Join(dir, agent.ConfigFile)
	triedAre := func(want ...string) {
		t.Helper()
		if !slices.Equal(tried, want) {
			t.Errorf("signed in %q, want %q", tried, want)
		}
		tried = nil
	}
	secret := func(name string) string {
		t.Helper()
		s := agent.OpenSecrets(dir)
		if err := s.Unlock(nil); err != nil {
			t.Fatal(err)
		}
		v, _ := s.Get(name)
		return v
	}

	answers(t, answer{"базы кластера: 1 Shop, 2 crm\nкакая из них, номер или имя [Shop]", ""}, answer{"роль, prod | test | dev | data | scratch [prod]", "x"},
		answer{"неизвестная роль \"x\" (prod, test, dev, data, scratch)\nроль", ""}, answer{"чтения данных (-: в базе нет пользователей) [ro]", ""}, answer{"пароль ro", "s3cret-1"}, answer{"Конфигуратора (-: не нужен) [admin]", "root"}, answer{"пароль root", "s3cret-2"})
	try(0, "==> ro входит\n==> root входит\n==> записано: база shop-prod\n==> дальше: one agent user add ИМЯ", "base", "add", "shop-prod")
	triedAre("Shop ro:s3cret-1", "Shop root:s3cret-2")
	if secret("bases.shop-prod.data.password") != "s3cret-1" || secret("bases.shop-prod.admin.password") != "s3cret-2" {
		t.Error("the passwords are not in secrets.yaml")
	}
	want := strings.Replace(start, "bases: {} # none\n", `bases: # none
  shop-prod:
    ref: Shop
    role: prod
    data:
      user: ro
      password: secret:bases.shop-prod.data.password
    admin:
      user: root
      password: secret:bases.shop-prod.admin.password
`, 1)
	if got := text(t, file); got != want {
		t.Errorf("agent.yaml:\n%s\nwant\n%s", got, want)
	}

	try(5, "база shop-prod уже есть", "base", "add", "shop-prod")
	try(2, "только латинские строчные", "base", "add", "Магазин")
	try(2, "неизвестная роль", "base", "add", "x", "--role", "pord")
	try(2, "вместе нельзя", "base", "add", "x", "--ref", "x", "--file", "y")

	// No list of the cluster, a base with no name given, a password that is
	// not the one.
	inCluster, refuse = nil, "admin"
	answers(t, answer{"имя в кластере [crm-test]", "crm"}, answer{"чтения данных", ""}, answer{"пароль ro", ""}, answer{"Конфигуратора", ""}, answer{"пароль admin", "s3cret-3"}, answer{"пароль admin еще раз", ""})
	try(1, "Pwd=\"***\" не идентифицирован\n    one agent config set bases.crm-test.admin.password", "base", "add", "crm-test", "--role", "test")
	triedAre("crm ro:", "crm admin:s3cret-3")
	refuse = ""
	answers(t, answer{"имя базы у агента [copy]", "crm-test"}, answer{"база crm-test уже есть", ""}, answer{"роль", "data"}, answer{"пароль", ""})
	try(0, "ro входит", "base", "add", "--file", filepath.Join(dir, "copy"), "--data-user", "ro", "--admin-user", "")
	triedAre(filepath.Join(dir, "copy") + " ro:")

	answers(t, answer{"роль", ""}, answer{"чтения данных", "-"}, answer{"Конфигуратора", "-"})
	try(0, "без пользователя входит", "base", "add", "open", "--file", dir)
	triedAre(dir + " :")
	try(0, "", "base", "rm", "open")

	nobody(t)
	try(2, "нужно имя базы", "base", "add")
	try(0, "роль prod, данные читает ro, Конфигуратор запускает admin", "base", "add", "erp", "-n")
	try(0, "    one agent config set bases.erp.admin.password --agent-dir", "base", "add", "erp")
	triedAre()
	try(0, "==> без пользователя входит", "base", "add", "plain", "--file", dir, "--data-user=", "--admin-user=")
	triedAre(dir + " :")

	list := try(0, "", "base", "list")
	for _, line := range []string{
		"shop-prod  prod  Shop@localhost  ro, пароль задан  root, пароль задан", "erp prod erp@localhost ro, пароль не задан admin, пароль не задан",
		"crm-test test crm@localhost ro, без пароля admin, пароль задан", "copy data " + filepath.Join(dir, "copy") + " ro, без пароля нет",
	} {
		if !strings.Contains(strings.Join(strings.Fields(list), " "), strings.Join(strings.Fields(line), " ")) {
			t.Errorf("base list has no %q:\n%s", line, list)
		}
	}
	var rows []agentBaseRow
	if err := json.Unmarshal([]byte(try(0, "", "base", "list", "--json")), &rows); err != nil || len(rows) != 5 {
		t.Errorf("base list --json: %v, %+v", err, rows)
	}

	try(4, "нет базы none", "base", "rm", "none")
	try(0, "убрать bases.shop-prod", "base", "rm", "shop-prod", "-n")
	for _, name := range []string{"shop-prod", "crm-test", "copy", "erp", "plain"} {
		try(0, "убрано: bases."+name, "base", "rm", name)
	}
	if got := text(t, file); got != start {
		t.Errorf("agent.yaml after base rm:\n%s", got)
	}
	if secret("bases.shop-prod.data.password")+secret("bases.crm-test.admin.password") != "" {
		t.Error("the passwords stayed")
	}
}

// TestClusterBases: the password of the cluster is read when the master one is
// on the disk; else the cluster is asked without a word to the person.
func TestClusterBases(t *testing.T) {
	was := infobases
	t.Cleanup(func() { infobases = was })
	infobases = func(_ context.Context, o cluster.Options) (map[string]string, error) {
		if pw, err := o.Password(); err != nil || pw != "s3cret" {
			return nil, fmt.Errorf("%q, %w", pw, err)
		}
		return map[string]string{"shop": "Shop"}, nil
	}
	for mode, want := range map[agent.Mode][]string{agent.ModeOpen: {"Shop"}, agent.ModeDisk: {"Shop"}, agent.ModeAsk: nil} {
		dir, _ := configured(t, mode, local+"cluster: {user: a, password: secret:cluster}\n")
		if err := agent.OpenSecrets(dir).Set(t.Context(), map[string]string{"cluster": "s3cret"}); err != nil {
			t.Fatal(err)
		}
		cfg, err := agent.LoadConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := clusterBases(t.Context(), cfg); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", mode, got, want)
		}
	}
}

// TestAgentKeysCompleted: Tab after config set and base rm.
func TestAgentKeysCompleted(t *testing.T) {
	dir, _ := configured(t, agent.ModeOpen, strings.Replace(agentYAML, "  shop:", "  shop.v2:", 1)+"notify: {ci: {type: http, url: 'https://a.example.com', body: '{{.Op}}'}}\n")
	for line, want := range map[string][]string{
		"config set bases.":        {"admin.password", "admin.user", "data.password", "data.user", "file", "ref", "role", "server"},
		"config unset cluster.p":   {"cluster.password"},
		"config set limits.rows ":  nil,
		"config set notify.ci.url": {"notify.ci.url"},
		"base rm ":                 {"shop.v2"},
	} {
		args := strings.Split(line, " ")
		typed := args[len(args)-1]
		args = append(args[:len(args)-1], "--agent-dir", dir, typed)
		_, out, _ := run(t, append([]string{"__complete", "agent"}, args...)...)
		got := strings.Split(strings.TrimSpace(out), "\n")
		got = got[:len(got)-1] // the directive
		for i := range got {
			got[i] = strings.TrimPrefix(got[i], "bases.shop.v2.")
		}
		if !slices.Equal(got, want) && len(got)+len(want) > 0 {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
	cfg, wrong := agent.ReadConfig(dir)
	if len(wrong) > 0 {
		t.Fatal(wrong)
	}
	seen := map[string]bool{}
	for _, key := range cfg.Keys() {
		seen[key] = true
	}
	for _, r := range cfg.Refs() {
		delete(seen, r.Key)
	}
	if len(seen) != len(cfg.Keys())-len(cfg.Refs()) {
		t.Errorf("Refs has a key Keys does not: %v, %v", cfg.Refs(), slices.Sorted(maps.Keys(seen)))
	}
}

// TestUserAddTells: how to connect to the agent, by the address init was
// told; none is made up.
func TestUserAddTells(t *testing.T) {
	was := agentLimit
	t.Cleanup(func() { agentLimit = was })
	agentLimit = 100 * time.Millisecond // nobody answers at the addresses
	for _, tc := range []struct {
		hosts  []string
		listen string
		want   string
	}{
		{[]string{"1c.example.com"}, ":3246", "one agent trust srv.1 https://1c.example.com:3246 --fingerprint "},
		{nil, ":3246", "one agent trust с адресом этого сервера"},
		{nil, "192.0.2.10:3246", "one agent trust srv.1 https://192.0.2.10:3246 --fingerprint "},
		{[]string{"1c.example.com"}, "127.0.0.1:3246", ""},
	} {
		dir, _ := configured(t, agent.ModeOpen, "name: SRV.1\nlisten: '"+tc.listen+"'\nallow-from: [127.0.0.1]\n")
		if _, err := agent.OpenSecrets(dir).Renew(t.Context(), "", false, tc.hosts); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := inDir(t, dir, "user", "add", "alice", "--scope", "read", "--bases", "*")
		if code != 0 || !strings.HasPrefix(out, "one_k1_") || strings.Count(out, "\n") != 1 ||
			!strings.Contains(errOut, tc.want) || (tc.want == "") == strings.Contains(errOut, "agent trust") {
			t.Errorf("%+v: code %d\n%s%s", tc, code, out, errOut)
		}
	}
}
