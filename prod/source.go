// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package prod brings the configurations of the prod bases into git. A .cf
// of each prod base lies in a folder (prod-dir), put there by whatever job
// dumps them; from such a .cf Init deploys a new project, and Pull compares
// an existing one with prod and carries prod's edits over.
package prod

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/project"
)

// Source is the .cf of one prod base.
type Source struct {
	Path string // in the prod folder
}

// Name is the file name, e.g. shop.cf.
func (s Source) Name() string { return filepath.Base(s.Path) }

// Find is the .cf of project name in dir: <name>.cf. A file named
// otherwise is the cf of the project in the configuration file.
func Find(dir, name string) (Source, error) {
	name = strings.TrimSuffix(name, ".cf")
	p := filepath.Join(dir, name+".cf")
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return Source{Path: p}, nil
	}
	return Source{}, config.NotFound("нет %s (prod-dir); файл с другим именем — cf проекта "+
		"в файле настроек (projects: {%s: {cf: <файл>.cf}})", p, name)
}

// All are the projects of the .cf files in dir, in the order of the files.
func All(dir string) ([]string, error) {
	found, err := filepath.Glob(filepath.Join(dir, "*.cf"))
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, config.NotFound("в %s нет ни одного .cf", dir)
	}
	slices.Sort(found)
	names := make([]string, len(found))
	for i, p := range found {
		names[i] = strings.TrimSuffix(filepath.Base(p), ".cf")
	}
	return names, nil
}

// Job is one prod .cf and the project it goes to.
type Job struct {
	Src      Source
	P        *project.Project // the project and its build base, X-dev
	Data     string           // the folder of the data copy, X
	NoCommit bool             // init: do everything but the commit

	// Dir is the folder of the copy of the .cf and the snapshot; empty:
	// <project>/.one/prod, whose report one status shows as prod's.
	Dir string

	// Of names what the .cf is of, in the messages; zero: prod.
	Of Subject
}

// Subject names what a .cf compared with git is of, in the forms the
// messages need: prod, a base after a push, a release.
type Subject struct {
	Name string // прод
	In   string // на проде
	Of   string // прода
}

// Prod is the subject of one pull.
var Prod = Subject{Name: "прод", In: "на проде", Of: "прода"}

// Release is the subject of the check of one release.
var Release = Subject{Name: "выпуск", In: "в выпуске", Of: "выпуска"}

// BaseSubject is a base after a push.
func BaseSubject(name string) Subject {
	return Subject{Name: "база " + name, In: "в базе " + name, Of: "базы " + name}
}

// subject is what the job's .cf is of.
func (j *Job) subject() Subject {
	if j.Of.Name == "" {
		return Prod
	}
	return j.Of
}

