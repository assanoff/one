// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

func newPushCmd(a *app) *cobra.Command {
	var base, cf string
	var merge []string
	var overwrite, dropRights, allowProd, detach bool
	c := &cobra.Command{
		Use:   "push [база]",
		Short: "Доставка .cf на базу через агента и сверка с git",
		Long: `Доставляет .cf в основную конфигурацию базы, через one agent на сервере базы.
.cf берется из каталога выпусков, тот, что one release выпустил из HEAD, или из
--cf. База задается аргументом или -b, это одно и то же; без них рабочая база
проекта (X-prod). Для рабочей базы нужен --allow-prod, а агенту права prod-act и
allow-prod-writes.

Сначала база сверяется с git, как в one diff: берется свежая конфигурация базы
данных от ее агента. Если на базе есть правки, которых нет в git, отказ (код 5),
база не изменена: доставка их затерла бы. С --merge мешают только правки в
доставляемых объектах. Старая версия из git на базе доставке не мешает: терять
там нечего. Не мешает и объект, которого на базе еще не было; удаленный там
считается правкой базы.

Новая конфигурация попадает в основную конфигурацию базы, а база данных работает
по прежней, пока новую не примут в Конфигураторе (F7). Агент сам ее не
принимает, поэтому завершать сеансы пользователей не нужно. Шаги агента:

  1. сравнение конфигурации базы данных с основной. Отличия означают чужие
     непринятые правки: доставки нет, отличия в ответе;
  2. с --merge то же объединение в служебной базе агента и его сверка:
     названные объекты с .cf, остальные с прежними. При расхождении отказ
     (код 5) с причиной, база не изменена;
  3. выгрузка основной конфигурации в <база>-<время>-before-push.cf;
  4. загрузка .cf целиком или объединение только объектов --merge: объект
     заменяется версией из .cf целиком, новый добавляется, остальные объекты
     базы и их порядок не меняются;
  5. повторное сравнение: что изменит F7;
  6. выгрузка основной конфигурации в <база>-<время>-after-push.cf.

Затем one сверяет этот .cf с git, с --merge только доставленные объекты. При
отличиях код 1, с --cf тоже: сверка всегда с git. Новый объект база хранит в
другой записи, чем git, это не отличие. Отмена доставки до F7: one cfg rollback.

Если роль из --merge дает права на объект или реквизит, которых в базе нет,
отказ со списком: в базу эти права не войдут. Нужно назвать в --merge и эти
объекты или доставить роль без таких прав: --drop-rights. Права, которые не
вошли, печатаются.

--overwrite доставляет поверх правок обоих видов, не попавших в git и не
принятых, и печатает, что именно затирает.

С -d сверка до доставки проходит как обычно, .cf передается агенту, печатается
номер операции, и one выходит. Сверки после доставки нет: ее потом делает one
diff, когда новую конфигурацию примут (F7), а до F7 one cfg diff <база> <файл.cf>
сравнит с этим .cf основную конфигурацию. Ход и итог доставки: one job.`,
		Example: `  one push --allow-prod                          HEAD в shop-prod
  one push shop-test --merge Catalog.Товары --merge CommonModule.Обмен
  one push shop-test --merge Role.Кладовщик --drop-rights
  one push -b shop-test                          то же, что one push shop-test
  one push -n --allow-prod                       план, ничего не меняя
  one push --allow-prod -d                       доставка в фоне, печатает номер операции`,
		Args:              args(0, 1),
		ValidArgsFunction: operands(a.completeBase(viaAgent)),
		RunE: func(c *cobra.Command, names []string) error {
			if len(names) == 1 {
				if base != "" && !strings.EqualFold(base, names[0]) {
					return wrongCall(c, "база названа дважды: %s и -b %s", names[0], base)
				}
				base = names[0]
			}
			if merge = platform.ObjectNames(merge); len(merge) == 0 && c.Flags().Changed("merge") {
				return wrongCall(c, "--merge без объектов: нужны полные имена, Catalog.Товары")
			}
			for _, o := range merge {
				if _, err := objectDir(o); err != nil {
					return usageError{err}
				}
			}
			if dropRights && len(merge) == 0 {
				return wrongCall(c, "--drop-rights работает только с --merge: целиком .cf приносит и роли, и все, на что они дают права")
			}
			if dropRights && detach {
				return wrongCall(c, "--drop-rights не работает с -d: какие права не вошли, one запоминает после доставки, "+
					"иначе one diff и one pull примут урезанную роль за правку базы")
			}
			if cf != "" && !fileflow.Exists(cf) {
				return config.NotFound("нет файла %s", cf)
			}
			cp, err := a.cfg.FindProject(".")
			if err != nil {
				return err
			}
			if cp == nil {
				return a.notInProject("push")
			}
			b, cl, err := a.agentBase(cmp.Or(base, cp.Prod), "доставка")
			if err != nil {
				return err
			}
			if b.Role == config.RoleProd && !allowProd {
				return config.Refused("база %s рабочая (role: prod): доставка на нее только с --allow-prod", b.Name)
			}
			unlock, err := a.lockProject(cp)
			if err != nil {
				return err
			}
			defer unlock()
			ctx := c.Context()
			commit, err := git.Open(cp.Dir).Head(ctx)
			if err != nil {
				return err
			}
			if commit == "" {
				return config.Refused("в %s нет коммитов: доставляется только выпущенное из коммита", cp.Dir)
			}
			if commit, err = git.Open(cp.Dir).Short(ctx, commit); err != nil {
				return err
			}
			tag, ofHead := commit, true
			if cf == "" {
				if cf, err = a.releaseOf(cp, commit); err != nil {
					return err
				}
			} else {
				tag, ofHead = "file", a.isRelease(cp, commit, cf)
			}
			if cf, err = filepath.Abs(cf); err != nil {
				return err
			}
			foreign := ""
			if !ofHead {
				foreign = cf
			}
			before, err := a.beforePush(c, cp, b, cl, foreign, merge, overwrite)
			if err != nil {
				if a.json && before != nil {
					return errors.Join(printJSON(c, map[string]any{"before": before}), err)
				}
				return err
			}
			remote := fmt.Sprintf("%s-push-%s-%s.cf", b.Name, time.Now().Format("20060102-150405"), tag)
			req := agent.OpRequest{Op: "push", Args: map[string]any{"file": remote}}
			if len(merge) > 0 {
				req.Args["mode"], req.Args["objects"] = "merge", merge
			}
			if overwrite {
				req.Args["overwrite"] = true
			}
			if dropRights { // an agent of an older version does not know it
				req.Args["drop_rights"] = true
			}
			say(a, c, "%s в базу %s (агент %s)", cf, b.Name, b.Agent.Name)
			if !a.preview {
				say(a, c, "загружаю .cf на агента: %s", remote)
			}
			// the .cf of the base after stays there, not ours
			drop, err := a.upload(c, cl, cf, remote, "загруженный .cf остался на агенте")
			if err != nil {
				return err
			}
			if a.background(c, detach) {
				check := fmt.Sprintf("с git результат не сверяется; основную конфигурацию с этим .cf сравнит one cfg diff %s %s",
					b.Name, cf)
				if b.Name == cp.Prod {
					check += "; после F7 с git сверит one diff"
				}
				return a.detachWith(c, b, cl, req, remote, drop, check)
			}
			done, err := a.agentOp(c, b, cl, req)
			drop(err)
			if err != nil || a.preview {
				return err
			}
			var res agent.PushResult
			if err := done.Decode(&res); err != nil {
				return err
			}
			if a.quiet && res.Unaccepted != nil { // else the log has said it
				_, _ = fmt.Fprintf(c.ErrOrStderr(), "%s: затерты непринятые правки (--overwrite):\n%s\n",
					b.Name, res.Unaccepted.Report)
			}
			if a.quiet && len(res.LostRights) > 0 {
				_, _ = fmt.Fprintf(c.ErrOrStderr(), "%s: роли пришли без прав на то, чего там нет (--drop-rights):\n", b.Name)
				for _, l := range res.LostRights {
					_, _ = fmt.Fprintf(c.ErrOrStderr(), "    %s\n", l)
				}
			}
			if res.Backup != "" {
				say(a, c, "прежняя основная конфигурация на агенте: %s", res.Backup)
			}
			after := filepath.Join(cp.Dir, ".one", "push", res.CF)
			say(a, c, "скачиваю .cf базы после доставки: %s", res.CF)
			if err := cl.Download(ctx, res.CF, after); err != nil {
				return err
			}
			d := pushed{after: after, ofHead: ofHead, lost: res.LostRights}
			r, err := a.pushCheck(c, cp, b, d, merge)
			if a.json {
				return errors.Join(printJSON(c, map[string]any{
					"op": done.ID, "backup": res.Backup, "cf": res.CF, "file": after,
					"pending": res.Pending, "report": r, "before": before, "lost_rights": res.LostRights,
				}), err)
			}
			if r != nil {
				printReport(c.OutOrStdout(), r, prod.MainSubject(b.Name))
			}
			a.sayPending(c, b, res.Pending)
			return err
		},
	}
	f := c.Flags()
	a.baseFlagAs(c, &base, viaAgent, "база вместо X-prod проекта, то же, что аргумент")
	f.StringVar(&cf, "cf", "", ".cf вместо выпущенного из HEAD")
	f.StringSliceVar(&merge, "merge", nil, "только эти объекты (Catalog.Товары или Справочник.Товары); без флага загрузка целиком")
	f.BoolVar(&overwrite, "overwrite", false, "затереть правки базы: не попавшие в git и не принятые (F7)")
	f.BoolVar(&dropRights, "drop-rights", false, "с --merge: доставить роли без прав на то, чего в базе нет")
	f.BoolVar(&allowProd, "allow-prod", false, "доставить на рабочую базу (role: prod)")
	detachFlag(c, &detach)
	return c
}

