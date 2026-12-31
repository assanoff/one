// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/cluster"
)

// newServer is a server with the bases shop and crm, whose user admin has the
// password pw-1 and ro has none.
func newServer(t *testing.T) {
	t.Helper()
	wasIn, wasBases, wasLimit := signIn, infobases, agentLimit
	t.Cleanup(func() { signIn, infobases, agentLimit = wasIn, wasBases, wasLimit })
	agentLimit = 100 * time.Millisecond // no agent answers
	infobases = func(context.Context, cluster.Options) (map[string]string, error) {
		return map[string]string{"shop": "shop", "crm": "crm"}, nil
	}
	signIn = func(_ *agent.Config, _ context.Context, _ *agent.Base, user, password string) error {
		if password != map[string]string{"admin": "pw-1"}[user] {
			return errors.New("не идентифицирован")
		}
		return nil
	}
}

// The questions of init, in their order.
var (
	setPassword = []answer{{"мастер-пароль (Enter", "m"}, {"еще раз", "m"}, {"при каждом запуске", "y"}, {"кому можно", ""}}
	addBase     = answer{"добавить базу сейчас? [Y/n]", ""}
	oneMore     = answer{"добавить еще одну? [y/N]", ""}
	noKey       = answer{"кому выдать ключ, имя (Enter: никому)", ""}
	noStart     = answer{"запустить агента сейчас? [Y/n]", "n"}
	shopBase    = []answer{
		{"базы кластера: 1 crm, 2 shop\n", "2"},
		{"имя базы у агента [shop]", "shop-prod"},
		{"роль, ", ""},
		{"чтения данных", ""},
		{"пароль ro", ""},
		{"Конфигуратора", ""},
		{"пароль admin (", "pw-1"},
	}
)

// TestSetUp: init leads to an agent with a base and a key that runs, and asks
// for the master password once.
func TestSetUp(t *testing.T) {
	emptyHome(t)
	newServer(t)
	l, err := net.Listen("tcp", "127.0.0.1:0") // the port is taken: the agent starts and ends at once
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() //nolint:errcheck // of the test
	dir := filepath.Join(t.TempDir(), "ad")
	answers(t, slices.Concat(setPassword, []answer{addBase}, shopBase,
		[]answer{{oneMore.question, "y"}}, []answer{
			{"базы кластера", "crm"},
			{"имя базы у агента [crm]", "shop-prod"},
			{"база shop-prod уже есть", ""},
			{"роль", "test"},
			{"чтения данных", "-"},
			{"Конфигуратора", "-"},
			oneMore,
			{noKey.question, "Алиса"},
			{"только латинские строчные", "alice"},
			{"что можно: 1 read (читать), 2 read,act (читать и менять, кроме рабочих баз)\nномер в списке или имя [read]", "act"},
			{"act: такого нет", "2"},
			{noStart.question, ""},
		})...)
	code, out, stderr := inDir(t, dir, "init", "--host", "1c.example.com", "--listen", l.Addr().String())
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != ExitError || len(lines) != 2 || strings.Count(lines[0], ":") != 31 || !strings.HasPrefix(lines[1], "one_k1_") {
		t.Errorf("exit %d, stdout:\n%s\n%s", code, out, stderr)
	}
	for _, want := range []string{
		"==> ro входит\n==> admin входит\n==> записано: база shop-prod\n==> без пользователя входит\n==> записано: база crm\n==> ключ alice",
		l.Addr().String(), // the error of serve, past the master password
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("no %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "дальше:") {
		t.Errorf("a next step is named:\n%s", stderr)
	}
	users, err := agent.OpenUsers(filepath.Join(dir, agent.UsersFile)).List()
	if err != nil || len(users) != 1 || strings.Join(users[0].Scopes, " ") != "read act" || strings.Join(users[0].Bases, " ") != "*" {
		t.Errorf("users: %+v, %v", users, err)
	}
	cfg, wrong := agent.ReadConfig(dir)
	if len(wrong) > 0 || strings.Join(cfg.Names(), " ") != "shop-prod crm" && strings.Join(cfg.Names(), " ") != "crm shop-prod" || cfg.AllowProdWrites {
		t.Errorf("%q, %v", cfg.Names(), wrong)
	}
}

// TestSetUpStopped: Ctrl+C at any question once the settings are written, or
// no for an answer, leaves them and names the command that comes next.
func TestSetUpStopped(t *testing.T) {
	newServer(t)
	stop := func(q answer) answer { return answer{q.question, ctrlC} }
	const nextBase, nextUser, nextServe = "one agent base add", "one agent key add ИМЯ --scope read,act --bases '*'", "one agent serve"
	key := []answer{{noKey.question, "alice"}, {"что можно", ""}}
	for _, tc := range []struct {
		name string
		asks []answer
		code int
		next string
	}{
		{"the first question", []answer{stop(addBase)}, ExitInterrupt, nextBase},
		{"which base", []answer{addBase, stop(shopBase[0])}, ExitInterrupt, nextBase},
		{"the password of a base", slices.Concat([]answer{addBase}, shopBase[:6], []answer{stop(shopBase[6])}), ExitInterrupt, nextBase},
		{"one more", slices.Concat([]answer{addBase}, shopBase, []answer{stop(oneMore)}), ExitInterrupt, nextUser},
		{"whose key", slices.Concat([]answer{addBase}, shopBase, []answer{oneMore, stop(noKey)}), ExitInterrupt, nextUser},
		{"what may be done", slices.Concat([]answer{addBase}, shopBase, []answer{oneMore, key[0], stop(key[1])}), ExitInterrupt, nextUser},
		{"the start", slices.Concat([]answer{addBase}, shopBase, []answer{oneMore}, key, []answer{stop(noStart)}), ExitInterrupt, nextServe},
		{"no to all", []answer{{addBase.question, "n"}, noKey, noStart}, ExitOK, nextBase},
		{"no start", slices.Concat([]answer{addBase}, shopBase, []answer{oneMore}, key, []answer{noStart}), ExitOK, nextServe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emptyHome(t)
			dir := filepath.Join(t.TempDir(), "ad")
			answers(t, slices.Concat(setPassword, tc.asks)...)
			code, _, stderr := inDir(t, dir, "init", "--listen", "127.0.0.1:1")
			if code != tc.code || strings.Count(stderr, "дальше:") != 1 || !strings.Contains(stderr, "==> дальше: "+tc.next+" --agent-dir") {
				t.Errorf("exit %d, want %d and %q\n%s", code, tc.code, tc.next, stderr)
			}
			if _, wrong := agent.ReadConfig(dir); len(wrong) > 0 {
				t.Error(wrong)
			}
		})
	}
}

