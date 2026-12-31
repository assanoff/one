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

	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

func newLoadCmd(a *app) *cobra.Command {
	var base string
	var o project.DeployOptions
	c := &cobra.Command{
		Use:        "load",
		SuggestFor: []string{"apply", "import"},
		Short:      "Загрузка правок проекта в базу разработки и проверка модулей",
		Long: `Загружает в основную конфигурацию базы объекты, которыми она отличается от
рабочего дерева, каждый объект целиком. Состояние базы one определяет выгрузкой
в .one\base: в первый раз полной, затем только объектов, измененных с прошлого
раза. Поэтому учитываются и изменения в обход one: загруженный вручную .cf,
восстановленный .dt, правка в Конфигураторе.

Отличие загружается, если файл изменился после прошлой загрузки или в базе
старая версия файла из git (или его нет). Правки базы, которых нет ни в файлах,
ни в git, дают отказ (код 5): нужные выгружает one cfg export, затем коммит;
ненужные затирает --overwrite.

Способ загрузки one выбирает сам и сообщает причину:

  частично из XML            изменены объекты и модули конфигурации (Ext/);
  через служебную базу       изменены Configuration.xml (новый объект, версия)
                             или роль, удалены файлы, задан --merge;
  полностью из XML           в базе еще нет конфигурации, задан --full.

При загрузке Configuration.xml платформа 8.3.27 перечитывает всю выгрузку и
расширяет права ролей. Поэтому такая правка собирается в служебной базе
.one\merge объединением конфигураций, где берутся только измененные объекты.
Сборка сверяется с рабочим деревом: равная загружается в X-one готовым .cf, при
отличиях отказ (код 5), X-one не изменена. Это дольше на несколько минут.

Затем проверяются модули и, с --update-db, обновляется конфигурация базы данных.
Пока проверка не пройдена, следующий one load повторяет ее, даже если
загружать нечего.
Конфигуратор этой базы на время работы нужно закрыть.`,
		Example: `  one load                    загрузка изменений и проверка модулей
  one load --update-db        то же и обновление конфигурации базы данных
  one load -n                 какие объекты будут загружены и как
  one load --merge            любая правка через служебную базу, со сверкой`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, true)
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
	a.baseFlagAs(c, &base, here, "база вместо X-one проекта")
	f.BoolVar(&o.Full, "full", false, "полная загрузка из XML: может расширить права ролей")
	f.BoolVar(&o.Merge, "merge", false, "через служебную базу, даже если хватило бы частичной загрузки")
	f.BoolVar(&o.Overwrite, "overwrite", false, "загружать поверх правок, сделанных в самой базе")
	f.BoolVar(&o.UpdateDB, "update-db", false, "обновить конфигурацию базы данных")
	f.BoolVar(&o.NoCheck, "no-check", false, "не проверять модули")
	f.BoolVar(&o.Extended, "extended", false, "расширенная проверка модулей")
	exclusive(c, "full", "merge")
	return c
}

func newReleaseCmd(a *app) *cobra.Command {
	var base string
	var o project.ReleaseOptions
	c := &cobra.Command{
		Use:        "release [-o <файл.cf|каталог>]",
		SuggestFor: []string{"build"},
		Short:      "Выпуск .cf из коммита",
		Long: `.cf выпускается только из коммита: при незакоммиченных изменениях отказ еще до
загрузки. Изменения загружаются в X-one, как в one load (новые объекты и роли
через служебную базу, права ролей не расширяются), конфигурация базы данных
обновляется, права ролей базы сравниваются с git.

Затем .cf выгружается в .one\release проекта и сверяется с коммитом, как
one diff сверяет прод: загрузка опирается на то, что one помнит о базе, сверка
нет. Файлы из git, которых в базе нет или в ней старая версия, дозагружаются, и
сверка повторяется. Правки базы, которых нет в git, дают отказ: нужные выгружает
one cfg export, затем коммит; ненужные затирает one load --overwrite. Код 1,
если выпуск не равен коммиту; в каталог выпусков попадает только равный.

Место файла: -o, иначе ONE_CF_PATH из .env проекта, иначе artifacts
(ONE_ARTIFACTS или artifacts в файле настроек, по умолчанию <home>/artifacts). В
каталоге файл получает имя <проект>-<дата-время>-<коммит>.cf: по хешу видно, что
лежит в базе. Путь к .cf печатается в stdout.`,
		Example: `  one release                                  .cf в каталог выпусков (artifacts)
  one release -o C:\1C\artifacts\shop-fix.cf   в этот файл
  one release -n                               что будет сделано`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := a.project(c, base, true)
			if err != nil {
				return err
			}
			cp, _ := a.cfg.FindProject(".")
			switch {
			case o.Target != "":
			case cp != nil && cp.Env("ONE_CF_PATH") != "":
				o.Target = cp.Env("ONE_CF_PATH")
			default:
				dir, err := a.cfg.Need("artifacts", "каталог флагом (one release -o <каталог>)",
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
				return a.verifyRelease(ctx, c, p, cf)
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
	a.baseFlagAs(c, &base, here, "база вместо X-one проекта")
	outputFlag(c, &o.Target, "файл .cf или каталог для него (по умолчанию каталог выпусков)")
	f.BoolVar(&o.NoCheck, "no-check", false, "не проверять модули при загрузке")
	return c
}

// verifyRelease compares a release with HEAD as one push checks a base: the
// .cf dumped into a snapshot of its own (.one\release) and compared with
// git. It returns the files of git the release lacks, an older version or
// none, which a load brings; edits git does not have are refused.
func (a *app) verifyRelease(ctx context.Context, c *cobra.Command, p *project.Project, cf string) (
	[]string, error,
) {
	j := &prod.Job{
		Src: prod.Source{Path: cf}, P: p,
		Dir: filepath.Join(p.Root, ".one", "release"), Of: prod.Release, Exact: true,
	}
	r, err := prod.Pull(ctx, j, false)
	if err != nil {
		return nil, fmt.Errorf("сверка выпуска с git не сделана, .cf не выпущен: %w", err)
	}
	if r == nil || r.Same() {
		return nil, nil
	}
	printReport(a.progress(c), r, prod.Release)
	if bad := slices.Concat(r.Prod, r.Conflicts); len(bad) > 0 {
		return nil, fmt.Errorf("в %s правки, которых нет в git (файлов: %d), .cf не выпущен:\n  %s\n"+
			"если они нужны: one cfg export и коммит; если не нужны: one load --overwrite; потом one release",
			p.Base.Name, len(bad), strings.Join(firstN(bad, 20), "\n  "))
	}
	return slices.Concat(r.Ours, r.OldPaths()), nil
}

// firstN is at most n of list, with a line for the rest.
func firstN(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	return append(slices.Clone(list[:n]), fmt.Sprintf("... и еще %d", len(list)-n))
}
