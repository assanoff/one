// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package config

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Role says what a base is for, and so what may be done to it.
type Role string

// The roles of a base.
const (
	RoleProd    Role = "prod"    // a working base: read only
	RoleTest    Role = "test"    // a base people test in
	RoleData    Role = "data"    // a local copy of prod's data
	RoleDev     Role = "dev"     // a build base: configuration only
	RoleScratch Role = "scratch" // made and removed by one itself
)

// Roles lists them, for people.
var Roles = []string{string(RoleProd), string(RoleTest), string(RoleDev), string(RoleData), string(RoleScratch)}

// Check says that r is none of them; "" is a role nobody stated.
func (r Role) Check() error {
	if r == "" || slices.Contains(Roles, string(r)) {
		return nil
	}
	return fmt.Errorf("неизвестная роль %q (%s)", string(r), strings.Join(Roles, ", "))
}

// Base is a resolved base: everything a command needs to reach it.
type Base struct {
	Name     string // as the user named it, or derived
	File     string // a file base: its folder
	Server   string // a server base: the cluster
	Ref      string // and its name there
	CF       string // a .cf standing for a base (read only): it is unpacked into a scratch base
	User     string
	Password Secret
	Role     Role
	Stated   bool   // the settings name the role; else it is of the conventions, or none
	Platform string // "" = the default
	Project  string // the project the base belongs to, "" if none

	CheckModes []string
	Source     string // where the description came from, for "base show"
	Agent      *Agent // read through an agent on its server; nil: here

	Instead string // the data base this one stands in for: the project has none
	Skipped string // the folder of a base of that name in Home that is not the project's (apart)
	NotOwn  error  // the refusal to take it without -b: by its name it is another project's
}

// Agent is the agent a base is reached through.
type Agent struct {
	Name, URL, Fingerprint string
	Key                    Secret
}

// Connection is the base as a 1C connection string.
func (b *Base) Connection() string {
	switch {
	case b.Agent != nil:
		return "agent:" + b.Agent.Name + " " + b.Agent.URL
	case b.File != "":
		return `File="` + b.File + `";`
	case b.Server != "":
		return `Srvr="` + b.Server + `";Ref="` + b.Ref + `";`
	default:
		return "cf:" + b.CF
	}
}

// Writable fails for a base whose configuration and data must not change.
func (b *Base) Writable(allowProd bool) error {
	switch {
	case b.Agent != nil:
		return Refused("база %s доступна через агента %s: эта команда через агента не работает", b.Name, b.Agent.Name)
	case b.CF != "":
		return Refused("%s это файл .cf, а не база, в него ничего не загружается", b.Name)
	case b.Role == RoleProd && !allowProd:
		return Refused("база %s рабочая (role: prod), напрямую one ее не меняет: конфигурацию доставляет one push", b.Name)
	}
	return b.Unstated()
}

// Unstated is the refusal to change a server base whose role nobody stated,
// as it may be prod; nil for others.
func (b *Base) Unstated() error {
	if b.Server == "" || b.Role != "" {
		return nil
	}
	return Refused("база %s серверная, а ее роль не указана (может быть рабочей): "+
		"опишите ее в файле настроек, role: %s", b.Name, strings.Join(Roles[1:], ", "))
}

// Secret is a password by reference: env:NAME, file:PATH, or a value read
// from a project's .env.
type Secret struct {
	ref   string
	value string
	set   bool
}

// SecretRef makes a secret from env:NAME or file:PATH.
func SecretRef(ref string) Secret { return Secret{ref: ref} }

// IsSecretRef reports whether s is a reference env:NAME or file:PATH, not
// the secret itself.
func IsSecretRef(s string) bool {
	return strings.HasPrefix(s, "env:") || strings.HasPrefix(s, "file:")
}

// CheckRef says why s is not a reference one takes on this machine, nil when
// it is. The value is not repeated: it may be the secret itself.
func CheckRef(s string) error {
	switch {
	case IsSecretRef(s):
		return nil
	case strings.HasPrefix(s, "secret:"):
		return errors.New("secret:ИМЯ бывает только в agent.yaml на сервере с агентом, здесь env:ИМЯ или file:ПУТЬ")
	}
	return errors.New("нужна ссылка env:ИМЯ или file:ПУТЬ, а не само значение")
}

