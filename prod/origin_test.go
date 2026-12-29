// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package prod

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/assanoff/one/config"
	"github.com/assanoff/one/git"
)

const (
	prices = "CommonModules/Цены/Ext/Module.bsl"
	stock  = "CommonModules/Склад/Ext/Module.bsl"
	layout = "Catalogs/Товары/Forms/Форма/Ext/Form.bin"
	seller = "Roles/Продавец/Ext/Rights.xml"
)

// text is a module of these lines.
func text(lines ...string) string { return strings.Join(lines, "\r\n") + "\r\n" }

// rightsOf is a role with this right on each of the catalogs.
func rightsOf(rights ...string) string {
	var b strings.Builder
	for _, r := range rights {
		name, right, _ := strings.Cut(r, " ")
		b.WriteString("<object>\n<name>Catalog." + name + "</name>\n<right>" + right + "</right>\n</object>\n")
	}
	return "<Rights>\n" + b.String() + "</Rights>\n"
}

// TestOrigin: an edit of the base in a file we changed too is an edit only
// when ours is under it, and the patch of a conflict takes nothing of ours
// away. In all the cases git has the configuration P and a commit or more
// over it.
func TestOrigin(t *testing.T) {
	t.Parallel()
	p := map[string]string{
		rootFile: rootXML("1", "Товары"), goods: brand("1"),
		prices: text("a", "b", "c", "d"), stock: text("s"),
		layout: "\x00P", seller: rightsOf("Товары Read", "Склады Read", "Цены Read"),
	}
	type step struct {
		commit map[string]string // what git gets over the last commit
		drop   string            // or the file it loses
		seen   map[string]string // or what the base has at a comparison, over P
		pushed map[string]string // or the main configuration has after a push, over P
		of     []string          // the objects of that push, none for all
	}
	over := func(pairs ...string) map[string]string { return with(map[string]string{}, pairs...) }
	ours := text("a", "b", "c", "d", "наше")
	for _, tc := range []struct {
		name  string
		steps []step
		base  map[string]string // what the base has now, over P

		prod, conflicts, merged []string
		patch                   []string // lines of the patch
		never                   string   // and what is in none
	}{
		{
			name: "one file, both at the end", steps: []step{{commit: over(prices, ours)}},
			base:      over(prices, text("a", "b", "c", "d", "их")),
			conflicts: []string{prices}, patch: []string{"+их"}, never: "наше",
		},
		{
			name: "one more commit of ours", steps: []step{{commit: over(prices, ours)}, {commit: over(stock, text("s", "t"))}},
			base:      over(prices, text("их", "a", "b", "c", "d")),
			conflicts: []string{prices}, patch: []string{"+их"}, never: "наше",
		},
		{
			name: "our commit takes a part of P away", steps: []step{{commit: over(prices, text("a", "b"))}},
			base:      over(prices, text("a", "b", "c", "d", "их")),
			conflicts: []string{prices}, patch: []string{"+их"}, never: "-c",
		},
		{
			name: "released and edited after", steps: []step{{commit: over(prices, ours)}},
			base: over(prices, text("a", "их", "b", "c", "d", "наше")),
			prod: []string{prices}, patch: []string{"+их"}, never: "-наше",
		},
		{
			name: "released and edited after, a commit since", steps: []step{{commit: over(prices, ours)}, {commit: over(stock, text("s", "t"))}},
			base: over(prices, text("a", "их", "b", "c", "d", "наше")),
			prod: []string{prices}, patch: []string{"+их"}, never: "-наше",
		},
		{
			name: "the same line, seen by nobody", steps: []step{{commit: over(prices, text("a", "наше", "c", "d"))}},
			base:      over(prices, text("a", "их", "c", "d")),
			conflicts: []string{prices}, patch: []string{"-b", "+их"}, never: "наше",
		},
		{
			name:  "the same line, another file of the commit is there",
			steps: []step{{commit: over(prices, text("a", "наше", "c", "d"), stock, text("s", "t"))}},
			base:  over(prices, text("a", "их", "c", "d"), stock, text("s", "t")),
			prod:  []string{prices}, patch: []string{"-наше", "+их"},
		},
		{
			name: "the same line, ours was seen there",
			steps: []step{
				{commit: over(prices, text("a", "наше", "c", "d"))},
				{seen: over(prices, text("a", "наше", "c", "d"))},
			},
			base: over(prices, text("a", "их", "c", "d")),
			prod: []string{prices}, patch: []string{"-наше", "+их"},
		},
		{
			name: "the same line, ours was pushed",
			steps: []step{
				{commit: over(prices, text("a", "наше", "c", "d"))},
				{seen: p},
				{pushed: over(prices, text("a", "наше", "c", "d"))},
			},
			base: over(prices, text("a", "их", "c", "d")),
			prod: []string{prices},
		},
		{
			name: "the same line, only the other file was pushed",
			steps: []step{
				{commit: over(prices, text("a", "наше", "c", "d"), stock, text("s", "t"))},
				{seen: p},
				{pushed: over(stock, text("s", "t")), of: []string{"CommonModules/Склад"}},
			},
			base:      over(prices, text("a", "их", "c", "d"), stock, text("s", "t")),
			conflicts: []string{prices}, patch: []string{"-b", "+их"}, never: "наше",
		},
		{
			name: "pushed of a commit that was not brought whole",
			steps: []step{
				{commit: over(prices, ours, stock, text("s", "t"), goods, brand("2"))},
				{seen: p},
				{pushed: over(prices, ours), of: []string{"CommonModules/Цены"}},
			},
			base: over(prices, text("a", "их", "b", "c", "d", "наше")),
			prod: []string{prices}, patch: []string{"+их"}, never: "-наше",
		},
		{
			name: "the same line, compared before our commit",
			steps: []step{
				{seen: over(stock, text("s", "t"))},
				{commit: over(prices, text("a", "наше", "c", "d"), stock, text("s", "t"))},
			},
			base:      over(prices, text("a", "их", "c", "d"), stock, text("s", "t")),
			conflicts: []string{prices},
		},
		{
			name: "the same line, edited there before our commit",
			steps: []step{
				{seen: over(prices, text("a", "их", "c", "d"), stock, text("s", "t"))},
				{commit: over(prices, text("a", "наше", "c", "d"), stock, text("s", "t"))},
			},
			base:      over(prices, text("a", "их", "c", "d"), stock, text("s", "t")),
			conflicts: []string{prices},
		},
		{
			name:  "put together by hand, and another edit there",
			steps: []step{{commit: over(prices, ours)}, {commit: over(prices, text("1", "2", "3", "a", "b", "c", "d", "наше"))}},
			base:  over(prices, text("1", "2", "3", "a", "b", "c", "d"), stock, text("их")),
			prod:  []string{stock}, merged: []string{prices}, patch: []string{"+их", "+1"}, never: "наше",
		},
		{
			name: "released, lines moved after", steps: []step{{commit: over(prices, ours)}},
			base: over(prices, text("b", "a", "c", "d", "наше")), prod: []string{prices},
		},
		{
			name: "a line of ours taken away after a release",
			steps: []step{
				{commit: over(prices, text("a", "b", "c", "d", "1", "2", "3"))},
				{seen: over(prices, text("a", "b", "c", "d", "1", "2", "3"))},
			},
			base: over(prices, text("a", "b", "c", "d", "1", "2")),
			prod: []string{prices}, patch: []string{"-3"},
		},
		{
			name: "a file with no lines", steps: []step{{commit: over(layout, "\x00C")}},
			base: over(layout, "\x00их"), conflicts: []string{layout},
		},
		{
			name: "a file with no lines, ours was seen", steps: []step{{commit: over(layout, "\x00C")}, {seen: over(layout, "\x00C")}},
			base: over(layout, "\x00их"), prod: []string{layout},
		},
		{
			name: "a file with no lines we did not change", steps: []step{{commit: over(stock, text("s", "t"))}},
			base: over(layout, "\x00их"), prod: []string{layout},
		},
		{
			name:  "our commit changed line ends only",
			steps: []step{{commit: over(prices, "a\nb\nc\nd\n")}, {commit: over(prices, p[prices])}},
			base:  over(prices, text("a", "их", "c", "d")),
			prod:  []string{prices},
		},
		{
			name:  "a role released, its rows in another order",
			steps: []step{{commit: over(seller, rightsOf("Товары Read", "Склады Edit", "Цены Read"))}},
			base:  over(seller, rightsOf("Цены Edit", "Товары Read", "Склады Edit")),
			prod:  []string{seller},
		},
		{
			name:      "a procedure added on each side, most lines the same",
			steps:     []step{{commit: over(prices, text("a", "Процедура А()", "КонецПроцедуры", ""))}},
			base:      over(prices, text("a", "Процедура Б()", "КонецПроцедуры", "")),
			conflicts: []string{prices}, patch: []string{"+Процедура Б()"}, never: "Процедура А()",
		},
		{
			name: "a procedure added on each side, put together by hand",
			steps: []step{
				{commit: over(prices, text("a", "Процедура А()", "КонецПроцедуры", ""))},
				{commit: over(prices, text("a", "Процедура А()", "КонецПроцедуры", "", "Процедура Б()", "КонецПроцедуры", ""))},
			},
			base:   over(prices, text("a", "Процедура Б()", "КонецПроцедуры", "")),
			merged: []string{prices}, patch: []string{"+Процедура Б()"}, never: "Процедура А()",
		},
		{
			name: "a line of a released version taken away, and a commit since",
			steps: []step{
				{commit: over(prices, text("a", "b", "c", "d", "1", "2", "3"))},
				{seen: over(prices, text("a", "b", "c", "d", "1", "2", "3"))},
				{commit: over(prices, text("a", "b", "c", "d", "1", "2", "3", "4"))},
			},
			base:      over(prices, text("a", "b", "c", "d", "1", "2")),
			conflicts: []string{prices}, patch: []string{"-3"},
		},
		{
			name: "deleted here, edited there", steps: []step{{drop: stock}},
			base: over(stock, text("s", "их")), conflicts: []string{stock}, patch: []string{"+их"}, never: "+s",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newShop(t, p)
			for _, st := range tc.steps {
				switch {
				case st.commit != nil:
					s.commit(t, st.commit)
				case st.drop != "":
					s.drop(t, nil, st.drop)
				case st.pushed != nil:
					s.pushed(t, onP(p, st.pushed), st.of...)
				default:
					s.pull(t, onP(p, st.seen))
				}
			}
			r := s.pull(t, onP(p, tc.base))
			for _, g := range []struct {
				name      string
				got, want []string
			}{{"prod", r.Prod, tc.prod}, {"conflicts", r.Conflicts, tc.conflicts}, {"merged", r.Merged, tc.merged}} {
				if !slices.Equal(g.got, g.want) {
					t.Errorf("%s = %q, want %q", g.name, g.got, g.want)
				}
			}
			if slices.ContainsFunc(slices.Concat(r.Prod, r.Conflicts, r.Merged), func(f string) bool { return slices.Contains(r.Ours, f) }) {
				t.Errorf("a file is ours too: %+v", r)
			}
			data, err := os.ReadFile(s.patch())
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range tc.patch {
				if !strings.Contains(string(data), "\n"+l+"\r\n") {
					t.Errorf("no %q in the patch:\n%s", l, data)
				}
			}
			if tc.never != "" && strings.Contains(string(data), tc.never) {
				t.Errorf("%q in the patch:\n%s", tc.never, data)
			}
			if lost, err := s.Unknown(t.Context(), slices.Concat(r.Prod, r.Conflicts, r.Merged)); err != nil || len(lost) == 0 {
				t.Errorf("a push takes away %q, %v: it is to refuse", lost, err)
			}
		})
	}
}

