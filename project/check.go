// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/git"
	"github.com/assanoff/one/platform"
)

// checkModes are the modes /CheckModules takes, without the leading "-".
var checkModes = []string{
	"ThinClient", "WebClient", "MobileClient", "Server", "ExternalConnection",
	"ThickClientOrdinaryApplication", "ThickClientManagedApplication",
	"ThickClientServerManagedApplication", "ThickClientServerOrdinaryApplication",
	"MobileAppClient", "MobileAppServer",
}

// defaultCheckModes are the modes for a configuration that sets none: an
// ordinary application is checked as the thick client with the server and
// the external connection, a managed one as the thin client.
func defaultCheckModes(root string) []string {
	cfg, err := os.ReadFile(filepath.Join(root, "Configuration.xml"))
	if err == nil && bytes.Contains(cfg, []byte("<DefaultRunMode>ManagedApplication<")) {
		return []string{"ThinClient", "Server", "ExternalConnection"}
	}
	return []string{"ThickClientOrdinaryApplication", "Server", "ExternalConnection"}
}

// isModeSep separates the modes of a list: commas, spaces.
func isModeSep(r rune) bool { return r == ',' || r == ' ' }

// checkArgs turns modes into /CheckModules options.
func checkArgs(modes []string) ([]string, error) {
	var args []string
	last := ""
	for _, m := range modes {
		for f := range strings.FieldsFuncSeq(m, isModeSep) {
			i := slices.IndexFunc(checkModes, func(k string) bool {
				return strings.EqualFold(f, k)
			})
			if i >= 0 {
				f = checkModes[i]
			}
			switch {
			case i < 0:
				return nil, fmt.Errorf("неизвестный режим проверки модулей: %s (есть: %s)",
					f, strings.Join(checkModes, ", "))
			case f == "ThickClientManagedApplication":
				// Put last: when it comes first, the platform skips the rest.
				last = "-" + f
			default:
				args = append(args, "-"+f)
			}
		}
	}
	if last != "" {
		args = append(args, last)
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("не задано ни одного режима проверки модулей")
	}
	return args, nil
}

// CheckOptions are the switches of CheckModules.
type CheckOptions struct {
	Modes    []string // instead of the project's; such a check says nothing of a load
	Extended bool     // -ExtendedModulesCheck
	Baseline bool     // take the errors of this check as the known ones
}

// CheckModules runs the module check of the main configuration. The errors
// known before, the baseline of the base in .one\check, are counted, not
// failed on: a configuration may carry hundreds of old ones, and a check
// that always fails is not looked at. Only an error the baseline lacks
// fails it; one gone is dropped from the baseline. The first check has no
// baseline yet: it shows all the errors and keeps the old ones (firstErrors).
func (p *Project) CheckModules(ctx context.Context, o CheckOptions) error {
	c, err := p.runCheck(ctx, o)
	if err != nil || c == nil {
		return err
	}
	return p.report(ctx, c)
}

// moduleCheck is a check that has run.
type moduleCheck struct {
	CheckOptions
	errs   []checkError // all of them, those known before too
	log    string       // the file of its log
	file   string       // the baseline
	failed bool         // the last check, before this one or the load it follows, had not passed
}

// runCheck has the Designer check the modules; nil with -n.
func (p *Project) runCheck(ctx context.Context, o CheckOptions) (*moduleCheck, error) {
	modes := o.Modes
	if len(modes) == 0 {
		modes = p.CheckModes
	}
	if len(modes) == 0 {
		modes = defaultCheckModes(p.Root)
	}
	args, err := checkArgs(modes)
	if err != nil {
		return nil, err
	}
	file := p.baselineFile(args, o.Extended)
	args = append([]string{"/CheckModules"}, args...)
	if o.Extended {
		args = append(args, "-ExtendedModulesCheck")
	}
	r := *p.Runner
	r.NoLog = true // of the errors only some are printed: printErrors
	res, runErr := r.Designer(ctx, p.Conn, "check", args...)
	if p.Preview {
		return nil, runErr
	}
	var errs []checkError
	var other []string
	if res != nil {
		errs, other = parseCheck(res.Lines)
	}
	if runErr != nil && (len(errs) == 0 || res.Cut) {
		if res != nil {
			p.Runner.PrintLog(res)
		}
		return nil, fmt.Errorf("проверка модулей не выполнена: %w", runErr)
	}
	if runErr != nil {
		// A line of a failed check that is no error of a module, nor noise,
		// is taken for an error of its own: unknown, it fails the check.
		for _, l := range other {
			errs = append(errs, checkError{head: l})
		}
	}
	if p.Runner.Verbose {
		p.Runner.PrintLog(res)
	}
	return &moduleCheck{CheckOptions: o, errs: errs, log: res.LogFile, file: file, failed: p.Unchecked()}, nil
}

