// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	ole "github.com/go-ole/go-ole"
)

// bom is the UTF-8 byte order mark, spelled out because Go source may not
// carry one literally.
const bom = "\xef\xbb\xbf"

// maxDepth stops the conversion of collections nested in each other, as
// the MCP extension does.
const maxDepth = 32

// Ref is a reference — a catalog item, a document, an enum value. ID is what
// XMLString gives for it (a UUID, or an enum value's name) and XMLValue turns
// back into the same reference, so a Ref read from one query can be passed as
// a parameter to the next unchanged.
type Ref struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Text string `json:"text"` // always there, as the MCP extension gives it
}

// value converts what 1C returned into something JSON can carry. It borrows
// v; the caller still clears it.
func (s *session) value(v *ole.VARIANT) (any, error) {
	return s.valueAt(v, 0)
}

func (s *session) valueAt(v *ole.VARIANT, depth int) (any, error) {
	switch v.VT {
	case ole.VT_EMPTY, ole.VT_NULL:
		return nil, nil
	case ole.VT_DECIMAL:
		return decimal(v), nil
	case ole.VT_DATE:
		return oleDate(math.Float64frombits(uint64(v.Val))), nil
	case ole.VT_DISPATCH:
		return s.object(v.ToIDispatch(), depth)
	}
	if x := v.Value(); x != nil {
		return x, nil
	}
	return nil, fmt.Errorf("значение типа VARIANT %v", v.VT)
}

// object converts a 1C object. Its XML type decides how: a value storage is
// opened, binary data is read as text when it is text, references and enum
// values — system ones such as ВидДвиженияНакопления too — become a Ref,
// collections are converted item by item, and anything else is serialized.
func (s *session) object(d *ole.IDispatch, depth int) (any, error) {
	typ, err := s.xmlType(d)
	if err != nil {
		return nil, err
	}
	switch typ {
	case "":
	case "ValueStorage":
		v, err := call(d, "Get")
		if err != nil {
			return nil, err
		}
		defer v.Clear() //nolint:errcheck // releasing a reference
		return s.valueAt(v, depth+1)
	case "base64Binary":
		b64, err := callStr(s.conn, "Base64String", d)
		if err != nil {
			return nil, err
		}
		return binaryValue(b64)
	case "UUID":
		return callStr(s.conn, "XMLString", d)
	case "Type", "TypeDescription":
		return callStr(s.conn, "String", d)
	default:
		// What has a simple XML form and is none of the above is a value
		// of an enumeration: XMLValue takes the same {type, id} back.
		return s.ref(d, typ)
	}
	if typ, err = s.xdtoType(d); err != nil {
		return nil, err
	}
	if typ == "Type" || typ == "TypeDescription" {
		return callStr(s.conn, "String", d)
	}
	if depth < maxDepth {
		if v, ok, err := s.collection(d, typ, depth+1); ok || err != nil {
			return v, err
		}
	}
	return s.serialize(d)
}

// xmlType is the name of the value's XML type ("CatalogRef.Items",
// "ValueStorage", "AccumulationRecordType") when it has a simple XML form,
// else "".
func (s *session) xmlType(d *ole.IDispatch) (string, error) {
	return typeNameOf(s.conn, d)
}

// xdtoType is the name of the XML type the XDTO serializer writes the value
// as ("Structure", "ValueTable"), or "": it knows the types that have no
// simple XML form.
func (s *session) xdtoType(d *ole.IDispatch) (string, error) {
	ser, err := getObj(s.conn, "XDTOSerializer")
	if err != nil {
		return "", err
	}
	defer ser.Release()
	return typeNameOf(ser, d)
}

// typeNameOf asks from.XMLTypeOf(d) for the name of d's XML type.
func typeNameOf(from, d *ole.IDispatch) (string, error) {
	v, err := call(from, "XMLTypeOf", d)
	if err != nil {
		return "", err
	}
	if v.VT != ole.VT_DISPATCH {
		v.Clear() //nolint:errcheck // releasing a reference
		return "", nil
	}
	t := v.ToIDispatch()
	defer t.Release()
	return getStr(t, "TypeName")
}

