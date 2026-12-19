// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

// job ties a prod .cf to its project and the project's bases.
func (a *app) job(c *cobra.Command, cp *config.Project, src prod.Source) (*prod.Job, error) {
	dev, err := a.cfg.BaseOf(cp, config.KindDev)
	if err != nil {
		return nil, err
	}
	data, err := a.cfg.BaseOf(cp, config.KindData)
	if err != nil {
		return nil, err
	}
	p := &project.Project{
		Root: cp.Dir, Name: cp.Name, Base: dev, Out: a.progress(c), Preview: a.preview,
		CheckModes: dev.CheckModes,
	}
	if p.Runner, err = a.runner(c, dev, p.LogDir()); err != nil {
		return nil, err
	}
	if p.Conn, err = conn(dev); err != nil {
		return nil, err
	}
	return &prod.Job{Src: src, P: p, Data: data.File}, nil
}

// source is the prod .cf of a project: cf of the project in the file, or
// <name>.cf in prod-dir.
func (a *app) source(cp *config.Project) (prod.Source, error) {
	if cp.CF != "" {
		path, err := a.cfg.ProdCF(cp.CF)
		if err != nil {
			return prod.Source{}, err
		}
		return prod.Source{Path: path, Project: cp.Name}, nil
	}
	dir, err := a.cfg.Need("prod-dir")
	if err != nil {
		return prod.Source{}, err
	}
	return prod.Find(dir, cp.Name)
}

// projects are the projects named, or all of them, or the one of the
// current folder; fallback says what to take when none of these is given.
func (a *app) projects(names []string, all, fallbackAll bool) ([]*config.Project, error) {
	if !all && len(names) == 0 {
		cp, err := a.cfg.FindProject(".")
		if err != nil {
			return nil, err
		}
		if cp != nil {
			return []*config.Project{cp}, nil
		}
		if !fallbackAll {
			return nil, usageError{errors.New("укажите проекты или --all (текущий каталог не в проекте)")}
		}
		all = true
	}
	if all {
		conf, err := a.cfg.Need("conf")
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(conf)
		if err != nil {
			return nil, config.NotFound("%v", err)
		}
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(conf, e.Name(), "Configuration.xml")); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	var ps []*config.Project
	for _, n := range names {
		cp := a.cfg.Project(n)
		if cp == nil {
			where := "ни в conf, ни в projects"
			if a.cfg.Conf != "" {
				where = "в " + a.cfg.Conf
			}
			return nil, config.NotFound("нет проекта %s %s — развернуть его из прода: one init %s", n, where, n)
		}
		ps = append(ps, cp)
	}
	return ps, nil
}

func newInitCmd(a *app) *cobra.Command {
	var noCommit bool
	c := &cobra.Command{
		Use:   "init <проект>...",
		Short: "Разворачивает проекты из .cf прода: X-dev, X, <conf>\\X, первый коммит",
		Long: `.cf прода проекта X — cf проекта X в файле настроек (путь или имя в
prod-dir), иначе X.cf в prod-dir (--prod-dir, ONE_PROD_DIR или prod-dir в
файле настроек). Проект создаётся в <conf>\X, базы — в <home>. Для каждого:

  1. файловые базы X-dev и X, если их нет;
  2. .cf прода копируется в <conf>\X\.one\prod и загружается в X-dev
     (из .cf, не из XML: права ролей не расширяются), обновляется БД;
  3. X — копия только что развёрнутой X-dev, пустая база под копию данных
     прода; существующая X не трогается никогда;
  4. git init, .gitignore, .gitattributes, полная выгрузка X-dev;
  5. первый коммит «init: prod <дата> (<файл>.cf)», если не --no-commit.

Прерванная инициализация продолжается с того места, где остановилась; после
--no-commit повторный запуск делает только коммит. Проект, где уже есть
коммиты, init не трогает: сверка с продом — one pull.`,
		Example: `  one init shop crm                      развернуть shop и crm из shop.cf и crm.cf
  one init shop --prod-dir C:\1C\prod    .cf прода из этого каталога
  one init --no-commit shop              всё, кроме коммита
  one init -n shop                       что будет сделано`,
		Args:              args(cobra.MinimumNArgs(1)),
		ValidArgsFunction: a.completeProd,
		RunE: func(c *cobra.Command, names []string) error {
			var errs []error
			for _, n := range names {
				errs = append(errs, a.initOne(c, n, noCommit))
			}
			return errors.Join(errs...)
		},
	}
	c.Flags().BoolVar(&noCommit, "no-commit", false, "всё, кроме коммита (закоммитит повторный запуск)")
	prodDirFlag(c)
	return c
}

