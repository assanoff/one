// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/fileflow"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
	"github.com/assanoff/one/platform"
)

// maxUpload is the largest .cf the agent takes.
const maxUpload = 4 << 30

func stamp() string { return time.Now().Format("20060102-150405") }

// say writes a step of an operation to its log.
func say(op *Op, format string, args ...any) {
	_, _ = fmt.Fprintf(op.log, "==> "+format+"\n", args...)
}

// designerConn is how the Designer reaches b: as its admin, else its data
// user.
func (s *Server) designerConn(b *Base) (platform.Conn, error) {
	a, err := s.account(b)
	return platform.Conn{File: b.File, Server: b.Server, Ref: b.Ref, User: a.User, Password: a.Password}, err
}

// result makes a file of the agent's files: make writes a part file, which
// gets its name only when whole, so a file broken halfway never looks done.
func (s *Server) result(op *Op, name string, make func(tmp string) error) error {
	dir := s.cfg.Path(FilesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+name+".part")
	if err := make(tmp); err != nil {
		removePart(tmp)
		return err
	}
	if op.Preview {
		return nil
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

// takeBase gives an operation the base whole: the agent's own connection
// closed and calls refused until release. A file base must not be open by
// anyone else: the Designer cannot have it exclusively then.
func (s *Server) takeBase(ctx context.Context, op *Op, b *Base) (func(), error) {
	release, err := s.pool.hold(ctx, b.Name, fmt.Sprintf("идёт операция %s %s", op.Op, op.ID))
	if err != nil {
		return nil, err
	}
	if b.File != "" {
		open, err := ib.InUse(b.File)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = config.NotFound("нет файловой базы %s (%s)", b.Name, b.File)
		case err == nil && open:
			err = config.Refused("база %s открыта — Конфигуратором, клиентом или COM-соединением: "+
				"закройте её и повторите", b.Name)
		}
		if err != nil {
			release()
			return nil, err
		}
	}
	return release, nil
}

// baseDump saves the base, configuration and data, into a .dt of the
// agent's files.
func baseDump(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	b := s.cfg.Bases[op.Base]
	conn, err := s.designerConn(b)
	if err != nil {
		return err
	}
	release, err := s.takeBase(ctx, op, b)
	if err != nil {
		return err
	}
	defer release()
	return s.result(op, fmt.Sprintf("%s-%s.dt", op.Base, stamp()), func(tmp string) error {
		_, err := r.Designer(ctx, conn, "base-dump", "/DumpIB", tmp)
		return err
	})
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

// upload is the path of the .cf an operation loads: one of the agent's
// files, of the operation's base. It must be there unless the operation
// only shows its plan.
func (s *Server) upload(req OpRequest, name string) (string, error) {
	want := ".cf"
	if req.Op == "enterprise.run" {
		want = ".epf или .erf"
	}
	if name == "" {
		return "", errUsage("нужен file: %s в файлах агента (PUT /v1/files/%s-…)", want, req.Base)
	}
	if err := checkFileName(name); err != nil {
		return "", err
	}
	if op := uploadOp(name); op == "" || (op == "enterprise.run") != (req.Op == "enterprise.run") {
		return "", errUsage("file %s: нужен %s", name, want)
	}
	if s.baseOfFile(name) != req.Base {
		return "", errUsage("файл %s не базы %s: его имя должно начинаться с «%s-»", name, req.Base, req.Base)
	}
	path := s.cfg.Path(FilesDir + "/" + name)
	if !req.Preview && !fileflow.Exists(path) {
		return "", errNotFound("нет файла %s: сначала загрузите его (PUT /v1/files/%s)", name, name)
	}
	return path, nil
}

// putFile takes a .cf for cfg.load and push: into a part file, renamed when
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
		return errUsage("загрузить можно .cf (cfg.load, push) и .epf, .erf (enterprise.run), а дано %s", name)
	}
	base := s.baseOfFile(name)
	if base == "" {
		return errUsage("файл %s не назван по базе: имя начинается с «<база>-»", name)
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
		return errUsage("файл %s пришёл не целым: SHA-256 %s, а ждали %s", name, sum, want)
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
		FileInfo: FileInfo{Name: name, Base: base, Size: n, Modified: st.ModTime().Truncate(time.Second)},
		SHA256:   sum,
	})
	return nil
}

