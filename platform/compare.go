// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The configurations of a base a comparison takes; any other name is the
// path of a .cf.
const (
	MainCfg = "main" // the main one, which the Designer edits
	DBCfg   = "db"   // the one the database works by
)

// Comparison is how the second configuration differs from the first.
type Comparison struct {
	First  string `json:"first"`  // main, db or the name of a .cf
	Second string `json:"second"` // the same
	Same   bool   `json:"same"`
	Report string `json:"report"` // the Designer's, with its legend; "" when the same
}

// Lines are the differences, the report without its legend.
func (c *Comparison) Lines() []string {
	_, lines := splitReport(c.Report)
	return lines
}

// Objects are the objects of the configuration that differ, by their full
// names in the language of the platform (Справочник.Товары): changed, or
// there on one side only.
func (c *Comparison) Objects() []string {
	var names []string
	for _, l := range c.Lines() {
		l, ok := strings.CutPrefix(l, "\t\t- ") // under the configuration itself
		if !ok {
			continue
		}
		for _, m := range marks {
			if n, ok := strings.CutPrefix(l, m); ok && strings.Contains(n, ".") {
				names = append(names, n)
				break
			}
		}
	}
	return names
}

// What a report puts before a name.
const (
	Changed    = "***"
	FirstOnly  = "-->"
	SecondOnly = "<--"
	Moved      = "^" // in another place
)

var marks = []string{Changed, FirstOnly, SecondOnly, Moved}

// Row is a line of the differences taken apart.
type Row struct {
	Depth int    // under the configuration, which is at 0
	Mark  string // Changed and the like, "" for none
	Text  string
}

// Rows are the differences line by line, for a page: the tabs and the marks
// of a report are hard to read. A line of a module's text has a mark too,
// by the side it is on.
func (c *Comparison) Rows() []Row {
	var rows []Row
	for _, l := range c.Lines() {
		text := strings.TrimLeft(l, "\t")
		r := Row{Depth: max(len(l)-len(text)-1, 0), Text: strings.TrimPrefix(text, "- ")}
		for _, m := range marks {
			if rest, ok := strings.CutPrefix(r.Text, m); ok {
				r.Mark, r.Text = m, rest
				break
			}
		}
		for sign, m := range map[string]string{`< "`: FirstOnly, `> "`: SecondOnly} {
			if strings.HasPrefix(text, sign) {
				r.Mark, r.Text = m, text[2:]
			}
		}
		rows = append(rows, r)
	}
	return rows
}

// Compare compares two configurations of the base, or one with a .cf, with
// /CompareCfg: the objects that differ, or with full each value too. It
// changes nothing and does not need the base alone. With Preview there is
// no report, and the Comparison is not Same.
func (r *Runner) Compare(ctx context.Context, conn Conn, step, first, second string, full bool) (*Comparison, error) {
	c := &Comparison{First: sideName(first), Second: sideName(second)}
	dir := filepath.Join(cmp.Or(r.TempDir, os.TempDir()), "one-compare")
	if !r.Preview {
		var err error
		if dir, err = os.MkdirTemp(r.TempDir, "one-compare-"); err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir) //nolint:errcheck // a temporary folder
	}
	file, kind := filepath.Join(dir, "report.txt"), "Brief"
	if full {
		kind = "Full"
	}
	opts := slices.Concat([]string{"/CompareCfg"}, side("First", first), side("Second", second),
		[]string{"-ReportType", kind, "-ReportFormat", "txt", "-ReportFile", file})
	if _, err := r.Designer(ctx, conn, step, opts...); err != nil || r.Preview {
		return c, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("отчёт о сравнении не прочитан: %w", err)
	}
	report := strings.Trim(DecodeLog(data), "\n")
	legend, lines := splitReport(report)
	switch {
	case len(lines) > 0:
		c.Report = report
	case legend:
		c.Same = true
	default: // never called the same for want of a report
		return nil, fmt.Errorf("отчёт о сравнении пуст: %s", file)
	}
	return c, nil
}

func side(which, cfg string) []string {
	key := "-" + which + "ConfigurationType"
	switch cfg {
	case MainCfg:
		return []string{key, "MainConfiguration"}
	case DBCfg:
		return []string{key, "DBConfiguration"}
	}
	return []string{key, "File", "-" + which + "File", cfg}
}

func sideName(cfg string) string {
	if cfg == MainCfg || cfg == DBCfg {
		return cfg
	}
	return filepath.Base(cfg)
}

// splitReport tells the legend a report starts with (what ***, -->, <---
// and ^ stand for) from the differences after it. The report of equal
// configurations is the legend alone.
func splitReport(report string) (legend bool, lines []string) {
	for l := range strings.SplitSeq(report, "\n") {
		l = strings.TrimRight(l, " \t\r")
		mark, _, _ := strings.Cut(strings.TrimSpace(l), "- ")
		switch {
		case mark == "" && strings.TrimSpace(l) == "":
		case len(lines) == 0 && slices.Contains(marks, mark):
			legend = true
		default:
			lines = append(lines, l)
		}
	}
	return legend, lines
}
