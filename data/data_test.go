// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/config"
)

// What can be tested without an infobase is tested here: the conversions
// whose mistakes would be silent (a kopeck lost, a date a day off). The COM
// calls themselves need a connector and a base: they are checked by hand on
// a copy of a local base.

func dec(neg bool, scale byte, hi uint32, lo uint64) [16]byte {
	var b [16]byte
	b[2] = scale
	if neg {
		b[3] = 0x80
	}
	binary.LittleEndian.PutUint32(b[4:8], hi)
	binary.LittleEndian.PutUint64(b[8:16], lo)
	return b
}

func TestDecimalString(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   [16]byte
		want string
	}{
		{"zero", dec(false, 0, 0, 0), "0"},
		{"whole", dec(false, 0, 0, 42), "42"},
		{"negative", dec(true, 0, 0, 42), "-42"},
		{"kopecks", dec(false, 2, 0, 12345), "123.45"},
		{"trailing zero", dec(false, 2, 0, 12350), "123.5"},
		{"whole with scale", dec(false, 2, 0, 12300), "123"},
		{"leading zeros", dec(false, 3, 0, 5), "0.005"},
		{"negative fraction", dec(true, 2, 0, 5), "-0.05"},
		{"negative zero", dec(true, 2, 0, 0), "0"},
		{"high word", dec(false, 0, 1, 1), "18446744073709551617"}, // 2^64 + 1
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := decimalString(tt.in); string(got) != tt.want {
				t.Errorf("decimalString(%v) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

func TestOLEDate(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   float64
		want any
	}{
		{"day zero", 0, "1899-12-30T00:00:00"},
		{"noon", 46340.5, "2026-11-14T12:00:00"},
		{"seconds", 46340 + (10*3600+11*60+12)/86400.0, "2026-11-14T10:11:12"},
		// Before day zero the fraction still counts forward from midnight.
		{"before day zero", -1.25, "1899-12-29T06:00:00"},
		// 1C's empty date arrives as 0100-01-01, the OLE minimum; the
		// connector never sends anything earlier, but nil either way.
		{"empty date", -657434, nil},
		{"before the minimum", -693593, nil},
		{"after the minimum", -657433, "0100-01-02T00:00:00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := oleDate(tt.in); got != tt.want {
				t.Errorf("oleDate(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestBinaryValue(t *testing.T) {
	for _, tt := range []struct {
		name, b64, want string
	}{
		// "\xef\xbb\xbf{\"a\":1}" — JSON behind a byte order mark, as 1C
		// writes it, split over lines the way Base64String splits it.
		{"json", "77u/eyJh\r\nIjoxfQ==", `{"a":1}`},
		{"text", "0J/RgNC40LLQtdGC", `"Привет"`},
		// "123" is valid JSON, but text: only an object or an array is
		// taken for JSON, as the MCP extension does.
		{"digits", "MTIz", `"123"`},
		{"not utf-8", "//79", `{"base64":"//79"}`},
		// A NUL byte is valid UTF-8, but not text.
		{"nul", "YQBi", `{"base64":"YQBi"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v, err := binaryValue(tt.b64)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := json.Marshal(v); string(got) != tt.want {
				t.Errorf("binaryValue(%q) = %s, want %s", tt.b64, got, tt.want)
			}
		})
	}
	t.Run("broken", func(t *testing.T) {
		if _, err := binaryValue("not base64!"); err == nil {
			t.Error("no error")
		}
	})
}

func TestNumber(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   float64
		want any
	}{
		{"whole", 42, int32(42)},
		{"fraction", 1.5, 1.5},
		{"past int32", 1e12, 1e12}, // a float: it does not fit int32
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := number(tt.in); got != tt.want {
				t.Errorf("number(%v) = %#v, want %#v", tt.in, got, tt.want)
			}
		})
	}
}

func TestConnString(t *testing.T) {
	for _, tt := range []struct {
		name                            string
		file, server, ref, user, passwd string
		want                            string // "" for an error
	}{
		{"file", `C:\Bases\shop`, "", "", "Админ", `p"w`, `File="C:\Bases\shop";Usr="Админ";Pwd="p""w";`},
		{"server", "", "srv", "shop", "", "", `Srvr="srv";Ref="shop";`},
		{"nothing", "", "", "", "", "", ""},
		{"both", "f", "srv", "shop", "", "", ""},
		{"server without ref", "", "srv", "", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ConnString(tt.file, tt.server, tt.ref, tt.user, tt.passwd)
			if tt.want == "" {
				if err == nil {
					t.Errorf("no error, got %s", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("ConnString = %s, %v; want %s", got, err, tt.want)
			}
		})
	}
}

func TestMaskPassword(t *testing.T) {
	for _, tt := range []struct {
		name, in, want string
	}{
		{"quoted", `File="x";Usr="u";Pwd="se""cret";`, `File="x";Usr="u";Pwd="***";`},
		{"bare", `Srvr=s;Ref=r;pwd=secret;Usr=u`, `Srvr=s;Ref=r;pwd="***";Usr=u`},
		{"none", `File="x";`, `File="x";`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := maskPassword(tt.in); got != tt.want {
				t.Errorf("maskPassword(%s) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

func TestKind(t *testing.T) {
	for _, tt := range []struct {
		in, want string // want "" for not found
	}{
		{"Catalogs", "Catalogs"},
		{"catalog", "Catalogs"},
		{"Справочники", "Catalogs"},
		{"справочник", "Catalogs"},
		{"РегистрыСведений", "InformationRegisters"},
		{"Отчёты", "Reports"},
		{"httpservices", "HTTPServices"},
		{"WebСервисы", "WebServices"},
		{"Bogus", ""},
	} {
		t.Run(tt.in, func(t *testing.T) {
			got, err := Kind(tt.in)
			if tt.want == "" {
				if !errors.Is(err, config.ErrNotFound) {
					t.Errorf("Kind = %q, %v; want config.ErrNotFound", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Kind = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	if len(Kinds()) != len(kinds) {
		t.Errorf("Kinds() lists %d of %d", len(Kinds()), len(kinds))
	}
}

func TestFolder(t *testing.T) {
	for _, k := range kinds {
		for _, in := range []string{k.name, k.ru, k.one, k.oneRu} {
			if got := Folder(in); got != k.name {
				t.Errorf("Folder(%s) = %s, want %s", in, got, k.name)
			}
		}
	}
	for in, want := range map[string]string{
		"FilterCriterion":  "FilterCriteria",
		"Language":         "Languages",
		"Subsystem":        "Subsystems",
		"CommonAttribute":  "CommonAttributes",
		"SessionParameter": "SessionParameters",
	} {
		if got := Folder(in); got != want {
			t.Errorf("Folder(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestUnknownName(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"no such member", &comError{"Ф", ole.NewError(0x80020006)}, true},
		{"exception in 1C", &comError{"Ф", ole.NewError(0x80020009)}, false},
		{"not COM", errors.New("бум"), false},
		{"nil", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := unknownName(tt.err); got != tt.want {
				t.Errorf("unknownName(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestCheckNames(t *testing.T) {
	ok := map[string]any{"Файл": 1, "_x": 1, "Объекты2": 1, "Code": 1}
	if err := CheckNames(ok); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"", "2x", "А Б", "А.Б", "А-Б", "А=Б"} {
		if err := CheckNames(map[string]any{bad: 1}); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