// report says how the check went and keeps its errors for the next one; new
// ones are its error.
func (p *Project) report(ctx context.Context, c *moduleCheck) error {
	known, err := readBaseline(c.file)
	if err != nil {
		return err
	}
	var fresh, old []checkError
	switch {
	case c.Baseline:
		old = c.errs
	case known != nil:
		fresh, old = sortErrors(known, c.errs)
	default:
		if fresh, old, err = p.firstErrors(ctx, c.errs); err != nil {
			return err
		}
	}
	// The baseline keeps the old errors still there: a fixed one is gone.
	if err := writeBaseline(c.file, old); err != nil {
		return err
	}
	// A deploy checks again until a check passes. One of a kind that has no known
	// errors yet cannot tell the old ones from those the last check failed by.
	if unsure := known == nil && !c.Baseline && len(old) > 0 && c.failed; len(c.Modes) == 0 {
		if err := p.setLeft(stepCheck, len(fresh) > 0 || unsure); err != nil {
			return err
		}
	}
	fresh, old = places(fresh), places(old)
	if c.Baseline {
		p.Say("Проверка модулей: ошибок %d, теперь они известные", len(old))
		return nil
	}
	if known == nil && len(old) > 0 {
		title := fmt.Sprintf("Старые ошибки (%d), их объекты как в коммите; потом one о них только напомнит:", len(old))
		p.printErrors(p.Out, title, old, c.log)
	}
	switch {
	case len(fresh) > 0 && len(old) > 0:
		p.printErrors(p.Runner.Out, "Новые ошибки:", fresh, c.log)
		return fmt.Errorf("проверка модулей %s: новых ошибок %d, они выше; старых %d\n%s",
			p.Base.Name, len(fresh), len(old), c.accept())
	case len(fresh) > 0:
		p.printErrors(p.Runner.Out, "Ошибки:", fresh, c.log)
		return fmt.Errorf("проверка модулей %s: ошибок %d, они выше\n%s", p.Base.Name, len(fresh), c.accept())
	case len(old) > 0:
		p.Say("Проверка модулей: новых ошибок нет, старых %d", len(old))
	default:
		p.Say("Проверка модулей: ошибок нет")
	}
	return nil
}

// accept is how to take the errors of the check for known ones, which are kept
// for its modes apart.
func (c *moduleCheck) accept() string {
	how := "если так и задумано: one cfg check --baseline"
	if c.Extended {
		how += " --extended"
	}
	if len(c.Modes) > 0 {
		how += " --modes " + strings.Join(c.Modes, ",")
	}
	return how
}

// firstErrors parts the errors of the first check of a base, which has no
// known ones to go by: an error in an object whose files differ from HEAD is
// new, the rest are old. Without a commit to compare with none can be called
// old.
func (p *Project) firstErrors(ctx context.Context, errs []checkError) (fresh, old []checkError, err error) {
	if len(errs) == 0 {
		return nil, nil, nil
	}
	head := ""
	if p.Root != "" && git.IsRepo(p.Root) {
		if head, err = p.Repo().Head(ctx); err != nil {
			return nil, nil, err
		}
	}
	if head == "" {
		p.Say("Первая проверка модулей %s: коммита, с которым сравнить, нет, все ошибки считаются новыми", p.Base.Name)
		return errs, nil, nil
	}
	changed, err := p.Repo().Lines(ctx, "status", "--porcelain", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, nil, err
	}
	for _, e := range errs {
		path := e.path()
		if path != "" && slices.ContainsFunc(changed, func(l string) bool {
			rest, ok := strings.CutPrefix(l[len("XY "):], path)
			return ok && (rest == ".xml" || strings.HasPrefix(rest, "/"))
		}) {
			fresh = append(fresh, e)
		} else {
			old = append(old, e)
		}
	}
	return fresh, old, nil
}

// maxErrors are how many errors of a check are printed: the log has them all.
const maxErrors = 10

