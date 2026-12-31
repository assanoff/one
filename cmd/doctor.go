// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/com"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/trace"
)

// agentLimit is how long doctor waits for one agent: they are asked all at
// once, and one that keeps silent holds nobody up.
var agentLimit = 5 * time.Second

// soon is how long before its end a key or a certificate is worth a word.
const soon = 14 * 24 * time.Hour

// How a check of doctor may end.
const (
	statusOK      = "ok"
	statusWarning = "warning" // works, but look at it
	statusError   = "error"   // some command will not work
)

// finding is what one check of doctor came to.
type finding struct {
	Check  string `json:"check"`
	Status string `json:"status"`
	Found  string `json:"found"`
	Fix    string `json:"fix,omitempty"`
}

// checkup gathers what the checks came to, in the order of the report: one
// that fails stops no other. Nothing secret gets there.
type checkup struct{ findings []finding }

func (d *checkup) add(status, check, found, fix string) {
	oneLine := func(s string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(trace.Hide(s), "\n", "; ")), " ")
	}
	found = strings.TrimPrefix(oneLine(found), check+": ")
	d.findings = append(d.findings, finding{check, status, found, oneLine(fix)})
}

func (d *checkup) ok(check, found string) {
	d.add(statusOK, check, found, "")
}

func (d *checkup) warn(check, found, fix string) {
	d.add(statusWarning, check, found, fix)
}

func (d *checkup) fail(check, found, fix string) {
	d.add(statusError, check, found, fix)
}

// printCheckup prints what doctor found, a check a line; errors among it are
// the error of the command.
func (a *app) printCheckup(c *cobra.Command, d *checkup) error {
	if err := c.Context().Err(); err != nil {
		return err // Ctrl-C: the checks after it are not to be believed
	}
	failed := 0
	for _, f := range d.findings {
		if f.Status == statusError {
			failed++
		}
	}
	if a.json {
		if err := printJSON(c, d.findings); err != nil {
			return err
		}
	} else if err := printFindings(c, d.findings); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("ошибок: %d", failed)
	}
	return nil
}

func printFindings(c *cobra.Command, list []finding) error {
	names := map[string]string{statusOK: "в порядке", statusWarning: "внимание", statusError: "ошибка"}
	w := columns(c.OutOrStdout())
	for _, f := range list {
		line := names[f.Status] + "\t" + f.Check + "\t" + f.Found
		if f.Fix != "" {
			line += ". Что делать: " + f.Fix
		}
		_, _ = fmt.Fprintln(w, line)
	}
	return w.Flush()
}

func newDoctorCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Проверка настроек, платформы, баз и агентов",
		Long: `Проверяет готовность этой машины к работе: файл настроек и ключи в нем,
каталоги, платформа, COM-коннектор, git, проекты с их X-one, базы и ссылки на их
пароли, агенты: отвечают ли, тот ли сертификат, действует ли ключ, та же ли
версия и знают ли они описанные здесь базы.

На каждую проверку одна строка: в порядке, внимание (работает, но стоит
проверить) или ошибка (какая-то команда не сработает), что найдено и что
делать. Выполняются все проверки. Если есть ошибка, код 1, иначе
0.

Ничего не меняет, 1С не запускает и в базы не входит. В сеть обращается только к
описанным агентам, ко всем сразу, до 5 с; сетевые каталоги (\\сервер\...) не
проверяет. Пароли и ключи не показывает.

Если на этой машине настроен one agent, проверяет и его: agent.yaml (для
зашифрованных секретов спросит мастер-пароль, без него скажет, что они не
проверены), кто читает его каталог, срок сертификата, слушает ли порт сам агент,
отвечает ли кластер и есть ли в нем базы агента, место на диске, ключи. На
сервере запускайте от имени администратора. Состояние агента показывает
one agent status.`,
		Example: `  one doctor
  one doctor --json
  one doctor --agent-dir D:\one-agent     и агент в этом каталоге`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			d, server := &checkup{}, &checkup{}
			var cfg *agent.Config
			if c.Flags().Changed("agent-dir") || agentHere(dir) {
				var err error
				if cfg, err = readAgent(c, server, dir); err != nil {
					return err
				}
			}
			a.checkMachine(c.Context(), d, cfg)
			if cfg != nil {
				checkServer(c.Context(), server, cfg)
			}
			d.findings = append(d.findings, server.findings...)
			return a.printCheckup(c, d)
		},
	}
	agentDir(c, &dir)
	return c
}

