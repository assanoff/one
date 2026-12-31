// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package config

import (
	"bufio"
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Project is a configuration kept in git as a Designer XML dump, with its
// bases: Dev, its own, to develop, test and release in; Data, a copy with
// prod's data it may have besides; Prod.
type Project struct {
	Name       string
	Dir        string
	Dev        string
	Data       string
	Prod       string
	CF         string // the prod .cf: a path or a name in prod-dir; "" = <Name>.cf in prod-dir
	CheckModes []string

	// EnvErr says why the project's .env is there but not read.
	EnvErr error

	dataSet bool              // the configuration names Data: it is not optional
	env     map[string]string // the project's .env, read once
}

// Env is a key of the project's .env, the settings of its build base; ""
// when there is none.
func (p *Project) Env(key string) string { return p.env[key] }

// envBase reports whether the project's .env names its base.
func (p *Project) envBase() bool {
	return p.env["ONE_IB_PATH"] != "" || p.env["ONE_IB_SERVER"] != "" && p.env["ONE_IB_NAME"] != ""
}

// BaseName is the project's base for kind.
func (p *Project) BaseName(kind Kind) string {
	switch kind {
	case KindData:
		return p.Data
	case KindProd:
		return p.Prod
	}
	return p.Dev
}

// Project returns the project of that name: from the configuration or by
// the conventions, nil when it has no folder and is not described.
func (c *Config) Project(name string) *Project {
	p := conventional(name, "")
	if c.Conf != "" {
		p.Dir = filepath.Join(c.Conf, name)
	}
	if s := c.Projects[name]; s != nil {
		p.Dir = cmp.Or(s.Dir, p.Dir)
		p.Dev = cmp.Or(s.Dev, p.Dev)
		p.Data, p.dataSet = cmp.Or(s.Data, p.Data), s.Data != ""
		p.Prod = cmp.Or(s.Prod, p.Prod)
		p.CF = s.CF
		p.CheckModes = s.CheckModes
		if p.Dir == "" {
			return nil
		}
	} else if st, err := os.Stat(p.Dir); p.Dir == "" || err != nil || !st.IsDir() {
		return nil
	}
	p.loadEnv()
	return p
}

// conventional is the project name in dir with the bases the conventions
// give it.
func conventional(name, dir string) *Project {
	return &Project{Name: name, Dir: dir, Dev: name + "-one", Data: name, Prod: name + "-prod"}
}

// loadEnv reads the project's .env; its ONE_CHECK_MODES count when the
// configuration gives no modes.
func (p *Project) loadEnv() {
	p.env, p.EnvErr = ReadEnv(filepath.Join(p.Dir, ".env"))
	if len(p.CheckModes) == 0 {
		p.CheckModes = strings.Fields(p.env["ONE_CHECK_MODES"])
	}
}

// NewProject is a project that does not exist yet, for init: in conf
// unless the file gives its dir.
func (c *Config) NewProject(name string) (*Project, error) {
	if p := c.Project(name); p != nil {
		return p, nil
	}
	conf, err := c.Need("conf")
	if err != nil {
		return nil, err
	}
	return conventional(name, filepath.Join(conf, name)), nil
}

// FindProject is the project dir lies in: the nearest folder up from dir
// with Configuration.xml and .git, or a folder under Conf. nil if none.
func (c *Config) FindProject(dir string) (*Project, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	for d := dir; ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, "Configuration.xml")) && exists(filepath.Join(d, ".git")) {
			return c.projectAt(d), nil
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if c.Conf == "" {
		return nil, nil
	}
	conf, err := filepath.Abs(c.Conf)
	if err != nil {
		return nil, err
	}
	if rel, err := filepath.Rel(conf, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		name, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		return c.Project(name), nil
	}
	return nil, nil
}

// projectAt is the project in folder d: described in the configuration by
// its dir, or named after the folder.
func (c *Config) projectAt(d string) *Project {
	for name, s := range c.Projects {
		if s != nil && s.Dir != "" && samePath(s.Dir, d) {
			return c.Project(name)
		}
	}
	name := filepath.Base(d)
	p := c.Project(name)
	if p == nil || !samePath(p.Dir, d) {
		p = conventional(name, d)
		p.loadEnv()
	}
	return p
}

