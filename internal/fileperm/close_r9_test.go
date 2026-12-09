package fileperm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheReadBackTheNameAndWhatIsInsideStayApartInTheAnswer(t *testing.T) {
	type marked interface{ ReadBackNotShown() bool }
	const none, notAsked, moved = 0, 1, 2
	readBack := &os.PathError{Op: "read back", Path: "the folder", Err: errors.New("refused for the test")}
	for _, c := range []struct {
		name    string
		written error
		named   int
		entry   bool
		mark    bool
	}{
		{"the permissions read back and the name could not be asked", nil, notAsked, false, false},
		{"the permissions read back, the name could not be asked and a link was found inside", nil, notAsked, true, false},
		{"the read back failed and the name could not be asked", readBack, notAsked, false, true},
		{"the read back failed and the name still leads there", readBack, none, false, true},
		{"the permissions read back and the name moved", nil, moved, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			makeOpenDir(t, dir)
			prev, prevSettled := closeDir, settledDir
			t.Cleanup(func() { closeDir, settledDir = prev, prevSettled })
			closeDir = func(h *heldDir) error {
				if err := prev(h); err != nil {
					t.Fatalf("control: the real platform close: %v", err)
				}
				if c.written != nil {
					return writtenThen(c.written)
				}
				return nil
			}
			settledDir = func(*heldDir) error {
				var name error
				switch c.named {
				case none:
					return nil
				case notAsked:
					name = &os.PathError{Op: "open", Path: dir, Err: fmt.Errorf("%w: %w", ErrNameNotAsked, errors.New("refused for the test"))}
				case moved:
					name = &os.PathError{Op: "close", Path: dir, Err: ErrRootMoved}
				}
				if !c.entry {
					return name
				}
				return fmt.Errorf("%w; and inside the folder that was being closed: %w", name,
					&os.PathError{Op: "close", Path: filepath.Join(dir, "sub", "late"), Err: ErrLinkOrJunction})
			}
			changed, err := CloseOwnerOnlyDir(dir)
			if !changed || err == nil {
				t.Fatalf("control: changed=%v err=%v; want a write and an error", changed, err)
			}
			var m marked
			if got := errors.As(err, &m) && m.ReadBackNotShown(); got != c.mark {
				t.Fatalf("THE READ BACK'S OWN OUTCOME IS NOT KEPT APART IN THE ANSWER: it is marked as a read back that was not shown=%v, want %v; err=%v", got, c.mark, err)
			}
			if c.named == notAsked && !errors.Is(err, ErrNameNotAsked) {
				t.Fatalf("THE NAME'S OUTCOME WAS LOST: err=%v; want it to carry ErrNameNotAsked", err)
			}
			if c.named == notAsked && !c.mark && strings.HasPrefix(err.Error(), "read back") {
				t.Fatalf("PERMISSIONS THAT READ BACK AS REQUIRED, WITH A NAME THAT COULD NOT BE ASKED, WERE ANSWERED IN THE WORDS OF A READ BACK: %v", err)
			}
			if c.entry && !errors.Is(err, ErrLinkOrJunction) {
				t.Fatalf("WHAT WAS FOUND INSIDE WAS LOST: err=%v; want it to carry ErrLinkOrJunction", err)
			}
			if c.named == moved && !errors.Is(err, ErrRootMoved) {
				t.Fatalf("control: a name that moved was not said as moved: %v", err)
			}
		})
	}
}
