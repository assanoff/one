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
		Long: `Создает файловую базу (CREATEINFOBASE): пустую или, с --from, из файла
конфигурации .cf или выгрузки .dt. Место: имя базы из настроек или по соглашению
(X-one, X в каталоге баз) либо путь к каталогу. Каталог, где база уже есть, не
меняется.`,
		Example: `  one base create C:\Temp\try --from shop-20261215-123556-5634642.cf
  one base create C:\Temp\copy --from shop.dt
  one base create shop-one -n`,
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
			if err := ib.Create(c.Context(), r, b.File, from); err != nil {
				return err
			}
			if err := a.forget(b.File); err != nil {
				return err
			}
			return a.printPath(c, "base", b.File)
		},
	}
	c.ValidArgsFunction = operands(a.completeBase(absent))
	c.Flags().StringVar(&from, "from", "", "создать из файла .cf или .dt")
	return c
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
		if err != nil || !strings.EqualFold(filepath.Clean(dev.File), filepath.Clean(file)) {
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
		Long: `Копирует файловую базу в каталог, где базы еще нет. Копируется только 1Cv8.1CD,
сама база; журнал регистрации, индекс полнотекстового поиска и кэши платформа
создаст заново. Открытая база (Конфигуратор, клиент, COM-соединение) не
копируется; пока идет копирование, ее нельзя открыть для записи.

Пользователи у копии те же, что у исходной базы. Чтобы one открывал копию под
учетной записью исходной, база задается как -b <из>@<в>, например
-b shop@C:\Temp\shop-copy.`,
		Example: `  one base copy shop C:\Temp\shop-copy
  one base copy shop-one C:\Temp\shop-one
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
			say(a, c, "Копия базы из %s в %s", from.File, to.File)
			if a.preview {
				return nil
			}
			start := time.Now()
			if err := ib.Copy(from.File, to.File); err != nil {
				return err
			}
			say(a, c, "Скопировано за %s", time.Since(start).Round(time.Second))
			if from.User != "" {
				say(a, c, "Под учетной записью %s: -b %s@%s", from.Name, from.Name, to.File)
			}
			return a.printPath(c, "base", to.File)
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
		Long: `Удаляет файловую базу: файлы платформы в ее каталоге (1Cv8.1CD, журнал, индексы)
и сам каталог, если в нем больше ничего нет. Удаляются базы с ролью dev (X-one)
и scratch, а также те, что создал сам one: base create, base copy, base restore.
Роль в настройках главнее: база, описанная там как data, test или prod, не
удаляется, кто бы ее ни создал. Открытая база не удаляется. Без терминала нужен
--yes.`,
		Example: `  one base rm C:\Temp\shop-copy
  one base rm shop-copy --yes
  one base rm shop-one -n`,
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
			say(a, c, "Удаление базы %s", b.File)
			if a.preview {
				return nil
			}
			left, err := ib.Remove(b.File)
			if err != nil {
				return err
			}
			if len(left) > 0 {
				say(a, c, "В %s остались не файлы платформы, каталог не удален: %s", b.File, strings.Join(left, ", "))
			}
			return nil
		},
	}
	c.ValidArgsFunction = operands(a.completeBase(removable))
	c.Flags().BoolVarP(&yes, "yes", "y", false, "удалить без вопроса")
	return c
}

func newBaseDumpCmd(a *app) *cobra.Command {
	var base, out string
	var keep, detach bool
	c := &cobra.Command{
		Use:        "dump [база] [-o <файл.dt>]",
		SuggestFor: []string{"backup"},
		Short:      "Выгрузка базы в .dt",
		Long: `Выгружает базу в файл .dt (/DumpIB): файловую на этой машине, серверную через
агента. Без базы берется копия с данными X проекта, если она есть, иначе X-one;
без -o создается файл <база>-<дата>-<время>.dt в текущем каталоге.

Базу с agent: в настройках выгружает агент на своем сервере (право act, на проде
prod-act). Сеансов в ней быть не должно, иначе отказ с их списком. Файл .dt
пишется в files\ каталога агента и скачивается. С --keep он не скачивается,
печатается его имя на агенте: копия перед обновлением рабочей базы нужна на
сервере, а ее размер десятки гигабайт. На агенте файл остается и после
скачивания, пока его не удалят (страница агента "Файлы", DELETE /v1/files/<имя>)
или пока не выйдет срок limits.keep-files в agent.yaml.

С -d печатается номер операции, и one выходит, не дожидаясь выгрузки. Файл потом
скачивает one job get.`,
		Example: `  one base dump shop-one -o C:\Temp\shop-one.dt
  one base dump shop-prod --keep      копия перед F7, остается на сервере
  one base dump shop-prod -d          в фоне; скачать: one job get <номер>
  one base dump shop -n`,
		RunE: func(c *cobra.Command, _ []string) error {
			if detach && out != "" {
				return getLater(c, out)
			}
			b, err := a.resolve(base, config.KindData)
			viaAgent := err == nil && b.Agent != nil
			if !viaAgent {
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
				if !viaAgent {
					return wrongCall(c, "--keep есть только у базы через агента, а %s на этой машине: файл задает -o", b.Name)
				}
				return a.dumpKept(c, b)
			}
			file, err := dumpFile(out, b, ".dt")
			if err != nil {
				return err
			}
			if err := a.dump(c, b, viaAgent, file); err != nil {
				return err
			}
			return a.printPath(c, "dt", file)
		},
	}
	a.baseWord(c, &base, dumpable)
	outputFlag(c, &out, "файл .dt (по умолчанию <база>-<дата>-<время>.dt)")
	c.Flags().BoolVar(&keep, "keep", false, "для базы через агента: оставить .dt на сервере, не скачивать")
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
		Long: `Загружает выгрузку .dt в файловую базу (/RestoreIB): ее конфигурация, данные и
пользователи заменяются содержимым файла. Если базы нет, она создается из файла.
У базы проекта X-one пропадут правки, которых еще нет в файлах. Рабочие базы не
меняются; поверх существующей базы без терминала нужен --yes.

В копии рабочей базы остаются ее обмены и регламентные задания: до открытия
клиентом обмены нужно переключить на заглушки (например, one exec со своим
кодом).`,
		Example: `  one base restore C:\1C\bases\shop-copy --from C:\1C\backup\shop.dt
  one base restore shop --from shop.dt --yes      копия с данными рядом с shop-one
  one base restore shop --from shop.dt -n`,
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
				err = ib.Create(c.Context(), r, b.File, file)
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
			if err != nil {
				return err
			}
			return a.forget(b.File)
		},
	}
	a.baseWord(c, &base, restorable)
	byBase := c.Args
	c.Args = func(c *cobra.Command, words []string) error {
		if i := slices.IndexFunc(words, isDT); i >= 0 {
			name := strings.Join(slices.Delete(slices.Clone(words), i, i+1), "")
			return wrongCall(c, "файл задает --from: %s", callLine([]string{"base", "restore", cmp.Or(base, name, "БАЗА"), "--from", words[i]}))
		}
		return byBase(c, words)
	}
	c.Flags().StringVar(&from, "from", "", "файл .dt")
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
		Long: `Запускает 1С и не ждет завершения: по умолчанию клиент в режиме, который задан в
конфигурации; --thin тонкий клиент, --thick толстый клиент обычного приложения,
--designer Конфигуратор. Без базы берется копия с данными X проекта, если она
есть, иначе X-one; с --designer всегда X-one. Пользователь и пароль берутся из
настроек базы. Рабочие базы не открываются.

Клиент файловой базы сам выполняет регламентные задания, и копия рабочих данных
отправляла бы обмены на настоящие адреса. Поэтому клиент запускается с
/AllowExecuteScheduledJobs -Off; --jobs разрешает задания.`,
		Example: `  one base open
  one base open --designer
  one base open shop-copy --thick -n`,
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
			pid, err := r.Launch(cn, mode, thin, opts...)
			if err != nil || a.preview {
				return err
			}
			if a.json {
				return printJSON(c, map[string]any{"base": b.File, "pid": pid})
			}
			say(a, c, "Запущено, процесс %d", pid)
			return nil
		},
	}
	a.baseWord(c, &base, fileHere)
	f := c.Flags()
	f.BoolVar(&designer, "designer", false, "Конфигуратор")
	f.BoolVar(&thin, "thin", false, "тонкий клиент")
	f.BoolVar(&jobs, "jobs", false, "разрешить клиенту выполнять регламентные задания")
	f.BoolVar(&thick, "thick", false, "толстый клиент, обычное приложение")
	exclusive(c, "designer", "thin", "thick")
	exclusive(c, "designer", "jobs")
	return c
}

// dump saves the base as the .dt file: on its server by its agent, the .dt
// downloaded, or here.
func (a *app) dump(c *cobra.Command, b *config.Base, viaAgent bool, file string) error {
	if viaAgent {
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
	say(a, c, "файл остался на агенте %s", b.Agent.Name)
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

// printPath prints what a command made: the path, or {key: path} with
// --json. Nothing is made with --preview, so nothing is printed.
func (a *app) printPath(c *cobra.Command, key, path string) error {
	if a.preview {
		return nil
	}
	if a.json {
		return printJSON(c, map[string]string{key: path})
	}
	_, err := fmt.Fprintln(c.OutOrStdout(), path)
	return err
}
