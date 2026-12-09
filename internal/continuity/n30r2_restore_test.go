package continuity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestN30R2APendingRestoreJournalWrittenUnderALinksNameIsFinishedInTheFolderItself(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := atomicfile.LinkDir(realDir, alias); err != nil {
		t.Fatalf("the link %s to %s was not made, so nothing below is a test of N30: %v", alias, realDir, err)
	}
	canonDir, err := firewall.ResolveExisting(realDir)
	if err != nil {
		t.Fatal(err)
	}
	if viaAlias, err := firewall.ResolveExisting(alias); err != nil || viaAlias != canonDir {
		t.Fatalf("control: the link does not lead to the folder: %q, %v; want %q", viaAlias, err, canonDir)
	}
	cfg := Settings{
		PrivateDataDir: canonDir,
		Identity: Identity{
			KeyPath:    filepath.Join(canonDir, "identity.sec"),
			LedgerPath: filepath.Join(canonDir, "ledger.jsonl"),
			DBPath:     filepath.Join(canonDir, "aii.db"),
		},
	}
	req := RestoreRequest{Source: SourceSnapshot, Name: "ledger-20261204T120000Z-seq10.tar.age"}
	asideName := "id-20261204T120000Z-before-restore-to-seq10"
	stage := RestoreStagePrefix + "n30r2"

	j := RestoreJournal{
		Request:      req,
		Aside:        filepath.Join(alias, setAsideDirName, asideName),
		Staging:      filepath.Join(alias, stage),
		SourceDigest: "sha256:test",
		PlannedAt:    time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
		Restored:     RestoreRecord{SetAsideAt: "2026-12-04T12:00:00Z", Identity: "fp", RestoredFrom: req.Name, RestoredTo: 10, Witnessed: -1},
		Moves: []RestoreMove{
			{Kind: MovePreserve, From: filepath.Join(alias, "ledger.jsonl"), To: filepath.Join(alias, setAsideDirName, asideName, "ledger.jsonl")},
			{Kind: MoveInstall, From: filepath.Join(alias, stage, "set", "ledger.jsonl"), To: filepath.Join(alias, "ledger.jsonl")},
		},
	}
	wantID := restoreIDOf(j)

	for path, body := range map[string]string{
		filepath.Join(realDir, setAsideDirName, asideName, "ledger.jsonl"): "old-live",
		filepath.Join(realDir, stage, "set", "ledger.jsonl"):               "restored-ledger",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, RestoreJournalName), append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	got, found, err := readRestoreJournal(cfg)
	if err != nil || !found {
		t.Fatalf("A PENDING JOURNAL WRITTEN UNDER THE LINK'S NAME WAS NOT READ under the folder's own name: found=%v err=%v", found, err)
	}
	if restoreIDOf(got) != wantID {
		t.Fatalf("THE RESTORE'S IDENTIFIER CHANGED across the alias: got %s, want %s", restoreIDOf(got), wantID)
	}
	sep := string(filepath.Separator)
	for _, p := range []string{got.Aside, got.Staging, got.Moves[0].From, got.Moves[0].To, got.Moves[1].From, got.Moves[1].To} {
		if !strings.HasPrefix(p, canonDir+sep) {
			t.Fatalf("A PATH OF THE JOURNAL KEPT THE LINK'S NAME: %q is not under %q", p, canonDir)
		}
	}
	rt := &Runtime{}
	if err := rt.finishRestore(cfg, got); err != nil {
		t.Fatalf("THE PENDING RESTORE WAS NOT FINISHED: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(realDir, "ledger.jsonl")); err != nil || string(body) != "restored-ledger" {
		t.Fatalf("THE STAGED LEDGER WAS NOT INSTALLED in the folder itself: %q, %v", body, err)
	}
	if body, err := os.ReadFile(filepath.Join(realDir, setAsideDirName, asideName, "ledger.jsonl")); err != nil || string(body) != "old-live" {
		t.Fatalf("what was set aside did not stay: %q, %v", body, err)
	}
	settled, ok, serr := ReadRestoreSettlement(cfg)
	if serr != nil || !ok || settled.RestoreID != wantID {
		t.Fatalf("THE SETTLEMENT DOES NOT CARRY THE RESTORE'S IDENTIFIER: ok=%v err=%v got=%q want=%q", ok, serr, settled.RestoreID, wantID)
	}
	if _, err := os.Lstat(filepath.Join(realDir, RestoreJournalName)); !os.IsNotExist(err) {
		t.Logf("N30_ROW case=pending-journal-through-link journal_after_finish=%v (logged, not asserted)", err)
	}
}
