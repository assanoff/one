// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
	"github.com/assanoff/one/project"
)

// maxUpload is the largest .cf the agent takes.
const maxUpload = 4 << 30

func stamp() string { return time.Now().Format("20060102-150405") }

// say writes a step of an operation to its log.
func say(op *Op, format string, args ...any) {
	_, _ = fmt.Fprintf(op.log, platform.Step(op.Preview)+format+"\n", args...)
}

// connOf is how 1cv8 reaches b: as its admin, else its data user.
func connOf(b *Base, a cluster.Auth) platform.Conn {
	return platform.Conn{File: b.File, Server: b.Server, Ref: b.Ref, User: a.User, Password: a.Password}
}

// designerConn is how the Designer reaches the base of op, past a lock of
// its sessions too. The client and COM get no code: a lock is there to keep
// them out while someone presses F7.
func (s *Server) designerConn(ctx context.Context, op *Op) (platform.Conn, error) {
	b := s.cfg.Bases[op.Base]
	a, err := s.account(b)
	if err != nil {
		return platform.Conn{}, err
	}
	conn := connOf(b, a)
	conn.UC, err = s.permission(ctx, op, a)
	return conn, err
}

// dump has the Designer make a file of the agent's files with flag
// (/DumpCfg, /DumpDBCfg, /DumpIB): it writes a part file, which gets its name only when
// whole, so a file broken halfway never looks done.
func (s *Server) dump(ctx context.Context, op *Op, r *platform.Runner, conn platform.Conn, step, flag, name string) error {
	_, err := s.dumpRun(ctx, op, r, conn, step, flag, name)
	return err
}

