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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
)

// baseRow is one base of "base list".
type baseRow struct {
	Name       string `json:"name"`
	Role       string `json:"role"`
	Connection string `json:"connection"`
	User       string `json:"user,omitempty"`
	Password   string `json:"password"` // where it comes from, never the value
	Project    string `json:"project,omitempty"`
	Source     string `json:"source"`
	Agent      string `json:"agent,omitempty"`
	Current    bool   `json:"current"` // of the project of the current folder
}

// agentRow is one base of "base list --agent".
type agentRow struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Described bool   `json:"described"`      // in the settings here, with this agent
	Line      string `json:"line,omitempty"` // for bases: of the settings, when it is not
}

// agentFlag is --agent: with a name after = or as the argument that follows,
// or without one.
type agentFlag struct {
	on   bool
	name string
}

func (f *agentFlag) String() string { return f.name }

// Type is bool for the help: the flag may stand alone.
func (f *agentFlag) Type() string { return "bool" }

func (f *agentFlag) Set(s string) error {
	f.on, f.name = s != "false", ""
	if on, err := strconv.ParseBool(s); err != nil || !f.on && on {
		f.name = s
	}
	return nil
}

// newBasesCmd is the list of the bases: one base list and, at the root, one
// ls. path is the call for the examples.
func newBasesCmd(a *app, use, path string, aliases ...string) *cobra.Command {
	var ag agentFlag
	c := &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   "Список баз",
		Long: `Базы из настроек и базы проектов по соглашениям: X-one и копия с данными X,
если она есть. Звездочка у баз проекта, которому принадлежит текущий каталог.
Пароли не показываются, в --json видно, откуда они берутся (env:, file:, .env
проекта). В конвейере нет заголовка и звездочки, поля через табуляцию: имя, роль,
соединение, где описана.

С --agent <имя> печатаются базы, которые отдает агент (ключу нужно право read):
имя, роль и описана ли база в настройках здесь. Для неописанных печатаются
готовые строки в раздел bases:. Если агент в настройках один, имя не нужно.`,
		Example: "  " + path + "\n  " + path + " --json\n  " + path + " --agent srv1     какие базы есть на сервере",
	}
	c.Args = func(c *cobra.Command, argv []string) error {
		most := 0
		if ag.on && ag.name == "" {
			most = 1
		}
		return args(0, most)(c, argv)
	}
	c.RunE = func(c *cobra.Command, argv []string) error {
		if ag.on {
			return a.agentBases(c, strings.Join(append(argv, ag.name), ""))
		}
		return a.listBases(c)
	}
	c.ValidArgsFunction = func(c *cobra.Command, argv []string, typed string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if !ag.on || len(argv) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return a.completeAgent(c, argv, typed)
	}
	c.Flags().Var(&ag, "agent", "базы, которые отдает агент; если агентов несколько, --agent <имя>")
	c.Flags().Lookup("agent").NoOptDefVal = "true"
	_ = c.RegisterFlagCompletionFunc("agent", a.completeAgent)
	return c
}