// sayPending says what is left to a person after a push: F7, or the way
// back.
func (a *app) sayPending(c *cobra.Command, b *config.Base, pending *platform.Comparison) {
	if pending != nil && pending.Same {
		say(a, c, "принимать нечего: конфигурация базы данных %s уже такая же", b.Name)
		return
	}
	flag := ""
	if b.Role == config.RoleProd {
		flag = " --allow-prod"
	}
	say(a, c, "осталось принять: Конфигуратор, F7. Передумали: one cfg rollback -b %s%s", b.Name, flag)
}

// releaseOf is the .cf one release made of the commit: the newest
// <project>-<date>-<time>-<commit>.cf where release puts it, ONE_CF_PATH of
// the project's .env when that is a folder, else the artifacts folder.
func (a *app) releaseOf(cp *config.Project, commit string) (string, error) {
	dir, found, err := a.releases(cp, commit)
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", config.Refused("нет .cf из HEAD (%s) в %s: выпустите его (one release) или укажите --cf",
			commit, dir)
	}
	return found[len(found)-1], nil
}

// isRelease reports whether the file is a release of the commit or its copy.
func (a *app) isRelease(cp *config.Project, commit, cf string) bool {
	st, err := os.Stat(cf)
	if err != nil {
		return false
	}
	_, found, _ := a.releases(cp, commit) // without a folder of releases it is none
	return slices.ContainsFunc(found, func(p string) bool {
		released, err := os.Stat(p)
		if err != nil || released.Size() != st.Size() {
			return false
		}
		one, errOne := os.ReadFile(cf)
		two, errTwo := os.ReadFile(p)
		return errOne == nil && errTwo == nil && bytes.Equal(one, two)
	})
}