// secretValue makes a secret from a value already read.
func secretValue(origin, v string) Secret {
	return Secret{ref: origin, value: v, set: true}
}

// Value reads the password; "" when there is none.
func (s Secret) Value() (string, error) {
	switch {
	case s.set:
		return s.value, nil
	case s.ref == "":
		return "", nil
	case strings.HasPrefix(s.ref, "env:"):
		name := strings.TrimPrefix(s.ref, "env:")
		v, ok := os.LookupEnv(name)
		if !ok {
			return "", fmt.Errorf("пароль: нет переменной окружения %s", name)
		}
		return v, nil
	case strings.HasPrefix(s.ref, "file:"):
		return fileSecret(strings.TrimPrefix(s.ref, "file:"))
	}
	return "", fmt.Errorf("пароль: непонятная ссылка %q", s.ref)
}

func fileSecret(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("пароль: %w", err)
	}
	return DecodeSecret(data, "файл "+path)
}

// DecodeSecret reads a password or a key as people write one on Windows:
// UTF-8 with a BOM or without (Notepad, Set-Content -Encoding utf8) or UTF-16
// with one (> and Out-File of PowerShell 5.1), a line end and spaces after
// it. An empty one is an error, not a login without a password; so is text
// that is not UTF-8 (Set-Content without -Encoding writes the ANSI code
// page), which 1C would only answer "не идентифицирован" to. from is where
// the data comes from, for the errors.
func DecodeSecret(data []byte, from string) (string, error) {
	var s string
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		s = string(data[3:])
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}), bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		if len(data)%2 != 0 {
			return "", fmt.Errorf("пароль: %s в UTF-16 обрезан", from)
		}
		order := binary.ByteOrder(binary.LittleEndian)
		if data[0] == 0xFE {
			order = binary.BigEndian
		}
		units := make([]uint16, 0, len(data)/2-1)
		for i := 2; i < len(data); i += 2 {
			units = append(units, order.Uint16(data[i:]))
		}
		s = string(utf16.Decode(units))
	default:
		s = string(data)
	}
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("пароль: %s не в UTF-8, сохраните его в UTF-8 "+
			"(Блокнот: Сохранить как, UTF-8; PowerShell: Set-Content -Encoding utf8)", from)
	}
	s = strings.TrimRight(s, " \t\r\n")
	if s == "" {
		return "", fmt.Errorf("пароль: %s пуст", from)
	}
	return s, nil
}

// String names where the password comes from, never the password.
func (s Secret) String() string {
	if s.ref == "" && !s.set {
		return "нет"
	}
	return s.ref
}

// Errors a caller tells apart by errors.Is: the exit code of one depends
// on them.
var (
	ErrNotFound = errors.New("не найдено")
	ErrRefused  = errors.New("отказ")     // a precondition does not hold
	ErrUnset    = errors.New("не задано") // a setting the command needs (Need)

	// ErrUnnamed is an ErrNotFound: no base is named, and the folder has none.
	ErrUnnamed = fmt.Errorf("база не указана: %w", ErrNotFound)
)

// kindError is an error of a kind: it says only its message, and errors.Is
// finds its kind.
type kindError struct{ kind, err error }

func (e *kindError) Error() string   { return e.err.Error() }
func (e *kindError) Unwrap() []error { return []error{e.kind, e.err} }

// NotFound is an error of ErrNotFound: no such base, project or file.
func NotFound(format string, args ...any) error {
	return &kindError{ErrNotFound, fmt.Errorf(format, args...)}
}

// Refused is an error of ErrRefused: a precondition does not hold.
func Refused(format string, args ...any) error {
	return &kindError{ErrRefused, fmt.Errorf(format, args...)}
}

// Kind is what a command does to a base, and so which base of a project it
// takes when none is named.
type Kind int

// The kinds of work on a base.
const (
	KindDev  Kind = iota // configuration work: X-one
	KindData             // data: X, or X-one when there is no X
	KindProd             // comparison with prod: X-prod
)

