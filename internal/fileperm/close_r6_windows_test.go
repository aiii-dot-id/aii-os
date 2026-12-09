//go:build windows

package fileperm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func anotherAccount(t *testing.T) *windows.SID {
	t.Helper()
	sid, err := windows.StringToSid("S-1-5-21-1111111111-2222222222-3333333333-1001")
	if err != nil {
		t.Fatal(err)
	}
	trusted, err := ownerOnlyTrustees()
	if err != nil {
		t.Fatal(err)
	}
	for _, own := range trusted {
		if own.Equals(sid) {
			t.Fatalf("control: %v is this account, SYSTEM or Administrators", sid)
		}
	}
	return sid
}

func ownersAre(t *testing.T, who map[string]any) *[]string {
	t.Helper()
	prev := entryOwner
	t.Cleanup(func() { entryOwner = prev })
	asked := new([]string)
	entryOwner = func(h windows.Handle, path string) (*windows.SID, error) {
		*asked = append(*asked, path)
		switch a := who[path].(type) {
		case *windows.SID:
			return a, nil
		case error:
			return nil, a
		}
		return prev(h, path)
	}
	return asked
}

func securityOfAll(t *testing.T, paths ...string) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, p := range paths {
		all[p] = securityOf(t, p)
	}
	return all
}

func TestAnEntryOfAnotherAccountFoundAtTheStartLeavesTheFolderAsItIs(t *testing.T) {
	data, sub := dataWithAFolder(t)
	theirs := filepath.Join(sub, "x.json")
	asked := ownersAre(t, map[string]any{theirs: anotherAccount(t)})
	n := countCloses(t, true)
	paths := []string{data, sub, filepath.Join(data, "aii.db"), theirs}
	before := securityOfAll(t, paths...)
	changed, err := CloseOwnerOnlyDir(data)
	var named *os.PathError
	if changed || !errors.Is(err, ErrEntryOfAnother) || !errors.As(err, &named) || named.Path != theirs {
		t.Fatalf("AN ENTRY OF ANOTHER ACCOUNT DID NOT REFUSE THE CLOSE: changed=%v err=%v; want false and ErrEntryOfAnother naming %s (asked: %v)", changed, err, theirs, *asked)
	}
	if errors.Is(err, ErrOwnedByAnother) {
		t.Fatalf("the refusal is the folder's own (ErrOwnedByAnother): %v", err)
	}
	if *n != 0 {
		t.Fatalf("THE PERMISSIONS WERE WRITTEN (%d writes) with an entry of another account inside", *n)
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
}

func TestAnEntryOfSystemOrOfAdministratorsDoesNotRefuseTheClose(t *testing.T) {
	data, sub := dataWithAFolder(t)
	asked := ownersAre(t, map[string]any{
		filepath.Join(data, "aii.db"): wellKnown(t, windows.WinLocalSystemSid),
		sub:                           wellKnown(t, windows.WinBuiltinAdministratorsSid),
	})
	changed, err := CloseOwnerOnlyDir(data)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v; want true, nil: SYSTEM and Administrators may own an entry", changed, err)
	}
	if len(*asked) < 3 {
		t.Fatalf("control: the owner was asked of %v; want of the three entries inside", *asked)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("the folder is not closed (%v, %v)", ok, err)
	}
}

func TestAnEntryOfAnotherAccountThatCameBeforeThePermissionsLandedIsSaidAfterThem(t *testing.T) {
	data, sub := dataWithAFolder(t)
	late := filepath.Join(sub, "late.txt")
	ownersAre(t, map[string]any{late: anotherAccount(t)})
	beforeTheWrite(t, func() {
		if err := os.WriteFile(late, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	changed, err := CloseOwnerOnlyDir(data)
	var named *os.PathError
	if !changed || !errors.Is(err, ErrEntryOfAnother) || !errors.As(err, &named) || named.Path != late {
		t.Fatalf("AN ENTRY OF ANOTHER ACCOUNT THAT CAME BEFORE THE PERMISSIONS LANDED WAS NOT SAID: changed=%v err=%v; want true and ErrEntryOfAnother naming %s", changed, err, late)
	}
	if ok, err := IsOwnerOnlyDir(data); err != nil || !ok {
		t.Fatalf("the folder is not closed (%v, %v)", ok, err)
	}
}

func TestAnEntryWhoseOwnerCannotBeReadIsThatError(t *testing.T) {
	t.Run("at the start", func(t *testing.T) {
		data, sub := dataWithAFolder(t)
		theirs := filepath.Join(sub, "x.json")
		unread := &os.PathError{Op: "read owner", Path: theirs, Err: windows.ERROR_ACCESS_DENIED}
		ownersAre(t, map[string]any{theirs: error(unread)})
		n := countCloses(t, true)
		changed, err := CloseOwnerOnlyDir(data)
		if changed || !errors.Is(err, unread) || errors.Is(err, ErrEntryOfAnother) || *n != 0 {
			t.Fatalf("changed=%v err=%v writes=%d; want false, the reading's own error, 0", changed, err, *n)
		}
		if ok, err := IsOwnerOnlyDir(data); err != nil || ok {
			t.Fatalf("THE FOLDER WAS CLOSED OVER AN ENTRY WHOSE OWNER COULD NOT BE READ (%v, %v)", ok, err)
		}
	})
	t.Run("after the write", func(t *testing.T) {
		data, sub := dataWithAFolder(t)
		late := filepath.Join(sub, "late.txt")
		unread := &os.PathError{Op: "read owner", Path: late, Err: windows.ERROR_ACCESS_DENIED}
		ownersAre(t, map[string]any{late: error(unread)})
		beforeTheWrite(t, func() {
			if err := os.WriteFile(late, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		changed, err := CloseOwnerOnlyDir(data)
		if !changed || !errors.Is(err, unread) || errors.Is(err, ErrEntryOfAnother) {
			t.Fatalf("changed=%v err=%v; want true and the reading's own error", changed, err)
		}
	})
}

func TestWhoOwnsAnEntryIsReadThroughTheHandleItIsHeldBy(t *testing.T) {
	data, sub := dataWithAFolder(t)
	trusted, err := ownerOnlyTrustees()
	if err != nil {
		t.Fatal(err)
	}
	prev := entryOwner
	t.Cleanup(func() { entryOwner = prev })
	read := map[string]bool{}
	entryOwner = func(h windows.Handle, path string) (*windows.SID, error) {
		sid, err := prev(h, path)
		if err != nil || sid == nil {
			t.Errorf("THE OWNER OF %s COULD NOT BE READ THROUGH ITS HELD HANDLE: %v, %v", path, sid, err)
			return sid, err
		}
		own := false
		for _, s := range trusted {
			own = own || s.Equals(sid)
		}
		if !own {
			t.Errorf("control: %s, made by this test, reads as owned by %v", path, sid)
		}
		read[path] = true
		return sid, err
	}
	changed, err := CloseOwnerOnlyDir(data)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v; want true, nil", changed, err)
	}
	for _, p := range []string{filepath.Join(data, "aii.db"), sub, filepath.Join(sub, "x.json")} {
		if !read[p] {
			t.Errorf("the owner of %s was not asked", p)
		}
	}
}
