// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Command licenses writes the licences of everything built into one: Go, the
// modules one imports and htmx. Their authors ask for these texts to go with
// the program. goreleaser runs it before a release, .goreleaser.yaml.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// targets are the systems of .goreleaser.yaml: one imports other modules on
// each of them.
var targets = []string{
	"windows/amd64", "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64",
}

// part is something of others built into one, with its licence texts.
type part struct {
	name  string
	files []string
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("licenses: ")
	out := flag.String("o", "THIRD_PARTY_LICENSES.txt", "the file to write")
	flag.Parse()

	parts, err := collect(".")
	if err != nil {
		log.Fatal(err)
	}
	text, err := render(parts)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, text, 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("%d parts, %s", len(parts), *out)
}

// collect finds what is built into the program at root, the folder of the
// module.
func collect(root string) ([]part, error) {
	goroot, err := output(root, "", "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	version, err := output(root, "", "env", "GOVERSION")
	if err != nil {
		return nil, err
	}
	parts := []part{
		{"Go " + strings.TrimPrefix(version, "go"), []string{filepath.Join(goroot, "LICENSE")}},
		{"htmx (agent/ui/htmx.min.js)", []string{filepath.Join(root, "agent", "ui", "htmx.LICENSE")}},
	}

	dirs := map[string]string{} // module and version: its folder
	for _, t := range targets {
		list, err := output(root, t, "list", "-deps", "-f",
			"{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}", ".")
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(list) {
			if name, dir, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
				dirs[name] = dir
			}
		}
	}
	names := make([]string, 0, len(dirs))
	for name := range dirs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		files, err := texts(dirs[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		parts = append(parts, part{name, files})
	}
	return parts, nil
}

var licence = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice)([.-].*)?$`)

// texts are the licence files of the module in dir. One without them is an
// error: nobody may give it away.
func texts(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && licence.MatchString(e.Name()) {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no licence file in %s: %w", dir, fs.ErrNotExist)
	}
	return files, nil
}

// render puts the texts one after another, word for word.
func render(parts []part) ([]byte, error) {
	line := strings.Repeat("-", 80) + "\n"
	var b bytes.Buffer
	b.WriteString("one is built with the works of others listed here, each under its own licence.\n")
	for _, p := range parts {
		b.WriteString("\n" + line + p.name + "\n" + line)
		for _, f := range p.files {
			text, err := os.ReadFile(f)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.name, err)
			}
			text = bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
			b.WriteString("\n" + strings.Trim(string(text), "\n") + "\n")
		}
	}
	return b.Bytes(), nil
}

// output runs go in dir for the system target, this one when it is "".
func output(dir, target string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if goos, goarch, ok := strings.Cut(target, "/"); ok {
		cmd.Env = append(cmd.Env, "GOOS="+goos, "GOARCH="+goarch)
	}
	out, err := cmd.Output()
	if e, ok := errors.AsType[*exec.ExitError](err); ok {
		return "", fmt.Errorf("go %s: %s", args[0], bytes.TrimSpace(e.Stderr))
	}
	return strings.TrimSpace(string(out)), err
}
