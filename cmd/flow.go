// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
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
		Long: `Загружает правки файлов проекта в его базу разработки, у проекта shop это shop-one, и проверяет
модули. Сначала сверяет базу с файлами, поэтому видит и то, что меняли мимо one: загруженный .cf,
правку в Конфигураторе.

Правки базы, которых нет ни в файлах, ни в git, дают отказ (код 5): нужные выгрузит one cfg export,
ненужные затрет --overwrite. Новый объект, свойство конфигурации и роль собираются в служебной базе,
это на несколько минут дольше. Конфигуратор базы на это время закройте.`,
		Example: `  one load                загрузить правки и проверить модули
  one load --update-db    то же и обновить базу данных, как F7
  one load -n             что будет загружено`,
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
			if err != nil {
				return err
			}
			if o.UpdateDB {
				p.Done("Конфигурация базы данных %s обновлена", p.Base.Name)
			}
			a.sayNext(c, p.Base)
			if a.json {
				return printJSON(c, pl)
			}
			return nil
		},
	}
	f := c.Flags()
	a.baseFlag(c, &base, here, notProjects)
	f.BoolVar(&o.Full, "full", false, "загрузить все из XML: может расширить права ролей")
	f.BoolVar(&o.Merge, "merge", false, "собрать правку в служебной базе, даже если это не нужно")
	f.BoolVar(&o.Overwrite, "overwrite", false, "поверх правок, сделанных в самой базе")
	f.BoolVar(&o.UpdateDB, "update-db", false, "обновить базу данных, как F7")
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
		Long: `Выпускает .cf из коммита: загружает в X-one то, чего в ней нет, выгружает .cf и сверяет его с
коммитом. В каталог выпусков попадает только равный, путь к нему печатается в stdout.

Незакоммиченные изменения и правки в базе, которых нет в git, дают отказ (код 5). Место без -o:
ONE_CF_PATH из .env проекта, иначе каталог artifacts из настроек.`,
		Example: `  one release                                  .cf в каталог выпусков
  one release -o C:\1C\artifacts\shop-fix.cf   в этот файл
  one release -n                               что будет сделано`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			if err := checkTarget(o.Target); err != nil {
				return err
			}
			p, err := a.project(c, base, true)
			if err != nil {
				return err
			}
			cp, _ := a.cfg.FindProject(".")
			switch {
			case o.Target != "":
			case cp != nil && cp.Env("ONE_CF_PATH") != "":
				o.Target = cp.Env("ONE_CF_PATH")
				if err := checkTarget(o.Target); err != nil {
					return fmt.Errorf("ONE_CF_PATH в .env проекта: %w", err)
				}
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
			if _, err := fmt.Fprintln(c.OutOrStdout(), file); err != nil {
				return err
			}
			// one push takes the .cf from the folder of the releases.
			if cp != nil && a.viaAgent(cp) && !a.preview && !c.Flags().Changed("output") {
				next := "one push"
				if a.cfg.Bases[strings.ToLower(cp.Prod)].Role == config.RoleProd {
					next += " --allow-prod"
				}
				say(a, c, "дальше: %s", next)
			}
			return nil
		},
	}
	f := c.Flags()
	a.baseFlag(c, &base, here, notProjects)
	outputFlag(c, &o.Target, "файл|каталог: по умолчанию каталог выпусков")
	f.BoolVar(&o.NoCheck, "no-check", false, "не проверять модули")
	return c
}

// checkTarget refuses a place for a .cf that names a folder which is not there:
// without a slash at its end it would become a file without an extension.
func checkTarget(target string) error {
	if target == "" || filepath.Ext(target) != "" || os.IsPathSeparator(target[len(target)-1]) || fileflow.Exists(target) {
		return nil
	}
	return betterCall("каталога %s нет. Создать его и положить .cf туда: one release -o %s", target, quoted(target+"/"))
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
