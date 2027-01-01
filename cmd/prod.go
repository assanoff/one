// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

// job ties a prod .cf to its project and the project's base.
func (a *app) job(c *cobra.Command, cp *config.Project, src prod.Source) (*prod.Job, error) {
	dev, err := a.baseOf(cp, config.KindDev)
	if err != nil {
		return nil, err
	}
	p, err := a.newProject(c, dev, cp.Dir, cp.Name)
	if err != nil {
		return nil, err
	}
	return &prod.Job{Src: src, P: p}, nil
}

// source is where the configuration of the project's prod base comes from:
// the base itself, when it is described with an agent, or a .cf file. Of a
// base with an agent a file is taken only with --prod-dir on the command
// line: it may be old, and nobody would know.
func (a *app) source(c *cobra.Command, cp *config.Project) (prod.Source, error) {
	if c.Flags().Changed("prod-dir") || !a.viaAgent(cp) {
		return a.fileSource(cp)
	}
	b, err := a.baseOf(cp, config.KindProd)
	if err != nil {
		return prod.Source{}, orFile(err)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return prod.Source{}, orFile(err)
	}
	src := a.dumpSource(c, b, cl)
	dump := src.Dump.Fetch
	src.Dump.Fetch = func(ctx context.Context, dst string) (string, error) {
		name, err := dump(ctx, dst)
		return name, orFile(err)
	}
	return src, nil
}

// viaAgent reports whether the prod base of the project is reached through
// an agent.
func (a *app) viaAgent(cp *config.Project) bool {
	b := a.cfg.Bases[strings.ToLower(cp.Prod)]
	return b != nil && b.Agent != ""
}

// dumpSource is the configuration the database of b works by, dumped by its
// agent.
func (a *app) dumpSource(c *cobra.Command, b *config.Base, cl *agent.Client) prod.Source {
	return prod.Source{Dump: &prod.Dump{
		Base: b.Name, Agent: b.Agent.Name,
		Fetch: func(_ context.Context, dst string) (string, error) {
			return a.agentCF(c, b, cl, platform.DBCfg, dst)
		},
	}}
}

// orFile adds to an error of the agent the way to do without it.
func orFile(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w\nбез агента прод берут только явно, из файла .cf: --prod-dir <каталог>. "+
		"Сам one файл не берет: он может быть старым", err)
}

// fileSource is the prod .cf of a project: cf of the project in the
// configuration file, or <name>.cf in prod-dir.
func (a *app) fileSource(cp *config.Project) (prod.Source, error) {
	if cp.CF != "" {
		path, err := a.cfg.ProdCF(cp.CF)
		if err != nil {
			return prod.Source{}, err
		}
		return prod.Source{Path: path}, nil
	}
	dir, err := a.cfg.Need("prod-dir")
	if err != nil {
		return prod.Source{}, err
	}
	return prod.Find(dir, cp.Name)
}

// projectNamed is the project called name, or whose prod base is; nil for
// none.
func (a *app) projectNamed(name string) *config.Project {
	if p := a.cfg.Project(name); p != nil {
		return p
	}
	names := slices.Sorted(maps.Keys(a.cfg.Projects))
	if n, ok := strings.CutSuffix(name, "-prod"); ok {
		names = append(names, n)
	}
	for _, n := range names {
		if p := a.cfg.Project(n); p != nil && strings.EqualFold(p.Prod, name) {
			return p
		}
	}
	return nil
}

