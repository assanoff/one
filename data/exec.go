// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/config"
)

// ExecResult is what code run in the base left behind: what it said with
// Сообщить(), the value it returned (or put into Результат) and whether its
// changes were rolled back.
type ExecResult struct {
	Messages   []string `json:"messages"`
	Result     any      `json:"result,omitempty"`
	RolledBack bool     `json:"rolled_back,omitempty"`
}

// Exec runs code in the base: the body of a procedure, as Выполнить takes
// it. What it puts into the variable Результат comes back as the result.
// params are the Structure Параметры the code sees (Параметры.Файл), their
// values JSON converted as query parameters are; with none it is empty.
// epf is the processor from ExecProcessor. With rollback the code runs in a
// transaction that is rolled back whatever happens; a result that names a
// new object is read before that.
//
// On an error the messages said so far still come back.
func (c *Conn) Exec(ctx context.Context, epf, code string, params map[string]any, rollback bool) (*ExecResult, error) {
	if err := CheckNames(params); err != nil {
		return nil, err
	}
	out := &ExecResult{Messages: []string{}}
	err := c.do(ctx, func(s *session) error {
		return s.exec(out, epf, code, params, rollback)
	})
	return out, err
}

// CheckNames checks that each name of params is one 1C takes for a key of a
// Structure or a query parameter: letters, digits and _, not a digit first.
func CheckNames(params map[string]any) error {
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if !isName(name) {
			return fmt.Errorf("параметр %q: имя — буквы, цифры и _, не с цифры", name)
		}
	}
	return nil
}

