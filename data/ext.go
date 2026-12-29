// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package data

import (
	"context"

	ole "github.com/go-ole/go-ole"

	"github.com/assanoff/one/com"
)

// Extension is a configuration extension installed in a base.
type Extension struct {
	Name     string `json:"name"`
	Synonym  string `json:"synonym,omitempty"`
	Version  string `json:"version,omitempty"`
	Purpose  string `json:"purpose"`   // Исправление, Адаптация, Дополнение
	Active   bool   `json:"active"`    // its changes are in effect
	SafeMode string `json:"safe_mode"` // Да, Нет, or the name of a security profile
}

// Extensions lists the extensions of the base, as РасширенияКонфигурации
// gives them.
func (c *Conn) Extensions(ctx context.Context) ([]Extension, error) {
	out := []Extension{}
	err := c.do(ctx, call{what: "РасширенияКонфигурации.Получить"}, func(s *session) error {
		var own owned
		defer own.release()
		mgr, err := getObj(s.conn, "ConfigurationExtensions")
		if err != nil {
			return err
		}
		own.add(mgr)
		list, err := callObj(mgr, "Get")
		if err != nil {
			return err
		}
		own.add(list)
		return each(list, "ConfigurationExtensions.Get", func(v *ole.VARIANT) error {
			if v.VT != ole.VT_DISPATCH {
				return nil
			}
			e, err := s.extension(v.ToIDispatch())
			if err != nil {
				return err
			}
			out = append(out, e)
			return nil
		})
	})
	return out, err
}

// extension reads one ConfigurationExtension; it borrows d.
func (s *session) extension(d *ole.IDispatch) (Extension, error) {
	var e Extension
	var err error
	if e.Name, err = getStr(d, "Name"); err != nil {
		return e, err
	}
	if e.Synonym, err = getStr(d, "Synonym"); err != nil {
		return e, err
	}
	if e.Version, err = getStr(d, "Version"); err != nil {
		return e, err
	}
	if e.Purpose, err = s.presentation(d, "Purpose"); err != nil {
		return e, err
	}
	if e.SafeMode, err = s.presentation(d, "SafeMode"); err != nil {
		return e, err
	}
	active, err := com.Get(d, "Active")
	if err != nil {
		return e, err
	}
	e.Active, _ = active.Value().(bool)
	return e, active.Clear()
}

// presentation is a property of d as 1C's String() shows it: an enum value
// by its name, a boolean as Да or Нет.
func (s *session) presentation(d *ole.IDispatch, name string) (string, error) {
	v, err := com.Get(d, name)
	if err != nil {
		return "", err
	}
	defer v.Clear() //nolint:errcheck // releasing a reference
	return callStr(s.conn, "String", v)
}
