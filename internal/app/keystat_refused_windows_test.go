//go:build windows

package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func keyStatRefused(t *testing.T, dir, name string) string {
	t.Helper()
	withoutBackupPrivilege(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("refused-stat-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	denyToUserForTest(t, path, windows.FILE_READ_ATTRIBUTES)
	denyToUserForTest(t, dir, windows.FILE_LIST_DIRECTORY)

	if _, err := os.Stat(path); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rig: a stat of %s is not refused for this account: %v", path, err)
	}
	return path
}

func denyToUserForTest(t *testing.T, path string, mask windows.ACCESS_MASK) {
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
	t.Cleanup(func() {
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION, nil, nil, before, nil); err != nil {
			t.Errorf("rig: put back the DACL of %s: %v", path, err)
		}
	})
}
