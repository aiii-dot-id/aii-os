package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type lookNotFinishedForTest struct{ error }

func (lookNotFinishedForTest) InspectionNotFinished() bool { return true }

type heldNotReadForTest struct{ error }

func (heldNotReadForTest) HeldNotRead() bool { return true }

func TestEveryPartOfAClosesAnswerIsSaidOnceInItsOwnClause(t *testing.T) {
	const (
		asItWas, moved, notChecked = 0, 1, 2
		nothing, entryFound, look  = 0, 1, 2
	)
	const backWord, nameWord, entryWord, lookWord = "BACKWORD", "NAMEWORD", "ENTRYWORD", "LOOKWORD"
	within := filepath.Join("sub", "late")

	const formatterOnly = "the real close cannot give this combination: internal/fileperm/ensure.go (h.nameOnly = back != nil) and heldir_windows.go heldDir.settled (if d.nameOnly) ask only the name after a read back that was not shown"
	for _, name := range []int{asItWas, moved, notChecked} {
		for _, shown := range []bool{true, false} {
			for _, inside := range []int{nothing, entryFound, look} {
				if name == asItWas && shown && inside == nothing {
					continue
				}
				title := fmt.Sprintf("name=%s read back=%s inside=%s",
					[]string{"as it was", "moved", "could not be checked"}[name],
					map[bool]string{true: "as required", false: "not shown"}[shown],
					[]string{"nothing found", "entry found", "could not be finished"}[inside])
				t.Run(title, func(t *testing.T) {
					if !shown && inside != nothing {
						t.Log(formatterOnly)
					}
					cfg, _ := openDataHome(t)
					var nameErr, backErr, lookErr error
					var entryErr *os.PathError
					at := closeAnswers(t, true, false, func(dir string) error {
						switch name {
						case moved:
							nameErr = &os.PathError{Op: "close", Path: dir, Err: fmt.Errorf("%w: %w", fileperm.ErrRootMoved, errors.New(nameWord))}
						case notChecked:
							nameErr = &os.PathError{Op: "open", Path: dir, Err: fmt.Errorf("%w: %w", fileperm.ErrNameNotAsked, errors.New(nameWord))}
						}
						var in error
						switch inside {
						case entryFound:
							entryErr = &os.PathError{Op: "close", Path: filepath.Join(dir, within), Err: fmt.Errorf("%w: %w", fileperm.ErrLinkOrJunction, errors.New(entryWord))}
							in = entryErr
						case look:
							lookErr = lookNotFinishedForTest{&os.PathError{Op: "readdir", Path: "the folder that was held", Err: errors.New(lookWord)}}
							in = lookErr
						}
						found := nameErr
						switch {
						case nameErr != nil && in != nil:
							found = fmt.Errorf("%w; and inside the folder that was being closed: %w", nameErr, in)
						case in != nil:
							found = in
						}
						if shown {
							if name == notChecked {
								return fmt.Errorf("after %s was closed and its permissions read back: %w", dir, found)
							}
							return fmt.Errorf("read back %s after closing it: %w", dir, found)
						}
						backErr = notShownForTest{fmt.Errorf("read back %s after closing it: %w", dir, errors.New(backWord))}
						if found == nil {
							return backErr
						}
						return fmt.Errorf("%w; and of the name it was opened by: %w", backErr, found)
					})
					logs := logsink.CaptureForTest(t)
					claimForTest(t, New(cfg), cfg)
					if *at == "" {
						t.Fatal("control: the close was not asked")
					}
					line, lines := "", 0
					for _, l := range logs.Lines() {
						if strings.Contains(l, "had its permissions changed to close it to other accounts") {
							line, lines = l, lines+1
						}
					}
					if lines != 1 {
						t.Fatalf("control: the start said %d lines of a close that wrote; want 1:\n%s", lines, logs.String())
					}

					for _, p := range []struct {
						what, word string
						there      bool
					}{
						{"THE READ BACK", backWord, !shown},
						{"THE NAME", nameWord, name != asItWas},
						{"THE ENTRY", entryWord, inside == entryFound},
						{"THE INSPECTION", lookWord, inside == look},
					} {
						want := 0
						if p.there {
							want = 1
						}
						if n := strings.Count(line, p.word); n != want {
							t.Errorf("%s'S OWN PART OF THE ERROR WAS SAID %d TIMES; WANT %d (dropped, said twice, or said when it was not there):\n%s", p.what, n, want, line)
						}
					}

					if inside == look {
						if !strings.Contains(line, "could not be finished: "+lookErr.Error()+".") {
							t.Errorf("THE INSPECTION THAT COULD NOT BE FINISHED WAS NOT SAID IN A CLAUSE OF ITS OWN, FROM ITS OWN PART OF THE ERROR (%q):\n%s", lookErr, line)
						}
					} else if strings.Contains(line, "could not be finished") {
						t.Errorf("an inspection was said not finished when none failed:\n%s", line)
					}
					switch name {
					case moved:
						if !strings.Contains(line, *at+saidNoLongerLeads+nameErr.Error()+".") {
							t.Errorf("THE NAME THAT MOVED WAS NOT SAID WITH THE NAME'S OWN PART OF THE ERROR AND NOTHING ELSE (%q):\n%s", nameErr, line)
						}
					case notChecked:
						if !strings.Contains(line, *at+" could not be checked to see whether it still leads to that folder: "+nameErr.Error()+".") {
							t.Errorf("THE NAME THAT COULD NOT BE CHECKED WAS NOT SAID WITH THE NAME'S OWN PART OF THE ERROR AND NOTHING ELSE (%q):\n%s", nameErr, line)
						}
					default:
						if strings.Contains(line, "no longer leads") || strings.Contains(line, "could not be checked") {
							t.Errorf("of a name that was as it was, the start said that it moved or could not be checked:\n%s", line)
						}
					}
					switch {
					case shown:
						if strings.Contains(line, "Reading it back afterwards failed") || strings.Contains(line, "Reading them back failed") || strings.Contains(line, "could not be verified") {
							t.Errorf("PERMISSIONS THAT READ BACK AS REQUIRED WERE SAID AS A READ BACK THAT FAILED OR WAS NOT SHOWN:\n%s", line)
						}
					case name == asItWas:
						if !strings.Contains(line, "Reading it back afterwards failed with this error: "+backErr.Error()+".") {
							t.Errorf("THE READ BACK THAT WAS NOT SHOWN WAS NOT SAID IN ITS OWN CLAUSE FROM ITS OWN PART OF THE ERROR (%q):\n%s", backErr, line)
						}
					default:
						if !strings.Contains(line, "Reading them back failed, or did not show the permissions this version requires: "+backErr.Error()+".") {
							t.Errorf("THE READ BACK THAT WAS NOT SHOWN WAS NOT SAID IN ITS OWN CLAUSE FROM ITS OWN PART OF THE ERROR (%q):\n%s", backErr, line)
						}
					}
					if said := strings.Contains(line, "read back on it"); name == notChecked && said != shown {
						t.Errorf("that the permissions read back was said=%v of a read back shown=%v:\n%s", said, shown, line)
					}
					switch {
					case inside != entryFound:
						if strings.Contains(line, "found an entry") || strings.Contains(line, "found this") {
							t.Errorf("an entry was said found when none was:\n%s", line)
						}
					case name == asItWas:
						if !strings.Contains(line, "The check made afterwards found this: "+entryErr.Error()+".") {
							t.Errorf("THE ENTRY FOUND WAS NOT SAID IN ITS OWN CLAUSE FROM ITS OWN PART OF THE ERROR (%q):\n%s", entryErr, line)
						}
					default:
						if !strings.Contains(line, "named "+within+" within that folder: "+entryErr.Err.Error()+".") || strings.Contains(line, filepath.Join(*at, within)) {
							t.Errorf("THE ENTRY FOUND WAS NOT SAID IN ITS OWN CLAUSE BY ITS NAME WITHIN THE FOLDER THAT WAS HELD, OR WAS SAID BY THE DATA FOLDER'S SPELLING (%q):\n%s", entryErr, line)
						}
						known := "which no longer leads to that folder."
						if name == notChecked {
							known = "which could not be checked to see whether it still leads there."
						}
						if !strings.Contains(line, "not within "+*at+", "+known) {
							t.Errorf("OF THE PUBLIC NAME THE ENTRY CLAUSE DID NOT SAY ONLY WHAT IS KNOWN (%q):\n%s", known, line)
						}
					}

					notKnown := ""
					switch {
					case name != asItWas:
						notKnown = saidNotExaminedNow + *at + " now, so whether that is closed to other accounts is not known from it."
					case !shown:
						notKnown = "Whether the folder is now closed to them is not known."
					}
					if notKnown != "" && strings.Count(line, notKnown) != 1 {
						t.Errorf("WHAT IS NOT KNOWN WAS NOT SAID ONCE (%q):\n%s", notKnown, line)
					}
					last := -1
					for _, mark := range []string{"had its permissions changed", backWord, nameWord, entryWord, lookWord, notKnown} {
						if mark == "" || !strings.Contains(line, mark) {
							continue
						}
						if i := strings.Index(line, mark); i < last {
							t.Errorf("THE PARTS ARE NOT IN THE ONE ORDER (written, read back, name, entry, inspection, what is not known): %q comes too early:\n%s", mark, line)
						} else {
							last = i
						}
					}
					if strings.Contains(line, "was not found closed to other accounts") || strings.Contains(line, saidLeftAsItWas) {
						t.Errorf("a folder whose permissions were changed was said not found closed, or left as it is:\n%s", line)
					}
				})
			}
		}
	}
}

