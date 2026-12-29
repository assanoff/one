// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/platform"
)

// baseView is a base on a page: what the key may do with it decides which
// buttons it has.
type baseView struct {
	BaseInfo
	Can       map[string]bool // the operations the key may run on it
	Prod      bool
	Server    bool   // in a cluster
	AllowProd string // the flag its commands take
	Under     *Op    // the operation under way
}

func (s *Server) baseView(u *User, name string, files []FileInfo) baseView {
	b := s.cfg.Bases[name]
	v := baseView{
		BaseInfo: s.baseInfo(b, files), Can: s.can(u, b), Prod: b.Role == config.RoleProd,
		Server: b.Ref != "", AllowProd: allowProd(b),
	}
	for _, op := range s.ops.snapshot("", name) {
		if op.under() {
			v.Under = &op
		}
	}
	return v
}

// can are the operations u may run on b: the buttons of its page. The
// operation checks the same again when it starts.
func (s *Server) can(u *User, b *Base) map[string]bool {
	can := map[string]bool{}
	for name, kind := range opKinds {
		can[name] = (!kind.server || b.File == "") && s.mayRun(u, kind, OpRequest{Op: name, Base: b.Name}, b) == nil
	}
	return can
}

// Code reports whether the key may run code in the base.
func (v baseView) Code() bool {
	return v.Can["data.exec"] || v.Can["data.call"] || v.Can["enterprise.run"]
}

// clusterView is the cluster page: a server base, its lock and sessions,
// the working processes.
type clusterView struct {
	Base        string
	Bases       []string // the server bases the key sees
	Sessions    []cluster.Session
	Connections []cluster.Connection
	Processes   []cluster.Process
	Lock        *cluster.Infobase
	Err         string
	LockErr     string
	CanManage   bool // act on this base, and prod-act if it is prod
	AllowProd   string
}

// clusterFor picks the base of the page, the first unless one is named.
func (s *Server) clusterFor(u *User, name string) *clusterView {
	v := &clusterView{}
	for _, n := range s.cfg.Names() {
		if s.cfg.Bases[n].Ref != "" && u.Sees(n) {
			v.Bases = append(v.Bases, n)
		}
	}
	if len(v.Bases) == 0 {
		return v
	}
	v.Base = name
	if !slices.Contains(v.Bases, name) {
		v.Base = v.Bases[0]
	}
	b := s.cfg.Bases[v.Base]
	v.AllowProd, v.CanManage = allowProd(b), s.can(u, b)["cluster.lock"]
	return v
}

// read asks the cluster for the state of the page's base.
func (v *clusterView) read(ctx context.Context, s *Server, u *User) {
	if v.Base == "" {
		return
	}
	var err error
	if v.Sessions, err = s.sessionsFor(ctx, u, v.Base, nil, false); err != nil {
		v.Err = asAPI(err).msg
		return
	}
	if v.Lock, err = s.lockState(ctx, u, v.Base); err != nil {
		v.LockErr = asAPI(err).msg
	}
	v.Connections, _ = s.connectionsFor(ctx, u, v.Base)
	if c, err := s.cluster(); err == nil {
		v.Processes, _ = c.Processes(ctx)
	}
}

// opView is an operation on a page: its state and, once it ends, what it
// found or did.
type opView struct {
	Op
	CanCancel bool
	Reports   []reportView
	Messages  []string // of the code or the client it ran
	Value     string   // the result of the code
	Note      string   // what is left to do
	Quiet     bool     // the code said nothing
}

// Under reports whether it has not ended: the page asks on.
func (v opView) Under() bool { return v.under() }

// Took is how long it ran.
func (v opView) Took() string {
	if v.Finished == nil {
		return ""
	}
	return v.Finished.Sub(v.Started).Round(time.Second).String()
}

// reportView is a comparison of two configurations.
type reportView struct {
	Title string
	Same  bool
	Rows  []platform.Row
}

