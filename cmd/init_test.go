// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/assanoff/one/git"
)

// TestInit: one init makes the project, commits it and says that its vendor
// has closed it to changes; the first load asks the base only for what has
// changed since.
func TestInit(t *testing.T) {
	h := emptyHome(t)
	exe := filepath.Join(h, "1cv8", "8.3.27.1", "bin", "1cv8.exe")
	buildPlatform(t, exe)
	t.Setenv("ONE_PLATFORM", exe)
	t.Chdir(h) // -C below changes the folder for good
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@t")
	}
	cf, err := json.Marshal(map[string]string{
		"Configuration.xml": "<MetaDataObject><Configuration><Properties><Name>Магазин</Name></Properties>" +
			"<ChildObjects><Catalog>Товары</Catalog></ChildObjects></Configuration></MetaDataObject>\n",
		"Catalogs/Товары.xml":          "<MetaDataObject><Catalog/></MetaDataObject>\n",
		"ConfigDumpInfo.xml":           "<ConfigDumpInfo/>",
		"Ext/ParentConfigurations.bin": "\ufeff{6,1,1,bf4ced04-49c7-4997-b732-077e7c0ea490,1,",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := putFiles(filepath.Join(h, "prod"), map[string]string{"store.cf": string(cf)}); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := run(t, "init", "store")
	if code != ExitOK {
		t.Fatalf("init: exit %d\n%s", code, stderr)
	}
	for _, s := range []string{"==> Первый коммит", "==> Проект store создан", "на поддержке поставщика, изменения закрыты"} {
		if !strings.Contains(stderr, s) {
			t.Errorf("init does not say %q:\n%s", s, stderr)
		}
	}
	dir := filepath.Join(h, "conf", "store")
	r := git.Open(dir)
	if head, err := r.Head(t.Context()); err != nil || head == "" {
		t.Errorf("no commit: %v", err)
	}
	if dirty, err := r.Status(t.Context()); err != nil || len(dirty) > 0 {
		t.Errorf("not clean: %q %v", dirty, err)
	}

	code, _, stderr = run(t, "load", "-C", dir)
	if code != ExitOK || strings.Contains(stderr, "полная выгрузка") || !strings.Contains(stderr, "Загружать нечего") {
		t.Errorf("the first load: exit %d\n%s", code, stderr)
	}
}