// Resolve finds the base a command works on. name is what -b said: a name
// from the configuration, a connection string (File=...; Srvr=...;Ref=...),
// a .cf file, the folder of a file base or base@folder (copyOf). With name ""
// it is the base of the project dir belongs to that fits kind; for data the
// project's own base when it has no copy with data, and Instead says so.
func (c *Config) Resolve(name, dir string, kind Kind) (*Base, error) {
	if name == "" {
		p, err := c.FindProject(dir)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, &kindError{ErrUnnamed, errors.New("база не указана, а текущий каталог не в проекте: " +
				"назовите базу, словом или флагом -b (one base check shop, one query -b shop), или перейдите в каталог " +
				"проекта (git с XML-выгрузкой конфигурации)")}
		}
		if kind != KindData || c.HasData(p) {
			return c.BaseOf(p, kind)
		}
		b, err := c.BaseOf(p, KindDev)
		if err != nil {
			return nil, err
		}
		b.Instead = p.Data
		if copied := filepath.Join(c.Home, p.Data); c.apart(p) && isFileBase(copied) {
			b.Skipped = copied
		}
		return b, nil
	}
	folder := IsFolder(name)
	switch {
	case !folder && strings.Contains(name, "="):
		return c.parseConnection(name)
	case strings.EqualFold(filepath.Ext(name), ".cf"):
		abs, err := filepath.Abs(name)
		if err != nil {
			return nil, err
		}
		return &Base{Name: filepath.Base(name), CF: abs, Role: RoleScratch, Source: "файл .cf"}, nil
	}
	if spec, ok := c.Bases[strings.ToLower(name)]; ok {
		return c.fromSpec(name, spec)
	}
	if src, dir, ok := CutCopy(name); ok {
		return c.copyOf(src, dir, kind)
	}
	if folder && isFileBase(name) {
		return c.Folder(name)
	}
	if strings.ContainsAny(name, `\/:`) {
		return nil, NotFound("нет базы %s", name)
	}
	for _, n := range slices.Sorted(maps.Keys(c.Projects)) {
		if s := c.Projects[n]; s == nil || name != s.Dev && name != s.Data {
			continue
		}
		if p := c.Project(n); p != nil {
			if name == p.Dev {
				return c.BaseOf(p, KindDev)
			}
			return c.BaseOf(p, KindData)
		}
	}
	proj, kind := strings.TrimSuffix(name, "-one"), KindData
	switch {
	case strings.HasSuffix(name, "-one"):
		kind = KindDev
	case strings.HasSuffix(name, "-prod"):
		proj, kind = strings.TrimSuffix(name, "-prod"), KindProd
	}
	p := c.Project(proj)
	if p == nil || p.BaseName(kind) != name {
		p = &Project{Name: proj, Dev: name, Data: name, Prod: name}
		if c.Conf != "" {
			p.Dir = filepath.Join(c.Conf, proj)
		}
	}
	return c.BaseOf(p, kind)
}

// HasData reports whether the project has a data base besides its own: one
// the configuration names or describes, there or not, or a file base in Home,
// unless the project keeps its own base elsewhere.
func (c *Config) HasData(p *Project) bool {
	return p.dataSet || c.Bases[strings.ToLower(p.Data)] != nil ||
		c.Home != "" && isFileBase(filepath.Join(c.Home, p.Data)) && !c.apart(p)
}

// NoBase is the error of a file base that is not there. When the project
// still has the base under its old name, X-dev, it says what to do: one
// does not take that base by itself.
func (c *Config) NoBase(b *Base) error {
	if old := c.oldDev(b); old != "" {
		return NotFound("нет базы %s в %s; %s", b.Name, b.File, old)
	}
	how := "какие есть: one ls"
	if b.Role == RoleDev && b.Project != "" {
		by := c.CreateBy(b)
		if strings.Contains(by, " ") {
			by = "'" + by + "'"
		}
		how = "создать: one base create " + by + "; " + how
	}
	return NotFound("нет базы %s в %s; %s", b.Name, b.File, how)
}

// CreateBy is what one base create makes the file base b by: its name, or the
// folder when the name means another base.
func (c *Config) CreateBy(b *Base) string {
	if named, err := c.Resolve(b.Name, ".", KindDev); err != nil || named.File != b.File {
		return b.File
	}
	return b.Name
}

