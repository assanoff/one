// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

func newDeployCmd(a *app) *cobra.Command {
	var base string
	var o project.DeployOptions
	c := &cobra.Command{
		Use:   "deploy",
		Short: "Файлы проекта → основная конфигурация X-dev, проверка модулей",
		Long: `Загружает в основную конфигурацию базы объекты, которыми она отличается от
рабочего дерева, каждый объект целиком. Что в базе на самом деле, one
узнаёт выгрузкой в .one\base: первый раз полной, дальше — только объектов,
изменённых с прошлого раза. Поэтому видно и то, что меняли мимо one:
загруженный руками .cf, восстановленный .dt, правку в Конфигураторе.

Отличие загружается, если файл изменился после прошлой загрузки или в базе
старая версия файла из git (или его нет). Правки базы, которых нет ни в
файлах, ни в git, — отказ (код 5): нужны — one cfg export и коммит; не
нужны — --overwrite. Полностью — с --full, после удаления файлов, при
изменении Configuration.xml или модулей конфигурации (Ext/).
Затем проверка модулей и, с --update-db, обновление конфигурации БД.
Конфигуратор этой базы на время работы закройте.`,
		Example: `  one deploy                  загрузить изменения и проверить модули
  one deploy --update-db      то же и обновить конфигурацию базы данных
  one deploy -n               какие объекты будут загружены`,
		Args: args(cobra.NoArgs),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, config.KindDev, true)
			if err != nil {
				return err
			}
			unlock, err := p.Lock()
			if err != nil {
				return err
			}
			defer unlock()
			pl, err := p.Deploy(c.Context(), o)
			if err != nil || !a.json {
				return err
			}
			return printJSON(c, pl)
		},
	}
	f := c.Flags()
	f.StringVarP(&base, "base", "b", "", "база вместо X-dev проекта")
	f.BoolVar(&o.Full, "full", false, "полная загрузка вместо частичной")
	f.BoolVar(&o.Overwrite, "overwrite", false, "загружать поверх правок, сделанных в самой базе")
	f.BoolVar(&o.UpdateDB, "update-db", false, "обновить конфигурацию базы данных")
	f.BoolVar(&o.NoCheck, "no-check", false, "не проверять модули")
	f.BoolVar(&o.Extended, "extended", false, "расширенная проверка модулей")
	return c
}

func newReleaseCmd(a *app) *cobra.Command {
	var base string
	var o project.ReleaseOptions
	c := &cobra.Command{
		Use:   "release [файл.cf|каталог]",
		Short: "Выпускает .cf из коммита: загрузка, обновление БД, сверка с git",
		Long: `.cf выпускается только из коммита: при незакоммиченных изменениях команда
откажется ещё до загрузки. Изменения загружаются в X-dev, конфигурация БД
обновляется, права ролей базы сравниваются с git (полная загрузка из XML в
8.3.27 может их расширить).

Потом .cf выгружается в .one\release проекта и сверяется с коммитом, как
one pull сверяет прод: загрузка верит тому, что one помнит о базе, сверка —
нет. Чего из git в базе нет (старая версия файла, файла нет) — дозагружается,
и сверка повторяется; правки базы, которых нет в git, — отказ: нужны — one
cfg export и коммит, не нужны — one deploy --full. Код 1, если выпуск не
равен коммиту; в каталог выпусков попадает только равный.

Куда: аргумент, иначе ONE_CF_PATH из .env проекта, иначе artifacts
(ONE_ARTIFACTS или artifacts в файле настроек). В каталоге файл получает имя
<проект>-<дата-время>-<коммит>.cf: по хешу видно, что лежит в базе.
Путь к .cf — в stdout.`,
		Example: `  one release                           .cf в каталог выпусков (artifacts)
  one release C:\1C\artifacts\shop-fix.cf в этот файл
  one release -n                        что будет сделано`,
		Args: args(cobra.MaximumNArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			p, err := a.project(c, base, config.KindDev, true)
			if err != nil {
				return err
			}
			cp, _ := a.cfg.FindProject(".")
			switch {
			case len(operands) == 1:
				o.Target = operands[0]
			case cp != nil && cp.Env("ONE_CF_PATH") != "":
				o.Target = cp.Env("ONE_CF_PATH")
			default:
				dir, err := a.cfg.Need("artifacts", "каталог аргументом (one release <каталог>)",
					"ONE_CF_PATH в .env проекта")
				if err != nil {
					return err
				}
				o.Target = dir + `\`
			}
			unlock, err := p.Lock()
			if err != nil {
				return err
			}
			defer unlock()
			o.Verify = func(ctx context.Context, cf string) ([]string, error) {
				return a.verifyRelease(c, p, cf)
			}
			file, err := p.Release(c.Context(), o)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, map[string]string{"cf": file})
			}
			_, err = fmt.Fprintln(c.OutOrStdout(), file)
			return err
		},
	}
	f := c.Flags()
	f.StringVarP(&base, "base", "b", "", "база вместо X-dev проекта")
	f.BoolVar(&o.NoCheck, "no-check", false, "не проверять модули при загрузке")
	return c
}

// verifyRelease compares a release with HEAD as one push checks a base: the
// .cf dumped into a snapshot of its own (.one\release) and compared with
// git. It returns the files of git the release lacks, an older version or
// none, which a load brings; edits git does not have are refused.
func (a *app) verifyRelease(c *cobra.Command, p *project.Project, cf string) ([]string, error) {
	j := &prod.Job{
		Src: prod.Source{Path: cf, Project: p.Name}, P: p,
		Dir: filepath.Join(p.Root, ".one", "release"), Of: prod.Release,
	}
	r, err := prod.Pull(c.Context(), j, false)
	if err != nil {
		return nil, fmt.Errorf("сверка выпуска с git не сделана — .cf не выпущен: %w", err)
	}
	if r == nil || r.Same() {
		return nil, nil
	}
	printReport(a.progress(c), r, prod.Release)
	if bad := slices.Concat(r.Prod, r.Conflicts); len(bad) > 0 {
		return nil, fmt.Errorf("в %s правки, которых нет в git (файлов: %d) — .cf не выпущен:\n  %s\n"+
			"нужны — one cfg export и коммит; не нужны — one deploy --full; потом one release",
			p.Base.Name, len(bad), strings.Join(firstN(bad, 20), "\n  "))
	}
	return slices.Concat(r.Ours, oldPaths(r.Old)), nil
}

// firstN is at most n of list, with a line for the rest.
func firstN(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	return append(slices.Clone(list[:n]), fmt.Sprintf("… и ещё %d", len(list)-n))
}
