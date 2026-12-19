// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/platform"
)

// execArgs are the arguments of data.exec.
type execArgs struct {
	code     string
	params   map[string]any // the Structure Параметры of the code
	rollback bool
}

func parseExec(_ *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("code", "params", "rollback"); err != nil {
		return nil, err
	}
	var e execArgs
	var err error
	if e.code, err = a.str("code"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(e.code) == "" {
		return nil, errUsage("code: кода нет")
	}
	if e.rollback, err = a.boolean("rollback"); err != nil {
		return nil, err
	}
	if e.params, err = jsonArg[map[string]any](a, "params", `объект JSON {"Имя": значение}`); err != nil {
		return nil, err
	}
	if err := data.CheckNames(e.params); err != nil {
		return nil, errUsage("params: %v", err)
	}
	return e, nil
}

// callArgs are the arguments of data.call.
type callArgs struct {
	function string
	args     []any
}

func parseCall(_ *Server, req OpRequest) (any, error) {
	a := args(req.Args)
	if err := a.only("function", "args"); err != nil {
		return nil, err
	}
	var c callArgs
	var err error
	if c.function, err = a.str("function"); err != nil {
		return nil, err
	}
	if c.function == "" {
		return nil, errUsage("function: нужно Модуль.Функция или Справочники.Имя.Функция")
	}
	if c.args, err = jsonArg[[]any](a, "args", "массив значений JSON"); err != nil {
		return nil, err
	}
	return c, nil
}

// dataExec runs code in the base, as one exec does: by the processor
// one_exec, on a COM connection of its own. Never on prod (opKinds).
func dataExec(ctx context.Context, s *Server, op *Op, _ *platform.Runner) error {
	a := op.args.(execArgs)
	if op.Preview {
		lines := strings.Count(strings.TrimRight(a.code, "\r\n"), "\n") + 1
		say(op, "это план: выполнить код (строк: %d, параметров: %d) в %s, откат: %s",
			lines, len(a.params), op.Base, yesNo(a.rollback))
		return nil
	}
	epf, err := s.execProcessor(ctx, op.log)
	if err != nil {
		return err
	}
	return s.withAdmin(ctx, op, func(c *data.Conn) (*data.ExecResult, error) {
		return c.Exec(ctx, epf, a.code, a.params, a.rollback)
	})
}

// dataCall calls an exported function of the base, as one call does.
// Never on prod (opKinds).
func dataCall(ctx context.Context, s *Server, op *Op, _ *platform.Runner) error {
	a := op.args.(callArgs)
	if op.Preview {
		say(op, "это план: вызвать %s в %s (аргументов: %d)", a.function, op.Base, len(a.args))
		return nil
	}
	return s.withAdmin(ctx, op, func(c *data.Conn) (*data.ExecResult, error) {
		return c.Call(ctx, a.function, a.args)
	})
}

// withAdmin runs f on a COM connection of its own to the base of op, as
// the account that runs its Designer: code may write, which the reader of
// the data (ro on a server) may not. The connection closes after f; what f
// returns, the messages included, is the result of op.
func (s *Server) withAdmin(ctx context.Context, op *Op, f func(*data.Conn) (*data.ExecResult, error)) error {
	b := s.cfg.Bases[op.Base]
	acc, err := s.account(b)
	if err != nil {
		return err
	}
	cs, err := data.ConnString(b.File, b.Server, b.Ref, acc.User, acc.Password)
	if err != nil {
		return err
	}
	say(op, "соединение с %s (%s)", op.Base, cmp.Or(acc.User, "без пользователя"))
	conn := data.New(data.Options{Connection: cs, Logger: s.log.With("base", op.Base, "op", op.ID)})
	out, err := f(conn)
	if cerr := conn.Close(); err == nil {
		err = cerr
	}
	if out != nil {
		say(op, "сообщений от кода: %d; они и результат — в result", len(out.Messages))
		s.ops.set(op, func(o *Op) { o.Result = out })
	}
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return err
}

// execProcessor is the processor data.exec runs code with: built the first
// time, in the agent's exec\<version>, by the Designer of the platform of the
// registered COM connector, as one exec builds it.
func (s *Server) execProcessor(ctx context.Context, log io.Writer) (string, error) {
	dll := platform.Connector(data.ProgID)
	if dll == "" {
		return "", config.NotFound("COM-коннектор %s на сервере агента не зарегистрирован", data.ProgID)
	}
	ver := platform.ConnectorVersion(dll)
	p, err := platform.PickDesigner(platform.Installed(platform.Roots()), ver)
	if err != nil {
		return "", config.NotFound("обработку для data.exec собирает Конфигуратор версии COM-коннектора (%s): %v",
			ver, err)
	}
	r := &platform.Runner{
		Exe: p.Designer(), LogDir: s.cfg.Path("logs"), Timeout: 10 * time.Minute, Out: log, LogFileHint: true,
	}
	epf, err := data.ExecProcessor(ctx, r, s.cfg.Path("exec/"+ver))
	if err != nil {
		return "", fmt.Errorf("обработка one_exec не собрана: %w", err)
	}
	return epf, nil
}

func yesNo(b bool) string {
	if b {
		return "да"
	}
	return "нет"
}