// prodDirFlag is --prod-dir of a command that reads the prod .cf; setup
// binds it to the key prod-dir.
func prodDirFlag(c *cobra.Command) {
	c.Flags().String("prod-dir", "", "каталог .cf рабочих баз (ONE_PROD_DIR, prod-dir в файле настроек)")
}

func (a *app) initOne(c *cobra.Command, name string, noCommit bool) error {
	cp, err := a.cfg.NewProject(strings.TrimSuffix(name, ".cf"))
	if err != nil {
		return err
	}
	src, err := a.source(cp)
	if err != nil {
		return fmt.Errorf("%s: %w", cp.Name, err)
	}
	if git.IsRepo(cp.Dir) {
		if head, err := git.Open(cp.Dir).Head(c.Context()); err != nil || head != "" {
			if err != nil {
				return err
			}
			return config.Refused("%s уже развёрнут (%s) — сверка с продом: one pull %s",
				cp.Name, cp.Dir, cp.Name)
		}
	}
	j, err := a.job(c, cp, src)
	if err != nil {
		return err
	}
	j.NoCommit = noCommit
	unlock, err := j.P.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := prod.Init(c.Context(), j); err != nil {
		return fmt.Errorf("%s: %w", cp.Name, err)
	}
	return nil
}

func newPullCmd(a *app) *cobra.Command {
	var apply, all bool
	c := &cobra.Command{
		Use:   "pull [--all | <проект>...]",
		Short: "Сверяет проекты с продом; --apply переносит правки прода в рабочее дерево",
		Long: `.cf прода (prod-dir) грузится в отдельную базу .one\prod\base, выгружается
в .one\prod\files и сравнивается с git. Находится коммит, ближе всего к
проду (последний выпущенный), и отличия делятся на:

  на проде, нет в git        правка прода;
  старая версия              файл прода равен прежней версии из git: наша
                             правка на проде пропала, .cf надо выпустить заново;
  конфликт                   правили и у нас, и на проде;
  у нас, ещё не на проде     коммиты после выпущенного;
  порядок строк и отступы    так платформа пишет .cf, это не правка.

Патч правок прода — .one\prod\prod.diff. Если .cf не менялся с прошлой
сверки, сверка идёт по прошлой выгрузке. С -n отчёт есть только тогда: он
читает прошлую выгрузку и ничего не пишет; --apply -n показывает шаги.

--apply переносит правки прода в рабочее дерево и в X-dev, без коммита:
его делаете вы после git diff. Только при чистом дереве и без конфликтов.
Без проектов — проект текущего каталога.`,
		Example: `  one pull                    сверить текущий проект с продом
  one pull --all --json       все проекты, отчёт в JSON
  one pull --apply shop       перенести правки прода shop в рабочее дерево`,
		ValidArgsFunction: a.completeProjects,
		RunE: func(c *cobra.Command, names []string) error {
			ps, err := a.projects(names, all, false)
			if err != nil {
				return err
			}
			reports := []*prod.Report{}
			var errs []error
			for _, cp := range ps {
				r, err := a.pullOne(c, cp, apply)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", cp.Name, err))
				}
				if r != nil {
					reports = append(reports, r)
					if !a.json {
						printReport(c.OutOrStdout(), r, prod.Prod)
					}
				}
			}
			if a.json {
				if err := printJSON(c, reports); err != nil {
					return err
				}
			}
			return errors.Join(errs...)
		},
	}
	c.Flags().BoolVar(&apply, "apply", false, "перенести правки прода в рабочее дерево и X-dev (без коммита)")
	c.Flags().BoolVar(&all, "all", false, "все проекты")
	prodDirFlag(c)
	return c
}

