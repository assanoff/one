// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package config describes the bases and projects one works on and resolves
// a name to a base: from the configuration file, by the conventions of a
// project (conf\X with its base X-one, a copy with data X and X-prod), from a connection
// string or from a .cf file. The file itself is read by the cmd package;
// this one gets the decoded values.
package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Config is the configuration file decoded. Every key may be left out, and so
// may the file: the folders are then in ~/one (Fill). prod-dir has no default:
// not set, it is an error of the command that needs it (Need).
type Config struct {
	Home      string        `mapstructure:"home"`      // file bases of the projects, default ~/one
	Conf      string        `mapstructure:"conf"`      // projects, default <home>/conf
	Artifacts string        `mapstructure:"artifacts"` // released .cf, default <home>/artifacts
	ProdDir   string        `mapstructure:"prod-dir"`  // .cf of the prod bases; no default
	Platform  string        `mapstructure:"platform"`  // version; "" = the newest with a Designer
	Timeout   time.Duration `mapstructure:"timeout"`   // one run of the platform

	AgentWait time.Duration `mapstructure:"agent-wait"` // how long one job waits for an agent's answer
	TabWait   time.Duration `mapstructure:"tab-wait"`   // how long Tab waits for the agents
	LinkWait  time.Duration `mapstructure:"link-wait"`  // how long one job wait looks for an agent it has lost

	Bases    map[string]*BaseSpec    `mapstructure:"bases"`
	Projects map[string]*ProjectSpec `mapstructure:"projects"`
	Agents   map[string]*AgentSpec   `mapstructure:"agents"`

	// File is the configuration file, whether it exists or not.
	File string `mapstructure:"-"`

	defaults map[string]bool // the keys nobody set, with a value from Fill
}

// BaseSpec is one base of the file.
type BaseSpec struct {
	File       string   `mapstructure:"file"`     // a file base: its folder
	Server     string   `mapstructure:"server"`   // a server base: the cluster's host[:port]
	Ref        string   `mapstructure:"ref"`      // and its name in the cluster
	User       string   `mapstructure:"user"`     // the 1C user
	Password   string   `mapstructure:"password"` // env:NAME or file:PATH, never the password
	Role       Role     `mapstructure:"role"`     // one of Roles
	Platform   string   `mapstructure:"platform"` // its own platform version
	CF         string   `mapstructure:"cf"`       // its .cf: a path, or a name in prod-dir
	CheckModes []string `mapstructure:"check-modes"`
	Project    string   `mapstructure:"project"` // the project it belongs to
	Agent      string   `mapstructure:"agent"`   // read through this agent, under the same name
}

// AgentSpec is an one agent on a 1C server, as one agent connect writes it.
type AgentSpec struct {
	URL         string `mapstructure:"url"`
	Fingerprint string `mapstructure:"fingerprint"` // of its certificate
	Key         string `mapstructure:"key"`         // env:NAME or file:PATH, never the key
}

// ProjectSpec overrides the conventions of one project.
type ProjectSpec struct {
	Dir        string   `mapstructure:"dir"`  // default <conf>/<name>
	Dev        string   `mapstructure:"dev"`  // default <name>-one
	Data       string   `mapstructure:"data"` // default <name>
	Prod       string   `mapstructure:"prod"` // default <name>-prod
	CF         string   `mapstructure:"cf"`   // the prod .cf: a path or a name in prod-dir; default <name>.cf
	CheckModes []string `mapstructure:"check-modes"`
}