// printErrors writes the errors to w: those the check fails by to the output of
// the runner, which has them with -q too.
func (p *Project) printErrors(w io.Writer, title string, errs []checkError, log string) {
	if w == nil {
		return
	}
	lines := []string{platform.Step(false) + title}
	for _, e := range errs[:min(len(errs), maxErrors)] {
		lines = append(lines, "    "+e.head)
		if e.code != "" {
			lines = append(lines, "        "+e.code)
		}
	}
	if n := len(errs) - maxErrors; n > 0 {
		lines = append(lines, fmt.Sprintf("    ... и еще %d, все в логе %s", n, p.Short(log)))
	}
	_, _ = fmt.Fprintln(w, strings.Join(lines, "\n"))
}

// checkError is one error of the module check: its line with the module
// and the place, and the statement with the mode of the check.
type checkError struct {
	head, code string
}

// checkMode ends the statement of an error with the mode of the check.
var checkMode = regexp.MustCompile(`^(.*\(Проверка: )([^()]*)\)$`)

// places are the errors for a person: one a place, with all the modes it was
// found in. The baseline has one a mode.
func places(errs []checkError) []checkError {
	var list []checkError
	at := map[string]int{}
	for _, e := range errs {
		m := checkMode.FindStringSubmatch(e.code)
		if m == nil {
			list = append(list, e)
			continue
		}
		key := e.head + "\n" + m[1]
		i, seen := at[key]
		if !seen {
			at[key] = len(list)
			list = append(list, e)
			continue
		}
		list[i].code = strings.TrimSuffix(list[i].code, ")") + ", " + m[2] + ")"
	}
	return list
}

// checkHead is the first line of an error: {Module(line,column)}: message.
var checkHead = regexp.MustCompile(`^\{(.+)\(\d+,\d+\)\}: (.*)$`)

// key is the error without its place: the module, the message and the
// statement, so that a line moved by an edit above it is the same error
// and a new call that fails is a new one.
func (e checkError) key() string {
	m := checkHead.FindStringSubmatch(e.head)
	head := e.head
	if m != nil {
		head = m[1] + ": " + m[2]
	}
	return head + "\n    " + strings.Join(strings.Fields(e.code), " ")
}

// path is where the files of the object with the module of e lie in the tree,
// without .xml: CommonModules/Отчеты, Ext for a module of the configuration
// itself; "" for an error of no module.
func (e checkError) path() string {
	m := checkHead.FindStringSubmatch(e.head)
	switch {
	case m == nil:
		return ""
	case !strings.Contains(m[1], "."):
		return "Ext"
	}
	return objectPath(topObject(platform.ObjectName(m[1])))
}

// parseCheck reads the errors of the lines of a check log without its
// noise, and the lines that are not part of one.
func parseCheck(lines []string) (errs []checkError, other []string) {
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		switch {
		case t == "":
		case checkHead.MatchString(t):
			e := checkError{head: t}
			if i+1 < len(lines) && strings.Contains(lines[i+1], "(Проверка:") {
				i++
				e.code = strings.TrimSpace(lines[i])
			}
			errs = append(errs, e)
		default:
			other = append(other, t)
		}
	}
	return errs, other
}

// sortErrors parts errs into the new ones and the old ones, those the
// baseline known has: as many of an error as it counts.
func sortErrors(known map[string]int, errs []checkError) (fresh, old []checkError) {
	left := maps.Clone(known)
	for _, e := range errs {
		if k := e.key(); left[k] > 0 {
			left[k]--
			old = append(old, e)
		} else {
			fresh = append(fresh, e)
		}
	}
	return fresh, old
}

// baselineFile is the baseline of the base for the modes of the check.
func (p *Project) baselineFile(modes []string, extended bool) string {
	name := strings.ReplaceAll(strings.Join(modes, "+"), "-", "")
	if extended {
		name += "+Extended"
	}
	return p.oneDir("check", p.Base.Name+"-"+name+".txt")
}

// readBaseline counts the errors of a baseline by key; nil when there is none
// yet.
func readBaseline(file string) (map[string]int, error) {
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	known := map[string]int{}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for i := 0; i+1 < len(lines); i += 2 {
		known[lines[i]+"\n"+lines[i+1]]++
	}
	return known, nil
}

// writeBaseline keeps the keys of errs, two lines each, sorted.
func writeBaseline(file string, errs []checkError) error {
	keys := make([]string, 0, len(errs))
	for _, e := range errs {
		keys = append(keys, e.key())
	}
	slices.Sort(keys)
	text := strings.Join(keys, "\n")
	if text != "" {
		text += "\n"
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return fileflow.ReplaceBytes(file, []byte(text), 0o644)
}
