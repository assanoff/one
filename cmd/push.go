// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

func newPushCmd(a *app) *cobra.Command {
	var cf, message string
	var merge []string
	var wait time.Duration
	var noBackup, allowProd bool
	c := &cobra.Command{
		Use:   "push [база]",
		Short: "Доставляет .cf из коммита на базу через агента и сверяет базу с git",
		Long: `Доставка идёт через one agent на сервере базы. .cf — тот, что one release
выпустил из HEAD (в каталог выпусков), или --cf. Без базы — рабочая база проекта
(X-prod); рабочая база — только с --allow-prod, а агенту нужны права prod-act и
allow-prod-writes.

Агент: запрещает вход и регламентные задания с сообщением (серверная база),
даёт пользователям --wait выйти, завершает оставшихся (до трёх раундов; если
кто-то остался — доставки нет), делает бэкап .dt, загружает .cf целиком или
только объекты --merge (объект заменяется нашей версией целиком; новый объект
так не загрузить), обновляет конфигурацию базы данных, выгружает .cf базы и
возвращает запрет входа, каким он был. Файловая база должна быть закрыта.

Потом one сверяет выгруженный .cf с git, как one pull: с --merge — только
доставленные объекты. Отличия — код 1.`,
		Example: `  one push --allow-prod                          HEAD → shop-prod
  one push shop-test --merge Catalog.Товары --merge CommonModule.Обмен
  one push -n --allow-prod                       план, ничего не меняя`,
		Args:              args(cobra.MaximumNArgs(1)),
		ValidArgsFunction: a.completeAgentBases,
		RunE: func(c *cobra.Command, names []string) error {
			for _, o := range merge {
				if _, err := objectDir(o); err != nil {
					return usageError{err}
				}
			}
			cp, err := a.cfg.FindProject(".")
			if err != nil {
				return err
			}
			if cp == nil {
				return config.NotFound("текущий каталог не в проекте — перейдите в каталог проекта (%s\\<проект>) "+
					"или укажите его: one -C <каталог> push", a.cfg.Conf)
			}
			name := cp.Prod
			if len(names) == 1 {
				name = names[0]
			}
			b, cl, err := a.agentBase(name, "доставка")
			if err != nil {
				return err
			}
			if b.Role == config.RoleProd && !allowProd {
				return config.Refused("%s — рабочая база (role: prod): доставка на неё — только с --allow-prod", b.Name)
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
			req := agent.OpRequest{Op: "push", Args: map[string]any{"file": remote, "wait": wait.String()}}
			if len(merge) > 0 {
				req.Args["mode"], req.Args["objects"] = "merge", merge
			}
			if noBackup {
				req.Args["backup"] = false
			}
			if message != "" {
				req.Args["message"] = message
			}
			say(a, c, "%s → %s (агент %s)", cf, b.Name, b.Agent.Name)
			if !a.preview {
				say(a, c, "загружаю .cf на агента: %s", remote)
				if _, err := cl.Upload(ctx, cf, remote); err != nil {
					return err
				}
				defer func() { // the .cf of the base after stays there, not ours
					dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
					defer cancel()
					if err := cl.Delete(dctx, remote); err != nil {
						say(a, c, "загруженный .cf остался на агенте: %v", err)
					}
				}()
			}
			done, err := a.agentOp(c, b, cl, req)
			if err != nil || a.preview {
				return err
			}
			var res agent.PushResult
			if err := done.Decode(&res); err != nil {
				return err
			}
			if res.Backup != "" {
				say(a, c, "бэкап на агенте: %s", res.Backup)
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
			r, err := a.pushCheck(c, cp, after, snap, subject, merge)
			if a.json {
				return errors.Join(printJSON(c, map[string]any{
					"op": done.ID, "backup": res.Backup, "cf": res.CF, "file": after,
					"terminated": res.Terminated, "report": r,
				}), err)
			}
			if r != nil {
				printReport(c.OutOrStdout(), r, subject)
			}
			return err
		},
	}
	f := c.Flags()
	f.StringVar(&cf, "cf", "", ".cf вместо выпущенного из HEAD")
	f.StringSliceVar(&merge, "merge", nil, "только эти объекты (Catalog.Товары); иначе — загрузка целиком")
	f.StringVar(&message, "message", "", "что увидят пользователи (по умолчанию — про обновление)")
	f.DurationVar(&wait, "wait", 5*time.Minute, "сколько ждать, пока пользователи выйдут сами")
	f.BoolVar(&noBackup, "no-backup", false, "без бэкапа .dt перед загрузкой")
	f.BoolVar(&allowProd, "allow-prod", false, "доставить на рабочую базу (role: prod)")
	return c
}

// completeAgentBases offers the bases reached through an agent.
func (a *app) completeAgentBases(c *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	if err := a.setup(c); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for name, b := range a.cfg.Bases {
		if b.Agent != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, cobra.ShellCompDirectiveNoFileComp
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
		return "", config.Refused("нет .cf из HEAD (%s) в %s: выпустите его — one release, или укажите --cf",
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
	folder, err := data.Kind(kind)
	if err != nil { // the kinds data knows are the common ones; the rest add an s
		folder = kind + "s"
		if kind == "FilterCriterion" {
			folder = "FilterCriteria"
		}
	}
	return folder + "/" + name, nil
}

// pushCheck compares the base's .cf after a push with git, as one pull
// does: the whole of it, or with merge only the objects delivered. snap is
// the folder of the snapshot (empty: prod's), subject names the base.
func (a *app) pushCheck(c *cobra.Command, cp *config.Project, cf, snap string, subject prod.Subject,
	merge []string,
) (*prod.Report, error) {
	j, err := a.job(c, cp, prod.Source{Path: cf, Project: cp.Name})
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
		return nil, fmt.Errorf("доставлено, но сверка с git не сделана (.cf базы — %s): %w", cf, err)
	}
	if r == nil {
		return nil, nil
	}
	if len(merge) == 0 {
		if !r.Same() {
			return r, fmt.Errorf("после доставки %s отличается от git (%s): выше — что именно", subject.Name, r.Base)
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
	for _, p := range slices.Concat(r.Prod, r.Conflicts, r.Ours, oldPaths(r.Old)) {
		if ours(p) {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		return r, fmt.Errorf("доставленные объекты отличаются от git:\n  %s", strings.Join(bad, "\n  "))
	}
	say(a, c, "доставленные объекты = git; остальные отличия базы — выше, их push не трогал")
	return r, nil
}

func oldPaths(old []prod.Old) []string {
	out := make([]string, len(old))
	for i, o := range old {
		out[i] = o.Path
	}
	return out
}

// agentBaseDump saves a base through its agent: base.dump there, then the
// .dt downloaded.
func (a *app) agentBaseDump(c *cobra.Command, b *config.Base, out string) error {
	cl, err := agentClient(b.Agent)
	if err != nil {
		return err
	}
	if out == "" {
		out = fmt.Sprintf("%s-%s.dt", b.Name, time.Now().Format("20060102-150405"))
	}
	file, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	done, err := a.agentOp(c, b, cl, agent.OpRequest{Op: "base.dump"})
	if err != nil || a.preview {
		return err
	}
	if len(done.Files) == 0 {
		return fmt.Errorf("агент %s: выгрузка %s без файла", b.Agent.Name, b.Name)
	}
	say(a, c, "скачиваю %s", done.Files[0])
	if err := cl.Download(c.Context(), done.Files[0], file); err != nil {
		return err
	}
	return a.printPath(c, "dt", file)
}

// agentLoad loads a .cf into a base through its agent: the file goes to the
// agent's files, cfg.load loads it there, and the upload is deleted after.
// Prod takes one push, with its backup, lock and check.
func (a *app) agentLoad(c *cobra.Command, b *config.Base, cf string, updateDB bool) error {
	if b.Role == config.RoleProd {
		return config.Refused("%s — рабочая база: .cf на неё доставляет one push (бэкап, запрет входа, сверка с git)",
			b.Name)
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
	ctx := c.Context()
	remote := fmt.Sprintf("%s-load-%s.cf", b.Name, time.Now().Format("20060102-150405"))
	say(a, c, "%s → %s (агент %s)", file, b.Name, b.Agent.Name)
	if !a.preview {
		say(a, c, "загружаю .cf на агента: %s", remote)
		if _, err := cl.Upload(ctx, file, remote); err != nil {
			return err
		}
		defer func() {
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if err := cl.Delete(dctx, remote); err != nil {
				say(a, c, "загруженный .cf остался на агенте: %v", err)
			}
		}()
	}
	req := agent.OpRequest{Op: "cfg.load", Args: map[string]any{"file": remote, "update_db": updateDB}}
	_, err = a.agentOp(c, b, cl, req)
	return err
}
