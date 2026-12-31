// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package prod brings the configurations of the prod bases into git. The
// .cf of a prod base is dumped by the agent of its server or lies in a folder
// (prod-dir), put there by whatever job dumps them; from such a .cf Init
// deploys a new project, and Pull compares an existing one with prod and
// carries prod's edits over.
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

// Source is where the .cf of a base comes from: a file or the base itself.
type Source struct {
	Path string // the file, in the prod folder; "" with Dump
	Dump *Dump  // the base, dumped anew every time
}

// Dump is a base whose agent dumps its configuration.
type Dump struct {
	Base  string // shop-prod
	Agent string // the name of its agent

	// Fetch has the agent dump the configuration and brings the .cf as dst,
	// whole or not at all; name is what the agent called it. In a preview
	// there is no file.
	Fetch func(ctx context.Context, dst string) (name string, err error)
}

// Name is the file name, e.g. shop.cf, or the base dumped, shop-prod.
func (s Source) Name() string {
	if s.Dump != nil {
		return s.Dump.Base
	}
	return filepath.Base(s.Path)
}

// where is the source in words, for the messages.
func (s Source) where() string {
	if s.Dump != nil {
		return s.Dump.Base + ", агент " + s.Dump.Agent
	}
	return s.Name()
}

// Find is the .cf of project name in dir: <name>.cf. A file named
// otherwise is the cf of the project in the configuration file.
func Find(dir, name string) (Source, error) {
	name = strings.TrimSuffix(name, ".cf")
	p := filepath.Join(dir, name+".cf")
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return Source{Path: p}, nil
	}
	return Source{}, config.NotFound("нет %s (prod-dir); файл с другим именем задает cf проекта "+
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
	P        *project.Project // the project and its build base, X-one
	NoCommit bool             // init: do everything but the commit

	// Dir is the folder of the copy of the .cf and the snapshot; empty:
	// <project>/.one/prod, whose report one status shows as prod's.
	Dir string

	// Of names what the .cf is of, in the messages; zero: prod.
	Of Subject

	// AnyOrder takes another order of the objects in the configuration for no
	// difference, but tells of it: one push --merge leaves a base its own. A
	// release and a base just loaded whole have the order of git.
	AnyOrder bool

	// Exact takes what the base has in other words than git for a difference:
	// a release has the files of git.
	Exact bool

	// Delivered are the objects, Catalogs/Товары, a push has just brought
	// there, all of them when there are none; FromHead, from a release of HEAD.
	Delivered []string
	FromHead  bool

	// Lost are the rights a push just left out of the roles it delivered.
	Lost []project.LostRight

	// NoReport keeps the report and the patch of the last comparison as they
	// are: a check after a push looks at the main configuration, and one
	// status shows what the database works by.
	NoReport bool

	was *memory // of the base before this comparison
}

// Subject names what a .cf compared with git is of, in the forms the
// messages need: prod, a base around a push, a release.
type Subject struct {
	Name string // прод
	In   string // на проде
	Of   string // прода
}

// Prod is the subject of one diff and one pull.
var Prod = Subject{Name: "прод", In: "на проде", Of: "прода"}

// Release is the subject of the check of one release.
var Release = Subject{Name: "выпуск", In: "в выпуске", Of: "выпуска"}

// BaseSubject is a base before a push.
func BaseSubject(name string) Subject {
	return Subject{Name: "база " + name, In: "в базе " + name, Of: "базы " + name}
}

