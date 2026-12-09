package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

const (
	nameMovedBeforeSentence = "The identity's data folder %[1]s was not closed to other accounts and nothing was changed, because %[1]s stopped leading to the folder that was being closed: %[2]v. The close did not examine what is at %[1]s now. A later start tries to close whatever folder %[1]s leads to then. It does not go back to the folder that was being closed."

	nameNotAskedBeforeSentence = "The identity's data folder %[1]s was not closed to other accounts and nothing was changed, because %[1]s could not be checked to see whether it still leads to the folder that was being closed: %[2]v. The close did not examine what is at %[1]s now."

	heldNotReadBeforeSentence = "The identity's data folder %[1]s was not closed to other accounts and nothing was changed, because this account could not read the folder it opened at %[1]s: %[2]v."
)

const (
	wroteClause           = "The identity's data folder %[1]s had its permissions changed to close it to other accounts"
	wroteMovedClause      = "The folder that was at %[1]s had its permissions changed to close it to other accounts"
	wroteNotCheckedClause = "The folder that was opened at %[1]s had its permissions changed to close it to other accounts"

	backShownNotCheckedClause = ", and the permissions this version requires read back on it."
	backFailedClause          = ". Reading it back afterwards failed with this error: %[3]v."
	backShapeClause           = ", but the permissions this version requires could not be verified on it afterwards: %[3]v."
	backNotShownHeldClause    = ". Reading them back failed, or did not show the permissions this version requires: %[3]v."

	movedAfterShownClause = ", but %[1]s no longer leads to that folder: %[2]v."
	movedClause           = " The name %[1]s no longer leads to that folder: %[2]v."
	notCheckedClause      = " The name %[1]s could not be checked to see whether it still leads to that folder: %[2]v."

	entryFoundClause          = " The check made afterwards found this: %[5]v. What it names came while the folder was being closed, and the change may have reached it, so look at it. Nothing more is done about it on later starts."
	entryNotExaminedClause    = " After that, this account was not allowed to examine an entry inside it, so who owns that entry could not be read: %[5]v. The change may have reached that entry, so look at it. Nothing more is done about it on later starts."
	heldEntryClause           = " The check made afterwards also found an entry inside the folder whose permissions were changed, named %[4]s within that folder: %[5]v. The change may have reached it. That name is within the folder that was held, not within %[1]s, "
	heldEntryMovedClause      = heldEntryClause + "which no longer leads to that folder. Nothing more is done about it on later starts."
	heldEntryNotCheckedClause = heldEntryClause + "which could not be checked to see whether it still leads there. Nothing more is done about it on later starts."

	inspectionClause = " The check made afterwards of what is inside the folder that was being closed, opened at %[1]s, could not be finished: %[6]v. So whether anything came into it while it was being closed is not known."

	notKnownFailedClause = " Whether the folder is now closed to them is not known."
	notKnownShapeClause  = " That does not show that another account can enter the folder; whether one can was not examined."
	notKnownAtNameClause = " The close did not examine what is at %[1]s now, so whether that is closed to other accounts is not known from it."
)

const (
	notVerifiedSentence = "The identity's data folder %[1]s had its permissions changed to close it to other accounts, but the permissions this version requires could not be verified on it afterwards: %[2]v. That does not show that another account can enter the folder; whether one can was not examined."

	entryNotExaminedAfterSentence = "The identity's data folder %[1]s had its permissions changed to close it to other accounts. After that, this account was not allowed to examine an entry inside it, so who owns that entry could not be read: %[2]v. The change may have reached that entry, so look at it. Nothing more is done about it on later starts."

	nameNotAskedAfterSentence = wroteNotCheckedClause + backShownNotCheckedClause + notCheckedClause + notKnownAtNameClause

	nameNotAskedBackNotShownSentence = wroteNotCheckedClause + backNotShownHeldClause + notCheckedClause + notKnownAtNameClause

	closedSentenceWindows = "The identity's data folder %s was open to other accounts, as an older version made it. Its own permissions now admit only this account, SYSTEM and Administrators, and what takes its permissions from the folder follows; an entry inside that has permissions of its own keeps them. With that, backups can be written into it again."
)

type readBackNotShown interface {
	error
	ReadBackNotShown() bool
}

type inspectionNotFinished interface {
	error
	InspectionNotFinished() bool
}

type heldNotRead interface {
	error
	HeldNotRead() bool
}

type processTrusteeNotRead interface {
	error
	ProcessTrusteeNotRead() bool
}

func processTrusteeNotReadPart(err error) error {
	var trustee processTrusteeNotRead
	if errors.As(err, &trustee) && trustee.ProcessTrusteeNotRead() {
		return trustee
	}
	return nil
}

const trusteeNotReadBeforeSentence = "The identity's data folder %[1]s was not closed to other accounts and nothing was changed, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators), so it could not tell whether the folder is this account's."

const (
	backTrusteeNotReadClause = ". Checking them afterwards failed, because AII OS could not read which accounts it admits to its own folders (this account, SYSTEM and Administrators)."
	notKnownTrusteeClause    = " Whether the folder is now closed to other accounts is not known."
)