func (s *session) ref(d *ole.IDispatch, typ string) (Ref, error) {
	id, err := callStr(s.conn, "XMLString", d)
	if err != nil {
		return Ref{}, err
	}
	text, err := callStr(s.conn, "String", d)
	if err != nil {
		return Ref{}, err
	}
	return Ref{Type: typ, ID: id, Text: text}, nil
}

// collection converts an array, a structure, a map or a value table item by
// item, so that a reference or a date inside is what it is in a column. ok
// is false for anything else.
func (s *session) collection(d *ole.IDispatch, typ string, depth int) (v any, ok bool, err error) {
	switch typ {
	case "Array", "FixedArray":
		v, err = s.array(d, depth)
	case "Structure", "FixedStructure", "Map", "FixedMap":
		v, err = s.pairs(d, depth)
	case "ValueTable":
		v, err = s.table(d, depth)
	default:
		return nil, false, nil
	}
	return v, true, err
}

func (s *session) array(d *ole.IDispatch, depth int) ([]any, error) {
	n, err := callInt(d, "Count")
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, n)
	for i := range n {
		item, err := s.item(d, depth, "Get", i)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		out = append(out, item)
	}
	return out, nil
}

// item converts what d.method(args) returns.
func (s *session) item(d *ole.IDispatch, depth int, method string, args ...any) (any, error) {
	v, err := call(d, method, args...)
	if err != nil {
		return nil, err
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	return s.valueAt(v, depth)
}

// pairs converts a structure or a map. A key that is not a string — a map
// may be keyed by a reference — becomes its JSON.
func (s *session) pairs(d *ole.IDispatch, depth int) (map[string]any, error) {
	out := map[string]any{}
	err := each(d, "KeyAndValue", func(kv *ole.VARIANT) error {
		if kv.VT != ole.VT_DISPATCH {
			return fmt.Errorf("KeyAndValue: получено %v, а не объект", kv.VT)
		}
		pair := kv.ToIDispatch() // borrowed: each clears kv
		key, err := s.prop(pair, "Key", depth)
		if err != nil {
			return err
		}
		k, isString := key.(string)
		if !isString {
			b, err := json.Marshal(key)
			if err != nil {
				return err
			}
			k = string(b)
		}
		out[k], err = s.prop(pair, "Value", depth)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		return nil
	})
	return out, err
}

func (s *session) prop(d *ole.IDispatch, name string, depth int) (any, error) {
	v, err := get(d, name)
	if err != nil {
		return nil, err
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	return s.valueAt(v, depth)
}

// table converts a value table into rows of column → value.
func (s *session) table(d *ole.IDispatch, depth int) ([]map[string]any, error) {
	var own owned
	defer own.release()
	cols, err := getObj(d, "Columns")
	if err != nil {
		return nil, err
	}
	own.add(cols)
	names, err := columnNames(cols)
	if err != nil {
		return nil, err
	}
	n, err := callInt(d, "Count")
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, n)
	for i := range n {
		row, err := callObj(d, "Get", i)
		if err != nil {
			return nil, err
		}
		r := make(map[string]any, len(names))
		for j, name := range names {
			if r[name], err = s.item(row, depth, "Get", j); err != nil {
				row.Release()
				return nil, fmt.Errorf("строка %d, %s: %w", i+1, name, err)
			}
		}
		row.Release()
		out = append(out, r)
	}
	return out, nil
}

// columnNames are the names of the columns of a query result or a value
// table.
func columnNames(cols *ole.IDispatch) ([]string, error) {
	n, err := callInt(cols, "Count")
	if err != nil {
		return nil, err
	}
	names := make([]string, n)
	for i := range n {
		col, err := callObj(cols, "Get", i)
		if err != nil {
			return nil, err
		}
		names[i], err = getStr(col, "Name")
		col.Release()
		if err != nil {
			return nil, err
		}
	}
	return names, nil
}

// serialize writes an object the way 1C itself would: JSON where 1C can,
// XDTO XML for what JSON cannot hold (a data composition schema), the
// internal string format next, and the presentation as the last resort.
func (s *session) serialize(d *ole.IDispatch) (any, error) {
	if js, err := s.writeJSON(d); err == nil && json.Valid([]byte(js)) {
		return json.RawMessage(js), nil
	}
	if xml, err := s.writeXML(d); err == nil {
		return map[string]string{"xml": xml}, nil
	}
	if internal, err := callStr(s.conn, "ValueToStringInternal", d); err == nil {
		return map[string]string{"internal": internal}, nil
	}
	return callStr(s.conn, "String", d)
}

func (s *session) writeJSON(d *ole.IDispatch) (string, error) {
	w, err := s.newObject("JSONWriter")
	if err != nil {
		return "", err
	}
	defer w.Release()
	if _, err := callStr(w, "SetString"); err != nil {
		return "", err
	}
	if _, err := callStr(s.conn, "WriteJSON", w, d); err != nil {
		return "", err
	}
	return callStr(w, "Close")
}

func (s *session) writeXML(d *ole.IDispatch) (string, error) {
	w, err := s.newObject("XMLWriter")
	if err != nil {
		return "", err
	}
	defer w.Release()
	ser, err := getObj(s.conn, "XDTOSerializer")
	if err != nil {
		return "", err
	}
	defer ser.Release()
	if _, err := callStr(w, "SetString"); err != nil {
		return "", err
	}
	if _, err := callStr(ser, "WriteXML", w, d); err != nil {
		return "", err
	}
	return callStr(w, "Close")
}

// binaryValue shows binary data as what it most likely is. 1C keeps a
// message body as binary data more often than as a string, and base64 of a
// JSON document is no use to anyone reading it.
func binaryValue(b64 string) (any, error) {
	clean := strings.NewReplacer("\r", "", "\n", "").Replace(b64)
	raw, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("двоичные данные: %w", err)
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return map[string]string{"base64": clean}, nil
	}
	text := bytes.TrimPrefix(raw, []byte(bom))
	if t := bytes.TrimLeft(text, " \t\r\n"); len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid(t) {
		return json.RawMessage(t), nil
	}
	return string(text), nil
}

