// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/project"
)

// Init deploys a project from the prod .cf:
//
//  1. the file bases X-dev and X, if they are not there;
//  2. the .cf is copied into .one/prod and loaded into X-dev (from the .cf,
//     not from XML: the roles are not widened), the database is updated;
//  3. X is a copy of the X-dev just made, an empty base for a copy of prod's
//     data; an X that exists is never touched;
//  4. git init, .gitignore and .gitattributes, a full dump of X-dev;
//  5. the first commit «init: prod <date> (<file>.cf)», unless NoCommit.
//
// After it X-dev matches git. A run that was cut short goes on from where it
// stopped; with everything done but the commit it makes the commit.
func Init(ctx context.Context, j *Job) error {
	p := j.P
	p.Say("%s: инициализация из %s", p.Name, j.Src.Name())
	done := j.dir("init.done")
	if data, err := os.ReadFile(done); err == nil {
		date, _, _ := strings.Cut(strings.TrimSpace(string(data)), " ")
		p.Say("Конфигурация уже развёрнута и выгружена (%s)", strings.TrimSpace(string(data)))
		return j.commit(ctx, fmt.Sprintf("init: prod %s (%s)", date, j.Src.Name()))
	}
	if p.Base.File == "" {
		return config.Refused("init разворачивает только файловую базу, а %s — %s", p.Base.Name, p.Base.Connection())
	}
	if _, err := os.Stat(filepath.Join(p.Root, "Configuration.xml")); err == nil {
		return fmt.Errorf("в %s уже есть файлы конфигурации, но нет коммитов — "+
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
		p.Say("База %s уже есть: загружаю конфигурацию прода в неё", p.Base.File)
	}
	cf, st, err := j.fetch(ctx)
	if err != nil {
		return err
	}
	if err := p.LoadCfg(ctx, cf, true); err != nil {
		return err
	}

	switch _, err := os.Stat(filepath.Join(j.Data, "1Cv8.1CD")); {
	case err == nil:
		p.Say("База %s уже есть, не трогаю", j.Data)
	case p.Preview:
		p.Say("База %s будет копией %s", j.Data, p.Base.File)
	default:
		p.Say("База %s — копия %s", j.Data, p.Base.File)
		if _, err := fileflow.Copy(filepath.Join(p.Base.File, "1Cv8.1CD"), filepath.Join(j.Data, "1Cv8.1CD")); err != nil {
			return err
		}
	}

	if !git.IsRepo(p.Root) && !p.Preview {
		if err := git.Init(ctx, p.Root); err != nil {
			return err
		}
		p.Say("git init %s", p.Root)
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
	if _, err := project.Scaffold(p.Root); err != nil {
		return err
	}
	if err := j.writeStamp(st); err != nil {
		return err
	}
	if err := fileflow.ReplaceBytes(done, []byte(st.Date+" "+st.SHA1+"\n"), 0o644); err != nil {
		return err
	}
	p.Say("Развёрнуто: %s, %s, %s", p.Base.File, j.Data, p.Root)
	return j.commit(ctx, fmt.Sprintf("init: prod %s (%s)", st.Date, j.Src.Name()))
}

func (j *Job) commit(ctx context.Context, message string) error {
	p := j.P
	if p.Preview && !j.NoCommit {
		p.Say("Коммит «%s» — без -n", message)
		return nil
	}
	if j.NoCommit || p.Preview {
		p.Say("Коммит не делаю: закоммитить — one init %s", p.Name)
		return nil
	}
	r := p.Repo()
	if _, err := r.Run(ctx, "add", "-A"); err != nil {
		return err
	}
	if _, err := r.Run(ctx, "commit", "-q", "-m", message); err != nil {
		return err
	}
	short, err := r.Short(ctx, "HEAD")
	if err != nil {
		return err
	}
	p.Say("Коммит %s: %s", short, message)
	return nil
}
