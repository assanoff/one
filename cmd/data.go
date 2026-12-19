// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/assanoff/one/agent"
	"github.com/assanoff/one/config"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/platform"
)

// dataBase is the base a data command works on: the one -b names, else the
// project's data base X. change says the command runs code or writes: then
// a prod base is refused, and so is a server base whose role nobody stated,
// since it may be prod. Reading prod goes through the MCP extension (and
// later the agent): one does not reach the prod servers itself.
func (a *app) dataBase(name string, change bool) (*config.Base, error) {
	return a.dataBaseOf(name, config.KindData, change)
}

// dataBaseOf is dataBase with the project's base of kind when -b is empty.
func (a *app) dataBaseOf(name string, kind config.Kind, change bool) (*config.Base, error) {
	b, err := a.cfg.Resolve(name, ".", kind)
	if err != nil {
		return nil, err
	}
	switch {
	case b.Agent != nil && change:
		return nil, config.Refused("%s — база через агента %s: агент пока только читает", b.Name, b.Agent.Name)
	case b.Agent != nil:
		return b, nil
	case b.CF != "":
		return nil, config.Refused("%s — файл .cf, а команде нужна база с данными", b.Name)
	case b.Role == config.RoleProd && change:
		return nil, config.Refused("%s — рабочая база (role: prod): выполнять код и писать в неё нельзя", b.Name)
	case b.Role == config.RoleProd:
		return nil, config.Refused("%s — рабочая база (role: prod): one к ней напрямую не ходит — "+
			"читайте через MCP-расширение базы", b.Name)
	case change && b.Server != "" && b.Role == "":
		return nil, config.Refused("%s — серверная база, а её роль не указана (может быть рабочей): "+
			"опишите её в %s с role: data, dev или scratch", b.Name, a.cfg.File)
	}
	if b.File != "" {
		if _, err := os.Stat(filepath.Join(b.File, "1Cv8.1CD")); err != nil {
			return nil, config.NotFound("нет файловой базы %s (%s): проверьте путь — one base list", b.File, b.Source)
		}
	}
	return b, nil
}

// open makes the connection to b; it connects on the first call.
func open(b *config.Base, idle time.Duration, log *slog.Logger) (*data.Conn, error) {
	pw, err := b.Password.Value()
	if err != nil {
		return nil, err
	}
	cs, err := data.ConnString(b.File, b.Server, b.Ref, b.User, pw)
	if err != nil {
		return nil, err
	}
	return data.New(data.Options{Connection: cs, IdleClose: idle, Logger: log}), nil
}

// logger is where the connection and the MCP server say what they do: on
// standard error, unless -q. A one-shot command says it only with -v; -v
// adds the details.
func (a *app) logger(c *cobra.Command, always bool) *slog.Logger {
	if !always && !a.verbose {
		return nil
	}
	level := slog.LevelInfo
	if a.verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(a.progress(c), &slog.HandlerOptions{Level: level}))
}

// reader reads a base: by its COM connection here, or through its agent on
// the server.
type reader interface {
	Info(ctx context.Context) (*data.Info, error)
	Query(ctx context.Context, in data.QueryRequest) (*data.QueryResult, error)
	Metadata(ctx context.Context, kind, contains string) ([]data.MetaItem, error)
	Describe(ctx context.Context, fullName string) (*data.MetaObject, error)
}

// withReader runs f on b: through its agent, or on a COM connection opened
// for f and closed after it.
func (a *app) withReader(c *cobra.Command, b *config.Base, f func(reader) error) error {
	if b.Agent != nil {
		cl, err := agentClient(b.Agent)
		if err != nil {
			return err
		}
		return f(cl.Base(b.Name))
	}
	return a.withConn(c, b, func(conn *data.Conn) error { return f(conn) })
}

// agentClient is the client of a base's agent, with its key read.
func agentClient(ag *config.Agent) (*agent.Client, error) {
	key, err := ag.Key.Value()
	if err != nil {
		return nil, config.Refused("ключ агента %s: %s — ключ выдаёт one agent user add на сервере",
			ag.Name, strings.TrimPrefix(err.Error(), "пароль: "))
	}
	return agent.NewClient(ag.Name, ag.URL, ag.Fingerprint, key), nil
}

// withConn opens b, runs f and closes the connection: a COM connection is
// a 1C session, and on a server a license.
func (a *app) withConn(c *cobra.Command, b *config.Base, f func(*data.Conn) error) (err error) {
	conn, err := open(b, 0, a.logger(c, false))
	if err != nil {
		return err
	}
	defer func() {
		if cerr := conn.Close(); err == nil {
			err = cerr
		}
	}()
	return f(conn)
}