func (a *app) listBases(c *cobra.Command) error {
	bases, err := a.bases()
	if err != nil {
		return err
	}
	current, err := a.cfg.FindProject(".")
	if err != nil {
		return err
	}
	other := false // the bases by its name are another project's
	if current != nil {
		own, err := a.cfg.BaseOf(current, config.KindDev)
		other = err == nil && own.NotOwn != nil
	}
	rows := make([]baseRow, len(bases))
	for i, b := range bases {
		rows[i] = baseRow{
			Name: b.Name, Role: string(b.Role), Connection: b.Connection(), User: b.User,
			Password: b.Password.String(), Project: b.Project, Source: b.Source,
			Current: current != nil && (b.Project == current.Name ||
				slices.Contains([]string{current.Dev, current.Data, current.Prod}, b.Name)) &&
				(!other || a.cfg.Bases[strings.ToLower(b.Name)] != nil),
		}
		if b.Agent != nil {
			rows[i].Agent = b.Agent.Name
		}
	}
	if a.json {
		return printJSON(c, rows)
	}
	w := columns(c.OutOrStdout())
	table := isTerminal(c.OutOrStdout())
	if table && len(rows) > 0 {
		_, _ = fmt.Fprintln(w, " \tИМЯ\tРОЛЬ\tСОЕДИНЕНИЕ\tГДЕ ОПИСАНА")
	}
	for _, r := range rows {
		if table {
			mark := " "
			if r.Current {
				mark = "*"
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", mark, r.Name, cmp.Or(r.Role, "-"), r.Connection, r.Source)
			continue
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Name, r.Role, r.Connection, r.Source)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if len(rows) == 0 {
		say(a, c, "баз нет: здесь базы проектов (новый проект: one init <проект>) и описанные в bases в %s", a.cfg.File)
	}
	return nil
}

// bases are the bases one works with: those the settings describe, then
// those the projects have by the conventions. The error is of those that
// cannot be told, and the others are there all the same.
func (a *app) bases() ([]*config.Base, error) {
	var bases []*config.Base
	var errs []error
	seen := map[string]bool{}
	add := func(b *config.Base, err error) {
		switch {
		case err != nil:
			errs = append(errs, err)
		case !seen[strings.ToLower(b.Name)]:
			seen[strings.ToLower(b.Name)] = true
			bases = append(bases, b)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.cfg.Bases)) {
		if a.cfg.Bases[name] != nil {
			add(a.cfg.Resolve(name, ".", config.KindDev))
		}
	}
	ps, _ := a.projects(nil, true, "") // no projects folder: only the bases of the settings
	for _, cp := range ps {
		add(a.cfg.BaseOf(cp, config.KindDev))
		if a.cfg.HasData(cp) {
			add(a.cfg.BaseOf(cp, config.KindData))
		}
	}
	return bases, errors.Join(errs...)
}

// agentNamed is the agent of the settings by its name, or the only one when
// there is no name.
func (a *app) agentNamed(name string) (*config.Agent, error) {
	names := slices.Sorted(maps.Keys(a.cfg.Agents))
	switch {
	case len(names) == 0:
		return nil, config.NotFound("агентов в %s нет: one agent trust <имя> https://сервер:3230", a.cfg.File)
	case name == "" && len(names) > 1:
		return nil, usageError{fmt.Errorf("агентов несколько: %s. Укажите, какой: --agent <имя>", strings.Join(names, ", "))}
	case name == "":
		name = names[0]
	}
	s := a.cfg.Agents[strings.ToLower(name)]
	if s == nil {
		return nil, config.NotFound("агент %s не описан в agents (есть: %s)", name, strings.Join(names, ", "))
	}
	return &config.Agent{Name: strings.ToLower(name), URL: s.URL, Fingerprint: s.Fingerprint, Key: config.SecretRef(s.Key)}, nil
}

// agentBases is one base list --agent: the bases the agent itself has.
func (a *app) agentBases(c *cobra.Command, name string) error {
	ag, err := a.agentNamed(name)
	if err != nil {
		return err
	}
	cl, err := agentClient(ag)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Context(), 30*time.Second)
	defer cancel()
	list, err := cl.Bases(ctx)
	if err != nil {
		return err
	}
	rows := make([]agentRow, len(list))
	var lines []string
	for i, b := range list {
		s := a.cfg.Bases[strings.ToLower(b.Name)]
		rows[i] = agentRow{Name: b.Name, Role: b.Role, Described: s != nil && strings.EqualFold(s.Agent, ag.Name)}
		if !rows[i].Described {
			rows[i].Line = fmt.Sprintf("%s: {agent: %s, role: %s}", yamlKey(b.Name), ag.Name, b.Role)
			lines = append(lines, "  "+rows[i].Line)
		}
	}
	if a.json {
		return printJSON(c, rows)
	}
	w := columns(c.OutOrStdout())
	if isTerminal(c.OutOrStdout()) && len(rows) > 0 {
		_, _ = fmt.Fprintln(w, "ИМЯ\tРОЛЬ\tОПИСАНА ЗДЕСЬ")
	}
	for _, r := range rows {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", r.Name, r.Role, yesNo(r.Described))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	switch {
	case len(rows) == 0:
		say(a, c, "агент %s: вашему ключу баз не видно (one agent user list на сервере)", ag.Name)
	case len(lines) > 0:
		say(a, c, "не описаны здесь; строки для bases: в %s\n%s", a.cfg.File, strings.Join(lines, "\n"))
	}
	return nil
}

// yamlKey is a name as a key of a YAML file.
func yamlKey(name string) string {
	if strings.ContainsAny(name, " :#{}[],&*!|>%@`'\"") {
		return strconv.Quote(name)
	}
	return name
}