// projects are the projects named, by their prod bases too, or all of them, or the one of the current
// folder. Outside of one with none named it is an error of command; "" takes
// them all.
func (a *app) projects(names []string, all bool, command string) ([]*config.Project, error) {
	if !all && len(names) == 0 {
		cp, err := a.cfg.FindProject(".")
		if err != nil {
			return nil, err
		}
		if cp != nil {
			return []*config.Project{cp}, nil
		}
		if command != "" {
			return nil, a.notInProject(command, "назовите проекты (one "+command+" <проект>...), задайте --all")
		}
		all = true
	}
	if all {
		conf, err := a.cfg.Need("conf")
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(conf)
		switch {
		case errors.Is(err, fs.ErrNotExist) && a.cfg.IsDefault("conf"):
			// Nobody has made a project yet: the first one init makes it.
		case errors.Is(err, fs.ErrNotExist):
			return nil, config.NotFound("нет каталога проектов %s: его создаст one init <проект>, "+
				"а если проекты в другом месте, исправьте conf", conf)
		case err != nil:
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
		cp := a.projectNamed(n)
		if cp == nil {
			where := "ни в conf, ни в projects"
			if a.cfg.Conf != "" {
				where = "в " + a.cfg.Conf
			}
			return nil, config.NotFound("нет проекта %s %s; развернуть его из прода: one init %s", n, where, n)
		}
		ps = append(ps, cp)
	}
	return ps, nil
}

// sayNoProjects says that there is nothing to work on, lest the empty answer
// look like a good one. Not with --json, as in standsIn.
func (a *app) sayNoProjects(c *cobra.Command, ps []*config.Project) {
	if len(ps) == 0 && !a.json {
		say(a, c, "проектов в %s нет: новый создает one init <проект>", a.cfg.Conf)
	}
}

func newInitCmd(a *app) *cobra.Command {
	var noCommit bool
	c := &cobra.Command{
		Use:   "init <проект>...",
		Short: "Создание проекта из конфигурации прода",
		Long: `Создает проект <conf>\X и его базу X-one из конфигурации рабочей базы: загружает ее в X-one,
выгружает в файлы и делает первый коммит.

Конфигурацию дает агент, если X-prod описана с agent:, иначе файл X.cf из prod-dir. Прерванное
создание продолжает повторный запуск, проект с коммитами не меняется.`,
		Example: `  one init shop
  one init shop --prod-dir C:\1C\prod    из C:\1C\prod\shop.cf, не через агента
  one init shop -n                       что будет сделано`,
		Args:              args(1, -1),
		ValidArgsFunction: a.complete(a.prodNames),
		RunE: func(c *cobra.Command, names []string) error {
			errs := make([]error, len(names))
			for i, n := range names {
				errs[i] = a.initOne(c, n, noCommit)
			}
			return errors.Join(errs...)
		},
	}
	c.Flags().BoolVar(&noCommit, "no-commit", false, "все, кроме коммита: его сделает повторный запуск")
	prodDirFlag(c)
	return c
}

// prodDirFlag is --prod-dir of a command that reads the prod .cf; setup
// binds it to the key prod-dir. Given, it also says to do without the agent
// (source).
func prodDirFlag(c *cobra.Command) {
	c.Flags().String("prod-dir", "", "каталог: взять .cf рабочей базы из него, а не через агента")
}

func (a *app) initOne(c *cobra.Command, name string, noCommit bool) error {
	cp, err := a.cfg.NewProject(strings.TrimSuffix(name, ".cf"))
	if err != nil {
		return err
	}
	head, err := headOf(c.Context(), cp.Dir)
	if err != nil {
		return err
	}
	if head != "" {
		return config.Refused("%s уже развернут (%s); сверка с продом: one diff %s", cp.Name, cp.Dir, cp.Name)
	}
	src, err := a.source(c, cp)
	if err != nil {
		return fmt.Errorf("%s: %w", cp.Name, err)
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
	if !a.preview && project.Locked(cp.Dir) {
		say(a, c, "Конфигурация на поддержке поставщика, изменения закрыты. До первой правки: %s", project.OpenSupport)
	}
	if noCommit && !a.preview {
		again := []string{"init", cp.Name}
		if dir := c.Flag("prod-dir"); dir.Changed {
			again = append(again, "--prod-dir", dir.Value.String())
		}
		say(a, c, "дальше: %s", callLine(again))
	}
	return nil
}

func newPullCmd(a *app) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "pull [--all | <проект>...]",
		Short: "Перенос правок прода в проект и X-one",
		Long: `Сверяет проект с рабочей базой, как one diff, и переносит ее правки в файлы проекта и в X-one.
Коммит остается за вами.

Незакоммиченные изменения и конфликт (файл правили и там, и у нас) дают отказ (код 5) после отчета.`,
		Example: `  one pull
  one pull shop crm                названные проекты
  one pull --prod-dir C:\1C\prod   из файла C:\1C\prod\shop.cf, не через агента`,
		Args:              allOrNamed(&all),
		ValidArgsFunction: a.complete(a.projectNames),
		RunE: func(c *cobra.Command, names []string) error {
			return a.withProd(c, names, all, true)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "все проекты")
	prodDirFlag(c)
	return c
}

// withProd compares the projects with prod for one diff and one pull; with
// carry the edits of prod come here.
func (a *app) withProd(c *cobra.Command, names []string, all, carry bool) error {
	ps, err := a.projects(names, all, c.Name())
	if err != nil {
		return err
	}
	a.sayNoProjects(c, ps)
	reports := []*prod.Report{}
	var errs []error
	for _, cp := range ps {
		r, now, err := a.prodOf(c, cp, carry)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cp.Name, err))
		}
		if r != nil {
			reports = append(reports, r)
			if !a.json {
				printReport(c.OutOrStdout(), r, prod.Prod)
				if now != "" {
					_, _ = fmt.Fprintf(c.OutOrStdout(), "    %s\n", now)
				}
			}
			if carry && err == nil {
				a.sayCarried(c, cp, r)
			}
		}
	}
	if a.json {
		if err := printJSON(c, reports); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

// sayCarried says what one pull has done with the edits of the report.
func (a *app) sayCarried(c *cobra.Command, cp *config.Project, r *prod.Report) {
	switch {
	case len(r.Prod) == 0:
		say(a, c, "%s: переносить нечего, новых правок прода нет", cp.Name)
	case !a.preview:
		say(a, c, "%s: правки прода перенесены в файлы проекта и в %s", cp.Name, cp.Dev)
		say(a, c, "дальше: git diff и git commit")
	}
}

// prodOf compares one project with prod and, with carry, brings the edits of
// prod into it; now is whether a push would go, for a prod that has an agent.
func (a *app) prodOf(c *cobra.Command, cp *config.Project, carry bool) (r *prod.Report, now string, err error) {
	head, err := headOf(c.Context(), cp.Dir)
	if err != nil {
		return nil, "", err
	}
	if head == "" {
		return nil, "", config.Refused("в %s нет коммитов; развернуть: one init %s", cp.Dir, cp.Name)
	}
	src, err := a.source(c, cp)
	if err != nil {
		return nil, "", err
	}
	var unaccepted *platform.Comparison
	if src.Dump != nil {
		dump := src.Dump.Fetch
		src.Dump.Fetch = func(ctx context.Context, dst string) (string, error) {
			name, err := dump(ctx, dst)
			if err == nil {
				unaccepted, err = a.unaccepted(c, cp)
			}
			return name, err
		}
	}
	j, err := a.job(c, cp, src)
	if err != nil {
		return nil, "", err
	}
	if carry { // before the files are changed
		if err := cmp.Or(j.P.Base.NotOwn, j.P.Base.Writable(false)); err != nil {
			return nil, "", err
		}
	}
	j.AnyOrder = true
	unlock, err := j.P.Lock()
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	r, err = prod.Pull(c.Context(), j, carry)
	if r == nil {
		return nil, "", err
	}
	r.Unaccepted = unaccepted
	if err == nil && !carry && src.Dump != nil {
		now, err = a.pushNow(c.Context(), cp, j, r)
	}
	return r, now, err
}

// unaccepted is what of the project's prod base waits for F7. The report
// does without it: a comparison that failed is said, and only Ctrl-C is an
// error.
func (a *app) unaccepted(c *cobra.Command, cp *config.Project) (*platform.Comparison, error) {
	b, err := a.baseOf(cp, config.KindProd)
	if err != nil {
		return nil, err
	}
	res, err := a.agentCompare(c, b, false, false)
	if c.Context().Err() != nil {
		return nil, c.Context().Err()
	}
	if err != nil {
		_, _ = fmt.Fprintf(c.ErrOrStderr(), "%s: непринятые правки %s не проверены: %v\n", cp.Name, b.Name, err)
	}
	return res, nil
}

// pushNow is whether prod takes a delivery of one push as it is now, "" when
// there is nothing to deliver: what beforePush and the agent will say of it.
func (a *app) pushNow(ctx context.Context, cp *config.Project, j *prod.Job, r *prod.Report) (string, error) {
	lost, err := j.Unknown(ctx, slices.Concat(r.Prod, r.Conflicts, r.Merged))
	waits := r.Unaccepted != nil && !r.Unaccepted.Same && !project.OnlyMoved(r.Unaccepted)
	switch {
	case err != nil:
		return "", err
	case len(lost) > 0:
		return "one push сейчас откажет: он затер бы изменения прода. Сохранить их: " + toGit(r, "", true), nil
	case waits:
		return "one push сейчас откажет: на проде есть правки, которые ждут F7. Показать их: one diff --pending " + cp.Prod, nil
	case r.Same():
		return "", nil
	}
	return "one push сейчас доставит это: затирать на проде нечего", nil
}

// printReport prints a report of a comparison with git; s names what the
// .cf is of: prod, a base after a push, a release. What waits for F7 is not in
// the comparison and is told apart.
func printReport(w io.Writer, r *prod.Report, s prod.Subject) {
	line := func(format string, args ...any) {
		_, _ = fmt.Fprintf(w, "    "+format+"\n", args...)
	}
	section := func(title string, files []string, lines []string) {
		if len(files) > 0 {
			line("%s (файлов: %d):\n    %s", title, len(files), strings.Join(lines, "\n    "))
		}
	}
	newer := ""
	if !r.BaseIsHead {
		newer = ", более новых коммитов там нет"
	}
	_, _ = fmt.Fprintf(w, "%s: %s (%s, %s), в git это %s%s\n", r.Project, s.Name, r.CF, r.CFDate, r.Base, newer)
	waits := r.Unaccepted != nil && !r.Unaccepted.Same
	switch {
	case r.Same() && waits:
		line("все, по чему работает база данных, есть в git")
	case r.Same() && len(r.Noise) > 0:
		line("отличий нет (кроме записи XML, файлов: %d)", len(r.Noise))
	case r.Same():
		line("отличий нет")
	}
	edited := slices.Concat(r.Prod, r.Conflicts, r.Merged)
	section("изменено "+s.In+" мимо git", edited, lostLines(r, edited))
	missing := slices.Concat(r.Ours, r.OldPaths())
	section("еще нет "+s.In, missing, objectLines(missing, func(_ string, files []string) string {
		note := ""
		for _, o := range r.Old {
			if slices.Contains(files, o.Path) && !strings.Contains(note, o.Commit) {
				note += ", там версия " + o.Commit
			}
		}
		if both(files, r.Unsure) > 0 {
			note += ", не доставлено или удалено там: one не знает"
		}
		if both(files, r.Narrowed) > 0 {
			note += ", роль без части прав (--drop-rights): доставьте ее снова"
		}
		return note
	}))
	if waits {
		objects := r.Unaccepted.Objects()
		if len(objects) == 0 {
			objects = []string{"сама конфигурация: свойства, модули приложения или порядок объектов"}
		}
		line("ждут F7 "+s.In+", в сверку с git не входят:\n      %s", strings.Join(objects, "\n      "))
	}
	if r.Reordered {
		line("порядок объектов %s не как в git, это не правка", s.In)
	}
	if !r.Same() && len(r.Noise) > 0 {
		line("в XML записано иначе, это не отличие (файлов: %d)", len(r.Noise))
	}
	if r.Diff != "" {
		line("патч отличий %s от git: %s", s.Of, r.Diff)
	}
}

// objectsOf are the objects the files belong to.
func objectsOf(files []string) []string {
	objects := make([]string, len(files))
	for i, f := range files {
		objects[i] = objectOf(f)
	}
	slices.Sort(objects)
	return slices.Compact(objects)
}

// objectOf is the metadata object a file of a dump belongs to: Catalogs/X;
// Configuration for its own file, Ext/... for its modules.
func objectOf(file string) string {
	parts := strings.SplitN(file, "/", 3)
	o := parts[0]
	if len(parts) > 1 {
		o += "/" + parts[1]
	}
	return strings.TrimSuffix(o, ".xml")
}

// prodNames are the names of the prod .cf files.
func (a *app) prodNames() []string {
	if a.cfg.ProdDir == "" {
		return nil
	}
	names, _ := prod.All(a.cfg.ProdDir)
	return names
}

// projectNames are the names of the projects.
func (a *app) projectNames() []string {
	ps, _ := a.projects(nil, true, "")
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return names
}

// headOf is the commit HEAD of the folder points at, "" when the folder is
// no repository or has no commits yet.
func headOf(ctx context.Context, dir string) (string, error) {
	if !git.IsRepo(dir) {
		return "", nil
	}
	return git.Open(dir).Head(ctx)
}
