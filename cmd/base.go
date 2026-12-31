// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/fileflow"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// fileBase is the file base a name stands for, whether or not it exists yet:
// a folder, or any other name a base has (config.Resolve). A server base or a
// .cf is refused: one makes and removes only file bases.
func (a *app) fileBase(name string, kind config.Kind) (*config.Base, error) {
	if config.IsFolder(name) {
		b, err := a.cfg.Folder(name)
		return a.took(b), err
	}
	b, err := a.resolve(name, kind)
	if err != nil {
		return nil, err
	}
	if b.File == "" {
		return nil, config.Refused("база %s не файловая (%s): эта команда работает только с "+
			"файловыми, с серверными работают через агента", b.Name, b.Connection())
	}
	return b, nil
}

// existing is fileBase for a base that must be there.
func (a *app) existing(name string, kind config.Kind) (*config.Base, error) {
	b, err := a.fileBase(name, kind)
	if err != nil {
		return nil, err
	}
	if !ib.IsBase(b.File) {
		return nil, a.cfg.NoBase(b)
	}
	return b, nil
}

func newBaseCreateCmd(a *app) *cobra.Command {
	var from string
	c := &cobra.Command{
		Use:   "create <имя|каталог> [--from <файл.cf|файл.dt>]",
		Short: "Создание файловой базы: пустой, из .cf или из .dt",
		Long: `Создает файловую базу, пустую или из файла. Имя вроде shop-one ставит ее на место по соглашению, в
каталог баз; путь задает каталог сам. Каталог, где база уже есть, не меняется.`,
		Example: `  one base create shop-one
  one base create shop --from shop.cf
  one base create C:\Temp\copy --from shop.dt`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			b, err := a.fileBase(operands[0], config.KindDev)
			if err != nil {
				return err
			}
			if err := b.Writable(false); err != nil {
				return err
			}
			if from != "" {
				if from, err = filepath.Abs(from); err != nil {
					return err
				}
			}
			r, err := a.runner(c, b, "")
			if err != nil {
				return err
			}
			switch { // from a file it may take long
			case from != "":
				say(a, c, "Создание базы %s из %s", b.Name, filepath.Base(from))
			case a.preview:
				say(a, c, "Создание пустой базы %s", b.Name)
			}
			if err := createBase(c, r, b, from); err != nil {
				return err
			}
			if err := a.forget(b.File); err != nil {
				return err
			}
			if err := a.printPath(c, "base", b.File, "База "+b.Name+" создана"); err != nil {
				return err
			}
			a.sayNext(c, b)
			return nil
		},
	}
	c.ValidArgsFunction = operands(a.completeBase(absent))
	c.Flags().StringVar(&from, "from", "", "файл: .cf или .dt, из которого создать")
	return c
}

// createBase is ib.Create; when half a base is left, the error has the command
// that removes it.
func createBase(c *cobra.Command, r *platform.Runner, b *config.Base, from string) error {
	was := ib.IsBase(b.File)
	err := ib.Create(c.Context(), r, b.File, from)
	if err != nil && !was && ib.IsBase(b.File) {
		return fmt.Errorf("%w\nосталась недоделанная база, убрать ее: %s", err, callLine([]string{"base", "rm", b.File}))
	}
	return err
}

// forget has the projects whose base is at file forget that it has their
// files: another is there now.
func (a *app) forget(file string) error {
	ps, _ := a.projects(nil, true, "") // no folder of them is no error here
	if here, _ := a.cfg.FindProject("."); here != nil {
		ps = append(ps, here)
	}
	for _, cp := range ps {
		dev, err := a.cfg.BaseOf(cp, config.KindDev)
		if err != nil || !dev.At(file, "", "") {
			continue
		}
		p := &project.Project{Root: cp.Dir, Name: cp.Name, Base: dev, Preview: a.preview}
		if err := p.ForgetState(); err != nil {
			return err
		}
	}
	return nil
}

func newBaseCopyCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:        "copy <из> <в>",
		SuggestFor: []string{"clone"},
		Short:      "Копия файловой базы",
		Long: `Копирует файловую базу в каталог, где базы еще нет. Исходная должна быть закрыта: Конфигуратор,
клиент, COM-соединение. Пользователи у копии те же, а под учетной записью исходной базы ее
открывает -b <из>@<в>.`,
		Example: `  one base copy shop C:\Temp\shop-copy
  one base copy shop C:\Temp\shop-copy -n`,
		Args: args(2, 2),
		RunE: func(c *cobra.Command, operands []string) error {
			from, err := a.existing(operands[0], config.KindData)
			if err != nil {
				return err
			}
			to, err := a.fileBase(operands[1], config.KindData)
			if err != nil {
				return err
			}
			if err := to.Writable(false); err != nil {
				return err
			}
			if ib.IsBase(to.File) {
				return config.Refused("в %s уже есть база: укажите другой каталог или сначала удалите ее, one base rm", to.File)
			}
			say(a, c, "Копирование %s в %s", from.Name, a.short(to.File))
			if a.preview {
				return nil
			}
			start := time.Now()
			if err := ib.Copy(from.File, to.File); err != nil {
				return err
			}
			result := fmt.Sprintf("Скопировано за %s", max(time.Second, time.Since(start).Round(time.Second)))
			if from.User != "" {
				result += fmt.Sprintf(", под учетной записью %s ее открывает -b %s", from.Name, quoted(from.Name+"@"+to.File))
			}
			return a.printPath(c, "base", to.File, result)
		},
	}
	c.ValidArgsFunction = operands(a.completeBase(fileThere), anyFile)
	return c
}

func newBaseRmCmd(a *app) *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "rm <имя|каталог>",
		Short: "Удаление файловой базы (роль dev, scratch или создана one)",
		Long: `Удаляет файлы файловой базы, а если в каталоге больше ничего нет, и его. Спрашивает подтверждение,
без терминала нужен --yes. Открытую базу не удаляет.

Удаляет базы с ролью dev (X-one) и scratch, без роли только созданные самим one. Базы, описанные в
настройках как data, test или prod, не удаляет.`,
		Example: `  one base rm C:\Temp\shop-copy
  one base rm shop-copy --yes`,
		Args: args(1, 1),
		RunE: func(c *cobra.Command, operands []string) error {
			b, err := a.existing(operands[0], config.KindDev)
			if err != nil {
				return err
			}
			if !removable(b) {
				role := string(b.Role)
				if role == "" {
					role = "не указана"
				}
				return config.Refused("у базы %s роль %s: one удаляет базы с ролью dev или scratch, а без роли в настройках "+
					"те, что создал сам (для другой опишите ее в %s с role: scratch)", b.Name, role, a.cfg.File)
			}
			if err := a.confirm(c, yes, "Удалить базу %s (%s)?", b.Name, b.File); err != nil {
				return err
			}
			if a.preview {
				say(a, c, "Удаление базы %s (%s)", b.Name, a.short(b.File))
				left, err := ib.Foreign(b.File)
				a.sayForeign(c, b, left)
				return err
			}
			left, err := ib.Remove(b.File)
			if err != nil {
				return err
			}
			a.sayForeign(c, b, left)
			say(a, c, "База %s удалена", b.Name)
			return nil
		},
	}
	c.ValidArgsFunction = operands(a.completeBase(removable))
	c.Flags().BoolVarP(&yes, "yes", "y", false, "удалить без вопроса")
	return c
}

// sayForeign names what one base rm leaves in the folder of the base.
func (a *app) sayForeign(c *cobra.Command, b *config.Base, left []string) {
	if len(left) > 0 {
		say(a, c, "Каталог %s остается, в нем не только файлы базы: %s", a.short(b.File), strings.Join(left, ", "))
	}
}

