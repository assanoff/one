// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
)

// modeText is how the secrets of an agent are kept, for people.
var modeText = map[agent.Mode]string{
	agent.ModeOpen: "без шифрования",
	agent.ModeDisk: "зашифрованы, мастер-пароль на диске",
	agent.ModeAsk:  "зашифрованы, мастер-пароль спрашивается при запуске",
}

// newPassword asks for a new master password, "" for no encryption, and
// whether to keep it on the disk.
func newPassword(ask asker, what string) (password string, keep bool, err error) {
	question := what + " (Enter: без шифрования): "
	for {
		if password, err = ask(question, true); err != nil || password == "" {
			return "", false, err
		}
		again, err := ask("еще раз: ", true)
		if err != nil {
			return "", false, err
		}
		if again == password {
			break
		}
		question = "не совпали, " + what + " (Enter: без шифрования): "
	}
	every, err := ask.yes("спрашивать его при каждом запуске агента?", false)
	return password, !every, err
}

func newAgentPasswdCmd(a *app) *cobra.Command {
	var dir string
	var reset bool
	c := &cobra.Command{
		Use:   "passwd",
		Short: "Мастер-пароль: смена, включение и снятие шифрования",
		Long: `Спрашивает прежний мастер-пароль, если секреты зашифрованы, новый и спрашивать ли
его при каждом запуске агента. Так меняют и сам пароль, и режим:

  Enter вместо пароля       секреты лежат открытым текстом
  спрашивать при запуске N  пароль остается на диске, в файле .env каталога
                            агента: агент запускается сам
  спрашивать при запуске y  на диске пароля нет, агент ждет человека

--reset нужен, когда пароль забыт: прочитать секреты уже нельзя, поэтому они
стираются, а сертификат HTTPS создается новый. Потом one agent config set спросит
все заново, а на машинах разработчиков нужен one agent connect.`,
		Example: `  one agent passwd
  one agent passwd --reset`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := agent.LoadConfig(dir)
			if err != nil {
				return err
			}
			ask := person(c)
			if ask == nil && !a.preview {
				return config.Refused("one agent passwd задает вопросы: запустите его в терминале")
			}
			if reset {
				return a.resetSecrets(c, ask, cfg)
			}
			return a.changePassword(c, ask, cfg)
		},
	}
	agentDir(c, &dir)
	c.Flags().BoolVar(&reset, "reset", false, "пароль забыт: стереть секреты и начать с новым ключом")
	return c
}

func (a *app) changePassword(c *cobra.Command, ask asker, cfg *agent.Config) error {
	s := cfg.Secrets
	was, err := s.Mode()
	if err != nil {
		return err
	}
	if a.preview {
		say(a, c, "сменить мастер-пароль или режим; сейчас секреты %s", modeText[was])
		return nil
	}
	if err := s.Unlock(ask); err != nil {
		return err
	}
	password, keep, err := newPassword(ask, "новый мастер-пароль")
	if err != nil {
		return err
	}
	if err := s.SetPassword(c.Context(), password, keep); err != nil {
		return err
	}
	now, err := s.Mode()
	if err != nil {
		return err
	}
	say(a, c, "секреты %s", modeText[now])
	if was != agent.ModeOpen || now == agent.ModeOpen {
		return nil
	}
	if _, runs := probe(c.Context(), cfg); runs {
		say(a, c, "перезапустите агента: без мастер-пароля он секретов больше не прочитает")
	}
	var open []string
	for _, r := range cfg.Refs() {
		if strings.HasPrefix(r.Ref, "file:") {
			open = append(open, r.Key)
		}
	}
	if len(open) > 0 {
		say(a, c, "пароли в файлах (file:) остались открытыми: %s", strings.Join(open, ", "))
	}
	return nil
}

func (a *app) resetSecrets(c *cobra.Command, ask asker, cfg *agent.Config) error {
	if a.preview {
		say(a, c, "стереть секреты, создать новый ключ и сертификат")
		return nil
	}
	if err := a.confirm(c, false, "Все секреты агента будут стерты, а сертификат сменится. Продолжить?"); err != nil {
		return err
	}
	password, keep, err := newPassword(ask, "новый мастер-пароль")
	if err != nil {
		return err
	}
	fp, err := cfg.Secrets.Renew(c.Context(), password, keep, agent.CertHosts(cfg.Path(agent.CertFile)))
	if err != nil {
		return err
	}
	say(a, c, "секреты стерты, сертификат новый; дальше: one agent config set спросит все заново, потом "+
		"перезапуск агента и one agent connect на машинах разработчиков")
	return a.printFingerprint(c, cfg.Dir, fp)
}

// printFingerprint prints the certificate of an agent just made.
func (a *app) printFingerprint(c *cobra.Command, dir, fingerprint string) error {
	if a.json {
		return printJSON(c, map[string]string{"dir": dir, "fingerprint": fingerprint})
	}
	_, err := fmt.Fprintln(c.OutOrStdout(), fingerprint)
	return err
}

// initPassword is the master password of a new agent: of the variable, which
// leaves it out of the disk, else a person's.
func initPassword(ask asker) (password string, keep bool, err error) {
	if password = os.Getenv(agent.PasswordEnv); password != "" {
		return password, false, nil
	}
	if ask == nil {
		return "", false, config.Refused("мастер-пароль спросить некого: задайте его в %s или откажитесь от "+
			"шифрования секретов флагом --no-encryption", agent.PasswordEnv)
	}
	return newPassword(ask, "мастер-пароль")
}
