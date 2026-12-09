package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnInspectionThatCouldNotBeFinishedIsAPartOfItsOwnInTheAnswer(t *testing.T) {
	type look interface{ InspectionNotFinished() bool }
	type back interface{ ReadBackNotShown() bool }
	const none, notAsked, moved = 0, 1, 2
	for _, c := range []struct {
		name   string
		named  int
		entry  bool
		marked bool
	}{
		{"a listing error and the name as it was", none, false, true},
		{"a listing error and a name that could not be checked", notAsked, false, true},
		{"a listing error and a name that moved", moved, false, true},
		{"an entry found and the name as it was", none, true, false},
		{"an entry found and a name that could not be checked", notAsked, true, false},
		{"an entry found and a name that moved", moved, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			makeOpenDir(t, dir)
			prevSettled := settledDir
			t.Cleanup(func() { settledDir = prevSettled })
			listing := &os.PathError{Op: "readdir", Path: filepath.Join(dir, "sub"), Err: errors.New("LOOKWORD refused for the test")}
			var name error
			settledDir = func(*heldDir) error {
				switch c.named {
				case notAsked:
					name = &os.PathError{Op: "open", Path: dir, Err: fmt.Errorf("%w: %w", ErrNameNotAsked, errors.New("NAMEWORD"))}
				case moved:
					name = &os.PathError{Op: "close", Path: dir, Err: fmt.Errorf("%w: %w", ErrRootMoved, errors.New("NAMEWORD"))}
				}
				var inside error = listing
				if c.entry {
					inside = &os.PathError{Op: "close", Path: filepath.Join(dir, "sub", "late"), Err: ErrLinkOrJunction}
				}
				if name == nil {
					return inside
				}
				return fmt.Errorf("%w; and inside the folder that was being closed: %w", name, inside)
			}
			changed, err := CloseOwnerOnlyDir(dir)
			if !changed || err == nil {
				t.Fatalf("control: changed=%v err=%v; want a write and an error", changed, err)
			}
			var l look
			got := errors.As(err, &l) && l.InspectionNotFinished()
			if got != c.marked {
				t.Fatalf("AN INSPECTION THAT COULD NOT BE FINISHED IS NOT A PART OF ITS OWN IN THE ANSWER, OR AN ENTRY FOUND WAS MARKED AS ONE: marked=%v, want %v; err=%v", got, c.marked, err)
			}
			if c.marked {
				part, ok := l.(error)
				if !ok || part.Error() != listing.Error() {
					t.Fatalf("THE INSPECTION'S PART DOES NOT CARRY THE INSPECTION'S OWN ERROR AND NOTHING ELSE: %v; want %v", l, listing)
				}
				if strings.Contains(part.Error(), "NAMEWORD") {
					t.Fatalf("THE INSPECTION'S PART CARRIES THE NAME'S ERROR: %v", part)
				}
				if !errors.Is(err, listing) {
					t.Fatalf("the listing error was lost from the answer: %v", err)
				}
			}
			var b back
			if errors.As(err, &b) && b.ReadBackNotShown() {
				t.Fatalf("PERMISSIONS THAT READ BACK AS REQUIRED WERE MARKED AS A READ BACK THAT WAS NOT SHOWN: %v", err)
			}
			if c.named == notAsked && !errors.Is(err, ErrNameNotAsked) || c.named == moved && !errors.Is(err, ErrRootMoved) {
				t.Fatalf("THE NAME'S OUTCOME WAS LOST BESIDE WHAT IS INSIDE: %v", err)
			}
			if c.named == none && (errors.Is(err, ErrNameNotAsked) || errors.Is(err, ErrRootMoved)) {
				t.Fatalf("a name that was as it was is said moved or not checked: %v", err)
			}
			if c.entry != errors.Is(err, ErrLinkOrJunction) {
				t.Fatalf("WHAT WAS FOUND INSIDE DOES NOT FOLLOW WHAT THE COMPARISON ANSWERED: an entry=%v, err=%v", c.entry, err)
			}
			if ok, rerr := IsOwnerOnlyDir(dir); rerr != nil || !ok {
				t.Fatalf("control: the folder does not read closed after the write (%v, %v)", ok, rerr)
			}
		})
	}
}

func TestADirectoryNotFoundClosedIsNotSaidOpenToOtherAccounts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kept")
	makeOpenDir(t, dir)
	err := EnsureOwnerOnlyDir(dir)
	if !errors.Is(err, ErrNotOwnerOnly) {
		t.Fatalf("control: a directory that is there and not closed was not refused as that: %v", err)
	}
	if want := "the directory was not found closed to other accounts: " + dir; err.Error() != want {
		t.Fatalf("THE REFUSAL OF A DIRECTORY NOT FOUND CLOSED DOES NOT SAY WHAT WAS READ: %q; want %q", err, want)
	}
	if strings.Contains(err.Error(), "is open to other accounts") {
		t.Fatalf("A DIRECTORY THAT WAS NOT FOUND CLOSED WAS SAID OPEN TO OTHER ACCOUNTS, WHICH WAS NOT SEEN: %v", err)
	}
}
