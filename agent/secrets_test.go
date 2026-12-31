// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

const (
	master = "мастер пароль 1"
	value  = "s3cret Пароль"
)

func init() { kdfRounds = 1000 }

// newSecrets are the secrets of a new agent, one of them written.
func newSecrets(t *testing.T, password string, keep bool) *Secrets {
	t.Helper()
	s := OpenSecrets(t.TempDir())
	if _, err := s.Renew(t.Context(), password, keep, nil); err != nil {
		t.Fatal(err)
	}
	if err := OpenSecrets(s.dir).Set(t.Context(), map[string]string{"shop.admin": value}); err != nil { // without the password
		t.Fatal(err)
	}
	return s
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

// types answers the question for the master password as a person would.
func types(passwords ...string) (ask func(string, bool) (string, error), left func() int) {
	return func(string, bool) (string, error) {
		p := passwords[0]
		passwords = passwords[1:]
		return p, nil
	}, func() int { return len(passwords) }
}

// TestSecretModes: the three modes, from each to each: what is on the disk,
// what opens the secrets, and that they come through.
func TestSecretModes(t *testing.T) {
	type mode struct {
		password string
		keep     bool
	}
	modes := map[Mode]mode{ModeOpen: {}, ModeDisk: {master, true}, ModeAsk: {master, false}}
	check := func(t *testing.T, dir string, want Mode) {
		t.Helper()
		s := OpenSecrets(dir)
		if got, err := s.Mode(); err != nil || got != want {
			t.Fatalf("Mode = %s, %v; want %s", got, err, want)
		}
		if there := strings.Contains(read(t, s.path(SecretsFile)), value); there != (want == ModeOpen) {
			t.Errorf("%s: the value in the open: %v", want, there)
		}
		if there := strings.Contains(read(t, s.path(EnvFile)), master); there != (want == ModeDisk) {
			t.Errorf("%s: the password on the disk: %v", want, there)
		}
		var ask func(string, bool) (string, error)
		if want == ModeAsk {
			if _, err := s.Get("shop.admin"); !errors.Is(err, ErrLocked) || !errors.Is(err, config.ErrRefused) {
				t.Errorf("a locked secret = %v", err)
			}
			if err := s.Unlock(nil); !errors.Is(err, ErrLocked) {
				t.Errorf("Unlock with nobody there = %v", err)
			}
			ask, _ = types(master)
		}
		if err := s.Unlock(ask); err != nil {
			t.Fatal(err)
		}
		if v, err := s.Get("shop.admin"); err != nil || v != value {
			t.Errorf("%s: %q, %v", want, v, err)
		}
		if _, err := (&Config{Dir: dir, Secrets: s}).Certificate(); err != nil {
			t.Errorf("%s: the certificate: %v", want, err)
		}
		if there := read(t, s.path(KeyFile)) != ""; there && want != ModeOpen {
			t.Errorf("%s: the key of the certificate is in the open", want)
		}
	}
	for from, a := range modes {
		for to, b := range modes {
			t.Run(string(from+" to "+to), func(t *testing.T) {
				dir := newSecrets(t, a.password, a.keep).dir
				check(t, dir, from)
				s := OpenSecrets(dir)
				if from != ModeOpen {
					if err := s.SetPassword(t.Context(), b.password, b.keep); !errors.Is(err, ErrLocked) {
						t.Errorf("the password changed without the old one: %v", err)
					}
				}
				ask, _ := types(a.password)
				if err := s.Unlock(ask); err != nil {
					t.Fatal(err)
				}
				if err := s.SetPassword(t.Context(), b.password, b.keep); err != nil {
					t.Fatal(err)
				}
				check(t, dir, to)
			})
		}
	}
}

// TestChangePassword: an agent that runs reads on after a change of the
// password; the old one opens nothing.
func TestChangePassword(t *testing.T) {
	running := newSecrets(t, master, true)
	s := OpenSecrets(running.dir)
	if err := s.Unlock(nil); err != nil {
		t.Fatal(err)
	}
	const other = `"новый" пароль `
	if err := s.SetPassword(t.Context(), other, true); err != nil {
		t.Fatal(err)
	}
	if v, err := running.Get("shop.admin"); err != nil || v != value {
		t.Errorf("the running agent: %q, %v", v, err)
	}
	if err := OpenSecrets(s.dir).Unlock(nil); err != nil {
		t.Errorf("a password with quotes and a space from .env: %v", err)
	}
	ask, _ := types(master, master, master)
	if err := s.keepPassword("", false); err != nil {
		t.Fatal(err)
	}
	if err := OpenSecrets(s.dir).Unlock(ask); !errors.Is(err, errPassword) {
		t.Errorf("the old password: %v", err)
	}
}

// TestUnlock: where the password is taken from, in what order, how many
// tries a person has, and that the variable is cleared whatever comes of it.
func TestUnlock(t *testing.T) {
	disk, asked, open := newSecrets(t, master, true).dir, newSecrets(t, master, false).dir, newSecrets(t, "", false).dir
	old := newSecrets(t, master, false).dir // passwd stopped before it wrote .env
	if err := os.WriteFile(filepath.Join(old, EnvFile), []byte(PasswordEnv+"=before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir, env string
		typed          []string
		left           int
		want           string // "" for open
		refused        bool
	}{
		{"variable", asked, master, []string{"x"}, 1, "", false},
		{"wrong variable", disk, "x", []string{master}, 1, "неверный мастер-пароль в переменной ONE_AGENT_PASSWORD", false},
		{"disk", disk, "", []string{"x"}, 1, "", false},
		{"a person", asked, "", []string{master}, 0, "", false},
		{"third try", asked, "", []string{"x", "", master}, 0, "", false},
		{"three wrong", asked, "", []string{"x", "y", "z", master}, 1, "one agent passwd --reset", true},
		{"disk is old, a person", old, "", []string{"x", master}, 0, "", false},
		{"disk is old, nobody", old, "", nil, 0, "неверный мастер-пароль в " + filepath.Join(old, EnvFile), false},
		{"nobody", asked, "", nil, 0, "спросить некого", true},
		{"not encrypted", open, "x", []string{"x"}, 1, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(PasswordEnv, tc.env)
			ask, left := types(tc.typed...)
			if tc.typed == nil {
				ask = nil
			}
			s := OpenSecrets(tc.dir)
			err := s.Unlock(ask)
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) ||
				errors.Is(err, config.ErrRefused) != tc.refused || left() != tc.left {
				t.Errorf("Unlock = %v, %d answers left", err, left())
			}
			if err != nil && strings.Contains(err.Error(), master) {
				t.Errorf("the error tells the password: %v", err)
			}
			if _, ok := os.LookupEnv(PasswordEnv); ok {
				t.Error("the variable stayed")
			}
			if v, err := s.Get("shop.admin"); tc.want == "" && (err != nil || v != value) {
				t.Errorf("Get = %q, %v", v, err)
			}
		})
	}
	gone := errors.New("gone")
	if err := OpenSecrets(asked).Unlock(func(string, bool) (string, error) { return "", gone }); !errors.Is(err, gone) {
		t.Errorf("a question left without an answer = %v", err)
	}
}

