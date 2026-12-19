// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/assanoff/one/data"
)

// fakeBase remembers what the tools asked of it.
type fakeBase struct {
	query data.QueryRequest
}

func (f *fakeBase) Info(context.Context) (*data.Info, error) {
	return &data.Info{Configuration: "Магазин"}, nil
}

func (f *fakeBase) Query(_ context.Context, in data.QueryRequest) (*data.QueryResult, error) {
	f.query = in
	return &data.QueryResult{Columns: []string{"Один"}, Rows: []map[string]any{{"Один": 1}}}, nil
}

func (f *fakeBase) Metadata(context.Context, string, string) ([]data.MetaItem, error) {
	return nil, nil
}

func (f *fakeBase) Describe(context.Context, string) (*data.MetaObject, error) {
	return &data.MetaObject{}, nil
}

func (f *fakeBase) Write(context.Context, data.WriteRequest) (*data.WriteResult, error) {
	return &data.WriteResult{}, nil
}

func connect(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// The write tool is the one thing Write decides. Listing the tools also
// proves every input and output type yields a schema: AddTool panics if not.
func TestWriteToolOnlyWithWrite(t *testing.T) {
	for _, tt := range []struct {
		name  string
		write bool
		want  []string
	}{
		{"read only", false, []string{"describe", "info", "metadata", "query"}},
		{"with write", true, []string{"describe", "info", "metadata", "query", "write"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cs := connect(t, New(&fakeBase{}, Options{Name: "one", Write: tt.write}))
			res, err := cs.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, tool := range res.Tools {
				names = append(names, tool.Name)
			}
			slices.Sort(names)
			if !slices.Equal(names, tt.want) {
				t.Errorf("tools %v, want %v", names, tt.want)
			}
		})
	}
}

// A query gets the server's limit when it asks for none, and never more
// than MaxLimit.
func TestQueryLimit(t *testing.T) {
	for _, tt := range []struct {
		name        string
		asked, want int
	}{
		{"none asked", 0, 100},
		{"asked", 7, 7},
		{"too many", MaxLimit + 1, MaxLimit},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := &fakeBase{}
			cs := connect(t, New(b, Options{Limit: 100}))
			args := map[string]any{"text": "ВЫБРАТЬ 1"}
			if tt.asked != 0 {
				args["limit"] = tt.asked
			}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "query", Arguments: args})
			if err != nil || res.IsError {
				t.Fatalf("query: %v %+v", err, res)
			}
			if b.query.Limit != tt.want {
				t.Errorf("the base got limit %d, want %d", b.query.Limit, tt.want)
			}
		})
	}
}

// info says whether the server writes: the base cannot know.
func TestInfoWrite(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(fmt.Sprintf("write=%v", write), func(t *testing.T) {
			cs := connect(t, New(&fakeBase{}, Options{Write: write}))
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "info", Arguments: map[string]any{}})
			if err != nil || res.IsError {
				t.Fatalf("info: %v %+v", err, res)
			}
			raw, _ := json.Marshal(res.StructuredContent)
			var got data.Info
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.Write != write || got.Configuration != "Магазин" {
				t.Errorf("info %s", raw)
			}
		})
	}
}

// A script writes its requests and closes the input at once: every request
// still gets its answer before the server ends.
func TestStdioAnswersAfterEndOfInput(t *testing.T) {
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
			`"capabilities":{},"clientInfo":{"name":"script","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"info","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"query","arguments":{"text":"ВЫБРАТЬ 1"}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	srv := New(&fakeBase{}, Options{Name: "one", Version: "test"})
	if err := srv.Run(t.Context(), Stdio(strings.NewReader(in), &out)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	var ids []int
	for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		var m struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("answer %q: %v", line, err)
		}
		ids = append(ids, m.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int{1, 2, 3, 4}) {
		t.Errorf("answers to %v, want 1..4; output:\n%s", ids, out.String())
	}
}

func TestMessages(t *testing.T) {
	for _, tt := range []struct {
		line           string
		requests, answ int
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 1, 0},
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 0, 0},
		{`{"jsonrpc":"2.0","id":"a","result":{}}`, 0, 1},
		{`{"jsonrpc":"2.0","id":null,"error":{"code":-32700}}`, 0, 0},
		{`[{"jsonrpc":"2.0","id":1,"method":"a"},{"jsonrpc":"2.0","id":2,"method":"b"}]`, 2, 0},
		{`не json`, 0, 0},
	} {
		t.Run(tt.line, func(t *testing.T) {
			if got := messages([]byte(tt.line), true); got != tt.requests {
				t.Errorf("requests = %d, want %d", got, tt.requests)
			}
			if got := messages([]byte(tt.line), false); got != tt.answ {
				t.Errorf("answers = %d, want %d", got, tt.answ)
			}
		})
	}
}