func newOpView(op Op, can bool) opView {
	v := opView{Op: op, CanCancel: can && op.under()}
	report := func(title string, c *platform.Comparison) {
		if c != nil {
			v.Reports = append(v.Reports, reportView{Title: title, Same: c.Same, Rows: c.Rows()})
		}
	}
	switch res := op.Result.(type) {
	case *platform.Comparison:
		report(compareTitle(res), res)
	case *PushResult:
		report("Что изменит F7", res.Pending)
		if res.Unaccepted != nil && op.Error != nil {
			report("Непринятые правки", res.Unaccepted)
			v.Error = new(strings.Replace(*op.Error, brief(res.Unaccepted)+"\n", "", 1)) // the report below has them
		}
		switch {
		case res.Pending == nil || op.State != StateDone:
		case res.Pending.Same:
			v.Note = "Принимать нечего: конфигурация базы данных уже такая же."
		default:
			v.Note = "Доставлено в основную конфигурацию, база данных работает по прежней. " +
				"Базу данных примет F7 в Конфигураторе; передумали: кнопка Вернуть на странице базы."
		}
	case *RollbackResult:
		report("Что изменил возврат к конфигурации базы данных", swapped(res.Lost))
	case *platform.RunResult:
		v.Messages = res.Messages
		v.Quiet = len(v.Messages) == 0 && op.State == StateDone
	case *data.ExecResult:
		v.Messages = res.Messages
		if res.Result != nil {
			v.Value = pretty(res.Result)
		}
		v.Quiet = len(v.Messages) == 0 && v.Value == "" && op.State == StateDone
	}
	return v
}

// swapped is c with its sides changed places: a rollback compares the
// database's configuration with the main one, and does the opposite.
func swapped(c *platform.Comparison) *platform.Comparison {
	if c == nil {
		return nil
	}
	marks := strings.NewReplacer("- "+platform.FirstOnly, "- "+platform.SecondOnly,
		"- "+platform.SecondOnly, "- "+platform.FirstOnly)
	return &platform.Comparison{First: c.Second, Second: c.First, Same: c.Same, Report: marks.Replace(c.Report)}
}

// compareTitle says what a comparison is for, as the buttons do.
func compareTitle(c *platform.Comparison) string {
	switch c.Second {
	case platform.MainCfg:
		return "Что изменит F7"
	case platform.DBCfg:
		return "Что изменит возврат к конфигурации базы данных"
	}
	return "Что изменит загрузка " + c.Second
}

func pretty(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err.Error()
	}
	return string(b)
}

// stateWords are the states of an operation for people.
var stateWords = map[string]string{
	StateQueued: "в очереди", StateRunning: "идет", StateDone: "выполнена",
	StateFailed: "ошибка", StateCanceled: "прервана",
}

func stateWord(state string) string { return stateWords[state] }

// markSigns are the marks of a report for people, and their classes.
var markSigns = map[string][2]string{
	platform.Changed:    {"*", "changed"},
	platform.FirstOnly:  {"-", "gone"},
	platform.SecondOnly: {"+", "new"},
	platform.Moved:      {"~", "moved"},
	"":                  {"", "plain"},
}

func markSign(mark string) string { return markSigns[mark][0] }

func markClass(mark string) string { return markSigns[mark][1] }

// indent is the class of a row's depth: the page has no inline styles.
func indent(depth int) string {
	return "d" + string(rune('0'+min(depth, 9)))
}

// roleWord is the role of a base for people.
func roleWord(role string) string {
	return map[config.Role]string{
		config.RoleProd: "рабочая", config.RoleData: "копия с данными",
		config.RoleDev: "база разработки", config.RoleScratch: "временная",
	}[config.Role(role)]
}

// formView is a form that is one button: it starts an operation.
type formView struct {
	Base, Op, Label string
	Confirm         string // what it asks before; "" for nothing
	Args            []formArg
}

type formArg struct{ Name, Value string }

// newForm is for the pages; args are the operation's: name, value and so on.
func newForm(base, op, label, confirm string, args ...string) formView {
	f := formView{Base: base, Op: op, Label: label, Confirm: confirm}
	for p := range slices.Chunk(args, 2) {
		f.Args = append(f.Args, formArg{p[0], p[1]})
	}
	return f
}

// fieldsView is a part of an object's description: its attributes, the
// dimensions, a tabular section.
type fieldsView struct {
	Title  string
	Fields []data.Field
}

func newFieldsView(title string, fields []data.Field) fieldsView {
	return fieldsView{title, fields}
}
