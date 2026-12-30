// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/fileflow"
	"github.com/spf13/fileflow/lock"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/config"
)

// Scopes a key may have.
const (
	ScopeRead    = "read"     // data, lists, cfg.dump and deleting its .cf, files, audit
	ScopeAct     = "act"      // operations that change something, not on prod
	ScopeProdAct = "prod-act" // the same on prod
	ScopeMetrics = "metrics"  // /metrics
)

// Scopes lists them in order.
var Scopes = []string{ScopeRead, ScopeAct, ScopeProdAct, ScopeMetrics}

// keyPrefix starts every key, so that secret scanners know one when it
// lands in git or a log.
const keyPrefix = "one_k1_"

// User is a user of the agent. The agent keeps the SHA-256 of the key, not
// the key: a leaked users.yaml gives no keys. Rights live here, not in the
// key, so they change without a new key.
type User struct {
	Key     string     `yaml:"key,omitempty" json:"-"` // sha256:<hex>; empty: revoked
	Scopes  []string   `yaml:"scopes" json:"scopes"`
	Bases   []string   `yaml:"bases" json:"bases"` // patterns: *, *-prod, shop-prod
	Created time.Time  `yaml:"created" json:"created"`
	Expires *time.Time `yaml:"expires,omitempty" json:"expires,omitempty"`
	Revoked *time.Time `yaml:"revoked,omitempty" json:"revoked,omitempty"`
	Name    string     `yaml:"-" json:"name"`
}

// Can reports whether u has scope.
func (u *User) Can(scope string) bool {
	return slices.Contains(u.Scopes, scope)
}

// Sees reports whether u may reach base.
func (u *User) Sees(base string) bool {
	for _, p := range u.Bases {
		if ok, _ := path.Match(p, base); ok {
			return true
		}
	}
	return false
}

// Active reports whether the user's key works at t.
func (u *User) Active(t time.Time) bool {
	return u.Key != "" && u.Revoked == nil && (u.Expires == nil || t.Before(*u.Expires))
}

type usersFile struct {
	Users map[string]*User `yaml:"users"`
}

// Users is users.yaml. The server reads it again whenever it changes on
// disk, so a revoked key stops working at the next request.
type Users struct {
	path string

	mu    sync.Mutex
	mod   time.Time
	size  int64
	users map[string]*User
}

// OpenUsers opens the users file of an agent's folder; it need not exist.
func OpenUsers(file string) *Users { return &Users{path: file} }

// load reads the file if it changed since the last read.
func (s *Users) load() error {
	info, err := os.Stat(s.path)
	if os.IsNotExist(err) {
		s.users, s.mod, s.size = map[string]*User{}, time.Time{}, 0
		return nil
	}
	if err != nil {
		return err
	}
	if s.users != nil && info.ModTime().Equal(s.mod) && info.Size() == s.size {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var f usersFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", s.path, err)
	}
	if f.Users == nil {
		f.Users = map[string]*User{}
	}
	for name, u := range f.Users {
		if u == nil {
			return fmt.Errorf("%s: пользователь %s: пустое описание", s.path, name)
		}
		u.Name = name
	}
	s.users, s.mod, s.size = f.Users, info.ModTime(), info.Size()
	return nil
}

// Named is the active user of this name, nil if there is none.
func (s *Users) Named(name string, now time.Time) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return nil, err
	}
	if u := s.users[name]; u != nil && u.Active(now) {
		return u, nil
	}
	return nil, nil
}

// Find is the user whose key this is, nil if none works. The comparison
// takes the same time whatever the key.
func (s *Users) Find(key string, now time.Time) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return nil, err
	}
	want := []byte(hashKey(key))
	var found *User
	for _, u := range s.users {
		if subtle.ConstantTimeCompare([]byte(u.Key), want) == 1 && u.Active(now) {
			found = u
		}
	}
	return found, nil
}

// List lists the users by name.
func (s *Users) List() ([]*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return nil, err
	}
	list := make([]*User, 0, len(s.users))
	for _, u := range s.users {
		list = append(list, u)
	}
	slices.SortFunc(list, func(a, b *User) int {
		return strings.Compare(a.Name, b.Name)
	})
	return list, nil
}

