// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/assanoff/one/platform"
)

// ExportOptions are the switches of Export.
type ExportOptions struct {
	Full      bool // dump everything anew
	Overwrite bool // dump over uncommitted changes
}

// Export dumps the main configuration of the base into the project files:
// the way back when the configuration was changed in the Designer. It is
// incremental by ConfigDumpInfo.xml unless asked for a full dump, which
// removes the configuration files first.
func (p *Project) Export(ctx context.Context, o ExportOptions) error {
	if !o.Overwrite {
		dirty, err := p.Dirty(ctx, ".", ":(exclude).*", ":(exclude)*.md")
		if err != nil {
			return err
		}
		if len(dirty) > 0 {
			return refused("есть незакоммиченные изменения, выгрузка их перезапишет:\n%s\n"+
				"закоммитьте их, загрузите в базу (one deploy) или добавьте --overwrite", firstLines(dirty, 5))
		}
	}
	args := []string{"/DumpConfigToFiles", winPath(p.Root), "-Format", "Hierarchical"}
	_, err := os.Stat(p.BaseDumpInfo())
	incremental := !o.Full && err == nil
	var own ownDumpInfo
	if incremental {
		p.Say("Инкрементальная выгрузка (по ConfigDumpInfo.xml)")
		args = append(args, "-update", "-force")
		if !p.Preview {
			if own, err = p.swapDumpInfo(); err != nil {
				return err
			}
		}
	} else {
		p.Say("Полная выгрузка: файлы конфигурации в %s будут заменены", p.Root)
		if !p.Preview {
			if err := ClearConfigFiles(p.Root); err != nil {
				return err
			}
		}
	}
	if _, err := p.Runner.Designer(ctx, p.Conn, "dump", args...); err != nil {
		err = fmt.Errorf("выгрузка не выполнена: %w", err)
		if incremental && !p.Preview {
			err = errors.Join(err, p.putBackDumpInfo(own))
		}
		return err
	}
	if p.Preview {
		return nil
	}
	if err := p.SaveState(); err != nil {
		return err
	}
	if same, err := p.settleDumpInfo(ctx); err != nil {
		return err
	} else if same {
		p.Say("Конфигурация выгружена: изменений нет, файлы = коммит")
		return nil
	}
	p.Done("Конфигурация выгружена, изменения: git status")
	return nil
}

// DumpCfg saves the main configuration into a .cf file, or with db the one
// the database works by.
func (p *Project) DumpCfg(ctx context.Context, file string, db bool) error {
	if !p.Preview {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
	}
	key := "/DumpCfg"
	if db {
		key = "/DumpDBCfg"
	}
	if _, err := p.Runner.Designer(ctx, p.Conn, "dump-cf", key, file); err != nil {
		return fmt.Errorf("конфигурация в .cf не выгружена: %w", err)
	}
	p.Done("Конфигурация выгружена в %s", file)
	return nil
}

// LoadCfg replaces the main configuration with a .cf file and, if asked,
// updates the database configuration in the same run. The base no longer
// matches the project files after it: the state is dropped.
func (p *Project) LoadCfg(ctx context.Context, file string, updateDB bool) error {
	if err := p.Base.Writable(false); err != nil {
		return err
	}
	if _, err := os.Stat(file); err != nil && !p.Preview {
		return err
	}
	args := []string{"/LoadCfg", file}
	if updateDB {
		args = append(args, "/UpdateDBCfg")
	}
	if _, err := p.Runner.Designer(ctx, p.Conn, "load-cf", args...); err != nil {
		return fmt.Errorf("%s не загружен в %s: %w", filepath.Base(file), p.Base.Name, err)
	}
	if p.Root != "" {
		if err := p.ForgetState(); err != nil {
			return err
		}
	}
	if err := p.setLeft(stepUpdateDB, !updateDB); err != nil {
		return err
	}
	p.Done("%s загружен в %s", filepath.Base(file), p.Base.Name)
	return nil
}

// Rollback makes the main configuration the database's again: the changes
// nobody has accepted go. What goes is told first, and the main
// configuration is saved into backup. Same in the answer means there was
// nothing to go, and nothing was done.
func (p *Project) Rollback(ctx context.Context, backup string) (*platform.Comparison, error) {
	if err := p.Base.Writable(false); err != nil {
		return nil, err
	}
	p.Say("Что будет потеряно: конфигурация базы данных против основной")
	lost, err := p.Runner.Compare(ctx, p.Conn, "rollback-check", platform.DBCfg, platform.MainCfg, false)
	if err != nil {
		return nil, fmt.Errorf("конфигурации базы не сравнены, база не тронута: %w", err)
	}
	if lost.Same {
		p.Say("Непринятых правок нет: возвращать нечего")
		return lost, nil
	}
	for l := range strings.SplitSeq(lost.Report, "\n") {
		if l != "" {
			p.Line("%s", l)
		}
	}
	if err := p.DumpCfg(ctx, backup, false); err != nil {
		return nil, err
	}
	if _, err := p.Runner.Designer(ctx, p.Conn, "rollback", "/RollbackCfg"); err != nil {
		return nil, fmt.Errorf("возврат не выполнен: %w", err)
	}
	if p.Root != "" {
		if err := p.ForgetState(); err != nil {
			return nil, err
		}
	}
	p.Done("Основная конфигурация %s = конфигурация базы данных", p.Base.Name)
	return lost, nil
}
