package fileperm

import (
	"errors"
	"testing"
)

func TestAJunctionIsPassedOverOnlyWhenItLeadsInsideTheFolderBeingClosed(t *testing.T) {
	const root = `\\?\Volume{7d1f3c2a-0000-0000-0000-100000000000}\Users\op\.aii\data`
	for _, c := range []struct {
		name        string
		own, target string
		want        bool
	}{
		{"a plugin's alias to its folder beside it", root + `\plugins-data\id_x`, root + `\plugins-data\.by-id\ab12`, true},
		{"to a folder elsewhere under the root", root + `\a\link`, root + `\b\c`, true},
		{"to the account's plugin store, outside", root + `\plugins-data\id_x`, `\\?\Volume{7d1f3c2a-0000-0000-0000-100000000000}\Users\op\.aii\plugins\ab12`, false},
		{"to a folder whose name only begins as the root's does", root + `\link`, root + `-old\kept`, false},
		{"to another volume", root + `\link`, `\\?\Volume{99999999-0000-0000-0000-100000000000}\Users\op\.aii\data\kept`, false},
		{"to the root itself", root + `\loop`, root, false},
		{"to the folder it is in", root + `\a\b`, root + `\a`, false},
		{"to a folder further up than the one it is in", root + `\a\b\c`, root + `\a`, false},
		{"to itself", root + `\a`, root + `\a`, false},
		{"to the root in other letter case", root + `\link`, `\\?\Volume{7d1f3c2a-0000-0000-0000-100000000000}\users\op\.aii\data\kept`, false},
		{"to nothing", root + `\link`, "", false},

		{"to the folder it is in, named in other letter case", root + `\a\b`, root + `\A`, false},
		{"to itself, named in other letter case", root + `\a`, root + `\A`, false},
		{"to a folder further up, named in other letter case", root + `\Plugins\x\y`, root + `\plugins`, false},
	} {
		if got := leadsInside(root, c.own, c.target); got != c.want {
			t.Errorf("%s: leadsInside = %v, want %v", c.name, got, c.want)
		}
	}
	if leadsInside("", `\a`, `\b`) {
		t.Error("an unresolved root: a junction was passed over")
	}
}

func TestTwoReadingsOfAFolderAreTheSameOnlyNameForName(t *testing.T) {
	for _, c := range []struct {
		what      string
		read, now []string
		name      string
		changed   bool
	}{
		{"nothing in either", nil, nil, "", false},
		{"the same names in another order", []string{"b", "a", "c"}, []string{"c", "b", "a"}, "", false},
		{"one came", []string{"a", "c"}, []string{"a", "late", "c"}, "late", true},
		{"one came into an empty folder", nil, []string{"late"}, "late", true},
		{"one went", []string{"a", "b", "c"}, []string{"a", "c"}, "b", true},
		{"one was put in another's place", []string{"a", "b"}, []string{"a", "z"}, "b", true},
		{"a name differing in case", []string{"Ledger"}, []string{"ledger"}, "Ledger", true},
		{"one listed twice", []string{"a"}, []string{"a", "a"}, "a", true},
	} {
		if name, changed := firstChangedName(c.read, c.now); name != c.name || changed != c.changed {
			t.Errorf("%s: %q, %v; want %q, %v", c.what, name, changed, c.name, c.changed)
		}
	}
}

func TestAnEntryIsStillAsReadOnlyAsTheSameFileOfTheSameKindWithOneName(t *testing.T) {
	file := seenEntry{volume: 7, high: 1, low: 2, links: 1}
	folder := seenEntry{volume: 7, high: 1, low: 3, dir: true, links: 1}
	junction := seenEntry{volume: 7, high: 1, low: 4, dir: true, redirect: true, links: 1}
	with := func(e seenEntry, f func(*seenEntry)) seenEntry { f(&e); return e }
	for _, c := range []struct {
		what      string
		read, now seenEntry
		changed   bool
		shared    bool
	}{
		{"the same file", file, file, false, false},
		{"the same folder", folder, folder, false, false},
		{"the same junction", junction, junction, false, false},
		{"a folder with more than one link", folder, with(folder, func(e *seenEntry) { e.links = 3 }), false, false},
		{"another file at the name", file, with(file, func(e *seenEntry) { e.low = 9 }), true, false},
		{"a file on another volume", file, with(file, func(e *seenEntry) { e.volume = 8 }), true, false},
		{"another index, high part", file, with(file, func(e *seenEntry) { e.high = 5 }), true, false},
		{"a folder made a junction", folder, with(folder, func(e *seenEntry) { e.redirect = true }), true, false},
		{"a file where a folder was", folder, with(folder, func(e *seenEntry) { e.dir = false }), true, false},
		{"a file that gained a name", file, with(file, func(e *seenEntry) { e.links = 2 }), true, true},
	} {
		err := entryStillAsRead(c.read, c.now)
		if errors.Is(err, ErrChangedDuringClose) != c.changed || errors.Is(err, ErrSharedFile) != c.shared || (err == nil) == c.changed {
			t.Errorf("%s: %v; want changed=%v shared=%v", c.what, err, c.changed, c.shared)
		}
	}
}

func TestTheWritePassRefusesAFileThatHasAnotherName(t *testing.T) {
	if err := oneNameAtTheWrite(false, 1); err != nil {
		t.Errorf("a file with one name: %v", err)
	}
	if err := oneNameAtTheWrite(false, 2); !errors.Is(err, ErrSharedFile) {
		t.Errorf("a file with two names: %v; want ErrSharedFile", err)
	}
	if err := oneNameAtTheWrite(true, 4); err != nil {
		t.Errorf("a folder: %v", err)
	}
}

func TestAJunctionThatCouldNotBeFollowedIsALinkOrAJunctionToo(t *testing.T) {
	if !errors.Is(ErrUnverifiedJunction, ErrLinkOrJunction) {
		t.Error("ErrUnverifiedJunction is not ErrLinkOrJunction")
	}
	if errors.Is(ErrLinkOrJunction, ErrUnverifiedJunction) {
		t.Error("every link or junction reads as one that could not be followed")
	}
}
