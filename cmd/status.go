// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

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
	Synced  bool     `json:"synced"`         // the base has the working tree
	Full    string   `json:"full,omitempty"` // why the next deploy loads everything
	Objects []string `json:"objects"`        // what the next deploy loads
}

type prodStatus struct {
	Checked bool           `json:"checked"` // one pull has run
	Stale   bool           `json:"stale"`   // the prod .cf changed since
	Report  *prod.Report   `json:"report,omitempty"`
	Counts  map[string]int `json:"counts,omitempty"`
}

func newStatusCmd(a *app) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "status [--all | <проект>...]",
		Short: "Что с проектами: git, X-dev = рабочее дерево, прод = HEAD",
		Long: `Для каждого проекта: коммит HEAD и незакоммиченные изменения; какие файлы
изменились после прошлой загрузки в X-dev (по времени файлов: что меняли в
базе мимо one, видит one deploy — он выгружает базу и сверяет); итог
последней сверки с продом (one pull) и не обновился ли с тех пор .cf прода.
Ничего не запускает и не меняет.
Без проектов — проект текущего каталога, вне проекта — все.`,
		Example: `  one status                  текущий проект или все
  one status shop crm
  one status --all --json`,
		ValidArgsFunction: a.complete(a.projectNames),
		RunE: func(c *cobra.Command, names []string) error {
			ps, err := a.projects(names, all, true)
			if err != nil {
				return err
			}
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

	dev, err := a.cfg.BaseOf(cp, config.KindDev)
	if err != nil {
		return s, err
	}
	p := &project.Project{Root: cp.Dir, Name: cp.Name, Base: dev}
	pl, err := p.Plan(false)
	if err != nil {
		return s, err
	}
	s.Dev = devStatus{Base: dev.Name, Synced: pl.Empty(), Full: pl.Full, Objects: pl.Objects}
	if s.Dev.Objects == nil {
		s.Dev.Objects = []string{}
	}

	r, err := prod.LastReport(cp.Dir)
	if err != nil {
		return s, nil // never compared
	}
	s.Prod = prodStatus{Checked: true, Report: r, Counts: map[string]int{
		"prod": len(r.Prod), "old": len(r.Old), "conflicts": len(r.Conflicts),
		"ours": len(r.Ours), "noise": len(r.Noise),
	}}
	if src, err := a.source(cp); err == nil {
		s.Prod.Stale = staleSnapshot(cp.Dir, src.Path)
	}
	return s, nil
}

// staleSnapshot reports whether the prod .cf changed after the snapshot the
// last comparison was made from.
func staleSnapshot(root, cf string) bool {
	st, err := os.Stat(cf)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(root, ".one", "prod", "cf.stat"))
	if err != nil {
		return true // made by one-prod: unknown, compare again
	}
	f := strings.Fields(string(data))
	if len(f) != 2 {
		return true
	}
	size, _ := strconv.ParseInt(f[0], 10, 64)
	ns, _ := strconv.ParseInt(f[1], 10, 64)
	return size != st.Size() || !time.Unix(0, ns).Equal(st.ModTime())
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
	case s.Dev.Synced:
		_, _ = fmt.Fprintf(w, "    %s = рабочее дерево (по времени файлов; мимо one — увидит one deploy)\n", s.Dev.Base)
	case s.Dev.Full != "":
		_, _ = fmt.Fprintf(w, "    %s: %s — one deploy сверит базу с рабочим деревом\n", s.Dev.Base, s.Dev.Full)
	default:
		_, _ = fmt.Fprintf(w, "    %s: загрузить объектов %d (one deploy): %s\n",
			s.Dev.Base, len(s.Dev.Objects), strings.Join(s.Dev.Objects, ", "))
	}
	r := s.Prod.Report
	switch {
	case !s.Prod.Checked:
		_, _ = fmt.Fprintln(w, "    прод: не сверялся (one pull)")
	case r.Same():
		_, _ = fmt.Fprintf(w, "    прод (%s) = %s\n", r.CFDate, strings.Fields(r.Base)[0])
	default:
		var parts []string
		for _, kv := range []struct {
			n    int
			name string
		}{
			{len(r.Prod), "на проде"},
			{len(r.Old), "старая версия"},
			{len(r.Conflicts), "конфликт"},
			{len(r.Ours), "у нас"},
		} {
			if kv.n > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", kv.name, kv.n))
			}
		}
		_, _ = fmt.Fprintf(w, "    прод (%s): файлов — %s (one pull)\n", r.CFDate, strings.Join(parts, ", "))
	}
	if s.Prod.Stale {
		_, _ = fmt.Fprintln(w, "    .cf прода новее сверки: one pull")
	}
}