func isName(s string) bool {
	for i, r := range s {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return s != ""
}

func (s *session) exec(out *ExecResult, epf, code string, params map[string]any, rollback bool) (err error) {
	var own owned
	defer own.release()
	obj, err := s.processor(epf, &own)
	if err != nil {
		return err
	}
	st, err := s.structure(params, &own)
	if err != nil {
		return err
	}
	if _, err := s.messages(); err != nil { // what is left from before
		return err
	}
	if rollback {
		if _, err := callStr(s.conn, "BeginTransaction"); err != nil {
			return err
		}
		defer func() {
			rolled, rerr := s.rollback()
			out.RolledBack = rolled
			err = errors.Join(err, rerr)
		}()
	}
	return s.result(out, obj, execMethod, code, st)
}

// structure is params as a Structure, its keys in the order of their names.
func (s *session) structure(params map[string]any, own *owned) (*ole.IDispatch, error) {
	st, err := s.newObject("Structure")
	if err != nil {
		return nil, err
	}
	own.add(st)
	if err := s.setParams(st, "Insert", params, own); err != nil {
		return nil, err
	}
	return st, nil
}

// setParams gives d the parameters as d.method(name, value), in the order
// of their names: a query's SetParameter, a structure's Insert.
func (s *session) setParams(d *ole.IDispatch, method string, params map[string]any, own *owned) error {
	for _, name := range slices.Sorted(maps.Keys(params)) {
		p, err := s.param(params[name], own)
		if err != nil {
			return fmt.Errorf("параметр %s: %w", name, err)
		}
		if _, err := callStr(d, method, name, p); err != nil {
			return fmt.Errorf("параметр %s: %w", name, err)
		}
	}
	return nil
}

// result calls d.method(args), then collects the messages and converts
// what it returned.
func (s *session) result(out *ExecResult, d *ole.IDispatch, method string, args ...any) error {
	v, err := call(d, method, args...)
	msgs, merr := s.messages()
	out.Messages = append(out.Messages, msgs...)
	if err != nil {
		return errors.Join(err, merr)
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	if out.Result, err = s.value(v); err != nil {
		return fmt.Errorf("результат: %w", err)
	}
	return merr
}

// rollback ends the transaction exec began. When the code has ended it
// itself, one cannot tell a rollback from a commit, and says so.
func (s *session) rollback() (bool, error) {
	active, err := callBool(s.conn, "TransactionActive")
	if err != nil {
		return false, fmt.Errorf("откат: %w", err)
	}
	if !active {
		return false, errors.New("транзакцию завершил сам код (ЗафиксироватьТранзакцию или ОтменитьТранзакцию): " +
			"откатились ли его изменения, one не знает — проверьте данные")
	}
	if _, err := callStr(s.conn, "RollbackTransaction"); err != nil {
		return false, fmt.Errorf("откат не удался: %w", err)
	}
	return true, nil
}

// processor opens the exec processor. one built it itself, so the warning
// 1C shows before opening an external file is turned off; a configuration
// in a compatibility mode older than that warning has no way to turn it off,
// and needs none.
func (s *session) processor(epf string, own *owned) (*ole.IDispatch, error) {
	eps, err := getObj(s.conn, "ExternalDataProcessors")
	if err != nil {
		return nil, err
	}
	own.add(eps)
	args := []any{epf, false}
	if prot, err := s.newObject("UnsafeOperationProtectionDescription"); err == nil {
		own.add(prot)
		if err := put(prot, "UnsafeOperationWarnings", false); err != nil {
			return nil, err
		}
		args = append(args, prot)
	}
	obj, err := callObj(eps, "Create", args...)
	if err != nil {
		return nil, fmt.Errorf("обработка %s: %w", epf, err)
	}
	return own.add(obj), nil
}

// messages takes the messages the code said with Сообщить(): in the
// external connection they wait to be collected.
func (s *session) messages() ([]string, error) {
	list, err := callObj(s.conn, "GetUserMessages", true)
	if err != nil {
		return nil, err
	}
	defer list.Release()
	var out []string
	err = eachObject(list, func(m *ole.IDispatch) error {
		t, err := getStr(m, "Text")
		if err == nil {
			out = append(out, t)
		}
		return err
	})
	return out, err
}

// Call calls an exported function or procedure the external connection can
// see: of a common module available to it (ОбщегоНазначения.Функция) or of a
// manager module (Справочники.Номенклатура.Функция). The arguments are JSON
// values, converted as query parameters are.
func (c *Conn) Call(ctx context.Context, path string, args []any) (*ExecResult, error) {
	parts := strings.Split(path, ".")
	if len(parts) < 2 || slices.Contains(parts, "") {
		return nil, fmt.Errorf("%q: нужно Модуль.Функция или Справочники.Имя.Функция", path)
	}
	out := &ExecResult{Messages: []string{}}
	err := c.do(ctx, func(s *session) error {
		return s.call(out, parts, args)
	})
	return out, err
}

func (s *session) call(out *ExecResult, parts []string, args []any) error {
	var own owned
	defer own.release()
	obj := s.conn
	for i, p := range parts[:len(parts)-1] {
		o, err := getObj(obj, p)
		if unknownName(err) {
			return config.NotFound("%s: нет во внешнем соединении — у общего модуля должен стоять флаг "+
				"«Внешнее соединение»", strings.Join(parts[:i+1], "."))
		}
		if err != nil {
			return err
		}
		obj = own.add(o)
	}
	params := make([]any, len(args))
	for i, a := range args {
		p, err := s.param(a, &own)
		if err != nil {
			return fmt.Errorf("аргумент %d: %w", i+1, err)
		}
		params[i] = p
	}
	if _, err := s.messages(); err != nil {
		return err
	}
	err := s.result(out, obj, parts[len(parts)-1], params...)
	if unknownName(err) {
		return config.NotFound("%s: нет такой экспортной функции или процедуры", strings.Join(parts, "."))
	}
	return err
}

// unknownName reports whether a call failed because the object has no such
// property or method: DISP_E_UNKNOWNNAME, not an exception inside 1C.
func unknownName(err error) bool {
	const dispEUnknownName = 0x80020006
	oe, ok := errors.AsType[*ole.OleError](err)
	return ok && uint32(oe.Code()) == dispEUnknownName
}
