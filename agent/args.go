// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// args are an operation's arguments as JSON gave them, or a UI form: the
// readers take both a JSON value and its text.
type args map[string]any

// only refuses the names an operation does not know.
func (a args) only(known ...string) error {
	for k := range a {
		if !slices.Contains(known, k) {
			if len(known) == 0 {
				return errUsage("у операции нет аргументов, а дан %q", k)
			}
			return errUsage("неизвестный аргумент %q (есть: %s)", k, strings.Join(known, ", "))
		}
	}
	return nil
}

func (a args) str(k string) (string, error) {
	switch v := a[k].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	}
	return "", errUsage("%s: нужна строка", k)
}

func (a args) boolean(k string) (bool, error) {
	switch v := a[k].(type) {
	case nil:
		return false, nil
	case bool:
		return v, nil
	case string:
		switch strings.ToLower(v) {
		case "", "false", "off", "0":
			return false, nil
		case "true", "on", "1":
			return true, nil
		}
	}
	return false, errUsage("%s: нужно true или false", k)
}

// strs reads a list: a JSON array of strings and numbers, or a string of
// items split by commas and spaces.
func (a args) strs(k string) ([]string, error) {
	switch v := a[k].(type) {
	case nil:
		return nil, nil
	case string:
		return splitList(v), nil
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			switch x := x.(type) {
			case string:
				out = append(out, x)
			case json.Number:
				out = append(out, x.String())
			default:
				return nil, errUsage("%s: нужен список строк", k)
			}
		}
		return out, nil
	}
	return nil, errUsage("%s: нужен список", k)
}

// timeLayouts are the times the operations take: RFC 3339, or local
// without a zone.
var timeLayouts = []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04"}

func (a args) time(k string) (time.Time, error) {
	s, err := a.str(k)
	if err != nil || s == "" {
		return time.Time{}, err
	}
	for _, l := range timeLayouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errUsage("%s: время как 2026-12-19T22:00 или в RFC 3339, а дано %q", k, s)
}

// jsonArg reads k: a JSON value of type T, or its text from a form of the
// UI; want says what it must be.
func jsonArg[T any](a args, k, want string) (T, error) {
	var v T
	switch x := a[k].(type) {
	case nil:
	case T:
		v = x
	case string:
		if strings.TrimSpace(x) == "" {
			break
		}
		dec := json.NewDecoder(strings.NewReader(x))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return v, errUsage("%s: %s, а дано %q", k, want, x)
		}
	default:
		return v, errUsage("%s: %s", k, want)
	}
	return v, nil
}

// duration reads 5m and the like, or a number of seconds.
func (a args) duration(k string, def time.Duration) (time.Duration, error) {
	switch v := a[k].(type) {
	case nil:
		return def, nil
	case json.Number:
		n, err := strconv.ParseFloat(v.String(), 64)
		if err != nil || n < 0 {
			return 0, errUsage("%s: число секунд, а дано %s", k, v)
		}
		return time.Duration(n * float64(time.Second)), nil
	case string:
		if v == "" {
			return def, nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return 0, errUsage("%s: срок как 5m или 90s, а дано %q", k, v)
		}
		return d, nil
	}
	return 0, errUsage("%s: срок как 5m", k)
}

// note is the arguments of an operation op for the audit: " name=value ...",
// sorted, without the permission code of a lock, which lets in past it. The
// code data.exec runs is there, cut at 4000 characters.
func (a args) note(op string) string {
	keys := make([]string, 0, len(a))
	for k := range a {
		if k != "code" || op == "data.exec" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		v, err := json.Marshal(a[k])
		if err != nil {
			continue
		}
		s := strings.Trim(string(v), `"`)
		if r := []rune(s); len(r) > 4000 {
			s = string(r[:4000]) + "..."
		}
		fmt.Fprintf(&b, " %s=%s", k, s)
	}
	return b.String()
}

// Decode reads an operation's result into v: the client gets it as a map.
func (op *Op) Decode(v any) error {
	if op.Result == nil {
		return fmt.Errorf("у операции %s нет результата", op.ID)
	}
	b, err := json.Marshal(op.Result)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // a number the code returned stays exact
	return dec.Decode(v)
}
