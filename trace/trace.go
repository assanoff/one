// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package trace is --debug: what one calls outside itself (git, 1cv8, COM,
// the agents) with what it took, as lines of a log. The log goes with the
// context, so whoever makes a call writes of it, and without --debug it is
// not there. The package also hides secrets (Hide): every line of a log and
// every command line shown goes through it.
package trace

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Level is the level of the lines of --debug, below what -v shows: the two
// do not depend on each other.
const Level = slog.LevelDebug - 4

type logKey struct{}

// With puts the log of --debug into ctx.
func With(ctx context.Context, log *slog.Logger) context.Context {
	return context.WithValue(ctx, logKey{}, log)
}

var nowhere = slog.New(slog.DiscardHandler)

// From is the log of ctx, one that keeps nothing when there is none.
func From(ctx context.Context) *slog.Logger {
	if log, ok := ctx.Value(logKey{}).(*slog.Logger); ok {
		return log
	}
	return nowhere
}

// On reports whether ctx has the log of --debug.
func On(ctx context.Context) bool { return From(ctx).Enabled(ctx, Level) }

// Log writes a line into the log of ctx; attrs are as slog takes them.
func Log(ctx context.Context, msg string, attrs ...any) {
	From(ctx).Log(ctx, Level, msg, attrs...)
}

// Call writes what a call begun at start took, and its error, if any.
func Call(ctx context.Context, start time.Time, err error, msg string, attrs ...any) {
	Log(ctx, msg, append(attrs, Took(start, err)...)...)
}

// Took are the attributes of a call begun at start: its time and its error,
// if any.
func Took(start time.Time, err error) []any {
	took := time.Since(start)
	unit := time.Millisecond
	if took < unit {
		unit = time.Microsecond
	}
	attrs := []any{"заняло", took.Round(unit)}
	if err != nil {
		attrs = append(attrs, "ошибка", err)
	}
	return attrs
}

// Transport is rt that writes every request into the log of its context: the
// method, the address, the code of the answer. The time is till the answer
// begins: a log or a file goes on after it. Headers are not written.
func Transport(rt http.RoundTripper) http.RoundTripper { return transport{rt} }

type transport struct{ next http.RoundTripper }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.next.RoundTrip(r)
	attrs := []any{"метод", r.Method, "адрес", r.URL.String()}
	if resp != nil {
		attrs = append(attrs, "код", resp.StatusCode)
	}
	Call(r.Context(), start, err, "запрос к агенту", attrs...)
	return resp, err
}

// CloseIdleConnections lets http.Client.CloseIdleConnections through.
func (t transport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// NewHandler writes a log to w as text, from level on, the secrets hidden.
func NewHandler(w io.Writer, level slog.Level) slog.Handler {
	return hiding{slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})}
}

// NewLines writes a log of every level to w for a person at a terminal, the
// secrets hidden: paths and queries as they are, not quoted as in a log for
// machines.
func NewLines(w io.Writer) slog.Handler {
	return hiding{&lines{w: w, mu: &sync.Mutex{}}}
}

type lines struct {
	w    io.Writer
	mu   *sync.Mutex
	tail string // the attributes of WithAttrs
}

func (h *lines) Enabled(context.Context, slog.Level) bool { return true }

func (h *lines) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString("debug " + r.Time.Format("15:04:05.000") + " " + r.Message + h.tail)
	r.Attrs(func(a slog.Attr) bool {
		b.WriteString(pair(a))
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := fmt.Fprintln(h.w, b.String())
	return err
}

// oneLine keeps a value on its line.
var oneLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

func pair(a slog.Attr) string {
	return "  " + a.Key + "=" + oneLine.Replace(a.Value.String())
}

func (h *lines) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	for _, a := range attrs {
		next.tail += pair(a)
	}
	return &next
}

func (h *lines) WithGroup(string) slog.Handler { return h }

// hiding hides the secrets in the messages and the values of a log.
type hiding struct{ next slog.Handler }

func (h hiding) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h hiding) Handle(ctx context.Context, r slog.Record) error {
	// Below Debug there is no name for a level: slog would write DEBUG-4.
	clean := slog.NewRecord(r.Time, max(r.Level, slog.LevelDebug), Hide(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(hideAttr(a))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h hiding) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = hideAttr(a)
	}
	return hiding{h.next.WithAttrs(clean)}
}

func (h hiding) WithGroup(name string) slog.Handler {
	return hiding{h.next.WithGroup(name)}
}

func hideAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString, slog.KindAny:
		if args, ok := v.Any().([]string); ok {
			return slog.String(a.Key, strings.Join(HideArgs(args), " "))
		}
		return slog.String(a.Key, Hide(v.String()))
	case slog.KindGroup:
		group := v.Group()
		clean := make([]slog.Attr, len(group))
		for i, g := range group {
			clean[i] = hideAttr(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(clean...)}
	}
	return a
}
