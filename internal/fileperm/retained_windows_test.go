//go:build windows

package fileperm

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestARetainedSnapshotIsClosedDownToItsFiles(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	snap := filepath.Join(t.TempDir(), "2026-10-01T00-00-00Z")
	if err := MkdirOwnerOnly(snap); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(snap, "nested")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(inner, "ledger.jsonl")
	if err := os.WriteFile(ledger, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	grantOwnUsersRead(t, ledger)
	if closed, err := RetainedClosedToOthers(snap); err != nil || closed {
		t.Fatalf("control: the guard's question reads the snapshot as closed (%v, %v)", closed, err)
	}
	before := readDACL(t, snap)

	changed, err := CloseRetainedToOthers(snap)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if granted := grantedAmong(readDACL(t, ledger), users); len(granted) != 0 {
		t.Fatalf("A FILE INSIDE A RETAINED SNAPSHOT STILL GRANTS %v", granted)
	}
	d := readDACL(t, ledger)
	if !d.protected {
		t.Fatalf("%s: not protected after its close", ledger)
	}
	trusted, err := ownerOnlyTrustees()
	if err != nil {
		t.Fatal(err)
	}
	if len(d.allowedSIDs()) != len(trusted) {
		t.Fatalf("%s grants %v; want the account, SYSTEM and Administrators, as the data folder does", ledger, d.allowedSIDs())
	}
	if after := readDACL(t, snap); after.protected != before.protected || len(after.entries) != len(before.entries) {
		t.Fatalf("the snapshot folder, already closed, was rewritten")
	}
	if closed, err := RetainedClosedToOthers(snap); err != nil || !closed {
		t.Fatalf("the guard's question after the close: %v, %v", closed, err)
	}
	if changed, err := CloseRetainedToOthers(snap); err != nil || changed {
		t.Fatalf("a second close: changed=%v err=%v; want false, nil", changed, err)
	}
}

func TestASealedRetainedBackupIsClosed(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	sealed := filepath.Join(t.TempDir(), "2026-11-01T00-00-00Z.age")
	if err := os.WriteFile(sealed, []byte("age"), 0o600); err != nil {
		t.Fatal(err)
	}
	grantOwnUsersRead(t, sealed)
	changed, err := CloseRetainedToOthers(sealed)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if granted := grantedAmong(readDACL(t, sealed), users); len(granted) != 0 {
		t.Fatalf("A SEALED RETAINED BACKUP STILL GRANTS %v", granted)
	}
	if ok, err := IsClosedToOthers(sealed); err != nil || !ok {
		t.Fatalf("IsClosedToOthers after the close: %v, %v", ok, err)
	}
}

func TestAJunctionInARetainedBackupIsRefused(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	base := t.TempDir()
	target := filepath.Join(base, "elsewhere")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	beyond := filepath.Join(target, "ledger.jsonl")
	if err := os.WriteFile(beyond, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	grantOwnUsersRead(t, beyond)
	snap := filepath.Join(base, "snap")
	if err := os.Mkdir(snap, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{filepath.Join(base, "linked"), filepath.Join(snap, "inner")} {
		out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, target).CombinedOutput()
		if err != nil {
			t.Fatalf("a junction %s: %v: %s", link, err, out)
		}
	}
	for _, entry := range []string{filepath.Join(base, "linked"), snap} {
		if _, err := CloseRetainedToOthers(entry); !errors.Is(err, ErrLinkOrJunction) {
			t.Errorf("the close of %s: %v; want ErrLinkOrJunction", entry, err)
		}
		if _, err := RetainedClosedToOthers(entry); !errors.Is(err, ErrLinkOrJunction) {
			t.Errorf("the guard's question of %s: %v; want ErrLinkOrJunction", entry, err)
		}
	}
	if len(grantedAmong(readDACL(t, beyond), users)) == 0 {
		t.Fatalf("A JUNCTION WAS FOLLOWED: %s lost its grant", beyond)
	}
}

func TestOneUncloseablePartDoesNotKeepItsSiblingOpen(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	snap := filepath.Join(t.TempDir(), "2026-10-01T00-00-00Z")
	if err := MkdirOwnerOnly(snap); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(snap, "a-ledger.jsonl"), filepath.Join(snap, "b-aii.db")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		grantOwnUsersRead(t, p)
	}
	prev := closeRetainedThrough
	t.Cleanup(func() { closeRetainedThrough = prev })
	closeRetainedThrough = func(h windows.Handle, path string, dir bool) error {
		if path == first {
			return errors.New("refused for the test")
		}
		return prev(h, path, dir)
	}
	changed, err := CloseRetainedToOthers(snap)
	if err == nil || !changed {
		t.Fatalf("changed=%v err=%v; want true and the first file's failure", changed, err)
	}
	if granted := grantedAmong(readDACL(t, second), users); len(granted) != 0 {
		t.Fatalf("A CLOSABLE SIBLING WAS LEFT OPEN BEHIND ONE THAT COULD NOT BE CLOSED: %s grants %v", second, granted)
	}
	if len(grantedAmong(readDACL(t, first), users)) == 0 {
		t.Fatal("control: the file the seam refused was closed")
	}
	if closed, err := RetainedClosedToOthers(snap); err != nil || closed {
		t.Fatalf("the entry reads closed (%v, %v); it must not be counted", closed, err)
	}
}

func TestAnEntryHoldingAFileWithAnotherNameIsLeftWhole(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	base := t.TempDir()
	outside := filepath.Join(base, "outside.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(base, "snap")
	if err := os.Mkdir(snap, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(snap, "ledger.jsonl")); err != nil {
		t.Skipf("no second name can be made here: %v", err)
	}
	sibling := filepath.Join(snap, "aii.db")
	if err := os.WriteFile(sibling, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	grantOwnUsersRead(t, sibling)
	beforeSnap := readDACL(t, snap)
	if _, err := CloseRetainedToOthers(snap); !errors.Is(err, ErrSharedFile) {
		t.Fatalf("the close: %v; want ErrSharedFile", err)
	}
	if _, err := RetainedClosedToOthers(snap); !errors.Is(err, ErrSharedFile) {
		t.Fatalf("the guard's question: %v; want ErrSharedFile", err)
	}
	if len(grantedAmong(readDACL(t, sibling), users)) == 0 {
		t.Fatal("AN ENTRY HOLDING A SHARED FILE WAS CHANGED IN PART")
	}
	if after := readDACL(t, snap); after.protected != beforeSnap.protected || len(after.entries) != len(beforeSnap.entries) {
		t.Fatal("THE FOLDER ABOVE A SHARED FILE WAS REWRITTEN")
	}
}

func securityOf(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read the security of %s: %v", path, err)
	}
	return string(unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length()))
}

func TestTheDataFolderCloseDoesNotReachAFileThroughAnotherName(t *testing.T) {
	t.Run("a file with another name", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, elsewhere)
		outside := filepath.Join(elsewhere, "outside.jsonl")
		if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		data := filepath.Join(t.TempDir(), "data")
		makeOpenDir(t, data)
		inside := filepath.Join(data, "backups", "2026-10-01T00-00-00Z", "ledger.jsonl")
		if err := os.MkdirAll(filepath.Dir(inside), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(outside, inside); err != nil {
			t.Skipf("no second name can be made here: %v", err)
		}
		if readDACL(t, outside).protected {
			t.Fatal("control: the shared file does not inherit; the close could not reach it")
		}
		before := securityOf(t, outside)
		if _, err := CloseOwnerOnlyDir(data); !errors.Is(err, ErrSharedFile) {
			t.Fatalf("the close: %v; want ErrSharedFile", err)
		}
		if securityOf(t, outside) != before {
			t.Fatal("A FILE'S OTHER NAME HAD ITS PERMISSIONS CHANGED BY THE DATA FOLDER'S CLOSE")
		}
		if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
			t.Fatalf("the folder was closed (%v, %v); it is to be left as it is", ok, err)
		}
	})
	t.Run("a junction", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, target)
		data := filepath.Join(t.TempDir(), "data")
		makeOpenDir(t, data)
		link := filepath.Join(data, "linked")
		if out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("a junction: %v: %s", err, out)
		}
		before := securityOf(t, target)
		if _, err := CloseOwnerOnlyDir(data); !errors.Is(err, ErrLinkOrJunction) {
			t.Fatalf("the close: %v; want ErrLinkOrJunction", err)
		}
		if securityOf(t, target) != before {
			t.Fatal("WHAT A JUNCTION LEADS TO HAD ITS PERMISSIONS CHANGED BY THE DATA FOLDER'S CLOSE")
		}
	})
}

