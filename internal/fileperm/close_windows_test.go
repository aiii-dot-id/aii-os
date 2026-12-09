//go:build windows

package fileperm

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func makeOpenDir(t *testing.T, dir string) {
	t.Helper()
	openFolder(t, dir)
	if ok, err := IsOwnerOnlyDir(dir); err != nil || ok {
		t.Fatalf("control: %s reads as closed (%v, %v); the checks below would prove nothing", dir, ok, err)
	}
}

func TestClosingAnOpenDataFolderClosesWhatItHandedDown(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "open")
	openFolder(t, parent)
	others := map[string]*windows.SID{
		"Users":               wellKnown(t, windows.WinBuiltinUsersSid),
		"Authenticated Users": wellKnown(t, windows.WinAuthenticatedUserSid),
		"Everyone":            wellKnown(t, windows.WinWorldSid),
	}
	data := filepath.Join(parent, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(data, "ledger.jsonl")
	backups := filepath.Join(data, "backups")
	kept := filepath.Join(backups, "ledger-backup.jsonl")
	if err := os.WriteFile(ledger, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := []string{data, ledger, backups, kept}
	for _, p := range all {
		if len(grantedAmong(readDACL(t, p), others)) == 0 {
			t.Fatalf("control: %s grants none of Users, Authenticated Users, Everyone; the rig opens nothing", p)
		}
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("control: IsOwnerOnlyDir(%s) = %v, %v; want false", data, ok, err)
	}

	changed, err := CloseOwnerOnlyDir(data)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("IsOwnerOnlyDir(%s) = %v, %v after closing it", data, ok, err)
	}
	if !readDACL(t, data).protected {
		t.Fatalf("%s: not protected after closing it", data)
	}
	for _, p := range all {
		if granted := grantedAmong(readDACL(t, p), others); len(granted) != 0 {
			t.Errorf("%s still grants %v after its folder was closed", p, granted)
		}
	}
}

func grantOwnUsersRead(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_GENERIC_READ,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(wellKnown(t, windows.WinBuiltinUsersSid)),
		},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("give %s a grant of its own: %v", path, err)
	}
}

func TestClosingAFolderLeavesGrantsOfTheirOwnInsideIt(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "open")
	openFolder(t, parent)
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	data := filepath.Join(parent, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(data, "backups")
	openFolder(t, backups)
	own := filepath.Join(data, "kept-with-a-grant-of-its-own.jsonl")
	if err := os.WriteFile(own, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	grantOwnUsersRead(t, own)

	changed, err := CloseOwnerOnlyDir(data)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("IsOwnerOnlyDir(%s) = %v, %v after closing it", data, ok, err)
	}
	for _, p := range []string{backups, own} {
		if len(grantedAmong(readDACL(t, p), users)) == 0 {
			t.Fatalf("%s lost a grant of its own: the close rewrote what an operator set", p)
		}
	}
	if closed, err := IsClosedToOthers(backups); err != nil || closed {
		t.Fatalf("IsClosedToOthers(%s) = %v, %v; want false: it is what the backup guard must refuse", backups, closed, err)
	}
}