func TestAHeldFolderThatCouldNotBeReadBeforeTheWriteIsSaidAsThatAndNotAsAChangeOfOwnership(t *testing.T) {
	for _, accepts := range []bool{false, true} {
		t.Run(fmt.Sprintf("the guard accepts what is at the name=%v", accepts), func(t *testing.T) {
			cfg, _ := openDataHome(t)
			var held error
			at := closeAnswers(t, false, accepts, func(dir string) error {
				held = heldNotReadForTest{&os.PathError{Op: "stat", Path: dir, Err: errors.New("refused for the test")}}
				return fmt.Errorf("close %s to other accounts: %w", dir, held)
			})
			logs := logsink.CaptureForTest(t)
			claimForTest(t, New(cfg), cfg)
			if *at == "" {
				t.Fatal("control: the close was not asked")
			}
			if logs.Contains("make this account the folder's owner") || logs.Contains(saidNotClosable) {
				t.Fatalf("OF A HELD FOLDER THAT COULD NOT BE READ BEFORE THE WRITE, AND THAT HAD PASSED THE OWNER CHECK, THE START ADVISED A CHANGE OF OWNERSHIP OR SAID IT COULD NOT BE CLOSED:\n%s", logs.String())
			}
			if !logs.Contains("The identity's data folder " + *at + " was not closed to other accounts and nothing was changed, because this account could not read the folder it opened at " + *at + ": " + held.Error() + ".") {
				t.Fatalf("THE START DID NOT SAY THAT NOTHING WAS CHANGED BECAUSE THE FOLDER IT OPENED COULD NOT BE READ, WITH THAT READ'S OWN ERROR (%q):\n%s", held, logs.String())
			}
			if logs.Contains("had its permissions changed") || logs.Contains("something inside it changed") || logs.Contains("stopped leading") || logs.Contains("could not be checked to see") || logs.Contains(saidBackupsAgain) {
				t.Fatalf("of a held folder that could not be read, the start said a write, a change inside, or something of the name:\n%s", logs.String())
			}
			guardFollows(t, logs, *at, accepts)
		})
	}
}
