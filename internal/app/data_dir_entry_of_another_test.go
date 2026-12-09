package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestADataFolderHoldingAnEntryOfAnotherAccountIsLeftAndSaid(t *testing.T) {
	cfg, data := openDataHome(t)
	backups := mkdirBackups(t, data)
	if err := os.WriteFile(filepath.Join(backups, "open.age"), []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	theirs := filepath.Join(data, "plugins-data", "left-by-another.txt")
	prevDir, prevClose := closeDataDir, closeRetained
	t.Cleanup(func() { closeDataDir, closeRetained = prevDir, prevClose })
	closeDataDir = func(dir string) (bool, error) {
		return false, fmt.Errorf("close %s to other accounts: %w", dir, &os.PathError{Op: "close", Path: theirs, Err: fileperm.ErrEntryOfAnother})
	}
	touched := 0
	closeRetained = func(string) (bool, error) { touched++; return true, nil }
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	want := fmt.Sprintf("The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because it holds %s, which belongs to another account, and closing the folder would not take that account's control of it away. No backup is written into it until it is found closed. To fix it, remove that entry or move it out of the data folder, then start the identity again.", data, theirs)
	if !logs.Contains(want) {
		t.Fatalf("THE START DID NOT SAY THAT THE DATA FOLDER HOLDS AN ENTRY OF ANOTHER ACCOUNT; want\n%s\ngot\n%s", want, logs.String())
	}

	if logs.Contains("make this account") {
		t.Fatalf("THE START ADVISED TAKING OWNERSHIP:\n%s", logs.String())
	}
	if logs.Contains(saidNotClosable) || logs.Contains(saidClosed) || logs.Contains(saidFoundAfter) || logs.Contains(saidLeftAsItIs) {
		t.Fatalf("the start said another line of the folder as well:\n%s", logs.String())
	}
	if touched != 0 || logs.Contains(saidRetained) {
		t.Fatalf("a retained backup was entered under a data folder left open (%d)", touched)
	}
}

func TestAnEntryOfAnotherAccountFoundAfterTheFolderWasClosedIsNotSaidAsLeftAsItIs(t *testing.T) {
	saidAsFoundAfter(t, func(dir string) error {
		return &os.PathError{Op: "close", Path: filepath.Join(dir, "late.txt"), Err: fileperm.ErrEntryOfAnother}
	})
}

func TestADataFolderHoldingAnEntryThisAccountMayNotExamineIsLeftAndSaid(t *testing.T) {
	cfg, data := openDataHome(t)
	theirs := filepath.Join(data, "plugins-data", "shut.txt")
	prevDir := closeDataDir
	t.Cleanup(func() { closeDataDir = prevDir })
	closeDataDir = func(dir string) (bool, error) {
		return false, fmt.Errorf("close %s to other accounts: %w", dir, &os.PathError{Op: "close", Path: theirs,
			Err: fmt.Errorf("%w: %w", fileperm.ErrEntryUnexamined, &os.PathError{Op: "open", Path: theirs, Err: os.ErrPermission})})
	}
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	want := fmt.Sprintf("The identity's data folder %s was not found closed to other accounts as this version requires, and was left as it is, because it holds %s, which this account is not allowed to examine, so whose it is could not be read. No backup is written into it until it is found closed. To fix it, remove that entry or move it out of the data folder, then start the identity again.", data, theirs)
	if !logs.Contains(want) {
		t.Fatalf("THE START DID NOT SAY THAT THE DATA FOLDER HOLDS AN ENTRY THIS ACCOUNT MAY NOT EXAMINE; want\n%s\ngot\n%s", want, logs.String())
	}
	if logs.Contains("make this account") || logs.Contains(saidNotClosable) || logs.Contains("belongs to another account") || logs.Contains(saidClosed) || logs.Contains(saidFoundAfter) {
		t.Fatalf("the start advised taking ownership, or said another line of the folder as well:\n%s", logs.String())
	}
}

func TestAnEntryThisAccountMayNotExamineFoundAfterTheFolderWasClosedIsNotSaidAsLeftAsItIs(t *testing.T) {
	cfg, data := openDataHome(t)
	said := closedThenFound(t, func(dir string) error {
		late := filepath.Join(dir, "late.txt")
		return &os.PathError{Op: "close", Path: late, Err: fmt.Errorf("%w: %w", fileperm.ErrEntryUnexamined, &os.PathError{Op: "read owner", Path: late, Err: os.ErrPermission})}
	})
	logs := logsink.CaptureForTest(t)
	claimForTest(t, New(cfg), cfg)
	if ok, err := fileperm.IsOwnerOnlyDir(data); *said == "" || err != nil || !ok {
		t.Fatalf("control: the close was not asked (%q), or the folder does not read closed (%v, %v)", *said, ok, err)
	}
	if logs.Contains(saidCameDuring) {
		t.Fatalf("AN ENTRY THAT COULD NOT BE EXAMINED AFTER THE FOLDER WAS CLOSED WAS SAID TO HAVE COME WHILE THE FOLDER WAS BEING CLOSED, WHICH WAS NOT SEEN (%q):\n%s", *said, logs.String())
	}
	if !logs.Contains("had its permissions changed to close it to other accounts. After that, this account was not allowed to examine an entry inside it, so who owns that entry could not be read: " + *said + ". The change may have reached that entry, so look at it. Nothing more is done about it on later starts. The backup guard accepts the folder, so backups are written into it again.") {
		t.Fatalf("the start did not say that the entry could not be examined after the folder was closed, and only that (%q):\n%s", *said, logs.String())
	}
	if logs.Contains(saidLeftAsItWas) || logs.Contains(saidNotClosable) || logs.Contains(saidCannotHold) || logs.Contains(saidFoundAfter) {
		t.Fatalf("the start said that the folder was left as it is or could not be closed, a refusal the guard did not make, or the line of an entry that came:\n%s", logs.String())
	}
}
