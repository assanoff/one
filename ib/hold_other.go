// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build !windows

package ib

// hold keeps writers off the base file on Windows; elsewhere file locks are
// advisory, and the platform's are not seen.
func hold(string) (release func(), err error) { return func() {}, nil }

// inUse cannot tell outside Windows: the platform's locks are not seen.
func inUse(string) (bool, error) { return false, nil }
