// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package platform

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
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

// How a comparison finds the two versions of an object. By identifiers alone,
// a renamed object is a changed one, and one deleted and made anew under the
// same name is another object, as it is for the data of a base. By names,
// what has no pair by its identifier is looked up by its name: for
// configurations of different origin, whose identifiers are all different.
// Not told, 8.3.27 does the second.
const (
	ByIDs   = "ByObjectIDs"
	ByNames = "ByObjectNames"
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
// there on one side only. The report does not mark an object in which only
// the order of its parts is another; it is changed too. One only moved among
// the others is not.
func (c *Comparison) Objects() []string {
	var names []string
	moved := "" // an object with no mark, till a line tells of its parts
	for _, l := range c.Lines() {
		if moved != "" && strings.HasPrefix(l, "\t\t\t- ") {
			names, moved = append(names, moved), ""
		}
		l, ok := strings.CutPrefix(l, "\t\t- ") // under the configuration itself
		if !ok {
			continue
		}
		moved = ""
		n := l
		for _, m := range marks {
			if n, ok = strings.CutPrefix(l, m); ok {
				break
			}
		}
		switch {
		case !strings.Contains(n, "."):
		case ok:
			names = append(names, n)
		case !strings.Contains(n, " "): // else a property of the configuration
			moved = n
		}
	}
	return names
}

// Has reports whether an object, Catalog.Товары, is among those that differ.
// The report names it Справочник.Товары, so the name alone decides. One of
// another kind with the same name counts too: a needless alarm is better than
// a missed one.
func (c *Comparison) Has(object string) bool {
	_, name, _ := strings.Cut(object, ".")
	return slices.ContainsFunc(c.Objects(), func(o string) bool {
		_, n, _ := strings.Cut(o, ".")
		return n == name
	})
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
//
// The objects are paired by their identifiers, as the update of a database
// pairs them: by names one deleted and made anew would be the same, and its
// data would go without a word.
func (r *Runner) Compare(ctx context.Context, conn Conn, step, first, second string, full bool) (*Comparison, error) {
	return r.CompareBy(ctx, conn, step, first, second, ByIDs, full)
}

// CompareBy is Compare that pairs the objects by mapping, ByIDs or ByNames.
// The platform now and then loses a part of the differences or all of them,
// so no report is taken at its word: see sameTwice and repeated.
func (r *Runner) CompareBy(ctx context.Context, conn Conn, step, first, second, mapping string, full bool) (
	*Comparison, error,
) {
	return r.compareBy(ctx, conn, step, first, second, mapping, full, r.sameTwice)
}

// CompareLight is CompareBy that asks only once more when the answer is that
// the configurations are the same: for a check whose miss another one finds.
func (r *Runner) CompareLight(ctx context.Context, conn Conn, step, first, second, mapping string, full bool) (
	*Comparison, error,
) {
	return r.compareBy(ctx, conn, step, first, second, mapping, full, r.compare)
}

// compareBy is CompareBy; same checks the answer that there is no difference.
func (r *Runner) compareBy(ctx context.Context, conn Conn, step, first, second, mapping string, full bool,
	same func(ctx context.Context, conn Conn, step, dir, first, second, mapping string, full bool) (*Comparison, error),
) (*Comparison, error) {
	dir := filepath.Join(cmp.Or(r.TempDir, os.TempDir()), "one-compare")
	if !r.Preview {
		var err error
		if dir, err = os.MkdirTemp(r.TempDir, "one-compare-"); err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir) //nolint:errcheck // a temporary folder
	}
	c, err := r.compare(ctx, conn, step, dir, first, second, mapping, full)
	if err != nil {
		return nil, err
	}
	if c.Same {
		if c, err = same(ctx, conn, step, dir, first, second, mapping, full); err != nil {
			return nil, err
		}
	}
	if !c.Same && !r.Preview {
		if c, err = r.repeated(ctx, conn, step, dir, first, second, mapping, full, c); err != nil {
			return nil, err
		}
	}
	c.First, c.Second = sideName(first), sideName(second)
	return c, nil
}

// sameTwice checks the answer that two configurations are the same. Now and
// then, a few times in a hundred, 8.3.27 writes the report of equal ones,
// the legend alone, about different ones, and nothing else tells: not the
// exit code, not the log. So the configurations of the base are dumped:
// equal ones are equal byte for byte. Else the .cf are compared, more than
// once: configurations that say the same may have different bytes.
func (r *Runner) sameTwice(ctx context.Context, conn Conn, step, dir, first, second, mapping string, full bool) (
	*Comparison, error,
) {
	r.say("отличий нет, проверяю еще раз: изредка платформа отвечает так и о разных конфигурациях")
	var sums []string
	files := []string{first, second}
	for i, cfg := range files {
		if key := map[string]string{MainCfg: "/DumpCfg", DBCfg: "/DumpDBCfg"}[cfg]; key != "" {
			files[i] = filepath.Join(dir, cfg+".cf")
			if _, err := r.Designer(ctx, conn, step+"-dump", key, files[i]); err != nil {
				return nil, fmt.Errorf("отличий нет, но проверить это не удалось: %w", err)
			}
		}
		sum, err := fileSum(files[i])
		if err != nil {
			return nil, err
		}
		sums = append(sums, sum)
	}
	if sums[0] == sums[1] {
		return &Comparison{Same: true}, nil
	}
	const again = 4
	for try := 1; ; try++ {
		c, err := r.compare(ctx, conn, step, dir, files[0], files[1], mapping, full)
		if err != nil || !c.Same || try == again {
			return c, err
		}
	}
}

// repeated compares again till a report comes a second time, and gives that
// one. About once in a hundred runs 8.3.27 leaves lines out of a report, now
// these and now those, and nothing tells of it.
func (r *Runner) repeated(
	ctx context.Context, conn Conn, step, dir, first, second, mapping string, full bool, c *Comparison,
) (*Comparison, error) {
	seen := []string{c.Report}
	const again = 6
	for range again {
		c, err := r.compare(ctx, conn, step, dir, first, second, mapping, full)
		switch {
		case err != nil:
			return nil, err
		case c.Same: // a false answer: there was a report with differences
		case slices.Contains(seen, c.Report):
			return c, nil
		default:
			seen = append(seen, c.Report)
		}
	}
	return nil, fmt.Errorf("платформа сравнила одни и те же конфигурации %d раз и каждый раз ответила по-разному", again+1)
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read only
	h := sha256.New()
	_, err = io.Copy(h, f)
	return string(h.Sum(nil)), err
}

// compare is one run of /CompareCfg, its report going through a file in dir.
func (r *Runner) compare(ctx context.Context, conn Conn, step, dir, first, second, mapping string, full bool) (
	*Comparison, error,
) {
	file, kind := filepath.Join(dir, "report.txt"), "Brief"
	if full {
		kind = "Full"
	}
	opts := slices.Concat([]string{"/CompareCfg"}, side("First", first), side("Second", second),
		[]string{"-MappingRule", mapping, "-ReportType", kind, "-ReportFormat", "txt", "-ReportFile", file})
	c := &Comparison{}
	if _, err := r.Designer(ctx, conn, step, opts...); err != nil || r.Preview {
		return c, err
	}
	data, err := os.ReadFile(file)
	if err = cmp.Or(err, os.Remove(file)); err != nil { // the next run must write its own
		return nil, fmt.Errorf("отчет о сравнении не прочитан: %w", err)
	}
	report := strings.Trim(DecodeLog(data), "\n")
	legend, lines := splitReport(report)
	switch {
	case len(lines) > 0:
		c.Report = report
	case legend:
		c.Same = true
	default: // never called the same for want of a report
		return nil, fmt.Errorf("отчет о сравнении пуст: %s", file)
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
