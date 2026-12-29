// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"fmt"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Protect leaves the agent's folder to SYSTEM, the administrators and the
// user who made it: in ProgramData every user may read a new folder, and
// this one keeps the certificate's key and the passwords. What is made in
// it later inherits the same.
func Protect(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(
		"D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	if err != nil {
		return fmt.Errorf("права на %s: %w", dir, err)
	}
	return nil
}

// everyone are the groups any user of the machine is in, or may come into by
// itself.
var everyone = []windows.WELL_KNOWN_SID_TYPE{
	windows.WinWorldSid, windows.WinAuthenticatedUserSid, windows.WinBuiltinUsersSid,
	windows.WinInteractiveSid, windows.WinNetworkSid, windows.WinBuiltinGuestsSid, windows.WinAnonymousSid,
}

// Access tells who may read the agent's folder: open are the groups that
// have everyone in them, and then the passwords there are no secret; named
// are the others, by name.
func Access(dir string) (open, named []string, err error) {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, nil, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, nil, err
	}
	if dacl == nil { // no list at all: anyone may do anything
		return []string{"все"}, nil, nil
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, nil, err
		}
		const read = windows.FILE_READ_DATA | windows.GENERIC_READ | windows.GENERIC_ALL
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask&read == 0 {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) //nolint:gosec // the SID lies in the entry, from SidStart on
		name := sid.String()
		if account, domain, _, err := sid.LookupAccount(""); err == nil {
			name = account
			if domain != "" {
				name = domain + `\` + account
			}
		}
		if slices.ContainsFunc(everyone, sid.IsWellKnown) {
			open = append(open, name)
		} else if !slices.Contains(named, name) {
			named = append(named, name)
		}
	}
	return open, named, nil
}

// DiskFree is how many bytes the agent may still write on the disk of dir.
func DiskFree(dir string) (uint64, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	return free, windows.GetDiskFreeSpaceEx(name, &free, nil, nil)
}
