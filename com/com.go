// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

// Package com calls the objects of the platform's COM connector: thin
// wrappers over go-ole for the two packages that work through it, data (the
// data of a base) and cluster (its sessions and the lock).
//
// The objects belong to the thread that made them: a caller locks its
// goroutine to one with runtime.LockOSThread, enters COM there with Init and
// leaves it with ole.CoUninitialize. Every VARIANT a call returns holds a
// reference for the caller: a value is freed with Clear, an object with
// Release.
package com

import (
	"errors"
	"fmt"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

// ProgID is the connector one talks to.
const ProgID = "V83.COMConnector"

// Init enters a single-threaded apartment. S_FALSE, COM was already
// initialized on this thread, is no error, and still wants its
// CoUninitialize.
func Init() error {
	err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if oe, ok := errors.AsType[*ole.OleError](err); ok && oe.Code() == 1 {
		return nil
	}
	return err
}

// Connector makes the connector's object: of the platform version whose
// comcntr.dll is registered.
func Connector() (*ole.IDispatch, error) {
	unk, err := oleutil.CreateObject(ProgID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w; возможно, COM-коннектор не зарегистрирован, проверьте: one platform com", ProgID, err)
	}
	defer unk.Release()
	d, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ProgID, err)
	}
	return d, nil
}

// Error is a failed COM call with 1C's own message: the platform puts the
// text of its exception into the description, and "Exception occurred" says
// nothing.
type Error struct {
	Name string // the method or the property
	Err  error
}

func (e *Error) Error() string {
	return e.Name + ": " + e.Text()
}

// Text is the message without the name.
func (e *Error) Text() string {
	if oe, ok := errors.AsType[*ole.OleError](e.Err); ok && oe.Description() != "" {
		return oe.Description()
	}
	return e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// UnknownName reports whether a call failed because the object has no such
// property or method: DISP_E_UNKNOWNNAME, not an exception inside 1C.
func UnknownName(err error) bool {
	const dispEUnknownName = 0x80020006
	oe, ok := errors.AsType[*ole.OleError](err)
	return ok && uint32(oe.Code()) == dispEUnknownName
}

// Call calls the method name of d.
func Call(d *ole.IDispatch, name string, args ...any) (*ole.VARIANT, error) {
	v, err := oleutil.CallMethod(d, name, args...)
	if err != nil {
		return nil, &Error{name, err}
	}
	return v, nil
}

// Get reads the property name of d.
func Get(d *ole.IDispatch, name string) (*ole.VARIANT, error) {
	v, err := oleutil.GetProperty(d, name)
	if err != nil {
		return nil, &Error{name, err}
	}
	return v, nil
}

// Put writes the property name of d.
func Put(d *ole.IDispatch, name string, value any) error {
	v, err := oleutil.PutProperty(d, name, value)
	if err != nil {
		return &Error{name, err}
	}
	return v.Clear()
}

// Object takes the object out of v, which must hold one. The caller
// releases it.
func Object(v *ole.VARIANT, name string) (*ole.IDispatch, error) {
	if v.VT != ole.VT_DISPATCH {
		v.Clear() //nolint:errcheck // releasing a reference
		return nil, fmt.Errorf("%s: получено %v, а не объект", name, v.VT)
	}
	return v.ToIDispatch(), nil
}
