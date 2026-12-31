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
		Long: `Доставляет .cf, выпущенный из HEAD, в основную конфигурацию базы через агента на ее сервере. Без
базы это рабочая база проекта: ей нужны --allow-prod, а на агенте prod-act и allow-prod-writes.

База данных работает по прежней конфигурации, пока человек не нажмет F7: сеансы не мешают. Правки
на базе, которых нет в git или которые ждут F7, дают отказ (код 5), база не тронута. Прежняя
конфигурация сохраняется на агенте, отменить доставку до F7: one cfg rollback.`,
		Example: `  one push -n                                  план
  one push --allow-prod                        HEAD в shop-prod
  one push shop-test --merge Catalog.Товары    только этот объект`,
		RunE: func(c *cobra.Command, _ []string) error {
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
			if err := a.prodAllowed(b, "доставка", allowProd); err != nil {
				return err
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
			var before *prod.Report
			check := func() (err error) {
				if before, err = a.beforePush(c, cp, b, cl, foreign, merge, overwrite); err != nil && a.json && before != nil {
					err = errors.Join(printJSON(c, map[string]any{"before": before}), err)
				}
				return err
			}
			if err := check(); err != nil {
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
			say(a, c, "Доставка %s в %s, агент %s", a.short(cf), b.Name, b.Agent.Name)
			// the .cf of the base after stays there, not ours
			drop, err := a.upload(c, cl, cf, remote, "загруженный .cf остался на агенте")
			if err != nil {
				return err
			}
			if a.background(c, detach) {
				later := "с git результат не сверяется; основную конфигурацию с этим .cf сравнит " + callLine([]string{"diff", b.Name, cf})
				if b.Name == cp.Prod {
					later += "; после F7 с git сверит one diff"
				}
				return a.detachWith(c, b, cl, req, remote, drop, later, check)
			}
			done, err := a.agentOp(c, b, cl, req, check)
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
			after := filepath.Join(cp.Dir, ".one", "push", res.CF)
			say(a, c, "Скачивание с агента %s", b.Agent.Name)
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
	a.baseWord(c, &base, viaAgent)
	f.StringVar(&cf, "cf", "", "файл: .cf вместо выпущенного из HEAD")
	f.StringSliceVar(&merge, "merge", nil, "объекты: только эти, Catalog.Товары,Role.Кладовщик; без флага .cf целиком")
	f.BoolVar(&overwrite, "overwrite", false, "затереть правки базы, которых нет в git или которые ждут F7")
	f.BoolVar(&dropRights, "drop-rights", false, "с --merge: роли без прав на то, чего в базе нет")
	f.BoolVar(&allowProd, "allow-prod", false, "разрешить доставку на рабочую базу")
	detachFlag(c, &detach)
	return c
}

// sayPending says what is left to a person after a push: F7, or the way
// back.
func (a *app) sayPending(c *cobra.Command, b *config.Base, pending *platform.Comparison) {
	if pending != nil && pending.Same {
		say(a, c, "Принимать нечего: конфигурация базы данных %s уже такая же", b.Name)
		return
	}
	flag := ""
	if b.Role == config.RoleProd {
		flag = " --allow-prod"
	}
	say(a, c, "дальше: F7 в Конфигураторе %s; отменить доставку: one cfg rollback -b %s%s", b.Name, b.Name, flag)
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
	lines := lostLines(r, r.Lost)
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
	return how + ", one load"
}

// lostLines are the objects of files the base has otherwise than git, a line
// each, with what a person must know to decide.
func lostLines(r *prod.Report, files []string) []string {
	return objectLines(files, func(name string, files []string) string {
		note := ""
		switch gone := both(files, r.Deleted); {
		case gone == len(files) && slices.Contains(r.Deleted, name+".xml"):
			note = ": удален на базе"
		case gone > 0:
			note = fmt.Sprintf(": на базе удалено файлов %d", gone)
		}
		if both(files, r.Conflicts) > 0 {
			note += ", правили и у нас"
		}
		if both(files, r.Merged) == len(files) {
			note += ", все строки уже есть в git"
		}
		return note
	})
}

// objectLines are the objects of the files, a line each: how many files it has
// there and the note on it.
func objectLines(files []string, note func(name string, files []string) string) []string {
	objects := map[string][]string{}
	for _, f := range files {
		objects[objectOf(f)] = append(objects[objectOf(f)], f)
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(objects)) {
		in := objects[name]
		lines = append(lines, fmt.Sprintf("  %s (%d)%s", name, len(in), note(name, in)))
	}
	return lines
}

// both is how many of files are in list too.
func both(files, list []string) int {
	n := 0
	for _, f := range files {
		if slices.Contains(list, f) {
			n++
		}
	}
	return n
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
		say(a, c, "Доставлено в %s: основная конфигурация = git", b.Name)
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
	say(a, c, "Доставлено в %s: объекты как в git%s; другие отличия базы выше, их push не трогал", b.Name, but)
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
	say(a, c, "Загрузка %s в %s, агент %s", a.short(file), b.Name, b.Agent.Name)
	drop, err := a.upload(c, cl, file, remote, "загруженный .cf остался на агенте")
	if err != nil {
		return err
	}
	req := agent.OpRequest{Op: "cfg.load", Args: map[string]any{"file": remote}}
	if a.background(c, detach) {
		return a.detachWith(c, b, cl, req, remote, drop, "")
	}
	_, err = a.agentOp(c, b, cl, req)
	drop(err)
	return err
}

// agentCompare is one diff --pending of a base reached through its agent: what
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

// agentRollback is one cfg rollback of a base reached through its agent.
func (a *app) agentRollback(c *cobra.Command, b *config.Base, allowProd, detach bool, res *agent.RollbackResult) error {
	if err := a.prodAllowed(b, "возврат", allowProd); err != nil {
		return err
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	req := agent.OpRequest{Op: "cfg.rollback"}
	if a.background(c, detach) {
		return a.detach(c, b, cl, req)
	}
	done, err := a.agentOp(c, b, cl, req)
	if err != nil || a.preview {
		return err
	}
	if err := done.Decode(res); err != nil {
		return err
	}
	if res.Backup != "" {
		say(a, c, "прежняя основная конфигурация на агенте %s: %s", b.Agent.Name, res.Backup)
	}
	return nil
}