// oleEpoch is day zero of an OLE automation date.
var oleEpoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

// oleMin is the earliest date an OLE date may hold.
var oleMin = time.Date(100, 1, 1, 0, 0, 0, 0, time.UTC)

// oleDate converts an OLE automation date: days since 1899-12-30, with the
// time of day as the fraction. Below zero the fraction still counts forward
// from midnight, which is why it is taken by its absolute value.
//
// 1C has no time zones and keeps whole seconds, so the result is formatted
// without a zone. Its empty date, 0001-01-01, crosses COM as 0100-01-01 —
// the earliest date an OLE date may hold — and becomes nil.
func oleDate(f float64) any {
	days := math.Trunc(f)
	secs := math.Round(math.Abs(f-days) * 86400)
	t := oleEpoch.AddDate(0, 0, int(days)).Add(time.Duration(secs) * time.Second)
	if !t.After(oleMin) {
		return nil
	}
	return t.Format("2006-01-02T15:04:05")
}

// decimal reads a VT_DECIMAL, which go-ole leaves unconverted. 1C hands its
// numbers over this way, and a float64 would round the kopecks of a large sum.
func decimal(v *ole.VARIANT) json.Number {
	raw := (*[16]byte)(unsafe.Pointer(v)) //nolint:gosec // DECIMAL overlays the VARIANT
	return decimalString(*raw)
}