// uploadOp is the operation a file of that name is uploaded for: a .cf is
// push's (and cfg.load's, which takes less), a processor or report
// enterprise.run's; "" — none.
func uploadOp(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".cf":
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

// loadArgs are cfg.load's: the .cf and whether to update the database.
type loadArgs struct {
	name, path string
	updateDB   bool
}

func parseLoad(s *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("file", "update_db"); err != nil {
		return nil, err
	}
	var l loadArgs
	var err error
	if l.name, err = a.str("file"); err != nil {
		return nil, err
	}
	if l.path, err = s.upload(req, l.name); err != nil {
		return nil, err
	}
	if l.updateDB, err = a.boolean("update_db"); err != nil {
		return nil, err
	}
	return l, nil
}

// cfgLoad loads a .cf into the base's configuration, and with update_db
// updates its database.
func cfgLoad(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	a := op.args.(loadArgs)
	b := s.cfg.Bases[op.Base]
	conn, err := s.designerConn(b)
	if err != nil {
		return err
	}
	release, err := s.takeBase(ctx, op, b)
	if err != nil {
		return err
	}
	defer release()
	say(op, "загрузка %s в %s", a.name, b.Name)
	if _, err := r.Designer(ctx, conn, "cfg-load", "/LoadCfg", a.path); err != nil {
		return fmt.Errorf("конфигурация не загружена: %w", err)
	}
	if !a.updateDB {
		say(op, "база данных не обновлялась: для этого update_db")
		return nil
	}
	say(op, "обновление конфигурации базы данных")
	if _, err := r.Designer(ctx, conn, "update-db", "/UpdateDBCfg"); err != nil {
		return fmt.Errorf("конфигурация базы данных не обновлена: %w", err)
	}
	return nil
}

// pushArgs are push's: the .cf, in full or the objects of it, the backup,
// how long the users have to leave and what they are told.
type pushArgs struct {
	name, path, mode string
	objects          []string
	backup           bool
	wait             time.Duration
	message          string
}

// defaultMessage is what users see of a push when nobody said otherwise.
const defaultMessage = "Обновление конфигурации: вход временно закрыт"

func parsePush(s *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("file", "mode", "objects", "backup", "wait", "message"); err != nil {
		return nil, err
	}
	p := pushArgs{backup: true}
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
	switch p.mode {
	case "", "load":
		p.mode = "load"
		if len(p.objects) > 0 {
			return nil, errUsage("objects — только с mode: merge")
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
	if _, ok := a["backup"]; ok {
		if p.backup, err = a.boolean("backup"); err != nil {
			return nil, err
		}
	}
	if p.wait, err = a.duration("wait", 5*time.Minute); err != nil {
		return nil, err
	}
	if p.message, err = a.str("message"); err != nil {
		return nil, err
	}
	if p.message == "" {
		p.message = defaultMessage
	}
	return p, nil
}

// PushResult is what a push leaves: the backup and the configuration
// after, for the check against git, and the sessions it ended.
type PushResult struct {
	Backup     string              `json:"backup,omitempty"`
	CF         string              `json:"cf,omitempty"`
	Terminated *cluster.Terminated `json:"terminated,omitempty"`
}

// push delivers a .cf to the base. On a server base: sessions denied with
// the message, the users given wait to leave, the rest ended; then the
// backup (.dt), the load in full or of the objects, the update of the
// database, and the configuration after into a .cf; the lock goes back to
// what it was, whatever happened. A file base must just not be open.
func push(ctx context.Context, s *Server, op *Op, r *platform.Runner) error {
	a := op.args.(pushArgs)
	b := s.cfg.Bases[op.Base]
	conn, err := s.designerConn(b)
	if err != nil {
		return err
	}
	release, err := s.takeBase(ctx, op, b)
	if err != nil {
		return err
	}
	defer release()
	res := &PushResult{}
	defer s.ops.set(op, func(o *Op) { o.Result = res })
	at := stamp()
	if b.Ref != "" {
		restore, err := s.clearBase(ctx, op, b, a, res, &conn)
		if restore != nil {
			defer restore()
		}
		if err != nil {
			return err
		}
	}
	if a.backup {
		name := fmt.Sprintf("%s-%s-before-push.dt", op.Base, at)
		say(op, "бэкап базы: %s", name)
		err := s.result(op, name, func(tmp string) error {
			_, err := r.Designer(ctx, conn, "push-backup", "/DumpIB", tmp)
			return err
		})
		if err != nil {
			return fmt.Errorf("бэкап не сделан, база не тронута: %w", err)
		}
		res.Backup = name
	} else {
		say(op, "без бэкапа")
	}
	if a.mode == "merge" {
		err = s.mergeObjects(ctx, op, r, conn, a)
	} else {
		say(op, "загрузка %s целиком", a.name)
		if _, err = r.Designer(ctx, conn, "push-load", "/LoadCfg", a.path); err != nil {
			err = fmt.Errorf("конфигурация не загружена: %w", err)
		}
	}
	if err != nil {
		return err
	}
	say(op, "обновление конфигурации базы данных")
	if _, err := r.Designer(ctx, conn, "push-update", "/UpdateDBCfg"); err != nil {
		return fmt.Errorf("конфигурация базы данных не обновлена (бэкап — %s): %w", res.Backup, err)
	}
	name := fmt.Sprintf("%s-%s-after-push.cf", op.Base, at)
	say(op, "конфигурация после доставки, для сверки с git: %s", name)
	if err := s.result(op, name, func(tmp string) error {
		_, err := r.Designer(ctx, conn, "push-dump", "/DumpCfg", tmp)
		return err
	}); err != nil {
		return err
	}
	if op.Preview {
		say(op, "это план: база не менялась")
		return nil
	}
	res.CF = name
	say(op, "доставлено")
	return nil
}

// clearBase empties a server base for a push: sessions denied with a
// permission code the Designer then uses, the users given a.wait to leave,
// the rest ended in rounds. restore, when not nil, puts the lock back as it
// was; it runs even if the push is cancelled.
func (s *Server) clearBase(ctx context.Context, op *Op, b *Base, a pushArgs, res *PushResult,
	conn *platform.Conn,
) (restore func(), err error) {
	c, ib, err := s.infobase(ctx, b)
	if err != nil {
		return nil, err
	}
	auth := cluster.Auth{User: conn.User, Password: conn.Password}
	was, err := c.Info(ctx, ib, auth)
	if err != nil {
		return nil, err
	}
	code := "push" + rand.Text()[:8]
	say(op, "запрет входа и регламентных заданий: «%s»", a.message)
	if op.Preview {
		say(op, "жду, пока пользователи выйдут: до %s; оставшихся завершаю", a.wait)
		return nil, nil
	}
	if err := c.Lock(ctx, ib, auth, cluster.Lock{Message: a.message, Code: code, Jobs: true}); err != nil {
		return nil, err
	}
	conn.UC = code
	restore = func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := c.Restore(rctx, ib, auth, was); err != nil {
			say(op, "запрет входа не снят: %v — снимите: one cluster unlock -b %s --jobs", err, b.Name)
			return
		}
		if was.SessionsDeny {
			say(op, "запрет входа — как был до доставки")
		} else {
			say(op, "вход снова разрешён")
		}
	}
	if err := s.waitLeave(ctx, op, c, ib, a.wait); err != nil {
		return restore, err
	}
	t, err := c.Terminate(ctx, ib, cluster.Pick(nil, nil), a.message)
	if err != nil {
		return restore, err
	}
	res.Terminated = t
	for _, x := range t.Ended {
		_, _ = fmt.Fprintf(op.log, "завершён: %s\n", sessionLine(x))
	}
	if len(t.Left) > 0 {
		for _, x := range t.Left {
			_, _ = fmt.Fprintf(op.log, "остался: %s\n", sessionLine(x))
		}
		return restore, config.Refused("сеансов осталось %d — доставка не начата, база не тронута", len(t.Left))
	}
	return restore, nil
}

// waitLeave gives the users up to wait to leave the base on their own.
func (s *Server) waitLeave(ctx context.Context, op *Op, c *cluster.Client, ib string, wait time.Duration) error {
	end := time.Now().Add(wait)
	for said := 0; ; {
		ss, err := c.Sessions(ctx, ib)
		if err != nil {
			return err
		}
		ss = slices.DeleteFunc(ss, func(x cluster.Session) bool {
			return cluster.Service(x.App)
		})
		left := time.Until(end)
		switch {
		case len(ss) == 0:
			say(op, "пользователей в базе нет")
			return nil
		case left <= 0:
			say(op, "сеансов: %d — время вышло, завершаю", len(ss))
			return nil
		case said != len(ss):
			say(op, "сеансов: %d, жду до %s", len(ss), end.Format("15:04:05"))
			said = len(ss)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, s.poll)):
		}
	}
}

