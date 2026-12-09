//go:build windows

package continuity

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func unreadableBackupsDir(t *testing.T) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("FIXTURE: current token user: %v", err)
	}
	trustee := windows.TRUSTEE{
		TrusteeForm:  windows.TRUSTEE_IS_SID,
		TrusteeType:  windows.TRUSTEE_IS_USER,
		TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
	}
	denyMask := windows.ACCESS_MASK(
		windows.FILE_LIST_DIRECTORY |
			windows.FILE_TRAVERSE |
			windows.FILE_READ_ATTRIBUTES |
			windows.FILE_READ_EA |
			windows.SYNCHRONIZE,
	)
	denyACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: denyMask,
			AccessMode:        windows.DENY_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           trustee,
		},
		{
			AccessPermissions: windows.WRITE_DAC | windows.READ_CONTROL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           trustee,
		},
	}, nil)
	if err != nil {
		t.Fatalf("FIXTURE: build deny ACL: %v", err)
	}
	restoreACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee:           trustee,
	}}, nil)
	if err != nil {
		t.Fatalf("FIXTURE: build restore ACL: %v", err)
	}

	parent := filepath.Join(t.TempDir(), "unreadable")
	backups := filepath.Join(parent, BackupsDirName)
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatalf("FIXTURE: mkdir %s: %v", backups, err)
	}
	const daclFlags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	restore := func(path string) {
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, daclFlags, nil, nil, restoreACL, nil); err != nil {
			t.Errorf("CLEANUP: restore DACL on %s: %v", path, err)
		}
	}

	t.Cleanup(func() { restore(backups) })
	t.Cleanup(func() { restore(parent) })

	if err := windows.SetNamedSecurityInfo(backups, windows.SE_FILE_OBJECT, daclFlags, nil, nil, denyACL, nil); err != nil {
		t.Fatalf("FIXTURE: deny DACL on %s: %v", backups, err)
	}
	if err := windows.SetNamedSecurityInfo(parent, windows.SE_FILE_OBJECT, daclFlags, nil, nil, denyACL, nil); err != nil {
		t.Fatalf("FIXTURE: deny DACL on %s: %v", parent, err)
	}
	return backups
}
