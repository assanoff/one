// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package ext

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/platform"
)

// Name is the name of the extension whose XML source is in dir.
func Name(dir string) (string, error) {
	text, err := read(filepath.Join(dir, "Configuration.xml"))
	if err != nil {
		return "", config.NotFound("нет %s: укажите каталог XML-выгрузки расширения",
			filepath.Join(dir, "Configuration.xml"))
	}
	m := nameProp.FindStringSubmatch(text)
	if m == nil || !adopted.MatchString(text) {
		return "", config.Refused("в %s не выгрузка расширения (нет ObjectBelonging Adopted)", dir)
	}
	return m[1], nil
}

// Load puts the extension name into the base: from its XML source (a
// folder) or from a .cfe file. The database is not updated: that is Apply,
// a run of its own (the Designer refuses the two in one run).
func Load(ctx context.Context, r *platform.Runner, conn platform.Conn, src, name string) error {
	var opts []string
	if strings.EqualFold(filepath.Ext(src), ".cfe") {
		if !fileflow.Exists(src) {
			return config.NotFound("нет файла %s", src)
		}
		opts = []string{"/LoadCfg", src}
	} else {
		if _, err := os.Stat(filepath.Join(src, "Configuration.xml")); err != nil {
			return config.NotFound("нет %s: укажите каталог выгрузки расширения или файл .cfe",
				filepath.Join(src, "Configuration.xml"))
		}
		opts = []string{"/LoadConfigFromFiles", src}
	}
	if _, err := r.Designer(ctx, conn, "ext-load", append(opts, "-Extension", name)...); err != nil {
		return fmt.Errorf("расширение %s не загружено: %w", name, err)
	}
	return nil
}

// Apply updates the database for the extension name: its changes take
// effect.
func Apply(ctx context.Context, r *platform.Runner, conn platform.Conn, name string) error {
	if _, err := r.Designer(ctx, conn, "ext-apply", "/UpdateDBCfg", "-Extension", name); err != nil {
		return fmt.Errorf("расширение %s загружено, но база данных не обновлена: %w", name, err)
	}
	return nil
}

// Export writes the extension name of the base into dir as XML; with name
// "" every extension, each into a folder of its own.
func Export(ctx context.Context, r *platform.Runner, conn platform.Conn, name, dir string) error {
	which := []string{"-AllExtensions"}
	if name != "" {
		which = []string{"-Extension", name}
	}
	opts := append([]string{"/DumpConfigToFiles", dir, "-Format", "Hierarchical"}, which...)
	if _, err := r.Designer(ctx, conn, "ext-export", opts...); err != nil {
		return fmt.Errorf("расширение не выгружено: %w", err)
	}
	return nil
}

// Remove deletes the extension name from the base, with the data it kept.
func Remove(ctx context.Context, r *platform.Runner, conn platform.Conn, name string) error {
	if _, err := r.Designer(ctx, conn, "ext-rm", "/DeleteCfg", "-Extension", name); err != nil {
		return fmt.Errorf("расширение %s не удалено: %w", name, err)
	}
	return nil
}

// DumpTarget writes what Build needs of the base's configuration into
// dir\dump: Configuration.xml and the objects listed (Kind.Name). An object
// the configuration lacks fails the Designer's whole run; it is then left
// out and the run repeated, and Build decides whether it may be missing.
func DumpTarget(ctx context.Context, r *platform.Runner, conn platform.Conn, objects []string, dir string) error {
	list := filepath.Join(dir, "objects.txt")
	if !r.Preview {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	for {
		if !r.Preview {
			if err := platform.WriteList(list, append([]string{"Configuration"}, objects...), 0o644); err != nil {
				return err
			}
		}
		res, err := r.Designer(ctx, conn, "ext-target", "/DumpConfigToFiles", filepath.Join(dir, "dump"),
			"-Format", "Hierarchical", "-listFile", list)
		if err == nil {
			return nil
		}
		missing := map[string]bool{}
		if res != nil {
			for _, m := range noObject.FindAllStringSubmatch(res.Log, -1) {
				missing[m[1]] = true
			}
		}
		kept := slices.DeleteFunc(slices.Clone(objects), func(o string) bool {
			return missing[o]
		})
		if len(kept) == len(objects) {
			return fmt.Errorf("конфигурация базы для сборки: %w", err)
		}
		objects = kept
	}
}

// noObject is the Designer's complaint about an object it does not have.
var noObject = regexp.MustCompile(`Объект метаданных (\S+) не существует в конфигурации`)