func newBaseDumpCmd(a *app) *cobra.Command {
	var base, out string
	var keep, detach bool
	c := &cobra.Command{
		Use:        "dump [база] [-o <файл.dt>]",
		SuggestFor: []string{"backup"},
		Short:      "Выгрузка базы в .dt",
		Long: `Выгружает базу в .dt: файловую на этой машине, серверную через агента (право act, на рабочей
prod-act).

Агенту нужна база без сеансов, иначе отказ с их списком. Файл one скачивает, на агенте он тоже
остается. С --keep не скачивает: копия перед F7 нужна на сервере, а весит десятки гигабайт.`,
		Example: `  one base dump shop-one -o C:\Temp\shop-one.dt
  one base dump shop-prod --keep    копия перед F7
  one base dump shop-prod -d        в фоне; скачать: one job get <номер>`,
		RunE: func(c *cobra.Command, _ []string) error {
			if detach && out != "" {
				return getLater(out)
			}
			b, err := a.resolve(base, config.KindData)
			if err != nil || b.Agent == nil {
				if b, err = a.existing(base, config.KindData); err != nil {
					return err
				}
			}
			if err := notDetached(b, detach); err != nil {
				return err
			}
			a.standsIn(c, b)
			if a.background(c, detach) {
				cl, err := agentClient(b.Agent)
				if err != nil {
					return err
				}
				return a.detach(c, b, cl, agent.OpRequest{Op: "base.dump"})
			}
			if keep {
				if b.Agent == nil {
					return wrongCall(c, "--keep есть только у базы через агента, а %s на этой машине: файл задает -o", b.Name)
				}
				return a.dumpKept(c, b)
			}
			file, err := a.dumpFile(out, b, ".dt")
			if err != nil {
				return err
			}
			if err := a.dump(c, b, file); err != nil {
				return err
			}
			return a.printPath(c, "dt", file, "База "+b.Name+" выгружена")
		},
	}
	a.baseWord(c, &base, dumpable)
	outputFlag(c, &out, "файл: .dt, по умолчанию в текущем каталоге, а из проекта в каталоге выпусков")
	c.Flags().BoolVar(&keep, "keep", false, "через агента: оставить .dt на сервере, не скачивать")
	detachFlag(c, &detach)
	exclusive(c, "output", "keep")
	return c
}

func newBaseRestoreCmd(a *app) *cobra.Command {
	var base, from string
	var yes bool
	c := &cobra.Command{
		Use:   "restore <база> --from <файл.dt>",
		Short: "Загрузка .dt в файловую базу",
		Long: `Загружает .dt в файловую базу: ее конфигурация, данные и пользователи заменяются. Нет базы, создает.
Поверх существующей спрашивает, без терминала нужен --yes. Рабочие базы не меняет.

В копии рабочей базы остаются ее обмены и регламентные задания: до открытия клиентом переключите
обмены на заглушки.`,
		Example: `  one base restore shop --from shop.dt          копия с данными рядом с shop-one
  one base restore shop --from shop.dt --yes    заменить без вопроса`,
		RunE: func(c *cobra.Command, _ []string) error {
			if base == "" {
				return noBaseNamed(c)
			}
			b, err := a.fileBase(base, config.KindData)
			if err != nil {
				return err
			}
			if err := b.Writable(false); err != nil {
				return err
			}
			file, err := filepath.Abs(from)
			if err != nil {
				return err
			}
			if !a.preview && !fileflow.Exists(file) {
				return config.NotFound("нет файла %s", file)
			}
			r, err := a.runner(c, b, "")
			if err != nil {
				return err
			}
			if !ib.IsBase(b.File) {
				say(a, c, "Создание базы %s из %s", b.Name, filepath.Base(file))
				err = createBase(c, r, b, file)
			} else {
				if err := a.confirm(c, yes, "Заменить базу %s (%s) содержимым %s?", b.Name, b.File, file); err != nil {
					return err
				}
				cn, cerr := conn(b)
				if cerr != nil {
					return cerr
				}
				err = ib.Restore(c.Context(), r, cn, file)
			}
			if err := cmp.Or(err, a.forget(b.File)); err != nil || a.preview {
				return err
			}
			say(a, c, "В базе %s теперь содержимое %s", b.Name, filepath.Base(file))
			a.sayNext(c, b)
			return nil
		},
	}
	a.baseWord(c, &base, restorable)
	byBase := c.Args
	c.Args = func(c *cobra.Command, words []string) error {
		if i := slices.IndexFunc(words, isDT); i >= 0 {
			call := asFlag(words[i], "--from")
			if base == "" && len(words) == 1 {
				call += " БАЗА"
			}
			return betterCall("файл задает --from: %s", call)
		}
		return byBase(c, words)
	}
	c.Flags().StringVar(&from, "from", "", "файл: выгрузка .dt")
	required(c, "from")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "заменить существующую базу без вопроса")
	return c
}

