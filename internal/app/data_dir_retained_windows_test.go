//go:build windows

package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func retainedOthers(t *testing.T) map[string]*windows.SID {
	t.Helper()
	out := map[string]*windows.SID{}
	for name, typ := range map[string]windows.WELL_KNOWN_SID_TYPE{
		"Users":    windows.WinBuiltinUsersSid,
		"Everyone": windows.WinWorldSid,
	} {
		sid, err := windows.CreateWellKnownSid(typ)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = sid
	}
	return out
}

func grantReadOfItsOwn(t *testing.T, path string, sid *windows.SID) {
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
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("give %s a grant of its own: %v", path, err)
	}
}

func grantedTo(t *testing.T, path string, who map[string]*windows.SID) []string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read the DACL of %s: %v", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if dacl == nil {
		return []string{"everyone (no DACL)"}
	}
	var out []string
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		for name, s := range who {
			if sid.Equals(s) {
				out = append(out, name)
			}
		}
	}
	return out
}

func retainedJunction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("a junction %s -> %s: %v: %s", link, target, err, out)
	}
}

func closedDataHome(t *testing.T) (*Config, string) {
	t.Helper()
	cfg, data := openDataHome(t)
	if _, err := fileperm.CloseOwnerOnlyDir(data); err != nil {
		t.Fatal(err)
	}
	return cfg, data
}

func writeSentinel(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("SENTINEL item5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sentinelStands(t *testing.T, path string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != "SENTINEL item5\n" {
		t.Fatalf("what %s holds changed: %q, %v", path, b, err)
	}
}

func TestAStartClosesAFileInsideARetainedSnapshotThatGrantsOthers(t *testing.T) {
	others := retainedOthers(t)
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	snap := filepath.Join(backups, "2026-10-01T00-00-00Z")
	if err := fileperm.MkdirOwnerOnly(snap); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(snap, "ledger.jsonl")
	db := filepath.Join(snap, "aii.db")
	writeSentinel(t, ledger)
	writeSentinel(t, db)
	grantReadOfItsOwn(t, ledger, others["Users"])
	grantReadOfItsOwn(t, ledger, others["Everyone"])
	sealed := filepath.Join(backups, "2026-11-01T00-00-00Z.age")
	writeSentinel(t, sealed)
	if ok, err := fileperm.IsOwnerOnlyDir(snap); err != nil || !ok {
		t.Fatalf("control: the snapshot folder does not read as private (%v, %v)", ok, err)
	}
	if ok, err := fileperm.IsClosedToOthers(ledger); err != nil || ok {
		t.Fatalf("control: the ledger inside reads as closed (%v, %v); the checks below would prove nothing", ok, err)
	}

	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)

	if granted := grantedTo(t, ledger, others); len(granted) != 0 {
		t.Fatalf("A FILE INSIDE A RETAINED SNAPSHOT STILL GRANTS %v AFTER THE START", granted)
	}
	for _, p := range []string{snap, ledger, db, sealed} {
		if ok, err := fileperm.IsClosedToOthers(p); err != nil || !ok {
			t.Errorf("%s is open to other accounts after the start (%v, %v)", p, ok, err)
		}
	}
	for _, p := range []string{ledger, db, sealed} {
		sentinelStands(t, p)
	}
	if !logs.Contains(saidRetainedClosed(1)) {
		t.Fatalf("the start did not say %q:\n%s", saidRetainedClosed(1), logs.String())
	}
	if !logs.Contains(saidClosed) || logs.Contains(saidCannotHold) {
		t.Fatalf("the guard did not accept the folder once its retained backups were closed:\n%s", logs.String())
	}
}

