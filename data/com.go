// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

// Thin wrappers over oleutil. Every VARIANT a call returns holds a reference
// for the caller: a value is freed with Clear, an object with Release, and
// these helpers do the one or hand over the other.

// session is the connection as seen from the COM thread, for one call.
type session struct {
	conn *ole.IDispatch
}

// comError is a failed COM call with 1C's own message: the platform puts
// the text of its exception into the description, and "Exception occurred"
// says nothing.
type comError struct {
	name string
	err  error
}

func (e *comError) Error() string {
	if oe, ok := errors.AsType[*ole.OleError](e.err); ok && oe.Description() != "" {
		return e.name + ": " + oe.Description()
	}
	return e.name + ": " + e.err.Error()
}

func (e *comError) Unwrap() error { return e.err }

func call(d *ole.IDispatch, name string, args ...any) (*ole.VARIANT, error) {
	v, err := oleutil.CallMethod(d, name, args...)
	if err != nil {
		return nil, &comError{name, err}
	}
	return v, nil
}

func get(d *ole.IDispatch, name string) (*ole.VARIANT, error) {
	v, err := oleutil.GetProperty(d, name)
	if err != nil {
		return nil, &comError{name, err}
	}
	return v, nil
}

func put(d *ole.IDispatch, name string, value any) error {
	v, err := oleutil.PutProperty(d, name, value)
	if err != nil {
		return &comError{name, err}
	}
	return v.Clear()
}

// object takes the object out of v, which must hold one. The caller
// releases it.
func object(v *ole.VARIANT, name string) (*ole.IDispatch, error) {
	if v.VT != ole.VT_DISPATCH {
		v.Clear() //nolint:errcheck // releasing a reference
		return nil, fmt.Errorf("%s: получено %v, а не объект", name, v.VT)
	}
	return v.ToIDispatch(), nil
}

func callObj(d *ole.IDispatch, name string, args ...any) (*ole.IDispatch, error) {
	v, err := call(d, name, args...)
	if err != nil {
		return nil, err
	}
	return object(v, name)
}

func getObj(d *ole.IDispatch, name string) (*ole.IDispatch, error) {
	v, err := get(d, name)
	if err != nil {
		return nil, err
	}
	return object(v, name)
}

// text returns what v holds as a string and clears it.
func text(v *ole.VARIANT) string {
	defer v.Clear() //nolint:errcheck // releasing a reference
	switch x := v.Value().(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		return fmt.Sprint(x)
	}
}

func callStr(d *ole.IDispatch, name string, args ...any) (string, error) {
	v, err := call(d, name, args...)
	if err != nil {
		return "", err
	}
	return text(v), nil
}

func getStr(d *ole.IDispatch, name string) (string, error) {
	v, err := get(d, name)
	if err != nil {
		return "", err
	}
	return text(v), nil
}

// optObj calls d.name(args), which may give no object: then nil.
func optObj(d *ole.IDispatch, name string, args ...any) (*ole.IDispatch, error) {
	v, err := call(d, name, args...)
	if err != nil {
		return nil, err
	}
	if v.VT != ole.VT_DISPATCH {
		v.Clear() //nolint:errcheck // releasing a reference
		return nil, nil
	}
	return v.ToIDispatch(), nil
}

// count is the number of objects in a 1C collection.
func count(coll *ole.IDispatch) (int, error) {
	v, err := call(coll, "Count")
	if err != nil {
		return 0, err
	}
	return integer(v, "Count")
}

// eachObject calls f with every object of a 1C collection, in order, and
// releases it after; the first error stops it.
func eachObject(coll *ole.IDispatch, f func(*ole.IDispatch) error) error {
	n, err := count(coll)
	if err != nil {
		return err
	}
	for i := range n {
		obj, err := callObj(coll, "Get", i)
		if err != nil {
			return err
		}
		err = f(obj)
		obj.Release()
		if err != nil {
			return err
		}
	}
	return nil
}

func getInt(d *ole.IDispatch, name string) (int, error) {
	v, err := get(d, name)
	if err != nil {
		return 0, err
	}
	return integer(v, name)
}

// integer reads a whole number out of v and clears it.
func integer(v *ole.VARIANT, name string) (int, error) {
	defer v.Clear() //nolint:errcheck // releasing a reference
	switch x := v.Value().(type) {
	case int32:
		return int(x), nil
	case int64:
		return int(x), nil
	case float64:
		return int(x), nil
	}
	if v.VT == ole.VT_DECIMAL {
		n, err := strconv.Atoi(string(decimal(v)))
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		return n, nil
	}
	return 0, fmt.Errorf("%s: получено %v, а не число", name, v.VT)
}

func callBool(d *ole.IDispatch, name string, args ...any) (bool, error) {
	v, err := call(d, name, args...)
	if err != nil {
		return false, err
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	b, ok := v.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%s: получено %v, а не булево", name, v.VT)
	}
	return b, nil
}

// owned collects what a call creates on the way, for one release at the end.
type owned struct {
	objects  []*ole.IDispatch
	variants []*ole.VARIANT
}

func (o *owned) add(d *ole.IDispatch) *ole.IDispatch {
	o.objects = append(o.objects, d)
	return d
}

func (o *owned) release() {
	for _, d := range slices.Backward(o.objects) {
		d.Release()
	}
	for _, v := range o.variants {
		v.Clear() //nolint:errcheck // releasing a reference
	}
	o.objects, o.variants = nil, nil
}

func (s *session) newObject(name string, args ...any) (*ole.IDispatch, error) {
	return callObj(s.conn, "NewObject", append([]any{name}, args...)...)
}

// each calls f for every item of a 1C collection, in its order, through the
// collection's enumerator: structures and maps have no other way to their
// items. 1C gives the enumerator by DISPID_NEWENUM only, not by the name
// _NewEnum that oleutil.ForEach asks for. f borrows the item.
func each(d *ole.IDispatch, name string, f func(*ole.VARIANT) error) error {
	v, err := d.Invoke(ole.DISPID_NEWENUM, ole.DISPATCH_METHOD|ole.DISPATCH_PROPERTYGET)
	if err != nil {
		return &comError{name, err}
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	enum, err := v.ToIUnknown().IEnumVARIANT(ole.IID_IEnumVariant)
	if err != nil {
		return &comError{name, err}
	}
	defer enum.Release()
	for {
		// At the end Next returns S_FALSE, which go-ole makes an error.
		item, n, err := enum.Next(1)
		if n == 0 {
			return nil
		}
		if err != nil {
			return &comError{name, err}
		}
		err = f(&item)
		item.Clear() //nolint:errcheck // releasing a reference
		if err != nil {
			return err
		}
	}
}
