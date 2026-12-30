// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package agent is one agent: the service on a 1C server that does there,
// over HTTPS, what one cannot do from another machine: read data over COM,
// dump configurations, list the cluster. Its users and their keys are made
// on the server only, never over the network.
package agent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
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
	FilesDir   = "files"

	SecretsFile = "secrets.yaml" // secret:NAME
	EnvFile     = ".env"         // the master password, when it is left on the disk
	KeyFile     = "tls/key.pem"  // the key of the certificate, until the secrets are encrypted
	SecretsDir  = "secrets"      // file:PATH, where people put them
)

// DefaultListen is the port the agent listens on: in the range 3210-3240
// the servers' firewalls leave open.
const DefaultListen = ":3230"

// ServiceName is the agent's Windows service.
const ServiceName = "one-agent"

// Config is agent.yaml.
type Config struct {
	Name            string           `yaml:"name,omitempty"` // what notices call the agent: the machine's by default
	Listen          string           `yaml:"listen"`
	AllowFrom       []string         `yaml:"allow-from"`
	Platform        string           `yaml:"platform,omitempty"`
	AllowProdWrites bool             `yaml:"allow-prod-writes"`
	Cluster         Cluster          `yaml:"cluster"`
	Limits          Limits           `yaml:"limits"`
	Bases           map[string]*Base `yaml:"bases"`

	Notify map[string]*Recipient `yaml:"notify"`

	Dir     string            `yaml:"-"` // the agent's folder: agent.yaml, users, audit, files
	Text    []byte            `yaml:"-"` // agent.yaml as it was read
	Secrets *Secrets          `yaml:"-"`
	env     map[string]string `yaml:"-"` // the variables env:NAME names, see takeEnv
	nets    []netip.Prefix    `yaml:"-"`
	order   []string          `yaml:"-"` // base names, sorted
}

// Cluster is how the agent reaches the cluster: the server's own agent
// (ragent), through the COM connector.
type Cluster struct {
	Agent    string `yaml:"agent,omitempty"`    // host:port of ragent, localhost:1540
	Name     string `yaml:"name,omitempty"`     // the cluster's name, when the server has several
	User     string `yaml:"user,omitempty"`     // the cluster's administrator, if it has one
	Password string `yaml:"password,omitempty"` // a reference, as everywhere: secret:NAME, file:PATH, env:NAME
}

// Limits keep the agent from holding the bases' licenses and sessions.
type Limits struct {
	Connections int           `yaml:"connections"` // COM connections a base
	IdleClose   time.Duration `yaml:"idle-close"`  // close a connection after this long idle
	QueueWait   time.Duration `yaml:"queue-wait"`  // how long a call waits for the base
	Rows        int           `yaml:"rows"`        // the most rows a query returns
	Timeout     time.Duration `yaml:"timeout"`     // the longest a call may run
	KeepFiles   Age           `yaml:"keep-files"`  // files\ older than this are deleted; 0 keeps them

	NotifyTries   int           `yaml:"notify-tries"`   // how many times a notice is sent
	NotifyPause   time.Duration `yaml:"notify-pause"`   // before the second time; then twice as long every time
	NotifyTimeout time.Duration `yaml:"notify-timeout"` // the longest a recipient is waited for
	NotifyQueue   int           `yaml:"notify-queue"`   // the most notices that wait for a recipient
	NotifyStop    time.Duration `yaml:"notify-stop"`    // how long an agent that stops waits for them
}

// Age is how long a file is kept: 30d, 720h; 0 is for good.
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
		return fmt.Errorf("line %d: keep-files: срок задают как 30d, 720h или 0 (не удалять), а дано %q", n.Line, n.Value)
	}
	*a = Age(d)
	return nil
}

// MarshalYAML writes it as it is read.
func (a Age) MarshalYAML() (any, error) { return a.String(), nil }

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

// Where is the place of the base: ref@server or the folder of a file base.
func (b *Base) Where() string {
	if b.File != "" {
		return b.File
	}
	return b.Ref + "@" + b.Server
}

// same reports whether x is the same infobase: agent.yaml may have one under
// two names.
func (b *Base) same(x *Base) bool {
	if b.File != "" || x.File != "" {
		return strings.EqualFold(filepath.Clean(b.File), filepath.Clean(x.File))
	}
	return strings.EqualFold(b.Ref, x.Ref) && strings.EqualFold(b.Server, x.Server)
}