// TestSpoiledSecrets: what someone changed in secrets.yaml by hand does not
// pass for a secret, and no error repeats a value.
func TestSpoiledSecrets(t *testing.T) {
	s := newSecrets(t, master, false)
	if err := s.Set(t.Context(), map[string]string{"shop.data": "other"}); err != nil {
		t.Fatal(err)
	}
	path := s.path(SecretsFile)
	good := read(t, path)
	f, err := s.load()
	if err != nil {
		t.Fatal(err)
	}
	admin, data := f.Secrets["shop.admin"], f.Secrets["shop.data"]
	stranger, err := kem().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public := func(k b64) string { b, _ := k.MarshalText(); return string(b) }
	for _, tc := range []struct{ name, text, unlock, get string }{
		{"swapped", strings.NewReplacer(admin, data, data, admin).Replace(good), "", "shop.admin не расшифрован"},
		{"one letter", strings.Replace(good, admin, flip(admin), 1), "", "shop.admin не расшифрован"},
		{"not base64", strings.Replace(good, admin, "не-base64", 1), "", "shop.admin не расшифрован"},
		{"in the open", strings.Replace(good, admin, value, 1), "", "shop.admin не расшифрован"},
		{"gone", strings.Replace(good, "shop.admin: "+admin, "", 1), "", "секрет shop.admin не задан: one agent config set"},
		{
			"another's public key", strings.Replace(good, public(f.Key.Public), public(stranger.PublicKey().Bytes()), 1),
			"подменен открытый ключ", "",
		},
		{"another kdf", strings.Replace(good, "kdf: pbkdf2-sha256", "kdf: none", 1), "непонятный key", ""},
		{"no rounds", strings.Replace(good, "rounds: 1000", "rounds: 0", 1), "непонятный key", ""},
		{"a stray key", good + "bogus: " + value + "\n", "неизвестный ключ bogus", ""},
		{"a list", "secrets: [" + value + "]\n", "значение не того вида", ""},
		{"not YAML", "secrets: {" + value + "\n", "испорчен", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.text == good {
				t.Fatal("nothing is changed")
			}
			if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			s := OpenSecrets(s.dir)
			ask, _ := types(master)
			err := s.Unlock(ask)
			if tc.unlock == "" && err == nil {
				_, err = s.Get("shop.admin")
			}
			if want := tc.unlock + tc.get; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%v, want %q", err, want)
			}
			if err != nil && (strings.Contains(err.Error(), value) || strings.Contains(err.Error(), admin)) {
				t.Errorf("the error repeats a value: %v", err)
			}
		})
	}
}

