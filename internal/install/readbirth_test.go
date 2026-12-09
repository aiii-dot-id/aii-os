package install

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// A READ THAT MISSED WHAT WAS LISTED IS NEVER AN EMPTY SLOT, driven with the
// read's results themselves, since the races that make them cannot be timed in a test: segments
// listed before the read and gone by it, with an empty tail; and a segment the read found and
// could not open, where the tail is absent too.
func TestAReadThatMissedWhatWasListedCouldNotTell(t *testing.T) {
	at := filepath.Join(t.TempDir(), "data", "ledger.jsonl")
	if b := readBirth(nil, nil, at, []string{"segment-1-2.jsonl.gz"}, nil); b.State != CouldNotTell {
		t.Errorf("segments listed, an empty read: %+v", b)
	}
	seg := &fs.PathError{Op: "open", Path: filepath.Join(filepath.Dir(at), "segment-1-2.jsonl.gz"), Err: fs.ErrNotExist}
	if b := readBirth(nil, seg, at, nil, nil); b.State != CouldNotTell {
		t.Errorf("a segment the read could not open: %+v", b)
	}
	tail := &fs.PathError{Op: "open", Path: at, Err: fs.ErrNotExist}
	if b := readBirth(nil, tail, at, nil, nil); b.State != NotYetBorn {
		t.Errorf("nothing listed, no tail: %+v", b)
	}
}
