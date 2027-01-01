// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	parents = "Ext/ParentConfigurations.bin"
	closed  = "\ufeff{6,1,1,bf4ced04-49c7-4997-b732-077e7c0ea490,1,"
	opened  = "\ufeff{6,0,1,bf4ced04-49c7-4997-b732-077e7c0ea490,1,"
)

func TestLocked(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"closed", closed, true},
		{"open", opened, false},
		{"no support", "\ufeff{6,0,0,0,1,0}", false},
		{"empty", "", false},
		{"cut", "\ufeff{6", false},
	} {
		root := t.TempDir()
		put(t, root, parents, tc.text, time.Now())
		if got := Locked(root); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	if Locked(t.TempDir()) {
		t.Error("no file at all")
	}
}

// snapBench is a project just made by one init: committed, in its base, with
// the snapshot kept. runs are the options of the platform's runs since, log is
// what a load says, and fails by.
func snapBench(t *testing.T, support string) (p *Project, runs *[]string, log *string, out *strings.Builder) {
	t.Helper()
	p, _, out = checkBench(t)
	put(t, p.Root, ".gitignore", ".one/\n", time.Now())
	put(t, p.Root, parents, support, time.Now())
	put(t, p.Root, "Configuration.xml", "<MetaDataObject><Configuration><ChildObjects>"+
		"<CommonModule>Отчеты</CommonModule></ChildObjects></Configuration></MetaDataObject>", time.Now())
	put(t, p.Root, dumpInfoName, "v1", time.Now())
	commit(t, p)
	if err := errors.Join(p.SaveState(), p.KeepSnapshot()); err != nil {
		t.Fatal(err)
	}
	runs, log = new([]string), new("")
	p.Runner.Exec = func(_ context.Context, _ string, args []string) error {
		opt := args[slices.Index(args, "/Out")+1:]
		*runs = append(*runs, opt[1])
		if slices.Contains(opt, "-configDumpInfoOnly") { // nothing has changed
			return copyFile(filepath.Join(opt[2], dumpInfoName), p.snapDir("files", dumpInfoName))
		}
		if *log == "" || opt[1] != "/LoadConfigFromFiles" {
			return nil
		}
		return errors.Join(errors.New("код 1"), os.WriteFile(opt[0], []byte("\ufeff"+*log), 0o644))
	}
	return p, runs, log, out
}

// edit changes a module of the tree after its last load.
func edit(t *testing.T, p *Project) {
	t.Helper()
	put(t, p.Root, "CommonModules/Отчеты/Ext/Module.bsl", "Итог = 2;", time.Now().Add(time.Second))
}

// TestKeepSnapshot: after one init the first load asks the base only for what
// has changed since; without the versions of the dump none is kept.
func TestKeepSnapshot(t *testing.T) {
	p, runs, _, out := snapBench(t, opened)
	if _, err := p.Deploy(t.Context(), DeployOptions{NoCheck: true}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/DumpConfigToFiles"}; !slices.Equal(*runs, want) {
		t.Errorf("nothing changed: runs %q, want %q\n%s", *runs, want, out)
	}
	edit(t, p)
	pl, err := p.Deploy(t.Context(), DeployOptions{NoCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CommonModules/Отчеты"}; !slices.Equal(pl.Objects, want) {
		t.Errorf("a module changed: load %q, want %q", pl.Objects, want)
	}

	bare := &Project{Root: t.TempDir(), Base: p.Base}
	put(t, bare.Root, "Configuration.xml", "c", time.Now())
	if err := bare.KeepSnapshot(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(bare.snapDir("files")); err == nil {
		t.Error("files without their versions are taken for a snapshot")
	}
}

// TestClosedSupport: a configuration closed by its vendor takes no edit: it is
// said before the load, and by a plan.
func TestClosedSupport(t *testing.T) {
	for _, support := range []string{closed, opened} {
		p, runs, _, out := snapBench(t, support)
		if _, err := p.Deploy(t.Context(), DeployOptions{}); err != nil {
			t.Fatalf("nothing to load: %v", err)
		}
		edit(t, p)
		p.Preview, p.Runner.Preview = true, true
		if _, err := p.Deploy(t.Context(), DeployOptions{NoCheck: true}); err != nil {
			t.Fatal(err)
		}
		if said := strings.Contains(out.String(), "загрузка откажет"); said != (support == closed) {
			t.Errorf("%s: the plan says\n%s", support, out)
		}
		p.Preview, p.Runner.Preview = false, false
		_, err := p.Deploy(t.Context(), DeployOptions{NoCheck: true})
		loaded := slices.Contains(*runs, "/LoadConfigFromFiles")
		if support == opened {
			if err != nil || !loaded {
				t.Errorf("open: %v, runs %q", err, *runs)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "Настройка поддержки") || loaded || p.Unchecked() {
			t.Errorf("closed: %v, runs %q, unchecked %v", err, *runs, p.Unchecked())
		}
		// Opened by someone else: git has it, this base gets it with the edit.
		put(t, p.Root, "Ext/ParentConfigurations.bin", opened, time.Now().Add(time.Hour))
		if _, err := p.Deploy(t.Context(), DeployOptions{NoCheck: true}); err != nil {
			t.Errorf("open in git: %v", err)
		}
	}
}

// TestRefusedLoad: a load the platform refuses leaves the base as it was, and
// no check to repeat; one that ends without a word may have changed it.
func TestRefusedLoad(t *testing.T) {
	const object = "Загрузка невозможна: редактирование объекта метаданных CommonModule.Отчеты запрещено!"
	for _, tc := range []struct {
		name, log, says string
		failed, left    bool // unchecked before and after
	}{
		{"a closed object", object, "на поддержке поставщика", false, false},
		{"another reason", "Ошибка формата потока", "закройте его", false, false},
		{"the check had failed before", object, "на поддержке поставщика", true, true},
	} {
		p, _, log, _ := snapBench(t, opened)
		if err := p.setLeft(stepCheck, tc.failed); err != nil {
			t.Fatal(err)
		}
		edit(t, p)
		*log = tc.log
		_, err := p.Deploy(t.Context(), DeployOptions{})
		if err == nil || !strings.Contains(err.Error(), tc.says) || p.Unchecked() != tc.left {
			t.Errorf("%s: %v, unchecked %v", tc.name, err, p.Unchecked())
		}
	}
}
