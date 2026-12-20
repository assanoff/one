// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/fileflow"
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
	Extended bool // -ExtendedModulesCheck
	Baseline bool // take the errors of this check as the known ones
}

// CheckModules runs the module check of the main configuration. The errors
// known before, the baseline of the base in .one\check, are counted, not
// failed on: a configuration may carry hundreds of old ones, and a check
// that always fails is not looked at. Only an error the baseline lacks
// fails it; one gone is dropped from the baseline. The first check, with
// no baseline yet, makes it.
func (p *Project) CheckModules(ctx context.Context, o CheckOptions) error {
	modes := p.CheckModes
	if len(modes) == 0 {
		modes = defaultCheckModes(p.Root)
	}
	args, err := checkArgs(modes)
	if err != nil {
		return err
	}
	file := p.baselineFile(args, o.Extended)
	args = append([]string{"/CheckModules"}, args...)
	if o.Extended {
		args = append(args, "-ExtendedModulesCheck")
	}
	r := *p.Runner
	r.NoLog = true // the errors of the baseline are not printed: only the new ones
	res, runErr := r.Designer(ctx, p.Conn, "check", args...)
	if p.Preview {
		return runErr
	}
	var errs []checkError
	var other []string
	if res != nil {
		errs, other = parseCheck(res.Lines)
	}
	if runErr != nil && len(errs) == 0 {
		if res != nil {
			p.Runner.PrintLog(res)
		}
		return fmt.Errorf("проверка модулей не выполнена: %w", runErr)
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
	known, had, err := readBaseline(file)
	if err != nil {
		return err
	}
	if o.Baseline || !had {
		if err := writeBaseline(file, errs); err != nil {
			return err
		}
		switch {
		case o.Baseline:
			p.Say("Базовый список ошибок проверки: %d – %s", len(errs), file)
		case len(errs) > 0:
			p.Say("Базового списка ошибок проверки ещё не было: ошибки этой проверки (%d) записаны как известные – %s. "+
				"Дальше код 1 только на новые; все ошибки – в логе %s", len(errs), file, res.LogFile)
		default:
			p.Done("Проверка модулей: ошибок нет")
		}
		return nil
	}
	fresh, old := sortErrors(known, errs)
	fixed := 0
	for _, n := range known {
		fixed += n
	}
	fixed -= len(old)
	if fixed > 0 || len(fresh) > 0 {
		// The baseline keeps the old errors still there: a fixed one is gone.
		if err := writeBaseline(file, old); err != nil {
			return err
		}
	}
	summary := fmt.Sprintf("старых ошибок %d (как в базовом списке)", len(old))
	if fixed > 0 {
		summary += fmt.Sprintf(", исправлено %d", fixed)
	}
	if len(fresh) == 0 {
		if len(old) == 0 {
			p.Done("Проверка модулей: ошибок нет")
		} else {
			p.Done("Проверка модулей: %s, новых нет", summary)
		}
		return nil
	}
	p.Say("Проверка модулей: новые ошибки (%d):", len(fresh))
	for i, e := range fresh {
		// One place checked in several modes is one head with a line a mode.
		if i == 0 || e.head != fresh[i-1].head {
			p.Line("%s", e.head)
		}
		if e.code != "" {
			p.Line("    %s", e.code)
		}
	}
	return fmt.Errorf("проверка модулей: новых ошибок %d (выше), %s – %s. "+
		"Если новые – не ошибки, а так и задумано: one cfg check --baseline", len(fresh), summary, file)
}

// checkError is one error of the module check: its line with the module
// and the place, and the statement with the mode of the check.
type checkError struct {
	head, code string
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

// readBaseline counts the errors of a baseline by key; had is false when
// there is none yet.
func readBaseline(file string) (known map[string]int, had bool, err error) {
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	known = map[string]int{}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for i := 0; i+1 < len(lines); i += 2 {
		known[lines[i]+"\n"+lines[i+1]]++
	}
	return known, true, nil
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