func TestAStartClosesASealedBackupThatGrantsOthers(t *testing.T) {
	others := retainedOthers(t)
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	sealed := filepath.Join(backups, "2026-11-01T00-00-00Z.age")
	writeSentinel(t, sealed)
	grantReadOfItsOwn(t, sealed, others["Everyone"])
	if len(grantedTo(t, sealed, others)) == 0 {
		t.Fatal("control: the sealed file grants no one")
	}

	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)

	if granted := grantedTo(t, sealed, others); len(granted) != 0 {
		t.Fatalf("A SEALED RETAINED BACKUP STILL GRANTS %v AFTER THE START", granted)
	}
	if ok, err := fileperm.IsClosedToOthers(sealed); err != nil || !ok {
		t.Fatalf("the sealed file is open after the start (%v, %v)", ok, err)
	}
	sentinelStands(t, sealed)
	if !logs.Contains(saidRetainedClosed(1)) || logs.Contains(saidCannotHold) {
		t.Fatalf("the start did not say it closed one retained backup, or refused:\n%s", logs.String())
	}
}

func TestARetainedBackupThatCannotBeClosedIsNamedAndTheStartGoesOn(t *testing.T) {
	others := retainedOthers(t)
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	stuck := filepath.Join(backups, "2026-11-01T00-00-00Z.age")
	writeSentinel(t, stuck)
	grantReadOfItsOwn(t, stuck, others["Users"])
	prev := closeRetained
	t.Cleanup(func() { closeRetained = prev })
	closeRetained = func(path string) (bool, error) {
		if path == stuck {
			return false, errors.New("refused for the test")
		}
		return prev(path)
	}

	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)

	if ok, err := fileperm.IsClosedToOthers(stuck); err != nil || ok {
		t.Fatalf("control: the entry the close refused reads as closed (%v, %v)", ok, err)
	}
	name := filepath.Join("backups", filepath.Base(stuck))
	if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold) || !logs.Contains(name) || !logs.Contains("could not be closed") {
		t.Fatalf("A RETAINED BACKUP THAT COULD NOT BE CLOSED WAS NOT NAMED, or backups were said to work:\n%s", logs.String())
	}
	if logs.Contains(saidRetained) {
		t.Fatalf("the start counted a retained backup it did not close:\n%s", logs.String())
	}
}

func TestAJunctionInBackupsIsRefusedAndNotFollowed(t *testing.T) {
	for _, c := range []struct{ name, entry, link string }{
		{"in the backups folder", "linked", "linked"},
		{"inside a retained snapshot", "2026-10-01T00-00-00Z", filepath.Join("2026-10-01T00-00-00Z", "inner")},
	} {
		t.Run(c.name, func(t *testing.T) {
			others := retainedOthers(t)
			cfg, data := closedDataHome(t)
			backups := mkdirBackups(t, data)
			if err := os.MkdirAll(filepath.Dir(filepath.Join(backups, c.link)), 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Mkdir(target, 0o700); err != nil {
				t.Fatal(err)
			}
			beyond := filepath.Join(target, "ledger.jsonl")
			writeSentinel(t, beyond)
			grantReadOfItsOwn(t, beyond, others["Users"])
			retainedJunction(t, filepath.Join(backups, c.link), target)

			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)

			if granted := grantedTo(t, beyond, others); len(granted) == 0 {
				t.Fatalf("A JUNCTION IN BACKUPS WAS FOLLOWED: %s, which it leads to, lost its grants", beyond)
			}
			name := filepath.Join("backups", c.entry)
			if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold) || !logs.Contains(name) || !strings.Contains(logs.String(), "link or a junction") {
				t.Fatalf("the guard did not name the junction's entry %s, or backups were said to work:\n%s", name, logs.String())
			}
		})
	}
}

func securityBytes(t *testing.T, path string) []byte {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read the security of %s: %v", path, err)
	}
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length())...)
}

func protectWithGrant(t *testing.T, path string, sid *windows.SID) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	entry := func(who *windows.SID, mask windows.ACCESS_MASK) windows.EXPLICIT_ACCESS {
		return windows.EXPLICIT_ACCESS{
			AccessPermissions: mask,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(who),
			},
		}
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		entry(user.User.Sid, windows.GENERIC_ALL),
		entry(sid, windows.FILE_GENERIC_READ),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("protect %s with a grant: %v", path, err)
	}
}

