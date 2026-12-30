// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/trace"
)

func newAgentBaseCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "base",
		Short: "Базы, которые отдает агент",
		Long: `Агент обслуживает только базы из agent.yaml. Эти команды записывают их туда, а
пароли в secrets.yaml; самих баз 1С они не меняют. Работающий агент увидит новую
базу после перезапуска.`,
		Example: `  one agent base add shop-prod
  one agent base list
  one agent base rm shop-prod`,
	}
	c.AddCommand(newAgentBaseAddCmd(a), newAgentBaseListCmd(a), newAgentBaseRmCmd(a))
	return c
}

// signIn tries the user of a base; the tests put their own here.
var signIn = (*agent.Config).SignIn

// account is one of the two 1C users of a base being added.
type account struct {
	*agent.Account
	of   string // data or admin
	what string // who that is, for the question
}

func accounts(b *agent.Base) []account {
	return []account{
		{&b.Data, "data", "пользователь для чтения данных (-: в базе нет пользователей)"},
		{&b.Admin, "admin", "пользователь Конфигуратора (-: не нужен)"},
	}
}

// key is where agent.yaml has the password.
func (acc account) key(base string) string {
	return "bases." + base + "." + acc.of + ".password"
}

func newAgentBaseAddCmd(a *app) *cobra.Command {
	var dir string
	b := &agent.Base{Data: agent.Account{User: new(string)}, Admin: agent.Account{User: new(string)}}
	c := &cobra.Command{
		Use:   "add [имя]",
		Short: "Добавление базы и паролей к ней",
		Long: `Спрашивает то, чего нет во флагах: базу кластера, роль, двух пользователей 1С и их
пароли. Один пользователь читает данные, другим агент запускает Конфигуратор и
закрывает вход. Записывает базу и проверяет, что оба входят.

В скрипте вопросов нет: недостающее берется по умолчанию, а команды, которыми
задать пароли, печатаются.`,
		Example: `  one agent base add shop-prod
  one agent base add shop-copy --file C:\1C\bases\shop-copy --role data
  one agent base add shop-prod --ref shop --role prod --data-user ro --admin-user admin`,
		Args: args(0, 1),
		RunE: func(c *cobra.Command, argv []string) error {
			was, err := agent.LoadConfig(dir)
			if err != nil {
				return err
			}
			ask := person(c)
			if a.preview {
				ask = nil
			}
			if b.Name = strings.Join(argv, ""); b.Name == "" && ask == nil {
				return wrongCall(c, "нужно имя базы")
			}
			if b.Name != "" {
				if err := newBaseName(was, b.Name); err != nil {
					return err
				}
			}
			if err := b.Role.Check(); err != nil {
				return usageError{err}
			}
			if b.File != "" {
				if b.File, err = filepath.Abs(b.File); err != nil {
					return err
				}
			}
			if ask != nil {
				if err := askBase(c.Context(), ask, was, b); err != nil {
					return err
				}
			}
			if b.File == "" {
				b.Ref = cmp.Or(b.Ref, b.Name)
			}
			b.Role = cmp.Or(b.Role, config.RoleProd)
			secrets := map[string]string{}
			for _, acc := range accounts(b) {
				if err := acc.fill(ask, c.Flags().Changed(acc.of+"-user"), acc.key(b.Name), secrets); err != nil {
					return err
				}
			}
			return a.addBase(c, was, b, secrets)
		},
	}
	agentDir(c, &dir)
	f := c.Flags()
	f.StringVar(&b.Ref, "ref", "", "имя базы в кластере")
	f.StringVar(&b.File, "file", "", "каталог файловой базы вместо --ref")
	f.StringVar((*string)(&b.Role), "role", "", "роль базы: "+strings.Join(config.Roles, ", ")+" (по умолчанию prod)")
	f.StringVar(b.Data.User, "data-user", "ro", "пользователь 1С для чтения данных; пустой: в базе нет пользователей")
	f.StringVar(b.Admin.User, "admin-user", "admin", "пользователь 1С для Конфигуратора; пустой: не нужен")
	exclusive(c, "ref", "file")
	_ = c.MarkFlagDirname("file")
	_ = c.RegisterFlagCompletionFunc("role", cobra.FixedCompletions(config.Roles, cobra.ShellCompDirectiveNoFileComp))
	c.ValidArgsFunction = cobra.NoFileCompletions
	return c
}

