// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"

	"github.com/assanoff/one/com"
	"github.com/assanoff/one/trace"
)

// closeWait is how long Close waits for a call still running in 1C: COM
// cannot interrupt one, and the session ends with the process anyway.
const closeWait = 10 * time.Second

// ErrClosed is the error of a call on a closed connection.
var ErrClosed = errors.New("соединение с базой закрыто")

// Options say how to reach a base.
type Options struct {
	// Connection gives the connection string, File="...";Usr="...";Pwd="...";
	// it is asked at every connect: a password may have changed since.
	Connection func() (string, error)
	// IdleClose closes the connection after this long without calls, to
	// give the session and its license back; the next call opens it again.
	// 0 keeps it open until Close.
	IdleClose time.Duration
	// Logger hears the connection open and close, and of the level of
	// --debug every call; nil hears nothing.
	Logger *slog.Logger
}

// Conn is a connection to one base. It opens on the first call. Its methods
// may be called from any goroutine; they run one at a time.
type Conn struct {
	opts Options
	log  *slog.Logger
	jobs chan func()
	quit chan struct{}
	done chan struct{}
	once sync.Once
	open atomic.Bool // conn is there

	// The fields below are used on the COM thread only.
	initErr   error
	connector *ole.IDispatch
	conn      *ole.IDispatch
}

// New starts the thread a connection lives on; it connects on the first call.
func New(o Options) *Conn {
	c := &Conn{
		opts: o,
		log:  o.Logger,
		jobs: make(chan func()),
		quit: make(chan struct{}),
		done: make(chan struct{}),
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	go c.loop()
	return c
}

func (c *Conn) loop() {
	runtime.LockOSThread()
	defer close(c.done)
	c.initErr = com.Init()
	if c.initErr == nil {
		defer ole.CoUninitialize()
	}
	var idle <-chan time.Time
	for {
		select {
		case job := <-c.jobs:
			job()
			idle = nil
			if c.opts.IdleClose > 0 && c.conn != nil {
				idle = time.After(c.opts.IdleClose)
			}
		case <-idle:
			idle = nil
			c.drop("нет вызовов " + c.opts.IdleClose.String())
		case <-c.quit:
			c.drop("конец работы")
			return
		}
	}
}

// Close drops the connection and ends its thread. A call still running in
// 1C cannot be interrupted: Close waits for it a little, then gives up, and
// the session ends with the process.
func (c *Conn) Close() error {
	c.once.Do(func() { close(c.quit) })
	select {
	case <-c.done:
		return nil
	case <-time.After(closeWait):
		return errors.New("вызов в 1С еще идет; соединение закроется вместе с процессом")
	}
}

// Open reports whether there is a 1C session of the connection now.
func (c *Conn) Open() bool { return c.open.Load() }

// call is what a call asks of 1C, for the lines of --debug: the kind of it
// and what it is about.
type call struct {
	what  string
	attrs []any
}

// names are the names of the parameters of a call: their values are data.
func names(params map[string]any) string {
	return strings.Join(slices.Sorted(maps.Keys(params)), ",")
}

// do runs f on the COM thread with a live connection, connecting first if
// there is none. A cancelled ctx stops the wait, not a call already running:
// COM offers no way to interrupt one.
func (c *Conn) do(ctx context.Context, of call, f func(*session) error) error {
	done := make(chan error, 1)
	job := func() { done <- c.run(of, f) }
	select {
	case c.jobs <- job:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Conn) run(of call, f func(*session) error) (err error) {
	// go-ole panics on argument types it cannot marshal; one bad call must
	// not take a server down with it.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("сбой в вызове COM: %v", r)
		}
	}()
	if c.initErr != nil {
		return fmt.Errorf("CoInitializeEx: %w", c.initErr)
	}
	if c.conn == nil {
		if err := c.connect(); err != nil {
			return err
		}
	}
	start := time.Now()
	err = f(&session{conn: c.conn})
	c.log.Log(context.Background(), trace.Level, "COM: "+of.what, append(of.attrs, trace.Took(start, err)...)...)
	if err != nil && !c.alive() {
		// The infobase went away (a restart, an exclusive lock): drop the
		// connection so the next call opens a new one.
		c.drop("база недоступна")
	}
	return err
}

func (c *Conn) connect() error {
	cs, err := c.opts.Connection()
	if err != nil {
		return err
	}
	base := trace.Hide(cs)
	c.log.Debug("подключение", "база", base)
	connector, err := com.Connector()
	if err != nil {
		return err
	}
	start := time.Now()
	v, err := com.Call(connector, "Connect", cs)
	c.log.Log(context.Background(), trace.Level, "COM: Connect", append([]any{"база", base}, trace.Took(start, err)...)...)
	if err != nil {
		connector.Release()
		return fmt.Errorf("подключение к %s: %w", base, err)
	}
	c.connector = connector
	c.conn = v.ToIDispatch()
	c.open.Store(true)
	c.log.Info("подключено", "база", base)
	return nil
}

func (c *Conn) alive() bool {
	if c.conn == nil {
		return false
	}
	v, err := oleutil.GetProperty(c.conn, "Metadata")
	if err != nil {
		return false
	}
	v.Clear() //nolint:errcheck // releasing a reference
	return true
}

// drop releases the connection: with the last reference the 1C session ends.
func (c *Conn) drop(why string) {
	if c.conn != nil {
		c.conn.Release()
		c.conn = nil
		c.open.Store(false)
		c.log.Info("соединение закрыто", "причина", why)
	}
	if c.connector != nil {
		c.connector.Release()
		c.connector = nil
	}
}

// ConnString builds the connection string the connector's Connect takes:
// File="..." for a file base or Srvr="..";Ref=".." for a server one, then
// the user and the password. Quotes inside a value are doubled, the way 1C
// escapes them.
func ConnString(file, server, ref, user, password string) (string, error) {
	var parts []string
	switch {
	case file != "" && (server != "" || ref != ""):
		return "", errors.New("файловая и серверная база сразу: нужна одна")
	case file != "":
		parts = append(parts, kv("File", file))
	case server != "" && ref != "":
		parts = append(parts, kv("Srvr", server), kv("Ref", ref))
	default:
		return "", errors.New("нет базы: нужен каталог файловой базы или сервер и имя базы")
	}
	if user != "" {
		parts = append(parts, kv("Usr", user))
	}
	if password != "" {
		parts = append(parts, kv("Pwd", password))
	}
	return strings.Join(parts, ";") + ";", nil
}

func kv(key, value string) string {
	return key + `="` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
