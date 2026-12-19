// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build !windows

package platform

// Connector is "" here: the COM connector exists on Windows only.
func Connector(string) string { return "" }