// flip changes the last letter of base64 that counts.
func flip(s string) string {
	i := len(strings.TrimRight(s, "=")) - 2
	c := byte('A')
	if s[i] == c {
		c = 'B'
	}
	return s[:i] + string(c) + s[i+1:]
}

// TestOldAgentKey: an agent made before secrets.yaml, or without encryption,
// has the key of its certificate in a file; the encryption takes the file
// away, that of a certificate made anew too.
func TestOldAgentKey(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{Dir: dir, Secrets: OpenSecrets(dir)}
	cert, key, err := MakeCert(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.Path("tls"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{CertFile: cert, KeyFile: key} {
		if err := os.WriteFile(cfg.Path(name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if mode, err := cfg.Secrets.Mode(); err != nil || mode != ModeOpen {
		t.Errorf("Mode = %s, %v", mode, err)
	}
	if err := cfg.Secrets.Set(t.Context(), map[string]string{"shop.admin": value}); err != nil {
		t.Fatal(err)
	}
	works := func(when string) {
		t.Helper()
		if _, err := cfg.Certificate(); err != nil {
			t.Errorf("%s: %v", when, err)
		}
	}
	works("before")
	if err := cfg.Secrets.SetPassword(t.Context(), "", false); err != nil || read(t, cfg.Path(KeyFile)) == "" {
		t.Errorf("still not encrypted: %v", err)
	}
	works("still not encrypted")
	if err := cfg.Secrets.SetPassword(t.Context(), master, false); err != nil {
		t.Fatal(err)
	}
	works("encrypted")
	if read(t, cfg.Path(KeyFile)) != "" || strings.Contains(read(t, cfg.Path(SecretsFile)), "PRIVATE KEY") {
		t.Error("the key stayed in the open")
	}
	if block, _ := pem.Decode([]byte(read(t, cfg.Path(CertFile)))); block == nil {
		t.Error("the certificate is gone")
	}
	another := OpenSecrets(t.TempDir())
	if _, err := another.Renew(t.Context(), "", false, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{CertFile, KeyFile} {
		if err := os.WriteFile(cfg.Path(name), []byte(read(t, another.path(name))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	works("another certificate")
	if err := cfg.Secrets.SetPassword(t.Context(), master, false); err != nil || read(t, cfg.Path(KeyFile)) != "" {
		t.Errorf("the key of another certificate stayed in the open: %v", err)
	}
	works("another certificate, encrypted")
	if err := cfg.Secrets.SetPassword(t.Context(), "", false); err != nil {
		t.Fatal(err)
	}
	works("not encrypted again")
}

// TestChildEnv: what the agent starts does not get the variables that
// agent.yaml names, nor the master password; the agent has them still.
func TestChildEnv(t *testing.T) {
	const child = "ONE_TEST_CHILD"
	if os.Getenv(child) != "" { // the program started below
		for _, v := range os.Environ() {
			_, _ = io.WriteString(os.Stdout, v+"\n")
		}
		return
	}
	t.Setenv(child, "1")
	t.Setenv("SHOP_PW", value)
	t.Setenv("HOOK_URL", "https://ci.example.com/"+value)
	t.Setenv(PasswordEnv, master)
	cfg, wrong := notifyConfig(t, "cluster: {password: env:SHOP_PW}\n"+
		"notify: {ci: {type: http, url: env:HOOK_URL}, old: {type: http, url: env:NO_SUCH_URL}}\n")
	if len(wrong) > 0 {
		t.Fatal(errors.Join(wrong...))
	}
	if err := cfg.Secrets.Unlock(nil); err != nil {
		t.Fatal(err)
	}
	cfg.takeEnv()
	if v, err := cfg.Secret("env:SHOP_PW"); err != nil || v != value {
		t.Errorf("SHOP_PW for the agent = %q, %v", v, err)
	}
	if _, err := cfg.Secret("env:NO_SUCH_URL"); err == nil || !strings.Contains(err.Error(), "нет переменной окружения NO_SUCH_URL") {
		t.Errorf("NO_SUCH_URL = %v", err)
	}
	out, err := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestChildEnv$").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), child+"=1") {
		t.Fatalf("the child printed no environment:\n%s", out)
	}
	for _, secret := range []string{"SHOP_PW", "HOOK_URL", PasswordEnv, value, master} {
		if strings.Contains(string(out), secret) {
			t.Errorf("the child has %s", secret)
		}
	}
}

// TestNoSecretTold: neither the master password nor a secret gets into the
// log with --debug, the audit, state.json, the answers of the API and the
// pages, whatever fails.
func TestNoSecretTold(t *testing.T) {
	hook := httptest.NewServer(http.NotFoundHandler())
	defer hook.Close()
	dir := t.TempDir()
	const text = `listen: 127.0.0.1:0
allow-from: [192.0.2.0/24, 127.0.0.1]
cluster: {agent: "127.0.0.1:1", user: admin, password: secret:cluster}
limits: {notify-tries: 1}
bases:
  shop-prod: {ref: shop, data: {user: ro, password: secret:shop.data}}
  shop-one:
    file: C:\nowhere\shop-one
    role: dev
    data: {user: ro, password: secret:shop.data}
    admin: {user: admin, password: secret:shop.admin}
  broken: {file: C:\nowhere\broken, role: dev, data: {user: ro, password: secret:none}}
notify: {ci: {type: http, url: secret:hook, secret: secret:sign}}
`
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Secrets.Renew(t.Context(), master, true, nil); err != nil {
		t.Fatal(err)
	}
	pw, err := cfg.Secrets.Get(TLSSecret)
	if err != nil {
		t.Fatal(err)
	}
	hidden := map[string]string{"cluster": "s3cret-cluster", "shop.data": "s3cret-data", "shop.admin": "s3cret-admin", "hook": hook.URL + "/s3cret-hook", "sign": "s3cret-sign"}
	if err := cfg.Secrets.Set(t.Context(), hidden); err != nil {
		t.Fatal(err)
	}
	ta, log := loggedAgent(t, cfg)
	s := ta.s
	var told strings.Builder
	ask := func(method, target, body string) {
		t.Helper()
		_, _, w := ta.do(t, "admin", method, target, body)
		told.WriteString(target + "\n" + w.Body.String() + "\n")
	}
	for _, target := range []string{
		"/v1/info", "/v1/bases", "/v1/bases/shop-one", "/v1/data/shop-one/info", "/v1/data/broken/info",
		"/v1/cluster/sessions", "/v1/cluster/lock?base=shop-prod", "/", "/ui/bases/shop-one", "/ui/ops",
	} {
		ask("GET", target, "")
	}
	ask("POST", "/v1/data/shop-one/query", `{"query": "ВЫБРАТЬ 1"}`)
	ta.upload(t, "shop-one-push-1.cf", "v2")
	op, err := ta.runFake(t, &fake1C{main: "v1", db: "v1", fail: "/LoadCfg", says: "ошибка"}, "push", args{"file": "shop-one-push-1.cf"})
	if err == nil {
		t.Error("the push did not fail")
	} else {
		told.WriteString(err.Error() + "\n")
	}
	opText, _, _ := op.log.from(0)
	told.WriteString(string(opText))
	if _, err := cfg.TestNotify(t.Context(), "ci", "test"); err == nil {
		t.Error("the notice did not fail")
	} else {
		told.WriteString(err.Error())
	}
	s.saveState()
	ask("GET", "/v1/ops", "")
	ask("GET", "/v1/audit", "")
	for _, name := range []string{AuditFile, StateFile} {
		told.WriteString(read(t, cfg.Path(name)))
	}
	told.WriteString(log.String())
	all := told.String()
	for _, want := range []string{"секрет none не задан", "shop-one", "Загрузка .cf в shop-one", "/v1/audit"} { // it is all there
		if !strings.Contains(all, want) {
			t.Errorf("no %q in what was told", want)
		}
	}
	for _, line := range strings.Split(all, "\n") {
		if strings.Contains(line, "s3cret") || strings.Contains(line, master) ||
			slices.Contains(strings.Split(pw, "\n"), line) && line != "" {
			t.Errorf("a secret is told: %s", line)
		}
	}
}

// TestNewPasswordAtOnce: a password written anew is the one of the next
// connection, to a base and to the cluster; no restart.
func TestNewPasswordAtOnce(t *testing.T) {
	ta := newTestAgent(t)
	cfg := ta.s.cfg
	b := cfg.Bases["shop-prod"]
	b.Data.Password, cfg.Cluster.Password = "secret:data", "secret:data"
	set := func(v string) {
		t.Helper()
		if err := cfg.Secrets.Set(t.Context(), map[string]string{"data": v}); err != nil {
			t.Fatal(err)
		}
	}
	set("one")
	asked := func(want string) {
		t.Helper()
		if cs, err := cfg.connection(b); err != nil || !strings.Contains(cs, `Pwd="`+want+`"`) {
			t.Errorf("the base is asked with another password: %v", err)
		}
		if pw, err := cfg.ClusterOptions().Password(); err != nil || pw != want {
			t.Errorf("the cluster is asked with another password: %v", err)
		}
	}
	asked("one")
	set("two")
	asked("two")
}

// TestSlowSignIn: a sign-in longer than limits.timeout goes on, and the calls
// after it wait for the same one: else such a base would never open.
func TestSlowSignIn(t *testing.T) {
	ta := newTestAgent(t)
	ta.s.cfg.Limits.Timeout = 20 * time.Millisecond
	bc, err := ta.s.pool.get("shop-one")
	if err != nil {
		t.Fatal(err)
	}
	var signIns atomic.Int32
	in, goOn := make(chan bool, 9), make(chan bool)
	bc.conn = data.New(data.Options{Connection: func() (string, error) {
		signIns.Add(1)
		in <- true
		<-goOn
		return "", errors.New("signed in")
	}})
	info := func() error {
		_, err := (&base{ta.s.pool, "shop-one"}).Info(t.Context())
		return err
	}
	for range 3 {
		if err := info(); !errors.Is(err, errTimeout) {
			t.Fatalf("a call during the sign-in = %v", err)
		}
	}
	<-in
	if n := signIns.Load(); n != 1 {
		t.Errorf("the sign-in began %d times", n)
	}
	ta.s.cfg.Limits.Timeout = time.Minute
	close(goOn)
	if err := info(); err == nil || !strings.Contains(err.Error(), "signed in") {
		t.Errorf("the call after it = %v", err)
	}
}