// decimalString formats the 16 bytes of a DECIMAL: a reserved word (the
// VARIANT's type), the scale, the sign, then a 96-bit integer as the high 32
// bits followed by the low 64.
func decimalString(b [16]byte) json.Number {
	scale := int(b[2])
	n := new(big.Int).SetUint64(uint64(binary.LittleEndian.Uint32(b[4:8])))
	n.Lsh(n, 64)
	n.Or(n, new(big.Int).SetUint64(binary.LittleEndian.Uint64(b[8:16])))
	s := n.String()
	if scale > 0 {
		if len(s) <= scale {
			s = strings.Repeat("0", scale-len(s)+1) + s
		}
		s = s[:len(s)-scale] + "." + s[len(s)-scale:]
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if b[3]&0x80 != 0 && s != "0" {
		s = "-" + s
	}
	return json.Number(s)
}

// param turns a JSON value into a 1C value. What it creates on the way goes
// into own, for the caller to release once the call has run.
//
// Strings, numbers, booleans and null pass as they are; a list becomes an
// Array (for В (&Param)); an object {"type", "id"} goes through XMLValue,
// which covers references ({"type": "CatalogRef.Items", "id": <UUID>}),
// enum values and dates ({"type": "Date", "id": "2026-11-14T00:00:00"}).
func (s *session) param(v any, own *owned) (any, error) {
	switch x := v.(type) {
	case nil, bool, string:
		return x, nil
	case float64:
		return number(x), nil
	case json.Number:
		// yagni: through a float, so past 15 digits a number loses its tail;
		// 1C would take a string for a number only through Число().
		f, err := x.Float64()
		if err != nil {
			return nil, err
		}
		return number(f), nil
	case []any:
		arr, err := s.newObject("Array")
		if err != nil {
			return nil, err
		}
		own.add(arr)
		for _, item := range x {
			p, err := s.param(item, own)
			if err != nil {
				return nil, err
			}
			if _, err := callStr(arr, "Add", p); err != nil {
				return nil, err
			}
		}
		return arr, nil
	case map[string]any:
		typ, _ := x["type"].(string)
		id, _ := x["id"].(string)
		if typ == "" {
			return nil, errors.New(`значение-объект задаётся как {"type", "id"}, как ссылка в ответе`)
		}
		t, err := s.typeOf(typ)
		if err != nil {
			return nil, err
		}
		own.add(t)
		val, err := call(s.conn, "XMLValue", t, id)
		if err != nil {
			return nil, err
		}
		if val.VT == ole.VT_DISPATCH {
			return own.add(val.ToIDispatch()), nil
		}
		own.variants = append(own.variants, val)
		return val, nil
	}
	return nil, fmt.Errorf("значение типа %T", v)
}

// typeOf returns the 1C type named in either language ("Date", "Дата",
// "CatalogRef.Items"), or by the XML name of a system enumeration
// ("AccumulationMovementType" for ВидДвиженияНакопления), as a Ref carries
// it. The external connection has no global Type(), so a type is taken out
// of a one-type TypeDescription instead, and a system enumeration, which
// TypeDescription knows by another name, from FromXMLType.
func (s *session) typeOf(name string) (*ole.IDispatch, error) {
	if t, err := s.describedType(name); err == nil {
		return t, nil
	}
	v, err := call(s.conn, "FromXMLType", name, systemNS)
	if err == nil && v.VT == ole.VT_DISPATCH {
		return v.ToIDispatch(), nil
	}
	if err == nil {
		v.Clear() //nolint:errcheck // releasing a reference
	}
	return nil, fmt.Errorf("тип %q: нет такого типа", name)
}

// systemNS is the XML namespace of the platform's own enumerations.
const systemNS = "http://v8.1c.ru/data"

// describedType is the one type of TypeDescription(name).
func (s *session) describedType(name string) (*ole.IDispatch, error) {
	td, err := s.newObject("TypeDescription", name)
	if err != nil {
		return nil, err
	}
	defer td.Release()
	types, err := callObj(td, "Types")
	if err != nil {
		return nil, err
	}
	defer types.Release()
	if n, err := callInt(types, "Count"); err != nil || n == 0 {
		return nil, fmt.Errorf("тип %q: нет такого типа", name)
	}
	return callObj(types, "Get", 0)
}

// number passes a whole JSON number as an integer, which 1C stores exactly,
// and anything else as a float.
func number(f float64) any {
	if f == math.Trunc(f) && f >= math.MinInt32 && f <= math.MaxInt32 {
		return int32(f)
	}
	return f
}