// mergeObjects replaces the objects named with their versions from the
// .cf: it is unpacked into a scratch file base, the objects are dumped to
// files and loaded into the base partially. An object goes whole, ours
// over prod's; one the base does not have yet cannot come this way.
func (s *Server) mergeObjects(ctx context.Context, op *Op, r *platform.Runner, conn platform.Conn, a pushArgs) error {
	work := s.cfg.Path("work/" + op.ID)
	defer os.RemoveAll(work) //nolint:errcheck // a scratch folder
	src, dump := filepath.Join(work, "src"), filepath.Join(work, "files")
	say(op, "объекты из %s: %s", a.name, strings.Join(a.objects, ", "))
	if r.Preview {
		say(op, "%s — во временную базу, объекты из неё — в файлы, файлы — в базу частичной загрузкой", a.name)
		return nil
	}
	if err := ib.Create(ctx, r, src, a.path); err != nil {
		return err
	}
	list := filepath.Join(work, "objects.txt")
	if err := writeList(list, a.objects); err != nil {
		return err
	}
	if _, err := r.Designer(ctx, platform.Conn{File: src}, "merge-dump",
		"/DumpConfigToFiles", dump, "-Format", "Hierarchical", "-listFile", list); err != nil {
		return fmt.Errorf("объекты не выгружены из %s: %w", a.name, err)
	}
	var files []string
	if !r.Preview {
		err := filepath.WalkDir(dump, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if rel, _ := filepath.Rel(dump, p); rel != "Configuration.xml" && rel != "ConfigDumpInfo.xml" {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return fmt.Errorf("в %s нет объектов %s", a.name, strings.Join(a.objects, ", "))
		}
	}
	fileList := filepath.Join(work, "files.txt")
	if err := writeList(fileList, files); err != nil {
		return err
	}
	say(op, "частичная загрузка: файлов %d", len(files))
	if _, err := r.Designer(ctx, conn, "merge-load",
		"/LoadConfigFromFiles", dump, "-Format", "Hierarchical", "-listFile", fileList, "-partial"); err != nil {
		return fmt.Errorf("объекты не загружены: %w. Объект, которого в базе ещё нет, так не загрузить: "+
			"нужна загрузка целиком (mode: load)", err)
	}
	return nil
}

// writeList writes a -listFile for the Designer: UTF-8 with a BOM, CRLF.
func writeList(path string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("\ufeff")
	for _, l := range lines {
		b.WriteString(l + "\r\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}