// newBaseName says why a base cannot be called name.
func newBaseName(cfg *agent.Config, name string) error {
	if err := agent.CheckName("базы", name); err != nil {
		return err
	}
	if _, ok := cfg.Bases[name]; ok {
		return config.Refused("база %s уже есть: изменить one agent config set bases.%s.<ключ>, убрать one agent base rm %s",
			name, name, name)
	}
	return nil
}

// askBase asks for what b lacks: which base it is, its name, its role.
func askBase(ctx context.Context, ask asker, cfg *agent.Config, b *agent.Base) (err error) {
	if b.File == "" && b.Ref == "" {
		if b.Ref, err = askRef(ctx, ask, cfg, b.Name); err != nil {
			return err
		}
	}
	if b.Name == "" {
		free := func(name string) error { return newBaseName(cfg, name) }
		ready := strings.ToLower(cmp.Or(b.Ref, filepath.Base(b.File)))
		if free(ready) != nil {
			ready = ""
		}
		if b.Name, err = ask.until("имя базы у агента", ready, free); err != nil {
			return err
		}
	}
	if b.Role == "" {
		_, err = ask.until("роль, "+strings.Join(config.Roles, " | "), "prod", func(role string) error {
			b.Role = config.Role(role)
			return b.Role.Check()
		})
	}
	return err
}

// askRef asks which base of the cluster it is: by its number in the list or
// by its name, and without a list when the cluster does not give one.
func askRef(ctx context.Context, ask asker, cfg *agent.Config, name string) (ref string, err error) {
	refs := clusterBases(ctx, cfg)
	if len(refs) == 0 {
		return ask.until("имя в кластере", name, nil)
	}
	ready, list := "", make([]string, len(refs))
	for i, r := range refs {
		list[i] = strconv.Itoa(i+1) + " " + r
		// shop-prod is most likely shop, unless there is a shop-prod.
		if low := strings.ToLower(r); (name == low || strings.HasPrefix(name, low+"-")) && len(r) > len(ready) {
			ready = r
		}
	}
	question := "базы кластера: " + strings.Join(list, ", ") + "\nкакая из них, номер или имя"
	_, err = ask.until(question, ready, func(answer string) error {
		for i, r := range refs {
			if strings.EqualFold(answer, r) || answer == strconv.Itoa(i+1) {
				ref = r
				return nil
			}
		}
		return errors.New("такой в кластере нет")
	})
	return ref, err
}

// clusterBases are the names of the bases in the cluster, none when it does
// not tell: the question is then asked without them.
func clusterBases(ctx context.Context, cfg *agent.Config) []string {
	_ = cfg.Secrets.Unlock(nil) // for the password of the cluster, when the master one is on the disk
	ctx, cancel := context.WithTimeout(ctx, clusterLimit)
	defer cancel()
	have, _ := infobases(ctx, cfg.ClusterOptions())
	return slices.Sorted(maps.Values(have))
}

// fill asks for the user, unless it is given in the call, and for the
// password, and refers to it by key.
func (acc account) fill(ask asker, given bool, key string, secrets map[string]string) (err error) {
	if ask != nil && !given {
		if *acc.User, err = ask.until(acc.what, *acc.User, nil); err != nil {
			return err
		}
		if *acc.User == "-" {
			*acc.User = ""
		}
	}
	if *acc.User == "" {
		if acc.of == "admin" { // that of the data says there are no users
			*acc.Account = agent.Account{}
		}
		return nil
	}
	if ask != nil {
		password, err := ask("пароль "+*acc.User+" (Enter: без пароля): ", true)
		if err != nil || password == "" {
			return err
		}
		secrets[key] = password
	}
	acc.Password = agent.SecretRef + key
	return nil
}

// addBase writes the base and the passwords, and tries both users.
func (a *app) addBase(c *cobra.Command, was *agent.Config, b *agent.Base, secrets map[string]string) error {
	now, err := edited(was, "bases."+b.Name, func(root *yaml.Node) error {
		var node yaml.Node
		if err := node.Encode(b); err != nil {
			return err
		}
		put(mapping(root, "bases"), b.Name, &node)
		return nil
	})
	if err != nil {
		return err
	}
	b = now.Bases[b.Name]
	if a.preview {
		say(a, c, "записать базу %s: %s, роль %s, данные читает %s, Конфигуратор запускает %s", b.Name, b.Where(), b.Role,
			cmp.Or(b.Data.Name(), "вход без пользователя"), cmp.Or(b.Admin.Name(), "никто"))
		return nil
	}
	if err := a.save(c, was, now, secrets, "записано: база "+b.Name); err != nil {
		return err
	}
	keys, err := missing(now)
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		say(a, c, "не хватает паролей, задайте каждый:\n%s", setLines(c, now, keys))
	}
	if err := a.tryUsers(c, now, b, secrets); err != nil {
		return err
	}
	a.next(c, now)
	return nil
}