func newBaseOpenCmd(a *app) *cobra.Command {
	var base string
	var designer, thin, thick, jobs bool
	c := &cobra.Command{
		Use:   "open [база] [--thin | --thick | --designer]",
		Short: "Запуск клиента или Конфигуратора",
		Long: `Запускает 1С и не ждет завершения: клиент в том режиме, который задан в конфигурации, или
Конфигуратор. Рабочие базы не открывает.

Регламентные задания в клиенте выключены: копия рабочих данных отправила бы обмены на настоящие
адреса. Включает их --jobs.`,
		Example: `  one base open
  one base open --designer
  one base open shop-copy --thick`,
		RunE: func(c *cobra.Command, _ []string) error {
			kind, mode, opts := config.KindData, "ENTERPRISE", runOpts{thick: thick, jobs: jobs}.args("")
			if designer {
				kind, mode, opts = config.KindDev, "DESIGNER", nil
			}
			b, err := a.existing(base, kind)
			if err != nil {
				return err
			}
			if b.Role == config.RoleProd {
				return config.Refused("база %s рабочая (role: prod), one ее не открывает", b.Name)
			}
			a.standsIn(c, b)
			r, cn, err := a.runnerConn(c, b, "")
			if err != nil {
				return err
			}
			pid, err := r.Launch(c.Context(), cn, mode, thin, opts...)
			if err != nil {
				return err
			}
			if a.preview {
				say(a, c, "Запуск %s с базой %s", map[bool]string{true: "Конфигуратора", false: "клиента 1С"}[designer], b.Name)
				return nil
			}
			if a.json {
				return printJSON(c, map[string]any{"base": b.File, "pid": pid})
			}
			say(a, c, "1С запущена с базой %s, процесс %d", b.Name, pid)
			return nil
		},
	}
	a.baseWord(c, &base, fileHere)
	f := c.Flags()
	f.BoolVar(&designer, "designer", false, "Конфигуратор")
	f.BoolVar(&thin, "thin", false, "тонкий клиент")
	f.BoolVar(&jobs, "jobs", false, "разрешить клиенту регламентные задания")
	f.BoolVar(&thick, "thick", false, "толстый клиент, обычное приложение")
	exclusive(c, "designer", "thin", "thick")
	exclusive(c, "designer", "jobs")
	return c
}

// dump saves the base as the .dt file: on its server by its agent, the .dt
// downloaded, or here.
func (a *app) dump(c *cobra.Command, b *config.Base, file string) error {
	if b.Agent != nil {
		cl, err := agentClient(b.Agent)
		if err != nil {
			return err
		}
		return a.agentFetch(c, b, cl, agent.OpRequest{Op: "base.dump"}, file)
	}
	r, cn, err := a.runnerConn(c, b, "")
	if err != nil {
		return err
	}
	return ib.Dump(c.Context(), r, cn, file)
}

// dumpKept has the agent of b save the base as a .dt and leaves it there.
func (a *app) dumpKept(c *cobra.Command, b *config.Base) error {
	cl, err := agentClient(b.Agent)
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
	say(a, c, "База %s выгружена, файл остался на агенте %s", b.Name, b.Agent.Name)
	if a.json {
		return printJSON(c, map[string]string{"dt": done.Files[0], "agent": b.Agent.Name})
	}
	_, err = fmt.Fprintln(c.OutOrStdout(), done.Files[0])
	return err
}

// say reports a step on standard error, unless -q; with -n it is of a plan.
func say(a *app, c *cobra.Command, format string, args ...any) {
	_, _ = fmt.Fprintf(a.progress(c), platform.Step(a.preview)+format+"\n", args...)
}

// printPath ends a command that made a file or a base: what is done, for a
// person, then its path to stdout, {key: path} with --json. With -n only the
// plan has the place.
func (a *app) printPath(c *cobra.Command, key, path, result string) error {
	if a.preview {
		say(a, c, "результат: %s", a.short(path))
		return nil
	}
	say(a, c, "%s", result)
	if a.json {
		return printJSON(c, map[string]string{key: path})
	}
	_, err := fmt.Fprintln(c.OutOrStdout(), path)
	return err
}
