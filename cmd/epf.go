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
		Short: "Внешние обработки и отчеты: сборка и выгрузка в файлы",
		Long: `Собирает внешние обработки (.epf) и отчеты (.erf) из XML-исходников и выгружает
их обратно в файлы. Работает Конфигуратор (--platform, по умолчанию самый новый)
в своей пустой базе %LOCALAPPDATA%\one\epf\<версия>: базы проекта не нужны и не
меняются.`,
	}
	c.AddCommand(newEpfBuildCmd(a), newEpfExportCmd(a))
	return c
}

func newEpfBuildCmd(a *app) *cobra.Command {
	var out string
	c := &cobra.Command{
		Use:   "build <каталог|файл.xml>",
		Short: "Сборка внешней обработки или отчета из XML-файлов",
		Long: `Собирает .epf (или .erf для отчета) из XML-выгрузки: каталог, где лежит один
корневой файл <Имя>.xml рядом с папкой <Имя>, или сам этот файл. По умолчанию
результат пишется в <Имя>.epf текущего каталога; файл заменяется целиком и
только после удачной сборки.`,
		Example: `  one epf build src\ЗагрузкаЦен
  one epf build src\ЗагрузкаЦен\ЗагрузкаЦен.xml -o C:\Temp\ЗагрузкаЦен.epf`,
		Args: args(1, 1),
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
	c.Flags().StringVarP(&out, "output", "o", "", "файл .epf или .erf (по умолчанию <Имя>.epf в текущем каталоге)")
	return c
}

func newEpfExportCmd(a *app) *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "export <файл.epf|файл.erf>",
		Short: "Выгрузка внешней обработки или отчета в XML-файлы",
		Long: `Выгружает .epf или .erf в XML-файлы иерархического формата: <Имя>.xml и папка
<Имя>. По умолчанию в каталог с именем файла в текущем каталоге. Каталог должен
быть пуст или не существовать: выгрузка поверх старых файлов оставила бы модули
и формы, удаленные из обработки.`,
		Example: `  one epf export ЗагрузкаЦен.epf
  one epf export C:\Temp\Отчет.erf -o src\Отчет`,
		Args: args(1, 1),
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
				return config.Refused("каталог %s не пуст – укажите другой -o или очистите его", dir)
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
	c.Flags().StringVarP(&dir, "output", "o", "", "каталог для файлов (по умолчанию по имени файла)")
	return c
}

// epfRunner is the Designer that builds and exports external processors,
// and the folder of its empty base.
func (a *app) epfRunner(c *cobra.Command) (*platform.Runner, string, error) {
	p, err := a.designer(nil)
	if err != nil {
		return nil, "", err
	}
	return a.newRunner(c, p.Designer(), ""), stateDir("epf", p.Version), nil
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
			return "", "", config.NotFound("в %s %d файлов .xml, а нужен один корневой <Имя>.xml – "+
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
	return "", "", config.Refused("%s – не корневой файл внешней обработки или отчёта", root)
}
