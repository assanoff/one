// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/fileflow"
	"github.com/spf13/fileflow/lock"
)

// Scratch is an empty file base one keeps for itself in dir\base: the
// Designer builds and exports external data processors and reports in one.
// It is made the first time. Until unlock, other runs wait: two Designers
// do not open one base.
func Scratch(ctx context.Context, r *Runner, dir string) (conn Conn, unlock func(), err error) {
	base := filepath.Join(dir, "base")
	conn = Conn{File: base}
	unlock = func() {}
	if !r.Preview {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return conn, nil, err
		}
		l, err := lock.Acquire(ctx, filepath.Join(dir, "lock"))
		if err != nil {
			return conn, nil, fmt.Errorf("блокировка служебной базы %s: %w", base, err)
		}
		unlock = func() { _ = l.Unlock() }
	}
	if !fileflow.Exists(filepath.Join(base, "1Cv8.1CD")) {
		if _, err := r.CreateInfobase(ctx, base, ""); err != nil {
			unlock()
			return conn, nil, err
		}
	}
	return conn, unlock, nil
}

// BuildExternal builds an external data processor or report in the base
// conn names: root is the .xml file at the top of its source, out the .epf
// or .erf to write.
func (r *Runner) BuildExternal(ctx context.Context, conn Conn, root, out string) error {
	if _, err := r.Designer(ctx, conn, "build-epf", "/LoadExternalDataProcessorOrReportFromFiles", root, out); err != nil {
		return fmt.Errorf("обработка не собрана: %w", err)
	}
	return nil
}

// DumpExternal exports an external data processor or report into its XML
// source in dir, in the hierarchical format the Designer writes.
func (r *Runner) DumpExternal(ctx context.Context, conn Conn, file, dir string) error {
	if _, err := r.Designer(ctx, conn, "export-epf",
		"/DumpExternalDataProcessorOrReportToFiles", dir, file, "-Format", "Hierarchical"); err != nil {
		return fmt.Errorf("обработка не выгружена: %w", err)
	}
	return nil
}
