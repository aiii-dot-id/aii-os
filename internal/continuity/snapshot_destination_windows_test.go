//go:build windows

package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func grantUsersRead(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	inherit := uint32(windows.NO_INHERITANCE)
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(users),
		},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("grant Users read on %s: %v", path, err)
	}
}

func TestABackupsFolderOpenToOthersIsRefusedThoughItsDataFolderIsClosed(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := fileperm.MkdirOwnerOnly(data); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(data, BackupsDirName)
	if err := os.Mkdir(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	grantUsersRead(t, backups)
	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("control: the data folder reads open (%v, %v)", ok, err)
	}
	ok, why, err := DataDirAcceptedForBackups(data)
	if err != nil || ok || !strings.Contains(why, "backups folder") {
		t.Fatalf("A BACKUPS FOLDER OPEN TO OTHERS WAS ACCEPTED: ok=%v why=%q err=%v", ok, why, err)
	}
	if err := destinationIsPrivate(backups); err == nil || !strings.Contains(err.Error(), "the backups folder lets other accounts in through permissions of its own") {
		t.Fatalf("the layout check let the open backups folder through: %v", err)
	}
}

func TestAnEncryptedSnapshotOpenToOthersIsNeverPublished(t *testing.T) {
	a, _, _ := maintApp(t)
	_, recipient := hostSnapshotKey(t, a)
	checkedEscrow(t, a, a.door.kp, recipient)
	dir := a.backupsDir(a.configSnapshot())
	a.continuity.runMaintenance(t.Context())
	_, before := snapshotsIn(t, dir)
	if len(before) != 1 {
		t.Fatalf("fixture: %v", before)
	}

	t.Cleanup(func() { a.continuity.SnapshotStep = nil })
	hooked := 0
	a.continuity.SnapshotStep = func(step string) {
		path, ok := strings.CutPrefix(step, "encrypted:")
		if !ok {
			return
		}
		hooked++
		grantUsersRead(t, path)
	}
	nextSecond()
	a.continuity.runMaintenance(t.Context())
	a.continuity.SnapshotStep = nil

	if hooked != 1 {
		t.Fatalf("the encrypted step was reached %d times; want once", hooked)
	}
	plain, after := snapshotsIn(t, dir)
	if len(plain) != 0 || len(after) != 1 || after[0] != before[0] {
		t.Fatalf("AN ENCRYPTED SNAPSHOT OPEN TO OTHER ACCOUNTS WAS PUBLISHED, or the good snapshot is gone: plain %v sealed %v", plain, after)
	}
	if !operatorWasTold(t, a, "would be open to other accounts") {
		t.Fatal("the operator was not told")
	}
}