// MainSubject is the main configuration of a base after a push: the database
// goes on by its own until F7.
func MainSubject(name string) Subject {
	return Subject{
		Name: "основная конфигурация " + name, In: "в основной конфигурации " + name,
		Of: "основной конфигурации " + name,
	}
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

// CF is the copy of the .cf compared last.
func (j *Job) CF() string { return j.dir("prod.cf") }

// Files is the folder of the snapshot: the .cf as XML files.
func (j *Job) Files() string { return j.dir("files") }

// patch is the file of the differences from git.
func (j *Job) patch() string {
	if j.NoReport {
		return j.dir("after-push.diff")
	}
	return j.dir("prod.diff")
}

// stamp is what is remembered of the .cf a snapshot was made from.
type stamp struct {
	Name string // of the file, not remembered
	Date string // its modification date, YYYY-MM-DD; of a dump, the day it was made
	SHA1 string
	Size int64
	Mod  time.Time
}

// readStamp reads cf.sha1 ("<date> <sha1>") and cf.stat ("<size> <mtime
// ns>", missing in older snapshots), which lets a snapshot be reused without
// reading the whole .cf again.
func (j *Job) readStamp() (stamp, bool) {
	data, err := os.ReadFile(j.dir("cf.sha1"))
	if err != nil {
		return stamp{}, false
	}
	date, sha, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
	if !ok {
		return stamp{}, false
	}
	s := stamp{Name: j.Src.Name(), Date: date, SHA1: sha}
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
	// Not remembered (an older snapshot): unknown, compare again.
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

// dropStamp forgets the snapshot. It goes before prod.cf is replaced: from
// there to the next writeStamp the .cf and the files are not of one
// configuration, and a run cut short must not leave them to be reused.
func (j *Job) dropStamp() error {
	if err := os.Remove(j.dir("cf.sha1")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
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

// fetchDump is fetch of a base's own dump: downloaded beside
// .one/prod/prod.cf, it takes its place, so there is no second copy of it
// and a dump that did not come whole changes nothing.
func (j *Job) fetchDump(ctx context.Context) (string, stamp, error) {
	local := j.CF()
	next := local + ".new"
	name, err := j.Src.Dump.Fetch(ctx, next)
	if j.P.Preview {
		return local, stamp{Name: name, SHA1: "(preview)"}, err
	}
	defer os.Remove(next) //nolint:errcheck // there only after an error
	if err != nil {
		return "", stamp{}, err
	}
	st, err := os.Stat(next)
	if err != nil {
		return "", stamp{}, err
	}
	s := stamp{Name: name, Date: time.Now().Format("2006-01-02"), Size: st.Size(), Mod: st.ModTime()}
	if s.SHA1, err = hashFile(next); err != nil {
		return "", stamp{}, err
	}
	if err := j.dropStamp(); err != nil {
		return "", stamp{}, err
	}
	return local, s, os.Rename(next, local)
}

// fetch copies the prod .cf into .one/prod/prod.cf, so that a file that
// changes in prod-dir while it is read does not spoil the snapshot.
func (j *Job) fetch(ctx context.Context) (string, stamp, error) {
	if j.Src.Dump != nil {
		return j.fetchDump(ctx)
	}
	st, err := os.Stat(j.Src.Path)
	if err != nil {
		return "", stamp{}, err
	}
	local := j.CF()
	s := stamp{
		Name: j.Src.Name(), Date: st.ModTime().Format("2006-01-02"), Size: st.Size(), Mod: st.ModTime(),
	}
	if rel, err := filepath.Rel(j.P.Root, j.Src.Path); err != nil || !filepath.IsLocal(rel) { // else a .cf of one's own
		j.P.Say("Копирование %s (%d МБ)", j.P.Short(j.Src.Path), st.Size()>>20)
	}
	if j.P.Preview {
		s.SHA1 = "(preview)"
		return local, s, nil
	}
	if err := j.dropStamp(); err != nil {
		return "", stamp{}, err
	}
	for try := 1; ; try++ {
		s.SHA1, err = copyHashed(j.Src.Path, local, st.Size())
		if err == nil {
			return local, s, nil
		}
		if try == 3 {
			return "", stamp{}, fmt.Errorf("%s не скопирован с трех попыток (облачная папка еще не скачала файл?): %w",
				j.Src.Name(), err)
		}
		j.P.Say("%s не скопирован (%v), повтор через %s (%d/3)", j.Src.Name(), err, retryPause, try)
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
