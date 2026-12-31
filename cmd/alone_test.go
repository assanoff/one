// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
	"github.com/assanoff/one/prod"
	"github.com/assanoff/one/project"
)

func TestNextStep(t *testing.T) {
	const head = "5634642 2026-12-15 Артикул у товара"
	synced, file := devStatus{Base: "shop-one", Synced: true}, []string{"Catalogs/Товары.xml"}
	checked := func(r prod.Report) prodStatus {
		if r.Base == "" {
			r.Base = "56346421 2026-12-15 Артикул у товара"
		}
		return prodStatus{Checked: true, Report: &r}
	}
	same := checked(prod.Report{})
	stale := same
	stale.Stale = true
	for _, tc := range []struct {
		name string
		s    projectStatus
		want string
	}{
		{"no base", projectStatus{Head: head, Dirty: file, Dev: devStatus{Base: "shop-one", create: "shop-one", Missing: true, Full: "x"}}, "one base create shop-one"},
		{"no base, though loaded once", projectStatus{Head: head, Dev: devStatus{Base: "shop-one", create: `D:\my bases\shop`, Missing: true, Synced: true}}, `one base create 'D:\my bases\shop'`},
		{"the base of another project", projectStatus{Head: head, Dirty: file, Dev: devStatus{Owner: `C:\1C\shop`}}, ""},
		{"files not loaded", projectStatus{Head: head, Dirty: file, Dev: devStatus{Objects: file}, Prod: same}, "one deploy"},
		{"not checked", projectStatus{Head: head, Dirty: file, Dev: devStatus{Base: "shop-one", Synced: true, Unchecked: true}, Prod: same}, "one deploy"},
		{"not committed", projectStatus{Head: head, Dirty: file, Dev: synced}, "git commit"},
		{"the first commit", projectStatus{Dirty: file, Dev: synced}, "git commit"},
		{"no git", projectStatus{Dev: synced}, ""},
		{"no prod to compare with", projectStatus{Head: head, Dev: synced, Prod: prodStatus{none: true}}, ""},
		{"never compared", projectStatus{Head: head, Dev: synced}, "one diff"},
		{"a newer .cf", projectStatus{Head: head, Dev: synced, Prod: stale}, "one diff"},
		{"edited on prod", projectStatus{Head: head, Dev: synced, Prod: checked(prod.Report{Prod: file, Ours: file})}, "one pull"},
		{"a conflict", projectStatus{Head: head, Dev: synced, Prod: checked(prod.Report{Conflicts: file})}, "one pull"},
		{"ours not there", projectStatus{Head: head, Dev: synced, Prod: checked(prod.Report{Ours: file})}, "one release"},
		{"an old version there", projectStatus{Head: head, Dev: synced, Prod: checked(prod.Report{Old: []prod.Old{{}}})}, "one release"},
		{"a commit after the comparison", projectStatus{Head: head, Dev: synced, Prod: checked(prod.Report{Base: "aaaaaaa 2026-12-01 x"})}, "one release"},
		{"all done", projectStatus{Head: head, Dev: synced, Prod: same}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nextStep(tc.s); got != tc.want {
				t.Errorf("next is %q, want %q", got, tc.want)
			}
		})
	}
}

// TestStatusNext: status of one project ends with the next step, of many has
// none, and --json has it in next.
func TestStatusNext(t *testing.T) {
	h := emptyHome(t)
	shop := filepath.Join(h, "conf", "shop")
	const create, deploy = "    дальше: one base create shop-one", "    дальше: one deploy"
	status := func(want string, argv ...string) {
		t.Helper()
		code, out, stderr := run(t, append([]string{"status"}, argv...)...)
		if code != ExitOK || !strings.HasSuffix(out, want+"\n") {
			t.Errorf("one status %q: exit %d\n%s%s\nwant %s", argv, code, out, stderr, want)
		}
	}
	status(create + " (в каталоге " + shop + ")")
	makeBase(t, h, "shop-one")
	status(deploy+" (в каталоге "+shop+")", "shop")
	t.Chdir(shop)
	status(deploy)

	_, out, _ := run(t, "status", "--json")
	var list []projectStatus
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 || list[0].Next != "one deploy" {
		t.Errorf("status --json: %v\n%s", err, out)
	}
	if err := putFiles(filepath.Join(h, "conf"), map[string]string{"crm/Configuration.xml": ""}); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run(t, "status", "--all"); strings.Contains(out, "дальше:") || !strings.Contains(out, "crm") {
		t.Errorf("status --all:\n%s", out)
	}
}

