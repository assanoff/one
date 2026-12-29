// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

// projectStatus is what status says of one project.
type projectStatus struct {
	Project string     `json:"project"`
	Dir     string     `json:"dir"`
	Head    string     `json:"head"`  // "<hash> <date> <subject>", "" without commits
	Dirty   []string   `json:"dirty"` // git status --porcelain
	Dev     devStatus  `json:"dev"`
	Prod    prodStatus `json:"prod"`
}

type devStatus struct {
	Base    string   `json:"base"`
	Owner   string   `json:"owner,omitempty"` // the folder of another project of this name, whose base it is
	Synced  bool     `json:"synced"`          // the base has the working tree
	Full    string   `json:"full,omitempty"`  // why the next deploy loads everything
	Merge   string   `json:"merge,omitempty"` // why it goes through a scratch base
	Objects []string `json:"objects"`         // what the next deploy loads
}

type prodStatus struct {
	Checked bool           `json:"checked"` // one diff or one pull has run
	Stale   bool           `json:"stale"`   // the prod .cf changed since; unknown through an agent
	Agent   bool           `json:"agent"`   // the prod base is reached through an agent
	Report  *prod.Report   `json:"report,omitempty"`
	Counts  map[string]int `json:"counts,omitempty"`
}

func newStatusCmd(a *app) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "status [--all | <проект>...]",
		Short: "Состояние проектов: git, база X-one, прод",
		Long: `Для каждого проекта: коммит HEAD и незакоммиченные изменения; файлы, измененные
после прошлой загрузки в X-one (по времени файлов: изменения в базе в обход one
находит one deploy, он выгружает базу и сверяет); итог последней сверки с продом
(one diff, one pull или one push до доставки) и не обновился ли с тех пор .cf
прода. Если прод через агента, вместо этого время сверки: к агенту status не
обращается. Ничего не запускает и не меняет. Без аргументов проект текущего
каталога, вне проекта все проекты.`,
		Example: `  one status                  текущий проект или все
  one status shop crm
  one status --all --json`,
		Args:              allOrNamed(&all),
		ValidArgsFunction: a.complete(a.projectNames),
		RunE: func(c *cobra.Command, names []string) error {
			ps, err := a.projects(names, all, "")
			if err != nil {
				return err
			}
			a.sayNoProjects(c, ps)
			list := []projectStatus{}
			for _, cp := range ps {
				s, err := a.status(c, cp)
				if err != nil {
					return fmt.Errorf("%s: %w", cp.Name, err)
				}
				if !a.json {
					printStatus(c.OutOrStdout(), s)
				}
				list = append(list, s)
			}
			if a.json {
				return printJSON(c, list)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&all, "all", false, "все проекты")
	return c
}

func (a *app) status(c *cobra.Command, cp *config.Project) (projectStatus, error) {
	s := projectStatus{Project: cp.Name, Dir: cp.Dir, Dirty: []string{}}
	ctx := c.Context()
	if git.IsRepo(cp.Dir) {
		r := git.Open(cp.Dir)
		head, err := r.Head(ctx)
		if err != nil {
			return s, err
		}
		if head != "" {
			if s.Head, err = r.Describe(ctx, head); err != nil {
				return s, err
			}
		}
		if s.Dirty, err = r.Status(ctx); err != nil {
			return s, err
		}
		if s.Dirty == nil {
			s.Dirty = []string{}
		}
	}

	dev, err := a.baseOf(cp, config.KindDev)
	if err != nil {
		return s, err
	}
	p := &project.Project{Root: cp.Dir, Name: cp.Name, Base: dev}
	pl, err := p.Plan(false)
	if err != nil {
		return s, err
	}
	owner := ""
	if dev.NotOwn != nil {
		owner = a.cfg.Owner(cp)
	}
	s.Dev = devStatus{Base: dev.Name, Owner: owner, Synced: pl.Empty(), Full: pl.Full, Merge: pl.Merge, Objects: pl.Objects}
	if s.Dev.Objects == nil {
		s.Dev.Objects = []string{}
	}

	s.Prod.Agent = a.viaAgent(cp)
	r, err := prod.LastReport(cp.Dir)
	if err != nil {
		return s, nil // never compared
	}
	s.Prod = prodStatus{Checked: true, Agent: s.Prod.Agent, Report: r, Counts: map[string]int{
		"prod": len(r.Prod), "old": len(r.Old), "conflicts": len(r.Conflicts),
		"merged": len(r.Merged), "ours": len(r.Ours), "noise": len(r.Noise),
	}}
	if s.Prod.Agent {
		return s, nil // the base itself has no time to compare with
	}
	if src, err := a.fileSource(cp); err == nil {
		s.Prod.Stale = prod.Stale(cp.Dir, src.Path)
	}
	return s, nil
}

