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
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/ib"
)

// clusterLimit is how long doctor waits for the cluster.
const clusterLimit = 10 * time.Second

// Free space on the disk of the agent's files: a .dt of a working base is
// gigabytes.
const (
	diskLow  = 10 << 30
	diskFull = 1 << 30
)

// agentHere reports whether dir is the folder of an agent, be it one this
// user may not read.
func agentHere(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, agent.ConfigFile))
	return !errors.Is(err, fs.ErrNotExist)
}

// readAgent reads the settings of the agent in dir and opens its secrets, nil
// when there is nothing to check by. It fails only when a person leaves the
// question for the master password: what is wrong with the rest is in d.
func readAgent(c *cobra.Command, d *checkup, dir string) (*agent.Config, error) {
	cfg, wrong := agent.ReadConfig(dir)
	for _, err := range wrong {
		if errors.Is(err, fs.ErrPermission) {
			d.warn(agent.ConfigFile, "не проверен: "+err.Error(), "запустите от имени администратора")
			return nil, nil
		}
		d.fail(agent.ConfigFile, err.Error(), "")
	}
	if cfg == nil {
		return nil, nil
	}
	switch err := cfg.Secrets.Unlock(person(c)); {
	case err == nil:
	case errors.Is(err, agent.ErrLocked):
		d.warn("секреты", "не проверены, нужен мастер-пароль", "запустите в терминале или задайте "+agent.PasswordEnv)
	case errors.Is(err, context.Canceled):
		return nil, err
	default:
		d.fail(agent.SecretsFile, err.Error(), "")
	}
	if len(wrong) == 0 {
		d.ok(agent.ConfigFile, fmt.Sprintf("%s, баз %d", cfg.Path(agent.ConfigFile), len(cfg.Names())))
	}
	return cfg, nil
}

// checkServer checks what of the server the agent alone needs.
func checkServer(ctx context.Context, d *checkup, cfg *agent.Config) {
	if len(cfg.Names()) == 0 {
		d.warn("базы агента", "в agent.yaml ни одной: агенту нечего отдавать", "one agent base add")
	}
	checkAccess(d, cfg)
	checkSecrets(d, cfg)
	checkCert(d, cfg)
	checkPort(ctx, d, cfg)
	checkCluster(ctx, d, cfg)
	checkDisk(d, cfg)
	checkKeys(d, cfg)
}

// checkAccess tells who may read the folder and the secrets in it: a file
// moved there keeps the rights it had.
func checkAccess(d *checkup, cfg *agent.Config) {
	const what = "права на каталог агента"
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
	const what = "пароли агента"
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
	const what = "сертификат агента"
	const fix = "новый: one agent init --no-encryption --agent-dir <пустой каталог>, перенесите из него tls сюда, " +
		"перезапустите агента и повторите one agent connect на своих машинах"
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
			d.fail("база агента "+name, "нет файловой базы "+b.File, "one agent config set bases."+name+".file КАТАЛОГ")
		case b.File != "":
			d.ok("база агента "+name, string(b.Role)+", "+b.File)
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
			d.ok("база агента "+b.Name, string(b.Role)+", в кластере "+b.Ref)
		} else {
			d.fail("база агента "+b.Name, "в кластере нет базы "+b.Ref, "one agent config set bases."+b.Name+".ref ИМЯ")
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

func checkKeys(d *checkup, cfg *agent.Config) {
	const what = "ключи агента"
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
		d.warn(what, "ни одного действующего: к агенту никто не войдет", "one agent key add <имя>")
	case len(ending) > 0:
		d.warn(what, "скоро кончаются: "+strings.Join(ending, ", "), "one agent key rotate <имя>")
	default:
		d.ok(what, fmt.Sprintf("действующих %d: %s", len(active), strings.Join(active, ", ")))
	}
}
