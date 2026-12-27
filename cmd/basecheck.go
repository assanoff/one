// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
)

// baseCheck is what a check or a repair of a base came to, for --json.
type baseCheck struct {
	Base     string       `json:"base"`
	Backup   string       `json:"backup,omitempty"`   // the copy made before the repair
	Repaired []ib.Problem `json:"repaired,omitempty"` // what the repair met
	Errors   []ib.Problem `json:"errors"`             // what is wrong now
}

// repairOpts are the flags of a repair.
type repairOpts struct {
	repair, noBackup, yes bool
	badRefs               string
}

func newBaseCheckCmd(a *app) *cobra.Command {
	var base string
	var o repairOpts
	c := &cobra.Command{
		Use:   "check",
		Short: "Тестирование и исправление базы: битые ссылки, логическая целостность, итоги",
		Long: `«Администрирование → Тестирование и исправление» Конфигуратора в пакетном
режиме (/IBCheckAndRepair). Без флагов – только проверка логической и ссылочной
целостности, данные не меняются. Ошибки печатаются по одной в строке, код
выхода при них – 1. Без -b – копия с данными X проекта, если она есть, иначе
X-one.

С --repair – исправление: перестроить индексы, исправить логическую
целостность, пересчитать итоги; потом база проверяется ещё раз. Сначала
делается копия, её путь печатается: у файловой базы – файл before-repair-….1CD в
её же каталоге (вернуть – заменить им 1Cv8.1CD), у серверной – .dt в каталоге
состояния one. Битые ссылки исправление не трогает, пока не сказано, что с ними
делать:

  --bad-refs clear     очистить: ссылка станет пустой, и на что она указывала,
                       будет уже не узнать
  --bad-refs create    создать недостающие объекты: появятся пустые элементы и
                       документы с этими ссылками, заполнять их вам

База нужна целиком: открытую (Конфигуратор, клиент, COM-соединение) не проверяет.
Рабочую базу (role: prod) и базу через агента проверяет человек в Конфигураторе:
сеансов в ней в это время быть не должно.`,
		Example: `  one base check
  one base check -b C:\1C\bases\shop-copy --json
  one base check -b shop --repair --yes
  one base check -b shop --repair --bad-refs clear
  one base check -b shop --repair -n           что будет сделано`,
		Args: args(0, 0),
		RunE: func(c *cobra.Command, _ []string) error {
			return a.baseCheck(c, base, o)
		},
	}
	baseFlag(c, &base)
	f := c.Flags()
	f.BoolVar(&o.repair, "repair", false, "исправить, сначала сделав копию")
	f.StringVar(&o.badRefs, "bad-refs", "", "битые ссылки при --repair: clear – очистить, create – создать пустые объекты")
	f.BoolVar(&o.noBackup, "no-backup", false, "исправлять без копии")
	f.BoolVarP(&o.yes, "yes", "y", false, "исправить без вопроса")
	_ = c.RegisterFlagCompletionFunc("bad-refs", cobra.FixedCompletions(
		[]string{ib.BadRefsClear, ib.BadRefsCreate}, cobra.ShellCompDirectiveNoFileComp))
	alsoCheck(c, func() error {
		for _, name := range []string{"bad-refs", "no-backup"} {
			if f.Changed(name) && !o.repair {
				return wrongCall(c, "--%s – только вместе с --repair", name)
			}
		}
		if f.Changed("bad-refs") && o.badRefs != ib.BadRefsClear && o.badRefs != ib.BadRefsCreate {
			return wrongCall(c, "--bad-refs %q: нужно clear или create", o.badRefs)
		}
		return nil
	})
	return c
}

// checked is the base to check: one that is here and is nobody's working
// base.
func (a *app) checked(name string) (*config.Base, error) {
	b, err := a.cfg.Resolve(name, ".", config.KindData)
	if err != nil {
		return nil, err
	}
	switch {
	case b.Agent != nil:
		return nil, config.Refused("%s – база через агента %s: проверка занимает базу целиком, а исправление меняет "+
			"данные, поэтому на сервере это делает человек – Конфигуратор, «Администрирование → Тестирование и исправление»",
			b.Name, b.Agent.Name)
	case b.CF != "":
		return nil, config.Refused("%s – файл .cf, а команде нужна база с данными", b.Name)
	case b.Role == config.RoleProd:
		return nil, config.Refused("%s – рабочая база (role: prod): проверка занимает её целиком, поэтому её делает "+
			"человек в Конфигураторе, когда в базе никого нет. Можно проверить копию", b.Name)
	case b.Server != "" && b.Role == "":
		return nil, config.Refused("%s – серверная база, а её роль не указана (может быть рабочей): "+
			"опишите её в %s с role: data, dev или scratch", b.Name, a.cfg.File)
	case b.File != "" && !ib.IsBase(b.File):
		return nil, a.cfg.NoBase(b)
	}
	return b, nil
}

