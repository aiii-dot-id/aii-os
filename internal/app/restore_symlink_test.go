package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInterruptedNewMachineRestoreThroughSymlinkedDataDirRollsForward(t *testing.T) {
	left := oldMachine(t)
	root := t.TempDir()
	realDir := filepath.Join(root, "real-home")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "link-home")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	cfg := safebootConfig(t, linkDir, "NewAlias",
		filepath.Join(linkDir, "identity.sec"),
		filepath.Join(linkDir, "ledger.jsonl"),
		filepath.Join(linkDir, "aii.db"),
	)
	a := New(cfg)
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("rig: blank symlinked machine must be first boot: %v %v", choice, err)
	}
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	a.continuity.RestoreStep = func(s string) {
		if s == "moved" {
			panic(errRestoreKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != errRestoreKilled {
				panic(v)
			}
		}()
		_, _ = a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
		t.Fatal("rig: restore was not interrupted after its moves")
	}()
	stopApp(t, a)
	if !fileExists(filepath.Join(linkDir, newMachineMarkerFile)) {
		t.Fatal("rig: new-machine marker did not outlive the interrupted restore")
	}

	b := New(a.cfg)
	defer stopApp(t, b)
	if choice, err := b.chooseBoot(); err != nil || choice != bootLive {
		t.Fatalf("start after interrupted symlinked restore: choice=%v err=%v", choice, err)
	}
	if err := b.StartEmbedded(); err != nil {
		t.Fatalf("StartEmbedded after interrupted symlinked restore: %v", err)
	}
	if reason, safe := b.SafeMode(); safe {
		t.Fatalf("interrupted symlinked restore booted into SAFE: %s", reason)
	}
	if b.ledger == nil || b.ledger.LastSeq() != left.through+saidRestore {
		t.Fatalf("interrupted symlinked restore did not roll forward: ledger=%v", b.ledger)
	}
	if fileExists(filepath.Join(linkDir, newMachineMarkerFile)) || fileExists(filepath.Join(linkDir, "restore-new-machine")) {
		t.Fatal("new-machine restore door artifacts outlived completed roll-forward")
	}
}