func (a *app) pullOne(c *cobra.Command, cp *config.Project, apply bool) (*prod.Report, error) {
	head := ""
	if git.IsRepo(cp.Dir) {
		var err error
		if head, err = git.Open(cp.Dir).Head(c.Context()); err != nil {
			return nil, err
		}
	}
	if head == "" {
		return nil, config.Refused("в %s нет коммитов — развернуть: one init %s", cp.Dir, cp.Name)
	}
	src, err := a.source(cp)
	if err != nil {
		return nil, err
	}
	j, err := a.job(c, cp, src)
	if err != nil {
		return nil, err
	}
	unlock, err := j.P.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return prod.Pull(c.Context(), j, apply)
}

// printReport prints a report of a comparison with git; s names what the
// .cf is of: prod, a base after a push, a release.
func printReport(w io.Writer, r *prod.Report, s prod.Subject) {
	if r.BaseIsHead {
		_, _ = fmt.Fprintf(w, "%s: %s (%s, %s) ближе всего к HEAD: %s\n", r.Project, s.Name, r.CF, r.CFDate, r.Base)
	} else {
		_, _ = fmt.Fprintf(w, "%s: %s (%s, %s) ближе всего к %s — коммитов после него ещё нет %s\n",
			r.Project, s.Name, r.CF, r.CFDate, r.Base, s.In)
	}
	if r.Same() {
		if len(r.Noise) > 0 {
			_, _ = fmt.Fprintf(w, "    отличий нет (кроме порядка строк и отступов, файлов: %d)\n", len(r.Noise))
		} else {
			_, _ = fmt.Fprintln(w, "    отличий нет")
		}
		return
	}
	printObjects(w, s.In+", нет в git", r.Prod)
	if len(r.Old) > 0 {
		_, _ = fmt.Fprintf(w, "    %s СТАРАЯ версия — наша правка там пропала (файлов: %d):\n", s.In, len(r.Old))
		for _, o := range r.Old {
			_, _ = fmt.Fprintf(w, "      %s — как в %s\n", o.Path, o.Commit)
		}
	}
	printObjects(w, "конфликт: правили и у нас, и "+s.In, r.Conflicts)
	printObjects(w, "у нас, ещё нет "+s.In, r.Ours)
	printObjects(w, "только порядок строк и отступы", r.Noise)
	if r.Diff != "" {
		_, _ = fmt.Fprintf(w, "    патч отличий %s от git: %s\n", s.Of, r.Diff)
	}
}

// printObjects lists files as metadata objects (Catalogs/X) with counts.
func printObjects(w io.Writer, title string, files []string) {
	if len(files) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "    %s (файлов: %d):\n", title, len(files))
	counts := map[string]int{}
	for _, f := range files {
		parts := strings.SplitN(f, "/", 3)
		o := parts[0]
		if len(parts) > 1 {
			o += "/" + parts[1]
		}
		counts[strings.TrimSuffix(o, ".xml")]++
	}
	objs := make([]string, 0, len(counts))
	for o := range counts {
		objs = append(objs, o)
	}
	slices.Sort(objs)
	for _, o := range objs {
		_, _ = fmt.Fprintf(w, "      %s (%d)\n", o, counts[o])
	}
}

// completeProd offers the names of the prod .cf files.
func (a *app) completeProd(c *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	if err := a.setup(c); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	if a.cfg.ProdDir == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	srcs, _ := prod.All(a.cfg.ProdDir)
	names := make([]string, len(srcs))
	for i, s := range srcs {
		names[i] = s.Project
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

// completeProjects offers the names of the projects.
func (a *app) completeProjects(c *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	if err := a.setup(c); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	ps, _ := a.projects(nil, true, true)
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
