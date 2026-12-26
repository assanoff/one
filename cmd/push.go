// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"errors"
	"fmt"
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
	var overwrite, allowProd bool
	c := &cobra.Command{
		Use:   "push [база]",
		Short: "Доставляет .cf из коммита в основную конфигурацию базы через агента и сверяет её с git",
		Long: `Доставка идёт через one agent на сервере базы. .cf – тот, что one release
выпустил из HEAD (в каталог выпусков), или --cf. База – аргументом или -b, что
одно и то же; без неё – рабочая база проекта (X-prod). На рабочую – только с
--allow-prod, а агенту нужны права prod-act и allow-prod-writes.

Новая конфигурация приходит в основную конфигурацию базы, а база данных работает
по прежней, пока человек не примет новую: Конфигуратор, F7. Агент сам её не
принимает, поэтому выгонять пользователей не нужно. По шагам он:

  1. сравнивает конфигурацию базы данных с основной. Отличия – чьи-то
     непринятые правки: доставки нет, а отличия – в ответе. --overwrite
     доставляет поверх;
  2. выгружает основную конфигурацию в <база>-<время>-before-push.cf;
  3. загружает .cf целиком или объединяет только объекты --merge: объект
     заменяется нашей версией целиком, новый – добавляется, остальные объекты
     базы не меняются;
  4. снова сравнивает: что изменит F7;
  5. выгружает основную конфигурацию в <база>-<время>-after-push.cf.

Потом one сверяет этот .cf с git, как one pull: с --merge – только доставленные
объекты. Отличия – код 1. Передумали до F7 – one cfg rollback.`,
		Example: `  one push --allow-prod                          HEAD → shop-prod
  one push shop-test --merge Catalog.Товары --merge CommonModule.Обмен
  one push -b shop-test                          то же, что one push shop-test
  one push -n --allow-prod                       план, ничего не меняя`,
		Args:              args(0, 1),
		ValidArgsFunction: a.complete(a.agentBaseNames),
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
			remote := fmt.Sprintf("%s-push-%s-%s.cf", b.Name, time.Now().Format("20060102-150405"), tag)
			req := agent.OpRequest{Op: "push", Args: map[string]any{"file": remote}}
			if len(merge) > 0 {
				req.Args["mode"], req.Args["objects"] = "merge", merge
			}
			if overwrite {
				req.Args["overwrite"] = true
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
			if res.Backup != "" {
				say(a, c, "прежняя основная конфигурация на агенте: %s", res.Backup)
			}
			after := filepath.Join(cp.Dir, ".one", "push", res.CF)
			say(a, c, "скачиваю .cf базы после доставки: %s", res.CF)
			if err := cl.Download(ctx, res.CF, after); err != nil {
				return err
			}
			snap, subject := "", prod.Prod // prod's: the snapshot one pull and one status use
			if b.Name != cp.Prod {
				snap, subject = filepath.Join(cp.Dir, ".one", "push", b.Name), prod.BaseSubject(b.Name)
			}
			r, err := a.pushCheck(c, cp, pushed{after: after, cf: cf, ofHead: tag == commit}, snap, subject, merge)
			if a.json {
				return errors.Join(printJSON(c, map[string]any{
					"op": done.ID, "backup": res.Backup, "cf": res.CF, "file": after,
					"pending": res.Pending, "report": r,
				}), err)
			}
			if r != nil {
				printReport(c.OutOrStdout(), r, subject)
			}
			a.sayPending(c, b, res.Pending)
			return err
		},
	}
	f := c.Flags()
	f.StringVarP(&base, "base", "b", "", "база вместо X-prod проекта, то же, что аргумент")
	f.StringVar(&cf, "cf", "", ".cf вместо выпущенного из HEAD")
	f.StringSliceVar(&merge, "merge", nil, "только эти объекты (Catalog.Товары); иначе – загрузка целиком")
	f.BoolVar(&overwrite, "overwrite", false, "доставить поверх непринятых правок основной конфигурации")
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

// agentBaseNames are the bases reached through an agent.
func (a *app) agentBaseNames() []string {
	var names []string
	for name, b := range a.cfg.Bases {
		if b.Agent != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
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

// pushed is what a push delivered: the .cf, whether it is the one released
// from HEAD, and the .cf of the base after.
type pushed struct {
	cf, after string
	ofHead    bool
}

// pushCheck compares the base's .cf after a push with git, as one pull
// does: the whole of it, or with merge only the objects delivered. snap is
// the folder of the snapshot (empty: prod's), subject names the base.
func (a *app) pushCheck(c *cobra.Command, cp *config.Project, d pushed, snap string, subject prod.Subject,
	merge []string,
) (*prod.Report, error) {
	cf := d.after
	j, err := a.job(c, cp, prod.Source{Path: cf})
	if err != nil {
		return nil, err
	}
	j.Dir, j.Of = snap, subject
	unlock, err := j.P.Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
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
	var dirs []string
	for _, o := range merge {
		d, _ := objectDir(o)
		dirs = append(dirs, d)
	}
	ours := func(p string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool {
			return strings.HasPrefix(p, d+".") || strings.HasPrefix(p, d+"/")
		})
	}
	var bad []string
	for _, p := range slices.Concat(r.Prod, r.Conflicts, r.Ours, r.OldPaths()) {
		if ours(p) {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		list := strings.Join(bad, "\n  ")
		differ, err := a.differing(c, d, merge)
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
	say(a, c, "доставленные объекты = git; остальные отличия базы – выше, их push не трогал")
	return r, nil
}

// differing are the objects delivered that the Designer finds different in
// the .cf of the base after and in the .cf delivered. /MergeCfg writes a new
// object in other words than a dump of the project has it (the standard
// attributes spelled out), so files alone do not tell.
func (a *app) differing(c *cobra.Command, d pushed, merge []string) ([]string, error) {
	r, dir, err := a.epfRunner(c)
	if err != nil {
		return nil, err
	}
	conn, unlock, err := platform.Scratch(c.Context(), r, dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	res, err := r.Compare(c.Context(), conn, "push-verify", d.after, d.cf, false)
	if err != nil {
		return nil, err
	}
	return named(merge, res.Objects()), nil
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