func printStatus(w io.Writer, s projectStatus) {
	head := s.Head
	if head == "" {
		head = "коммитов нет"
	}
	_, _ = fmt.Fprintf(w, "%s  %s\n", s.Project, head)
	if len(s.Dirty) == 0 {
		_, _ = fmt.Fprintln(w, "    git: чисто")
	} else {
		_, _ = fmt.Fprintf(w, "    git: незакоммиченных изменений %d\n", len(s.Dirty))
	}
	switch {
	case s.Dev.Owner != "":
		_, _ = fmt.Fprintf(w, "    %s: база проекта %s, у этого своей нет (ONE_IB_PATH в .env)\n", s.Dev.Base, s.Dev.Owner)
	case s.Dev.Synced:
		_, _ = fmt.Fprintf(w, "    %s = рабочее дерево (по времени файлов; правку мимо one увидит one deploy)\n", s.Dev.Base)
	case s.Dev.Full != "":
		_, _ = fmt.Fprintf(w, "    %s: %s, one deploy сверит базу с рабочим деревом\n", s.Dev.Base, s.Dev.Full)
	case s.Dev.Merge != "":
		_, _ = fmt.Fprintf(w, "    %s: %s, one deploy загрузит через служебную базу\n", s.Dev.Base, s.Dev.Merge)
	default:
		_, _ = fmt.Fprintf(w, "    %s: загрузить объектов %d (one deploy): %s\n",
			s.Dev.Base, len(s.Dev.Objects), strings.Join(s.Dev.Objects, ", "))
	}
	r := s.Prod.Report
	switch {
	case !s.Prod.Checked:
		_, _ = fmt.Fprintln(w, "    прод: не сверялся (one diff)")
	case r.Same():
		_, _ = fmt.Fprintf(w, "    прод (%s) = %s\n", r.CFDate, strings.Fields(r.Base)[0])
	default:
		var parts []string
		edited, deleted := r.Edited()
		for _, kv := range []struct {
			n    int
			name string
		}{
			{len(edited), "на проде"},
			{len(deleted), "удалено на проде"},
			{len(r.Old), "старая версия"},
			{len(r.Conflicts), "конфликт"},
			{len(r.Merged), "правки уже в git"},
			{len(r.Ours), "у нас"},
		} {
			if kv.n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", kv.name, kv.n))
			}
		}
		_, _ = fmt.Fprintf(w, "    прод (%s), файлов: %s (one diff)\n", r.CFDate, strings.Join(parts, ", "))
	}
	switch {
	case s.Prod.Stale:
		_, _ = fmt.Fprintln(w, "    .cf прода новее сверки: one diff")
	case s.Prod.Agent && s.Prod.Checked:
		with := ""
		if r.Agent == "" {
			with = " с файлом " + r.CF
		}
		_, _ = fmt.Fprintf(w, "    сверка%s: %s; что на проде сейчас, покажет one diff\n", with, r.Checked.Format("02.01.2006 15:04"))
	}
}