// Account is a 1C user and a reference to the password.
type Account struct {
	User     *string `yaml:"user,omitempty"`     // nil: not said; "": the base has no users
	Password string  `yaml:"password,omitempty"` // secret:NAME, file:PATH (from the agent's folder) or env:NAME
}

// Name is the user's name, "" for none.
func (a Account) Name() string {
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
	c, wrong := ReadConfig(dir)
	switch {
	case c == nil:
		return nil, errors.Join(wrong...)
	case len(wrong) > 0:
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, ConfigFile), errors.Join(wrong...))
	}
	return c, nil
}

// ReadConfig is LoadConfig for the one who asks what is wrong: it tells all
// of it, and gives what it could read, nil when that is nothing.
func ReadConfig(dir string) (*Config, []error) {
	path := filepath.Join(dir, ConfigFile)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, []error{config.NotFound("нет %s: one agent init --agent-dir %s", path, dir)}
	}
	if err != nil {
		return nil, []error{err}
	}
	return ParseConfig(dir, data)
}

// ParseConfig is ReadConfig of a text that may not be in the file yet.
func ParseConfig(dir string, data []byte) (*Config, []error) {
	path := filepath.Join(dir, ConfigFile)
	c := &Config{Dir: dir, Text: data, Secrets: OpenSecrets(dir)}
	var wrong []error
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil {
		types, ok := errors.AsType[*yaml.TypeError](err)
		if !ok {
			return nil, []error{fmt.Errorf("%s: %w", path, err)}
		}
		old := oldKey(data)
		if old != "" {
			wrong = append(wrong, fmt.Errorf("ключа cluster.%s больше нет: сеансы и запрет входа агент берет через "+
				"COM-коннектор, ras и rac.exe не нужны. Вместо cluster.ras и cluster.rac укажите cluster.agent, "+
				"адрес агента сервера 1С (ragent), по умолчанию %s", old, cluster.DefaultAgent))
		}
		for _, line := range types.Errors {
			if old == "" || !strings.Contains(line, "in type agent.Cluster") {
				wrong = append(wrong, errors.New(plainYAML(line)))
			}
		}
	}
	return c, append(wrong, c.fill()...)
}

var (
	unknownField = regexp.MustCompile(`^line (\d+): field (\S+) not found in type \S+$`)
	wrongValue   = regexp.MustCompile(`(?s)^line (\d+): cannot unmarshal .* into (\S+)$`)
)

