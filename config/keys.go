// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// UnknownKey is a key of a settings file one does not know: a misspelled
// one is not read, and what it was to say is not in effect.
type UnknownKey struct {
	Path  string   // bases.shop.rol
	Line  int      // in the file
	Known []string // the keys there are in its place
}

func (k UnknownKey) Error() string {
	return fmt.Sprintf("неизвестный ключ %s (строка %d); есть: %s", k.Path, k.Line, strings.Join(k.Known, ", "))
}

// UnknownKeys are the keys in the text of a settings file that Config does
// not have, in the order of the file. The case of a key does not matter, as
// it does not when the file is read. A text that is not YAML has none: its
// reader says what is wrong with it.
func UnknownKeys(data []byte) []UnknownKey {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	return unknownIn(doc.Content[0], reflect.TypeFor[Config](), "")
}

func unknownIn(n *yaml.Node, t reflect.Type, path string) []UnknownKey {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if n.Kind != yaml.MappingNode || t.Kind() != reflect.Struct && t.Kind() != reflect.Map {
		return nil
	}
	var found []UnknownKey
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.Tag == "!!merge" { // <<: *common
			found = append(found, unknownIn(value, t, path)...)
			continue
		}
		at := strings.TrimPrefix(path+"."+key.Value, ".")
		if t.Kind() == reflect.Map {
			found = append(found, unknownIn(value, t.Elem(), at)...)
			continue
		}
		fields := keysOf(t)
		if f, ok := fields[strings.ToLower(key.Value)]; ok {
			found = append(found, unknownIn(value, f, at)...)
			continue
		}
		k := UnknownKey{Path: at, Line: key.Line}
		for name := range fields {
			k.Known = append(k.Known, name)
		}
		slices.Sort(k.Known)
		found = append(found, k)
	}
	return found
}

// keysOf are the keys a struct of the settings is read from, with their
// types.
func keysOf(t reflect.Type) map[string]reflect.Type {
	keys := map[string]reflect.Type{}
	for f := range t.Fields() {
		if name := f.Tag.Get("mapstructure"); name != "" && name != "-" {
			keys[name] = f.Type
		}
	}
	return keys
}

// View is the configuration under the keys of the file, as one config view
// shows it: it may go back into the file. Of the bases, the projects and the
// agents only what is set is there.
func (c *Config) View() map[string]any {
	view := viewOf(reflect.ValueOf(c).Elem(), true).(map[string]any)
	for key, v := range map[string]time.Duration{
		"timeout": c.Timeout, "agent-wait": c.AgentWait, "tab-wait": c.TabWait,
		"link-wait": c.LinkWait,
	} {
		view[key] = v.String()
	}
	return view
}

func viewOf(v reflect.Value, empty bool) any {
	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	out := map[string]any{}
	switch v.Kind() {
	case reflect.Struct:
		for f, value := range v.Fields() {
			name := f.Tag.Get("mapstructure")
			if name == "" || name == "-" || value.IsZero() && !empty {
				continue
			}
			out[name] = viewOf(value, false)
		}
	case reflect.Map:
		for key, value := range v.Seq2() {
			out[key.String()] = viewOf(value, false)
		}
	default:
		return v.Interface()
	}
	return out
}