// Add makes a user and returns the key: shown once, kept nowhere.
func (s *Users) Add(ctx context.Context, name string, scopes, bases []string, expires *time.Time) (string, error) {
	if err := CheckName("пользователя", name); err != nil {
		return "", err
	}
	if len(scopes) == 0 {
		return "", badInput("нет прав: --scope %s", strings.Join(Scopes, ","))
	}
	for _, sc := range scopes {
		if !slices.Contains(Scopes, sc) {
			return "", badInput("неизвестное право %q (%s)", sc, strings.Join(Scopes, ", "))
		}
	}
	if len(bases) == 0 && !slices.Equal(scopes, []string{ScopeMetrics}) {
		return "", badInput("укажите базы пользователя: --bases '*' или шаблоны имен")
	}
	for _, b := range bases {
		if _, err := path.Match(b, ""); err != nil {
			return "", badInput("шаблон базы %q: %v", b, err)
		}
	}
	key := newKey()
	err := s.change(ctx, func(users map[string]*User) error {
		if _, ok := users[name]; ok {
			return config.Refused("пользователь %s уже есть: one agent user rotate %s выдаст новый ключ", name, name)
		}
		users[name] = &User{
			Key: hashKey(key), Scopes: scopes, Bases: bases,
			Created: time.Now().Truncate(time.Second), Expires: expires,
		}
		return nil
	})
	return key, err
}

// Revoke takes the user's key away at once; the user stays, listed as
// revoked, until rotate gives a new key.
func (s *Users) Revoke(ctx context.Context, name string) error {
	return s.change(ctx, func(users map[string]*User) error {
		u, ok := users[name]
		if !ok {
			return config.NotFound("нет пользователя %s: one agent user list", name)
		}
		u.Key, u.Revoked = "", new(time.Now().Truncate(time.Second))
		return nil
	})
}

// Rotate gives the user a new key; the old one stops working.
func (s *Users) Rotate(ctx context.Context, name string) (string, error) {
	key := newKey()
	err := s.change(ctx, func(users map[string]*User) error {
		u, ok := users[name]
		if !ok {
			return config.NotFound("нет пользователя %s: one agent user list", name)
		}
		u.Key, u.Revoked = hashKey(key), nil
		return nil
	})
	return key, err
}

// change writes what f makes of the users.
func (s *Users) change(ctx context.Context, f func(map[string]*User) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	const head = "# one agent: пользователи. Менять только командами one agent user ...;\n" +
		"# хранятся отпечатки ключей (SHA-256), не ключи.\n"
	return rewrite(ctx, s.path, head, func() (any, error) {
		s.users = nil // read it again: another process may have changed it
		if err := s.load(); err != nil {
			return nil, err
		}
		users := s.users
		s.users = nil
		return usersFile{Users: users}, f(users)
	})
}

// rewrite replaces a file of the agent with what next makes of it, under a
// lock: two commands at once do not lose each other's change. The write is
// atomic: the server reads either the old file or the new one.
func rewrite(ctx context.Context, path, head string, next func() (any, error)) error {
	l, err := lock.Acquire(ctx, path+".lock")
	if err != nil {
		return fmt.Errorf("блокировка %s: %w", path, err)
	}
	defer l.Unlock() //nolint:errcheck // the lock file goes with the process
	v, err := next()
	if err != nil {
		return err
	}
	data, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	return fileflow.ReplaceBytes(path, append([]byte(head), data...), 0o600)
}

// InputError is a wrong name, right or pattern: the caller's mistake.
type InputError struct{ msg string }

func (e *InputError) Error() string { return e.msg }

// Usage makes it a usage error of the command.
func (e *InputError) Usage() bool { return true }

func badInput(format string, a ...any) error {
	return &InputError{fmt.Sprintf(format, a...)}
}

// CheckName says what is wrong with a name: of a user, a base, an agent.
func CheckName(of, name string) error {
	if name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-_.") != "" {
		return badInput("имя %s %q: только латинские строчные буквы, цифры, точка, - и _", of, name)
	}
	return nil
}

// newKey is a new key: the prefix and 32 random bytes.
func newKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails: crypto/rand panics instead
	return keyPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "sha256:" + hex.EncodeToString(sum[:])
}
