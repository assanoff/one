// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

// projects are the projects named, or all of them, or the one of the current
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
		cp := a.cfg.Project(n)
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
		Long: `Создает проект в <conf>\X и его базу в <home>. Конфигурацию прода дает сама
рабочая база: если X-prod описана с agent:, ее агент выгружает конфигурацию базы
данных (ключу хватает права read). Без agent: или с --prod-dir берется файл .cf:
cf проекта X в файле настроек (путь или имя в prod-dir), иначе X.cf в prod-dir
(--prod-dir, ONE_PROD_DIR или prod-dir в файле настроек). Для каждого проекта:

  1. файловая база X-one, если ее нет;
  2. .cf прода сохраняется в <conf>\X\.one\prod и загружается в X-one
     (из .cf, не из XML: права ролей не расширяются), обновляется
     конфигурация базы данных;
  3. git init, .gitignore, .gitattributes, полная выгрузка X-one;
  4. первый коммит "init: prod <дата> (<файл>.cf или <база>)", если не задан
     --no-commit.

Прерванное создание продолжается с места остановки; после --no-commit повторный
запуск делает только коммит. Проект, в котором уже есть коммиты, не меняется: с
продом его сверяет one diff.`,
		Example: `  one init shop crm                      проекты shop и crm
  one init shop --prod-dir C:\1C\prod    из C:\1C\prod\shop.cf, не через агента
  one init --no-commit shop              все, кроме коммита
  one init -n shop                       что будет сделано`,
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
	c.Flags().BoolVar(&noCommit, "no-commit", false, "все, кроме коммита (его делает повторный запуск)")
	prodDirFlag(c)
	return c
}

// prodDirFlag is --prod-dir of a command that reads the prod .cf; setup
// binds it to the key prod-dir. Given, it also says to do without the agent
// (source).
func prodDirFlag(c *cobra.Command) {
	c.Flags().String("prod-dir", "", "взять .cf рабочей базы из этого каталога, а не через агента "+
		"(для базы без агента также ONE_PROD_DIR, prod-dir в файле настроек)")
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
	return nil
}

func newDiffCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "diff [--all | <проект>...]",
		Short: "Сверка проекта с продом",
		Long: `Сравнивает конфигурацию прода с git и печатает отчет, в проекте ничего не
меняется. Конфигурацию прода дает сама рабочая база: если X-prod описана с
agent:, ее агент выгружает конфигурацию базы данных, ту, по которой работают
пользователи. Ключу хватает права read, сеансы не мешают, на агенте файл не
остается. Если агент не ответил или база открыта Конфигуратором, это ошибка:
файл вместо базы берется только с --prod-dir, он может быть старым. Без agent:
берется файл .cf: cf проекта в файле настроек, иначе X.cf в prod-dir.

.cf загружается в отдельную базу .one\prod\base, выгружается в .one\prod\files и
сравнивается с git. Находится коммит, ближайший к проду (последний выпущенный),
и отличия делятся на группы:

  на проде, нет в git        правка прода;
  удалено на проде           прошлая сверка файл там видела, git его не удалял:
                             тоже правка прода;
  старая версия              файл прода равен прежней версии из git: правка
                             проекта на проде пропала или еще не доставлена;
  конфликт                   файл изменен и в проекте, и на проде;
  правки уже в git           на проде другая версия файла, но все ее строки в git
                             есть: правки прода перенесли руками;
  у нас, еще нет на проде    коммиты после выпущенного и то из них, что
                             one push --merge не доставлял;
  запись XML                 отступы, пустые теги и порядок там, где платформа
                             ставит его сама (права роли, типы, события): это
                             не правка; порядок реквизитов, значений
                             перечисления, элементов формы считается правкой.

Новый объект, доставленный через one push --merge, база хранит в другой записи:
стандартные реквизиты расписаны. Совпадает ли он с git, one проверяет
Конфигуратором в .one\prod\base и запоминает ответ. Если ответа нет, это правка.

Состав прода на прошлую сверку one хранит в .one\prod\absent-files.txt. Если
прошлой сверки не было, все, чего нет на проде, считается недоставленным, а в
отчете отмечено, что one этого не знает.

Патч правок прода: .one\prod\prod.diff. Если .cf не менялся с прошлой сверки,
сверка идет по прошлой выгрузке. Правки прода переносит в проект one pull.

Через агента в отчете есть и правки основной конфигурации, которые еще не
приняты (F7): пользователи по ним не работают, поэтому в сверку с git они не
входят.

С -n через агента печатается план без отчета. С файлом отчет есть, если файл не
менялся: он читает прошлую выгрузку и ничего не пишет.

Код 0 и при отличиях. Без аргументов проект текущего каталога.`,
		Example: `  one diff                         текущий проект и прод
  one diff --all --json            все проекты, отчет в JSON
  one diff --prod-dir C:\1C\prod   по файлу C:\1C\prod\shop.cf, не через агента`,
	}
	a.withProd(c, false)
	return c
}

func newPullCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "pull [--all | <проект>...]",
		Short: "Перенос правок прода в проект и X-one",
		Long: `Сначала та же сверка, что в one diff, и ее отчет: источник конфигурации прода и
группы отличий описаны в справке one diff. Затем правки прода переносятся в
рабочее дерево и в X-one, без коммита: git diff и коммит остаются за
разработчиком. Удаленное на проде удаляется и в проекте, недоставленное и файлы,
правки которых уже в git, остаются. Если переносить нечего, печатается только
отчет, код 0.

Отказ (код 5), в проекте ничего не меняется: в рабочем дереве есть
незакоммиченные изменения или файл изменен и в проекте, и на проде (конфликт).
Есть ли что переносить, известно только после сверки, поэтому отказ следует за
отчетом.

С -n через агента печатается план сверки без отчета. С файлом, который не
менялся с прошлой сверки, печатаются отчет и шаги переноса.

Без аргументов проект текущего каталога.`,
		Example: `  one pull                         правки прода в текущий проект и его X-one
  one pull shop crm                в названные проекты
  one pull --prod-dir C:\1C\prod   из файла C:\1C\prod\shop.cf, не через агента
  one pull -n                      что будет сделано`,
	}
	a.withProd(c, true)
	// one pull carried the edits only with --apply.
	c.Flags().Bool("apply", false, "не нужен: one pull переносит правки прода")
	_ = c.Flags().MarkHidden("apply")
	alsoCheck(c, func() error {
		if !c.Flags().Changed("apply") {
			return nil
		}
		return wrongCall(c, "--apply не нужен: one pull переносит правки прода; только сверить: one diff")
	})
	return c
}

