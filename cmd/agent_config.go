// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
)

func newAgentConfigCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Настройки агента и его пароли",
		Long: `Меняет agent.yaml, не открывая его: комментарии и порядок ключей остаются, а
настройки, с которыми агент не запустился бы, не записываются. Ключ пишут через
точку: limits.rows, bases.shop-prod.role.

Пароли, токены и ключи подписи лежат отдельно, в secrets.yaml, в agent.yaml на них
только ссылки. С мастер-паролем (one agent init, one agent passwd) они
зашифрованы: записать новый можно без него, прочитать нельзя.`,
		Example: `  one agent config view
  one agent config set limits.rows 500
  one agent config set bases.shop-prod.admin.password    спросит пароль`,
	}
	c.AddCommand(newAgentConfigViewCmd(a), newAgentConfigSetCmd(a), newAgentConfigUnsetCmd(a))
	return c
}

// edited is the configuration edit makes of was; it comes with the error too,
// of settings the agent would not start with, unless edit has put right one of
// several mistakes. key is what is changed, for the error. Nothing is written
// yet.
func edited(was *agent.Config, key string, edit func(root *yaml.Node) error) (*agent.Config, error) {
	text, err := editYAML(was.Text, edit)
	if err != nil {
		return nil, err
	}
	now, wrong := agent.ParseConfig(was.Dir, text)
	if _, before := agent.ParseConfig(was.Dir, was.Text); len(wrong) > 0 && len(wrong) >= len(before) {
		return now, config.Refused("%s: agent.yaml не изменен: %s", key,
			strings.TrimPrefix(errors.Join(wrong...).Error(), key+": "))
	}
	return now, nil
}

// save writes what a command has made of was: the secrets by their names and
// agent.yaml. It forgets the secrets nothing refers to any more, says that it
// is done, and that an agent that runs has yet to be started anew.
func (a *app) save(c *cobra.Command, was, now *agent.Config, secrets map[string]string, done string) error {
	file, changed := now.Path(agent.ConfigFile), !bytes.Equal(now.Text, was.Text)
	if changed {
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if !bytes.Equal(text, was.Text) {
			return config.Refused("%s изменился, повторите", agent.ConfigFile)
		}
	}
	if len(secrets) > 0 {
		if err := now.Secrets.Set(c.Context(), secrets); err != nil {
			return err
		}
	}
	if changed {
		if err := fileflow.ReplaceBytes(file, now.Text, 0o600); err != nil {
			return err
		}
	}
	var gone []string
	left := now.Refs()
	for _, r := range was.Refs() {
		name, ok := strings.CutPrefix(r.Ref, agent.SecretRef)
		if ok && !slices.ContainsFunc(left, func(l agent.Ref) bool { return l.Ref == r.Ref }) {
			gone = append(gone, name)
		}
	}
	if len(gone) > 0 {
		if err := now.Secrets.Remove(c.Context(), gone...); err != nil {
			return err
		}
	}
	say(a, c, "%s", done)
	if changed {
		if _, wrong := agent.ParseConfig(now.Dir, now.Text); len(wrong) > 0 {
			say(a, c, "в agent.yaml осталось исправить: %s", errors.Join(wrong...))
		}
		if _, runs := probe(c.Context(), was); runs {
			say(a, c, "агент работает по прежним настройкам: перезапустите его")
			if len(gone) > 0 {
				say(a, c, "до перезапуска ему не хватит стертых секретов: %s", strings.Join(gone, ", "))
			}
		}
	}
	return nil
}

// change edits agent.yaml; plan is what the preview says of it.
func (a *app) change(c *cobra.Command, was *agent.Config, key, plan, done string, edit func(root *yaml.Node) error) error {
	now, err := edited(was, key, edit)
	if err != nil {
		return err
	}
	if a.preview {
		say(a, c, "%s", plan)
		return nil
	}
	return a.save(c, was, now, nil, done)
}

// toChange is the configuration to be changed: one with mistakes too, for the
// change may be what puts them right.
func toChange(dir string) (*agent.Config, error) {
	cfg, wrong := agent.ReadConfig(dir)
	if cfg == nil {
		return nil, errors.Join(wrong...)
	}
	return cfg, nil
}

func newAgentConfigSetCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "set [ключ] [значение]",
		Short: "Запись настройки или пароля",
		Long: `Со значением записывает его в agent.yaml. Значение пишут как в YAML, список:
"[done, failed]". Агент увидит его после перезапуска.

Без значения записывает секрет: пароль, токен, ключ подписи. Команда спрашивает
его, не показывая на экране, из скрипта берет из stdin и кладет в secrets.yaml.
Работающий агент берет новый пароль сразу.

Без ключа спрашивает все секреты, которых не хватает.`,
		Example: `  one agent config set limits.rows 500
  one agent config set bases.shop-prod.admin.password
  Get-Content D:\keys\admin.txt | one agent config set bases.shop-prod.admin.password
  one agent config set`,
		Args: func(c *cobra.Command, argv []string) error {
			if len(argv) > 2 { // not repeated: a password may be among them
				return wrongCall(c, "нужны ключ и значение; значение с пробелами берут в кавычки")
			}
			return nil
		},
		RunE: func(c *cobra.Command, argv []string) error {
			cfg, err := toChange(dir)
			if err != nil {
				return err
			}
			switch len(argv) {
			case 0:
				return a.setMissing(c, cfg)
			case 1:
				return a.setSecret(c, cfg, argv[0])
			}
			key, value := argv[0], argv[1]
			return a.change(c, cfg, key, "записать "+key+": "+value, "записано: "+key, setKey(key, valueNode(value)))
		},
	}
	agentDir(c, &dir)
	c.ValidArgsFunction = operands(completeSettings(&dir, (*agent.Config).Keys))
	return c
}

// setKey is the edit that puts value under key.
func setKey(key string, value *yaml.Node) func(root *yaml.Node) error {
	return func(root *yaml.Node) error {
		in, last := find(root, key, true)
		put(in, last, value)
		return nil
	}
}

// valueNode is a value as YAML has it, or the text itself when it is no YAML
// or YAML would take a part of it for a comment: @shop, #shop, shop #1.
func valueNode(value string) *yaml.Node {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(value), &doc); err != nil || doc.Kind == 0 {
		return textNode(value)
	}
	node := doc.Content[0]
	if doc.HeadComment+doc.FootComment+node.HeadComment+node.LineComment+node.FootComment != "" {
		return textNode(value)
	}
	return node
}

// setSecret asks for the secret under key and writes it, and the reference to
// it when agent.yaml has none.
func (a *app) setSecret(c *cobra.Command, was *agent.Config, key string) (err error) {
	now := was
	name, ok := strings.CutPrefix(was.Ref(key), agent.SecretRef)
	if !ok {
		name = key
		now, err = edited(was, key, setKey(key, textNode(agent.SecretRef+name)))
		if now != nil && now.Ref(key) == "" && slices.Contains(now.Keys(), key) {
			return usageError{fmt.Errorf("%s не секрет, нужно значение: one agent config set %s ЗНАЧЕНИЕ", key, key)}
		}
		if err != nil {
			return err
		}
	}
	if a.preview {
		say(a, c, "спросить %s и записать в secrets.yaml", key)
		return nil
	}
	value, err := askSecret(c, key)
	if err != nil {
		return err
	}
	return a.save(c, was, now, map[string]string{name: value}, "записано: "+key+" в secrets.yaml")
}

// askSecret is what a person types for key, or what comes on standard input.
func askSecret(c *cobra.Command, key string) (string, error) {
	if ask := person(c); ask != nil {
		value, err := ask(key+": ", true)
		if err == nil && value == "" {
			err = usageError{fmt.Errorf("%s: пустое значение не записано", key)}
		}
		return value, err
	}
	if isTerminal(c.InOrStdin()) { // and stderr is not: it would show what is typed
		return "", usageError{fmt.Errorf("%s: не перенаправляйте stderr, вопрос и ввод идут в терминале", key)}
	}
	data, err := io.ReadAll(c.InOrStdin())
	if err != nil {
		return "", err
	}
	value, err := config.DecodeSecret(data, "stdin")
	if err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	return value, nil
}

// missing are the keys that refer to secrets that are not there; the first of
// those that share one.
func missing(cfg *agent.Config) (keys []string, err error) {
	seen := map[string]bool{}
	for _, r := range cfg.Refs() {
		name, ok := strings.CutPrefix(r.Ref, agent.SecretRef)
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		there, err := cfg.Secrets.Has(name)
		if err != nil {
			return nil, err
		}
		if !there {
			keys = append(keys, r.Key)
		}
	}
	return keys, nil
}

func (a *app) setMissing(c *cobra.Command, cfg *agent.Config) error {
	keys, err := missing(cfg)
	if err != nil {
		return err
	}
	switch {
	case len(keys) == 0:
		say(a, c, "все секреты, на которые ссылается agent.yaml, заданы")
		return nil
	case a.preview:
		say(a, c, "спросить и записать в secrets.yaml: %s", strings.Join(keys, ", "))
		return nil
	case person(c) == nil:
		return config.Refused("спросить некого; подайте каждый секрет на stdin своей команды:\n%s", setLines(c, cfg, keys))
	}
	for _, key := range keys {
		if err := a.setSecret(c, cfg, key); err != nil {
			return err
		}
	}
	return nil
}

// setLines are the commands that ask for the secrets under keys.
func setLines(c *cobra.Command, cfg *agent.Config, keys []string) string {
	lines := make([]string, len(keys))
	for i, key := range keys {
		lines[i] = "    " + agentLine(c, cfg.Dir, "config set "+key)
	}
	return strings.Join(lines, "\n")
}

func newAgentConfigUnsetCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "unset <ключ>",
		Short: "Удаление настройки: действует умолчание",
		Long: `Убирает ключ из agent.yaml, а с ним и секрет, если на него больше ничто не
ссылается.`,
		Example: `  one agent config unset limits.rows
  one agent config unset cluster.password`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, argv []string) error {
			was, err := toChange(dir)
			if err != nil {
				return err
			}
			return a.unset(c, was, argv[0])
		},
	}
	agentDir(c, &dir)
	c.ValidArgsFunction = operands(completeSettings(&dir, (*agent.Config).Keys))
	return c
}

// unset takes key out of agent.yaml, with the secrets of its own.
func (a *app) unset(c *cobra.Command, was *agent.Config, key string) error {
	return a.change(c, was, key, "убрать "+key, "убрано: "+key, func(root *yaml.Node) error {
		in, last := find(root, key, false)
		i := index(in, last)
		if i < 0 {
			return config.NotFound("в agent.yaml нет ключа %s: one agent config view", key)
		}
		in.Content = slices.Delete(in.Content, i-1, i+1)
		return nil
	})
}

func newAgentConfigViewCmd(a *app) *cobra.Command {
	var dir string
	var secrets bool
	c := &cobra.Command{
		Use:   "view",
		Short: "Действующие настройки агента",
		Long: `Показывает настройки из agent.yaml вместе с умолчаниями, они отмечены: "по
умолчанию". Вместо паролей и других секретов "задан" или "не задан"; значения
показывает --secrets, для зашифрованных нужен мастер-пароль.

Ошибки в agent.yaml команда называет в stderr и показывает остальное.`,
		Example: `  one agent config view
  one agent config view --secrets`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, wrong := agent.ReadConfig(dir)
			if cfg == nil {
				return errors.Join(wrong...)
			}
			if secrets {
				if err := cfg.Secrets.Unlock(person(c)); err != nil {
					return err
				}
			}
			var view, doc yaml.Node
			if err := errors.Join(view.Encode(cfg), yaml.Unmarshal(cfg.Text, &doc)); err != nil {
				return err
			}
			for _, r := range cfg.Refs() {
				value, err := secretWord(cfg, r.Ref, secrets)
				if err != nil {
					return fmt.Errorf("%s: %w", r.Key, err)
				}
				in, last := find(&view, r.Key, false)
				put(in, last, textNode(value))
			}
			for _, r := range cfg.SecretKeys() {
				if r.Bare() { // a mistake, told below: a password is not shown for it
					in, last := find(&view, r.Key, false)
					put(in, last, textNode("записан открыто, здесь скрыт"))
				}
			}
			_, _ = fmt.Fprintf(a.progress(c), "# %s\n", cfg.Path(agent.ConfigFile))
			if len(wrong) > 0 {
				_, _ = fmt.Fprintln(c.ErrOrStderr(), errors.Join(wrong...))
			}
			if a.json {
				var v map[string]any
				if err := view.Decode(&v); err != nil {
					return err
				}
				return printJSON(c, v)
			}
			if doc.Kind == yaml.DocumentNode {
				markDefaults(&view, doc.Content[0])
			}
			text, err := encodeYAML(&view)
			if err != nil {
				return err
			}
			_, err = c.OutOrStdout().Write(text)
			return err
		},
	}
	agentDir(c, &dir)
	c.Flags().BoolVar(&secrets, "secrets", false, "показать и значения секретов")
	return c
}

// secretWord is what a person sees in the place of a reference: whether the
// secret is there, or its value; file: and env: as they are written.
func secretWord(cfg *agent.Config, ref string, value bool) (string, error) {
	name, ok := strings.CutPrefix(ref, agent.SecretRef)
	if !ok {
		return ref, nil
	}
	there, err := cfg.Secrets.Has(name)
	switch {
	case err != nil:
		return "", err
	case !there:
		return "не задан", nil
	case value:
		return cfg.Secrets.Get(name)
	}
	return "задан", nil
}

// markDefaults marks what the mapping view has and that of the file does not.
func markDefaults(view, file *yaml.Node) {
	for i := 0; i+1 < len(view.Content); i += 2 {
		value, in := view.Content[i+1], &yaml.Node{}
		if j := index(file, view.Content[i].Value); j >= 0 {
			if in = file.Content[j]; value.Kind != yaml.MappingNode {
				continue
			}
		}
		if value.Kind == yaml.MappingNode && len(value.Content) > 0 {
			markDefaults(value, in)
		} else if in.Kind == 0 {
			value.LineComment = "# по умолчанию"
		}
	}
}

// completeSettings offers what words gives of agent.yaml in dir.
func completeSettings(dir *string, words func(*agent.Config) []string) cobra.CompletionFunc {
	return func(_ *cobra.Command, _ []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		cfg, _ := agent.ReadConfig(*dir)
		if cfg == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return begin(slices.Sorted(slices.Values(words(cfg))), typed), cobra.ShellCompDirectiveNoFileComp
	}
}