// TestSetUpWrongPassword: a user the base does not let in is asked for the
// password again, and init goes on whatever the answer.
func TestSetUpWrongPassword(t *testing.T) {
	newServer(t)
	const again = "пароль admin еще раз (Enter: оставить как есть): "
	for _, tc := range []struct {
		name          string
		first         string // the password at first, "" for none
		asks          []answer
		says, notSays string
		want          string // in secrets.yaml
	}{
		{"right at last", "x", []answer{{again, "y"}, {again, "pw-1"}}, "==> admin входит", "", "pw-1"},
		{"none at first", "", []answer{{again, "pw-1"}}, "==> admin входит", "", "pw-1"},
		{"left so", "x", []answer{{again, ""}}, "one agent config set bases.shop-prod.admin.password", "admin входит", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emptyHome(t)
			dir := filepath.Join(t.TempDir(), "ad")
			base := slices.Clone(shopBase)
			base[6].text = tc.first
			answers(t, slices.Concat([]answer{{"мастер-пароль", ""}, {"кому можно", ""}, addBase}, base, tc.asks, []answer{oneMore, noKey, noStart})...)
			code, _, stderr := inDir(t, dir, "init", "--listen", "127.0.0.1:1")
			if code != ExitOK || !strings.Contains(stderr, tc.says) || tc.notSays != "" && strings.Contains(stderr, tc.notSays) ||
				!strings.Contains(stderr, "==> admin не входит: не идентифицирован") || strings.Contains(stderr, "pw-1") {
				t.Errorf("exit %d\n%s", code, stderr)
			}
			cfg, err := agent.LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := cfg.Secret(cfg.Bases["shop-prod"].Admin.Password); err != nil || got != tc.want {
				t.Errorf("the password is %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// TestSetUpJSON: with --json init asks and prints what it did before.
func TestSetUpJSON(t *testing.T) {
	emptyHome(t)
	answers(t, setPassword...)
	code, out, stderr := inDir(t, filepath.Join(t.TempDir(), "ad"), "init", "--json")
	if code != ExitOK || !strings.HasPrefix(out, "{") || !strings.Contains(stderr, "==> дальше: one agent base add") {
		t.Errorf("exit %d\n%s%s", code, out, stderr)
	}
}

// TestUserAddAsks: user add with no name asks for it and for what the flags do
// not say; with nobody there it is a wrong call.
func TestUserAddAsks(t *testing.T) {
	dir, try := configured(t, agent.ModeOpen, local+"listen: 127.0.0.1:1\n")
	name, may, bases := "кому выдать ключ, имя: ", "что можно: 1 read", "базы, имена и шаблоны через запятую [*]"
	answers(t, answer{name, ""}, answer{"только латинские строчные", "alice"}, answer{may, "2"}, answer{bases, "shop-test, crm-*"})
	try(0, "ключ alice показан один раз", "key", "add")
	answers(t, answer{name, "alice"}, answer{"ключ для alice уже есть\n" + name, "bot"}, answer{may, ""}, answer{bases, ""})
	try(0, "ключ bot", "key", "add")
	answers(t, answer{name, "ci"})
	try(0, "ключ ci", "key", "add", "--scope", "read,act", "--bases", "*-test")
	answers(t, answer{name, ctrlC})
	try(130, "", "key", "add")
	answers(t)
	try(2, "укажите, на какие базы ключ", "key", "add", "carol") // a name is all that is asked for
	try(2, `"code":"USAGE"`, "key", "add", "--json")
	try(2, "только латинские строчные", "key", "add", "", "--bases", "*") // an empty variable of a script
	nobody(t)
	try(2, "нужно указать <имя>\nвызов: one agent key add <имя> [--bases <базы>]\n", "key", "add")
	users, err := agent.OpenUsers(filepath.Join(dir, agent.UsersFile)).List()
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, u := range users {
		got += u.Name + " " + strings.Join(u.Scopes, ",") + " " + strings.Join(u.Bases, ",") + "\n"
	}
	if want := "alice read,act shop-test,crm-*\nbot read *\nci read,act *-test\n"; got != want {
		t.Errorf("users:\n%s\nwant\n%s", got, want)
	}

	answers(t, answer{"имя: 1 alice, 2 bot, 3 ci\n", "2"})
	try(0, "ключ bot отозван", "key", "revoke")
	answers(t, answer{"имя: 1 alice, 2 bot, 3 ci\n", "bot"}) // and a new key after that
	try(0, "ключ bot", "key", "rotate")
}
