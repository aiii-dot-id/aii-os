//go:build windows

package genesis_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
)

const testFileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff

type daclACERecord struct {
	aceType  uint8
	aceFlags uint8
	mask     windows.ACCESS_MASK
	sid      string
}

type dirDACLState struct {
	sddl      string
	protected bool
	defaulted bool
	aces      []daclACERecord
}

func readDirDACLState(t *testing.T, path string) dirDACLState {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", path, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatalf("sd.Control(%s): %v", path, err)
	}
	dacl, defaulted, err := sd.DACL()
	if err != nil {
		t.Fatalf("sd.DACL(%s): %v", path, err)
	}
	if dacl == nil || dacl.AceCount == 0 {
		t.Fatalf("sd.DACL(%s): empty or nil DACL (dacl=%v)", path, dacl)
	}
	aces := make([]daclACERecord, 0, dacl.AceCount)
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatalf("GetAce(%s, %d): %v", path, i, err)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE, windows.ACCESS_DENIED_ACE_TYPE:
		default:
			t.Fatalf("unsupported ACE type %d on %s", ace.Header.AceType, path)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if sid == "" {
			t.Fatalf("empty SID string for ACE %d on %s", i, path)
		}
		aces = append(aces, daclACERecord{
			aceType:  ace.Header.AceType,
			aceFlags: ace.Header.AceFlags,
			mask:     ace.Mask,
			sid:      sid,
		})
	}
	sddl := sd.String()
	if sddl == "" || !strings.HasPrefix(sddl, "D:") {
		t.Fatalf("sd.String(%s) returned invalid/empty SDDL: %q", path, sddl)
	}
	return dirDACLState{
		sddl:      sddl,
		protected: control&windows.SE_DACL_PROTECTED != 0,
		defaulted: defaulted,
		aces:      aces,
	}
}

func verifyDirDACLUnchanged(before, after dirDACLState) error {
	if before.sddl == "" || !strings.HasPrefix(before.sddl, "D:") || len(before.aces) == 0 {
		return fmt.Errorf("invalid before DACL state: sddl=%q aces=%d", before.sddl, len(before.aces))
	}
	if after.sddl == "" || !strings.HasPrefix(after.sddl, "D:") || len(after.aces) == 0 {
		return fmt.Errorf("invalid after DACL state: sddl=%q aces=%d", after.sddl, len(after.aces))
	}
	if after.protected != before.protected {
		return fmt.Errorf("DACL protection changed: got %v, want %v (before=%s after=%s)", after.protected, before.protected, before.sddl, after.sddl)
	}
	if after.defaulted != before.defaulted {
		return fmt.Errorf("DACL defaulted flag changed: got %v, want %v", after.defaulted, before.defaulted)
	}
	if after.sddl != before.sddl {
		return fmt.Errorf("DACL SDDL changed:\nbefore: %s\nafter:  %s", before.sddl, after.sddl)
	}
	if !slices.Equal(before.aces, after.aces) {
		return fmt.Errorf("DACL ACE entries changed:\nbefore: %+v\nafter:  %+v", before.aces, after.aces)
	}
	return nil
}

