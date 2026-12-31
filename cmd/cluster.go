// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/ib"
)

func newSessionCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "session",
		Short: "Сеансы базы на сервере: список и завершение",
		Long: `Сеансы базы на сервере 1С. Их видит и завершает агент, поэтому база должна быть описана с agent:.
Чтобы никто не вошел снова: one base lock.`,
	}
	c.AddCommand(newSessionLsCmd(a), newSessionKillCmd(a))
	return c
}

// agentBase is the base named, reached through its agent: the cluster
// and the actions on a server base are the agent's. Without a name: the
// project's prod base.
func (a *app) agentBase(name, what string) (*config.Base, *agent.Client, error) {
	b, err := a.resolve(name, config.KindProd)
	if err != nil {
		return nil, nil, err
	}
	if b.Agent == nil && a.cfg.Bases[strings.ToLower(b.Name)] == nil && b.File != "" && !ib.IsBase(b.File) {
		return nil, nil, a.cfg.NoBase(b)
	}
	if b.Agent == nil {
		return nil, nil, config.Refused("база %s описана без агента, а %s работает только через него: "+
			"добавьте ей agent: <имя> в %s, самого агента подключает one agent connect", b.Name, what, a.cfg.File)
	}
	cl, err := agentClient(b.Agent)
	if err != nil {
		return nil, nil, err
	}
	return b, cl, nil
}

// clusterBase is agentBase for a command that throws people out or keeps
// them out: the base is always named, and prod takes --allow-prod.
func (a *app) clusterBase(c *cobra.Command, name, what string, allowProd bool) (*config.Base, *agent.Client, error) {
	if name == "" {
		return nil, nil, noBaseNamed(c)
	}
	b, cl, err := a.agentBase(name, what)
	if err != nil {
		return nil, nil, err
	}
	return b, cl, a.prodAllowed(b, what, allowProd)
}

// prodAllowed refuses to change a prod base without --allow-prod. A plan
// changes nothing and takes no flag; the agent asks for the rights all the
// same.
func (a *app) prodAllowed(b *config.Base, what string, allowProd bool) error {
	if b.Role != config.RoleProd || allowProd || a.preview {
		return nil
	}
	return config.Refused("база %s рабочая (role: prod): %s только с --allow-prod: %s",
		b.Name, what, a.callWith("--allow-prod"))
}

func allowProdFlag(c *cobra.Command, p *bool) {
	c.Flags().BoolVar(p, "allow-prod", false, "разрешить на рабочей базе")
}