// checkMachine checks what one needs here, and the agent of this machine with
// it: server is nil without one.
func (a *app) checkMachine(ctx context.Context, d *checkup, server *agent.Config) {
	exe, _ := os.Executable()
	d.ok("one", version()+", "+exe)
	a.checkSettings(d)
	a.checkFolders(d)
	bases, _ := a.bases() // the wrong ones have lines of their own
	chosen, needed := checkPlatform(d, "платформа", a.cfg.Platform), slices.ContainsFunc(bases, there)
	if server != nil {
		needed = needed || len(server.Names()) > 0
		if server.Platform != "" && server.Platform != a.cfg.Platform {
			chosen = checkPlatform(d, "платформа агента", server.Platform)
		}
	}
	checkConnector(d, chosen, needed)
	checkGit(ctx, d)
	replies := a.askAgents(ctx)
	projects := a.checkProjects(d)
	a.checkBases(d, projects, replies)
	for _, name := range slices.Sorted(maps.Keys(replies)) {
		d.findings = append(d.findings, replies[name].findings...)
	}
}

func (a *app) checkSettings(d *checkup) {
	const what = "настройки"
	file := a.cfg.File
	switch {
	case a.unread != nil:
		d.fail(what, a.unread.Error(), "исправьте файл, образец в examples/config")
	case file == "":
		d.warn(what, "файла нет: у пользователя нет домашнего каталога", "задайте файл: --config или $ONE_CONFIG")
	case !fileflow.Exists(file) && (a.from == fromFlag || a.from == fromEnv):
		d.fail(what, "нет файла "+file+" ("+a.from+"), с ним работают только doctor и config view",
			"исправьте путь или создайте файл: образец в examples/config")
	case !fileflow.Exists(file):
		d.ok(what, "нет файла "+file+" ("+a.from+"), действуют умолчания")
	default:
		d.ok(what, file+" ("+a.from+")")
	}
	for _, k := range a.unknown {
		d.fail("ключ "+k.Path, fmt.Sprintf("неизвестный, строка %d", k.Line),
			"исправьте или удалите; есть: "+strings.Join(k.Known, ", "))
	}
}

// remote reports whether path is on another machine by its look (\\server\...):
// doctor goes there no more than it goes into a base.
func remote(path string) bool {
	return strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//")
}

