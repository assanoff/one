// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
)

func newAgentTrustCmd(a *app) *cobra.Command {
	var fingerprint, key string
	var yes bool
	c := &cobra.Command{
		Use:   "trust <имя> <url>",
		Short: "на вашей машине: сверить отпечаток сертификата агента и записать агента в настройки",
		Long: `trust подключается к агенту, показывает отпечаток его сертификата и, после
сверки с one agent status на сервере (или --fingerprint), пишет в настройки
one agents.<имя>: url, fingerprint и key — ссылку на ключ, не сам ключ. Потом
базы с agent: <имя> читаются через агента.`,
		Example: `  one agent trust srv1 https://1c.example.com:3230
  one agent trust srv1 https://192.0.2.10:3230 --fingerprint 3F:A2:… --key env:ONE_AGENT_KEY_SRV1`,
		Args: args(cobra.ExactArgs(2)),
		RunE: func(c *cobra.Command, argv []string) error {
			name, raw := argv[0], argv[1]
			if err := agentName(name); err != nil {
				return usageError{err}
			}
			u, err := agentURL(raw)
			if err != nil {
				return usageError{err}
			}
			if key == "" {
				key = "env:ONE_AGENT_KEY_" + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(name))
			}
			if !strings.HasPrefix(key, "env:") && !strings.HasPrefix(key, "file:") {
				return usageError{errors.New("--key — ссылка env:ИМЯ или file:ПУТЬ, не сам ключ")}
			}
			got, ver, err := peek(c.Context(), u)
			if err != nil {
				return err
			}
			say(a, c, "агент %s, версия %s", u, ver)
			_, _ = fmt.Fprintf(c.ErrOrStderr(), "отпечаток сертификата: %s\n", got)
			switch {
			case fingerprint != "" && !agent.SameFingerprint(fingerprint, got):
				return config.Refused("отпечаток не тот: у агента %s, а дан %s — не подключайтесь, "+
					"пока не выясните, чей это сертификат", got, fingerprint)
			case fingerprint == "":
				if err := a.confirm(c, yes, "Он совпадает с отпечатком из one agent status на сервере?"); err != nil {
					return err
				}
			}
			if a.preview {
				say(a, c, "записать agents.%s в %s", name, a.cfg.File)
				return nil
			}
			if err := setAgent(a.cfg.File, name, u.String(), got, key); err != nil {
				return err
			}
			say(a, c, "agents.%s записан в %s", name, a.cfg.File)
			checkKey(a, c, u, got, key)
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&fingerprint, "fingerprint", "", "отпечаток из one agent status: сверить без вопроса")
	f.StringVar(&key, "key", "", "ссылка на ключ (по умолчанию env:ONE_AGENT_KEY_<ИМЯ>)")
	f.BoolVarP(&yes, "yes", "y", false, "не спрашивать: отпечаток сверен")
	return c
}

func agentName(name string) error {
	if name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-_.") != "" {
		return fmt.Errorf("имя агента %q: только латинские строчные буквы, цифры, точка, - и _", name)
	}
	return nil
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
	tr := &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // only to show the fingerprint for the person to compare
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+"/healthz", nil)
	if err != nil {
		return "", "", err
	}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return "", "", fmt.Errorf("агент %s не отвечает: %w", u, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return "", "", errors.New("агент не показал сертификат")
	}
	fingerprint = agent.Fingerprint(resp.TLS.PeerCertificates[0].Raw)
	var h struct {
		Version string `json:"version"`
	}
	switch resp.StatusCode {
	case http.StatusOK:
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&h)
	case http.StatusForbidden:
		return "", "", config.Refused("агент отвечает, но ваш адрес не в его allow-from: " +
			"добавьте сеть в agent.yaml на сервере")
	default:
		return "", "", fmt.Errorf("агент %s: /healthz ответил %s", u, resp.Status)
	}
	return fingerprint, h.Version, nil
}

// checkKey tries the key, if it is there: whose it is and what it may.
func checkKey(a *app, c *cobra.Command, u *url.URL, fingerprint, ref string) {
	key, err := config.SecretRef(ref).Value()
	if err != nil || key == "" {
		say(a, c, "ключа пока нет: положите выданный на сервере ключ в %s", strings.TrimPrefix(ref, "env:"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+"/v1/info", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: agent.PinnedTLS(fingerprint)}}
	resp, err := client.Do(req)
	if err != nil {
		say(a, c, "ключ не проверен: %v", err)
		return
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	var info agent.Info
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&info) != nil || info.Me == nil {
		say(a, c, "ключ из %s агент не принял: %s", ref, resp.Status)
		return
	}
	say(a, c, "ключ работает: %s, права %s, базы %s", info.Me.Name, strings.Join(info.Me.Scopes, ","),
		strings.Join(info.Bases, ", "))
}

// setAgent writes agents.<name> into the configuration file, keeping the
// rest of it and its comments.
func setAgent(file, name, u, fingerprint, key string) error {
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: не словарь YAML", file)
	}
	ag := mapping(mapping(root, "agents"), name)
	ag.Style = 0
	for _, kv := range [][2]string{{"url", u}, {"fingerprint", fingerprint}, {"key", key}} {
		set(ag, kv[0], kv[1])
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return fileflow.ReplaceBytes(file, out.Bytes(), 0o600)
}

// mapping is the mapping under key in m, made if missing.
func mapping(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			v := m.Content[i+1]
			if v.Kind != yaml.MappingNode {
				*v = yaml.Node{Kind: yaml.MappingNode}
			}
			return v
		}
	}
	v := &yaml.Node{Kind: yaml.MappingNode}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, v)
	return v
}

// set puts key: value into m.
func set(m *yaml.Node, key, value string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1].Kind, m.Content[i+1].Tag, m.Content[i+1].Value = yaml.ScalarNode, "!!str", value
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
}

// agentDump has the base's agent save its .cf and downloads it as file:
// the agent's log follows on standard error; Ctrl-C cancels the dump
// there.
func (a *app) agentDump(c *cobra.Command, b *config.Base, file string) error {
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	if a.preview {
		say(a, c, "агент %s: cfg.dump базы %s, файл → %s", b.Agent.Name, b.Name, file)
		return nil
	}
	done, err := a.agentOp(c, b, cl, agent.OpRequest{Op: "cfg.dump"})
	if err != nil {
		return err
	}
	if len(done.Files) == 0 {
		return fmt.Errorf("агент %s: выгрузка %s без файла", b.Agent.Name, b.Name)
	}
	say(a, c, "скачиваю %s", done.Files[0])
	return cl.Download(c.Context(), done.Files[0], file)
}