// withProd gives c the arguments and the work of one diff and one pull: the
// projects compared with prod; with carry the edits of prod come here.
func (a *app) withProd(c *cobra.Command, carry bool) {
	var all bool
	c.Args = allOrNamed(&all)
	c.ValidArgsFunction = a.complete(a.projectNames)
	c.RunE = func(c *cobra.Command, names []string) error {
		ps, err := a.projects(names, all, c.Name())
		if err != nil {
			return err
		}
		a.sayNoProjects(c, ps)
		reports := []*prod.Report{}
		var errs []error
		for _, cp := range ps {
			r, err := a.prodOf(c, cp, carry)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", cp.Name, err))
			}
			if r != nil {
				reports = append(reports, r)
				if !a.json {
					printReport(c.OutOrStdout(), r, prod.Prod)
					printUnaccepted(c.OutOrStdout(), r.Unaccepted, cp.Prod)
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
	c.Flags().BoolVar(&all, "all", false, "все проекты")
	prodDirFlag(c)
}

// prodOf compares one project with prod and, with carry, brings the edits of
// prod into it.
func (a *app) prodOf(c *cobra.Command, cp *config.Project, carry bool) (*prod.Report, error) {
	head, err := headOf(c.Context(), cp.Dir)
	if err != nil {
		return nil, err
	}
	if head == "" {
		return nil, config.Refused("в %s нет коммитов; развернуть: one init %s", cp.Dir, cp.Name)
	}
	src, err := a.source(c, cp)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	if carry && j.P.Base.NotOwn != nil {
		return nil, j.P.Base.NotOwn
	}
	j.AnyOrder = true
	unlock, err := j.P.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	r, err := prod.Pull(c.Context(), j, carry)
	if r != nil {
		r.Unaccepted = unaccepted
	}
	return r, err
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

// printUnaccepted says what of the main configuration of the base waits for
// F7; nothing when nobody knows.
func printUnaccepted(w io.Writer, c *platform.Comparison, base string) {
	switch {
	case c == nil:
		return
	case c.Same:
		_, _ = fmt.Fprintf(w, "    непринятых правок (F7) в %s нет\n", base)
		return
	}
	_, _ = fmt.Fprintf(w, "    в основной конфигурации %s правки, не принятые F7, в сверку они не входят "+
		"(подробно: one cfg diff %s):\n", base, base)
	objects := c.Objects()
	if len(objects) == 0 {
		objects = []string{"сама конфигурация: свойства, модули приложения или порядок объектов"}
	}
	for _, o := range objects {
		_, _ = fmt.Fprintf(w, "      %s\n", o)
	}
}

// printReport prints a report of a comparison with git; s names what the
// .cf is of: prod, a base after a push, a release.
func printReport(w io.Writer, r *prod.Report, s prod.Subject) {
	if r.BaseIsHead {
		_, _ = fmt.Fprintf(w, "%s: %s (%s, %s) ближе всего к HEAD: %s\n", r.Project, s.Name, r.CF, r.CFDate, r.Base)
	} else {
		_, _ = fmt.Fprintf(w, "%s: %s (%s, %s) ближе всего к %s, коммитов после него еще нет %s\n",
			r.Project, s.Name, r.CF, r.CFDate, r.Base, s.In)
	}
	if r.Reordered {
		_, _ = fmt.Fprintf(w, "    порядок объектов %s не как в git, это не правка\n", s.In)
	}
	if r.Same() {
		if len(r.Noise) > 0 {
			_, _ = fmt.Fprintf(w, "    отличий нет (кроме записи XML, файлов: %d)\n", len(r.Noise))
		} else {
			_, _ = fmt.Fprintln(w, "    отличий нет")
		}
		return
	}
	edited, deleted := r.Edited()
	printObjects(w, s.In+", нет в git", edited)
	printObjects(w, "удалено "+s.In+", а в git есть", deleted)
	if len(r.Old) > 0 {
		_, _ = fmt.Fprintf(w, "    %s СТАРАЯ версия: наша правка там пропала или еще не доставлена (файлов: %d):\n",
			s.In, len(r.Old))
		for _, o := range r.Old {
			_, _ = fmt.Fprintf(w, "      %s: как в %s\n", o.Path, o.Commit)
		}
	}
	printObjects(w, "конфликт: правили и у нас, и "+s.In, r.Conflicts)
	printObjects(w, "из них удалено "+s.In, slices.DeleteFunc(slices.Clone(r.Deleted), func(f string) bool {
		return !slices.Contains(r.Conflicts, f)
	}))
	printObjects(w, "правки уже в git: "+s.In+" другая версия, но все ее строки в git есть", r.Merged)
	printObjects(w, "у нас, еще нет "+s.In, r.Ours)
	printObjects(w, "из них еще не доставлены или удалены "+s.In+", one не знает", r.Unsure)
	printObjects(w, "из них роли без части прав (--drop-rights), доставьте их снова", r.Narrowed)
	printObjects(w, "только запись XML, это не правка", r.Noise)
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
		counts[objectOf(f)]++
	}
	for _, o := range objectsOf(files) {
		_, _ = fmt.Fprintf(w, "      %s (%d)\n", o, counts[o])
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
