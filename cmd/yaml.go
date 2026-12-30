// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package cmd

import (
	"bytes"
	"cmp"
	"errors"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// editYAML is the text of a settings file as edit leaves it. The comments and
// the order of the keys stay; empty lines between them do not.
func editYAML(raw []byte, edit func(root *yaml.Node) error) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("не словарь YAML")
	}
	if err := edit(root); err != nil {
		return nil, err
	}
	keepComments(root)
	return encodeYAML(&doc)
}

func encodeYAML(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return out.Bytes(), enc.Close()
}

func textNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

// index is where the value of key is in the mapping m, -1 for nowhere.
func index(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i + 1
		}
	}
	return -1
}

// own puts a copy of what an alias, *name, stands for in its place: an edit
// there is not to change the other places, nor to lose what comes with it.
func own(v *yaml.Node) {
	if v.Kind != yaml.AliasNode {
		return
	}
	var copied func(n yaml.Node) *yaml.Node
	copied = func(n yaml.Node) *yaml.Node {
		n.Anchor, n.Content = "", slices.Clone(n.Content)
		for i, in := range n.Content {
			n.Content[i] = copied(*in)
		}
		return &n
	}
	*v = *copied(*v.Alias)
}

// mapping is the mapping under key in m, made if missing.
func mapping(m *yaml.Node, key string) *yaml.Node {
	i := index(m, key)
	if i < 0 {
		put(m, key, &yaml.Node{Kind: yaml.MappingNode})
		i = len(m.Content) - 1
	}
	v := m.Content[i]
	own(v)
	if v.Kind != yaml.MappingNode {
		*v = yaml.Node{Kind: yaml.MappingNode, LineComment: v.LineComment}
	}
	if len(v.Content) == 0 {
		v.Style = 0 // {} is written so for being empty
	}
	return v
}

// keepComments puts the comment of a line where the encoder writes it: after
// {} it belongs to the value, after the key of a mapping of many lines to the
// key; a mapping that has just become the other of the two would lose it.
func keepComments(n *yaml.Node) {
	for i := 0; n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		key, v := n.Content[i], n.Content[i+1]
		if v.Kind == yaml.MappingNode {
			at, from := key, v
			if len(v.Content) == 0 || v.Style&yaml.FlowStyle != 0 {
				at, from = v, key
			}
			at.LineComment, from.LineComment = cmp.Or(at.LineComment, from.LineComment), ""
		}
		keepComments(v)
	}
}

// put sets key of the mapping m, leaving the comments of the value before.
func put(m *yaml.Node, key string, value *yaml.Node) {
	if i := index(m, key); i >= 0 {
		was := m.Content[i]
		value.HeadComment, value.LineComment, value.FootComment = was.HeadComment, was.LineComment, was.FootComment
		*was = *value
		return
	}
	m.Content = append(m.Content, textNode(key), value)
}

// find follows path, bases.shop.role, from the mapping m to the mapping that
// has its last key, and gives that key, there or not. A name may have dots
// too, and nothing marks them: of the keys that are there the longest that
// fits is taken, a name not there yet ends at the first dot. add makes the
// mappings on the way.
func find(m *yaml.Node, path string, add bool) (*yaml.Node, string) {
	name, rest, deeper := strings.Cut(path, ".")
	for i := 0; i < len(m.Content); i += 2 {
		key := m.Content[i].Value
		if key == path {
			return m, path
		}
		if r, ok := strings.CutPrefix(path, key+"."); ok && len(key) >= len(name) {
			name, rest = key, r
		}
	}
	i := index(m, name)
	if deeper && i >= 0 {
		own(m.Content[i])
	}
	if !deeper || !add && (i < 0 || m.Content[i].Kind != yaml.MappingNode) {
		return m, path
	}
	return find(mapping(m, name), rest, add)
}