// dumpRun is dump with what the Designer said; nil, if it did not run.
func (s *Server) dumpRun(ctx context.Context, op *Op, r *platform.Runner, conn platform.Conn,
	step, flag, name string,
) (*platform.Result, error) {
	dir := s.cfg.Path(FilesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tmp := filepath.Join(dir, "."+name+".part")
	res, err := r.Designer(ctx, conn, step, flag, tmp)
	if err != nil {
		removePart(tmp)
		return res, err
	}
	if op.Preview {
		return res, nil
	}
	return res, s.keep(op, tmp, name)
}

// keep makes a whole file of the operation, tmp, a file of the agent, name.
func (s *Server) keep(op *Op, tmp, name string) error {
	dir := s.cfg.Path(FilesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	s.ops.set(op, func(o *Op) { o.Files = append(o.Files, name) })
	_, _ = fmt.Fprintf(op.log, "файл: %s\n", name)
	return nil
}

// removePart removes a part file and what 1cv8 stopped halfway leaves
// beside it: the name with .n1 for .part, as big as the file was by then.
func removePart(tmp string) {
	dir, base := filepath.Split(tmp)
	prefix := strings.TrimSuffix(base, ".part") + "."
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// takeBase gives an operation its base whole, for a .dt, and how the
// Designer reaches it: the agent's own connection closed and calls refused
// until release. A file base must not be open by anyone else: the Designer
// cannot have it exclusively then. Work on the main configuration does not
// need it: people and exchanges go on.
func (s *Server) takeBase(ctx context.Context, op *Op) (platform.Conn, func(), error) {
	b := s.cfg.Bases[op.Base]
	conn, err := s.designerConn(ctx, op)
	if err != nil {
		return conn, nil, err
	}
	release, err := s.pool.hold(ctx, b.Name, fmt.Sprintf("идет операция %s %s", op.Op, op.ID))
	if err != nil {
		return conn, nil, err
	}
	if b.File != "" {
		open, err := ib.InUse(b.File)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = config.NotFound("нет файловой базы %s (%s)", b.Name, b.File)
		case err == nil && open:
			err = config.Refused("база %s открыта в Конфигураторе, клиенте или через COM: "+
				"закройте ее и повторите", b.Name)
		}
		if err != nil {
			release()
			return conn, nil, err
		}
	}
	return conn, release, nil
}

// baseOfFile is the base a file of the agent belongs to: the longest base
// name its name starts with, and a dash.
func (s *Server) baseOfFile(name string) string {
	base := ""
	for _, n := range s.cfg.Names() {
		if strings.HasPrefix(name, n+"-") && len(n) > len(base) {
			base = n
		}
	}
	return base
}

// checkFileName refuses a name that is not a plain file name.
func checkFileName(name string) error {
	bad := func(r rune) bool {
		return r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r)
	}
	if name == "" || len(name) > 200 || strings.HasPrefix(name, ".") || strings.ContainsFunc(name, bad) {
		return errUsage("имя файла %q: без каталогов и знаков /\\:*?\"<>|, не с точки", name)
	}
	return nil
}

// upload is the path of the file an operation takes: one of the agent's
// files, of the operation's base. It must be there unless the operation
// only shows its plan.
func (s *Server) upload(req OpRequest, name string) (string, error) {
	want := ".cf"
	if req.Op == "enterprise.run" {
		want = ".epf или .erf"
	}
	if name == "" {
		return "", errUsage("нужен file: %s в файлах агента (PUT /v1/files/%s-...)", want, req.Base)
	}
	if err := checkFileName(name); err != nil {
		return "", err
	}
	kind := uploadOp(name)
	switch {
	case kind == "", (kind == "enterprise.run") != (req.Op == "enterprise.run"):
		return "", errUsage("file %s: нужен %s", name, want)
	case kind == "cfg.compare" && req.Op != kind:
		return "", errUsage("файл %s загружен только для сравнения (cfg.compare)", name)
	}
	if s.baseOfFile(name) != req.Base {
		return "", errUsage("файл %s не базы %s: его имя должно начинаться с %s-", name, req.Base, req.Base)
	}
	path := s.cfg.Path(FilesDir + "/" + name)
	if !req.Preview && !fileflow.Exists(path) {
		return "", errNotFound("нет файла %s: сначала загрузите его (PUT /v1/files/%s)", name, name)
	}
	return path, nil
}

// putFile takes a .cf for push, cfg.load and cfg.compare, or a processor for
// enterprise.run: into a part file, renamed when
// whole and its SHA-256 matches X-Content-SHA256, if given. A client that
// sends Expect: 100-continue sends the body only once the name and the
// rights are checked.
func (s *Server) putFile(w http.ResponseWriter, r *http.Request, u *User) error {
	name := r.PathValue("name")
	if err := checkFileName(name); err != nil {
		return err
	}
	op := uploadOp(name)
	if op == "" {
		return errUsage("загрузить можно .cf (push, cfg.load, cfg.compare) и .epf, .erf (enterprise.run), а дано %s", name)
	}
	base := s.baseOfFile(name)
	if base == "" {
		return errUsage("файл %s не назван по базе: имя начинается с <база>-", name)
	}
	b, err := s.base(u, base)
	if err != nil {
		return err
	}
	// The rights of the operation the file is for, checked before the body:
	// a key that may not write to the base does not send it hundreds of
	// megabytes first.
	if err := s.mayRun(u, opKinds[op], OpRequest{Op: op, Base: base}, b); err != nil {
		return err
	}
	c := noteCall(r)
	c.base = base
	dir := s.cfg.Path(FilesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	dst := filepath.Join(dir, name)
	if fileflow.Exists(dst) {
		return config.Refused("файл %s уже есть: другое имя или DELETE /v1/files/%s", name, name)
	}
	tmp := filepath.Join(dir, "."+name+".part")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return config.Refused("файл %s уже загружается", name)
	}
	if err != nil {
		return err
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{}) // hundreds of megabytes over a VPN
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), http.MaxBytesReader(w, r.Body, maxUpload))
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return errUsage("файл %s не принят: %v", name, err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if want := r.Header.Get("X-Content-SHA256"); want != "" && !strings.EqualFold(want, sum) {
		_ = os.Remove(tmp)
		return errUsage("файл %s пришел не целым: SHA-256 %s, а ждали %s", name, sum, want)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	c.detail = fmt.Sprintf("%s %d байт", name, n)
	st, err := os.Stat(dst)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, Upload{
		Name: name, Base: base, Size: n, Modified: st.ModTime().Truncate(time.Second),
		SHA256: sum,
	})
	return nil
}