// plainYAML is an error of the YAML reader for people. The value is left
// out: a password may stand where it should not.
func plainYAML(line string) string {
	if m := unknownField.FindStringSubmatch(line); m != nil {
		return "строка " + m[1] + ": неизвестный ключ " + m[2]
	}
	if m := wrongValue.FindStringSubmatch(line); m != nil {
		return "строка " + m[1] + ": значение не того вида, нужно " + m[2]
	}
	return line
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

// fill puts the defaults in and returns all that is wrong.
func (c *Config) fill() (wrong []error) {
	bad := func(format string, args ...any) {
		wrong = append(wrong, fmt.Errorf(format, args...))
	}
	c.Listen = cmp.Or(c.Listen, DefaultListen)
	if c.Name == "" {
		c.Name, _ = os.Hostname()
	}
	if len(c.AllowFrom) == 0 {
		bad("allow-from пуст: перечислите сети, с которых можно к агенту (VPN, офис)")
	}
	for _, a := range c.AllowFrom {
		p, err := ParseNet(a)
		if err != nil {
			wrong = append(wrong, err)
			continue
		}
		c.nets = append(c.nets, p)
	}
	if err := CheckListen(c.Listen); err != nil {
		wrong = append(wrong, err)
	}
	c.Cluster.Agent = cmp.Or(c.Cluster.Agent, cluster.DefaultAgent)
	if _, _, err := net.SplitHostPort(c.Cluster.Agent); err != nil {
		bad("cluster.agent %q: нужен адрес host:port, например %s", c.Cluster.Agent, cluster.DefaultAgent)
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
		bad("limits.connections: пока поддерживается только 1")
	}
	l.NotifyTries = cmp.Or(l.NotifyTries, 5)
	l.NotifyPause = cmp.Or(l.NotifyPause, 2*time.Second)
	l.NotifyTimeout = cmp.Or(l.NotifyTimeout, 10*time.Second)
	l.NotifyQueue = cmp.Or(l.NotifyQueue, 100)
	l.NotifyStop = cmp.Or(l.NotifyStop, 5*time.Second)
	for _, k := range []struct {
		key string
		v   int64
	}{
		{"tries", int64(l.NotifyTries)},
		{"pause", int64(l.NotifyPause)},
		{"timeout", int64(l.NotifyTimeout)},
		{"queue", int64(l.NotifyQueue)},
		{"stop", int64(l.NotifyStop)},
	} {
		if k.v < 0 {
			bad("limits.notify-%s: нужно значение больше 0", k.key)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Bases)) {
		b := c.Bases[name]
		if b == nil {
			bad("база %s: пустое описание", name)
			continue
		}
		if err := b.fill(name); err != nil {
			wrong = append(wrong, err)
		}
		c.order = append(c.order, name)
	}
	for _, name := range c.Recipients() {
		r := c.Notify[name]
		if r == nil {
			bad("notify %s: пустое описание", name)
			continue
		}
		wrong = append(wrong, r.fill(name, c.Bases)...)
	}
	for _, r := range c.SecretKeys() {
		if r.Ref == SecretRef+TLSSecret {
			bad("%s: имя %s занято ключом сертификата, возьмите другое", r.Key, r.Ref)
		}
		if r.Bare() { // the value is not repeated
			bad("%s: только ссылкой secret:ИМЯ, file:ПУТЬ или env:ИМЯ; "+
				"само значение спросит и запишет one agent config set %s", r.Key, r.Key)
		}
	}
	return wrong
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
		b.Server = cmp.Or(b.Server, localServer)
		if b.Data.User == nil { // a file base may have no users at all
			b.Data.User = new("ro")
		}
	}
	b.Role = cmp.Or(b.Role, config.RoleProd) // unknown means it may be prod
	if err := b.Role.Check(); err != nil {
		return fmt.Errorf("база %s: %w", name, err)
	}
	return nil
}

// isRef reports whether s names a secret and is not one itself.
func isRef(s string) bool {
	return strings.HasPrefix(s, SecretRef) || config.IsSecretRef(s)
}

// CheckListen says why an agent cannot listen on an address.
func CheckListen(s string) error {
	_, port, err := net.SplitHostPort(s)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		return fmt.Errorf("listen %q: нужен порт или адрес с портом, например %s", s, DefaultListen)
	}
	return nil
}

// ParseNet reads what allow-from lists: a network or one address.
func ParseNet(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return p, fmt.Errorf("allow-from %q: ни сеть, ни адрес, нужно как 192.0.2.0/24", s)
		}
		p = netip.PrefixFrom(addr, addr.BitLen())
	}
	return p.Masked(), nil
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

// Ref is the reference to a secret under key, "" when there is none.
func (c *Config) Ref(key string) string {
	for _, r := range c.Refs() {
		if r.Key == key {
			return r.Ref
		}
	}
	return ""
}

// Secret is the value a password reference names: file: paths go from the
// agent's folder.
func (c *Config) Secret(ref string) (string, error) {
	kind, name, _ := strings.Cut(ref, ":")
	switch kind {
	case "secret":
		return c.Secrets.Get(name)
	case "env":
		if v, ok := c.env[name]; ok {
			return v, nil
		}
	case "file":
		if !filepath.IsAbs(name) {
			ref = "file:" + filepath.Join(c.Dir, name)
		}
	}
	return config.SecretRef(ref).Value()
}

// takeEnv moves the variables that hold secrets out of the environment of the
// process: 1cv8 and COM are not to have them.
func (c *Config) takeEnv() {
	c.env = map[string]string{}
	for _, r := range c.Refs() {
		name, isEnv := strings.CutPrefix(r.Ref, "env:")
		if v, ok := os.LookupEnv(name); isEnv && ok {
			c.env[name] = v
		}
	}
	for name := range c.env {
		_ = os.Unsetenv(name) // it was there: its name is right
	}
}

