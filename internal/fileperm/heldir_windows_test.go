//go:build windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func between(t *testing.T, seam *func(), f func()) {
	t.Helper()
	prev := *seam
	t.Cleanup(func() { *seam = prev })
	*seam = f
}

func once(f func()) func() {
	done := false
	return func() {
		if !done {
			done = true
			f()
		}
	}
}

func TestADataFolderChangedBetweenTheReadAndTheWriteIsLeftAsItIs(t *testing.T) {
	stillOpen := func(t *testing.T, data string) {
		t.Helper()
		if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
			t.Fatalf("the folder was closed (%v, %v); it is to be left as it is", ok, err)
		}
	}
	t.Run("a junction leading out is added", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, target)
		child := filepath.Join(target, "child.txt")
		if err := os.WriteFile(child, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if readDACL(t, child).protected {
			t.Fatal("control: the file outside does not inherit; a close could not reach it")
		}
		data := filepath.Join(t.TempDir(), "data")
		makeOpenDir(t, data)
		if err := os.WriteFile(filepath.Join(data, "aii.db"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		beforeTarget, beforeChild := securityOf(t, target), securityOf(t, child)
		between(t, &afterTheRead, once(func() { junctionTo(t, filepath.Join(data, "late"), target) }))
		changed, err := CloseOwnerOnlyDir(data)
		if !errors.Is(err, ErrLinkOrJunction) || changed {
			t.Fatalf("changed=%v err=%v; want false, ErrLinkOrJunction: the second read finds the junction and refuses it as the first would have", changed, err)
		}
		if securityOf(t, target) != beforeTarget || securityOf(t, child) != beforeChild {
			t.Fatal("WHAT A JUNCTION ADDED AFTER THE READ LEADS TO HAD ITS PERMISSIONS CHANGED BY THE DATA FOLDER'S CLOSE")
		}
		stillOpen(t, data)
	})
	t.Run("a file gains a name outside", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, elsewhere)
		outside := filepath.Join(elsewhere, "outside.jsonl")
		data := filepath.Join(t.TempDir(), "data")
		makeOpenDir(t, data)
		inside := filepath.Join(data, "ledger.jsonl")
		if err := os.WriteFile(inside, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := ""
		between(t, &afterTheRead, once(func() {
			if err := os.Link(inside, outside); err != nil {
				t.Skipf("no second name can be made here: %v", err)
			}
			before = securityOf(t, outside)
		}))
		changed, err := CloseOwnerOnlyDir(data)
		if !errors.Is(err, ErrSharedFile) || changed {
			t.Fatalf("changed=%v err=%v; want false, ErrSharedFile: the second read finds the other name and refuses it as the first would have", changed, err)
		}
		if securityOf(t, outside) != before {
			t.Fatal("A NAME A FILE GAINED AFTER THE READ HAD ITS PERMISSIONS CHANGED BY THE DATA FOLDER'S CLOSE")
		}
		stillOpen(t, data)
	})
	t.Run("the name is led to another folder", func(t *testing.T) {
		name, _, second := throughAJunction(t)
		before := securityOf(t, second)
		between(t, &afterTheRead, once(func() { leadTo(t, filepath.Dir(name), filepath.Dir(second)) }))
		if changed, err := CloseOwnerOnlyDir(name); !errors.Is(err, ErrChangedDuringClose) || changed {
			t.Fatalf("changed=%v err=%v; want false, ErrChangedDuringClose", changed, err)
		}
		if securityOf(t, second) != before {
			t.Fatal("A FOLDER THAT WAS NEVER READ WAS WRITTEN BY A CLOSE THAT WAS REFUSED")
		}
	})
}