// Owner is the folder of the project the bases named after p belong to, when
// that is not p: p lies outside of conf, and conf or the configuration has
// another project of its name. "" when they are p's own.
func (c *Config) Owner(p *Project) string {
	q := c.Project(p.Name)
	if q == nil { // the keys of the configuration are read in lower case
		q = c.Project(strings.ToLower(p.Name))
	}
	if q == nil || samePath(q.Dir, p.Dir) {
		return ""
	}
	if st, err := os.Stat(q.Dir); err != nil || !st.IsDir() {
		return ""
	}
	return q.Dir
}

// notOwn is the refusal of the base b, taken for project p by its name
// alone, when it is another project's; nil when it is p's.
func (c *Config) notOwn(p *Project, b *Base) error {
	owner := c.Owner(p)
	if owner == "" {
		return nil
	}
	return Refused("%s: база проекта %s, а текущий каталог %s только называется так же. Что можно сделать:\n"+
		"    дать ему свою базу: ONE_IB_PATH=<каталог базы> в %s\n"+
		"    дать ему другое имя, базы найдутся по нему: projects.<имя>.dir: %s в %s\n"+
		"    взять эту базу все равно, у команд с -b: -b %s",
		b.File, owner, p.Dir, filepath.Join(p.Dir, ".env"), p.Dir, c.where(), b.Name)
}

// apart reports whether the project's .env puts its base elsewhere than the
// conventions do, X-one in Home: the base X there is then no copy of its.
func (c *Config) apart(p *Project) bool {
	if c.Home == "" || c.Bases[strings.ToLower(p.Dev)] != nil { // a described X-one takes nothing from .env
		return false
	}
	own := filepath.Join(c.Home, p.Dev)
	b := &Base{Role: RoleDev, File: own}
	c.applyEnv(p, b)
	return b.Server != "" || !samePath(b.File, own)
}

// applyEnv takes what the project's .env says of its build base: the
// folder, the user and the password, the platform.
func (c *Config) applyEnv(p *Project, b *Base) {
	e := p.env
	if b.Role != RoleDev || len(e) == 0 {
		return
	}
	if v := e["ONE_IB_PATH"]; v != "" {
		b.File = v
	}
	if e["ONE_IB_SERVER"] != "" && e["ONE_IB_NAME"] != "" {
		b.File, b.Server, b.Ref = "", e["ONE_IB_SERVER"], e["ONE_IB_NAME"]
	}
	if v := e["ONE_USER"]; v != "" {
		b.User = v
	}
	if v := e["ONE_PASSWORD"]; v != "" {
		b.Password = secretValue(".env проекта", v)
	}
	if v := e["ONE_V8_EXE"]; v != "" {
		b.Platform = v
	}
	b.Source = filepath.Join(p.Dir, ".env")
}

// ReadEnv reads KEY=VALUE lines of a .env, none when there is no file; nothing
// in it is executed.
func ReadEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read only
	env := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		env[strings.TrimSpace(k)] = v
	}
	return env, sc.Err()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// samePath reports whether two paths are of one folder, through links and in
// any case the disk takes: a folder has other paths besides, by a drive letter
// or by the network name of its machine. Of folders that are not there yet the
// ones they are to be in are compared, and the names.
func samePath(a, b string) bool {
	a, errA := filepath.Abs(a)
	b, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return false
	}
	for a != b {
		inA, errA := stat(a)
		inB, errB := stat(b)
		if errA == nil || errB == nil {
			return errA == nil && errB == nil && os.SameFile(inA, inB)
		}
		upA, upB := filepath.Dir(a), filepath.Dir(b)
		if upA == a || upB == b || !strings.EqualFold(filepath.Base(a), filepath.Base(b)) {
			return strings.EqualFold(a, b)
		}
		a, b = upA, upB
	}
	return true
}

// shareWait is how long a server is given to answer of a folder on it.
const shareWait = 2 * time.Second

// away are the shares whose server has not answered.
var away sync.Map

// stat is os.Stat that does not wait for a server that is away, which would
// take minutes: a folder there is as one that is not there.
func stat(path string) (os.FileInfo, error) {
	share := strings.ToLower(filepath.VolumeName(path))
	if !strings.HasPrefix(share, `\\`) {
		return os.Stat(path)
	}
	if _, ok := away.Load(share); ok {
		return nil, fs.ErrNotExist
	}
	type answer struct {
		info os.FileInfo
		err  error
	}
	said := make(chan answer, 1)
	go func() {
		info, err := os.Stat(path)
		said <- answer{info, err}
	}()
	select {
	case a := <-said:
		return a.info, a.err
	case <-time.After(shareWait):
		away.Store(share, true)
		return nil, fs.ErrNotExist
	}
}