// tryUsers signs in to the base as each user whose password is known.
func (a *app) tryUsers(c *cobra.Command, cfg *agent.Config, b *agent.Base, secrets map[string]string) error {
	failed := false
	for _, acc := range accounts(b) {
		key := acc.key(b.Name)
		if acc.User == nil || acc.Password != "" && secrets[key] == "" {
			continue
		}
		who, fix := *acc.User, "config set "+key
		if who == "" {
			who, fix = "без пользователя", "config set bases."+b.Name+".data.user ИМЯ"
		}
		if err := signIn(cfg, c.Context(), b, *acc.User, secrets[key]); err != nil {
			failed = true
			say(a, c, "%s не входит: %s\n    %s", who, trace.Hide(err.Error()), agentLine(c, cfg.Dir, fix))
			continue
		}
		say(a, c, "%s входит", who)
	}
	if failed {
		return fmt.Errorf("база %s записана, но войти в нее удалось не всем", b.Name)
	}
	return nil
}

// agentBaseRow is a base in base list.
type agentBaseRow struct {
	Name  string      `json:"name"`
	Role  config.Role `json:"role"`
	Where string      `json:"where"`
	Data  accountRow  `json:"data"`
	Admin accountRow  `json:"admin"`
}

// accountRow is a user and whether the password is there, "" for none needed.
type accountRow struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func (r accountRow) String() string {
	switch {
	case r.User == "":
		return "нет"
	case r.Password == "":
		return r.User + ", без пароля"
	}
	return r.User + ", пароль " + r.Password
}

func newAccountRow(cfg *agent.Config, acc agent.Account) (r accountRow, err error) {
	r.User = acc.Name()
	r.Password, err = secretWord(cfg, acc.Password, false)
	return r, err
}

func newAgentBaseListCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "list",
		Short: "Базы агента, роли и есть ли пароли",
		Long: `Показывает базы из agent.yaml: роль, где лежит, пользователи 1С и заданы ли их
пароли.`,
		Example: `  one agent base list
  one agent base list --json`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := agent.LoadConfig(dir)
			if err != nil {
				return err
			}
			rows := []agentBaseRow{}
			for _, name := range cfg.Names() {
				b := cfg.Bases[name]
				row := agentBaseRow{Name: name, Role: b.Role, Where: b.Where()}
				if row.Data, err = newAccountRow(cfg, b.Data); err != nil {
					return err
				}
				if row.Admin, err = newAccountRow(cfg, b.Admin); err != nil {
					return err
				}
				rows = append(rows, row)
			}
			if a.json {
				return printJSON(c, rows)
			}
			t := columns(c.OutOrStdout())
			_, _ = fmt.Fprintln(t, "БАЗА\tРОЛЬ\tГДЕ\tЧИТАЕТ ДАННЫЕ\tКОНФИГУРАТОР")
			for _, r := range rows {
				_, _ = fmt.Fprintf(t, "%s\t%s\t%s\t%s\t%s\n", r.Name, r.Role, r.Where, r.Data, r.Admin)
			}
			return t.Flush()
		},
	}
	agentDir(c, &dir)
	return c
}

func newAgentBaseRmCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "rm <имя>",
		Short: "Удаление базы из настроек агента",
		Long:  `Убирает базу из agent.yaml вместе с ее паролями. Сама база 1С остается, как была.`,
		Example: `  one agent base rm shop-old
  one agent base rm shop-old -n    что будет сделано`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, argv []string) error {
			was, err := toChange(dir)
			if err != nil {
				return err
			}
			if _, ok := was.Bases[argv[0]]; !ok {
				return config.NotFound("нет базы %s: one agent base list", argv[0])
			}
			return a.unset(c, was, "bases."+argv[0])
		},
	}
	agentDir(c, &dir)
	c.ValidArgsFunction = operands(completeSettings(&dir, (*agent.Config).Names))
	return c
}