func throughAJunction(t *testing.T) (name, first, second string) {
	t.Helper()
	base := t.TempDir()
	for _, d := range []string{"first", "second"} {
		if err := os.Mkdir(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
		makeOpenDir(t, filepath.Join(base, d, "data"))
	}
	via := filepath.Join(base, "via")
	junctionTo(t, via, filepath.Join(base, "first"))
	return filepath.Join(via, "data"), filepath.Join(base, "first", "data"), filepath.Join(base, "second", "data")
}

func leadTo(t *testing.T, via, target string) {
	t.Helper()
	if err := os.Remove(via); err != nil {
		t.Fatalf("take the junction away: %v", err)
	}
	junctionTo(t, via, target)
}

func TestTheDataFolderWriteGoesToTheFolderThatWasReadNotToItsName(t *testing.T) {
	name, first, second := throughAJunction(t)
	before := securityOf(t, second)
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		leadTo(t, filepath.Dir(name), filepath.Dir(second))
		return prev(h)
	}
	changed, err := CloseOwnerOnlyDir(name)

	var pe *os.PathError
	if !changed || !errors.Is(err, ErrRootMoved) || !errors.As(err, &pe) || pe.Path != name {
		t.Fatalf("changed=%v err=%v; want true and ErrRootMoved with %s: the folder that was read is closed, and its name leads elsewhere", changed, err, name)
	}
	if errors.Is(err, ErrLinkOrJunction) || errors.Is(err, ErrSharedFile) {
		t.Fatalf("a name that leads elsewhere was said as an entry inside: %v", err)
	}
	if securityOf(t, second) != before {
		t.Fatal("A FOLDER THAT WAS NEVER READ WAS WRITTEN: the close followed the name, not the handle")
	}
	if ok, err := IsOwnerOnlyDir(first); err != nil || !ok {
		t.Fatalf("the folder that was read is not closed (%v, %v)", ok, err)
	}
}

func TestAFolderInsideAHeldDataFolderCannotBeRenamed(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, data)
	sub := filepath.Join(data, "plugins-data")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	var renamed error
	between(t, &afterTheRead, func() { renamed = os.Rename(sub, filepath.Join(data, "moved")) })
	changed, err := CloseOwnerOnlyDir(data)
	if renamed == nil {
		t.Fatalf("A FOLDER INSIDE WAS RENAMED WHILE THE DATA FOLDER WAS HELD (the close then said changed=%v err=%v)", changed, err)
	}
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v; want true, nil: nothing changed, so the folder is closed", changed, err)
	}
}

func TestADataFolderHoldingAJunctionThatLeadsNowhereIsSaidAsUnverified(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, data)
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	junctionTo(t, filepath.Join(data, "linked"), gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	_, err := CloseOwnerOnlyDir(data)
	if !errors.Is(err, ErrUnverifiedJunction) || !errors.Is(err, ErrLinkOrJunction) {
		t.Fatalf("the close: %v; want ErrUnverifiedJunction, which is ErrLinkOrJunction too", err)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("the folder was closed (%v, %v); it is to be left as it is", ok, err)
	}
}

func TestARetainedFileThatGainsAnotherNameAfterTheReadIsLeftAsItIs(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	t.Run("a file with a grant of its own", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, elsewhere)
		outside := filepath.Join(elsewhere, "outside.jsonl")
		snap := filepath.Join(t.TempDir(), "2026-10-01T00-00-00Z")
		if err := MkdirOwnerOnly(snap); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(snap, "ledger.jsonl")
		if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		grantOwnUsersRead(t, file)
		before := ""
		between(t, &afterRetainedRead, func() {
			if err := os.Link(file, outside); err != nil {
				t.Skipf("no second name can be made here: %v", err)
			}
			before = securityOf(t, outside)
		})
		changed, err := CloseRetainedToOthers(snap)
		if !errors.Is(err, ErrSharedFile) || changed {
			t.Fatalf("changed=%v err=%v; want false, ErrSharedFile", changed, err)
		}
		if securityOf(t, outside) != before {
			t.Fatal("A NAME A RETAINED FILE GAINED AFTER THE READ HAD ITS PERMISSIONS CHANGED BY THE WRITE PASS")
		}
		if len(grantedAmong(readDACL(t, file), users)) == 0 {
			t.Fatal("the file was closed through its other name")
		}
	})
	t.Run("a file under a folder that is open", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, elsewhere)
		outside := filepath.Join(elsewhere, "outside.jsonl")
		parent := filepath.Join(t.TempDir(), "open")
		openFolder(t, parent)
		snap := filepath.Join(parent, "2026-10-01T00-00-00Z")
		if err := os.Mkdir(snap, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(snap, "ledger.jsonl")
		if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if readDACL(t, file).protected {
			t.Fatal("control: the file does not inherit; its folder's close could not reach it")
		}
		before := ""
		between(t, &afterRetainedRead, func() {
			if err := os.Link(file, outside); err != nil {
				t.Skipf("no second name can be made here: %v", err)
			}
			before = securityOf(t, outside)
		})
		if _, err := CloseRetainedToOthers(snap); !errors.Is(err, ErrSharedFile) {
			t.Fatalf("the close: %v; want ErrSharedFile", err)
		}
		if securityOf(t, outside) != before {
			t.Fatal("A NAME A RETAINED FILE GAINED AFTER THE READ HAD ITS PERMISSIONS CHANGED BY ITS FOLDER'S CLOSE")
		}
	})
}
