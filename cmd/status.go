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
	"github.com/assanoff/one/ib"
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
	Next    string     `json:"next,omitempty"` // the command that comes next, "" when there is nothing to do
}

type devStatus struct {
	Base      string   `json:"base"`
	Owner     string   `json:"owner,omitempty"`   // the folder of another project of this name, whose base it is
	Missing   bool     `json:"missing,omitempty"` // no file base there
	create    string   // what one base create makes it by: the name, or the folder when the name means another
	Synced    bool     `json:"synced"`              // the base has the working tree
	Unchecked bool     `json:"unchecked,omitempty"` // its modules have not passed the check after the load
	Full      string   `json:"full,omitempty"`      // why the next load takes everything
	Merge     string   `json:"merge,omitempty"`     // why it goes through a scratch base
	Objects   []string `json:"objects"`             // what the next load takes
}

type prodStatus struct {
	Checked bool           `json:"checked"` // one diff or one pull has run
	Stale   bool           `json:"stale"`   // the prod .cf changed since; unknown through an agent
	Agent   bool           `json:"agent"`   // the prod base is reached through an agent
	Report  *prod.Report   `json:"report,omitempty"`
	Counts  map[string]int `json:"counts,omitempty"`
	none    bool           // no agent and no .cf: nothing to compare with
}

func newStatusCmd(a *app) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "status [--all | <проект>...]",
		Short: "Состояние проектов: git, база X-one, прод",
		Long: `Показывает проекты: git, правки, которых еще нет в X-one, итог последней сверки с продом. Без
аргументов проект текущего каталога, вне проекта все. Последняя строка называет следующую команду.

Ничего не запускает: правку в самой базе увидит one load, прод сверит one diff.`,
		Example: `  one status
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
			return a.showStatus(c, ps)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "все проекты")
	return c
}

// showStatus prints the status of the projects, and of one alone what comes
// next.
func (a *app) showStatus(c *cobra.Command, ps []*config.Project) error {
	list := []projectStatus{}
	for _, cp := range ps {
		s, err := a.status(c, cp)
		if err != nil {
			return fmt.Errorf("%s: %w", cp.Name, err)
		}
		s.Next = nextStep(s)
		if !a.json {
			printStatus(c.OutOrStdout(), s)
		}
		list = append(list, s)
	}
	if a.json {
		return printJSON(c, list)
	}
	if len(list) != 1 || list[0].Next == "" {
		return nil
	}
	where := ""
	if here, err := a.cfg.FindProject("."); err != nil || here == nil || here.Name != ps[0].Name {
		where = " (в каталоге " + ps[0].Dir + ")"
	}
	_, err := fmt.Fprintf(c.OutOrStdout(), "    дальше: %s%s\n", list[0].Next, where)
	return err
}

// sayNext says what comes after a command that has changed the base b of the
// project of the current folder: to update its database, else the next step of
// one status.
func (a *app) sayNext(c *cobra.Command, b *config.Base) {
	cp, err := a.cfg.FindProject(".")
	if err != nil || cp == nil || a.preview || a.json {
		return
	}
	next := ""
	if own, err := a.baseOf(cp, config.KindDev); err == nil && sameBase(own, b) {
		s, err := a.status(c, cp)
		if err != nil {
			return
		}
		next = nextStep(s)
	}
	if next != "one load" && (&project.Project{Root: cp.Dir, Base: b}).DBBehind() {
		next = "one load --update-db"
		if f := c.Flag("base"); f != nil && f.Changed {
			next += " -b " + quoted(f.Value.String())
		}
	}
	if next == "" {
		return
	}
	if c.Flag("dir").Changed {
		next += " (в каталоге " + cp.Dir + ")"
	}
	say(a, c, "дальше: %s", next)
}

// nextStep is the command that comes next for a project, "" when there is
// none: the base first, then git, then prod.
func nextStep(s projectStatus) string {
	r := s.Prod.Report
	switch {
	case s.Dev.Owner != "":
		return "" // the line of the base says what to do
	case s.Dev.Missing:
		return "one base create " + quoted(s.Dev.create)
	case !s.Dev.Synced, s.Dev.Unchecked:
		return "one load"
	case len(s.Dirty) > 0:
		return "git commit"
	case s.Head == "", s.Prod.none:
		return ""
	case !s.Prod.Checked, s.Prod.Stale:
		return "one diff"
	case len(r.Prod)+len(r.Conflicts) > 0:
		return "one pull"
	case !r.Same(), !sameCommit(s.Head, r.Base):
		return "one release"
	}
	return ""
}

// sameCommit compares commits described as "<hash> <date> <subject>": git may
// cut the hash of one to another length in another store.
func sameCommit(a, b string) bool {
	a, _, _ = strings.Cut(a, " ")
	b, _, _ = strings.Cut(b, " ")
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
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
	s.Dev = devStatus{Base: dev.Name, Owner: owner, Synced: pl.Empty(), Unchecked: p.Unchecked(), Full: pl.Full, Merge: pl.Merge, Objects: pl.Objects}
	if s.Dev.Objects == nil {
		s.Dev.Objects = []string{}
	}
	s.Dev.Missing = dev.File != "" && !remote(dev.File) && !ib.IsBase(dev.File)
	s.Dev.create = a.cfg.CreateBy(dev)

	s.Prod.Agent = a.viaAgent(cp)
	src, noFile := a.fileSource(cp)
	s.Prod.none = !s.Prod.Agent && noFile != nil
	r, err := prod.LastReport(cp.Dir)
	if err != nil {
		return s, nil // never compared
	}
	s.Prod = prodStatus{Checked: true, Agent: s.Prod.Agent, none: s.Prod.none, Report: r, Counts: map[string]int{
		"prod": len(r.Prod), "old": len(r.Old), "conflicts": len(r.Conflicts),
		"merged": len(r.Merged), "ours": len(r.Ours), "noise": len(r.Noise),
	}}
	if s.Prod.Agent {
		return s, nil // the base itself has no time to compare with
	}
	if noFile == nil {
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
	case s.Dev.Missing:
		_, _ = fmt.Fprintf(w, "    %s: базы нет\n", s.Dev.Base)
	case s.Dev.Synced && s.Dev.Unchecked:
		_, _ = fmt.Fprintf(w, "    %s = рабочее дерево, но проверка модулей не пройдена, one load проверит снова\n", s.Dev.Base)
	case s.Dev.Synced:
		_, _ = fmt.Fprintf(w, "    %s = рабочее дерево (по времени файлов; правку мимо one увидит one load)\n", s.Dev.Base)
	case s.Dev.Full != "":
		_, _ = fmt.Fprintf(w, "    %s: %s, one load сверит базу с рабочим деревом\n", s.Dev.Base, s.Dev.Full)
	case s.Dev.Merge != "":
		_, _ = fmt.Fprintf(w, "    %s: %s, one load загрузит через служебную базу\n", s.Dev.Base, s.Dev.Merge)
	default:
		_, _ = fmt.Fprintf(w, "    %s: загрузить объектов %d (one load): %s\n",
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