func setCustomNonOwnerOnlyDACL(t *testing.T, dir string, protected bool, extraWellKnown ...windows.WELL_KNOWN_SID_TYPE) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("GetTokenUser: %v", err)
	}
	userSID, err := user.User.Sid.Copy()
	if err != nil {
		t.Fatalf("Copy user SID: %v", err)
	}
	usersSID, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatalf("CreateWellKnownSid(WinBuiltinUsersSid): %v", err)
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	sids := make([]*windows.SID, 0, 2+len(extraWellKnown))
	grant := func(sid *windows.SID, mask windows.ACCESS_MASK) windows.EXPLICIT_ACCESS {
		pinner.Pin(sid)
		sids = append(sids, sid)
		return windows.EXPLICIT_ACCESS{
			AccessPermissions: mask,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		}
	}
	readExec := windows.ACCESS_MASK(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE)
	entries := []windows.EXPLICIT_ACCESS{
		grant(userSID, testFileAllAccess),
		grant(usersSID, readExec),
	}
	for _, wk := range extraWellKnown {
		sid, err := windows.CreateWellKnownSid(wk)
		if err != nil {
			t.Fatalf("CreateWellKnownSid(%d): %v", wk, err)
		}
		entries = append(entries, grant(sid, readExec))
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	runtime.KeepAlive(sids)
	if err != nil {
		t.Fatalf("ACLFromEntries: %v", err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if protected {
		info |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		info |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, info, nil, nil, acl, nil); err != nil {
		t.Fatalf("SetNamedSecurityInfo(%s, protected=%v): %v", dir, protected, err)
	}
}

func TestBirthPreservesExistingHomePermissions(t *testing.T) {
	t.Run("comparator_rejects_blank_and_detects_non_owner_only_dacl_change_with_same_protection", func(t *testing.T) {
		if err := verifyDirDACLUnchanged(dirDACLState{}, dirDACLState{}); err == nil {
			t.Fatal("verifyDirDACLUnchanged accepted empty/unreadable DACL states")
		}
		probe := filepath.Join(t.TempDir(), "probe")
		if err := os.Mkdir(probe, 0o755); err != nil {
			t.Fatal(err)
		}
		setCustomNonOwnerOnlyDACL(t, probe, true)
		before := readDirDACLState(t, probe)
		if !before.protected {
			t.Fatalf("probe expected protected=true, got false (%s)", before.sddl)
		}
		if ok, err := fileperm.IsOwnerOnlyDir(probe); err != nil || ok {
			t.Fatalf("probe unexpectedly owner-only before change: ok=%v err=%v", ok, err)
		}

		setCustomNonOwnerOnlyDACL(t, probe, true, windows.WinAuthenticatedUserSid)
		after := readDirDACLState(t, probe)
		if after.protected != before.protected {
			t.Fatalf("control rig expected unchanged protection bit: got %v, want %v", after.protected, before.protected)
		}
		if ok, err := fileperm.IsOwnerOnlyDir(probe); err != nil || ok {
			t.Fatalf("control rig expected non-owner-only after change: ok=%v err=%v", ok, err)
		}
		if err := verifyDirDACLUnchanged(before, after); err == nil {
			t.Fatalf("verifyDirDACLUnchanged failed to detect non-owner-only DACL mutation under identical protection bit: before=%s after=%s", before.sddl, after.sddl)
		}
		if after.sddl == before.sddl || slices.Equal(before.aces, after.aces) {
			t.Fatalf("mutated DACL did not change both SDDL and ACE list: before=%+v after=%+v", before, after)
		}
	})

	for _, tc := range []struct {
		name      string
		protected bool
	}{
		{name: "unprotected_inherited_dacl", protected: false},
		{name: "protected_custom_dacl", protected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			existing := filepath.Join(t.TempDir(), "existing-home")
			if err := os.Mkdir(existing, 0o755); err != nil {
				t.Fatal(err)
			}
			setCustomNonOwnerOnlyDACL(t, existing, tc.protected)

			before := readDirDACLState(t, existing)
			if before.protected != tc.protected {
				t.Fatalf("pre-birth protected=%v, want %v (sddl=%s)", before.protected, tc.protected, before.sddl)
			}
			if ok, err := fileperm.IsOwnerOnlyDir(existing); err != nil || ok {
				t.Fatalf("pre-birth existing home unexpectedly owner-only: ok=%v err=%v sddl=%s", ok, err, before.sddl)
			}

			root := genesistest.NewRoot(t)
			born, err := genesis.Birth(&genesis.BirthConfig{
				Ring0Bundle: root.Ring0Bundle(t),
				Root:        root.Env,
				KeyPath:     filepath.Join(existing, "identity.sec"),
				LedgerPath:  filepath.Join(existing, "ledger.jsonl"),
				DBPath:      filepath.Join(existing, "aii.db"),
			})
			if err != nil {
				t.Fatalf("Birth into existing home: %v", err)
			}
			defer born.Ledger.Close()

			after := readDirDACLState(t, existing)
			if err := verifyDirDACLUnchanged(before, after); err != nil {
				t.Fatalf("existing home DACL was not preserved: %v", err)
			}
			if ok, err := fileperm.IsOwnerOnlyDir(existing); err != nil || ok {
				t.Fatalf("existing home became owner-only after Birth: ok=%v err=%v sddl=%s", ok, err, after.sddl)
			}
		})
	}

	t.Run("existing_ancestor_preserved_while_missing_children_owner_only", func(t *testing.T) {
		existing := filepath.Join(t.TempDir(), "existing-ancestor")
		if err := os.Mkdir(existing, 0o755); err != nil {
			t.Fatal(err)
		}
		setCustomNonOwnerOnlyDACL(t, existing, false)

		before := readDirDACLState(t, existing)
		if before.protected {
			t.Fatalf("pre-birth ancestor unexpectedly protected (sddl=%s)", before.sddl)
		}
		if ok, err := fileperm.IsOwnerOnlyDir(existing); err != nil || ok {
			t.Fatalf("pre-birth ancestor unexpectedly owner-only: ok=%v err=%v sddl=%s", ok, err, before.sddl)
		}

		dataDir := filepath.Join(existing, "nested", "data")
		root := genesistest.NewRoot(t)
		born, err := genesis.Birth(&genesis.BirthConfig{
			Ring0Bundle: root.Ring0Bundle(t),
			Root:        root.Env,
			KeyPath:     filepath.Join(dataDir, "identity.sec"),
			LedgerPath:  filepath.Join(dataDir, "ledger.jsonl"),
			DBPath:      filepath.Join(dataDir, "aii.db"),
		})
		if err != nil {
			t.Fatalf("Birth under existing ancestor: %v", err)
		}
		defer born.Ledger.Close()

		after := readDirDACLState(t, existing)
		if err := verifyDirDACLUnchanged(before, after); err != nil {
			t.Fatalf("existing ancestor DACL was not preserved: %v", err)
		}
		for _, created := range []string{filepath.Join(existing, "nested"), dataDir} {
			ok, err := fileperm.IsOwnerOnlyDir(created)
			if err != nil || !ok {
				st := readDirDACLState(t, created)
				t.Fatalf("created directory %s is not owner-only: ok=%v err=%v protected=%v sddl=%s", created, ok, err, st.protected, st.sddl)
			}
		}
	})
}