// startOp starts an operation on the agent, which goes on with it whatever
// becomes of the command. While another one is under way on the base it waits,
// for --timeout at most, and tries again; a plan does not wait. again are the
// checks of the base made before the wait, to be made once more: the base may be
// another after it.
func (a *app) startOp(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest,
	again ...func() error,
) (*agent.Op, error) {
	// The agent has no --debug: its log of a plan has the command lines with Verbose.
	req.Base, req.Preview, req.Verbose = b.Name, a.preview, a.verbose || a.preview && a.debug
	ctx, cancel := context.WithTimeout(c.Context(), a.cfg.Timeout)
	defer cancel()
	for {
		op, err := cl.Start(c.Context(), req)
		if busy, ok := errors.AsType[*agent.BusyError](err); ok && !a.preview {
			if err := a.waitTurn(ctx, c, b, cl, busy); err != nil {
				return nil, err
			}
			for _, check := range again {
				if err := check(); err != nil {
					return nil, err
				}
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if !a.preview { // a plan is not one to look for in one job ls
			say(a, c, "агент %s: %s %s, операция %s", b.Agent.Name, req.Op, b.Name, op.ID)
		}
		return op, nil
	}
}

// waitTurn waits for the end of the operation in the way, and does not touch
// it.
func (a *app) waitTurn(ctx context.Context, c *cobra.Command, b *config.Base, cl *agent.Client, busy *agent.BusyError) error {
	op, err := cl.Op(ctx, busy.ID)
	if err == nil {
		j := &job{Agent: b.Agent.Name, Op: *op}
		say(a, c, "на базе %s идет %s, операция %s (%s, уже %s): жду ее конца; не ждать: Ctrl+C",
			b.Name, j.what(), j.ID, j.User, j.took())
		err = (&link{a: a, c: c}).follow(ctx, cl, j, io.Discard)
	}
	switch {
	case c.Context().Err() != nil:
		return c.Context().Err()
	case ctx.Err() != nil:
		return fmt.Errorf("%w; ждали %s (--timeout)", busy, a.cfg.Timeout)
	case errors.Is(err, config.ErrNotFound): // the agent was started again: the base is free
		return nil
	case errors.Is(err, config.ErrRefused): // the key does not read
		return busy
	case errors.Is(err, errUnknown): // of the other one; this one has not begun
		return fmt.Errorf("операция на базе %s не начата: %s", b.Name, err.Error())
	}
	return err
}

// lostError is an operation the command lost sight of: the connection broke
// off, or the agent does not let it read on. The operation does not end by it.
type lostError struct {
	id  string
	err error
}

func (e *lostError) Error() string {
	return fmt.Sprintf("%v\nоперация %s этим не прервана; ее итог: one job wait %s", e.err, e.id, e.id)
}

func (e *lostError) Unwrap() error { return e.err }

// agentOp runs an operation on the agent: its log goes to stderr as it
// grows, Ctrl-C cancels it there. One that does not end done is an error;
// the operation comes with it, as it was last seen. When the command loses
// sight of it, the error is a lostError. again is of startOp.
func (a *app) agentOp(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest,
	again ...func() error,
) (*agent.Op, error) {
	op, err := a.startOp(c, b, cl, req, again...)
	if err != nil {
		return nil, err
	}
	ctx := c.Context()
	done, err := cl.Follow(ctx, op.ID, a.progress(c))
	if ctx.Err() != nil {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = cl.Cancel(cctx, op.ID)
		return op, ctx.Err()
	}
	if err != nil {
		return op, &lostError{op.ID, err}
	}
	return done, failure(b.Agent.Name, req.Op, b.Name, done)
}

// failure is how the operation what on the base ended, as an error; nil when
// it is done.
func failure(agentName, what, base string, done *agent.Op) error {
	return done.Failure(fmt.Sprintf("агент %s: %s %s", agentName, what, base))
}

// agentFetch runs req on the base's agent and downloads the file it made as
// file; with -n there is only the operation's plan.
func (a *app) agentFetch(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest, file string) error {
	done, err := a.agentOp(c, b, cl, req)
	if err != nil || a.preview {
		return err
	}
	err = a.download(c, b, cl, done, file)
	if err != nil && c.Context().Err() == nil && len(done.Files) > 0 {
		return fmt.Errorf("%w\nфайл остался на агенте, забрать его: one job get %s", err, done.ID)
	}
	return err
}

// download saves the file the operation made as file.
func (a *app) download(c *cobra.Command, b *config.Base, cl *agent.Client, done *agent.Op, file string) error {
	if len(done.Files) == 0 {
		return fmt.Errorf("агент %s: выгрузка %s без файла", b.Agent.Name, b.Name)
	}
	say(a, c, "Скачивание с агента %s", b.Agent.Name)
	return cl.Download(c.Context(), done.Files[0], file)
}

// agentCF has the agent of b dump its configuration, main or db, and
// downloads the .cf as file, whole or not at all; the name is the agent's.
// There the dump is deleted whatever came of it, Ctrl-C too: every
// comparison would leave a .cf on the server. With -n there is only the
// operation's plan.
func (a *app) agentCF(c *cobra.Command, b *config.Base, cl *agent.Client, which, file string) (string, error) {
	done, err := a.agentOp(c, b, cl, agent.OpRequest{Op: "cfg.dump", Args: map[string]any{"which": which}})
	if a.preview {
		return "", err
	}
	defer a.dropDump(c, cl, done)
	if lost, ok := errors.AsType[*lostError](err); ok {
		err = fmt.Errorf("операция %s: %w", lost.id, lost.err) // dropDump ends it
	}
	if err != nil {
		return "", err
	}
	if err := a.download(c, b, cl, done, file); err != nil {
		return "", err
	}
	return done.Files[0], nil
}

// dropDump deletes what the operation dumped into the agent's files, and
// says what stayed there. One cancelled or lost sight of is waited for
// first: its file may be done all the same.
func (a *app) dropDump(c *cobra.Command, cl *agent.Client, op *agent.Op) {
	if op == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 30*time.Second)
	defer cancel()
	if op.Finished == nil {
		_ = cl.Cancel(ctx, op.ID)
		done, err := cl.Follow(ctx, op.ID, io.Discard)
		if err != nil {
			say(a, c, "выгрузка могла остаться на агенте, операция %s: %v", op.ID, err)
			return
		}
		op = done
	}
	for _, f := range op.Files {
		if err := deleteDump(ctx, cl, f); err != nil {
			say(a, c, "выгрузка осталась на агенте: %v", err)
		}
	}
}

// deleteDump deletes a file on the agent, again for a while: the agent may
// still be sending the one whose download broke off, and Windows deletes no
// open file.
func deleteDump(ctx context.Context, cl *agent.Client, name string) error {
	for try := 1; ; try++ {
		err := cl.Delete(ctx, name)
		switch {
		case err == nil, errors.Is(err, config.ErrNotFound): // gone
			return nil
		case try == 10, errors.Is(err, config.ErrRefused):
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// upload sends the local file to the agent's files as remote; with -n it
// does nothing. The func it returns takes how the operation on the file ended:
// it deletes the upload there again and says left when that fails. An
// operation lost sight of may need the file yet: it stays.
func (a *app) upload(c *cobra.Command, cl *agent.Client, local, remote, left string) (func(error), error) {
	if a.preview {
		return func(error) {}, nil
	}
	ctx := c.Context()
	if _, err := cl.Upload(ctx, local, remote); err != nil {
		return nil, err
	}
	return func(err error) {
		if _, lost := errors.AsType[*lostError](err); lost {
			say(a, c, "%s: %s, без файла операция не закончится", left, remote)
			return
		}
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := cl.Delete(dctx, remote); err != nil {
			say(a, c, "%s: %v", left, err)
		}
	}, nil
}

func newSessionLsCmd(a *app) *cobra.Command {
	var base, app string
	var blocking bool
	c := &cobra.Command{
		Use:        "ls [база]",
		Aliases:    []string{"list"},
		SuggestFor: []string{"ps", "who", "sessions"},
		Short:      "Список сеансов базы",
		Long: `Для каждого сеанса печатает номер, пользователя, приложение, компьютер, начало и чью блокировку он
ждет. Без базы это рабочая база проекта. Если вход запрещен, скажет об этом в stderr.`,
		Example: `  one session ls
  one session ls shop-prod --app 1CV8C,WebClient
  one session ls shop-prod --blocking    кто кого ждет`,
		RunE: func(c *cobra.Command, _ []string) error {
			b, cl, err := a.agentBase(base, "список сеансов")
			if err != nil {
				return err
			}
			ss, err := cl.Sessions(c.Context(), b.Name, app, blocking)
			if err != nil {
				return err
			}
			if a.json {
				return printJSON(c, ss)
			}
			if l, err := cl.LockState(c.Context(), b.Name); err == nil && (l.SessionsDeny || l.JobsDeny) {
				say(a, c, "%s", lockLine(b.Name, l))
			}
			if len(ss) == 0 {
				say(a, c, "в %s сеансов нет", b.Name)
				return nil
			}
			printSessions(c.OutOrStdout(), ss)
			return nil
		},
	}
	a.baseWord(c, &base, viaAgent)
	c.Flags().StringVar(&app, "app", "", "список: только эти приложения, 1CV8C, WebClient, Designer, BackgroundJob, ...")
	c.Flags().BoolVar(&blocking, "blocking", false, "только сеансы, которые ждут блокировку или держат ее")
	return c
}

func printSessions(out io.Writer, ss []cluster.Session) {
	w := columns(out)
	_, _ = fmt.Fprintln(w, "№\tПОЛЬЗОВАТЕЛЬ\tПРИЛОЖЕНИЕ\tКОМПЬЮТЕР\tНАЧАЛО\tАКТИВЕН\tЖДЕТ")
	for _, s := range ss {
		last, wait := "-", "-"
		if !s.LastActive.IsZero() {
			last = s.LastActive.Format("02.01 15:04:05")
		}
		switch {
		case s.BlockedByLS != 0:
			wait = fmt.Sprintf("сеанс %d", s.BlockedByLS)
		case s.BlockedByDBMS != 0:
			wait = fmt.Sprintf("соединение %d", s.BlockedByDBMS)
		}
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Number, cmp.Or(s.User, "-"), s.App,
			cmp.Or(s.Host, "-"), s.Started.Format("02.01 15:04:05"), last, wait)
	}
	_ = w.Flush()
}

// lockLine is the lock of a base in words.
func lockLine(base string, l *cluster.Infobase) string {
	var b strings.Builder
	if l.SessionsDeny {
		b.WriteString("вход в " + base + " запрещен")
		if l.Message != "" {
			b.WriteString(`: "` + l.Message + `"`)
		}
		if !l.From.IsZero() {
			b.WriteString(", с " + l.From.Format("02.01 15:04"))
		}
		if !l.To.IsZero() {
			b.WriteString(" по " + l.To.Format("02.01 15:04"))
		}
		if l.CodeSet {
			b.WriteString(", с кодом разрешения")
		}
	} else {
		b.WriteString("вход в " + base + " разрешен")
	}
	if l.JobsDeny {
		b.WriteString("; регламентные задания запрещены")
	} else {
		b.WriteString("; регламентные задания разрешены")
	}
	return b.String()
}

// sessionID is a session as the kill takes it, its number or its UUID: any
// other word there is the base.
var sessionID = regexp.MustCompile(`^(\d+|[[:xdigit:]]{8}(-[[:xdigit:]]{4}){3}-[[:xdigit:]]{12})$`)

func newSessionKillCmd(a *app) *cobra.Command {
	var base, app, message string
	var yes, allowProd bool
	c := &cobra.Command{
		Use:   "kill <база> [номер|id]...",
		Short: "Завершение сеансов базы",
		Long: `Завершает сеансы базы: по номерам из one session ls, по приложению или все, кроме служебных. Все
сразу только после подтверждения или с --yes. Рабочей базе нужен --allow-prod.

Агент пробует до трех раз; если сеансы остались, печатает их, код 1. Слово из одних цифр это номер,
а базу с таким именем называет -b.`,
		Example: `  one session kill shop-test 12 15
  one session kill shop-prod --allow-prod --app BackgroundJob
  one session kill shop-prod --allow-prod --message "Обновление до 23:00" --yes`,
		RunE: func(c *cobra.Command, words []string) error {
			ids, _ := sessionsAndBase(words)
			if len(ids) > 0 && app != "" {
				return usageError{fmt.Errorf("номера сеансов и --app вместе: либо одно, либо другое")}
			}
			b, cl, err := a.clusterBase(c, base, "завершение сеансов", allowProd)
			if err != nil {
				return err
			}
			if len(ids) == 0 && app == "" {
				if err := a.confirm(c, yes, "Завершить все сеансы %s, кроме служебных?", b.Name); err != nil {
					return err
				}
			}
			req := agent.OpRequest{Op: "cluster.session.terminate", Args: map[string]any{}}
			if len(ids) > 0 {
				req.Args["sessions"] = ids
			}
			if app != "" {
				req.Args["app"] = app
			}
			if message != "" {
				req.Args["message"] = message
			}
			op, err := a.agentOp(c, b, cl, req)
			if op == nil || op.Result == nil {
				return err
			}
			var res cluster.Terminated
			if derr := op.Decode(&res); derr != nil {
				return cmp.Or(err, derr)
			}
			switch {
			case a.json:
				return cmp.Or(printJSON(c, res), err)
			case a.preview || len(res.Ended)+len(res.Left) == 0:
				return err // the log has said it all
			}
			say(a, c, "%s: сеансов завершено %d, осталось %d", b.Name, len(res.Ended), len(res.Left))
			if len(res.Left) > 0 {
				printSessions(c.OutOrStdout(), res.Left)
			}
			return err
		},
	}
	a.baseWord(c, &base, viaAgent)
	c.Args = func(c *cobra.Command, words []string) error {
		_, rest := sessionsAndBase(words)
		return takeBase(c, &base, rest)
	}
	c.Flags().StringVar(&app, "app", "", "список: только эти приложения, 1CV8C, Designer, BackgroundJob, ...")
	c.Flags().StringVar(&message, "message", "", "текст: сообщение пользователям")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "завершить все сеансы без вопроса")
	allowProdFlag(c, &allowProd)
	return c
}

func sessionsAndBase(words []string) (ids, rest []string) {
	for _, w := range words {
		if sessionID.MatchString(w) {
			ids = append(ids, w)
		} else {
			rest = append(rest, w)
		}
	}
	return ids, rest
}

func newBaseLockCmd(a *app) *cobra.Command {
	var base, message, code, from, to string
	var jobs, allowProd bool
	c := &cobra.Command{
		Use:   "lock <база>",
		Short: "Запрет входа в базу",
		Long: `Запрещает новые сеансы базы. Ставит запрет агент, поэтому база должна быть описана с agent:.
Открытые сеансы остаются, их завершает one session kill.

Задайте --code: с ним войдут человек (/UC<код> в строке запуска 1С) и Конфигуратор агента. Без кода
не войдет никто, агент тоже, останется только one base unlock.`,
		Example: `  one base lock shop-test --code upd --jobs --message "Обновление до 23:00"
  one base lock shop-prod --allow-prod --from 2026-12-19T22:00 --to 2026-12-19T23:00`,
		RunE: func(c *cobra.Command, _ []string) error {
			b, cl, err := a.clusterBase(c, base, "запрет входа", allowProd)
			if err != nil {
				return err
			}
			req := agent.OpRequest{Op: "cluster.lock", Args: map[string]any{"jobs": jobs}}
			for k, v := range map[string]string{"message": message, "code": code, "from": from, "to": to} {
				if v != "" {
					req.Args[k] = v
				}
			}
			return a.lockResult(c, b, cl, req)
		},
	}
	a.baseWord(c, &base, viaAgent)
	f := c.Flags()
	f.StringVar(&message, "message", "", "текст: сообщение тому, кто входит")
	f.StringVar(&code, "code", "", "код: разрешения, с ним войти можно")
	f.BoolVar(&jobs, "jobs", false, "и регламентные задания")
	f.StringVar(&from, "from", "", "время: начало запрета, 2026-12-19T22:00; по умолчанию сейчас")
	f.StringVar(&to, "to", "", "время: конец запрета, по умолчанию до unlock")
	allowProdFlag(c, &allowProd)
	return c
}

func newBaseUnlockCmd(a *app) *cobra.Command {
	var base string
	var jobs, allowProd bool
	c := &cobra.Command{
		Use:   "unlock <база>",
		Short: "Снятие запрета входа в базу",
		Long: `Снимает запрет входа, который поставил one base lock. На копии, где регламентные задания выключены
нарочно, не указывайте --jobs.`,
		Example: `  one base unlock shop-test
  one base unlock shop-prod --allow-prod --jobs`,
		RunE: func(c *cobra.Command, _ []string) error {
			b, cl, err := a.clusterBase(c, base, "снятие запрета", allowProd)
			if err != nil {
				return err
			}
			return a.lockResult(c, b, cl, agent.OpRequest{Op: "cluster.unlock", Args: map[string]any{"jobs": jobs}})
		},
	}
	a.baseWord(c, &base, viaAgent)
	c.Flags().BoolVar(&jobs, "jobs", false, "и регламентные задания")
	allowProdFlag(c, &allowProd)
	return c
}

// lockResult runs a lock or an unlock and prints the lock it left.
func (a *app) lockResult(c *cobra.Command, b *config.Base, cl *agent.Client, req agent.OpRequest) error {
	op, err := a.agentOp(c, b, cl, req)
	if err != nil || a.preview || op.Result == nil {
		return err
	}
	var l cluster.Infobase
	if err := op.Decode(&l); err != nil {
		return err
	}
	if a.json {
		return printJSON(c, l)
	}
	_, err = fmt.Fprintln(c.OutOrStdout(), lockLine(b.Name, &l))
	return err
}
