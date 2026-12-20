// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/fileflow"
)

// ReleaseOptions are the switches of Release.
type ReleaseOptions struct {
	Target  string // a .cf file, or a folder for <name>-<time>-<commit>.cf
	NoCheck bool   // skip the module check of the load

	// Verify compares a .cf with the commit. It returns the files of the
	// commit the .cf lacks, which Release then loads; an error stops it.
	Verify func(ctx context.Context, cf string) (missing []string, err error)
}

// Release makes the .cf that goes to the data copy and to prod. It is built
// from a commit only, so that the hash in its name finds it in git: the tree
// must be clean. The changes are loaded into the base, its database
// configuration is updated, the roles of the base are compared with git, and
// the .cf is dumped beside the project and compared with the commit (Verify):
// what the base lacks is loaded once more, and only a .cf equal to the
// commit goes to the target. The load trusts what one remembers of the base
// (.one\state); the comparison does not. It returns the path of the .cf.
func (p *Project) Release(ctx context.Context, o ReleaseOptions) (string, error) {
	if err := p.Check(); err != nil {
		return "", err
	}
	dirty, err := p.Dirty(ctx)
	if err != nil {
		return "", err
	}
	if len(dirty) > 0 {
		return "", refused(".cf выпускается только из коммита, а есть незакоммиченные изменения:\n%s\n"+
			"закоммитьте их или уберите", firstLines(dirty, 10))
	}
	head, err := p.Repo().Head(ctx)
	if err != nil {
		return "", err
	}
	if head == "" {
		return "", refused("в проекте %s ещё нет коммитов", p.Root)
	}
	commit, err := p.Repo().Short(ctx, head)
	if err != nil {
		return "", err
	}
	file := ReleaseFile(o.Target, p.Name, commit, time.Now())

	deploy := DeployOptions{UpdateDB: true, NoCheck: o.NoCheck}
	if _, err := p.Deploy(ctx, deploy); err != nil {
		return "", err
	}
	stage := p.oneDir("release", "release.cf")
	defer os.Remove(stage) //nolint:errcheck // gone already when released
	for again := false; ; again = true {
		if err := p.VerifyRoles(ctx); err != nil {
			return "", err
		}
		if err := p.DumpCfg(ctx, stage); err != nil {
			return "", err
		}
		if o.Verify == nil || p.Preview {
			break
		}
		missing, err := o.Verify(ctx, stage)
		if err != nil {
			return "", err
		}
		if len(missing) == 0 {
			break
		}
		if again {
			// What one remembers of the base is wrong in a way a load of
			// the files cannot mend: the next load is a full one.
			if err := p.ForgetState(); err != nil {
				return "", err
			}
			return "", fmt.Errorf("выпуск не равен %s и после дозагрузки – .cf не выпущен (файлов: %d):\n%s\n"+
				"следующая загрузка в %s будет полной: повторите one release",
				commit, len(missing), firstLines(missing, 20), p.Base.Name)
		}
		p.Say("В %s нет правок из git (файлов: %d), хотя one считал их загруженными: загружаю их",
			p.Base.Name, len(missing))
		pl, err := p.planFiles(missing)
		if err != nil {
			return "", err
		}
		if pl.Full != "" {
			p.Say("Частичной загрузкой не обойтись: %s", pl.Full)
		}
		// Committed files one took for loaded: a sync, not new code, so no
		// module check.
		reload := DeployOptions{UpdateDB: true, NoCheck: true}
		if err := p.deploy(ctx, pl, reload); err != nil {
			return "", err
		}
	}
	if p.Preview {
		p.Say("Затем сверка .cf с %s и перенос в %s", commit, file)
		return file, nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return "", err
	}
	if _, err := fileflow.Replace(stage, file); err != nil {
		return "", err
	}
	p.Say("Выпуск равен %s: %s", commit, file)
	return file, nil
}

// ReleaseFile is where a release goes: target itself, or, when target is a
// folder (existing, or written with a separator at the end),
// <name>-<YYYYmmdd-HHMMSS>-<commit>.cf in it.
func ReleaseFile(target, name, commit string, at time.Time) string {
	st, err := os.Stat(target)
	dir := err == nil && st.IsDir() || strings.HasSuffix(target, `\`) || strings.HasSuffix(target, "/")
	if !dir {
		return target
	}
	return filepath.Join(target, fmt.Sprintf("%s-%s-%s.cf", name, at.Format("20060102-150405"), commit))
}

// VerifyRoles compares the rights of the roles in the base with git. A load
// from XML can widen them: 8.3.27 adds the rights it thinks a granted one
// needs (InteractiveDeleteMarked -> Update, Edit), and prod would get them
// with the .cf. The roles are dumped from the base and compared, ignoring
// the order of lines: the platform writes the objects of a role in an order
// of its own.
func (p *Project) VerifyRoles(ctx context.Context) error {
	roles, err := filepath.Glob(filepath.Join(p.Root, "Roles", "*.xml"))
	if err != nil || len(roles) == 0 {
		return err
	}
	tmp, err := os.MkdirTemp("", "one-roles-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // a temporary folder
	lines := make([]string, len(roles))
	for i, r := range roles {
		lines[i] = "Role." + strings.TrimSuffix(filepath.Base(r), ".xml")
	}
	list := filepath.Join(tmp, "roles.txt")
	if err := writeList(list, lines); err != nil {
		return err
	}
	dump := filepath.Join(tmp, "base")
	_, err = p.Runner.Designer(ctx, p.Conn, "verify-roles",
		"/DumpConfigToFiles", dump, "-Format", "Hierarchical", "-listFile", list)
	if err != nil {
		return fmt.Errorf("роли из базы не выгружены: %w", err)
	}
	if p.Preview {
		return nil
	}
	rights, err := filepath.Glob(filepath.Join(p.Root, "Roles", "*", "Ext", "Rights.xml"))
	if err != nil {
		return err
	}
	var diffs []string
	for _, r := range rights {
		rel, _ := filepath.Rel(p.Root, r)
		same, err := sameRights(r, filepath.Join(dump, rel))
		if err != nil {
			return err
		}
		if !same {
			diffs = append(diffs, filepath.ToSlash(rel))
		}
	}
	if len(diffs) > 0 {
		return refused("права ролей в базе не совпадают с git (%d) – .cf не выпущен:\n%s\n"+
			"обычно это полная загрузка из XML: загрузите в базу .cf рабочей базы "+
			"(one cfg load <файл.cf>) и выполните one cfg export", len(diffs), firstLines(diffs, 20))
	}
	p.Say("Права ролей в базе совпадают с git")
	return nil
}

// sameRights compares two Rights.xml by their lines without indentation and
// CR, in any order. A file missing from the base differs.
func sameRights(a, b string) (bool, error) {
	da, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	db, err := os.ReadFile(b)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return slices.Equal(sortedLines(da), sortedLines(db)), nil
}

// sortedLines are the lines of a file without leading blanks and CR,
// sorted: two files with the same sortedLines differ only in the order of
// lines and the indentation, which is how the platform writes a .cf.
func sortedLines(data []byte) []string {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimLeft(strings.TrimSuffix(l, "\r"), " \t")
	}
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	slices.Sort(lines)
	return lines
}
