// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"

	"github.com/assanoff/one/cluster"
	"github.com/assanoff/one/data"
	"github.com/assanoff/one/prod"
)

func printed(t *testing.T, v any) string {
	t.Helper()
	var out bytes.Buffer
	c := &cobra.Command{}
	c.SetOut(&out)
	if err := printJSON(c, v); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// TestPrintJSON: a list with nothing in it is [], at any depth; the rest is
// as encoding/json writes it.
func TestPrintJSON(t *testing.T) {
	for name, v := range map[string]any{
		"extensions": []data.Extension(nil), "metadata": []data.MetaItem(nil),
		"sessions": []cluster.Session(nil), "bases": []baseRow(nil),
	} {
		if got := printed(t, v); got != "[]\n" {
			t.Errorf("no %s = %q", name, got)
		}
	}
	for name, v := range map[string]any{
		"report": &prod.Report{}, "rows": &data.QueryResult{}, "ended": cluster.Terminated{},
	} {
		if got := printed(t, v); strings.Contains(got, "null") {
			t.Errorf("%s has a null list:\n%s", name, got)
		}
	}
	v := map[string]any{
		"text": "a<b>&\"\\\u2028\xff", "none": nil, "number": json.Number("12345678901234567890.10"), "float": 1e21,
		"raw": json.RawMessage(`{"b": [ 1,2 ], "a":{}, "c":[]}`), "time": time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC),
		"ref": data.Ref{Type: "CatalogRef.Товары", ID: "1", Text: "x"}, "list": []any{1, []string{}, map[string]int{}},
		"map": map[string]int(nil), "term": 5 * time.Second,
	}
	var want bytes.Buffer
	enc := json.NewEncoder(&want)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want.String(), printed(t, v)); diff != "" {
		t.Errorf("printJSON (-encoding/json +got):\n%s", diff)
	}
}

// TestDescribeNoKind: an object named without its kind is found in every one.
func TestDescribeNoKind(t *testing.T) {
	fakeAgent(t)
	for name, want := range map[string]string{
		"Товары": "нет вида Товары, есть Справочник.Товары\n",
		"Обмен":  "нет вида Обмен, есть Обработка.Обмен, Отчет.Обмен\n",
		"Прочее": "вид \"Прочее\" не известен: AccountingRegisters, ",
	} {
		code, out, stderr := run(t, "describe", name, "-b", "shop-test")
		if code != ExitNotFound || out != "" || !strings.Contains(stderr, want) {
			t.Errorf("describe %s: exit %d\n%s%s", name, code, out, stderr)
		}
	}
	if code, out, stderr := run(t, "describe", "Справочник.Товары", "-b", "shop-test"); code != ExitOK || !strings.HasPrefix(out, "Справочник.Товары") {
		t.Errorf("by the full name: exit %d\n%s%s", code, out, stderr)
	}
}

// TestEmptyLists: the lists of the commands themselves.
func TestEmptyLists(t *testing.T) {
	fakeAgent(t)
	for _, call := range []string{
		"session ls --json", "describe -b shop-test Catalogs --json",
	} {
		if code, out, stderr := run(t, strings.Fields(call)...); code != ExitOK || out != "[]\n" {
			t.Errorf("one %s: exit %d, %q\n%s", call, code, out, stderr)
		}
	}
	noSettings(t)
	t.Setenv("ONE_HOME", t.TempDir()) // no projects
	if code, out, stderr := run(t, "base", "ls", "--json"); code != ExitOK || out != "[]\n" {
		t.Errorf("no bases: exit %d, %q\n%s", code, out, stderr)
	}
}
