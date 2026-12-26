// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package com

import (
	"errors"
	"testing"

	ole "github.com/go-ole/go-ole"
)

func TestUnknownName(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"no such member", &Error{"Ф", ole.NewError(0x80020006)}, true},
		{"exception in 1C", &Error{"Ф", ole.NewError(0x80020009)}, false},
		{"not COM", errors.New("бум"), false},
		{"nil", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := UnknownName(tt.err); got != tt.want {
				t.Errorf("UnknownName(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
