// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

func newEpfCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "epf",
		Short: "Внешние обработки и отчёты: собрать из файлов, разобрать в файлы",
		Long: `Внешние обработки (.epf) и отчёты (.erf) ↔ их XML-исходники. Собирает и разбирает
Конфигуратор (--platform, по умолчанию самый новый) в своей пустой базе
` + "`%LOCALAPPDATA%\\one\\epf\\<версия>`" + `: базы проекта не нужны и не трогаются.`,
	}
	c.AddCommand(newEpfBuildCmd(a), newEpfUnpackCmd(a))
	return c
}

func newEpfBuildCmd(a *app) *cobra.Command {
	var out string
	c := &cobra.Command{
		Use:   "build <каталог|файл.xml>",
		Short: "Собрать внешнюю обработку или отчёт из XML-файлов",
		Long: `Собирает .epf (или .erf для отчёта) из XML-выгрузки: каталог, где лежит один
корневой файл <Имя>.xml рядом с папкой <Имя>, или сам этот файл. По умолчанию
пишет <Имя>.epf в текущий каталог; файл заменяется целиком, когда сборка
удалась.`,
		Example: `  one epf build src\ЗагрузкаЦен
  one epf build src\ЗагрузкаЦен\ЗагрузкаЦен.xml -o C:\Temp\ЗагрузкаЦен.epf`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			root, ext, err := externalRoot(operands[0])
			if err != nil {
				return err
			}
			if out == "" {
				out = strings.TrimSuffix(filepath.Base(root), filepath.Ext(root)) + ext
			}
			if out, err = filepath.Abs(out); err != nil {
				return err
			}
			r, dir, err := a.epfRunner(c)
			if err != nil {
				return err
			}
			conn, unlock, err := platform.Scratch(c.Context(), r, dir)
			if err != nil {
				return err
			}
			defer unlock()
			if a.preview {
				return r.BuildExternal(c.Context(), conn, root, out)
			}
			tmp, err := os.MkdirTemp(dir, "build-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(tmp) //nolint:errcheck // a temporary folder
			built := filepath.Join(tmp, filepath.Base(out))
			if err := r.BuildExternal(c.Context(), conn, root, built); err != nil {
				return err
			}
			data, err := os.ReadFile(built)
			if err != nil {
				return fmt.Errorf("файл не собран: %w", err)
			}
			if err := fileflow.ReplaceBytes(out, data, 0o644); err != nil {
				return err
			}
			return a.printPath(c, "file", out)
		},
	}
	c.Flags().StringVarP(&out, "output", "o", "", "файл .epf или .erf (по умолчанию <Имя>.epf здесь)")
	return c
}

func newEpfUnpackCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "unpack <файл.epf|файл.erf>",
		Short: "Разобрать внешнюю обработку или отчёт в XML-файлы",
		Long: `Разбирает .epf или .erf в XML-файлы иерархического формата: <Имя>.xml и папка
<Имя>. По умолчанию — в каталог с именем файла в текущем каталоге. Каталог
должен быть пуст или не существовать: разбор поверх старых файлов оставил
бы удалённые из обработки модули и формы.`,
		Example: `  one epf unpack ЗагрузкаЦен.epf
  one epf unpack C:\Temp\Отчёт.erf -d src\Отчёт`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(c *cobra.Command, operands []string) error {
			file, err := filepath.Abs(operands[0])
			if err != nil {
				return err
			}
			if !fileflow.Exists(file) {
				return config.NotFound("нет файла %s", file)
			}
			if dir == "" {
				dir = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
			}
			if dir, err = filepath.Abs(dir); err != nil {
				return err
			}
			if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
				return config.Refused("каталог %s не пуст — укажите другой -d или очистите его", dir)
			}
			r, state, err := a.epfRunner(c)
			if err != nil {
				return err
			}
			conn, unlock, err := platform.Scratch(c.Context(), r, state)
			if err != nil {
				return err
			}
			defer unlock()
			// An existing folder gets <Имя>.xml by the name inside the file;
			// a missing one would be taken for the root file's name.
			if !a.preview {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			if err := r.DumpExternal(c.Context(), conn, file, dir); err != nil {
				return err
			}
			return a.printPath(c, "dir", dir)
		},
	}
	c.Flags().StringVarP(&dir, "dir", "d", "", "каталог для файлов (по умолчанию по имени файла)")
	return c
}

// epfRunner is the Designer that builds and unpacks external processors,
// and the folder of its empty base.
func (a *app) epfRunner(c *cobra.Command) (*platform.Runner, string, error) {
	p, err := platform.PickDesigner(platform.Installed(platform.Roots()), a.cfg.Platform)
	if err != nil {
		return nil, "", config.NotFound("%v", err)
	}
	r := &platform.Runner{
		Exe: p.Designer(), LogDir: stateDir("logs"), Preview: a.preview, Verbose: a.verbose,
		Quiet: a.quiet, Timeout: a.cfg.Timeout, Out: c.ErrOrStderr(),
	}
	return r, stateDir("epf", p.Version), nil
}

// externalRoot is the root file of the XML source of an external processor
// or report, given as the file or the folder that holds it, with the
// extension of the file it builds into.
func externalRoot(path string) (root, ext string, err error) {
	root, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", "", config.NotFound("нет %s", root)
	}
	if info.IsDir() {
		roots, err := filepath.Glob(filepath.Join(root, "*.xml"))
		if err != nil {
			return "", "", err
		}
		if len(roots) != 1 {
			return "", "", config.NotFound("в %s %d файлов .xml, а нужен один корневой <Имя>.xml — "+
				"укажите его", root, len(roots))
		}
		root = roots[0]
	}
	data, err := os.ReadFile(root)
	if err != nil {
		return "", "", err
	}
	switch {
	case bytes.Contains(data, []byte("<ExternalReport ")):
		return root, ".erf", nil
	case bytes.Contains(data, []byte("<ExternalDataProcessor ")):
		return root, ".epf", nil
	}
	return "", "", config.Refused("%s — не корневой файл внешней обработки или отчёта", root)
}
