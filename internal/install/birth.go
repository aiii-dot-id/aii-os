package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

type BirthState int

const (
	CouldNotTell BirthState = iota

	NotYetBorn

	BornNamed

	BornNoName
)

type Birth struct {
	State BirthState

	Name string

	Why string
}

func (b Birth) Says() string {
	switch {
	case b.State == NotYetBorn:
		return "not yet born"
	case b.State == CouldNotTell && b.Why == "":
		return "could not tell whether born"
	case b.State == CouldNotTell:
		return "could not tell whether born: " + b.Why
	case b.Name != "":
		return b.Name
	default:
		return "born, no name"
	}
}

func ResolveLedgerPath(slotDir, configured string) string {
	switch {
	case configured == "":
		return filepath.Join(slotDir, ledgerRelPath)
	case filepath.IsAbs(configured):
		return configured
	default:
		return filepath.Join(slotDir, configured)
	}
}

func BornAt(slotDir, ledgerPath string) Birth {
	return bornAt(slotDir, ledgerPath, nil)
}

func bornAt(slotDir, ledgerPath string, beforeStream func()) Birth {

	listed, listErr := ledger.SegmentNames(filepath.Dir(ledgerPath))
	if beforeStream != nil {
		beforeStream()
	}
	var first *ledger.Event
	var scan ledger.IdentityNameScanner
	seenContainers := make(map[string]bool, len(listed))
	sawTail := false
	err := ledger.Stream(ledgerPath, func(evt *ledger.Event) error {
		if first == nil {
			first = evt
		}
		if evt.Sealed() {
			seenContainers[evt.Container()] = true
		} else {
			sawTail = true
		}
		scan.Feed(evt.Type, evt.Payload)
		return nil
	})
	if first != nil {
		if why := checkCompleteRead(err, ledgerPath, listed, listErr, seenContainers, sawTail); why != "" {
			return Birth{State: CouldNotTell, Why: why}
		}
		err = nil
	}
	b := readBirth(first, err, ledgerPath, listed, listErr)
	if b.State != BornNamed && b.State != BornNoName {
		return b
	}
	return applyRecordedName(slotDir, &scan)
}

func checkCompleteRead(err error, ledgerPath string, listed []string, listErr error, seen map[string]bool, sawTail bool) string {
	if listErr != nil {
		return fmt.Sprintf("its record's sealed segments could not be listed (%v)", listErr)
	}
	if !allListedSegmentsSeen(listed, seen) {
		return "its record's sealed segments could not be read"
	}
	if err == nil {
		return ""
	}
	if !sealedTailAbsent(err, ledgerPath, listed, sawTail) {
		return fmt.Sprintf("its record could not be read (%v)", err)
	}
	return ""
}

func allListedSegmentsSeen(listed []string, seen map[string]bool) bool {
	for _, name := range listed {
		if !seen[name] {
			return false
		}
	}
	return true
}

func sealedTailAbsent(err error, ledgerPath string, listed []string, sawTail bool) bool {
	if len(listed) == 0 || sawTail {
		return false
	}
	var opened *fs.PathError
	if !errors.As(err, &opened) || !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if filepath.Clean(opened.Path) != filepath.Clean(ledgerPath) {
		return false
	}
	_, lerr := os.Lstat(ledgerPath)
	return errors.Is(lerr, fs.ErrNotExist)
}

func applyRecordedName(slotDir string, scan *ledger.IdentityNameScanner) Birth {
	recName, read := scan.Result()
	if !read {
		why := scan.Why()
		if why == "" {
			why = "its recorded name could not be read"
		}
		return Birth{State: CouldNotTell, Why: why}
	}
	if recName != "" {

		return Birth{State: BornNamed, Name: recName}
	}
	b := Birth{State: BornNoName}
	if shown, ok := displayName(slotDir); ok {
		b.Name = shown
	}
	return b
}

func readBirth(first *ledger.Event, err error, ledgerPath string, listed []string, listErr error) Birth {
	if first == nil {
		var opened *fs.PathError
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return Birth{State: CouldNotTell, Why: fmt.Sprintf("its record could not be read (%v)", err)}
		case err != nil && errors.As(err, &opened) && filepath.Clean(opened.Path) != filepath.Clean(ledgerPath):

			return Birth{State: CouldNotTell, Why: fmt.Sprintf("its record's sealed segments could not be read (%v)", err)}
		}
		if err == nil {

			switch {
			case listErr != nil:
				return Birth{State: CouldNotTell, Why: fmt.Sprintf("its record's sealed segments could not be listed (%v)", listErr)}
			case len(listed) > 0:
				return Birth{State: CouldNotTell, Why: "its record's sealed segments were listed and not read"}
			}
			return Birth{State: NotYetBorn}
		}
		if why := somethingThere(ledgerPath, listed, listErr); why != "" {
			return Birth{State: CouldNotTell, Why: fmt.Sprintf("%s (%v)", why, err)}
		}
		return Birth{State: NotYetBorn}
	}
	if first.Seq != 1 || first.Type != ledger.EventRing0Genesis {
		return Birth{State: CouldNotTell, Why: fmt.Sprintf("its record begins with %s at %d, not with a birth", first.Type, first.Seq)}
	}

	n, read := ledger.BirthNameOf(first.Payload)
	if !read {
		return Birth{State: CouldNotTell, Why: "its birth's name could not be read"}
	}
	if n != "" {
		return Birth{State: BornNamed, Name: n}
	}
	return Birth{State: BornNoName}
}

func somethingThere(path string, listed []string, listErr error) string {
	if listErr != nil {
		return fmt.Sprintf("its record's sealed segments could not be listed (%v)", listErr)
	}
	if len(listed) > 0 {
		return "its record's sealed segments could not be read"
	}
	if _, err := os.Lstat(path); err == nil {
		return "its record could not be opened"
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("its record's place could not be read (%v)", err)
	}
	return ""
}
