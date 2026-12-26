// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package project

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/assanoff/one/git"
)

// ConfigDiff are the configuration files that differ between two trees.
func ConfigDiff(ctx context.Context, s *git.Repo, a, b string) ([]string, error) {
	lines, err := s.Lines(ctx, "diff", "--no-renames", "--name-only", a, b)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(lines, func(l string) bool {
		return !isConfigPath(l)
	}), nil
}

// LsTree maps the paths of a tree to their blobs.
func LsTree(ctx context.Context, s *git.Repo, rev string) (map[string]string, error) {
	lines, err := s.Lines(ctx, "ls-tree", "-r", "--full-tree", rev)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(lines))
	for _, l := range lines {
		// <mode> SP <type> SP <object> TAB <path>
		meta, path, ok := strings.Cut(l, "\t")
		f := strings.Fields(meta)
		if ok && len(f) == 3 {
			m[path] = f[2]
		}
	}
	return m, nil
}

// Noise reports whether two blobs of the file f say the same in other
// words, which is not an edit: in XML only, for in a module the order of
// lines is the code. The platform writes the lines of a .cf in another
// order and with other indentation, and what it once read from XML in
// other words than what was made in the Designer (plainXML).
func Noise(ctx context.Context, s *git.Repo, f, a, b string) bool {
	if a == "" || b == "" || !strings.HasSuffix(f, ".xml") {
		return false
	}
	da, errA := s.Bytes(ctx, "cat-file", "blob", a)
	db, errB := s.Bytes(ctx, "cat-file", "blob", b)
	return errA == nil && errB == nil && sameXML(plainXML(da), plainXML(db))
}

// sameXML compares two XML files without the indentation and the order of
// the elements inside their parent, which is how the platform writes a .cf
// (the types of an attribute, the objects of a role). A value that went to
// another parent, a right to another object, is a difference. A file that
// cannot be read is the same as none.
func sameXML(a, b []byte) bool {
	ca, errA := canonical(a)
	cb, errB := canonical(b)
	return errA == nil && errB == nil && ca == cb
}

// canonical is the XML with the elements of every parent sorted and the
// blanks between them dropped.
func canonical(data []byte) (string, error) {
	type element struct {
		open     string
		text     strings.Builder
		children []string
	}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	stack := []*element{{}}
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			if len(stack[0].children) != 1 || strings.TrimSpace(stack[0].text.String()) != "" {
				return "", errors.New("not an XML document")
			}
			return stack[0].children[0], nil
		}
		if err != nil {
			return "", err
		}
		top := stack[len(stack)-1]
		switch t := token.(type) {
		case xml.StartElement:
			stack = append(stack, &element{open: fmt.Sprintf("%q", t.Attr) + t.Name.Space + " " + t.Name.Local})
		case xml.CharData:
			top.text.Write(t)
		case xml.EndElement:
			text := top.text.String()
			if len(top.children) > 0 {
				text = strings.TrimSpace(text)
			}
			slices.Sort(top.children)
			stack = stack[:len(stack)-1]
			parent := stack[len(stack)-1]
			parent.children = append(parent.children,
				fmt.Sprintf("<%s %q %s>", top.open, text, strings.Join(top.children, "")))
		}
	}
}

// silent are the lines 8.3.27 writes or leaves out for the same thing: no
// types of extra dimensions of a predefined account, the default font of a
// title, and the reference of a dynamic list named twice, ~List.Ссылка
// beside List.Ref.
var silent = regexp.MustCompile(`(?m)^[ \t]*(?:<ExtDimensionTypes/>|<TitleFont kind="AutoFont"/>|` +
	`<Field>~[^.<]+\.Ссылка</Field>)\r?\n`)

// sameRows are equal rows of a spreadsheet written as one: from index to
// indexTo.
var sameRows = regexp.MustCompile(`(<rowsItem>\s*<index>)(\d+)(</index>\s*)<indexTo>(\d+)</indexTo>\s*((?s:.*?)</rowsItem>)`)

// plainXML is the text without the silent lines and with every row of a
// spreadsheet on its own.
func plainXML(data []byte) []byte {
	data = silent.ReplaceAll(data, nil)
	return sameRows.ReplaceAllFunc(data, func(item []byte) []byte {
		m := sameRows.FindSubmatch(item)
		from, errA := strconv.Atoi(string(m[2]))
		to, errB := strconv.Atoi(string(m[4]))
		if errA != nil || errB != nil || to-from > 1<<16 {
			return item
		}
		var rows [][]byte
		for n := from; n <= to; n++ {
			rows = append(rows, fmt.Appendf(nil, "%s%d%s%s", m[1], n, m[3], m[5]))
		}
		return bytes.Join(rows, []byte("\n"))
	})
}

// OlderVersion is the commit of HEAD's history whose version of path is
// blob, described; "" when git never had it. A base or a .cf with such a
// version lost an edit (an old .cf over it); one git never had is a new
// edit, made past git.
func OlderVersion(ctx context.Context, s *git.Repo, path, blob string) (string, error) {
	if blob == "" {
		return "", nil
	}
	revs, err := s.Lines(ctx, "rev-list", "HEAD", "--", path)
	if err != nil {
		return "", err
	}
	for _, rev := range revs {
		b, err := s.Run(ctx, "rev-parse", "-q", "--verify", rev+":"+path)
		if err == nil && strings.TrimSpace(b) == blob {
			return s.Describe(ctx, rev)
		}
	}
	return "", nil
}

// WriteTree adds the snapshot's whole tree to its index, ConfigDumpInfo.xml
// left out, and returns the tree object of it.
func WriteTree(ctx context.Context, s *git.Repo) (string, error) {
	if _, err := s.Run(ctx, "add", "-A", "--", ".", ":(exclude)"+dumpInfoName); err != nil {
		return "", err
	}
	out, err := s.Run(ctx, "write-tree")
	return strings.TrimSpace(out), err
}

// DumpToFiles are the Designer options that dump the configuration into
// dir: only the objects changed since the last dump (update) when dir
// holds one.
func DumpToFiles(dir string) (opts []string, update bool) {
	opts = []string{"/DumpConfigToFiles", dir, "-Format", "Hierarchical"}
	if _, err := os.Stat(filepath.Join(dir, dumpInfoName)); err == nil {
		return append(opts, "-update", "-force"), true
	}
	return opts, false
}
