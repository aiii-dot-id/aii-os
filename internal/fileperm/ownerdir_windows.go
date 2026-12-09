//go:build windows

package fileperm

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff

func MkdirOwnerOnly(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	trusted, err := ownerOnlyTrustees()
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	acl, err := ownerOnlyDACL(trusted)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	sd, err := windows.NewSecurityDescriptor()
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	if err := sd.SetDACL(acl, true, false); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	if err := sd.SetControl(windows.SE_DACL_PROTECTED, windows.SE_DACL_PROTECTED); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

func ownerOnlyDACL(trusted []*windows.SID) (*windows.ACL, error) {
	return ownerOnlyACL(trusted, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
}

func ownerOnlyFileDACL(trusted []*windows.SID) (*windows.ACL, error) {
	return ownerOnlyACL(trusted, windows.NO_INHERITANCE)
}

func ownerOnlyACL(trusted []*windows.SID, inheritance uint32) (*windows.ACL, error) {
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(trusted))
	for _, sid := range trusted {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: fileAllAccess,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return nil, fmt.Errorf("build owner-only DACL: %w", err)
	}
	return acl, nil
}

func ownedThrough(h windows.Handle, path string) ([]*windows.SID, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, &os.PathError{Op: "read owner", Path: path, Err: err}
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, &os.PathError{Op: "read owner", Path: path, Err: err}
	}
	trusted, err := ownerOnlyTrustees()
	if err != nil {
		return nil, err
	}
	if owner == nil || !slices.ContainsFunc(trusted, owner.Equals) {
		return nil, ErrOwnedByAnother
	}
	return trusted, nil
}

func closeThrough(h windows.Handle, path string, dir bool) error {
	trusted, err := ownedThrough(h, path)
	if err != nil {

		return heldRead(err)
	}
	build := ownerOnlyDACL
	if !dir {
		build = ownerOnlyFileDACL
	}
	acl, err := build(trusted)
	if err != nil {
		return err
	}
	if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil); err != nil {
		return &os.PathError{Op: "set DACL", Path: path, Err: err}
	}

	back, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return writtenThen(&os.PathError{Op: "read back", Path: path, Err: err})
	}
	read := ownerOnlyDescriptor
	if !dir {
		read = closedToOthersDescriptor
	}
	ok, err := read(back)
	if err != nil {
		return writtenThen(&os.PathError{Op: "read back", Path: path, Err: err})
	}
	if !ok {
		return writtenThen(fmt.Errorf("%w: %s, read back through the handle it was closed by", errShapeNotReadBack, path))
	}
	return nil
}

func IsOwnerOnlyDir(path string) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if !fi.IsDir() {
		return false, nil
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	return ownerOnlyDescriptor(sd)
}

func ownerOnlyDescriptor(sd *windows.SECURITY_DESCRIPTOR) (bool, error) {
	control, _, err := sd.Control()
	if err != nil {
		return false, err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return false, nil
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	if dacl == nil {
		return false, nil
	}
	trusted, err := ownerOnlyTrustees()
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(trusted, owner.Equals) {
		return false, nil
	}
	const toAll = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	inherited := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return false, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return false, nil
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !slices.ContainsFunc(trusted, sid.Equals) {
			return false, nil
		}
		if sid.Equals(trusted[0]) && ace.Header.AceFlags&toAll == toAll {
			inherited = true
		}
	}
	return inherited, nil
}

func ownerOnlyTrustees() ([]*windows.SID, error) {
	user, err := processUser()
	if err != nil {
		return nil, processTrusteeNotRead{fmt.Errorf("read process user: %w", err)}
	}
	trusted := []*windows.SID{user.User.Sid}
	for _, known := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid} {
		sid, err := windows.CreateWellKnownSid(known)
		if err != nil {
			return nil, processTrusteeNotRead{err}
		}
		trusted = append(trusted, sid)
	}
	return trusted, nil
}

type processTrusteeNotRead struct{ err error }

func (e processTrusteeNotRead) Error() string { return e.err.Error() }

func (e processTrusteeNotRead) Unwrap() error { return e.err }

func (processTrusteeNotRead) ProcessTrusteeNotRead() bool { return true }

var processUser = func() (*windows.Tokenuser, error) {
	return windows.GetCurrentProcessToken().GetTokenUser()
}

func ownedByThisAccount(os.FileInfo) bool { return true }