func onP(p, files map[string]string) map[string]string {
	c := maps.Clone(p)
	maps.Copy(c, files)
	return c
}

// TestPullOrigin: one pull does not go over ours, and a file whose edits are
// in git already is in nobody's way: the others come, and it stays.
func TestPullOrigin(t *testing.T) {
	t.Parallel()
	p := map[string]string{
		rootFile: rootXML("1", "Товары"), goods: brand("1"), prices: text("a", "b"), stock: text("s"),
	}
	s := newShop(t, p)
	s.commit(t, map[string]string{prices: text("a", "b", "наше")})
	base := onP(p, map[string]string{prices: text("a", "b", "их"), stock: text("s", "их")})
	s.dumps(base, nil)
	r, err := Pull(t.Context(), s.Job, true)
	if !errors.Is(err, config.ErrRefused) || !slices.Equal(r.Conflicts, []string{prices}) {
		t.Fatalf("a pull over ours = %v, %+v", err, r)
	}
	for _, say := range []string{prices, s.patch(), "перенесите правку прода из патча"} {
		if !strings.Contains(err.Error(), say) {
			t.Errorf("the refusal does not say %q:\n%v", say, err)
		}
	}

	both := text("a", "b", "наше", "их")
	s.commit(t, map[string]string{prices: both})
	s.P.Base = &config.Base{Name: "shop-one", File: `C:\bases\shop-one`}
	s.dumps(base, nil)
	// The base of the project is the fake one of the comparisons: the load of
	// what came is not looked at here.
	r, _ = Pull(t.Context(), s.Job, true)
	if !slices.Equal(r.Merged, []string{prices}) || !slices.Equal(r.Prod, []string{stock}) || r.Same() {
		t.Errorf("put together by hand: %+v", r)
	}
	got, _ := os.ReadFile(filepath.Join(s.P.Root, filepath.FromSlash(prices)))
	came, _ := os.ReadFile(filepath.Join(s.P.Root, filepath.FromSlash(stock)))
	if string(got) != both || string(came) != text("s", "их") {
		t.Errorf("after the pull: %q, %q", got, came)
	}
	lines, err := git.Open(s.P.Root).Lines(t.Context(), "status", "--short")
	if err != nil || !slices.Equal(lines, []string{" M " + stock}) {
		t.Errorf("git status %q, %v", lines, err)
	}
}

