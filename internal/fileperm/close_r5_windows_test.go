//go:build windows

package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func dataWithAFolder(t *testing.T) (data, sub string) {
	t.Helper()
	data = filepath.Join(t.TempDir(), "data")
	makeOpenDir(t, data)
	sub = filepath.Join(data, "plugins-data")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(data, "aii.db"), filepath.Join(sub, "x.json")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return data, sub
}

func TestANewEntryDuringTheFirstReadOnlyIsClosedOnTheSecond(t *testing.T) {
	data, sub := dataWithAFolder(t)
	passes := 0
	between(t, &afterTheRead, func() {
		passes++
		if passes == 1 {
			if err := os.WriteFile(filepath.Join(sub, "late.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
	changed, err := CloseOwnerOnlyDir(data)
	if err != nil || !changed || passes != 2 {
		t.Fatalf("changed=%v err=%v passes=%d; want true, nil, 2: a file that came during the first read only does not refuse the close", changed, err, passes)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("the folder is not closed (%v, %v)", ok, err)
	}
}

func TestANewEntryDuringEveryReadIsRefusedAfterTheThird(t *testing.T) {
	data, sub := dataWithAFolder(t)
	passes := 0
	between(t, &afterTheRead, func() {
		passes++
		if err := os.WriteFile(filepath.Join(sub, fmt.Sprintf("late-%d.txt", passes)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	changed, err := CloseOwnerOnlyDir(data)
	if !errors.Is(err, ErrChangedDuringClose) || changed || passes != 3 {
		t.Fatalf("changed=%v err=%v passes=%d; want false, ErrChangedDuringClose, 3", changed, err, passes)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("the folder was closed (%v, %v); it is to be left as it is", ok, err)
	}
}

func beforeTheWrite(t *testing.T, add func()) {
	t.Helper()
	prev := closeDir
	t.Cleanup(func() { closeDir = prev })
	closeDir = func(h *heldDir) error {
		add()
		return prev(h)
	}
}

func TestAnEntryThatCameBeforeThePermissionsLandedIsReadAfterThem(t *testing.T) {
	closed := func(t *testing.T, data string) {
		t.Helper()
		if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
			t.Fatalf("the folder is not closed (%v, %v)", ok, err)
		}
	}
	t.Run("a plain file", func(t *testing.T) {
		data, sub := dataWithAFolder(t)
		beforeTheWrite(t, func() {
			if err := os.WriteFile(filepath.Join(sub, "late.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		if changed, err := CloseOwnerOnlyDir(data); err != nil || !changed {
			t.Fatalf("changed=%v err=%v; want true, nil: a plain file found at the start is left, and so is one that came", changed, err)
		}
		closed(t, data)
	})
	t.Run("a junction leading out", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, target)
		data, _ := dataWithAFolder(t)
		before := securityOf(t, target)
		beforeTheWrite(t, func() { junctionTo(t, filepath.Join(data, "late"), target) })
		changed, err := CloseOwnerOnlyDir(data)
		if !changed || !errors.Is(err, ErrLinkOrJunction) {
			t.Fatalf("A JUNCTION THAT CAME BEFORE THE PERMISSIONS LANDED WAS NOT SAID: changed=%v err=%v; want true, ErrLinkOrJunction", changed, err)
		}
		t.Logf("what the junction leads to had its permissions changed by the write: %v", securityOf(t, target) != before)
		closed(t, data)
	})
	t.Run("a file gains a name outside", func(t *testing.T) {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		openFolder(t, elsewhere)
		outside := filepath.Join(elsewhere, "outside.db")
		data, _ := dataWithAFolder(t)
		before := ""
		beforeTheWrite(t, func() {
			if err := os.Link(filepath.Join(data, "aii.db"), outside); err != nil {
				t.Skipf("no second name can be made here: %v", err)
			}
			before = securityOf(t, outside)
		})
		changed, err := CloseOwnerOnlyDir(data)
		if !changed || !errors.Is(err, ErrSharedFile) {
			t.Fatalf("A NAME A FILE GAINED BEFORE THE PERMISSIONS LANDED WAS NOT SAID: changed=%v err=%v; want true, ErrSharedFile", changed, err)
		}
		t.Logf("the other name had its permissions changed by the write: %v", securityOf(t, outside) != before)
		closed(t, data)
	})
}

type askedOf struct {
	name                   string
	access, share, options uint32
	err                    error
}

func recordOpens(t *testing.T, before func(name string)) *[]askedOf {
	t.Helper()
	var opens []askedOf
	prev := openEntry
	t.Cleanup(func() { openEntry = prev })
	openEntry = func(parent windows.Handle, name string, access, share, options uint32) (windows.Handle, error) {
		if before != nil {
			before(name)
		}
		h, err := prev(parent, name, access, share, options)
		opens = append(opens, askedOf{name, access, share, options, err})
		return h, err
	}
	return &opens
}

func TestAFileInsideIsNeverOpenedToListItAndSharesEverything(t *testing.T) {
	data, _ := dataWithAFolder(t)
	opens := recordOpens(t, nil)
	if changed, err := CloseOwnerOnlyDir(data); err != nil || !changed {
		t.Fatalf("changed=%v err=%v; want true, nil", changed, err)
	}
	files, folderHeld := 0, false
	for i, o := range *opens {
		switch o.name {
		case "aii.db", "x.json":
			files++
			if o.access&windows.FILE_LIST_DIRECTORY != 0 || o.options&windows.FILE_DIRECTORY_FILE != 0 {
				t.Fatalf("A FILE WAS OPENED ASKING TO LIST IT: open %d of %s asked access %#x options %#x", i, o.name, o.access, o.options)
			}
			if o.err != nil {
				t.Fatalf("an open of a file failed, as a wasted first try does: open %d of %s: %v", i, o.name, o.err)
			}
			if o.share != shareAll {
				t.Fatalf("a file was opened without sharing everything: open %d of %s shares %#x", i, o.name, o.share)
			}
		case "plugins-data":
			if o.options&windows.FILE_DIRECTORY_FILE != 0 {
				folderHeld = o.err == nil && o.access&windows.FILE_LIST_DIRECTORY != 0 && o.share&windows.FILE_SHARE_DELETE == 0
			}
		}
	}
	if files < 2 || !folderHeld {
		t.Fatalf("control: %d opens of the two files, the folder inside held to list without sharing delete: %v; want at least 2, true", files, folderHeld)
	}
}

func TestAnEntryWhoseKindChangedSinceTheListingIsOpenedAsWhatItIs(t *testing.T) {
	for _, c := range []struct {
		name   string
		make   func(string) error
		remake func(string) error
	}{
		{"a file that became a folder", func(p string) error { return os.WriteFile(p, []byte("x"), 0o600) }, func(p string) error { return os.Mkdir(p, 0o700) }},
		{"a folder that became a file", func(p string) error { return os.Mkdir(p, 0o700) }, func(p string) error { return os.WriteFile(p, []byte("x"), 0o600) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			data, _ := dataWithAFolder(t)
			entry := filepath.Join(data, "flip")
			if err := c.make(entry); err != nil {
				t.Fatal(err)
			}
			flipped := false
			opens := recordOpens(t, func(name string) {
				if name != "flip" || flipped {
					return
				}
				flipped = true
				if err := os.Remove(entry); err != nil {
					t.Fatal(err)
				}
				if err := c.remake(entry); err != nil {
					t.Fatal(err)
				}
			})
			changed, err := CloseOwnerOnlyDir(data)
			if err != nil || !changed {
				t.Fatalf("changed=%v err=%v; want true, nil: the entry is opened as what it is now", changed, err)
			}
			tries := 0
			for _, o := range *opens {
				if o.name == "flip" && o.options&(windows.FILE_DIRECTORY_FILE|windows.FILE_NON_DIRECTORY_FILE) != 0 {
					tries++
				}
			}
			if !flipped || tries < 2 {
				t.Fatalf("control: the entry changed kind: %v, opens of it as a kind: %d; want true and the fallback's second open", flipped, tries)
			}
		})
	}
}

func anothers(t *testing.T, path string) {
	t.Helper()
	prev := ownerThrough
	t.Cleanup(func() { ownerThrough = prev })
	ownerThrough = func(h windows.Handle, p string) ([]*windows.SID, error) {
		if path == "" || p == path {
			return nil, ErrOwnedByAnother
		}
		return prev(h, p)
	}
}

func TestADataFolderOfAnotherAccountIsSaidAsThatAndNothingInsideIsOpened(t *testing.T) {
	data, _ := dataWithAFolder(t)
	anothers(t, "")
	opens := recordOpens(t, nil)
	n := countCloses(t, true)
	changed, err := CloseOwnerOnlyDir(data)
	if !errors.Is(err, ErrOwnedByAnother) || errors.Is(err, windows.ERROR_ACCESS_DENIED) || changed {
		t.Fatalf("changed=%v err=%v; want false and ErrOwnedByAnother, not access denied", changed, err)
	}
	if len(*opens) != 0 || *n != 0 {
		t.Fatalf("THE TREE OF A FOLDER OF ANOTHER ACCOUNT WAS WALKED: %d opens inside it, %d closes", len(*opens), *n)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("the folder was closed (%v, %v)", ok, err)
	}
}

func TestAHeldFolderOfAnotherAccountThatMayNotBeWrittenIsNotSaidAsAccessDenied(t *testing.T) {
	data, _ := dataWithAFolder(t)
	h, err := holdDir(data)
	if err != nil {
		t.Fatal(err)
	}
	defer h.release()
	h.writable = false
	if err := h.close(); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("control: this account's folder that may not be written: %v; want access denied", err)
	}
	anothers(t, "")
	if err := h.close(); !errors.Is(err, ErrOwnedByAnother) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("the write: %v; want ErrOwnedByAnother, not access denied", err)
	}
}

func TestARetainedEntryOfAnotherAccountIsSaidAsThatNotAsAccessDenied(t *testing.T) {
	users := map[string]*windows.SID{"Users": wellKnown(t, windows.WinBuiltinUsersSid)}
	snap := filepath.Join(t.TempDir(), "2026-10-01T00-00-00Z")
	if err := MkdirOwnerOnly(snap); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(snap, "ledger.jsonl")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	grantOwnUsersRead(t, file)
	prev := openRetainedEntry
	t.Cleanup(func() { openRetainedEntry = prev })
	openRetainedEntry = func(path string, fix bool) (windows.Handle, windows.ByHandleFileInformation, bool, error) {
		h, info, writable, err := prev(path, fix)
		if path == file {
			writable = false
		}
		return h, info, writable, err
	}
	if _, err := CloseRetainedToOthers(snap); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("control: this account's entry that may not be written: %v; want access denied", err)
	}
	anothers(t, file)
	changed, err := CloseRetainedToOthers(snap)
	if !errors.Is(err, ErrOwnedByAnother) || errors.Is(err, windows.ERROR_ACCESS_DENIED) || changed {
		t.Fatalf("changed=%v err=%v; want false and ErrOwnedByAnother, not access denied", changed, err)
	}
	if len(grantedAmong(readDACL(t, file), users)) == 0 {
		t.Fatal("an entry said to be another account's was written")
	}
}

func TestARefusedRetainedFolderIsNotDescendedInto(t *testing.T) {
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	openFolder(t, elsewhere)
	outside := filepath.Join(elsewhere, "outside.jsonl")
	parent := filepath.Join(t.TempDir(), "open")
	openFolder(t, parent)
	snap := filepath.Join(parent, "2026-10-01T00-00-00Z")
	if err := os.Mkdir(snap, 0o700); err != nil {
		t.Fatal(err)
	}
	file, sibling := filepath.Join(snap, "ledger.jsonl"), filepath.Join(snap, "aii.db")
	for _, p := range []string{file, sibling} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	grantOwnUsersRead(t, sibling)
	if closed, err := RetainedClosedToOthers(sibling); err != nil || closed {
		t.Fatalf("control: the sibling reads closed (%v, %v); the write pass would have nothing to do to it", closed, err)
	}
	beforeSibling, beforeSnap, beforeOutside := securityOf(t, sibling), securityOf(t, snap), ""
	prev := afterRetainedRead
	t.Cleanup(func() { afterRetainedRead = prev })
	afterRetainedRead = func() {
		if err := os.Link(file, outside); err != nil {
			t.Skipf("no second name can be made here: %v", err)
		}
		beforeOutside = securityOf(t, outside)
	}
	changed, err := CloseRetainedToOthers(snap)
	if !errors.Is(err, ErrSharedFile) {
		t.Fatalf("the close: %v; want ErrSharedFile", err)
	}
	if changed {
		t.Error("changed is true: SOMETHING UNDER A REFUSED FOLDER WAS WRITTEN")
	}
	if securityOf(t, sibling) != beforeSibling {
		t.Error("THE FILE BESIDE THE ONE THAT REFUSED ITS FOLDER WAS WRITTEN: a refused folder was descended into")
	}
	if securityOf(t, snap) != beforeSnap || securityOf(t, outside) != beforeOutside {
		t.Error("the refused folder, or the name outside it, was written")
	}
}