func isThere(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func (a *app) checkFolders(d *checkup) {
	for _, key := range []string{"home", "conf", "artifacts", "prod-dir"} {
		dir, err := a.cfg.Need(key)
		shown := dir
		if a.cfg.IsDefault(key) {
			shown += " (по умолчанию)"
		}
		switch {
		case err != nil:
			d.ok(key, "не задан; команда, которой он нужен, скажет, как задать")
		case remote(dir):
			d.ok(key, shown+", сетевой, не проверялся")
		case isDir(dir):
			d.ok(key, shown)
		case a.cfg.IsDefault(key):
			d.ok(key, shown+", еще не создан: создаст первая команда, которая в него пишет")
		default:
			d.fail(key, "нет каталога "+dir, "создайте его или исправьте "+key)
		}
	}
}

// checkPlatform tells which platform is taken by want, and gives it.
func checkPlatform(d *checkup, what, want string) platform.Platform {
	p, err := platform.FindDesigner(want)
	if err != nil {
		d.fail(what, err.Error(), "поставьте платформу с Конфигуратором или исправьте platform; какие есть, покажет one platform")
		return p
	}
	why := "самая новая"
	if want != "" {
		why = "platform: " + want
	}
	var others []string
	for _, i := range platform.Installed(platform.Roots()) {
		if i.Bin != p.Bin && i.Designer() != "" {
			others = append(others, i.Version)
		}
	}
	if len(others) > 0 {
		why += "; есть еще " + strings.Join(others, ", ")
	}
	d.ok(what, fmt.Sprintf("%s (%s), %s", p.Version, why, p.Designer()))
	return p
}

// checkConnector checks the COM connector against the platform taken. needed
// says that there is a base to be read through it.
func checkConnector(d *checkup, p platform.Platform, needed bool) {
	const what = "COM-коннектор"
	fix := "one platform покажет, какие есть и как зарегистрировать"
	if dll := p.Exe("comcntr.dll"); dll != "" {
		fix = `regsvr32 "` + dll + `" в PowerShell от имени администратора`
	}
	dll := platform.Connector(com.ProgID)
	version := platform.ConnectorVersion(dll)
	switch {
	case dll == "" && needed:
		d.fail(what, "не зарегистрирован: query, exec, mcp serve с базами этой машины не работают", fix)
	case dll == "":
		d.warn(what, "не зарегистрирован; для баз через агента он и не нужен", fix)
	case !fileflow.Exists(dll):
		d.fail(what, "зарегистрирован, но файла нет: "+dll, fix)
	case p.Version != "" && version != p.Version:
		d.warn(what, version+", а платформа выбрана "+p.Version,
			fix+"; для серверной базы нужна версия ее сервера")
	default:
		d.ok(what, version+", "+dll)
	}
}

func checkGit(ctx context.Context, d *checkup) {
	v, err := git.Version(ctx)
	if err != nil {
		d.fail("git", err.Error(), "поставьте git и добавьте его в PATH")
		return
	}
	d.ok("git", v)
}

// checkProjects checks the projects of conf and of the settings and returns
// those that are there.
func (a *app) checkProjects(d *checkup) []*config.Project {
	names := map[string]string{} // by the same in lower case
	for name := range a.cfg.Projects {
		names[strings.ToLower(name)] = name
	}
	if !remote(a.cfg.Conf) {
		entries, _ := os.ReadDir(a.cfg.Conf) // no folder: checkFolders has told
		for _, e := range entries {
			key := strings.ToLower(e.Name())
			if names[key] == "" && fileflow.Exists(filepath.Join(a.cfg.Conf, e.Name(), "Configuration.xml")) {
				names[key] = e.Name()
			}
		}
	}
	var ps []*config.Project
	for _, name := range slices.Sorted(maps.Values(names)) {
		what, p := "проект "+name, a.cfg.Project(name)
		switch {
		case p == nil:
			d.fail(what, "не сказано, где он", "задайте projects."+name+".dir или conf")
			continue
		case remote(p.Dir):
			d.ok(what, p.Dir+", сетевой, не проверялся")
			continue
		case !fileflow.Exists(filepath.Join(p.Dir, "Configuration.xml")):
			d.fail(what, "нет выгрузки конфигурации (Configuration.xml) в "+p.Dir,
				"исправьте projects."+name+".dir или разверните из прода: one init "+name)
			continue
		case !isThere(filepath.Join(p.Dir, ".git")): // a folder, or a file in a worktree
			d.fail(what, "не репозиторий git: "+p.Dir, `git -C "`+p.Dir+`" init`)
		case p.EnvErr != nil:
			d.fail(what, "не читается .env: "+p.EnvErr.Error(), "исправьте права или сам файл")
		default:
			d.ok(what, p.Dir+", база "+p.Dev)
		}
		ps = append(ps, p)
	}
	return ps
}

// checkBases checks the bases of the settings, then those of the projects by
// the conventions.
func (a *app) checkBases(d *checkup, ps []*config.Project, replies map[string]*agentReply) {
	for _, name := range slices.Sorted(maps.Keys(a.cfg.Bases)) {
		what := "база " + name
		if err := a.cfg.Bases[name].Check(); err != nil {
			d.fail(what, err.Error(), "исправьте bases."+name)
			continue
		}
		b, err := a.cfg.Resolve(name, ".", config.KindDev)
		if err != nil {
			d.fail(what, err.Error(), "исправьте bases."+name)
			continue
		}
		a.checkBase(d, b, replies)
	}
	for _, p := range ps {
		kinds := []config.Kind{config.KindDev}
		if a.cfg.HasData(p) {
			kinds = append(kinds, config.KindData)
		}
		for _, kind := range kinds {
			name := p.BaseName(kind)
			if _, described := a.cfg.Bases[strings.ToLower(name)]; described {
				continue
			}
			if b, err := a.cfg.BaseOf(p, kind); err != nil {
				d.fail("база "+name, err.Error(), "")
			} else {
				a.checkBase(d, b, replies)
			}
		}
	}
}

// checkBase checks a base without entering it: is it there, can its password
// be read, is there the platform it asks for, does its agent know it.
func (a *app) checkBase(d *checkup, b *config.Base, replies map[string]*agentReply) {
	what := "база " + b.Name
	if b.Agent != nil {
		checkRemoteBase(d, b, replies[b.Agent.Name])
		return
	}
	before := len(d.findings)
	where := b.Connection()
	switch {
	case remote(b.File) || remote(b.CF):
		where += ", сетевой каталог, не проверялся"
	case b.CF != "":
		if !fileflow.Exists(b.CF) {
			d.fail(what, "нет файла "+b.CF, "исправьте cf")
		}
	case b.File != "" && !ib.IsBase(b.File):
		fix := "исправьте file"
		if b.Role == config.RoleDev {
			fix = "one base create " + b.Name + " или исправьте file"
		}
		d.fail(what, "нет файловой базы "+b.File+" ("+b.Source+")", fix)
	case b.Unstated() != nil:
		d.warn(what, "серверная, а роль не указана: может быть рабочей, и one ее не меняет",
			"добавьте role: "+strings.Join(config.Roles, ", "))
	case b.Server != "":
		where += ", на сервере, doctor к ней не подключается"
	}
	if _, err := b.Password.Value(); err != nil {
		d.fail(what, err.Error(), "задайте пароль там, где он назван, или исправьте password")
	}
	if b.Platform != "" {
		if _, err := platform.FindDesigner(b.Platform); err != nil {
			d.fail(what, err.Error(), "поставьте эту версию или исправьте platform базы")
		}
	}
	if len(d.findings) == before {
		role := "роль не указана"
		if b.Role != "" {
			role = string(b.Role)
		}
		d.ok(what, role+", "+where)
	}
}

// checkRemoteBase checks a base of an agent by what the agent has said.
func checkRemoteBase(d *checkup, b *config.Base, r *agentReply) {
	what, ag := "база "+b.Name, b.Agent.Name
	switch {
	case r == nil || !r.asked:
		d.warn(what, "не проверена: агент "+ag+" не ответил или не принял ключ", "сначала исправьте агента "+ag)
	case !slices.ContainsFunc(r.bases, func(n string) bool { return strings.EqualFold(n, b.Name) }):
		d.fail(what, "агент "+ag+" ее не отдает: ее нет в agent.yaml на сервере или у ключа нет на нее права",
			"какие есть, покажет one ls --agent "+ag)
	default:
		d.ok(what, string(b.Role)+", через агента "+ag)
	}
}

// agentReply is what the checks of one agent came to.
type agentReply struct {
	checkup
	asked bool     // it took the key: bases are all it gives by it
	bases []string // by name
}

// askAgents checks the agents of the settings, all at once.
func (a *app) askAgents(ctx context.Context) map[string]*agentReply {
	replies := map[string]*agentReply{}
	var wg sync.WaitGroup
	for name, s := range a.cfg.Agents {
		r := &agentReply{}
		replies[name] = r
		wg.Go(func() { r.ask(ctx, name, s) })
	}
	wg.Wait()
	return replies
}

// ask checks one agent. The key goes only to the certificate that is known.
func (r *agentReply) ask(ctx context.Context, name string, s *config.AgentSpec) {
	what := "агент " + name
	if err := s.Check(); err != nil {
		r.fail(what, err.Error(), "one agent connect "+name+" https://сервер:3230")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, agentLimit)
	defer cancel()
	h, err := agent.Healthz(ctx, s.URL, nil)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		r.fail(what, fmt.Sprintf("%s не ответил за %s", s.URL, agentLimit), "проверьте сеть, VPN, порт в брандмауэре, а на сервере запустите one doctor")
		return
	case err != nil:
		r.fail(what, "не отвечает: "+err.Error(), "проверьте на сервере, работает ли он и открыт ли порт: one doctor")
		return
	case !agent.SameFingerprint(s.Fingerprint, h.Fingerprint):
		r.fail(what, s.URL+": сертификат не тот, его отпечаток "+h.Fingerprint+"; ключ не послан",
			"сверьте с one agent status на сервере; если сертификат сменили, выполните one agent connect "+name+" "+s.URL)
		return
	case h.Status == http.StatusForbidden:
		r.fail(what, s.URL+" отвечает, но адрес этой машины не в его allow-from", "добавьте сеть в agent.yaml на сервере")
		return
	case h.Status != http.StatusOK:
		r.fail(what, fmt.Sprintf("%s: /healthz ответил %d", s.URL, h.Status), "запустите на сервере one doctor")
		return
	case h.Version != version():
		r.warn(what, s.URL+", отпечаток тот; версия "+h.Version+", а one здесь "+version(),
			"обновите one на той стороне, где он старше")
	default:
		r.ok(what, s.URL+", отпечаток тот, версия "+h.Version)
	}
	r.checkKey(ctx, name, s)
}