func junctionTo(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("a junction %s: %v: %s", link, err, out)
	}
}

func TestADataFolderHoldingAJunctionThatStaysInsideIsClosed(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, data)
	dest := filepath.Join(data, "plugins-data", ".by-id", "ab12")
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(dest, "state.db")
	if err := os.WriteFile(kept, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(data, "plugins-data", "id_x")
	junctionTo(t, alias, dest)
	if closed, err := IsClosedToOthers(kept); err != nil || closed {
		t.Fatalf("control: %s reads as closed (%v, %v); the close would have nothing to show", kept, closed, err)
	}

	changed, err := CloseOwnerOnlyDir(data)
	if err != nil || !changed {
		t.Fatalf("the close: changed=%v, %v; want the folder closed", changed, err)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("THE DATA FOLDER IS STILL OPEN (%v, %v) BECAUSE IT HOLDS A PLUGIN'S OWN JUNCTION", ok, err)
	}
	if closed, err := IsClosedToOthers(kept); err != nil || !closed {
		t.Fatalf("what the junction leads to is still open (%v, %v)", closed, err)
	}
	if got, err := os.ReadFile(filepath.Join(alias, "state.db")); err != nil || string(got) != "kept\n" {
		t.Fatalf("through the junction: %q, %v; the junction no longer leads to its folder", got, err)
	}
	through, err := os.Stat(alias)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(through, direct) {
		t.Fatal("the junction leads somewhere else after the close")
	}
}