// Fill puts the defaults in and checks the agents and the bases: the error
// has all that is wrong with them. The folders are only named here: the
// command that writes into one makes it. Who has no home folder, as a service
// may, has no default for them.
func (c *Config) Fill() error {
	if c.defaults == nil {
		c.defaults = map[string]bool{}
	}
	under := func(key string, dir *string, parent, name string) {
		if *dir == "" && parent != "" {
			*dir, c.defaults[key] = filepath.Join(parent, name), true
		}
	}
	user, _ := os.UserHomeDir()
	under("home", &c.Home, user, "one")
	under("conf", &c.Conf, c.Home, "conf")
	under("artifacts", &c.Artifacts, c.Home, "artifacts")
	if c.Timeout == 0 {
		c.Timeout, c.defaults["timeout"] = 2*time.Hour, true
	}
	var errs []error
	wait := func(key string, v *time.Duration, none time.Duration) {
		if *v < 0 {
			errs = append(errs, fmt.Errorf("%s: %s: нужен срок больше 0, например %s", key, *v, none))
		}
		if *v <= 0 {
			*v, c.defaults[key] = none, true
		}
	}
	wait("agent-wait", &c.AgentWait, 5*time.Second)
	wait("tab-wait", &c.TabWait, time.Second)
	wait("link-wait", &c.LinkWait, 5*time.Minute)
	for _, name := range slices.Sorted(maps.Keys(c.Agents)) {
		if err := c.Agents[name].Check(); err != nil {
			errs = append(errs, fmt.Errorf("агент %s: %w", name, err))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Bases)) {
		if err := c.Bases[name].Check(); err != nil {
			errs = append(errs, fmt.Errorf("база %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// IsDefault reports whether nobody set the key and its value is a default.
func (c *Config) IsDefault(key string) bool { return c.defaults[key] }

// folders are the folder settings: what each is for, and the flags that
// set it besides ONE_<KEY> and the file.
var folders = map[string]struct {
	what  string
	flags []string
}{
	"home":      {"каталог файловых баз проектов: X-one; по умолчанию ~/one", nil},
	"conf":      {"каталог проектов; по умолчанию <home>/conf", nil},
	"artifacts": {"каталог выпусков .cf; по умолчанию <home>/artifacts", nil},
	"prod-dir":  {"каталог .cf рабочих баз", []string{"--prod-dir"}},
}

// Need is the value of a folder setting a command cannot go without, or
// the error that says how to set it. ways are other ways the command has,
// named first.
func (c *Config) Need(key string, ways ...string) (string, error) {
	var v string
	switch key {
	case "home":
		v = c.Home
	case "conf":
		v = c.Conf
	case "artifacts":
		v = c.Artifacts
	case "prod-dir":
		v = c.ProdDir
	default:
		return "", fmt.Errorf("нет настройки %s", key)
	}
	if v != "" {
		return v, nil
	}
	f := folders[key]
	ways = append(append(ways, f.flags...),
		"ONE_"+strings.ToUpper(strings.ReplaceAll(key, "-", "_")), key+" в "+c.where())
	how := strings.Join(ways[:len(ways)-1], ", ") + " или " + ways[len(ways)-1]
	return "", &kindError{ErrUnset, fmt.Errorf("не задан %s (%s): задайте %s", key, f.what, how)}
}

// Check says what is wrong with the description of an agent, nil if nothing.
func (a *AgentSpec) Check() error {
	switch {
	case a == nil:
		return errors.New("пустое описание")
	case !strings.HasPrefix(a.URL, "https://"):
		return fmt.Errorf("url %q: нужен https://сервер:порт", a.URL)
	case a.Fingerprint == "":
		return errors.New("нет fingerprint: one agent connect сверит и запишет его")
	}
	if err := CheckRef(a.Key); err != nil {
		return fmt.Errorf("key: %w", err)
	}
	return nil
}

// Check says what is wrong with the description of a base, nil if nothing.
func (b *BaseSpec) Check() error {
	switch {
	case b == nil:
		return errors.New("пустое описание")
	case b.Agent != "" && b.File != "":
		return errors.New("agent и file вместе: через агента доступны базы на его сервере")
	case b.File != "" && (b.Server != "" || b.Ref != ""):
		return errors.New("file и server/ref вместе: база либо файловая, либо серверная")
	case b.Agent == "" && b.File == "" && (b.Server == "") != (b.Ref == ""):
		return errors.New("для серверной базы нужны и server, и ref")
	case b.Agent == "" && b.File == "" && b.Server == "" && b.CF == "":
		return errors.New("нужен file, server и ref, agent или cf")
	}
	if err := b.Role.Check(); err != nil {
		return err
	}
	if b.Password == "" {
		return nil
	}
	if err := CheckRef(b.Password); err != nil {
		return fmt.Errorf("password: %w", err)
	}
	return nil
}

// ShortPath is a path for a person to read: from root inside it, from ~ inside
// the home folder, else as it is. A script, an error and a command to be
// copied get the path itself.
func ShortPath(root, path string) string {
	home, _ := os.UserHomeDir()
	for _, in := range []struct{ dir, as string }{{root, ""}, {home, "~"}} {
		rel, err := filepath.Rel(in.dir, path)
		if in.dir != "" && err == nil && rel != "." && filepath.IsLocal(rel) {
			return filepath.Join(in.as, rel)
		}
	}
	return path
}