// execProcessor is the processor exec runs code with, built by the
// Designer of the registered connector's platform the first time.
func (a *app) execProcessor(c *cobra.Command) (string, error) {
	dll := platform.Connector(data.ProgID)
	if dll == "" {
		return "", config.NotFound("COM-коннектор %s не зарегистрирован: one platform com", data.ProgID)
	}
	ver := platform.ConnectorVersion(dll)
	p, err := platform.PickDesigner(platform.Installed(platform.Roots()), ver)
	if err != nil {
		return "", config.NotFound("обработку для exec собирает Конфигуратор версии COM-коннектора (%s): %v", ver, err)
	}
	r := &platform.Runner{
		Exe: p.Designer(), LogDir: stateDir("logs"), Preview: a.preview, Verbose: a.verbose,
		Quiet: a.quiet, Timeout: a.cfg.Timeout, Out: c.ErrOrStderr(),
	}
	return data.ExecProcessor(c.Context(), r, stateDir("exec", ver))
}

// cell is a value as one line of text: a reference by its presentation,
// anything structured as compact JSON.
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case data.Ref:
		// Only an empty reference has no presentation: an empty cell, not
		// a UUID of zeros.
		return x.Text
	case json.RawMessage:
		return string(x)
	case fmt.Stringer:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64) // 123456789012.34, not 1.23e+11
	case bool, int32, int64:
		return fmt.Sprint(x)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// oneLine keeps a cell on its line: tabs and line breaks become spaces.
var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

// tableCell is a cell for a person: on one line and at most 60 characters;
// the whole value is in -o tsv or --json.
func tableCell(v any) string {
	s := oneLine.Replace(cell(v))
	if r := []rune(s); len(r) > 60 {
		s = string(r[:59]) + "…"
	}
	return s
}

// columns writes lines of tab-separated cells: aligned for a person at a
// terminal, as they are for a pipe, so that cut -f and awk -F'\t' read them.
func columns(w io.Writer) interface {
	io.Writer
	Flush() error
} {
	if isTerminal(w) {
		return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	}
	return plain{w}
}

// plain is a writer with nothing to flush.
type plain struct{ io.Writer }

func (plain) Flush() error { return nil }

// printRows writes a query result as a table or as TSV.
func printRows(w io.Writer, res *data.QueryResult, tsv bool) error {
	if tsv {
		if _, err := fmt.Fprintln(w, strings.Join(res.Columns, "\t")); err != nil {
			return err
		}
		for _, row := range res.Rows {
			vals := make([]string, len(res.Columns))
			for i, col := range res.Columns {
				vals[i] = oneLine.Replace(cell(row[col]))
			}
			if _, err := fmt.Fprintln(w, strings.Join(vals, "\t")); err != nil {
				return err
			}
		}
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.Join(res.Columns, "\t"))
	for _, row := range res.Rows {
		vals := make([]string, len(res.Columns))
		for i, col := range res.Columns {
			vals[i] = tableCell(row[col])
		}
		_, _ = fmt.Fprintln(tw, strings.Join(vals, "\t"))
	}
	return tw.Flush()
}

// readCode is the text an argument names: a file, or standard input for -.
// At a console it says how to end the text, lest the wait look like a hang.
func (a *app) readCode(c *cobra.Command, arg string) (string, error) {
	var b []byte
	var err error
	if arg == "-" {
		if isTerminal(c.InOrStdin()) {
			_, _ = fmt.Fprintln(a.progress(c), "==> текст со stdin; конец — Ctrl+Z и Enter (Ctrl+D вне Windows)")
		}
		b, err = io.ReadAll(c.InOrStdin())
	} else {
		b, err = os.ReadFile(arg)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", config.NotFound("нет файла %s", arg)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(string(b), "\xef\xbb\xbf"), nil
}

// isTerminal reports whether a stream is a console rather than a pipe or a
// file.
func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// printExec writes what code left behind: its messages, one a line, then
// its result as JSON.
func (a *app) printExec(c *cobra.Command, out *data.ExecResult) error {
	if out == nil {
		return nil
	}
	if a.json {
		return printJSON(c, out)
	}
	for _, m := range out.Messages {
		if _, err := fmt.Fprintln(c.OutOrStdout(), m); err != nil {
			return err
		}
	}
	if out.Result != nil {
		if err := printJSON(c, out.Result); err != nil {
			return err
		}
	}
	if out.RolledBack {
		_, _ = fmt.Fprintln(a.progress(c), "==> изменения данных откачены")
	}
	return nil
}
