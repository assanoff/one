// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/project"
)

// Init deploys a project from the prod .cf, a file or a dump of the base:
//
//  1. the file base X-one, if it is not there;
//  2. the .cf is copied into .one/prod and loaded into X-one (from the .cf,
//     not from XML: the roles are not widened), the database is updated;
//  3. git init, .gitignore and .gitattributes, a full dump of X-one;
//  4. the first commit "init: prod <date> (<file>.cf)", unless NoCommit.
//
// After it X-one matches git. A run that was cut short goes on from where it
// stopped; with everything done but the commit it makes the commit.
func Init(ctx context.Context, j *Job) error {
	p := j.P
	p.Say("Создание проекта %s из %s", p.Name, j.Src.where())
	done := j.dir("init.done")
	if data, err := os.ReadFile(done); err == nil {
		p.Say("Конфигурация уже развернута и выгружена, не хватает коммита")
		f := strings.SplitN(strings.TrimSpace(string(data)), " ", 3)
		name := j.Src.Name()
		if len(f) == 3 { // what it came from, maybe not what it would now
			name = f[2]
		}
		return j.commit(ctx, fmt.Sprintf("init: prod %s (%s)", f[0], name))
	}
	if p.Base.File == "" {
		return config.Refused("init разворачивает только файловую базу, а %s это %s", p.Base.Name, p.Base.Connection())
	}
	if _, err := os.Stat(filepath.Join(p.Root, "Configuration.xml")); err == nil {
		return fmt.Errorf("в %s уже есть файлы конфигурации, но нет коммитов: "+
			"разберитесь вручную: удалите их или закоммитьте", p.Root)
	}
	if !p.Preview {
		if err := os.MkdirAll(p.LogDir(), 0o755); err != nil {
			return err
		}
	}

	made, err := j.createBase(ctx, p.Base.File)
	if err != nil {
		return err
	}
	if !made {
		p.Say("База %s уже есть: конфигурация прода загружается в нее", p.Base.Name)
	}
	cf, st, err := j.fetch(ctx)
	if err != nil {
		return err
	}
	if err := p.LoadCfg(ctx, cf, true); err != nil {
		return err
	}

	if !git.IsRepo(p.Root) && !p.Preview {
		if err := git.Init(ctx, p.Root); err != nil {
			return err
		}
	}
	if !p.Preview {
		if err := project.ClearConfigFiles(p.Root); err != nil {
			return err
		}
	}
	_, err = p.Runner.Designer(ctx, p.Conn, "dump", "/DumpConfigToFiles", p.Root, "-Format", "Hierarchical")
	if err != nil {
		return fmt.Errorf("конфигурация не выгружена в файлы: %w", err)
	}
	if p.Preview {
		return nil
	}
	if err := p.SaveState(); err != nil {
		return err
	}
	p.Say("Копия выгрузки, с ней one load будет сверять базу")
	if err := p.KeepSnapshot(); err != nil {
		return err
	}
	if _, err := project.Scaffold(p.Root); err != nil {
		return err
	}
	if err := j.writeStamp(st); err != nil {
		return err
	}
	if err := fileflow.ReplaceBytes(done, []byte(st.Date+" "+st.SHA1+" "+j.Src.Name()+"\n"), 0o644); err != nil {
		return err
	}
	if err := j.commit(ctx, fmt.Sprintf("init: prod %s (%s)", st.Date, j.Src.Name())); err != nil || j.NoCommit {
		return err
	}
	// The commit is what the base has: the first comparison knows that much.
	r := p.Repo()
	head, errHead := r.Run(ctx, "rev-parse", "HEAD")
	tree, errTree := r.Run(ctx, "rev-parse", "HEAD^{tree}")
	if err := errors.Join(errHead, errTree); err != nil {
		return err
	}
	m := newMemory()
	m.head, m.tree, m.agent = strings.TrimSpace(head), strings.TrimSpace(tree), j.Src.Dump != nil
	return j.keep(m)
}

func (j *Job) commit(ctx context.Context, message string) error {
	p := j.P
	if p.Preview && !j.NoCommit {
		p.Say("Без -n будет коммит: %s", message)
		return nil
	}
	if j.NoCommit || p.Preview {
		p.Say("Проект %s создан, без коммита: база %s, файлы в %s", p.Name, p.Base.Name, p.Short(p.Root))
		return nil
	}
	r := p.Repo()
	p.Say("Первый коммит: все файлы конфигурации в git, на большой это минуты")
	if err := r.FirstCommit(ctx, message); err != nil {
		return err
	}
	short, err := r.Short(ctx, "HEAD")
	if err != nil {
		return err
	}
	p.Say("Проект %s создан: база %s, файлы в %s, коммит %s", p.Name, p.Base.Name, p.Short(p.Root), short)
	return nil
}