// uploadOp is the operation a file of that name is uploaded for: a .cf is
// push's (and cfg.load's, which takes less), or cfg.compare's when named so;
// a processor or report enterprise.run's; "" for none.
func uploadOp(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".cf":
		if strings.HasSuffix(name, compareSuffix) {
			return "cfg.compare"
		}
		return "push"
	case ".epf", ".erf":
		return "enterprise.run"
	}
	return ""
}

// Upload is a file the agent took.
type Upload struct {
	FileInfo
	SHA256 string `json:"sha256"`
}

// loadArgs are cfg.load's: the .cf.
type loadArgs struct{ name, path string }

func parseLoad(s *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("file"); err != nil {
		return nil, err
	}
	var l loadArgs
	var err error
	if l.name, err = a.str("file"); err != nil {
		return nil, err
	}
	l.path, err = s.upload(req, l.name)
	return l, err
}

// cfgLoad loads a .cf into the main configuration of the base. The database
// goes on by its old one until someone presses F7 in the Designer.
func cfgLoad(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	defer s.leave(op)
	a := op.args.(loadArgs)
	conn, err := s.designerConn(ctx, op)
	if err != nil {
		return err
	}
	say(op, "загрузка %s в %s", a.name, op.Base)
	if _, err := r.Designer(ctx, conn, "cfg-load", "/LoadCfg", a.path); err != nil {
		return fmt.Errorf("конфигурация не загружена: %w", err)
	}
	if !op.Preview {
		say(op, "загружено в основную конфигурацию; база данных работает по прежней, примет новую F7 в Конфигураторе")
	}
	return nil
}

// pushArgs are push's: the .cf, in full or the objects of it, whether it may
// go over changes in the base nobody has accepted, and whether the roles
// among the objects may come without the rights on what the base has not.
type pushArgs struct {
	name, path, mode string
	objects          []string
	overwrite        bool
	dropRights       bool
}

