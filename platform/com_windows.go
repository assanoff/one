// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build windows

package platform

import "golang.org/x/sys/windows/registry"

// Connector is the DLL the COM connector's ProgID points at, or "" when it
// is not registered: HKCR\<progID>\CLSID, then HKCR\CLSID\{...}\InprocServer32.
// A 64-bit process reads the 64-bit view, which is the one that matters to it.
func Connector(progID string) string {
	clsid, err := regDefault(progID + `\CLSID`)
	if err != nil {
		return ""
	}
	dll, err := regDefault(`CLSID\` + clsid + `\InprocServer32`)
	if err != nil {
		return ""
	}
	return dll
}

func regDefault(path string) (string, error) {
	k, err := registry.OpenKey(registry.CLASSES_ROOT, path, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close() //nolint:errcheck // a read-only key
	v, _, err := k.GetStringValue("")
	return v, err
}