func (r *agentReply) checkKey(ctx context.Context, name string, s *config.AgentSpec) {
	what := "ключ агента " + name
	cl, err := agentClient(&config.Agent{Name: name, URL: s.URL, Fingerprint: s.Fingerprint, Key: config.SecretRef(s.Key)})
	if err != nil {
		r.fail(what, err.Error(), "положите выданный ключ в "+s.Key)
		return
	}
	info, err := cl.Info(ctx)
	switch {
	case errors.Is(err, config.ErrRefused):
		r.fail(what, err.Error(), "новый ключ выдает one agent key rotate <имя> на сервере")
		return
	case err != nil:
		r.fail(what, "не проверен: "+err.Error(), "")
		return
	}
	r.asked, r.bases = true, info.Bases
	if info.Me == nil {
		r.ok(what, "действует")
		return
	}
	found := fmt.Sprintf("действует: %s, права %s, баз %d", info.Me.Name, strings.Join(info.Me.Scopes, ","), len(info.Bases))
	if e := info.Me.Expires; e != nil {
		found += ", до " + e.Local().Format("02.01.2006")
		if time.Until(*e) < soon {
			r.warn(what, found, "новый ключ выдает one agent key rotate "+info.Me.Name+" на сервере")
			return
		}
	}
	r.ok(what, found)
}
