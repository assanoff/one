// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package agent is one agent: the service on a 1C server that does there,
// over HTTPS, what one cannot do from another machine – read data over COM,
// dump configurations, list the cluster. Its users and their keys are made
// on the server only, never over the network.
package agent

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
)

// Files of the agent's folder.
const (
	ConfigFile = "agent.yaml"
	UsersFile  = "users.yaml"
	AuditFile  = "audit.jsonl"
	StateFile  = "state.json"
	CertFile   = "tls/cert.pem"
	KeyFile    = "tls/key.pem"
	FilesDir   = "files"
	SecretsDir = "secrets"
)

// DefaultListen is the port the agent listens on: in the range 3210–3240
// the servers' firewalls leave open.
const DefaultListen = ":3230"

// ServiceName is the agent's Windows service.
const ServiceName = "one-agent"

// Config is agent.yaml.
type Config struct {
	Listen          string           `yaml:"listen"`
	AllowFrom       []string         `yaml:"allow-from"`
	Platform        string           `yaml:"platform,omitempty"`
	AllowProdWrites bool             `yaml:"allow-prod-writes"`
	Cluster         Cluster          `yaml:"cluster"`
	Limits          Limits           `yaml:"limits"`
	Bases           map[string]*Base `yaml:"bases"`

	Dir   string         `yaml:"-"` // the agent's folder: agent.yaml, users, audit, files
	nets  []netip.Prefix `yaml:"-"`
	order []string       `yaml:"-"` // base names, sorted
}

// Cluster is how the agent reaches the cluster: the server's own agent
// (ragent), through the COM connector.
type Cluster struct {
	Agent    string `yaml:"agent,omitempty"`    // host:port of ragent, localhost:1540
	Name     string `yaml:"name,omitempty"`     // the cluster's name, when the server has several
	User     string `yaml:"user,omitempty"`     // the cluster's administrator, if it has one
	Password string `yaml:"password,omitempty"` // file:PATH or env:NAME
}

// Limits keep the agent from holding the bases' licenses and sessions.
type Limits struct {
	Connections int           `yaml:"connections"` // COM connections a base
	IdleClose   time.Duration `yaml:"idle-close"`  // close a connection after this long idle
	QueueWait   time.Duration `yaml:"queue-wait"`  // how long a call waits for the base
	Rows        int           `yaml:"rows"`        // the most rows a query returns
	Timeout     time.Duration `yaml:"timeout"`     // the longest a call may run
	KeepFiles   Age           `yaml:"keep-files"`  // files\ older than this are deleted; 0 keeps them
}

// Age is how long a file is kept: 30d, 720h; 0 – for good.
type Age time.Duration

// maxDays is as good as for good, and fits a time.Duration.
const maxDays = 100 * 365

// UnmarshalYAML reads the days too, which time.ParseDuration does not know,
// and a bare 0.
func (a *Age) UnmarshalYAML(n *yaml.Node) error {
	d, err := time.ParseDuration(n.Value)
	if days, ok := strings.CutSuffix(n.Value, "d"); ok {
		var k int
		k, err = strconv.Atoi(days)
		d = time.Duration(min(k, maxDays)) * 24 * time.Hour
	}
	if err != nil || d < 0 {
		return fmt.Errorf("line %d: keep-files: нужен срок – 30d, 720h или 0 (не удалять), а дано %q", n.Line, n.Value)
	}
	*a = Age(d)
	return nil
}

func (a Age) String() string {
	d := time.Duration(a)
	if day := 24 * time.Hour; d >= day && d%day == 0 {
		return fmt.Sprintf("%dd", d/day)
	}
	return d.String()
}

// Base is a base the agent serves: only those listed.
type Base struct {
	Ref    string      `yaml:"ref,omitempty"`    // its name in the cluster
	Server string      `yaml:"server,omitempty"` // the cluster, localhost by default
	File   string      `yaml:"file,omitempty"`   // or a file base: its folder
	Role   config.Role `yaml:"role"`
	Data   Account     `yaml:"data"`            // who reads data: ro by default on a server
	Admin  Account     `yaml:"admin,omitempty"` // who runs the Designer
	Name   string      `yaml:"-"`
}

