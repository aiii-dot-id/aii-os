//go:build windows

package dashboard

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func unreadableForTest(t *testing.T, path string, _ os.FileMode) (restore func()) {
	t.Helper()
	withoutBackupPrivilege(t)
	restore = denyForTest(t, path, windows.FILE_READ_DATA)

	if _, err := os.ReadFile(path); !errors.Is(err, fs.ErrPermission) {
		restore()
		t.Fatalf("rig: %s still reads for this account: %v", path, err)
	}
	return restore
}

func unwritableDirForTest(t *testing.T, dir string) (restore func()) {
	t.Helper()
	withoutBackupPrivilege(t)
	restore = denyForTest(t, dir, fileAddFile|fileAddSubdirectory|fileDeleteChild)

	if f, err := os.CreateTemp(dir, "rig-*"); !errors.Is(err, fs.ErrPermission) {
		if err == nil {
			f.Close()
			os.Remove(f.Name())
		}
		restore()
		t.Fatalf("rig: %s still takes a new file for this account: %v", dir, err)
	}
	return restore
}

const (
	fileAddFile         windows.ACCESS_MASK = 0x0002
	fileAddSubdirectory windows.ACCESS_MASK = 0x0004
	fileDeleteChild     windows.ACCESS_MASK = 0x0040
)

func denyForTest(t *testing.T, path string, mask windows.ACCESS_MASK) (restore func()) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, before)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	done := false
	restore = func() {
		if done {
			return
		}
		done = true
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION, nil, nil, before, nil); err != nil {
			t.Errorf("rig: put back the DACL of %s: %v", path, err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func withoutBackupPrivilege(t *testing.T) {
	t.Helper()
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatal(err)
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeBackupPrivilege"), &luid); err != nil {
		tok.Close()
		t.Fatal(err)
	}
	set := func(attrs uint32) (prev windows.Tokenprivileges, err error) {
		tp := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: attrs}}}
		var n uint32
		err = windows.AdjustTokenPrivileges(tok, false, &tp, uint32(unsafe.Sizeof(prev)), &prev, &n)
		return prev, err
	}
	prev, err := set(0)
	if err != nil {
		tok.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer tok.Close()

		if prev.PrivilegeCount == 1 && prev.Privileges[0].Attributes&windows.SE_PRIVILEGE_ENABLED != 0 {
			if _, err := set(windows.SE_PRIVILEGE_ENABLED); err != nil {
				t.Error(err)
			}
		}
	})
}