// oldDev is what to do with the base X-dev when b is the X-one the
// conventions give project X and only X-dev is there; "" otherwise.
func (c *Config) oldDev(b *Base) string {
	proj := b.Project
	byRule := conventional(proj, "").Dev
	if s := c.Projects[proj]; proj == "" || b.Name != byRule || s != nil && s.Dev != "" ||
		c.Home != "" && !samePath(b.File, filepath.Join(c.Home, byRule)) {
		return ""
	}
	old := proj + "-dev"
	name := fmt.Sprintf("или назовите ее в %s: projects.%s.dev: %s", c.where(), proj, old)
	if c.Bases[strings.ToLower(old)] != nil {
		return fmt.Sprintf("есть %s, описанная в настройках, так раньше называлась база проекта: "+
			"переименуйте bases.%s в bases.%s %s", old, old, byRule, name)
	}
	if c.Home != "" && isFileBase(filepath.Join(c.Home, old)) {
		return fmt.Sprintf("есть %s, так раньше называлась база проекта: "+
			"переименуйте каталог в %s %s", filepath.Join(c.Home, old), byRule, name)
	}
	return ""
}

// CutCopy parts base@folder; ok is false for another name.
func CutCopy(name string) (src, dir string, ok bool) {
	src, dir, ok = strings.Cut(name, "@")
	return src, dir, ok && src != "" && !strings.ContainsAny(src, `\/:`)
}

// IsFolder reports whether name is a path, there or not, and not a connection
// string or base@folder: those have their = or @ before the path.
func IsFolder(name string) bool {
	head := name
	if i := strings.IndexAny(name, "=@"); i >= 0 {
		head = name[:i]
	}
	return strings.ContainsAny(head, `\/`)
}

// Folder is the file base in the folder dir, there or not.
func (c *Config) Folder(dir string) (*Base, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return c.placed(&Base{Name: filepath.Base(abs), File: abs, Source: "каталог файловой базы"})
}

// placed is the base b, named by its place: the one the settings describe
// there, with its role and account, or that of a project by the conventions.
// An account b has already stays.
func (c *Config) placed(b *Base) (*Base, error) {
	name, spec := c.describedAt(b)
	var found *Base
	var err error
	switch {
	case spec != nil:
		direct := *spec
		direct.Agent = "" // its place was named, not its agent
		if found, err = c.fromSpec(name, &direct); err != nil {
			return nil, err
		}
	case b.File != "":
		found, err = c.Resolve(filepath.Base(b.File), ".", KindDev)
		if err != nil || found.File == "" || !samePath(found.File, b.File) { // only the name is alike
			return b, nil
		}
	default:
		return b, nil
	}
	if b.User != "" {
		found.User, found.Password = b.User, b.Password
	}
	return found, nil
}

// describedAt is what the settings say of the base in the place of b, whatever
// its name there; nil when nothing.
func (c *Config) describedAt(b *Base) (name string, spec *BaseSpec) {
	for _, n := range slices.Sorted(maps.Keys(c.Bases)) {
		// Described twice, a prod base is one.
		if s := c.Bases[n]; s != nil && b.At(s.File, s.Server, s.Ref) && (spec == nil || s.Role == RoleProd) {
			name, spec = n, s
		}
	}
	return name, spec
}

// At reports whether b is in the folder file or is ref on the server.
func (b *Base) At(file, server, ref string) bool {
	if b.File != "" || file != "" {
		return b.File != "" && file != "" && samePath(b.File, file)
	}
	host := func(server string) string { // with the port it has by default
		return strings.TrimSuffix(strings.ToLower(server), ":1541")
	}
	return b.Server != "" && host(server) == host(b.Server) && strings.EqualFold(ref, b.Ref)
}

// Same reports whether b and o are one base.
func (b *Base) Same(o *Base) bool { return b.At(o.File, o.Server, o.Ref) }

// copyOf is base@folder: the folder of a file base, as -b <folder> takes
// it, with the user and the password of the base src. A copy of a base
// keeps its users, and the folder alone has no account to open it with.
func (c *Config) copyOf(src, dir string, kind Kind) (*Base, error) {
	from, err := c.Resolve(src, ".", kind)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if !isFileBase(abs) {
		return nil, NotFound("%s: в %s нет файловой базы (1Cv8.1CD)", src+"@"+dir, abs)
	}
	return c.placed(&Base{
		Name: filepath.Base(abs), File: abs, User: from.User, Password: from.Password,
		Platform: from.Platform, Source: "каталог файловой базы, учетная запись " + from.Name,
	})
}