// dir is the folder of the copy of the .cf and the snapshot.
func (j *Job) dir(parts ...string) string {
	root := j.Dir
	if root == "" {
		root = stateDir(j.P.Root)
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

// stamp is what is remembered of the .cf a snapshot was made from.
type stamp struct {
	Date string // its modification date, YYYY-MM-DD
	SHA1 string
	Size int64
	Mod  time.Time
}

// readStamp reads cf.sha1 ("<date> <sha1>"; the retired onec-prod script
// wrote nothing else) and cf.stat ("<size> <mtime ns>"), which lets a
// snapshot be reused without reading the whole .cf again.
func (j *Job) readStamp() (stamp, bool) {
	data, err := os.ReadFile(j.dir("cf.sha1"))
	if err != nil {
		return stamp{}, false
	}
	date, sha, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
	if !ok {
		return stamp{}, false
	}
	s := stamp{Date: date, SHA1: sha}
	s.Size, s.Mod, _ = readStat(j.dir("cf.stat"))
	return s, true
}

// readStat reads the size and time of the .cf a snapshot was made from;
// false when they were not remembered.
func readStat(path string) (int64, time.Time, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, time.Time{}, false
	}
	f := strings.Fields(string(data))
	if len(f) != 2 {
		return 0, time.Time{}, false
	}
	size, _ := strconv.ParseInt(f[0], 10, 64)
	ns, _ := strconv.ParseInt(f[1], 10, 64)
	return size, time.Unix(0, ns), true
}

// Stale reports whether the prod .cf changed after the snapshot of the
// project in root that the last comparison was made from.
func Stale(root, cf string) bool {
	st, err := os.Stat(cf)
	if err != nil {
		return false
	}
	size, mod, ok := readStat(filepath.Join(stateDir(root), "cf.stat"))
	// Not remembered (a snapshot of onec-prod): unknown, compare again.
	return !ok || size != st.Size() || !mod.Equal(st.ModTime())
}

// stateDir is the folder of the prod snapshot of the project in root.
func stateDir(root string) string { return filepath.Join(root, ".one", "prod") }

func (j *Job) writeStamp(s stamp) error {
	if err := fileflow.ReplaceBytes(j.dir("cf.sha1"), []byte(s.Date+" "+s.SHA1+"\n"), 0o644); err != nil {
		return err
	}
	stat := fmt.Sprintf("%d %d\n", s.Size, s.Mod.UnixNano())
	return fileflow.ReplaceBytes(j.dir("cf.stat"), []byte(stat), 0o644)
}

// unchanged reports whether the prod .cf is the one of the last snapshot:
// by size and time when they were remembered, else by its hash.
func (j *Job) unchanged(old stamp) (bool, error) {
	st, err := os.Stat(j.Src.Path)
	if err != nil {
		return false, err
	}
	if !old.Mod.IsZero() {
		return st.Size() == old.Size && st.ModTime().Equal(old.Mod), nil
	}
	sum, err := hashFile(j.Src.Path)
	return sum == old.SHA1, err
}

// retryPause is the pause between attempts to copy the .cf: a synced cloud
// folder streams a file it has not cached yet and may give up halfway.
const retryPause = 30 * time.Second

// fetch copies the prod .cf into .one/prod/prod.cf, so that a file that
// changes in prod-dir while it is read does not spoil the snapshot.
func (j *Job) fetch(ctx context.Context) (string, stamp, error) {
	st, err := os.Stat(j.Src.Path)
	if err != nil {
		return "", stamp{}, err
	}
	local := j.dir("prod.cf")
	s := stamp{Date: st.ModTime().Format("2006-01-02"), Size: st.Size(), Mod: st.ModTime()}
	j.P.Say("Копирую %s (%d МБ)", j.Src.Path, st.Size()>>20)
	if j.P.Preview {
		s.SHA1 = "(preview)"
		return local, s, nil
	}
	for try := 1; ; try++ {
		s.SHA1, err = copyHashed(j.Src.Path, local, st.Size())
		if err == nil {
			return local, s, nil
		}
		if try == 3 {
			return "", stamp{}, fmt.Errorf("%s не скопирован с трёх попыток (облачная папка ещё не скачала файл?): %w",
				j.Src.Name(), err)
		}
		j.P.Say("Копирование не удалось (%v), повтор через %s (%d/3)", err, retryPause, try)
		select {
		case <-ctx.Done():
			return "", stamp{}, ctx.Err()
		case <-time.After(retryPause):
		}
	}
}

// copyHashed copies src over dst through a synced staging file and returns
// the SHA-1 of what it copied; a copy of another size than want fails.
func copyHashed(src, dst string, want int64) (string, error) {
	h := sha1.New()
	err := fileflow.ReplaceFunc(dst, 0o644, func(w io.Writer) error {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close() //nolint:errcheck // read only
		n, err := io.Copy(io.MultiWriter(w, h), f)
		if err != nil {
			return err
		}
		if n != want {
			return fmt.Errorf("скопировано %d байт из %d", n, want)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read only
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// createBase makes an empty file base in dir unless one is there; it
// reports whether it made one.
func (j *Job) createBase(ctx context.Context, dir string) (bool, error) {
	if _, err := os.Stat(filepath.Join(dir, "1Cv8.1CD")); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	j.P.Say("Новая файловая база %s", dir)
	if !j.P.Preview {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return false, err
		}
	}
	if _, err := j.P.Runner.CreateInfobase(ctx, dir, ""); err != nil {
		return false, fmt.Errorf("база %s не создана: %w", dir, err)
	}
	return true, nil
}
