// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

func newAgentConnectCmd(a *app) *cobra.Command {
	var fingerprint, key string
	var yes bool
	c := &cobra.Command{
		Use:   "connect <имя> <url>",
		Short: "Подключение агента на машине разработчика",
		Long: `Подключает эту машину к агенту: показывает отпечаток его сертификата и, когда вы сверили его с one
agent status на сервере, записывает агента в настройки one. Сам ключ не записывает, только ссылку на
него. Порт, если его нет в адресе, 3230.`,
		Example: `  one agent connect srv1 https://1c.example.com:3230
  one agent connect srv1 https://192.0.2.10:3230 --fingerprint 3F:A2:... --key file:C:\keys\srv1`,
		Args: args(2, 2),
		RunE: func(c *cobra.Command, argv []string) error {
			name, raw := argv[0], argv[1]
			if err := agent.CheckName("агента", name); err != nil {
				return err
			}
			u, err := agentURL(raw)
			if err != nil {
				return usageError{err}
			}
			if key == "" {
				key = "env:ONE_AGENT_KEY_" + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(name))
			}
			if err := config.CheckRef(key); err != nil {
				return usageError{fmt.Errorf("--key: %w", err)}
			}
			got, ver, err := peek(c.Context(), u)
			if err != nil {
				return err
			}
			say(a, c, "агент %s, версия %s", u, ver)
			_, _ = fmt.Fprintf(c.ErrOrStderr(), "отпечаток сертификата: %s\n", got)
			switch {
			case fingerprint != "" && !agent.SameFingerprint(fingerprint, got):
				return config.Refused("отпечаток не тот: у агента %s, а дан %s; не подключайтесь, "+
					"пока не выясните, чей это сертификат", got, fingerprint)
			case fingerprint == "":
				if err := a.confirm(c, yes, "Он совпадает с отпечатком из one agent status на сервере?"); err != nil {
					return err
				}
			}
			if a.preview {
				say(a, c, "записать agents.%s в %s", name, a.short(a.cfg.File))
				return nil
			}
			if err := setAgent(a.cfg.File, name, u.String(), got, key); err != nil {
				return err
			}
			say(a, c, "agents.%s записан в %s", name, a.short(a.cfg.File))
			checkKey(a, c, name, u, got, key)
			return nil
		},
	}
	c.ValidArgsFunction = operands(a.completeAgent)
	f := c.Flags()
	f.StringVar(&fingerprint, "fingerprint", "", "отпечаток: из one agent status, сверка без вопроса")
	f.StringVar(&key, "key", "", "ссылка: env:ИМЯ или file:ПУТЬ ключа, по умолчанию env:ONE_AGENT_KEY_<ИМЯ>")
	f.BoolVarP(&yes, "yes", "y", false, "без вопроса: отпечаток уже сверен")
	return c
}

// agentURL checks the agent's address: https, a host, the port 3230 if
// none.
func agentURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, fmt.Errorf("адрес агента %q: https://сервер[:порт]", raw)
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), strings.TrimPrefix(agent.DefaultListen, ":"))
	}
	return &url.URL{Scheme: "https", Host: u.Host}, nil
}

// peek reads the agent's certificate without trusting it yet, and its
// version from /healthz.
func peek(ctx context.Context, u *url.URL) (fingerprint, version string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	h, err := agent.Healthz(ctx, u.String(), nil)
	switch {
	case err != nil:
		return "", "", fmt.Errorf("агент %s не отвечает: %w", u, err)
	case h.Status == http.StatusForbidden:
		return "", "", config.Refused("агент отвечает, но ваш адрес не в его allow-from: " +
			"добавьте сеть в agent.yaml на сервере")
	case h.Status != http.StatusOK:
		return "", "", fmt.Errorf("агент %s: /healthz ответил %d", u, h.Status)
	}
	return h.Fingerprint, h.Version, nil
}

// checkKey tries the key, if it is there: whose it is and what it may.
func checkKey(a *app, c *cobra.Command, name string, u *url.URL, fingerprint, ref string) {
	key, err := config.SecretRef(ref).Value()
	if err != nil || key == "" {
		say(a, c, "ключа пока нет: положите выданный на сервере ключ в %s", strings.TrimPrefix(ref, "env:"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Context(), 15*time.Second)
	defer cancel()
	info, err := agent.NewClient(name, u.String(), fingerprint, key).Info(ctx)
	switch {
	case errors.Is(err, config.ErrRefused):
		say(a, c, "ключ из %s агент не принял: %v", ref, err)
	case err != nil || info.Me == nil:
		say(a, c, "ключ не проверен: %v", err)
	default:
		say(a, c, "ключ работает: %s, права %s, базы %s", info.Me.Name, strings.Join(info.Me.Scopes, ","),
			strings.Join(info.Bases, ", "))
		say(a, c, "дальше: one ls --agent %s", name)
	}
}

// setAgent writes agents.<name> into the configuration file, keeping the
// rest of it and its comments.
func setAgent(file, name, u, fingerprint, key string) error {
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text, err := editYAML(raw, func(root *yaml.Node) error {
		ag := mapping(mapping(root, "agents"), name)
		ag.Style = 0
		for _, kv := range [][2]string{{"url", u}, {"fingerprint", fingerprint}, {"key", key}} {
			put(ag, kv[0], textNode(kv[1]))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return fileflow.ReplaceBytes(file, text, 0o600)
}

// agentDump has the base's agent save its .cf and downloads it as file:
// the agent's log follows on standard error; Ctrl-C cancels the dump
// there, and nothing of it stays on the agent.
func (a *app) agentDump(c *cobra.Command, b *config.Base, file string, db bool) error {
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	which := platform.MainCfg
	if db {
		which = platform.DBCfg
	}
	_, err = a.agentCF(c, b, cl, which, file)
	if a.preview && err == nil {
		say(a, c, "файл с агента будет записан в %s", a.short(file))
	}
	return err
}