// BaseOf is the base of project p of that kind, there or not: as the
// configuration describes it, or by the conventions. X-one and X are file
// bases in Home, X-one takes what the project's .env says; X-prod must be
// described.
func (c *Config) BaseOf(p *Project, kind Kind) (*Base, error) {
	name := p.BaseName(kind)
	if spec, ok := c.Bases[strings.ToLower(name)]; ok {
		b, err := c.fromSpec(name, spec)
		if err != nil {
			return nil, err
		}
		if b.Project == "" {
			b.Project = p.Name
		}
		if len(b.CheckModes) == 0 {
			b.CheckModes = p.CheckModes
		}
		return b, nil
	}
	if kind == KindProd {
		return nil, NotFound("база %s не описана в %s: рабочие базы задаются только явно",
			name, c.where())
	}
	b := &Base{Name: name, Project: p.Name, Role: RoleData}
	if c.Home != "" {
		b.File, b.Source = filepath.Join(c.Home, name), "соглашение: файловая база в "+c.Home
	}
	if kind == KindDev {
		b.Role = RoleDev
		c.applyEnv(p, b)
	}
	if b.File == "" && b.Server == "" {
		env := ""
		if kind == KindDev {
			env = ", ONE_IB_PATH в .env проекта"
		}
		old := c.oldDev(b)
		if old != "" {
			old = "; " + old
		}
		return nil, &kindError{ErrUnset, fmt.Errorf("база %s: не задан home (каталог файловых баз проектов): "+
			"назовите другую базу, опишите %s в bases%s или задайте home: ONE_HOME или home в %s%s",
			name, name, env, c.where(), old)}
	}
	// Another name in the settings may be of this very base: its role is told there.
	if _, spec := c.describedAt(b); spec != nil && spec.Role != "" {
		b.Role, b.Stated = spec.Role, true
	}
	b.CheckModes = p.CheckModes
	if !p.envBase() { // a person who names a base in .env means it, another's or not
		b.NotOwn = c.notOwn(p, b)
	}
	return b, nil
}

// fromSpec is the base a description gives. A base through an agent that
// is not described yet fails here, not at loading: one agent connect must
// still run to describe it.
func (c *Config) fromSpec(name string, s *BaseSpec) (*Base, error) {
	if s == nil {
		return nil, fmt.Errorf("база %s: пустое описание", name)
	}
	b := &Base{
		Name: name, File: s.File, Server: s.Server, Ref: s.Ref, User: s.User,
		Password: SecretRef(s.Password), Role: s.Role, Stated: s.Role != "", Platform: s.Platform,
		Project: s.Project, CheckModes: s.CheckModes, Source: c.where(),
	}
	if s.File == "" && s.Server == "" && s.CF != "" {
		cf, err := c.ProdCF(s.CF)
		if err != nil {
			return nil, fmt.Errorf("база %s: %w", name, err)
		}
		b.CF = cf
	}
	if s.Agent != "" {
		a := c.Agents[s.Agent]
		if a == nil {
			return nil, NotFound("база %s: агент %s не описан в agents: one agent connect %s https://сервер:3230",
				name, s.Agent, s.Agent)
		}
		b.Agent = &Agent{Name: s.Agent, URL: a.URL, Fingerprint: a.Fingerprint, Key: SecretRef(a.Key)}
	}
	return b, nil
}

// ProdCF is the path of a prod .cf as the file names it: a path as it is, a
// bare name in prod-dir.
func (c *Config) ProdCF(cf string) (string, error) {
	if filepath.IsAbs(cf) {
		return cf, nil
	}
	dir, err := c.Need("prod-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, cf), nil
}

func (c *Config) where() string {
	if c.File == "" {
		return "файле настроек"
	}
	return c.File
}

// parseConnection reads a connection string: File="..."; or Srvr="...";Ref="...".
func (c *Config) parseConnection(s string) (*Base, error) {
	b := &Base{Name: s, Source: "строка соединения"}
	for part := range strings.SplitSeq(s, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "file":
			b.File = v
		case "srvr":
			b.Server = v
		case "ref":
			b.Ref = v
		case "usr":
			b.User = v
		}
	}
	switch {
	case b.File != "":
		b.Name = filepath.Base(b.File)
	case b.Server != "" && b.Ref != "":
		b.Name = b.Ref
	default:
		return nil, fmt.Errorf("строка соединения %q: нужен File= или Srvr= и Ref=", s)
	}
	return c.placed(b)
}

func isFileBase(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "1Cv8.1CD"))
	return err == nil && !st.IsDir()
}