func TestADataFolderHoldingAJunctionBackOnItselfIsLeftAsItIs(t *testing.T) {
	for _, c := range []struct{ name, link, target string }{
		{"to the folder being closed", "loop", ""},
		{"to the folder it is in", filepath.Join("a", "b"), "a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := filepath.Join(t.TempDir(), "data")
			makeOpenDir(t, data)
			if err := os.MkdirAll(filepath.Join(data, "a"), 0o700); err != nil {
				t.Fatal(err)
			}
			junctionTo(t, filepath.Join(data, c.link), filepath.Join(data, c.target))
			if changed, err := CloseOwnerOnlyDir(data); !errors.Is(err, ErrLinkOrJunction) || changed {
				t.Fatalf("the close: changed=%v, %v; want ErrLinkOrJunction and nothing changed", changed, err)
			}
			if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
				t.Fatalf("the folder was closed (%v, %v); it is to be left as it is", ok, err)
			}
		})
	}
}

func TestAHeldRootCannotBeRenamedUntilItIsReleased(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	backups := filepath.Join(data, "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(data, "backups-moved")
	release, err := HoldRetainedRoots(data, backups)
	if err != nil {
		t.Fatalf("the hold: %v", err)
	}
	if err := os.Rename(backups, moved); err == nil {
		release()
		t.Fatal("THE BACKUPS FOLDER WAS RENAMED WHILE IT WAS HELD")
	}
	if err := os.Remove(backups); err == nil {
		release()
		t.Fatal("THE BACKUPS FOLDER WAS REMOVED WHILE IT WAS HELD")
	}
	release()
	if err := os.Rename(backups, moved); err != nil {
		t.Fatalf("control: after the release the folder still cannot be renamed: %v", err)
	}
}
