// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package ib

import (
	"errors"

	"golang.org/x/sys/windows"
)

// hold opens the base file so that nobody may open it for writing until
// release; reading stays possible. It fails with errInUse when the file is
// open for writing already: the platform opens it so in every session, the
// Designer's, a client's and a COM connection's.
func hold(file string) (release func(), err error) {
	h, err := open(file, windows.FILE_SHARE_READ)
	if err != nil {
		return nil, err
	}
	return func() { _ = windows.CloseHandle(h) }, nil
}

// inUse reports whether someone has the base file open.
func inUse(file string) (bool, error) {
	h, err := open(file, 0)
	if errors.Is(err, errInUse) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, windows.CloseHandle(h)
}

func open(file string, share uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, share, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return 0, errInUse
	}
	return h, err
}
