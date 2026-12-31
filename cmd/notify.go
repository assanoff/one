// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
)

func newAgentNotifyCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "notify <получатель>",
		Short: "Пробное оповещение: проверка настройки",
		Long: `Оповещения об итогах операций шлет сам агент; получателей и то, о чем им сообщать,
описывает раздел notify в agent.yaml. Эта команда шлет получателю одно пробное
оповещение (event: test) с этой машины и говорит, принято ли оно. Отборы on, ops
и bases не смотрит, повторов не делает. Агент для этого не нужен: команда читает
agent.yaml сама, и правку проверяют до перезапуска агента. Если секреты
зашифрованы, нужен мастер-пароль. Ссылки env: берутся из окружения этого окна, у
службы оно свое.

Код 0, если получатель принял оповещение, 1, если нет, 4, если такого получателя
нет в agent.yaml.`,
		Example: `  one agent notify ops-chat
  one agent notify ci --json         что было отправлено`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			name := operands[0]
			cfg, err := agent.LoadConfig(dir)
			if err != nil {
				return err
			}
			if r := cfg.Notify[name]; r != nil {
				if a.preview {
					say(a, c, "отправить пробное оповещение %s (%s)", name, r.Type)
					return nil
				}
				if err := cfg.Secrets.Unlock(person(c)); err != nil {
					return err
				}
			}
			n, err := cfg.TestNotify(c.Context(), name, version())
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, n)
			}
			say(a, c, "оповещение %s доставлено: %s", name, n.Text)
			return nil
		},
	}
	agentDir(c, &dir)
	return c
}
