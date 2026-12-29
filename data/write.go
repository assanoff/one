// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/com"
)

// WriteRequest changes or creates one object. What the object may become is
// up to the 1C user's rights, which the platform checks on every write.
type WriteRequest struct {
	Ref          *Ref                        `json:"ref,omitempty" jsonschema:"the object to change, as a query returns it; omit it to create one"`
	Create       string                      `json:"create,omitempty" jsonschema:"the metadata object to create one of: Справочник.Name or Документ.Name (Catalog.Name, Document.Name)"`
	Set          map[string]any              `json:"set,omitempty" jsonschema:"attributes to set: name -> value, values as in query parameters"`
	Tables       map[string][]map[string]any `json:"tables,omitempty" jsonschema:"tabular sections to replace whole: name -> rows of attribute -> value"`
	Mode         string                      `json:"mode,omitempty" jsonschema:"write (the default), post or unpost; the last two are for documents"`
	DeletionMark *bool                       `json:"deletion_mark,omitempty" jsonschema:"set or clear the deletion mark after writing"`
	Load         bool                        `json:"load,omitempty" jsonschema:"write with DataExchange.Load: no BeforeWrite/OnWrite handlers, no event subscriptions"`
}

// WriteResult names the object written.
type WriteResult struct {
	Ref     Ref  `json:"ref"`
	Created bool `json:"created"`
}

// creators are the managers that can make a new object, and how.
var creators = []struct{ kind, method string }{
	{"Catalogs", "CreateItem"},
	{"Documents", "CreateDocument"},
	{"ChartsOfCharacteristicTypes", "CreateItem"},
	{"ChartsOfAccounts", "CreateAccount"},
	{"ExchangePlans", "CreateNode"},
	{"BusinessProcesses", "CreateBusinessProcess"},
	{"Tasks", "CreateTask"},
}

// Write changes the object in.Ref or creates one of in.Create: sets its
// attributes, replaces its tabular sections whole, then writes, posts or
// unposts it and sets the deletion mark. With in.Load the object's own
// handlers and event subscriptions do not run: that is how to fix data
// without setting off an integration.
func (c *Conn) Write(ctx context.Context, in WriteRequest) (*WriteResult, error) {
	var out *WriteResult
	what := in.Create
	if in.Ref != nil {
		what = in.Ref.Type + " " + in.Ref.ID
	}
	err := c.do(ctx, call{"запись", []any{"объект", what}}, func(s *session) (err error) {
		out, err = s.write(in)
		return err
	})
	return out, err
}

func (s *session) write(in WriteRequest) (*WriteResult, error) {
	if (in.Ref == nil) == (in.Create == "") {
		return nil, errors.New(`нужно одно из двух: "ref", чтобы изменить объект, или "create", чтобы создать`)
	}
	var own owned
	defer own.release()

	var obj *ole.IDispatch
	var err error
	if in.Ref != nil {
		obj, err = s.objectOf(*in.Ref, &own)
	} else {
		obj, err = s.create(in.Create)
	}
	if err != nil {
		return nil, err
	}
	own.add(obj)

	if in.Load {
		dx, err := getObj(obj, "DataExchange")
		if err != nil {
			return nil, err
		}
		own.add(dx)
		if err := com.Put(dx, "Load", true); err != nil {
			return nil, err
		}
	}
	if err := s.setAll(obj, in.Set, &own); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(in.Tables)) {
		if err := s.fillTable(obj, name, in.Tables[name], &own); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if err := s.save(obj, in.Mode, &own); err != nil {
		return nil, err
	}
	if in.DeletionMark != nil {
		if _, err := callStr(obj, "SetDeletionMark", *in.DeletionMark); err != nil {
			return nil, err
		}
	}

	ref, err := getObj(obj, "Ref")
	if err != nil {
		return nil, err
	}
	own.add(ref)
	typ, err := s.xmlType(ref)
	if err != nil {
		return nil, err
	}
	r, err := s.ref(ref, typ)
	return &WriteResult{Ref: r, Created: in.Ref == nil}, err
}

// objectOf opens the object a reference points at.
func (s *session) objectOf(r Ref, own *owned) (*ole.IDispatch, error) {
	p, err := s.param(map[string]any{"type": r.Type, "id": r.ID}, own)
	if err != nil {
		return nil, err
	}
	ref, ok := p.(*ole.IDispatch)
	if !ok {
		return nil, fmt.Errorf("%s %s не ссылка", r.Type, r.ID)
	}
	obj, err := callObj(ref, "GetObject")
	if err != nil {
		return nil, fmt.Errorf("%s %s: нет такого объекта (%w)", r.Type, r.ID, err)
	}
	return obj, nil
}

// create makes a new, unwritten object of the named metadata object.
func (s *session) create(fullName string) (*ole.IDispatch, error) {
	target, err := s.findMetadata(fullName)
	if err != nil {
		return nil, err
	}
	defer target.Release()
	name, err := getStr(target, "Name")
	if err != nil {
		return nil, err
	}
	md, err := getObj(s.conn, "Metadata")
	if err != nil {
		return nil, err
	}
	defer md.Release()

	for _, c := range creators {
		ok, err := contains(md, c.kind, target)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		managers, err := getObj(s.conn, c.kind)
		if err != nil {
			return nil, err
		}
		defer managers.Release()
		mgr, err := getObj(managers, name)
		if err != nil {
			return nil, err
		}
		defer mgr.Release()
		return callObj(mgr, c.method)
	}
	return nil, fmt.Errorf("%s: объекты этого вида создавать нельзя", fullName)
}

func contains(md *ole.IDispatch, kind string, target *ole.IDispatch) (bool, error) {
	coll, err := getObj(md, kind)
	if err != nil {
		return false, err
	}
	defer coll.Release()
	return callBool(coll, "Contains", target)
}

func (s *session) setAll(obj *ole.IDispatch, values map[string]any, own *owned) error {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		p, err := s.param(values[name], own)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := com.Put(obj, name, p); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) fillTable(obj *ole.IDispatch, name string, rows []map[string]any, own *owned) error {
	ts, err := getObj(obj, name)
	if err != nil {
		return err
	}
	own.add(ts)
	if _, err := callStr(ts, "Clear"); err != nil {
		return err
	}
	for i, values := range rows {
		row, err := callObj(ts, "Add")
		if err != nil {
			return err
		}
		own.add(row)
		if err := s.setAll(row, values, own); err != nil {
			return fmt.Errorf("строка %d: %w", i+1, err)
		}
	}
	return nil
}

func (s *session) save(obj *ole.IDispatch, mode string, own *owned) error {
	var wm string
	switch mode {
	case "", "write":
		_, err := callStr(obj, "Write")
		return err
	case "post":
		wm = "Posting"
	case "unpost":
		wm = "UndoPosting"
	default:
		return fmt.Errorf("режим %q: нужен write, post или unpost", mode)
	}
	modes, err := getObj(s.conn, "DocumentWriteMode")
	if err != nil {
		return err
	}
	own.add(modes)
	v, err := getObj(modes, wm)
	if err != nil {
		return err
	}
	own.add(v)
	_, err = callStr(obj, "Write", v)
	return err
}