// Ref is a key of agent.yaml with a reference to a secret.
type Ref struct{ Key, Ref string } // both as in agent.yaml: bases.shop-prod.admin.password

// Bare reports whether the secret itself stands where a reference must. An
// address may stand so: the recipient checks it.
func (r Ref) Bare() bool {
	return r.Ref != "" && !isRef(r.Ref) && !strings.HasSuffix(r.Key, ".url")
}

// SecretKeys are the keys of agent.yaml that hold a secret, with what stands
// there: a reference, nothing, or what must not.
func (c *Config) SecretKeys() []Ref {
	keys := []Ref{{"cluster.password", c.Cluster.Password}}
	for _, name := range c.Names() {
		b, at := c.Bases[name], "bases."+name
		keys = append(keys, Ref{at + ".data.password", b.Data.Password}, Ref{at + ".admin.password", b.Admin.Password})
	}
	for _, name := range c.Recipients() {
		if r, at := c.Notify[name], "notify."+name; r != nil {
			keys = append(keys, Ref{at + ".token", r.Token}, Ref{at + ".secret", r.Secret}, Ref{at + ".url", r.URL})
		}
	}
	return keys
}

// Refs are the references to secrets in agent.yaml.
func (c *Config) Refs() []Ref {
	return slices.DeleteFunc(c.SecretKeys(), func(r Ref) bool {
		return !isRef(r.Ref)
	})
}

// Keys are the keys of agent.yaml that hold a value, not other keys: those
// not in the file too, and those of the bases and recipients it describes.
func (c *Config) Keys() []string {
	var keys []string
	var walk func(v reflect.Value, at string)
	walk = func(v reflect.Value, at string) {
		if v.Kind() == reflect.Pointer && v.Type().Elem().Kind() == reflect.Struct {
			v = v.Elem() // no value at all for nil
		}
		switch v.Kind() {
		case reflect.Struct:
			for f, field := range v.Fields() {
				if key, _, _ := strings.Cut(f.Tag.Get("yaml"), ","); key != "" && key != "-" {
					walk(field, at+key+".")
				}
			}
		case reflect.Map:
			for name, each := range v.Seq2() {
				walk(each, at+name.String()+".")
			}
		case reflect.Invalid:
		default:
			keys = append(keys, strings.TrimSuffix(at, "."))
		}
	}
	walk(reflect.ValueOf(c), "")
	return keys
}

// SignIn opens a COM connection to b as the user, and closes it.
func (c *Config) SignIn(ctx context.Context, b *Base, user, password string) error {
	ctx, cancel := context.WithTimeout(ctx, c.Limits.Timeout)
	defer cancel()
	conn := data.New(data.Options{
		Connection: func() (string, error) {
			return b.connString(user, password)
		},
	})
	defer conn.Close() //nolint:errcheck // the answer is there already
	_, err := conn.Info(ctx)
	return err
}

// localServer is the 1C server of a base that names none.
const localServer = "localhost"

func (b *Base) connString(user, password string) (string, error) {
	server := b.Server
	if b.Ref != "" { // a base not written yet may have none
		server = cmp.Or(server, localServer)
	}
	return data.ConnString(b.File, server, b.Ref, user, password)
}

// connection is the COM connection string of b for its data user.
func (c *Config) connection(b *Base) (string, error) {
	pw, err := c.Secret(b.Data.Password)
	if err != nil {
		return "", fmt.Errorf("база %s: %w", b.Name, err)
	}
	return b.connString(b.Data.Name(), pw)
}

// ClusterOptions are how the agent reaches the cluster; the password is read
// at every visit.
func (c *Config) ClusterOptions() cluster.Options {
	k := c.Cluster
	return cluster.Options{
		Agent: k.Agent, Cluster: k.Name, User: k.User,
		Password: func() (string, error) {
			pw, err := c.Secret(c.Cluster.Password)
			if err != nil {
				return "", fmt.Errorf("cluster.password: %w", err)
			}
			return pw, nil
		},
	}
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

// ConfigTemplate is the agent.yaml init writes: listen and allow-from.
const ConfigTemplate = `# Настройки one agent. Базы пишет one agent base add, остальное one agent config set, можно и в редакторе.
# Умолчания показывает one agent config view. Паролей здесь нет, только ссылки на них.
listen: %s
allow-from: [%s]
`
