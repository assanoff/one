// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
)

// setUp goes on with an agent that init has just made, up to a running one: by
// the questions of base add, user add and serve. Whatever stops it, Ctrl+C
// too, what is written stays, and the command that comes next is named.
// password is the master one, not to be asked for again.
func (a *app) setUp(c *cobra.Command, ask asker, dir, password string) error {
	start, err := a.askSetUp(c, ask, dir)
	if err == nil && start {
		known := func(string, bool) (string, error) { return password, nil }
		return a.serveWindow(c, known, dir, "")
	}
	if cfg, wrong := agent.LoadConfig(dir); wrong == nil {
		a.next(c, cfg)
	}
	return err
}

// askSetUp adds the bases and the first user, and asks whether to start. A
// base that does not let its users in is no end of it.
func (a *app) askSetUp(c *cobra.Command, ask asker, dir string) (start bool, err error) {
	cfg, err := agent.LoadConfig(dir)
	if err != nil {
		return false, err
	}
	question, ready := "добавить базу сейчас?", true
	for {
		add, err := ask.yes(question, ready)
		if err != nil {
			return false, err
		}
		if !add {
			break
		}
		if cfg, _, err = a.addBase(c, ask, cfg, newBase()); err != nil {
			return false, err
		}
		question, ready = "добавить еще одну?", false
	}
	name, err := askUser(ask, cfg, "кому выдать ключ, имя (Enter: никому)", true)
	if err != nil {
		return false, err
	}
	if name != "" {
		scopes, err := askScopes(ask)
		if err != nil {
			return false, err
		}
		if err := a.addUser(c, cfg, name, scopes, []string{"*"}, nil); err != nil {
			return false, err
		}
		a.sayTrust(c, cfg)
	}
	return ask.yes("запустить агента сейчас?", true)
}

// askUser asks for the name of a new user, "" for none when that will do.
func askUser(ask asker, cfg *agent.Config, question string, none bool) (string, error) {
	users, err := agent.OpenUsers(cfg.Path(agent.UsersFile)).List()
	if err != nil {
		return "", err
	}
	return ask.until(question, "", func(name string) error {
		if name == "" && none {
			return nil
		}
		if slices.ContainsFunc(users, func(u *agent.User) bool { return u.Name == name }) {
			return fmt.Errorf("пользователь %s уже есть", name)
		}
		return agent.CheckName("пользователя", name)
	})
}

// askScopes asks what a new user may do. To change prod is not among it: that
// is allowed by the flag, on purpose.
func askScopes(ask asker) ([]string, error) {
	scopes, err := ask.choose("что можно", whichOne, agent.ScopeRead, []cobra.Completion{
		agent.ScopeRead + "\tчитать",
		agent.ScopeRead + "," + agent.ScopeAct + "\tчитать и менять, кроме рабочих баз",
	})
	return strings.Split(scopes, ","), err
}
