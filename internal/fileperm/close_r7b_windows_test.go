//go:build windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func ownerChangesAfter(t *testing.T, file string, real int) *int {
	t.Helper()
	other := anotherAccount(t)
	prev := entryOwner
	t.Cleanup(func() { entryOwner = prev })
	n := new(int)
	entryOwner = func(h windows.Handle, path string) (*windows.SID, error) {
		if path != file {
			return prev(h, path)
		}
		*n++
		if *n <= real {
			return prev(h, path)
		}
		return other, nil
	}
	return n
}

func TestAnOwnerThatChangedAfterTheEntryWasReadLeavesTheFolderAsItIs(t *testing.T) {
	data, sub := dataWithAFolder(t)
	file := filepath.Join(data, "aii.db")
	readings := ownerChangesAfter(t, file, 1)
	n := countCloses(t, true)
	paths := []string{data, sub, file}
	before := securityOfAll(t, paths...)
	changed, err := CloseOwnerOnlyDir(data)
	var named *os.PathError
	if changed || !errors.Is(err, ErrEntryOfAnother) || !errors.As(err, &named) || named.Path != file {
		t.Fatalf("AN OWNER THAT CHANGED AFTER THE ENTRY WAS READ WAS NOT SEEN: changed=%v err=%v after %d readings of its owner; want false and ErrEntryOfAnother naming %s", changed, err, *readings, file)
	}
	if *n != 0 {
		t.Fatalf("THE PERMISSIONS WERE WRITTEN (%d writes) over an entry whose owner had changed", *n)
	}
	after := securityOfAll(t, paths...)
	for _, p := range paths {
		if after[p] != before[p] {
			t.Errorf("the security of %s changed", p)
		}
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
		t.Fatalf("the folder was closed (%v, %v); it is to be left as it is", ok, err)
	}
	if *readings < 3 {
		t.Fatalf("control: the owner of %s was read %d times; want at least 3 (the first read, the comparison before the write, the read that followed it)", file, *readings)
	}
}

func TestAnOwnerThatChangedBeforeThePermissionsLandedIsSaidAfterThem(t *testing.T) {
	data, _ := dataWithAFolder(t)
	file := filepath.Join(data, "aii.db")
	readings := ownerChangesAfter(t, file, 2)
	changed, err := CloseOwnerOnlyDir(data)
	var named *os.PathError
	if !changed || !errors.Is(err, ErrEntryOfAnother) || !errors.As(err, &named) || named.Path != file {
		t.Fatalf("AN OWNER THAT CHANGED BEFORE THE PERMISSIONS LANDED WAS NOT SAID: changed=%v err=%v after %d readings of its owner; want true and ErrEntryOfAnother naming %s", changed, err, *readings, file)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("the folder is not closed (%v, %v)", ok, err)
	}
}

func TestAnOwnerThatStaysTheSameIsReadAgainAndTheFolderIsClosed(t *testing.T) {
	data, _ := dataWithAFolder(t)
	file := filepath.Join(data, "aii.db")
	readings := ownerChangesAfter(t, file, 1<<30)
	if changed, err := CloseOwnerOnlyDir(data); !changed || err != nil {
		t.Fatalf("changed=%v err=%v; want true, nil", changed, err)
	}
	if *readings != 3 {
		t.Fatalf("the owner of %s was read %d times; want 3: when it is read, before the write, after the write", file, *readings)
	}
}

func TestAnEntryThisAccountMayNotExamineIsItsOwnError(t *testing.T) {
	for _, c := range []struct {
		name       string
		refuse     func(t *testing.T, theirs string)
		unexamined bool
	}{
		{"the open to read its permissions is refused", func(t *testing.T, theirs string) {
			prev := openEntry
			t.Cleanup(func() { openEntry = prev })
			openEntry = func(parent windows.Handle, name string, access, share, options uint32) (windows.Handle, error) {
				if name == filepath.Base(theirs) && access&windows.READ_CONTROL != 0 {
					return 0, windows.STATUS_ACCESS_DENIED
				}
				return prev(parent, name, access, share, options)
			}
		}, true},
		{"the reading of who owns it is refused", func(t *testing.T, theirs string) {
			ownersAre(t, map[string]any{theirs: error(&os.PathError{Op: "read owner", Path: theirs, Err: windows.ERROR_ACCESS_DENIED})})
		}, true},
		{"the reading of who owns it fails otherwise", func(t *testing.T, theirs string) {
			ownersAre(t, map[string]any{theirs: error(&os.PathError{Op: "read owner", Path: theirs, Err: windows.ERROR_INVALID_HANDLE})})
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			data, sub := dataWithAFolder(t)
			theirs := filepath.Join(sub, "x.json")
			c.refuse(t, theirs)
			n := countCloses(t, true)
			changed, err := CloseOwnerOnlyDir(data)
			if changed || err == nil || errors.Is(err, ErrEntryOfAnother) || *n != 0 {
				t.Fatalf("changed=%v err=%v writes=%d; want false, an error that is not ErrEntryOfAnother, 0", changed, err, *n)
			}
			var named *os.PathError
			if got := errors.Is(err, ErrEntryUnexamined); got != c.unexamined || (got && (!errors.As(err, &named) || named.Path != theirs)) {
				t.Fatalf("err=%v: ErrEntryUnexamined is %v, want %v, naming %s", err, got, c.unexamined, theirs)
			}
			if c.unexamined && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Fatalf("the system's own error was dropped: %v", err)
			}
			if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
				t.Fatalf("THE FOLDER WAS CLOSED OVER AN ENTRY THAT COULD NOT BE EXAMINED (%v, %v)", ok, err)
			}
		})
	}
}