func (a *app) baseCheck(c *cobra.Command, name string, o repairOpts) error {
	b, err := a.checked(name)
	if err != nil {
		return err
	}
	a.standsIn(c, b)
	if b.File != "" && !a.preview {
		if err := ib.Free(b.File); err != nil {
			return err
		}
	}
	r, cn, err := a.runnerConn(c, b, "")
	if err != nil {
		return err
	}
	ctx := c.Context()
	res := baseCheck{Base: b.Name}
	if o.repair {
		question := "Исправить базу %s (%s)?"
		if o.badRefs == ib.BadRefsClear {
			question = "Исправить базу %s (%s) и очистить в ней битые ссылки?"
		}
		if o.badRefs == ib.BadRefsCreate {
			question = "Исправить базу %s (%s) и создать в ней объекты, на которые указывают битые ссылки?"
		}
		if err := a.confirm(c, o.yes, question, b.Name, cmp.Or(b.File, b.Connection())); err != nil {
			return err
		}
		if !o.noBackup {
			if res.Backup, err = a.beforeRepair(ctx, c, b, r, cn); err != nil {
				return fmt.Errorf("копия не сделана, база не тронута: %w", err)
			}
		}
		if res.Repaired, err = ib.Repair(ctx, r, cn, o.badRefs); err != nil {
			return withBackup(fmt.Errorf("исправление не закончено: %w", err), res.Backup)
		}
		for _, p := range res.Repaired {
			say(a, c, "%s", p)
		}
		if !a.preview {
			say(a, c, "Исправлено, проверяю ещё раз")
		}
	}
	if res.Errors, err = ib.Check(ctx, r, cn); err != nil {
		return withBackup(err, res.Backup)
	}
	if a.preview {
		return nil
	}
	return a.printCheck(c, &res, o)
}

// withBackup names the copy in the error of a repair that failed.
func withBackup(err error, backup string) error {
	if backup == "" {
		return err
	}
	return fmt.Errorf("%w\nкопия до исправления: %s", err, backup)
}

// beforeRepair saves the base before its data change: the file of a file
// base beside it, a server base as a .dt.
func (a *app) beforeRepair(ctx context.Context, c *cobra.Command, b *config.Base, r *platform.Runner,
	cn platform.Conn,
) (string, error) {
	now := time.Now()
	if b.File == "" {
		file := stateDir("repair", b.Name+"-"+now.Format("20060102-150405")+".dt")
		say(a, c, "Копия до исправления: %s", file)
		return file, ib.Dump(ctx, r, cn, file)
	}
	say(a, c, "Копия до исправления: %s", ib.BackupFile(b.File, now))
	if a.preview {
		return "", nil
	}
	return ib.Backup(b.File, now)
}

// printCheck prints the errors that are in the base; there being any is a
// failure.
func (a *app) printCheck(c *cobra.Command, res *baseCheck, o repairOpts) error {
	if a.json {
		if err := printJSON(c, res); err != nil {
			return err
		}
	} else {
		for _, p := range res.Errors {
			if _, err := fmt.Fprintln(c.OutOrStdout(), p); err != nil {
				return err
			}
		}
	}
	switch {
	case len(res.Errors) == 0:
		say(a, c, "Ошибок в базе %s нет", res.Base)
		return nil
	case !o.repair:
		return fmt.Errorf("ошибок в базе %s: %d; исправить – --repair, битые ссылки – ещё и --bad-refs clear или create",
			res.Base, len(res.Errors))
	case o.badRefs == ib.BadRefsKeep:
		return fmt.Errorf("после исправления в базе %s осталось ошибок: %d; битые ссылки исправляет только --bad-refs "+
			"clear или create", res.Base, len(res.Errors))
	}
	return fmt.Errorf("после исправления в базе %s осталось ошибок: %d", res.Base, len(res.Errors))
}