func TestARetainedFileWithAnotherNameOutsideBackupsIsLeftAsItIs(t *testing.T) {
	others := retainedOthers(t)
	cfg, data := closedDataHome(t)
	backups := mkdirBackups(t, data)
	snap := filepath.Join(backups, "2026-10-01T00-00-00Z")
	if err := fileperm.MkdirOwnerOnly(snap); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	writeSentinel(t, outside)
	protectWithGrant(t, outside, others["Users"])
	inside := filepath.Join(snap, "ledger.jsonl")
	if err := os.Link(outside, inside); err != nil {
		t.Skipf("no second name can be made here: %v", err)
	}
	sibling := filepath.Join(snap, "aii.db")
	writeSentinel(t, sibling)
	grantReadOfItsOwn(t, sibling, others["Users"])
	before := securityBytes(t, outside)

	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)

	if after := securityBytes(t, outside); string(after) != string(before) {
		t.Fatalf("A FILE'S NAME OUTSIDE BACKUPS HAD ITS PERMISSIONS CHANGED THROUGH ITS NAME IN A RETAINED SNAPSHOT")
	}
	if len(grantedTo(t, sibling, others)) == 0 {
		t.Fatalf("the snapshot holding a shared file was changed in part: %s lost its grant", sibling)
	}
	name := filepath.Join("backups", filepath.Base(snap))
	if logs.Contains(saidRetained) || logs.Contains(saidClosed) || !logs.Contains(saidCannotHold) || !logs.Contains(name) || !logs.Contains("also has another file name") {
		t.Fatalf("the entry was counted, or the guard did not name it:\n%s", logs.String())
	}
}

func TestARefusedRootLeavesAnOpenRetainedBackupUntouched(t *testing.T) {
	for _, c := range []struct {
		name   string
		refuse func(t *testing.T)
		said   string
	}{
		{"the data folder's close failed", func(t *testing.T) {
			prev := closeDataDir
			t.Cleanup(func() { closeDataDir = prev })
			closeDataDir = func(string) (bool, error) { return false, errors.New("refused for the test") }
		}, saidNotClosable},
		{"the backups folder is refused", func(t *testing.T) {
			prev := holdRetainedRoots
			t.Cleanup(func() { holdRetainedRoots = prev })
			holdRetainedRoots = func(string, string) (func(), error) {
				return nil, fileperm.ErrOwnedByAnother
			}
		}, saidCannotHold},
	} {
		t.Run(c.name, func(t *testing.T) {
			others := retainedOthers(t)
			cfg, data := openDataHome(t)
			backups := mkdirBackups(t, data)
			open := filepath.Join(backups, "2026-11-01T00-00-00Z.age")
			writeSentinel(t, open)
			grantReadOfItsOwn(t, open, others["Users"])
			c.refuse(t)
			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)
			if len(grantedTo(t, open, others)) == 0 {
				t.Fatalf("A RETAINED BACKUP UNDER A REFUSED ROOT WAS CHANGED")
			}
			if logs.Contains(saidRetained) || !logs.Contains(c.said) {
				t.Fatalf("want the existing refusal %q and no count:\n%s", c.said, logs.String())
			}
		})
	}
}

func grantUsersInherited(t *testing.T, dir string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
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
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(retainedOthers(t)["Users"]),
		},
	}}, old)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("give %s an inherited grant: %v", dir, err)
	}
}