func heldNotReadPart(err error) error {
	var held heldNotRead
	if errors.As(err, &held) && held.HeldNotRead() {
		return held
	}
	return nil
}

const (
	nameAsItWas = iota
	nameMoved
	nameNotChecked
)

type closeParts struct {
	name       int
	named      any
	back       error
	entry      *os.PathError
	entryErr   any
	inspection error
}

func closePartsOf(cerr error) closeParts {
	var p closeParts
	switch {
	case errors.Is(cerr, fileperm.ErrRootMoved):
		p.name, p.named = nameMoved, fileperm.ErrRootMoved
	case errors.Is(cerr, fileperm.ErrNameNotAsked):
		p.name, p.named = nameNotChecked, fileperm.ErrNameNotAsked
	}
	if pe := partOf(cerr, fileperm.ErrRootMoved, fileperm.ErrNameNotAsked); pe != nil {
		p.named = pe
	}
	var back readBackNotShown
	if errors.As(cerr, &back) && back.ReadBackNotShown() {
		p.back = back
	}
	if p.entry = partOf(cerr, fileperm.ErrLinkOrJunction, fileperm.ErrSharedFile, fileperm.ErrEntryOfAnother, fileperm.ErrEntryUnexamined); p.entry != nil {
		p.entryErr = p.entry
	}
	var look inspectionNotFinished
	if errors.As(cerr, &look) && look.InspectionNotFinished() {
		p.inspection = look
	}
	if p.name == nameAsItWas && p.back == nil && p.entry == nil && p.inspection == nil {
		if foundNamesAnEntry(cerr) {
			p.entryErr = cerr
		} else {
			p.back = cerr
		}
	}
	return p
}

func closeFindingSaid(dir string, changed bool, cerr error, accepted bool) (string, []any) {
	if !changed {
		said, args := nameNotAskedBeforeSentence, []any{dir, cerr}
		switch held := heldNotReadPart(cerr); {
		case errors.Is(cerr, fileperm.ErrRootMoved):
			said = nameMovedBeforeSentence
		case errors.Is(cerr, fileperm.ErrNameNotAsked):
		case held != nil:
			said, args = heldNotReadBeforeSentence, []any{dir, held}
		}
		if accepted {
			said += rootMovedBackupsSentence
		}
		return said, args
	}
	p := closePartsOf(cerr)
	shape := p.back != nil && errors.Is(p.back, fileperm.ErrNotOwnerOnly)
	trusteeBack := p.back != nil && processTrusteeNotReadPart(p.back) != nil

	said := [...]string{wroteClause, wroteMovedClause, wroteNotCheckedClause}[p.name]

	switch {
	case p.back == nil && p.name == nameAsItWas:
		said += "."
	case p.back == nil && p.name == nameNotChecked:
		said += backShownNotCheckedClause
	case p.back == nil:

	case trusteeBack:
		said += backTrusteeNotReadClause
	case p.name != nameAsItWas:
		said += backNotShownHeldClause
	case shape:
		said += backShapeClause
	default:
		said += backFailedClause
	}

	switch {
	case p.name == nameMoved && p.back == nil:
		said += movedAfterShownClause
	case p.name == nameMoved:
		said += movedClause
	case p.name == nameNotChecked:
		said += notCheckedClause
	}

	held := ""
	switch {
	case p.entryErr == nil:
	case p.name == nameMoved:
		said += heldEntryMovedClause
	case p.name == nameNotChecked:
		said += heldEntryNotCheckedClause
	case errors.Is(cerr, fileperm.ErrEntryUnexamined):
		said += entryNotExaminedClause
	default:
		said += entryFoundClause
	}
	if p.entry != nil && p.name != nameAsItWas {

		held, p.entryErr = withinHeld(dir, p.entry.Path), p.entry.Err
	}

	if p.inspection != nil {
		said += inspectionClause
	}

	backups := rootMovedBackupsSentence
	switch {
	case p.name != nameAsItWas:
		said += notKnownAtNameClause
	case trusteeBack:
		said, backups = said+notKnownTrusteeClause, backupsAgainSentence
	case shape:
		said, backups = said+notKnownShapeClause, backupsAgainSentence
	case p.back != nil:
		said, backups = said+notKnownFailedClause, backupsAgainSentence
	default:
		backups = backupsAgainSentence
	}
	if accepted {
		said += backups
	}
	return said, []any{dir, p.named, p.back, held, p.entryErr, p.inspection}
}

func partOf(err error, classes ...error) *os.PathError {
	if err == nil {
		return nil
	}
	if pe, ok := err.(*os.PathError); ok {
		for _, class := range classes {
			if errors.Is(pe.Err, class) {
				return pe
			}
		}
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return partOf(u.Unwrap(), classes...)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if pe := partOf(e, classes...); pe != nil {
				return pe
			}
		}
	}
	return nil
}

func withinHeld(dir, path string) string {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Base(path)
	}
	return rel
}

func closedSentenceOn(goos string) string {
	if goos == "windows" {
		return closedSentenceWindows
	}
	return closedSentence
}

func closedSentenceHere() string { return closedSentenceOn(runtime.GOOS) }