// Account is a 1C user and a reference to the password.
type Account struct {
	User     *string `yaml:"user,omitempty"`     // nil: not said; "": the base has no users
	Password string  `yaml:"password,omitempty"` // file:PATH (from the agent's folder) or env:NAME
}

// name is the user's name, "" for none.
func (a Account) name() string {
	if a.User == nil {
		return ""
	}
	return *a.User
}

// ServeArgs is what one.exe is called with to run the agent in dir: the
// command line of the service.
func ServeArgs(dir string) []string {
	return []string{"agent", "serve", "--agent-dir", dir}
}

// LoadConfig reads agent.yaml from dir and fills in the defaults.
func LoadConfig(dir string) (*Config, error) {
	path := filepath.Join(dir, ConfigFile)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, config.NotFound("нет %s: one agent init --agent-dir %s", path, dir)
	}
	if err != nil {
		return nil, err
	}
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil {
		if key := oldKey(data); key != "" {
			return nil, fmt.Errorf("%s: ключа cluster.%s больше нет: сеансы и запрет входа агент берёт через "+
				"COM-коннектор, ras и rac.exe не нужны. Вместо cluster.ras и cluster.rac – cluster.agent, "+
				"адрес агента сервера 1С (ragent), по умолчанию %s", path, key, cluster.DefaultAgent)
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Dir = dir
	if err := c.fill(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// oldKey is the key of the cluster in data that the agent read when it went
// through rac, "" when there is none.
func oldKey(data []byte) string {
	var c struct {
		Cluster map[string]any `yaml:"cluster"`
	}
	_ = yaml.Unmarshal(data, &c) // the error is told by the strict reading
	for _, k := range []string{"ras", "rac"} {
		if _, ok := c.Cluster[k]; ok {
			return k
		}
	}
	return ""
}

func (c *Config) fill() error {
	c.Listen = cmp.Or(c.Listen, DefaultListen)
	if len(c.AllowFrom) == 0 {
		return errors.New("allow-from пуст: перечислите сети, с которых можно к агенту (VPN, офис)")
	}
	for _, a := range c.AllowFrom {
		p, err := netip.ParsePrefix(a)
		if err != nil {
			addr, aerr := netip.ParseAddr(a)
			if aerr != nil {
				return fmt.Errorf("allow-from %q: ни сеть, ни адрес", a)
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		c.nets = append(c.nets, p.Masked())
	}
	c.Cluster.Agent = cmp.Or(c.Cluster.Agent, cluster.DefaultAgent)
	if _, _, err := net.SplitHostPort(c.Cluster.Agent); err != nil {
		return fmt.Errorf("cluster.agent %q: нужен адрес host:port, например %s", c.Cluster.Agent, cluster.DefaultAgent)
	}
	if p := c.Cluster.Password; p != "" && !config.IsSecretRef(p) {
		return errors.New("cluster.password: только ссылка file:ПУТЬ или env:ИМЯ")
	}
	l := &c.Limits
	l.Connections = cmp.Or(l.Connections, 1)
	l.IdleClose = cmp.Or(l.IdleClose, 5*time.Minute)
	l.QueueWait = cmp.Or(l.QueueWait, 30*time.Second)
	l.Rows = cmp.Or(l.Rows, 1000)
	l.Timeout = cmp.Or(l.Timeout, 60*time.Second)
	if l.Connections != 1 {
		// yagni: one connection a base is the design; more would mean more
		// licenses held, and nothing needs them yet.
		return errors.New("limits.connections: пока поддерживается только 1")
	}
	for name, b := range c.Bases {
		if b == nil {
			return fmt.Errorf("база %s: пустое описание", name)
		}
		if err := b.fill(name); err != nil {
			return err
		}
		c.order = append(c.order, name)
	}
	slices.Sort(c.order)
	return nil
}

// fill checks the base described as name and fills what it leaves out.
func (b *Base) fill(name string) error {
	b.Name = name
	switch {
	case b.File != "" && b.Ref != "":
		return fmt.Errorf("база %s: file и ref вместе", name)
	case b.File == "" && b.Ref == "":
		return fmt.Errorf("база %s: нужен ref (имя в кластере) или file", name)
	}
	if b.Ref != "" {
		b.Server = cmp.Or(b.Server, "localhost")
		if b.Data.User == nil { // a file base may have no users at all
			b.Data.User = new("ro")
		}
	}
	b.Role = cmp.Or(b.Role, config.RoleProd) // unknown means it may be prod
	for _, p := range []string{b.Data.Password, b.Admin.Password} {
		if p != "" && !config.IsSecretRef(p) {
			return fmt.Errorf("база %s: пароль – только ссылка file:ПУТЬ или env:ИМЯ", name)
		}
	}
	return nil
}

// Allowed reports whether a request from addr may reach the agent.
func (c *Config) Allowed(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range c.nets {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Names lists the bases, sorted.
func (c *Config) Names() []string { return c.order }

// Secret is the value a password reference names: file: paths go from the
// agent's folder.
func (c *Config) Secret(ref string) (string, error) {
	if rest, ok := strings.CutPrefix(ref, "file:"); ok && !filepath.IsAbs(rest) {
		ref = "file:" + filepath.Join(c.Dir, rest)
	}
	return config.SecretRef(ref).Value()
}

// connection is the COM connection string of b for its data user.
func (c *Config) connection(b *Base) (string, error) {
	pw, err := c.Secret(b.Data.Password)
	if err != nil {
		return "", fmt.Errorf("база %s: %w", b.Name, err)
	}
	return data.ConnString(b.File, b.Server, b.Ref, b.Data.name(), pw)
}

// Path is a file of the agent's folder.
func (c *Config) Path(name string) string {
	return filepath.Join(c.Dir, filepath.FromSlash(name))
}

// DefaultDir is the agent's folder: C:\ProgramData\one on Windows.
func DefaultDir() string {
	if p := os.Getenv("ProgramData"); p != "" {
		return filepath.Join(p, "one")
	}
	return "/var/lib/one"
}

// ConfigTemplate is the agent.yaml init writes; %s is listen.
const ConfigTemplate = `# one agent: настройки. Пароли – только ссылками: file:secrets\имя.txt (от этого
# каталога) или env:ИМЯ; каталог secrets – только администраторам и учётке службы.
listen: %s
# С каких адресов принимать запросы: сети VPN и офиса. Пока – только эта машина.
allow-from: [127.0.0.1/32, "::1/128"]
# platform: 8.3.25.1336            # по умолчанию самая новая с Конфигуратором
allow-prod-writes: false           # изменения прод-баз выключены
# Сеансы и запрет входа – через COM-коннектор: его версия равна версии сервера (one platform com).
cluster: {agent: "localhost:1540"} # агент сервера 1С (ragent)
# cluster: {agent: "localhost:1540", name: "Локальный кластер", user: admin, password: file:secrets\cluster.txt}
# keep-files – сколько хранить .cf и .dt в files\: 30d, 720h; 0 – не удалять.
limits: {connections: 1, idle-close: 5m, queue-wait: 30s, rows: 1000, timeout: 60s, keep-files: 0}
bases: {}
# bases:                           # агент обслуживает только перечисленные базы
#   shop-prod:
#     ref: shop                    # имя в кластере (server: localhost по умолчанию)
#     role: prod
#     data: {user: ro, password: file:secrets\ro.txt}             # чтение данных
#     admin: {user: Админ, password: file:secrets\shop-admin.txt} # Конфигуратор, запрет входа
#   shop-copy:
#     file: C:\1C\bases\shop-copy                                  # или файловая база
#     role: data
`
