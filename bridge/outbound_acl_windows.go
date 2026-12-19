package main

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Open the object itself, never the target of a reparse point. Denying write
// and delete sharing keeps the opened object pinned until validation/use ends.
func openWindowsStaged(path string, directory bool) (*os.File, error) {
	path16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access := uint32(windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	} else {
		access |= windows.GENERIC_READ
	}
	h, err := windows.CreateFile(path16, access, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	isDirectory := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if err == nil && (isDirectory != directory ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(!directory && info.NumberOfLinks != 1)) {
		err = errors.New("nonregular Windows staging object")
	}
	if err == nil {
		err = validateWindowsStagingACL(h)
	}
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func validateWindowsStagingACL(h windows.Handle) error {
	const flags = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	refuse := errors.New("Windows staging requires an owner-and-SYSTEM-only DACL")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return refuse
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, flags)
	if err != nil {
		return refuse
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
		return refuse
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return refuse
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return refuse
	}
	ownerAllowed := false
	for n := uint32(0); n < uint32(dacl.AceCount); n++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, n, &ace) != nil || ace == nil {
			return refuse
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue // A simple deny cannot grant access.
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			// The validated SD owns the variable-length SID within the ACE.
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			switch {
			case sid.Equals(owner):
				ownerAllowed = ownerAllowed || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0
			case sid.Equals(system):
			default:
				return refuse
			}
		default:
			return refuse
		}
	}
	if !ownerAllowed {
		return refuse
	}
	return nil
}

func openPrivateStaging(path string) (*os.File, error) {
	return openWindowsStaged(path, true)
}

func openPrivateStagedFile(_ *os.Root, staging, name string) (*os.File, error) {
	return openWindowsStaged(filepath.Join(staging, name), false)
}

func privateStagedMode(os.FileInfo) bool {
	// Native ACL validation is performed on the opened handle instead.
	return true
}
