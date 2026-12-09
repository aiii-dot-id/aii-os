package fileperm

import (
	"errors"
	"slices"
	"testing"
	"unicode/utf16"
	"unsafe"
)

type entryForTest struct {
	name  string
	attrs uint32
	next  int
}

func listingOf(entries ...entryForTest) []uint64 {
	const nameAt = unsafe.Offsetof(fileFullDirInfo{}.FileName)
	buf := make([]uint64, 512)
	base := unsafe.Pointer(unsafe.SliceData(buf))
	off := uintptr(0)
	for _, e := range entries {
		units := utf16.Encode([]rune(e.name))
		info := (*fileFullDirInfo)(unsafe.Add(base, off))
		info.FileAttributes = e.attrs
		info.FileNameLength = uint32(len(units) * 2)
		copy(unsafe.Slice((*uint16)(unsafe.Add(base, off+nameAt)), len(units)), units)
		size := (nameAt + uintptr(len(units)*2) + 7) &^ 7
		switch e.next {
		case -1:
			info.NextEntryOffset = uint32(size)
		default:
			info.NextEntryOffset = uint32(e.next)
		}
		off += size
	}
	return buf
}

func TestAFoldersListingGivesEachNameAndWhetherItIsAFolder(t *testing.T) {
	got, err := listedIn(listingOf(
		entryForTest{".", listedAsFolder, -1},
		entryForTest{"..", listedAsFolder, -1},
		entryForTest{"aii.db", 0x20, -1},
		entryForTest{"plugins-data", listedAsFolder, -1},
		entryForTest{"id_x", listedAsFolder | 0x400, -1},
		entryForTest{"ledger.jsonl", 0x80, 0},
	))
	want := []listed{{"aii.db", false}, {"plugins-data", true}, {"id_x", true}, {"ledger.jsonl", false}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("listedIn = %v, %v; want %v", got, err, want)
	}
	if got, err := listedIn(make([]uint64, 512)); err != nil || len(got) != 0 {
		t.Fatalf("an answer holding one entry without a name: %v, %v; want nothing and no error", got, err)
	}
}

func TestAListingWhoseNextEntryDoesNotAdvanceIsRefused(t *testing.T) {
	for name, buf := range map[string][]uint64{
		"the next begins inside this entry's name": listingOf(entryForTest{"ab\x00\x00cdefghijklmnopqr", 0, 72}),
		"the next begins off the 8-byte boundary":  listingOf(entryForTest{"ab", 0, 76}, entryForTest{"x", 0, 0}),
		"the next begins past the buffer":          listingOf(entryForTest{"ab", 0, 8 << 10}),
		"a name longer than the buffer": func() []uint64 {
			b := listingOf(entryForTest{"ab", 0, 0})
			(*fileFullDirInfo)(unsafe.Pointer(&b[0])).FileNameLength = 8 << 10
			return b
		}(),
		"a name of an odd number of bytes": func() []uint64 {
			b := listingOf(entryForTest{"ab", 0, 0})
			(*fileFullDirInfo)(unsafe.Pointer(&b[0])).FileNameLength = 3
			return b
		}(),
		"a buffer shorter than one entry": make([]uint64, 4),
	} {
		if got, err := listedIn(buf); !errors.Is(err, errBadListing) || got != nil {
			t.Errorf("%s: listedIn = %v, %v; want nothing and errBadListing", name, got, err)
		}
	}
}

func TestAnEntryIsOpenedFirstAsWhatTheListingSaidItIs(t *testing.T) {
	if openOrder(false) {
		t.Error("AN ENTRY THE LISTING SAID IS A FILE IS OPENED FIRST AS A FOLDER, ASKING TO LIST IT")
	}
	if !openOrder(true) {
		t.Error("an entry the listing said is a folder is opened first as a file: it would not be held")
	}
}
