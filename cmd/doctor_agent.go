// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
)

// clusterLimit is how long agent doctor waits for the cluster.
const clusterLimit = 10 * time.Second

// Free space on the disk of the agent's files: a .dt of a working base is
// gigabytes.
const (
	diskLow  = 10 << 30
	diskFull = 1 << 30
)

func newAgentDoctorCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Проверка сервера с агентом",
		Long: `Показывает, что с агентом не так и как исправить; текущее состояние показывает
one agent status. Запускается на сервере, лучше от имени администратора.

Проверяет: agent.yaml (ключи, базы, получатели, ссылки на пароли и секреты, для
зашифрованных спросит мастер-пароль, без него скажет, что они не проверены);
кто читает каталог агента; срок сертификата; порт (слушает ли его сам агент или
занял другой); платформу и COM-коннектор; отвечает ли кластер и есть ли в нем
базы агента (только чтение); место на диске; действующие ключи пользователей.

Строки и код возврата как у one doctor. Ничего не меняет, 1С не запускает, в
базы не входит.`,
		Example: `  one agent doctor
  one agent doctor --agent-dir D:\one-agent --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			d := &checkup{}
			if err := checkServer(c, d, dir); err != nil {
				return err
			}
			return a.printCheckup(c, d)
		},
	}
	agentDir(c, &dir)
	return c
}

// checkServer fails only when a person does not give the master password:
// what is wrong with the server is in d.
func checkServer(c *cobra.Command, d *checkup, dir string) error {
	ctx := c.Context()
	d.ok("one", version())
	cfg, wrong := agent.ReadConfig(dir)
	for _, err := range wrong {
		d.fail(agent.ConfigFile, err.Error(), "")
	}
	if cfg == nil { // nothing to check by
		return nil
	}
	switch err := cfg.Secrets.Unlock(person(c)); {
	case err == nil:
	case errors.Is(err, agent.ErrLocked):
		d.warn("секреты", "не проверены, нужен мастер-пароль", "запустите в терминале или задайте "+agent.PasswordEnv)
	case errors.Is(err, config.ErrRefused), errors.Is(err, context.Canceled):
		return err
	default:
		d.fail(agent.SecretsFile, err.Error(), "")
	}
	if len(wrong) == 0 {
		d.ok(agent.ConfigFile, fmt.Sprintf("%s, баз %d", cfg.Path(agent.ConfigFile), len(cfg.Names())))
	}
	if len(cfg.Names()) == 0 {
		d.warn("базы", "в agent.yaml ни одной: агенту нечего отдавать", "one agent base add")
	}
	checkAccess(d, cfg)
	checkSecrets(d, cfg)
	checkCert(d, cfg)
	checkPort(ctx, d, cfg)
	p, _ := checkPlatform(d, cfg.Platform)
	checkConnector(d, p, len(cfg.Names()) > 0)
	checkCluster(ctx, d, cfg)
	checkDisk(d, cfg)
	checkUsers(d, cfg)
	return nil
}

// checkAccess tells who may read the folder and the secrets in it: a file
// moved there keeps the rights it had.
func checkAccess(d *checkup, cfg *agent.Config) {
	const what = "права на каталог"
	var who []string
	for _, path := range []string{
		cfg.Dir, cfg.Path(agent.SecretsFile), cfg.Path(agent.EnvFile), cfg.Path(agent.SecretsDir), cfg.Path(agent.KeyFile),
	} {
		open, named, err := agent.Access(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			d.fail(what, path+": "+err.Error(), "запустите от имени администратора")
			return
		case len(open) > 0:
			d.fail(what, path+" читают "+strings.Join(open, ", ")+": там пароли и ключ сертификата",
				"оставьте его SYSTEM, администраторам и учетке службы: свойства каталога, вкладка Безопасность")
			return
		}
		if path == cfg.Dir {
			who = named
		}
	}
	d.ok(what, cfg.Dir+": "+strings.Join(who, ", "))
}

// checkSecrets reads every password and secret agent.yaml names, and says
// nothing of it.
func checkSecrets(d *checkup, cfg *agent.Config) {
	const what = "пароли"
	refs := cfg.Refs()
	read := 0
	for _, r := range refs {
		_, err := cfg.Secret(r.Ref)
		switch kind, _, _ := strings.Cut(r.Ref, ":"); {
		case err == nil:
			read++
		case errors.Is(err, agent.ErrLocked): // told once, for all
		case kind == "env":
			d.warn(what, r.Key+": "+err.Error()+" в этом окне; у службы окружение свое", "проще секрет: one agent config set "+r.Key)
		case kind == "file":
			d.fail(what, r.Key+": "+err.Error(), "положите пароль в этот файл или исправьте ссылку")
		default:
			d.fail(what, r.Key+": "+err.Error(), "one agent config set "+r.Key)
		}
	}
	if read == len(refs) {
		d.ok(what, fmt.Sprintf("ссылок %d, все читаются", read))
	}
}

func checkCert(d *checkup, cfg *agent.Config) {
	const what = "сертификат"
	const fix = "новый: one agent init --no-encryption --agent-dir <пустой каталог>, перенесите из него tls сюда, " +
		"перезапустите агента и повторите one agent trust на своих машинах"
	cert, err := agent.ReadCert(cfg.Path(agent.CertFile))
	if err == nil {
		if _, err = cfg.Certificate(); errors.Is(err, agent.ErrLocked) {
			err = nil
		}
	}
	if err != nil {
		d.fail(what, err.Error(), fix)
		return
	}
	until := cert.NotAfter
	date := until.Local().Format("02.01.2006")
	switch {
	case time.Now().After(until):
		d.fail(what, "истек "+date, fix)
	case time.Until(until) < soon:
		d.warn(what, "истекает "+date, fix)
	default:
		d.ok(what, "до "+date)
	}
}

// checkPort tells whether the agent itself is on its port: it answers with
// its own certificate.
func checkPort(ctx context.Context, d *checkup, cfg *agent.Config) {
	what := "порт " + cfg.Listen
	addr, err := localAddr(cfg.Listen)
	if err != nil {
		d.fail(what, err.Error(), "в listen нужен адрес:порт, например "+agent.DefaultListen)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, agentLimit)
	defer cancel()
	h, err := agent.Healthz(ctx, "https://"+addr, nil)
	if err != nil {
		conn, dialErr := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if dialErr != nil {
			d.warn(what, "свободен: агент не работает, служба "+agent.ServiceName+": "+agent.ServiceState(),
				"запустите его: службой one agent install, в этом окне one agent serve")
			return
		}
		_ = conn.Close()
	}
	own, _ := agent.CertFingerprint(cfg.Path(agent.CertFile)) // checkCert has told
	switch {
	case err != nil || !agent.SameFingerprint(own, h.Fingerprint):
		d.fail(what, "занят другой программой или агентом с другим сертификатом",
			"освободите порт или задайте другой в listen; если сертификат сменили, перезапустите агента")
	case h.Version != "" && h.Version != version():
		d.warn(what, "слушает агент версии "+h.Version+", а one здесь "+version(), "перезапустите агента")
	default:
		d.ok(what, "слушает этот агент, служба "+agent.ServiceName+": "+agent.ServiceState())
	}
}

// infobases asks a cluster for its bases; the tests put their own here.
var infobases = func(ctx context.Context, o cluster.Options) (map[string]string, error) {
	return cluster.New(o).Infobases(ctx)
}

// checkCluster asks the server's agent for the names of its bases, as the
// agent does, and looks for those of agent.yaml among them.
func checkCluster(ctx context.Context, d *checkup, cfg *agent.Config) {
	var refs []*agent.Base
	for _, name := range cfg.Names() {
		b := cfg.Bases[name]
		switch {
		case b.Ref != "":
			refs = append(refs, b)
		case b.File != "" && !ib.IsBase(b.File):
			d.fail("база "+name, "нет файловой базы "+b.File, "one agent config set bases."+name+".file КАТАЛОГ")
		case b.File != "":
			d.ok("база "+name, string(b.Role)+", "+b.File)
		}
	}
	const what = "кластер"
	if len(refs) == 0 {
		d.ok(what, "не нужен: серверных баз в agent.yaml нет")
		return
	}
	k := cfg.ClusterOptions()
	if _, err := k.Password(); err != nil {
		d.warn(what, "не проверен: пароль администратора кластера не читается", "")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, clusterLimit)
	defer cancel()
	have, err := infobases(ctx, k)
	if err != nil {
		d.fail(what, k.Agent+": "+err.Error(), "проверьте, что сервер 1С работает, его адрес в cluster.agent, а версия COM-коннектора равна версии сервера")
		return
	}
	d.ok(what, fmt.Sprintf("%s отвечает, баз в нем %d", k.Agent, len(have)))
	for _, b := range refs {
		if _, ok := have[strings.ToLower(b.Ref)]; ok {
			d.ok("база "+b.Name, string(b.Role)+", в кластере "+b.Ref)
		} else {
			d.fail("база "+b.Name, "в кластере нет базы "+b.Ref, "one agent config set bases."+b.Name+".ref ИМЯ")
		}
	}
}

func checkDisk(d *checkup, cfg *agent.Config) {
	const what = "место на диске"
	free, err := agent.DiskFree(cfg.Dir)
	if err != nil {
		d.warn(what, "неизвестно: "+err.Error(), "")
		return
	}
	found := fmt.Sprintf("свободно %.1f ГБ", float64(free)/(1<<30))
	if f, err := agent.FilesUsage(cfg); err == nil {
		found += fmt.Sprintf("; файлов агента %d, %s", f.Count, f.Text)
	}
	const fix = "удалите старые .cf и .dt из files; срок хранения задает limits.keep-files"
	switch {
	case free < diskFull:
		d.fail(what, found, fix)
	case free < diskLow:
		d.warn(what, found, fix)
	default:
		d.ok(what, found)
	}
}

func checkUsers(d *checkup, cfg *agent.Config) {
	const what = "пользователи"
	users, err := agent.OpenUsers(cfg.Path(agent.UsersFile)).List()
	if err != nil {
		d.fail(what, err.Error(), "исправьте "+agent.UsersFile)
		return
	}
	var active, ending []string
	now := time.Now()
	for _, u := range users {
		if !u.Active(now) {
			continue
		}
		active = append(active, u.Name)
		if u.Expires != nil && u.Expires.Sub(now) < soon {
			ending = append(ending, u.Name+" до "+u.Expires.Local().Format("02.01.2006"))
		}
	}
	switch {
	case len(active) == 0:
		d.warn(what, "ни одного действующего ключа: к агенту никто не войдет", "one agent user add <имя>")
	case len(ending) > 0:
		d.warn(what, "скоро кончаются ключи: "+strings.Join(ending, ", "), "one agent user rotate <имя>")
	default:
		d.ok(what, fmt.Sprintf("с действующим ключом %d: %s", len(active), strings.Join(active, ", ")))
	}
}