// releases are all of them, the oldest first, and the folder they are in.
func (a *app) releases(cp *config.Project, commit string) (dir string, found []string, err error) {
	dir = a.cfg.Artifacts
	if v := cp.Env("ONE_CF_PATH"); v != "" && project.ReleaseFile(v, "", "", time.Time{}) != v {
		dir = v
	}
	if dir == "" {
		_, err := a.cfg.Need("artifacts", "--cf <файл>", "ONE_CF_PATH в .env проекта")
		return "", nil, err
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(cp.Name) + `-\d{8}-\d{6}-` + regexp.QuoteMeta(commit) + `\.cf$`)
	if found, err = filepath.Glob(filepath.Join(dir, cp.Name+"-*-"+commit+".cf")); err != nil {
		return "", nil, err
	}
	found = slices.DeleteFunc(found, func(p string) bool {
		return !re.MatchString(filepath.Base(p))
	})
	slices.Sort(found)
	return dir, found, nil
}

// objectDir is where an object lies in a dump: Catalog.Товары is
// Catalogs/Товары.
func objectDir(full string) (string, error) {
	kind, name, ok := strings.Cut(full, ".")
	if !ok || kind == "" || name == "" || strings.ContainsAny(full, ` /\`) {
		return "", fmt.Errorf("объект %q: нужно полное имя, Catalog.Товары", full)
	}
	return data.Folder(kind) + "/" + name, nil
}

// lockProject keeps other runs of one off the project until unlock.
func (a *app) lockProject(cp *config.Project) (unlock func(), err error) {
	return (&project.Project{Root: cp.Dir, Name: cp.Name, Preview: a.preview}).Lock()
}

// snapshotOf is where the project keeps the snapshot of the base b (""
// prod's, which one diff and one status use) and what to call the base.
func snapshotOf(cp *config.Project, b *config.Base) (string, prod.Subject) {
	if b.Name == cp.Prod {
		return "", prod.Prod
	}
	return filepath.Join(cp.Dir, ".one", "push", b.Name), prod.BaseSubject(b.Name)
}

// beforePush compares the base with git before the .cf goes there, as one
// diff does, and refuses the push when it would take away what git does not
// have: edits made in the Designer and accepted there. An older version from
// git is no loss. With merge only the objects delivered count: the others
// stay as they are. An edit that foreign, a .cf not released from HEAD, has
// too is not lost. With overwrite the push goes on, and what it takes away is
// said, -q or not.
func (a *app) beforePush(c *cobra.Command, cp *config.Project, b *config.Base, cl *agent.Client,
	foreign string, merge []string, overwrite bool,
) (*prod.Report, error) {
	if a.preview {
		what := "отказ"
		if overwrite {
			what = "будут показаны и затерты (--overwrite)"
		}
		say(a, c, "до доставки: свежая конфигурация базы данных %s сверяется с git; правки, которых нет в git: %s",
			b.Name, what)
		_, err := a.agentCF(c, b, cl, platform.DBCfg, "")
		return nil, err
	}
	snap, subject := snapshotOf(cp, b)
	j, err := a.job(c, cp, a.dumpSource(c, b, cl))
	if err != nil {
		return nil, err
	}
	j.Dir, j.Of, j.AnyOrder = snap, subject, true
	failed := func(err error) error {
		return fmt.Errorf("%s не сверена с git, доставки не было, база не тронута: %w", b.Name, err)
	}
	r, err := prod.Pull(c.Context(), j, false)
	if err != nil {
		return nil, failed(err)
	}
	if r.Reordered {
		say(a, c, "порядок объектов %s не как в git, это не правка", subject.In)
	}
	edits, unsure := slices.Concat(r.Prod, r.Conflicts, r.Merged), r.Unsure
	if len(merge) > 0 {
		unsure = delivered(unsure, merge)
		all := len(edits)
		edits = delivered(edits, merge)
		if n := all - len(edits); n > 0 {
			say(a, c, "в других объектах %s отличий от git: %d, доставка их не тронет", b.Name, n)
		}
	}
	if edits, err = j.Unknown(c.Context(), edits); err != nil {
		return nil, failed(err)
	}
	if foreign != "" {
		if edits, err = a.lostTo(c, j.CF(), foreign, edits); err != nil {
			return nil, failed(err)
		}
	}
	if len(unsure) > 0 {
		say(a, c, "еще не доставлены или удалены %s, one не знает; доставка их принесет: %s",
			subject.In, strings.Join(objectsOf(unsure), ", "))
	}
	if r.Lost = edits; len(edits) == 0 {
		say(a, c, "затирать нечего: все, что заменит доставка, есть в git")
		return r, nil
	}
	lines := lostLines(r, j.Files())
	if overwrite {
		_, _ = fmt.Fprintf(c.ErrOrStderr(), "==> %s правки, которых нет в git, доставка их затрет (--overwrite):\n%s\nпатч: %s\n",
			subject.In, strings.Join(lines, "\n"), r.Diff)
		return r, nil
	}
	if !slices.ContainsFunc(edits, func(f string) bool { return !slices.Contains(r.Merged, f) }) {
		return r, config.Refused("%s другая версия файлов, но все ее строки уже есть в git; база не тронута:\n%s\nпатч: %s\n"+
			"если вашу строку там убрали нарочно, уберите ее и в git; если нет, доставьте поверх: --overwrite",
			subject.In, strings.Join(firstN(lines, 40), "\n"), r.Diff)
	}
	return r, config.Refused("%s правки, которых нет в git, доставка их затерла бы; база не тронута:\n%s\nпатч: %s\n"+
		"если они нужны: %s, коммит, one release и снова one push; если не нужны, доставьте поверх: --overwrite",
		subject.In, strings.Join(firstN(lines, 40), "\n"), r.Diff, toGit(r, j.Files(), b.Name == cp.Prod))
}

// toGit is how to bring what the base has and git has not into the project.
func toGit(r *prod.Report, files string, isProd bool) string {
	switch {
	case len(r.Conflicts) > 0:
		return "перенести в файлы проекта руками, по патчу: часть правили и у нас"
	case isProd:
		return "one pull"
	}
	how := "взять эти файлы из " + files + " в проект"
	if slices.ContainsFunc(r.Deleted, func(f string) bool {
		return slices.Contains(r.Lost, f)
	}) {
		how += ", удаленные там удалить"
	}
	return how + ", one deploy"
}

// lostLines are the objects of r.Lost, a line each, with what a person must
// know to decide; files is the snapshot of the base.
func lostLines(r *prod.Report, files string) []string {
	exists := func(f string) bool {
		return fileflow.Exists(filepath.Join(files, filepath.FromSlash(f)))
	}
	type object struct{ n, gone, ours, merged int }
	objects := map[string]*object{}
	for _, f := range r.Lost {
		name := objectOf(f)
		o := objects[name]
		if o == nil {
			o = &object{}
			objects[name] = o
		}
		o.n++
		if !exists(f) {
			o.gone++
		}
		if slices.Contains(r.Conflicts, f) {
			o.ours++
		}
		if slices.Contains(r.Merged, f) {
			o.merged++
		}
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		o := objects[name]
		l := fmt.Sprintf("  %s (%d)", name, o.n)
		switch {
		case o.gone == o.n && !exists(name+".xml"):
			l += ": удален на базе"
		case o.gone > 0:
			l += fmt.Sprintf(": на базе удалено файлов %d", o.gone)
		}
		if o.ours > 0 {
			l += ", правили и у нас"
		}
		if o.merged == o.n {
			l += ", все строки уже есть в git"
		}
		lines = append(lines, l)
	}
	return lines
}

// lostTo are the files whose objects the Designer finds different in the
// base's .cf and in the one to deliver: what is the same there stays. The
// files of the configuration itself are of no object: they count. So do the
// roles, which the Designer calls equal when one has lost rights.
func (a *app) lostTo(c *cobra.Command, base, cf string, files []string) ([]string, error) {
	object := func(file string) string {
		return strings.Replace(objectOf(file), "/", ".", 1)
	}
	counts := func(file string) bool {
		return !strings.Contains(file, "/") || strings.HasPrefix(file, "Ext/") || strings.HasPrefix(file, "Roles/")
	}
	if !slices.ContainsFunc(files, func(f string) bool { return !counts(f) }) {
		return files, nil
	}
	r, dir, err := a.epfRunner(c)
	if err != nil {
		return nil, err
	}
	conn, unlock, err := platform.Scratch(c.Context(), r, dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	res, err := r.Compare(c.Context(), conn, "push-verify", base, cf, false)
	if err != nil {
		return nil, err
	}
	var lost, same []string
	for _, f := range files {
		switch {
		case counts(f) || res.Has(object(f)):
			lost = append(lost, f)
		case !slices.Contains(same, objectOf(f)):
			same = append(same, objectOf(f))
		}
	}
	if len(same) > 0 {
		say(a, c, "для Конфигуратора они в базе такие же, как в доставляемом .cf: %s", strings.Join(same, ", "))
	}
	return lost, nil
}

// delivered are the files of the objects --merge names.
func delivered(files, merge []string) []string {
	var dirs []string
	for _, o := range merge {
		d, _ := objectDir(o)
		dirs = append(dirs, d)
	}
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		return !slices.Contains(dirs, objectOf(f))
	})
}

// pushed is what a push delivered: the .cf of the base after, whether what
// came is a release of HEAD, the rights the roles came without, told to.
type pushed struct {
	after  string
	ofHead bool
	lost   []project.LostRight
}

// pushCheck compares the main configuration of the base after a push with
// git, as one diff does: the whole of it, or with merge only the objects
// delivered. The report beforePush left stays: the database works by what it
// tells of until F7.
func (a *app) pushCheck(c *cobra.Command, cp *config.Project, b *config.Base, d pushed, merge []string) (*prod.Report, error) {
	cf, subject := d.after, prod.MainSubject(b.Name)
	j, err := a.job(c, cp, prod.Source{Path: cf})
	if err != nil {
		return nil, err
	}
	j.Dir, _ = snapshotOf(cp, b)
	j.Of, j.NoReport, j.AnyOrder, j.Lost = subject, true, len(merge) > 0, d.lost
	j.FromHead = d.ofHead
	for _, o := range merge {
		dir, _ := objectDir(o)
		j.Delivered = append(j.Delivered, dir)
	}
	r, err := prod.Pull(c.Context(), j, false)
	if err != nil {
		return nil, fmt.Errorf("доставлено, но сверка с git не сделана (.cf базы: %s): %w", cf, err)
	}
	if r == nil {
		return nil, nil
	}
	if len(merge) == 0 {
		if !r.Same() {
			return r, fmt.Errorf("после доставки %s отличается от git (%s), что именно: выше", subject.Name, r.Base)
		}
		say(a, c, "%s = git (%s)", subject.Name, r.Base)
		return r, nil
	}
	bad := slices.DeleteFunc(slices.Concat(r.Prod, r.Conflicts, r.Merged, r.Ours, r.OldPaths()), func(f string) bool {
		return slices.Contains(r.Narrowed, f)
	})
	if bad = delivered(bad, merge); len(bad) > 0 {
		return r, fmt.Errorf("доставленные объекты отличаются от git:\n  %s", strings.Join(bad, "\n  "))
	}
	but := ""
	if len(d.lost) > 0 {
		but = ", кроме прав на то, чего в базе нет (--drop-rights)"
	}
	say(a, c, "доставленные объекты = git%s; остальные отличия базы выше, их push не трогал", but)
	return r, nil
}

// agentLoad loads a .cf into a base through its agent: the file goes to the
// agent's files, cfg.load loads it there, and the upload is deleted after.
// Prod takes one push, with its checks. The agent never updates the
// configuration of a database: that is F7, a person's.
func (a *app) agentLoad(c *cobra.Command, b *config.Base, cf string, updateDB, detach bool) error {
	if updateDB {
		return config.Refused("база %s доступна через агента: конфигурацию базы данных агент не обновляет, загруженное "+
			"принимает человек в Конфигураторе, F7. Загрузить: one cfg load без --update-db", b.Name)
	}
	if b.Role == config.RoleProd {
		return config.Refused("база %s рабочая: .cf на нее доставляет one push (проверка непринятых правок, "+
			"прежняя конфигурация в .cf, сверка с git)", b.Name)
	}
	file, err := filepath.Abs(cf)
	if err != nil {
		return err
	}
	if _, err := os.Stat(file); err != nil {
		return config.NotFound("нет файла %s", file)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	remote := fmt.Sprintf("%s-load-%s.cf", b.Name, time.Now().Format("20060102-150405"))
	say(a, c, "%s в базу %s (агент %s)", file, b.Name, b.Agent.Name)
	if !a.preview {
		say(a, c, "загружаю .cf на агента: %s", remote)
	}
	drop, err := a.upload(c, cl, file, remote, "загруженный .cf остался на агенте")
	if err != nil {
		return err
	}
	req := agent.OpRequest{Op: "cfg.load", Args: map[string]any{"file": remote}}
	if a.background(c, detach) {
		return a.detachWith(c, b, cl, req, remote, drop)
	}
	_, err = a.agentOp(c, b, cl, req)
	drop(err)
	return err
}

// agentCompare is one cfg diff of one base reached through its agent: what
// F7 will change there. With detach the agent compares on its own and there is
// nothing to return.
func (a *app) agentCompare(c *cobra.Command, b *config.Base, full, detach bool) (*platform.Comparison, error) {
	cl, err := agentClient(b.Agent)
	if err != nil {
		return nil, err
	}
	req := agent.OpRequest{Op: "cfg.compare", Args: map[string]any{"with": platform.MainCfg, "full": full}}
	if a.background(c, detach) {
		return nil, a.detach(c, b, cl, req)
	}
	done, err := a.agentOp(c, b, cl, req)
	if err != nil || a.preview {
		return nil, err
	}
	res := &platform.Comparison{}
	if err := done.Decode(res); err != nil {
		return nil, err
	}
	return res, nil
}

// agentRollback is one cfg rollback of a base reached through its agent;
// it returns where the .cf saved is, "" with detach.
func (a *app) agentRollback(c *cobra.Command, b *config.Base, allowProd, detach bool, res *agent.RollbackResult) (string, error) {
	if b.Role == config.RoleProd && !allowProd {
		return "", config.Refused("база %s рабочая (role: prod): возврат на ней только с --allow-prod", b.Name)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return "", err
	}
	req := agent.OpRequest{Op: "cfg.rollback"}
	if a.background(c, detach) {
		return "", a.detach(c, b, cl, req)
	}
	done, err := a.agentOp(c, b, cl, req)
	if err != nil || a.preview {
		return "", err
	}
	return " на агенте " + b.Agent.Name, done.Decode(res)
}
