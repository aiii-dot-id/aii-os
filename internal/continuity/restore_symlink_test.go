package continuity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func TestReadRestoreJournalAcceptsSymlinkedAliasAndRefusesTamperedOrMixed(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	otherDir := filepath.Join(root, "other")
	victimDir := filepath.Join(root, "victim")
	for _, d := range []string{realDir, otherDir, victimDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	linkDir := filepath.Join(root, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	canonDir, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}

	makeCfg := func(dir string) Settings {
		return Settings{
			PrivateDataDir: dir,
			Identity: Identity{
				KeyPath:    filepath.Join(dir, "identity.sec"),
				LedgerPath: filepath.Join(dir, "ledger.jsonl"),
				DBPath:     filepath.Join(dir, "aii.db"),
			},
		}
	}
	canonCfg := makeCfg(canonDir)
	linkCfg := makeCfg(linkDir)

	validReq := RestoreRequest{
		Source: SourceSnapshot,
		Name:   "ledger-20261204T120000Z-seq10.tar.age",
	}
	writeJournalAt := func(dir string, j RestoreJournal) {
		t.Helper()
		raw, err := json.MarshalIndent(j, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, RestoreJournalName), append(raw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	buildJournal := func(baseDir string) RestoreJournal {
		aside := filepath.Join(baseDir, setAsideDirName, "id-20261204T120000Z-before-restore-to-seq10")
		staging := filepath.Join(baseDir, RestoreStagePrefix+"abc")
		return RestoreJournal{
			Request:   validReq,
			Aside:     aside,
			Staging:   staging,
			PlannedAt: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			Moves: []RestoreMove{
				{
					Kind: MoveInstall,
					From: filepath.Join(staging, "set", "ledger.jsonl"),
					To:   filepath.Join(baseDir, "ledger.jsonl"),
				},
			},
		}
	}

	t.Run("restorable_accepts_symlink_alias_and_refuses_separate_dirs", func(t *testing.T) {
		if err := restorable(Settings{
			Identity: Identity{
				LedgerPath: filepath.Join(linkDir, "ledger.jsonl"),
				DBPath:     filepath.Join(canonDir, "aii.db"),
			},
		}); err != nil {
			t.Fatalf("restorable refused symlink-aliased pair: %v", err)
		}
		if err := restorable(Settings{
			Identity: Identity{
				LedgerPath: filepath.Join(canonDir, "ledger.jsonl"),
				DBPath:     filepath.Join(otherDir, "aii.db"),
			},
		}); err == nil {
			t.Fatal("restorable accepted genuinely separate directories")
		}
	})

	t.Run("pre-fix_alias_journal_read_under_canonical_cfg_rebinds_and_preserves_id", func(t *testing.T) {
		want := buildJournal(linkDir)
		writeJournalAt(canonDir, want)
		got, found, err := readRestoreJournal(canonCfg)
		if err != nil || !found {
			t.Fatalf("readRestoreJournal(canonCfg) refused alias journal: found=%v err=%v", found, err)
		}
		if restoreIDOf(got) != restoreIDOf(want) {
			t.Fatalf("restoreID changed across alias read: got=%s want=%s", restoreIDOf(got), restoreIDOf(want))
		}
		if !strings.HasPrefix(got.Aside, canonDir+string(filepath.Separator)) || !strings.HasPrefix(got.Moves[0].To, canonDir+string(filepath.Separator)) {
			t.Fatalf("readRestoreJournal did not rebind alias paths to canonical dir %s: aside=%q moveTo=%q", canonDir, got.Aside, got.Moves[0].To)
		}
	})

	t.Run("canonical_journal_read_under_alias_cfg", func(t *testing.T) {
		writeJournalAt(canonDir, buildJournal(canonDir))
		if _, found, err := readRestoreJournal(linkCfg); err != nil || !found {
			t.Fatalf("readRestoreJournal(linkCfg) refused canonical journal: found=%v err=%v", found, err)
		}
	})

	t.Run("legacy_relative_journal_resumes_interrupted_move_and_preserves_id", func(t *testing.T) {
		relRoot := t.TempDir()
		relData := filepath.Join(relRoot, "data")
		if err := os.MkdirAll(relData, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Chdir(relRoot)
		relCfg := makeCfg("data")
		canonRelData, err := filepath.EvalSymlinks(relData)
		if err != nil {
			t.Fatal(err)
		}

		asideName := "id-20261204T120000Z-before-restore-to-seq10"
		j := RestoreJournal{
			Request:      validReq,
			Aside:        filepath.Join("data", setAsideDirName, asideName),
			Staging:      filepath.Join("data", RestoreStagePrefix+"rel"),
			SourceDigest: "sha256:test",
			PlannedAt:    time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			Restored:     RestoreRecord{SetAsideAt: "2026-12-04T12:00:00Z", Identity: "fp", RestoredFrom: validReq.Name, RestoredTo: 10, Witnessed: -1},
			Moves: []RestoreMove{
				{Kind: MovePreserve, From: filepath.Join("data", "ledger.jsonl"), To: filepath.Join("data", setAsideDirName, asideName, "ledger.jsonl")},
				{Kind: MoveInstall, From: filepath.Join("data", RestoreStagePrefix+"rel", "set", "ledger.jsonl"), To: filepath.Join("data", "ledger.jsonl")},
			},
		}
		wantID := restoreIDOf(j)
		if err := os.MkdirAll(filepath.Join(relData, setAsideDirName, asideName), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(relData, setAsideDirName, asideName, "ledger.jsonl"), []byte("old-live"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(relData, RestoreStagePrefix+"rel", "set"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(relData, RestoreStagePrefix+"rel", "set", "ledger.jsonl"), []byte("restored-ledger"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeJournalAt(relData, j)

		got, found, err := readRestoreJournal(relCfg)
		if err != nil || !found {
			t.Fatalf("readRestoreJournal refused legacy relative journal: found=%v err=%v", found, err)
		}
		if restoreIDOf(got) != wantID {
			t.Fatalf("legacy relative restoreID changed: got=%s want=%s", restoreIDOf(got), wantID)
		}
		if !strings.HasPrefix(got.Aside, canonRelData+string(filepath.Separator)) {
			t.Fatalf("legacy relative journal was not rebound to canonical dir %s: aside=%q", canonRelData, got.Aside)
		}
		rt := &Runtime{}
		if err := rt.finishRestore(relCfg, got); err != nil {
			t.Fatalf("finishRestore on legacy relative journal failed: %v", err)
		}
		raw, err := os.ReadFile(filepath.Join(canonRelData, "ledger.jsonl"))
		if err != nil || string(raw) != "restored-ledger" {
			t.Fatalf("restored ledger mismatch: raw=%q err=%v", string(raw), err)
		}
		settled, ok, serr := ReadRestoreSettlement(relCfg)
		if serr != nil || !ok || settled.RestoreID != wantID {
			t.Fatalf("settlement did not preserve legacy restore ID: ok=%v err=%v got=%q want=%q", ok, serr, settled.RestoreID, wantID)
		}
	})

	t.Run("retargeted_alias_before_read_refused_and_leaves_victim_untouched", func(t *testing.T) {
		swapLink := filepath.Join(root, "swap-before")
		if err := os.Symlink(realDir, swapLink); err != nil {
			t.Fatal(err)
		}
		j := buildJournal(swapLink)
		writeJournalAt(canonDir, j)
		victimFile := filepath.Join(victimDir, "ledger.jsonl")
		if err := os.WriteFile(victimFile, []byte("victim-untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(swapLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimDir, swapLink); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("retargeted alias journal was accepted")
		}
		if _, err := os.Stat(filepath.Join(canonDir, RestoreJournalName)); err != nil {
			t.Fatalf("journal did not remain retryable on disk: %v", err)
		}
		if raw, err := os.ReadFile(victimFile); err != nil || string(raw) != "victim-untouched" {
			t.Fatalf("victim file altered: raw=%q err=%v", string(raw), err)
		}
	})

	t.Run("retargeted_alias_in_cfg_and_journal_after_read_completes_at_original_root", func(t *testing.T) {
		caseDir := filepath.Join(root, "rebound-real")
		caseVictim := filepath.Join(root, "rebound-victim")
		for _, d := range []string{caseDir, caseVictim} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		canonCaseDir, err := filepath.EvalSymlinks(caseDir)
		if err != nil {
			t.Fatal(err)
		}
		swapLink := filepath.Join(root, "swap-after")
		if err := os.Symlink(caseDir, swapLink); err != nil {
			t.Fatal(err)
		}
		victimLedger := filepath.Join(caseVictim, "ledger.jsonl")
		if err := os.WriteFile(victimLedger, []byte("victim-after-untouched"), 0o600); err != nil {
			t.Fatal(err)
		}

		aliasCfg := makeCfg(swapLink)
		j := buildJournal(swapLink)
		j.SourceDigest = "sha256:after"
		j.Restored = RestoreRecord{SetAsideAt: "2026-12-04T12:00:00Z", Identity: "fp", RestoredFrom: validReq.Name, RestoredTo: 10, Witnessed: -1}
		wantID := restoreIDOf(j)
		if err := os.MkdirAll(filepath.Join(canonCaseDir, RestoreStagePrefix+"abc", "set"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(canonCaseDir, RestoreStagePrefix+"abc", "set", "ledger.jsonl"), []byte("canon-installed"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeJournalAt(canonCaseDir, j)

		got, found, err := readRestoreJournal(aliasCfg)
		if err != nil || !found {
			t.Fatalf("readRestoreJournal(aliasCfg) failed before retarget: found=%v err=%v", found, err)
		}
		if err := os.Remove(swapLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(caseVictim, swapLink); err != nil {
			t.Fatal(err)
		}
		rt := &Runtime{}
		if err := rt.finishRestore(aliasCfg, got); err != nil {
			t.Fatalf("finishRestore(aliasCfg) failed after alias retarget: %v", err)
		}
		if raw, err := os.ReadFile(filepath.Join(canonCaseDir, "ledger.jsonl")); err != nil || string(raw) != "canon-installed" {
			t.Fatalf("original root did not receive installed ledger: raw=%q err=%v", string(raw), err)
		}
		if _, err := os.Stat(filepath.Join(canonCaseDir, RestoreJournalName)); !os.IsNotExist(err) {
			t.Fatalf("original root journal was not cleaned up: err=%v", err)
		}
		settled, ok, serr := ReadRestoreSettlement(makeCfg(canonCaseDir))
		if serr != nil || !ok || settled.RestoreID != wantID {
			t.Fatalf("original root settlement missing or wrong ID: ok=%v err=%v got=%q want=%q", ok, serr, settled.RestoreID, wantID)
		}

		if raw, err := os.ReadFile(victimLedger); err != nil || string(raw) != "victim-after-untouched" {
			t.Fatalf("victim ledger altered after alias retarget: raw=%q err=%v", string(raw), err)
		}
		for _, forbidden := range []string{RestoreSettleName, RestoreFailedName, RestoreJournalName, setAsideDirName} {
			if _, err := os.Lstat(filepath.Join(caseVictim, forbidden)); !os.IsNotExist(err) {
				t.Fatalf("alias retarget leaked %s into victim dir: err=%v", forbidden, err)
			}
		}
	})

	t.Run("retargeted_alias_in_cfg_and_journal_during_withdrawal_stays_in_original_root", func(t *testing.T) {
		wDir := filepath.Join(root, "withdraw-real")
		wVictim := filepath.Join(root, "withdraw-victim")
		for _, d := range []string{wDir, wVictim} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		canonWDir, err := filepath.EvalSymlinks(wDir)
		if err != nil {
			t.Fatal(err)
		}
		wLink := filepath.Join(root, "withdraw-link")
		if err := os.Symlink(wDir, wLink); err != nil {
			t.Fatal(err)
		}
		aliasCfg := makeCfg(wLink)
		j := buildJournal(wLink)
		j.Moves = append(j.Moves, RestoreMove{
			Kind: MoveInstall,
			From: filepath.Join(j.Staging, "set", SnapshotDB),
			To:   filepath.Join(wLink, "aii.db"),
		})
		if err := os.MkdirAll(filepath.Join(canonWDir, setAsideDirName, filepath.Base(j.Aside)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(canonWDir, "ledger.jsonl"), []byte("installed"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeJournalAt(canonWDir, j)

		got, found, err := readRestoreJournal(aliasCfg)
		if err != nil || !found {
			t.Fatalf("readRestoreJournal(aliasCfg) for withdrawal failed: found=%v err=%v", found, err)
		}
		if err := os.Remove(wLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(wVictim, wLink); err != nil {
			t.Fatal(err)
		}
		made, performable, err := journalMade(got)
		if err != nil {
			t.Fatal(err)
		}
		if performable {
			t.Fatal("expected unperformable journal when staged aii.db is missing")
		}
		rt := &Runtime{}
		if err := rt.withdrawJournal(aliasCfg, got, made); err != nil {
			t.Fatalf("withdrawJournal(aliasCfg) failed after retarget: %v", err)
		}
		kept := filepath.Join(got.Aside, notCompletedDirName, "ledger.jsonl")
		if raw, err := os.ReadFile(kept); err != nil || string(raw) != "installed" {
			t.Fatalf("withdrawn file missing under original not-completed: raw=%q err=%v", string(raw), err)
		}
		if _, err := os.Stat(filepath.Join(canonWDir, RestoreFailedName)); err != nil {
			t.Fatalf("original root missing restore-failed.json after withdrawal: %v", err)
		}
		if _, err := os.Stat(filepath.Join(canonWDir, RestoreJournalName)); !os.IsNotExist(err) {
			t.Fatalf("original root journal still present after withdrawal: err=%v", err)
		}
		for _, forbidden := range []string{RestoreFailedName, RestoreSettleName, RestoreJournalName, setAsideDirName} {
			if _, err := os.Lstat(filepath.Join(wVictim, forbidden)); !os.IsNotExist(err) {
				t.Fatalf("withdrawal leaked %s into victim dir after alias retarget: err=%v", forbidden, err)
			}
		}
	})

	t.Run("planRestoreMovesAt_through_alias_cfg_writes_canonical_paths", func(t *testing.T) {
		staging := filepath.Join(restoreDir(linkCfg), RestoreStagePrefix+"planned")
		setDir := filepath.Join(staging, "set")
		if err := os.MkdirAll(setDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"ledger.jsonl", SnapshotDB} {
			if err := os.WriteFile(filepath.Join(setDir, f), []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		planned, err := planRestoreMovesAt(linkCfg, validReq, setDir, staging, 10, "fp", "id", time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}
		if !strings.HasPrefix(planned.Aside, canonDir+string(filepath.Separator)) {
			t.Fatalf("planned journal aside %q is not under canonical dir %q", planned.Aside, canonDir)
		}
		for i, m := range planned.Moves {
			if !strings.HasPrefix(m.To, canonDir+string(filepath.Separator)) {
				t.Fatalf("planned move %d target %q is not under canonical dir %q", i, m.To, canonDir)
			}
		}
		writeJournalAt(canonDir, planned)
		if _, found, err := readRestoreJournal(canonCfg); err != nil || !found {
			t.Fatalf("readRestoreJournal(canonCfg) refused planned journal: found=%v err=%v", found, err)
		}
	})

	t.Run("mixed_prefix_staging_refused", func(t *testing.T) {
		bad := buildJournal(linkDir)
		bad.Staging = filepath.Join(canonDir, RestoreStagePrefix+"mixed")
		writeJournalAt(canonDir, bad)
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("mixed alias/canonical staging prefix was accepted")
		}
	})

	t.Run("mixed_prefix_move_refused", func(t *testing.T) {
		bad := buildJournal(linkDir)
		bad.Moves[0].To = filepath.Join(canonDir, "ledger.jsonl")
		writeJournalAt(canonDir, bad)
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("mixed alias/canonical move target was accepted")
		}
	})

	t.Run("outside_directory_refused", func(t *testing.T) {
		writeJournalAt(canonDir, buildJournal(otherDir))
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("outside directory journal was accepted")
		}
	})

	t.Run("raw_dotdot_normalized_valid_aside_refused", func(t *testing.T) {
		bad := buildJournal(canonDir)
		sep := string(filepath.Separator)
		bad.Aside = canonDir + sep + setAsideDirName + sep + "sub" + sep + ".." + sep + "id-20261204T120000Z-before-restore-to-seq10"
		writeJournalAt(canonDir, bad)
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("raw dotdot aside that cleans to a valid child was accepted")
		}
	})

	t.Run("raw_dotdot_normalized_valid_preserve_dest_refused", func(t *testing.T) {
		bad := buildJournal(canonDir)
		sep := string(filepath.Separator)
		bad.Moves = []RestoreMove{
			{
				Kind: MovePreserve,
				From: filepath.Join(canonDir, "ledger.jsonl"),
				To:   bad.Aside + sep + "sub" + sep + ".." + sep + "ledger.jsonl",
			},
		}
		writeJournalAt(canonDir, bad)
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("raw dotdot MovePreserve destination that cleans to a valid child was accepted")
		}
	})

	t.Run("raw_dotdot_normalized_valid_copy_dest_refused", func(t *testing.T) {
		bad := buildJournal(canonDir)
		sep := string(filepath.Separator)
		bad.Moves = []RestoreMove{
			{
				Kind: MoveCopy,
				From: filepath.Join(canonDir, witness.WitnessKeysDirName, "k.json"),
				To:   bad.Aside + sep + witness.WitnessKeysDirName + sep + "sub" + sep + ".." + sep + "k.json",
			},
		}
		writeJournalAt(canonDir, bad)
		if _, _, err := readRestoreJournal(canonCfg); err == nil {
			t.Fatal("raw dotdot MoveCopy destination that cleans to a valid child was accepted")
		}
	})
}
