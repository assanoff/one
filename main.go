// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Command one keeps 1C:Enterprise configurations in git and moves them
// between the files, the build bases and prod. Run "one -h" for the
// commands.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/assanoff/one/cmd"
)

func main() {
	os.Exit(run())
}

// run owns every defer: os.Exit skips them, so main exits only after run.
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := cmd.NewRootCmd().ExecuteContextC(ctx)
	return cmd.Report(c, err, os.Args[1:])
}
