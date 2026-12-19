// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"fmt"
	"maps"
	"slices"

	ole "github.com/go-ole/go-ole"
)

// QueryRequest is one query: its text, its parameters by name and the most
// rows to return.
type QueryRequest struct {
	Text   string         `json:"text" jsonschema:"the query text: ВЫБРАТЬ ..."`
	Params map[string]any `json:"params,omitempty" jsonschema:"query parameters by name; a reference or a date as {type, id}, a list as an array"`
	Limit  int            `json:"limit,omitempty" jsonschema:"the most rows to return (500 by default, 5000 at most)"`
}

// QueryResult is the outcome of one query: the columns in their order and
// the rows, each a map of column → value. Truncated says there were more
// rows than the limit.
type QueryResult struct {
	Columns   []string         `json:"columns"`
	Rows      []map[string]any `json:"rows"`
	Truncated bool             `json:"truncated,omitempty"`
}

// Query runs a query in the 1C query language. It can only read: the query
// language has no statement that changes data. A Limit of 0 returns every
// row.
func (c *Conn) Query(ctx context.Context, in QueryRequest) (*QueryResult, error) {
	var out *QueryResult
	err := c.do(ctx, func(s *session) (err error) {
		out, err = s.query(in)
		return err
	})
	return out, err
}

func (s *session) query(in QueryRequest) (*QueryResult, error) {
	var own owned
	defer own.release()

	q, err := s.newObject("Query")
	if err != nil {
		return nil, err
	}
	own.add(q)
	if err := put(q, "Text", in.Text); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(in.Params)) {
		p, err := s.param(in.Params[name], &own)
		if err != nil {
			return nil, fmt.Errorf("параметр %s: %w", name, err)
		}
		if _, err := callStr(q, "SetParameter", name, p); err != nil {
			return nil, fmt.Errorf("параметр %s: %w", name, err)
		}
	}

	res, err := callObj(q, "Execute")
	if err != nil {
		return nil, err
	}
	own.add(res)
	cols, err := getObj(res, "Columns")
	if err != nil {
		return nil, err
	}
	own.add(cols)
	names, err := columnNames(cols)
	if err != nil {
		return nil, err
	}
	out := &QueryResult{Columns: names, Rows: []map[string]any{}}

	sel, err := callObj(res, "Select")
	if err != nil {
		return nil, err
	}
	own.add(sel)
	for {
		more, err := callBool(sel, "Next")
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
		if in.Limit > 0 && len(out.Rows) == in.Limit {
			out.Truncated = true
			break
		}
		row := make(map[string]any, len(names))
		for i, name := range names {
			if row[name], err = s.field(sel, i); err != nil {
				return nil, fmt.Errorf("строка %d, %s: %w", len(out.Rows)+1, name, err)
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func (s *session) field(sel *ole.IDispatch, i int) (any, error) {
	v, err := call(sel, "Get", i)
	if err != nil {
		return nil, err
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	return s.value(v)
}