func TestTheWholeStartLeavesAnOutsideNameAsItWas(t *testing.T) {
	for _, c := range []struct{ name, inside string }{
		{"in the data folder", "kept-elsewhere.jsonl"},
		{"in a retained snapshot", filepath.Join("backups", "2026-10-01T00-00-00Z", "ledger.jsonl")},
	} {
		t.Run(c.name, func(t *testing.T) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Mkdir(elsewhere, 0o700); err != nil {
				t.Fatal(err)
			}
			grantUsersInherited(t, elsewhere)
			outside := filepath.Join(elsewhere, "outside.db")
			writeSentinel(t, outside)
			if len(grantedTo(t, outside, retainedOthers(t))) == 0 {
				t.Fatal("control: the outside file inherits no grant, and a change to it could not be seen")
			}
			cfg, data := openDataHome(t)
			inside := filepath.Join(data, c.inside)
			if err := os.MkdirAll(filepath.Dir(inside), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(outside, inside); err != nil {
				t.Skipf("no second name can be made here: %v", err)
			}
			before := securityBytes(t, outside)

			a := New(cfg)
			logs := logsink.CaptureForTest(t)
			claimForTest(t, a, cfg)

			if after := securityBytes(t, outside); string(after) != string(before) {
				t.Fatal("A FILE OUTSIDE THE IDENTITY'S HOME HAD ITS PERMISSIONS CHANGED BY THE START, THROUGH ITS SECOND NAME INSIDE THE DATA FOLDER")
			}
			if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || ok {
				t.Fatalf("the data folder was closed (%v, %v); it is to be left as it is", ok, err)
			}
			if !logs.Contains(saidLeftAsItIs) || logs.Contains(saidClosed) || logs.Contains(saidRetained) {
				t.Fatalf("the start did not say why the data folder was left open, or counted:\n%s", logs.String())
			}
			sentinelStands(t, outside)
		})
	}
}

func TestAStartClosesADataFolderThatHoldsAPluginsJunction(t *testing.T) {
	cfg, data := openDataHome(t)

	grantUsersInherited(t, data)
	const id = "ed6ae3a676a3783302f8e00df8a36c312e50db443b56f052453b18ee285baccd"
	var kept []string
	for _, base := range []string{"plugins-data", "plugins-runtime", "plugins-models"} {
		dest := filepath.Join(data, base, ".by-id", id)
		if err := os.MkdirAll(dest, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dest, "state.db")
		writeSentinel(t, file)
		kept = append(kept, file)
		if err := atomicfile.LinkDir(dest, filepath.Join(data, base, "id_aiii_meaning")); err != nil {
			t.Fatalf("the product's junction under %s: %v", base, err)
		}
	}
	for _, file := range kept {
		if closed, err := fileperm.IsClosedToOthers(file); err != nil || closed {
			t.Fatalf("control: %s reads as closed before the start (%v, %v); the start would have nothing to show", file, closed, err)
		}
	}

	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)

	if ok, err := fileperm.IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("THE DATA FOLDER OF AN IDENTITY WITH A PLUGIN IS STILL OPEN AFTER THE START (%v, %v):\n%s", ok, err, logs.String())
	}
	if !logs.Contains(saidClosed) || logs.Contains(saidLeftAsItIs) || logs.Contains(saidCannotHold) || logs.Contains(saidNotClosable) {
		t.Fatalf("the start did not say the folder was closed, or said it cannot hold a backup:\n%s", logs.String())
	}
	if ok, why, err := continuity.DataDirAcceptedForBackups(data); err != nil || !ok {
		t.Fatalf("THE GUARD REFUSES BACKUPS FOR AN IDENTITY WITH A PLUGIN: ok=%v why=%q err=%v", ok, why, err)
	}
	for _, base := range []string{"plugins-data", "plugins-runtime", "plugins-models"} {
		dest := filepath.Join(data, base, ".by-id", id)
		alias := filepath.Join(data, base, "id_aiii_meaning")
		file := filepath.Join(dest, "state.db")
		if closed, err := fileperm.IsClosedToOthers(file); err != nil || !closed {
			t.Errorf("%s is still open after the start (%v, %v)", file, closed, err)
		}
		sentinelStands(t, filepath.Join(alias, "state.db"))
		through, err := os.Stat(alias)
		if err != nil {
			t.Fatal(err)
		}
		direct, err := os.Stat(dest)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(through, direct) {
			t.Errorf("%s leads somewhere else after the start", alias)
		}
	}
}