// TestStatusNewBase: a base made where another was is not taken for loaded,
// and one that lies elsewhere is made there, not where its name would have it.
func TestStatusNewBase(t *testing.T) {
	h := emptyHome(t)
	shop, base := filepath.Join(h, "conf", "shop"), filepath.Join(h, "shop-one")
	next := func(want string) {
		t.Helper()
		code, out, stderr := run(t, "status")
		if _, got, _ := strings.Cut(out, "\n    дальше: "); code != ExitOK || strings.TrimSpace(got) != want {
			t.Errorf("exit %d\n%s%s\nwant %s", code, out, stderr, want)
		}
	}
	t.Chdir(shop)
	makeBase(t, h, "shop-one")
	p := &project.Project{Root: shop, Name: "shop", Base: &config.Base{Name: "shop-one", File: base}}
	if err := p.SaveState(); err != nil {
		t.Fatal(err)
	}
	next("")
	left := filepath.Join(shop, ".one", "state", "left.txt")
	if err := os.WriteFile(left, []byte("check File="+base+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run(t, "status"); !strings.Contains(out, "shop-one = рабочее дерево, но проверка модулей не пройдена") {
		t.Errorf("a check that has not passed:\n%s", out)
	}
	next("one deploy")
	if err := os.Remove(left); err != nil {
		t.Fatal(err)
	}
	a := &app{cfg: &config.Config{Home: h, Conf: filepath.Join(h, "conf")}}
	if err := a.forget(filepath.Join(h, "another")); err != nil {
		t.Fatal(err)
	}
	next("")
	if err := a.forget(strings.ToUpper(base)); err != nil {
		t.Fatal(err)
	}
	next("one deploy")

	far := t.TempDir()
	if err := putFiles(far, map[string]string{"shop/Configuration.xml": "", "shop/.env": "ONE_IB_PATH=" + filepath.Join(h, "my bases") + "\n"}); err != nil {
		t.Fatal(err)
	}
	if err := git.Init(t.Context(), filepath.Join(far, "shop")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(far, "shop"))
	next("one base create '" + filepath.Join(h, "my bases") + "'")
}

// TestAlone: one without a command is status in a project, agent status at an
// agent and a short help elsewhere; a script gets the whole help.
func TestAlone(t *testing.T) {
	h := emptyHome(t)
	shop, elsewhere, dir := filepath.Join(h, "conf", "shop"), t.TempDir(), filepath.Join(t.TempDir(), "ad")
	t.Setenv("ONE_AGENT_DIR", dir)
	if err := git.Init(t.Context(), shop); err != nil {
		t.Fatal(err)
	}
	t.Chdir(elsewhere)
	alone := func(argv ...string) (code int, out, stderr string) {
		t.Helper()
		answers(t) // a person, and nothing is asked
		return run(t, argv...)
	}

	code, brief, stderr := alone()
	if n := strings.Count(brief, "\n"); code != ExitOK || n > 20 || stderr != "" {
		t.Errorf("elsewhere: exit %d, %d lines\n%s%s", code, n, brief, stderr)
	}
	for _, want := range []string{"  one status  ", "  one agent init  ", "Вся справка: one -h"} {
		if !strings.Contains(brief, want) {
			t.Errorf("no %q in\n%s", want, brief)
		}
	}

	nobody(t)
	_, whole, _ := run(t, "-h")
	for _, folder := range []string{elsewhere, shop} {
		t.Chdir(folder)
		if code, out, stderr := run(t); code != ExitOK || out != whole || stderr != "" {
			t.Errorf("a script in %s: exit %d\n%s%s", folder, code, out, stderr)
		}
	}
	if code, out, _ := alone("--json"); code != ExitOK || out != whole {
		t.Errorf("--json: exit %d\n%s", code, out)
	}
	for _, argv := range [][]string{{"-h"}, {"help"}} {
		if code, out, _ := alone(argv...); code != ExitOK || out != whole {
			t.Errorf("one %s: exit %d\n%s", argv, code, out)
		}
	}

	_, status, _ := run(t, "status")
	if code, out, _ := alone(); code != ExitOK || out != status || !strings.Contains(out, "дальше: one base create shop-one\n") {
		t.Errorf("in a project: exit %d\n%s\nwant\n%s", code, out, status)
	}
	t.Chdir(elsewhere)
	if code, out, _ := alone("-C", shop); code != ExitOK || out != status {
		t.Errorf("-C: exit %d\n%s\nwant\n%s", code, out, status)
	}
	t.Chdir(elsewhere)
	if code, _, stderr := alone("stauts"); code != ExitUsage || !strings.Contains(stderr, "есть похожая: one status") {
		t.Errorf("a wrong command: exit %d\n%s", code, stderr)
	}

	was := agentLimit
	t.Cleanup(func() { agentLimit = was })
	agentLimit = 1 // nobody answers
	nobody(t)
	if code, _, stderr := run(t, "agent", "init", "--no-encryption", "--listen", "127.0.0.1:1"); code != ExitOK {
		t.Fatalf("agent init: exit %d\n%s", code, stderr)
	}
	code, out, stderr := alone()
	if code != ExitOK || !strings.Contains(out, "127.0.0.1:1, не отвечает") || stderr != "==> дальше: one agent base add\n" {
		t.Errorf("at an agent: exit %d\n%s%s", code, out, stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, agent.ConfigFile), []byte("listen: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := alone(); code == ExitOK || !strings.Contains(stderr, agent.ConfigFile) {
		t.Errorf("a broken agent.yaml: exit %d\n%s", code, stderr)
	}
}

// TestAloneBadSettings: wrong settings are an error in a project; the help
// needs none.
func TestAloneBadSettings(t *testing.T) {
	h := emptyHome(t)
	shop := filepath.Join(h, "conf", "shop")
	t.Setenv("ONE_AGENT_DIR", t.TempDir())
	if err := os.WriteFile(os.Getenv("ONE_CONFIG"), []byte("homme: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]int{shop: ExitUsage, t.TempDir(): ExitOK} {
		t.Chdir(folder)
		answers(t)
		if code, _, stderr := run(t); code != want || (code == ExitUsage) != strings.Contains(stderr, "homme") {
			t.Errorf("in %s: exit %d, want %d\n%s", folder, code, want, stderr)
		}
		nobody(t)
		if code, _, stderr := run(t); code != ExitOK || stderr != "" {
			t.Errorf("a script in %s: exit %d\n%s", folder, code, stderr)
		}
	}
}