func parsePush(s *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("file", "mode", "objects", "overwrite", "drop_rights"); err != nil {
		return nil, err
	}
	var p pushArgs
	var err error
	if p.name, err = a.str("file"); err != nil {
		return nil, err
	}
	if p.path, err = s.upload(req, p.name); err != nil {
		return nil, err
	}
	if p.mode, err = a.str("mode"); err != nil {
		return nil, err
	}
	if p.objects, err = a.strs("objects"); err != nil {
		return nil, err
	}
	p.objects = platform.ObjectNames(p.objects)
	switch p.mode {
	case "", "load":
		p.mode = "load"
		if len(p.objects) > 0 {
			return nil, errUsage("objects указывают только с mode: merge")
		}
	case "merge":
		if len(p.objects) == 0 {
			return nil, errUsage("mode: merge без objects: перечислите объекты, Catalog.Товары и подобные")
		}
		for _, o := range p.objects {
			if kind, name, ok := strings.Cut(o, "."); !ok || kind == "" || name == "" || strings.ContainsAny(o, ` /\`) {
				return nil, errUsage("объект %q: нужно полное имя, Catalog.Товары", o)
			}
		}
	default:
		return nil, errUsage("mode: load или merge, а дано %q", p.mode)
	}
	if p.overwrite, err = a.boolean("overwrite"); err != nil {
		return nil, err
	}
	if p.dropRights, err = a.boolean("drop_rights"); err != nil {
		return nil, err
	}
	if p.dropRights && p.mode != "merge" {
		return nil, errUsage("drop_rights указывают только с mode: merge")
	}
	return p, nil
}

// PushResult is what a push leaves: the main configuration before and
// after, the second for the check against git, and what F7 will change.
type PushResult struct {
	Backup  string               `json:"backup,omitempty"`
	CF      string               `json:"cf,omitempty"`
	Pending *platform.Comparison `json:"pending,omitempty"`

	// Unaccepted are the changes in the main configuration nobody has
	// accepted: the push did not go over them, or did, told to.
	Unaccepted *platform.Comparison `json:"unaccepted,omitempty"`

	// LostRights are the rights the roles merged came without, told to: those
	// on what the base does not have.
	LostRights []project.LostRight `json:"lost_rights,omitempty"`
}

// push delivers a .cf into the main configuration of the base while people
// work: the database goes on by its own configuration until someone accepts
// the new one, F7 in the Designer. Changes in the main configuration nobody
// has accepted are someone's work, and push does not go over them unless
// told to. What the main configuration was before and is after stays in
// the agent's files.
func push(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	defer s.leave(op)
	a := op.args.(pushArgs)
	conn, err := s.designerConn(ctx, op)
	if err != nil {
		return err
	}
	res := &PushResult{}
	defer s.ops.set(op, func(o *Op) { o.Result = res })
	at := stamp()
	before := fmt.Sprintf("%s-%s-before-push.cf", op.Base, at)
	say(op, "есть ли в %s непринятые правки: конфигурация базы данных против основной", op.Base)
	was, err := r.Compare(ctx, conn, "push-check", platform.DBCfg, platform.MainCfg, false)
	switch {
	case err != nil:
		return fmt.Errorf("конфигурации базы не сравнены, база не тронута: %w", err)
	case op.Preview, was.Same:
	case project.OnlyMoved(was):
		say(op, "порядок объектов в основной конфигурации не как в базе данных: состав тот же, это не правка")
	case !a.overwrite:
		res.Unaccepted = was
		return config.Refused("в основной конфигурации %s непринятые правки, база не тронута:\n%s\n"+
			"примите их (Конфигуратор, F7), верните (one cfg rollback -b %s%s) или доставьте поверх: --overwrite",
			op.Base, brief(was), op.Base, allowProd(s.cfg.Bases[op.Base]))
	default:
		res.Unaccepted = was
		what := "они будут заменены"
		if a.mode == "merge" {
			what = "в названных объектах они будут заменены, остальные останутся и примутся вместе с доставленным"
		}
		say(op, "непринятые правки (--overwrite): %s; прежняя конфигурация сохранена в %s", what, before)
		writeReport(op, was)
	}
	var done *project.Rehearsal
	if a.mode == "merge" {
		work := s.cfg.Path("work/" + op.ID)
		defer os.RemoveAll(work) //nolint:errcheck // a scratch folder
		if done, err = s.rehearse(ctx, op, r, conn, a, work, before); err != nil {
			return fmt.Errorf("%w\nбаза не тронута", err)
		}
		res.LostRights = done.Lost
	} else {
		say(op, "основная конфигурация до доставки: %s", before)
		if err := s.dump(ctx, op, r, conn, "push-before", "/DumpCfg", before); err != nil {
			return fmt.Errorf("прежняя конфигурация не выгружена, база не тронута: %w", err)
		}
	}
	back := s.wayBack(op, res.Unaccepted != nil, before)
	if !op.Preview {
		res.Backup = before
	}
	if a.mode == "merge" {
		err = mergeObjects(ctx, op, r, conn, a, done)
	} else {
		say(op, "загрузка %s целиком", a.name)
		if _, err = r.Designer(ctx, conn, "push-load", "/LoadCfg", a.path); err != nil {
			err = fmt.Errorf("конфигурация не загружена: %w", err)
		}
	}
	if err != nil {
		return fmt.Errorf("%w\nбаза данных работает по прежней конфигурации; изменилась ли основная, покажет "+
			"one diff --pending %s, вернуть ее: %s", err, op.Base, back)
	}
	// From here on the new configuration is in the base, whatever fails.
	loaded := func(err error) error {
		return fmt.Errorf("%w\nновая конфигурация уже в основной конфигурации %s, база данных работает по прежней. "+
			"Принять: Конфигуратор, F7; вернуть: %s", err, op.Base, back)
	}
	say(op, "что изменит F7: конфигурация базы данных против основной")
	now, err := r.Compare(ctx, conn, "push-pending", platform.DBCfg, platform.MainCfg, false)
	if err != nil {
		return loaded(fmt.Errorf("отчет о том, что изменит F7, не сделан: %w", err))
	}
	if !op.Preview {
		res.Pending = now
		writeReport(op, now)
	}
	after := fmt.Sprintf("%s-%s-after-push.cf", op.Base, at)
	say(op, "основная конфигурация после доставки, для сверки с git: %s", after)
	if err := s.dump(ctx, op, r, conn, "push-after", "/DumpCfg", after); err != nil {
		return loaded(fmt.Errorf("конфигурация после доставки не выгружена: %w", err))
	}
	if op.Preview {
		say(op, "база не меняется")
		return nil
	}
	res.CF = after
	say(op, "доставлено в основную конфигурацию; база данных работает по прежней")
	return nil
}

// wayBack is how to have the main configuration back as it was before a
// push: /RollbackCfg makes it the database's, which it was unless there
// were changes nobody had accepted, over.
func (s *Server) wayBack(op *Op, over bool, before string) string {
	back := "one cfg rollback -b " + op.Base + allowProd(s.cfg.Bases[op.Base])
	if over {
		back += " (к конфигурации базы данных; непринятые правки сохранены в " + before + ")"
	}
	return back
}

// mergeObjects replaces the objects named with their versions from the .cf,
// new ones added, and changes no other, by the settings of the rehearsal. An
// object goes whole, ours over the base's.
func mergeObjects(ctx context.Context, op *Op, r *platform.Runner, conn platform.Conn, a pushArgs,
	done *project.Rehearsal,
) error {
	if done.Same {
		say(op, "объединять нечего: в %s эти объекты уже как в %s", op.Base, a.name)
		return nil
	}
	say(op, "объединение: из %s берутся %s, остальные объекты остаются как в базе", a.name, strings.Join(a.objects, ", "))
	if _, err := r.Designer(ctx, conn, "push-merge", "/MergeCfg", a.path, "-Settings", done.Settings); err != nil {
		return fmt.Errorf("объекты не объединены: %w", err)
	}
	return nil
}

// allowProd is the flag one needs for b.
func allowProd(b *Base) string {
	if b.Role == config.RoleProd {
		return " --allow-prod"
	}
	return ""
}

// rehearse does the merge of a push in a scratch base first, in work, with
// the main configuration of the base as it is now. What a merge leaves out
// or changes besides the objects named it does not tell; the rehearsal shows
// it while the base is not touched. The configuration dumped for it becomes
// the agent's file before, once the merge has come out right.
func (s *Server) rehearse(ctx context.Context, op *Op, r *platform.Runner, conn platform.Conn, a pushArgs,
	work, before string,
) (*project.Rehearsal, error) {
	if !op.Preview {
		if err := os.MkdirAll(work, 0o700); err != nil {
			return nil, err
		}
	}
	was := filepath.Join(work, "was.cf")
	if _, err := r.Designer(ctx, conn, "push-before", "/DumpCfg", was); err != nil {
		return nil, fmt.Errorf("прежняя конфигурация не выгружена: %w", err)
	}
	say(op, "репетиция в служебной базе: то же объединение с прежней конфигурацией %s", op.Base)
	m := &project.ObjectMerge{
		Runner: r, Dir: work, Source: a.name, Base: op.Base, Objects: a.objects, DropRights: a.dropRights,
		Say:    func(format string, args ...any) { say(op, format, args...) },
		Advice: pushAdvice,
	}
	done, err := m.Rehearse(ctx, a.path, was)
	if err != nil {
		return nil, err
	}
	if len(done.Lost) > 0 {
		say(op, "роли придут без прав на то, чего в %s нет (--drop-rights):", op.Base)
		for _, l := range done.Lost {
			_, _ = fmt.Fprintf(op.log, "    %s\n", l)
		}
	}
	say(op, "основная конфигурация до доставки: %s", before)
	if op.Preview {
		return done, nil
	}
	return done, s.keep(op, was, before)
}

// pushAdvice is what a push says to do about a refusal of its rehearsal.
var pushAdvice = project.Advice{
	Refs: "назовите и их: --merge %s",
	Rights: "назовите и эти объекты: --merge %s\n" +
		"или доставьте роли без этих прав: --drop-rights; когда объекты появятся, доставьте роли снова",
	Parts: "обычно это значит, что доставляемое опирается на реквизиты объектов, которых в базе нет: " +
		"назовите и эти объекты в --merge или доставьте .cf целиком",
}