// TestRootOrigin: a property of the configuration we changed and the base
// has not is not taken back by an edit of Configuration.xml there; put
// together by hand it is ours, and an edit over ours is one.
func TestRootOrigin(t *testing.T) {
	t.Parallel()
	p := map[string]string{rootFile: rootXML("1", "Товары"), goods: brand("1")}
	ours := map[string]string{rootFile: rootXML("2", "Товары"), goods: brand("2")}
	added := map[string]string{rootFile: rootXML("1", "Товары", "Бренды"), brands: brand("")}
	for _, tc := range []struct {
		name              string
		commit, seen      map[string]string
		base              map[string]string
		prod, conf, still []string
	}{
		{
			name: "the same property", commit: map[string]string{rootFile: ours[rootFile]},
			base: onP(p, map[string]string{rootFile: rootXML("3", "Товары")}), conf: []string{rootFile},
		},
		{
			name: "an object added there", commit: map[string]string{rootFile: ours[rootFile]},
			base: onP(p, added), prod: []string{brands}, conf: []string{rootFile},
		},
		{
			name:   "put together by hand",
			commit: map[string]string{rootFile: rootXML("2", "Товары", "Бренды"), brands: brand("")},
			base:   onP(p, added), still: []string{rootFile},
		},
		{
			name: "released, an object added after", commit: ours,
			base: onP(ours, map[string]string{rootFile: rootXML("2", "Товары", "Бренды"), brands: brand("")}),
			prod: []string{brands, rootFile},
		},
		{
			name: "released and seen, the same property after", commit: ours, seen: ours,
			base: onP(ours, map[string]string{rootFile: rootXML("3", "Товары")}), prod: []string{rootFile},
		},
	} {
		s := newShop(t, p)
		s.commit(t, tc.commit)
		if tc.seen != nil {
			s.pull(t, tc.seen)
		}
		r := s.pull(t, tc.base)
		if !slices.Equal(r.Prod, tc.prod) || !slices.Equal(r.Conflicts, tc.conf) || !slices.Equal(r.Ours, tc.still) || len(r.Merged) > 0 {
			t.Errorf("%s: prod %q, conflicts %q, ours %q, merged %q", tc.name, r.Prod, r.Conflicts, r.Ours, r.Merged)
		}
		if len(tc.conf) == 0 {
			continue
		}
		if patch, err := os.ReadFile(s.patch()); err != nil || strings.Contains(string(patch), "<Version>2") {
			t.Errorf("%s: %v, the patch takes ours away:\n%s", tc.name, err, patch)
		}
	}
}
