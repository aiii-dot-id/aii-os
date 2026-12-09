package fileperm

import (
	"errors"
	"testing"
)

func TestStep17TheFolderTheCloseHadOpenIsTheFolderThatWasBeingClosed(t *testing.T) {
	if got, want := ErrNameNotAsked.Error(), "could not be checked to see whether it still leads to the folder that was being closed"; got != want {
		t.Errorf("A22: ErrNameNotAsked says %q, want %q", got, want)
	}
	inside := errors.New("an inside part for the test")
	found := errors.Join(ErrNameNotAsked, inside)
	got := insideApart(found)
	if got == nil {
		t.Fatalf("FIXTURE: insideApart(%v) gave nothing", found)
	}
	want := ErrNameNotAsked.Error() + "; and inside the folder that was being closed: " + inside.Error()
	if got.Error() != want {
		t.Errorf("A21: the join is\n %q\nwant\n %q", got.Error(), want)
	}
}
