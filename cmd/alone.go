// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
)

// alone is one without a command: it tells a person how things are here and
// what comes next. A script gets the whole help, as from a group of commands.
func (a *app) alone(c *cobra.Command) error {
	if a.whom(c) == nil {
		return c.Help()
	}
	cp, err := a.cfg.FindProject(".")
	switch {
	case err != nil:
		return err
	case cp != nil:
		if err := cmp.Or(a.unread, a.wrong); err != nil {
			return err
		}
		return a.showStatus(c, []*config.Project{cp})
	}
	dir, err := filepath.Abs(agentHome())
	if err != nil {
		return err
	}
	if !fileflow.Exists(filepath.Join(dir, agent.ConfigFile)) {
		_, err := fmt.Fprint(c.OutOrStdout(), briefHelp(c.Root()))
		return err
	}
	cfg, err := agent.LoadConfig(dir)
	if err != nil {
		return err
	}
	if err := a.showAgent(c, cfg); err != nil {
		return err
	}
	a.next(c, cfg)
	return nil
}

// briefHelp is the help for one who is neither in a project nor at an agent:
// what is done every day and what to begin with.
func briefHelp(root *cobra.Command) string {
	var b strings.Builder
	line := func(c *cobra.Command) {
		_, _ = fmt.Fprintf(&b, "  %-16s %s\n", c.CommandPath(), c.Short)
	}
	b.WriteString(root.Short + "\n\nКаждый день:\n")
	for _, c := range root.Commands() {
		if c.GroupID == "daily" {
			line(c)
		}
	}
	b.WriteString("\nНачало:\n")
	for _, path := range []string{"init", "agent init", "doctor"} {
		c, _, _ := root.Find(strings.Fields(path))
		line(c)
	}
	b.WriteString("\nВ каталоге проекта one без команды показывает его состояние и следующий шаг.\nВся справка: one -h\n")
	return b.String()
}
