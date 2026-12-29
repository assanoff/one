// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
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
	var overwrite, dropRights, allowProd bool
	c := &cobra.Command{
		Use:   "push [база]",
		Short: "Доставляет .cf из коммита в основную конфигурацию базы через агента и сверяет её с git",
		Long: `Доставка идёт через one agent на сервере базы. .cf – тот, что one release
выпустил из HEAD (в каталог выпусков), или --cf. База – аргументом или -b, что
одно и то же; без неё – рабочая база проекта (X-prod). На рабочую – только с
--allow-prod, а агенту нужны права prod-act и allow-prod-writes.

Сначала one сверяет базу с git, как one pull: конфигурацию базы данных, свежую, с
её агента. Есть на базе правки, которых нет в git, – отказ (код 5), база не
тронута: доставка их затёрла бы. С --merge мешают только правки в доставляемых
объектах. Старая версия из git на базе доставке не мешает: терять там нечего.

Новая конфигурация приходит в основную конфигурацию базы, а база данных работает
по прежней, пока человек не примет новую: Конфигуратор, F7. Агент сам её не
принимает, поэтому выгонять пользователей не нужно. По шагам он:

  1. сравнивает конфигурацию базы данных с основной. Отличия – чьи-то
     непринятые правки: доставки нет, а отличия – в ответе;
  2. с --merge делает то же объединение в своей служебной базе и сверяет его:
     названные объекты – с .cf, остальные – с прежними. Не сошлось – отказ
     (код 5) с причиной, база не тронута;
  3. выгружает основную конфигурацию в <база>-<время>-before-push.cf;
  4. загружает .cf целиком или объединяет только объекты --merge: объект
     заменяется нашей версией целиком, новый – добавляется, остальные объекты
     базы и их порядок не меняются;
  5. снова сравнивает: что изменит F7;
  6. выгружает основную конфигурацию в <база>-<время>-after-push.cf.

Потом one сверяет этот .cf с git: с --merge – только доставленные объекты.
Отличия – код 1. Передумали до F7 – one cfg rollback.

Роль из --merge даёт права на объект или реквизит, которых в базе нет, – отказ
со списком: в базу эти права не войдут. Назовите в --merge и эти объекты или
доставьте роль без таких прав: --drop-rights. Что не вошло, one напечатает.

--overwrite доставляет поверх тех и других правок – не попавших в git и не
принятых – и печатает, что именно затирает.`,
		Example: `  one push --allow-prod                          HEAD → shop-prod
  one push shop-test --merge Catalog.Товары --merge CommonModule.Обмен
  one push shop-test --merge Role.Кладовщик --drop-rights
  one push -b shop-test                          то же, что one push shop-test
  one push -n --allow-prod                       план, ничего не меняя`,
		Args:              args(0, 1),
		ValidArgsFunction: operands(a.completeBase(viaAgent)),
		RunE: func(c *cobra.Command, names []string) error {
			if len(names) == 1 {
				if base != "" && !strings.EqualFold(base, names[0]) {
					return wrongCall(c, "база названа дважды: %s и -b %s", names[0], base)
				}
				base = names[0]
			}
			for _, o := range merge {
				if _, err := objectDir(o); err != nil {
					return usageError{err}
				}
			}
			if dropRights && len(merge) == 0 {
				return wrongCall(c, "--drop-rights – только с --merge: целиком .cf приносит и роли, и всё, на что они дают права")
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
				return config.Refused("%s – рабочая база (role: prod): доставка на неё – только с --allow-prod", b.Name)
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
			tag := commit
			if cf == "" {
				if cf, err = a.releaseOf(cp, commit); err != nil {
					return err
				}
			} else {
				tag = "file"
			}
			if cf, err = filepath.Abs(cf); err != nil {
				return err
			}
			before, err := a.beforePush(c, cp, b, cl, cf, merge, overwrite)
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
			say(a, c, "%s → %s (агент %s)", cf, b.Name, b.Agent.Name)
			if !a.preview {
				say(a, c, "загружаю .cf на агента: %s", remote)
			}
			// the .cf of the base after stays there, not ours
			drop, err := a.upload(c, cl, cf, remote, "загруженный .cf остался на агенте")
			if err != nil {
				return err
			}
			defer drop()
			done, err := a.agentOp(c, b, cl, req)
			if err != nil || a.preview {
				return err
			}
			var res agent.PushResult
			if err := done.Decode(&res); err != nil {
				return err
			}
			if a.quiet && res.Unaccepted != nil { // else the log has said it
				_, _ = fmt.Fprintf(c.ErrOrStderr(), "%s: затёрты непринятые правки (--overwrite):\n%s\n",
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
			d := pushed{after: after, cf: cf, ofHead: tag == commit, lost: res.LostRights}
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
	f.StringSliceVar(&merge, "merge", nil, "только эти объекты (Catalog.Товары); иначе – загрузка целиком")
	f.BoolVar(&overwrite, "overwrite", false, "затереть правки базы: не попавшие в git и не принятые (F7)")
	f.BoolVar(&dropRights, "drop-rights", false, "с --merge: доставить роли без прав на то, чего в базе нет")
	f.BoolVar(&allowProd, "allow-prod", false, "доставить на рабочую базу (role: prod)")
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
	say(a, c, "осталось принять: Конфигуратор, F7. Передумали – one cfg rollback -b %s%s", b.Name, flag)
}

// releaseOf is the .cf one release made of the commit: the newest
// <project>-<date>-<time>-<commit>.cf where release puts it, ONE_CF_PATH of
// the project's .env when that is a folder, else the artifacts folder.
func (a *app) releaseOf(cp *config.Project, commit string) (string, error) {
	dir := a.cfg.Artifacts
	if v := cp.Env("ONE_CF_PATH"); v != "" && project.ReleaseFile(v, "", "", time.Time{}) != v {
		dir = v
	}
	if dir == "" {
		_, err := a.cfg.Need("artifacts", "--cf <файл>", "ONE_CF_PATH в .env проекта")
		return "", err
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(cp.Name) + `-\d{8}-\d{6}-` + regexp.QuoteMeta(commit) + `\.cf$`)
	found, err := filepath.Glob(filepath.Join(dir, cp.Name+"-*-"+commit+".cf"))
	if err != nil {
		return "", err
	}
	found = slices.DeleteFunc(found, func(p string) bool {
		return !re.MatchString(filepath.Base(p))
	})
	if len(found) == 0 {
		return "", config.Refused("нет .cf из HEAD (%s) в %s: выпустите его – one release, или укажите --cf",
			commit, dir)
	}
	slices.Sort(found)
	return found[len(found)-1], nil
}

// objectDir is where an object lies in a dump: Catalog.Товары →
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
// prod's, which one pull and one status use) and what to call the base.
func snapshotOf(cp *config.Project, b *config.Base) (string, prod.Subject) {
	if b.Name == cp.Prod {
		return "", prod.Prod
	}
	return filepath.Join(cp.Dir, ".one", "push", b.Name), prod.BaseSubject(b.Name)
}

// beforePush compares the base with git before the .cf goes there, as one
// pull does, and refuses the push when it would take away what git does not
// have: edits made in the Designer and accepted there. An older version from
// git is no loss. With merge only the objects delivered count: the others
// stay as they are. What is edited by the files but the same as in cf to the
// Designer (differing) is no edit. With overwrite the push goes on, and what
// it takes away is said, -q or not.
func (a *app) beforePush(c *cobra.Command, cp *config.Project, b *config.Base, cl *agent.Client,
	cf string, merge []string, overwrite bool,
) (*prod.Report, error) {
	if a.preview {
		what := "отказ"
		if overwrite {
			what = "будут показаны и затёрты (--overwrite)"
		}
		say(a, c, "до доставки: свежая конфигурация базы данных %s сверяется с git; правки, которых нет в git, – %s",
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
		say(a, c, "порядок объектов %s не как в git: состав тот же, это не правка", subject.In)
	}
	edits := slices.Concat(r.Prod, r.Conflicts)
	if len(merge) > 0 {
		all := len(edits)
		edits = delivered(edits, merge)
		if n := all - len(edits); n > 0 {
			say(a, c, "в других объектах %s отличий от git: %d, доставка их не тронет", b.Name, n)
		}
	}
	if edits, err = j.Unknown(c.Context(), edits); err != nil {
		return nil, failed(err)
	}
	if edits, err = a.lostTo(c, j.CF(), cf, edits); err != nil {
		return nil, failed(err)
	}
	if r.Lost = edits; len(edits) == 0 {
		say(a, c, "затирать нечего: всё, что заменит доставка, есть в git")
		return r, nil
	}
	lines := lostLines(r, j.Files())
	if overwrite {
		_, _ = fmt.Fprintf(c.ErrOrStderr(), "==> %s правки, которых нет в git, доставка их затрёт (--overwrite):\n%s\nпатч: %s\n",
			subject.In, strings.Join(lines, "\n"), r.Diff)
		return r, nil
	}
	return r, config.Refused("%s правки, которых нет в git, доставка их затёрла бы; база не тронута:\n%s\nпатч: %s\n"+
		"нужны – %s, коммит, one release и снова one push; не нужны – доставить поверх: --overwrite",
		subject.In, strings.Join(firstN(lines, 40), "\n"), r.Diff, toGit(r, j.Files(), b.Name == cp.Prod))
}

// toGit is how to bring what the base has and git has not into the project.
func toGit(r *prod.Report, files string, isProd bool) string {
	switch {
	case len(r.Conflicts) > 0:
		return "перенести в файлы проекта руками, по патчу: часть правили и у нас"
	case isProd:
		return "one pull --apply"
	}
	return "взять эти файлы из " + files + " в проект, one deploy"
}

// lostLines are the objects of r.Lost, a line each, with what a person must
// know to decide; files is the snapshot of the base.
func lostLines(r *prod.Report, files string) []string {
	type object struct{ n, gone, ours int }
	objects := map[string]*object{}
	for _, f := range r.Lost {
		name := objectOf(f)
		o := objects[name]
		if o == nil {
			o = &object{}
			objects[name] = o
		}
		o.n++
		if !fileflow.Exists(filepath.Join(files, filepath.FromSlash(f))) {
			o.gone++
		}
		if slices.Contains(r.Conflicts, f) {
			o.ours++
		}
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		o := objects[name]
		l := fmt.Sprintf("  %s (%d)", name, o.n)
		switch {
		case o.gone == o.n:
			l += " – на базе нет: удалён там или ещё не доставлен, git не знает"
		case o.ours > 0:
			l += " – правили и у нас"
		}
		lines = append(lines, l)
	}
	return lines
}

// lostTo are the files whose objects the Designer finds different in the
// base's .cf and in the one to deliver; the others are the same in other
// words. The files of the configuration itself are of no object: they stay.
func (a *app) lostTo(c *cobra.Command, base, cf string, files []string) ([]string, error) {
	var objects, lost, same []string
	for _, f := range files {
		if o := metaName(f); o != "" && !slices.Contains(objects, o) {
			objects = append(objects, o)
		}
	}
	if len(objects) == 0 {
		return files, nil
	}
	differ, err := a.differing(c, base, cf, objects)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		switch o := metaName(f); {
		case o == "" || slices.Contains(differ, o):
			lost = append(lost, f)
		case !slices.Contains(same, objectOf(f)):
			same = append(same, objectOf(f))
		}
	}
	if len(same) > 0 {
		say(a, c, "записаны другими словами, для Конфигуратора они равны доставляемому .cf: %s", strings.Join(same, ", "))
	}
	return lost, nil
}

// metaName is the object a file belongs to as differing takes it,
// Catalogs.Товары; "" for the files of the configuration itself.
func metaName(file string) string {
	if !strings.Contains(file, "/") || strings.HasPrefix(file, "Ext/") {
		return ""
	}
	return strings.Replace(objectOf(file), "/", ".", 1)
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

// pushed is what a push delivered: the .cf, whether it is the one released
// from HEAD, the rights the roles came without, told to, and the .cf of the
// base after.
type pushed struct {
	cf, after string
	ofHead    bool
	lost      []project.LostRight
}

// pushCheck compares the main configuration of the base after a push with
// git, as one pull does: the whole of it, or with merge only the objects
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
	r, err := prod.Pull(c.Context(), j, false)
	if err != nil {
		return nil, fmt.Errorf("доставлено, но сверка с git не сделана (.cf базы – %s): %w", cf, err)
	}
	if r == nil {
		return nil, nil
	}
	if len(merge) == 0 {
		if !r.Same() {
			return r, fmt.Errorf("после доставки %s отличается от git (%s): выше – что именно", subject.Name, r.Base)
		}
		say(a, c, "%s = git (%s)", subject.Name, r.Base)
		return r, nil
	}
	bad := slices.DeleteFunc(slices.Concat(r.Prod, r.Conflicts, r.Ours, r.OldPaths()), func(f string) bool {
		return slices.Contains(r.Narrowed, f)
	})
	bad = delivered(bad, merge)
	if len(bad) > 0 {
		list := strings.Join(bad, "\n  ")
		differ, err := a.differing(c, d.after, d.cf, merge)
		switch {
		case err != nil:
			return r, fmt.Errorf("файлы доставленных объектов отличаются от git:\n  %s\n"+
				"а сравнить .cf Конфигуратором не вышло: %w", list, err)
		case len(differ) > 0:
			return r, fmt.Errorf("доставленные объекты отличаются от git: %s\n  %s", strings.Join(differ, ", "), list)
		case !d.ofHead:
			return r, fmt.Errorf("доставленные объекты равны %s, но отличаются от git:\n  %s", filepath.Base(d.cf), list)
		}
		say(a, c, "записаны объединением другими словами, для Конфигуратора они равны .cf из HEAD:\n    %s",
			strings.Join(bad, "\n    "))
	}
	but := ""
	if len(d.lost) > 0 {
		but = ", кроме прав на то, чего в базе нет (--drop-rights)"
	}
	say(a, c, "доставленные объекты = git%s; остальные отличия базы – выше, их push не трогал", but)
	return r, nil
}

// differing are those of the objects that the Designer finds different in
// the .cf of the base, before or after a push, and in the .cf delivered.
// /MergeCfg writes a new object in other words than a dump of the project
// has it (the standard attributes spelled out), so files alone do not tell.
func (a *app) differing(c *cobra.Command, base, cf string, objects []string) ([]string, error) {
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
	return named(objects, res.Objects()), nil
}

// named are the objects, Catalog.Товары, a report of the Designer names:
// there they are Справочник.Товары, so the name alone decides. An object of
// another kind with the same name counts too: a needless alarm is better
// than a missed one.
func named(objects, reported []string) []string {
	return slices.DeleteFunc(slices.Clone(objects), func(o string) bool {
		_, name, _ := strings.Cut(o, ".")
		return !slices.ContainsFunc(reported, func(x string) bool {
			_, n, _ := strings.Cut(x, ".")
			return n == name
		})
	})
}

// agentLoad loads a .cf into a base through its agent: the file goes to the
// agent's files, cfg.load loads it there, and the upload is deleted after.
// Prod takes one push, with its checks. The agent never updates the
// configuration of a database: that is F7, a person's.
func (a *app) agentLoad(c *cobra.Command, b *config.Base, cf string, updateDB bool) error {
	if updateDB {
		return config.Refused("%s – база через агента: конфигурацию базы данных агент не обновляет, загруженное "+
			"принимает человек – Конфигуратор, F7. Загрузить: one cfg load без --update-db", b.Name)
	}
	if b.Role == config.RoleProd {
		return config.Refused("%s – рабочая база: .cf на неё доставляет one push (проверка непринятых правок, "+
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
	say(a, c, "%s → %s (агент %s)", file, b.Name, b.Agent.Name)
	if !a.preview {
		say(a, c, "загружаю .cf на агента: %s", remote)
	}
	drop, err := a.upload(c, cl, file, remote, "загруженный .cf остался на агенте")
	if err != nil {
		return err
	}
	defer drop()
	req := agent.OpRequest{Op: "cfg.load", Args: map[string]any{"file": remote}}
	_, err = a.agentOp(c, b, cl, req)
	return err
}

// agentCompare is one cfg compare of a base reached through its agent: a
// .cf goes to the agent's files under a name the agent deletes after.
func (a *app) agentCompare(c *cobra.Command, b *config.Base, with string, file, full bool) (*platform.Comparison, error) {
	cl, err := agentClient(b.Agent)
	if err != nil {
		return nil, err
	}
	req := agent.OpRequest{Op: "cfg.compare", Args: map[string]any{"with": with, "full": full}}
	if file {
		remote := b.Name + "-" + time.Now().Format("20060102-150405") + agent.CompareSuffix
		req.Args["with"] = remote
		say(a, c, "%s → агент %s: %s", with, b.Agent.Name, remote)
		if !a.preview {
			if _, err := cl.Upload(c.Context(), with, remote); err != nil {
				return nil, err
			}
		}
	}
	done, err := a.agentOp(c, b, cl, req)
	if err != nil || a.preview {
		return nil, err
	}
	res := &platform.Comparison{}
	if err := done.Decode(res); err != nil {
		return nil, err
	}
	if file {
		res.Second = filepath.Base(with)
	}
	return res, nil
}

// agentRollback is one cfg rollback of a base reached through its agent;
// it returns where the .cf saved is.
func (a *app) agentRollback(c *cobra.Command, b *config.Base, allowProd bool, res *agent.RollbackResult) (string, error) {
	if b.Role == config.RoleProd && !allowProd {
		return "", config.Refused("%s – рабочая база (role: prod): возврат на ней – только с --allow-prod", b.Name)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return "", err
	}
	done, err := a.agentOp(c, b, cl, agent.OpRequest{Op: "cfg.rollback"})
	if err != nil || a.preview {
		return "", err
	}
	return " на агенте " + b.Agent.Name, done.Decode(res)
}
