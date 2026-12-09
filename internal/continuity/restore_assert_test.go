package continuity

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestASetIsNamedByItsIdentifierAndByItsFieldsOnlyWithoutOne(t *testing.T) {
	rec := RestoreRecord{SetAsideAt: "2026-11-19T00:00:00Z", Identity: "fp", WasThrough: 4, RestoredFrom: "ledger-20261119T000000Z-seq3", RestoredTo: 3, Witnessed: -1}
	said := []store.RestoreAssertion{{RestoreID: "rid_a", SetAside: "Restorable-20261119T000000Z-before-restore-to-seq3",
		SetAsideAt: rec.SetAsideAt, Identity: rec.Identity, SourceName: rec.RestoredFrom, RestoredTo: 3, WasThrough: 4, Witnessed: -1}}
	same := func(id string) SetAside {
		r := rec
		r.RestoreID = id
		return SetAside{Name: "Restorable-20261119T000000Z-before-restore-to-seq3", Record: r}
	}
	if !named(said, same("rid_a")) {
		t.Fatal("a set is not named by its own identifier")
	}
	if named(said, same("rid_b")) {
		t.Fatal("A SET WITH ANOTHER IDENTIFIER WAS TAKEN FOR THE ACT WHOSE FIELDS IT SHARES")
	}
	if !named(said, same("")) {
		t.Fatal("a set without an identifier is not named by its fields")
	}
	other := same("")
	other.Record.RestoredTo = 2
	if named(said, other) {
		t.Fatal("a set without an identifier was named by fields it does not share")
	}
}

func TestASetKeptAsideIsDigestedByItsWholeHistory(t *testing.T) {
	home := t.TempDir()
	cfg := Settings{Identity: Identity{LedgerPath: filepath.Join(home, "ledger.jsonl"), DBPath: filepath.Join(home, "aii.db"), KeyPath: filepath.Join(home, "identity.sec")}}
	set := func(name, history string) string {
		t.Helper()
		dir := filepath.Join(setAsideRoot(cfg), name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for file, body := range map[string]string{"ledger.jsonl": "", "segment-1-3.jsonl.gz": history} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	a := set("Restorable-20261119T000000Z-before-restore-to-seq3", "the first history")
	b := set("Restorable-20261119T000001Z-before-restore-to-seq3", "another history")
	da, err := stagedDigest(cfg, SourceSetAside, a)
	if err != nil {
		t.Fatal(err)
	}
	db, err := stagedDigest(cfg, SourceSetAside, b)
	if err != nil {
		t.Fatal(err)
	}
	if da == db || da == digestOf(nil) || db == digestOf(nil) {
		t.Fatalf("TWO SEALED HISTORIES WITH EMPTY TAILS ARE NOT TOLD APART: %s, %s (the empty file is %s)", da, db, digestOf(nil))
	}
	r := &Runtime{}
	if later := r.sourceDigest(cfg, RestoreRequest{Source: SourceSetAside, Name: filepath.Base(a)}); later != da {
		t.Fatalf("a later start reads %s from the set, the restore took %s", later, da)
	}
}

func TestPlanRestoreMovesAvoidsSameSecondSetAsideCollision(t *testing.T) {
	fixedNow := time.Date(2026, 12, 3, 15, 15, 10, 500_000_000, time.UTC)

	t.Run("collision_keeps_event_time_and_recognizes_own_settlement_on_rollback", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, ts := range []string{"20261203T151510Z", "20261203T151511Z"} {
			dir := filepath.Join(setAsideRoot(cfg), fmt.Sprintf("Restorable-%s-before-restore-to-seq2", ts))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}
		wantDir := "Restorable-20261203T151512Z-before-restore-to-seq2"
		if got := filepath.Base(j.Aside); got != wantDir {
			t.Fatalf("allocated set-aside dir = %q, want %q", got, wantDir)
		}
		if !setAsideNameRe.MatchString(filepath.Base(j.Aside)) {
			t.Fatalf("allocated set-aside name %q does not match setAsideNameRe", filepath.Base(j.Aside))
		}
		wantAt := "2026-12-03T15:15:10Z"
		if j.Restored.SetAsideAt != wantAt {
			t.Fatalf("SetAsideAt = %q, want %q (must stay pinned to event time)", j.Restored.SetAsideAt, wantAt)
		}
		if !j.PlannedAt.Equal(fixedNow) {
			t.Fatalf("PlannedAt = %s, want %s", j.PlannedAt.Format(time.RFC3339Nano), fixedNow.Format(time.RFC3339Nano))
		}

		jRaw, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		var jDisk RestoreJournal
		if err := json.Unmarshal(jRaw, &jDisk); err != nil {
			t.Fatal(err)
		}
		currID := restoreIDOf(j)
		if diskID := restoreIDOf(jDisk); diskID != currID {
			t.Fatalf("restoreIDOf changed across JSON round-trip: %s != %s", diskID, currID)
		}

		s := RestoreSettlement{At: fixedNow, Source: SourceSetAside, Name: "prior", RestoreID: currID}
		if !ownSettlement(s, jDisk) {
			t.Fatalf("ownSettlement rejected own settlement with RestoreID=%s", currID)
		}
		mutated := jDisk
		mutated.Aside = "(nothing was here to set aside)"
		mutated.Restored.RestoreID = currID
		if !ownSettlementFor(s, mutated, currID) {
			t.Fatalf("ownSettlementFor rejected own settlement after local journal field updates")
		}
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(restoreSettlePath(cfg), append(raw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		rt := &Runtime{}
		if err := rt.retireFinishedMarks(cfg, jDisk); err != nil {
			t.Fatalf("retireFinishedMarks: %v", err)
		}
		if _, ok, err := ReadRestoreSettlement(cfg); err != nil || ok {
			t.Fatalf("rollback left own settlement behind: ok=%v err=%v", ok, err)
		}
	})

	t.Run("same_second_earlier_settlement_is_preserved_and_legacy_records_stay_compatible", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		earlierAt := time.Date(2026, 12, 3, 15, 15, 10, 100_000_000, time.UTC)
		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}
		rt := &Runtime{}

		priorIdentified := RestoreSettlement{
			At: earlierAt, Source: SourceSetAside, Name: "prior",
			RestoreID: "rid_earlier_restore", Earlier: `{"at":"2026-12-03T14:00:00Z","source":"snapshot","name":"older"}`,
		}
		if ownSettlement(priorIdentified, j) {
			t.Fatalf("ownSettlement falsely matched prior identified settlement from %s", earlierAt.Format(time.RFC3339Nano))
		}
		priorRaw, err := json.Marshal(priorIdentified)
		if err != nil {
			t.Fatal(err)
		}
		priorBytes := append(priorRaw, '\n')
		if err := os.WriteFile(restoreSettlePath(cfg), priorBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, present, err := earlierSettlement(cfg, j); err != nil || !present || !bytes.Equal(got, priorBytes) {
			t.Fatalf("earlierSettlement discarded prior identified settlement: err=%v present=%v got %q, want %q", err, present, got, priorBytes)
		}
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks: %v", err)
		}
		after, ok, err := ReadRestoreSettlement(cfg)
		if err != nil || !ok || after.RestoreID != "rid_earlier_restore" {
			t.Fatalf("rollback retired prior identified settlement: ok=%v err=%v got=%+v", ok, err, after)
		}

		priorLegacy := RestoreSettlement{
			At: earlierAt, Source: SourceSetAside, Name: "prior",
			Earlier: `{"at":"2026-12-03T13:00:00Z","source":"snapshot","name":"oldest"}`,
		}
		if ownSettlement(priorLegacy, j) {
			t.Fatalf("ownSettlement falsely matched prior legacy settlement from %s against PlannedAt=%s", earlierAt.Format(time.RFC3339Nano), j.PlannedAt.Format(time.RFC3339Nano))
		}
		legacyRaw, err := json.Marshal(priorLegacy)
		if err != nil {
			t.Fatal(err)
		}
		legacyBytes := append(legacyRaw, '\n')
		if err := os.WriteFile(restoreSettlePath(cfg), legacyBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, present, err := earlierSettlement(cfg, j); err != nil || !present || !bytes.Equal(got, legacyBytes) {
			t.Fatalf("earlierSettlement discarded prior legacy settlement: err=%v present=%v got %q, want %q", err, present, got, legacyBytes)
		}
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks (legacy): %v", err)
		}
		afterLegacy, ok, err := ReadRestoreSettlement(cfg)
		if err != nil || !ok || !afterLegacy.At.Equal(earlierAt) {
			t.Fatalf("rollback retired prior legacy settlement: ok=%v err=%v got=%+v", ok, err, afterLegacy)
		}

		legacyJournal := j
		legacyJournal.PlannedAt = time.Time{}
		legacyOwn := RestoreSettlement{At: fixedNow, Source: SourceSetAside, Name: "prior"}
		if !ownSettlement(legacyOwn, legacyJournal) {
			t.Fatalf("ownSettlement failed legacy compatibility check when PlannedAt is zero and RestoreID is empty")
		}
	})

	t.Run("same_second_put_back_mark_preserved_for_earlier_restore_and_retired_for_own", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		srcDir := filepath.Join(setAsideRoot(cfg), "prior")
		if err := os.MkdirAll(srcDir, 0o700); err != nil {
			t.Fatal(err)
		}
		srcRecPath := filepath.Join(srcDir, RestoreRecordName)
		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}
		rt := &Runtime{}
		writeSrc := func(rec RestoreRecord) {
			raw, err := json.MarshalIndent(rec, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(srcRecPath, append(raw, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		readSrc := func() RestoreRecord {
			raw, err := os.ReadFile(srcRecPath)
			if err != nil {
				t.Fatal(err)
			}
			var rec RestoreRecord
			if err := json.Unmarshal(raw, &rec); err != nil {
				t.Fatal(err)
			}
			return rec
		}

		writeSrc(RestoreRecord{SetAsideAt: "2026-12-03T14:00:00Z", Identity: "fp", RestoredFrom: "snap", RestoredTo: 2, Witnessed: -1, PutBackAt: j.Restored.SetAsideAt, PutBackBy: "rid_earlier_putback"})
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks (earlier identified): %v", err)
		}
		if got := readSrc(); got.PutBackAt != j.Restored.SetAsideAt || got.PutBackBy != "rid_earlier_putback" {
			t.Fatalf("rollback cleared earlier identified PutBack mark: %+v", got)
		}

		writeSrc(RestoreRecord{SetAsideAt: "2026-12-03T14:00:00Z", Identity: "fp", RestoredFrom: "snap", RestoredTo: 2, Witnessed: -1, PutBackAt: j.Restored.SetAsideAt})
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks (earlier legacy): %v", err)
		}
		if got := readSrc(); got.PutBackAt != j.Restored.SetAsideAt {
			t.Fatalf("rollback cleared earlier legacy PutBackAt mark: %+v", got)
		}

		writeSrc(RestoreRecord{SetAsideAt: "2026-12-03T14:00:00Z", Identity: "fp", RestoredFrom: "snap", RestoredTo: 2, Witnessed: -1, PutBackAt: j.Restored.SetAsideAt, PutBackBy: restoreIDOf(j)})
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks (own): %v", err)
		}
		if got := readSrc(); got.PutBackAt != "" || got.PutBackBy != "" {
			t.Fatalf("rollback left own PutBack mark behind: %+v", got)
		}

		legacyJ := j
		legacyJ.PlannedAt = time.Time{}
		writeSrc(RestoreRecord{SetAsideAt: "2026-12-03T14:00:00Z", Identity: "fp", RestoredFrom: "snap", RestoredTo: 2, Witnessed: -1, PutBackAt: legacyJ.Restored.SetAsideAt})
		if err := rt.retireFinishedMarks(cfg, legacyJ); err != nil {
			t.Fatalf("retireFinishedMarks (legacy own): %v", err)
		}
		if got := readSrc(); got.PutBackAt != "" {
			t.Fatalf("legacy journal rollback left own PutBackAt mark behind: %+v", got)
		}
	})

	t.Run("non_enoent_settlement_read_error_retains_journal_and_settlement", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}

		jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
		jBytes, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(jPath, append(jBytes, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(restoreSettlePath(cfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := earlierSettlement(cfg, j); err == nil {
			t.Fatal("earlierSettlement ignored non-ENOENT read error on settlement path")
		}
		rt := &Runtime{}
		if err := rt.retireFinishedMarks(cfg, j); err == nil {
			t.Fatal("retireFinishedMarks ignored non-ENOENT read error on settlement path")
		}
		if err := rt.withdrawJournal(cfg, j, make([]bool, len(j.Moves))); err == nil {
			t.Fatal("withdrawJournal succeeded despite non-ENOENT settlement read error")
		}
		if _, err := os.Lstat(jPath); err != nil {
			t.Fatalf("withdrawJournal removed journal despite non-ENOENT settlement read error: %v", err)
		}
		if fi, err := os.Lstat(restoreSettlePath(cfg)); err != nil || !fi.IsDir() {
			t.Fatalf("settlement entry was altered on non-ENOENT read error: err=%v", err)
		}

		if err := os.Remove(restoreSettlePath(cfg)); err != nil {
			t.Fatal(err)
		}
		corrupt := []byte("{corrupt-settlement\n")
		if err := os.WriteFile(restoreSettlePath(cfg), corrupt, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, present, err := earlierSettlement(cfg, j); err != nil || !present || !bytes.Equal(got, corrupt) {
			t.Fatalf("earlierSettlement did not carry corrupt settlement verbatim: err=%v present=%v got=%q", err, present, got)
		}
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks errored on corrupt settlement: %v", err)
		}
		if after, err := os.ReadFile(restoreSettlePath(cfg)); err != nil || string(after) != string(corrupt) {
			t.Fatalf("retireFinishedMarks altered corrupt settlement: err=%v got=%q", err, string(after))
		}
	})

	t.Run("non_enoent_lstat_fails_closed", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(setAsideRoot(cfg), []byte("not-a-dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow); err == nil {
			t.Fatal("expected error when set-aside root is not a directory, got nil")
		}
	})

	t.Run("hardened_own_settlement_rejects_legacy_same_instant_future_zero_at_and_bad_legacy_time", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}
		rt := &Runtime{}

		for _, at := range []time.Time{fixedNow, fixedNow.Add(time.Minute)} {
			legacySameOrFuture := RestoreSettlement{At: at, Source: SourceSetAside, Name: "prior"}
			if ownSettlement(legacySameOrFuture, j) {
				t.Fatalf("ownSettlement misidentified legacy settlement at %s as modern journal's own", at.Format(time.RFC3339Nano))
			}
			raw, err := json.MarshalIndent(legacySameOrFuture, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw, '\n')
			if err := os.WriteFile(restoreSettlePath(cfg), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if got, present, err := earlierSettlement(cfg, j); err != nil || !present || !bytes.Equal(got, raw) {
				t.Fatalf("earlierSettlement dropped legacy settlement at %s: err=%v present=%v got=%q", at, err, present, got)
			}
			if err := rt.retireFinishedMarks(cfg, j); err != nil {
				t.Fatalf("retireFinishedMarks (legacy at %s): %v", at, err)
			}
			if after, err := os.ReadFile(restoreSettlePath(cfg)); err != nil || string(after) != string(raw) {
				t.Fatalf("retireFinishedMarks altered legacy settlement at %s: err=%v", at, err)
			}
		}

		zeroAt := RestoreSettlement{Source: SourceSetAside, Name: "prior", RestoreID: restoreIDOf(j)}
		if ownSettlement(zeroAt, j) {
			t.Fatal("ownSettlement accepted zero-At settlement")
		}
		zeroRaw, err := json.MarshalIndent(zeroAt, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		zeroRaw = append(zeroRaw, '\n')
		if err := os.WriteFile(restoreSettlePath(cfg), zeroRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, present, err := earlierSettlement(cfg, j); err != nil || !present || !bytes.Equal(got, zeroRaw) {
			t.Fatalf("earlierSettlement did not carry zero-At settlement verbatim: err=%v present=%v got=%q", err, present, got)
		}
		if err := rt.retireFinishedMarks(cfg, j); err != nil {
			t.Fatalf("retireFinishedMarks (zero-At): %v", err)
		}
		if after, err := os.ReadFile(restoreSettlePath(cfg)); err != nil || string(after) != string(zeroRaw) {
			t.Fatalf("retireFinishedMarks altered zero-At settlement: err=%v", err)
		}

		badLegacy := j
		badLegacy.PlannedAt = time.Time{}
		badLegacy.Restored.SetAsideAt = "not-a-timestamp"
		if ownSettlement(RestoreSettlement{At: fixedNow, Source: SourceSetAside, Name: "prior"}, badLegacy) {
			t.Fatal("ownSettlement matched legacy journal with unparseable SetAsideAt")
		}
	})

	t.Run("overwrite_then_recovery_withdrawal_preserves_prior_put_back_and_settlement", func(t *testing.T) {
		const srcName = "Restorable-20261203T135500Z-before-restore-to-seq1"
		cases := []struct {
			name           string
			priorAt        string
			priorBy        string
			wantAssertions int
		}{
			{
				name:           "prior_identified",
				priorAt:        "2026-12-03T13:59:00Z",
				priorBy:        "rid_first_putback",
				wantAssertions: 0,
			},
			{
				name:           "prior_same_second_legacy",
				priorAt:        fixedNow.Format(time.RFC3339),
				priorBy:        "",
				wantAssertions: 0,
			},
			{
				name:           "fresh_unmarked",
				priorAt:        "",
				priorBy:        "",
				wantAssertions: 1,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				home := t.TempDir()
				cfg := Settings{Identity: Identity{
					LedgerPath: filepath.Join(home, "ledger.jsonl"),
					DBPath:     filepath.Join(home, "aii.db"),
					KeyPath:    filepath.Join(home, "identity.sec"),
				}}
				if err := os.WriteFile(cfg.Identity.LedgerPath, []byte("live-ledger\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfg.Identity.DBPath, []byte("live-db"), 0o600); err != nil {
					t.Fatal(err)
				}
				srcDir := filepath.Join(setAsideRoot(cfg), srcName)
				if err := os.MkdirAll(srcDir, 0o700); err != nil {
					t.Fatal(err)
				}
				srcRecPath := filepath.Join(srcDir, RestoreRecordName)
				initialRec := RestoreRecord{
					SetAsideAt:   "2026-12-03T13:55:00Z",
					Identity:     "fp",
					WasThrough:   2,
					RestoredFrom: "ledger-20261203T135000Z-seq1",
					RestoredTo:   1,
					Witnessed:    -1,
					PutBackAt:    tc.priorAt,
					PutBackBy:    tc.priorBy,
				}
				recRaw, err := json.MarshalIndent(initialRec, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(srcRecPath, append(recRaw, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
				staging := filepath.Join(stagingParent(home), RestoreStagePrefix+"rec")
				setDir := filepath.Join(staging, "set")
				if err := os.MkdirAll(setDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(setDir, "ledger.jsonl"), []byte("staged-ledger\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(setDir, SnapshotDB), []byte("staged-db"), 0o600); err != nil {
					t.Fatal(err)
				}
				priorSettle := RestoreSettlement{
					At:        fixedNow.Add(-time.Minute),
					Source:    SourceSnapshot,
					Name:      "ledger-20261203T135000Z-seq1",
					RestoreID: "rid_earlier_settle",
				}
				priorSettleRaw, err := json.MarshalIndent(priorSettle, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				priorSettleRaw = append(priorSettleRaw, '\n')
				if err := os.WriteFile(restoreSettlePath(cfg), priorSettleRaw, 0o600); err != nil {
					t.Fatal(err)
				}

				j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, setDir, staging, 1, "fp", "Restorable", fixedNow)
				if err != nil {
					t.Fatalf("planRestoreMovesAt: %v", err)
				}
				if j.PriorPutBackAt != tc.priorAt || j.PriorPutBackBy != tc.priorBy {
					t.Fatalf("journal PriorPutBack = (%q, %q), want (%q, %q)", j.PriorPutBackAt, j.PriorPutBackBy, tc.priorAt, tc.priorBy)
				}
				jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
				jRaw, err := json.MarshalIndent(j, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(jPath, append(jRaw, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}

				type stopAtCleanup struct{}
				stopped := false
				rtCrash := &Runtime{RestoreStep: func(step string) {
					if step == "cleanup" {
						panic(stopAtCleanup{})
					}
				}}
				func() {
					defer func() {
						if r := recover(); r != nil {
							if _, ok := r.(stopAtCleanup); ok {
								stopped = true
								return
							}
							panic(r)
						}
					}()
					if err := rtCrash.finishRestore(cfg, j); err != nil {
						t.Fatalf("finishRestore before cleanup: %v", err)
					}
				}()
				if !stopped {
					t.Fatal("finishRestore did not reach cleanup stop point")
				}

				readSrc := func() RestoreRecord {
					raw, err := os.ReadFile(srcRecPath)
					if err != nil {
						t.Fatal(err)
					}
					var rec RestoreRecord
					if err := json.Unmarshal(raw, &rec); err != nil {
						t.Fatal(err)
					}
					return rec
				}
				mid := readSrc()
				if mid.PutBackAt != j.Restored.SetAsideAt || mid.PutBackBy != restoreIDOf(j) {
					t.Fatalf("finishRestore did not overwrite PutBack mark before crash: %+v", mid)
				}
				if _, err := os.Lstat(jPath); err != nil {
					t.Fatalf("journal missing before recovery: %v", err)
				}
				midSettle, ok, err := ReadRestoreSettlement(cfg)
				if err != nil || !ok {
					t.Fatalf("ReadRestoreSettlement before crash recovery: ok=%v err=%v", ok, err)
				}
				if midSettle.RestoreID != restoreIDOf(j) || midSettle.Earlier != string(priorSettleRaw) || midSettle.EarlierPresent || len(midSettle.EarlierRaw) != 0 {
					t.Fatalf("midpoint settlement did not overwrite with single Earlier representation: id=%q want=%q earlier=%q present=%v rawLen=%d", midSettle.RestoreID, restoreIDOf(j), midSettle.Earlier, midSettle.EarlierPresent, len(midSettle.EarlierRaw))
				}

				if err := os.Remove(cfg.Identity.LedgerPath); err != nil {
					t.Fatal(err)
				}
				rtRecover := New(Wires{Active: func(id Identity) Identity { return id }})
				if err := rtRecover.PerformPendingRestore(t.Context(), cfg, nil); err != nil {
					t.Fatalf("PerformPendingRestore recovery withdrawal: %v", err)
				}
				if _, err := os.Lstat(jPath); !os.IsNotExist(err) {
					t.Fatalf("journal survived withdrawal: err=%v", err)
				}
				if got, err := os.ReadFile(cfg.Identity.LedgerPath); err != nil || string(got) != "live-ledger\n" {
					t.Fatalf("original live ledger not restored: err=%v got=%q", err, string(got))
				}
				if got, err := os.ReadFile(cfg.Identity.DBPath); err != nil || string(got) != "live-db" {
					t.Fatalf("original live db not restored: err=%v got=%q", err, string(got))
				}
				after := readSrc()
				if after.PutBackAt != tc.priorAt || after.PutBackBy != tc.priorBy {
					t.Fatalf("recovery withdrawal PutBack = (%q, %q), want (%q, %q)", after.PutBackAt, after.PutBackBy, tc.priorAt, tc.priorBy)
				}
				if settleAfter, err := os.ReadFile(restoreSettlePath(cfg)); err != nil || string(settleAfter) != string(priorSettleRaw) {
					t.Fatalf("recovery withdrawal did not restore earlier settlement verbatim: err=%v got=%q", err, string(settleAfter))
				}

				if err := rtRecover.retireFinishedMarks(cfg, j); err != nil {
					t.Fatalf("retried retireFinishedMarks: %v", err)
				}
				afterRetry := readSrc()
				if afterRetry.PutBackAt != tc.priorAt || afterRetry.PutBackBy != tc.priorBy {
					t.Fatalf("retried retireFinishedMarks altered PutBack = (%q, %q), want (%q, %q)", afterRetry.PutBackAt, afterRetry.PutBackBy, tc.priorAt, tc.priorBy)
				}

				st, err := store.NewForTest(filepath.Join(home, "assert.db"))
				if err != nil {
					t.Fatalf("store.NewForTest: %v", err)
				}
				defer st.Close()
				rtAssert := New(Wires{
					Active: func(id Identity) Identity { return id },
					Safe:   func() bool { return false },
					Store:  func() *store.Store { return st },
				})
				var asserted []RestoreAssertion
				if err := rtAssert.AssertRestores(cfg, nil, false, func(a RestoreAssertion) error {
					asserted = append(asserted, a)
					return nil
				}); err != nil {
					t.Fatalf("AssertRestores: %v", err)
				}
				if len(asserted) != tc.wantAssertions {
					t.Fatalf("AssertRestores wrote %d assertion(s), want %d (PutBackAt=%q)", len(asserted), tc.wantAssertions, after.PutBackAt)
				}
			})
		}
	})

	t.Run("non_enoent_and_corrupt_source_restore_record_controls", func(t *testing.T) {
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		staged := filepath.Join(home, "staged")
		if err := os.MkdirAll(staged, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		srcDir := filepath.Join(setAsideRoot(cfg), "prior")
		srcRecPath := filepath.Join(srcDir, RestoreRecordName)
		if err := os.MkdirAll(srcRecPath, 0o700); err != nil {
			t.Fatal(err)
		}

		if _, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow); err == nil {
			t.Fatal("planRestoreMovesAt ignored non-ENOENT read error on source RESTORE.json")
		}

		if err := os.Remove(srcRecPath); err != nil {
			t.Fatal(err)
		}
		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt (absent RESTORE.json): %v", err)
		}
		jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
		jRaw, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(jPath, append(jRaw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(srcRecPath, 0o700); err != nil {
			t.Fatal(err)
		}
		rt := &Runtime{}
		if err := rt.retireFinishedMarks(cfg, j); err == nil {
			t.Fatal("retireFinishedMarks ignored non-ENOENT read error on source RESTORE.json")
		}
		if err := rt.withdrawJournal(cfg, j, make([]bool, len(j.Moves))); err == nil {
			t.Fatal("withdrawJournal succeeded despite non-ENOENT read error on source RESTORE.json")
		}
		if _, err := os.Lstat(jPath); err != nil {
			t.Fatalf("withdrawJournal removed journal despite source RESTORE.json read error: %v", err)
		}

		if err := os.Remove(srcRecPath); err != nil {
			t.Fatal(err)
		}
		corrupt := []byte("{corrupt-record\n")
		if err := os.WriteFile(srcRecPath, corrupt, 0o600); err != nil {
			t.Fatal(err)
		}
		jCorrupt, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: "prior"}, staged, staged, 2, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt (corrupt RESTORE.json): %v", err)
		}
		if jCorrupt.PriorPutBackAt != "" || jCorrupt.PriorPutBackBy != "" {
			t.Fatalf("corrupt RESTORE.json populated PriorPutBack: %+v", jCorrupt)
		}
		if err := rt.retireFinishedMarks(cfg, jCorrupt); err != nil {
			t.Fatalf("retireFinishedMarks (corrupt RESTORE.json): %v", err)
		}
		if after, err := os.ReadFile(srcRecPath); err != nil || string(after) != string(corrupt) {
			t.Fatalf("retireFinishedMarks altered corrupt RESTORE.json: err=%v got=%q", err, string(after))
		}
	})

	t.Run("prior_settlement_presence_and_raw_bytes_across_overwrite_withdrawal_and_retry", func(t *testing.T) {
		const srcName = "Restorable-20261203T135500Z-before-restore-to-seq1"
		cases := []struct {
			name         string
			seedPresent  bool
			seedBytes    []byte
			expectReadOK bool
		}{
			{name: "absent", seedPresent: false},
			{name: "zero_byte", seedPresent: true, seedBytes: []byte{}},
			{name: "corrupt_non_utf8", seedPresent: true, seedBytes: []byte{0xff, 0xfe, 0x00, '{', 0x80, 0xc3, 0x28, '\n'}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				home := t.TempDir()
				cfg := Settings{Identity: Identity{
					LedgerPath: filepath.Join(home, "ledger.jsonl"),
					DBPath:     filepath.Join(home, "aii.db"),
					KeyPath:    filepath.Join(home, "identity.sec"),
				}}
				if err := os.WriteFile(cfg.Identity.LedgerPath, []byte("live-ledger\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfg.Identity.DBPath, []byte("live-db"), 0o600); err != nil {
					t.Fatal(err)
				}
				staging := filepath.Join(stagingParent(home), RestoreStagePrefix+"raw")
				setDir := filepath.Join(staging, "set")
				if err := os.MkdirAll(setDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(setDir, "ledger.jsonl"), []byte("staged-ledger\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(setDir, SnapshotDB), []byte("staged-db"), 0o600); err != nil {
					t.Fatal(err)
				}
				var wantHash [32]byte
				if tc.seedPresent {
					if err := os.WriteFile(restoreSettlePath(cfg), tc.seedBytes, 0o600); err != nil {
						t.Fatal(err)
					}
					wantHash = sha256.Sum256(tc.seedBytes)
				}
				j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, setDir, staging, 1, "fp", "Restorable", fixedNow)
				if err != nil {
					t.Fatalf("planRestoreMovesAt: %v", err)
				}
				jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
				jRaw, err := json.MarshalIndent(j, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(jPath, append(jRaw, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}

				type stopAtCleanup struct{}
				runToCleanup := func() {
					stopped := false
					rt := &Runtime{RestoreStep: func(step string) {
						if step == "cleanup" {
							panic(stopAtCleanup{})
						}
					}}
					func() {
						defer func() {
							if r := recover(); r != nil {
								if _, ok := r.(stopAtCleanup); ok {
									stopped = true
									return
								}
								panic(r)
							}
						}()
						if err := rt.finishRestore(cfg, j); err != nil {
							t.Fatalf("finishRestore before cleanup: %v", err)
						}
					}()
					if !stopped {
						t.Fatal("finishRestore did not reach cleanup stop point")
					}
				}
				checkMidpoint := func(pass string) {
					midSettle, ok, err := ReadRestoreSettlement(cfg)
					if err != nil || !ok {
						t.Fatalf("%s: ReadRestoreSettlement before withdrawal: ok=%v err=%v", pass, ok, err)
					}
					if midSettle.RestoreID != restoreIDOf(j) {
						t.Fatalf("%s: midpoint RestoreID = %q, want %q", pass, midSettle.RestoreID, restoreIDOf(j))
					}
					if midSettle.EarlierPresent != tc.seedPresent {
						t.Fatalf("%s: midpoint EarlierPresent = %v, want %v", pass, midSettle.EarlierPresent, tc.seedPresent)
					}
					if tc.seedPresent {
						if midSettle.Earlier != "" {
							t.Fatalf("%s: raw-encoded predecessor duplicated into Earlier string: %q", pass, midSettle.Earlier)
						}
						if !bytes.Equal(midSettle.EarlierRaw, tc.seedBytes) {
							t.Fatalf("%s: midpoint EarlierRaw len=%d hash=%x, want len=%d hash=%x", pass, len(midSettle.EarlierRaw), sha256.Sum256(midSettle.EarlierRaw), len(tc.seedBytes), wantHash)
						}
					} else if len(midSettle.EarlierRaw) != 0 || midSettle.Earlier != "" {
						t.Fatalf("%s: absent prior seed unexpectedly carried earlier bytes/string: raw=%d str=%q", pass, len(midSettle.EarlierRaw), midSettle.Earlier)
					}
				}
				runToCleanup()
				checkMidpoint("after_first_overwrite")
				runToCleanup()
				checkMidpoint("after_retry_overwrite")

				if err := os.Remove(cfg.Identity.LedgerPath); err != nil {
					t.Fatal(err)
				}
				rtRec := New(Wires{Active: func(id Identity) Identity { return id }})
				if err := rtRec.PerformPendingRestore(t.Context(), cfg, nil); err != nil {
					t.Fatalf("PerformPendingRestore withdrawal: %v", err)
				}
				checkSettle := func(phase string) {
					raw, err := os.ReadFile(restoreSettlePath(cfg))
					if !tc.seedPresent {
						if !os.IsNotExist(err) {
							t.Fatalf("%s: expected settlement absent, got err=%v len=%d", phase, err, len(raw))
						}
						return
					}
					if err != nil {
						t.Fatalf("%s: expected settlement present, got err=%v", phase, err)
					}
					if len(raw) != len(tc.seedBytes) || sha256.Sum256(raw) != wantHash {
						t.Fatalf("%s: settlement bytes changed: got len=%d hash=%x, want len=%d hash=%x", phase, len(raw), sha256.Sum256(raw), len(tc.seedBytes), wantHash)
					}
					if _, _, rerr := ReadRestoreSettlement(cfg); rerr == nil {
						t.Fatalf("%s: ReadRestoreSettlement unexpectedly succeeded on preserved corrupt/empty file", phase)
					}
				}
				checkSettle("after_withdrawal")
				if err := rtRec.retireFinishedMarks(cfg, j); err != nil {
					t.Fatalf("retry retireFinishedMarks: %v", err)
				}
				checkSettle("after_retry")
			})
		}

		t.Run("legacy_earlier_string_compatibility", func(t *testing.T) {
			home := t.TempDir()
			cfg := Settings{Identity: Identity{
				LedgerPath: filepath.Join(home, "ledger.jsonl"),
				DBPath:     filepath.Join(home, "aii.db"),
				KeyPath:    filepath.Join(home, "identity.sec"),
			}}
			staged := filepath.Join(home, "staged")
			if err := os.MkdirAll(staged, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(staged, "ledger.jsonl"), []byte{}, 0o600); err != nil {
				t.Fatal(err)
			}
			j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, staged, staged, 1, "fp", "Restorable", fixedNow)
			if err != nil {
				t.Fatalf("planRestoreMovesAt: %v", err)
			}
			priorLegacy := []byte(`{"at":"2026-12-03T13:00:00Z","source":"snapshot","name":"ledger-20261203T130000Z-seq1","restore_id":"rid_older"}` + "\n")
			ownLegacyFmt := RestoreSettlement{
				At:        fixedNow,
				Source:    j.Request.Source,
				Name:      j.Request.Name,
				RestoreID: restoreIDOf(j),
				Earlier:   string(priorLegacy),
			}
			raw, err := json.MarshalIndent(ownLegacyFmt, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(restoreSettlePath(cfg), append(raw, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, present, err := earlierSettlement(cfg, j); err != nil || !present || !bytes.Equal(got, priorLegacy) {
				t.Fatalf("earlierSettlement failed legacy Earlier compat: err=%v present=%v got=%q", err, present, got)
			}
			rt := &Runtime{}
			if err := rt.retireFinishedMarks(cfg, j); err != nil {
				t.Fatalf("retireFinishedMarks legacy Earlier compat: %v", err)
			}
			if after, err := os.ReadFile(restoreSettlePath(cfg)); err != nil || !bytes.Equal(after, priorLegacy) {
				t.Fatalf("retireFinishedMarks did not restore legacy Earlier string: err=%v got=%q", err, after)
			}
			if err := rt.retireFinishedMarks(cfg, j); err != nil {
				t.Fatalf("retry retireFinishedMarks legacy Earlier compat: %v", err)
			}
			if after, err := os.ReadFile(restoreSettlePath(cfg)); err != nil || !bytes.Equal(after, priorLegacy) {
				t.Fatalf("retry altered restored legacy Earlier string: err=%v got=%q", err, after)
			}
		})
	})

	t.Run("forward_put_back_mark_failure_retains_journal_and_retry_marks_before_assertions", func(t *testing.T) {
		const srcName = "Restorable-20261203T135500Z-before-restore-to-seq1"
		home := t.TempDir()
		cfg := Settings{Identity: Identity{
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(home, "aii.db"),
			KeyPath:    filepath.Join(home, "identity.sec"),
		}}
		if err := os.WriteFile(cfg.Identity.LedgerPath, []byte("live-ledger\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg.Identity.DBPath, []byte("live-db"), 0o600); err != nil {
			t.Fatal(err)
		}
		srcDir := filepath.Join(setAsideRoot(cfg), srcName)
		if err := os.MkdirAll(srcDir, 0o700); err != nil {
			t.Fatal(err)
		}
		srcRecPath := filepath.Join(srcDir, RestoreRecordName)
		unmarked := RestoreRecord{
			SetAsideAt:   "2026-12-03T13:55:00Z",
			Identity:     "fp",
			WasThrough:   2,
			RestoredFrom: "ledger-20261203T135000Z-seq1",
			RestoredTo:   1,
			Witnessed:    -1,
		}
		recRaw, err := json.MarshalIndent(unmarked, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcRecPath, append(recRaw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		staging := filepath.Join(stagingParent(home), RestoreStagePrefix+"fwd")
		setDir := filepath.Join(staging, "set")
		if err := os.MkdirAll(setDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(setDir, "ledger.jsonl"), []byte("staged-ledger\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(setDir, SnapshotDB), []byte("staged-db"), 0o600); err != nil {
			t.Fatal(err)
		}

		j, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, setDir, staging, 1, "fp", "Restorable", fixedNow)
		if err != nil {
			t.Fatalf("planRestoreMovesAt: %v", err)
		}
		jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
		jRaw, err := json.MarshalIndent(j, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(jPath, append(jRaw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}

		backupRec := filepath.Join(home, "src-restore-backup.json")
		injected := false
		rtFail := &Runtime{RestoreStep: func(step string) {
			if step == "moved" && !injected {
				injected = true
				if err := os.Rename(srcRecPath, backupRec); err != nil {
					t.Fatalf("rename srcRecPath aside: %v", err)
				}
				if err := os.MkdirAll(srcRecPath, 0o700); err != nil {
					t.Fatalf("mkdir EISDIR trap: %v", err)
				}
			}
		}}
		if err := rtFail.finishRestore(cfg, j); err == nil {
			t.Fatal("finishRestore succeeded despite forward source RESTORE.json read error")
		}
		if !injected {
			t.Fatal("RestoreStep moved hook did not run")
		}
		if _, err := os.Lstat(jPath); err != nil {
			t.Fatalf("journal was not retained after forward put-back mark failure: %v", err)
		}

		if err := os.Remove(srcRecPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backupRec, srcRecPath); err != nil {
			t.Fatal(err)
		}
		rtRetry := New(Wires{Active: func(id Identity) Identity { return id }})
		if err := rtRetry.PerformPendingRestore(t.Context(), cfg, nil); err != nil {
			t.Fatalf("PerformPendingRestore retry after access resumed: %v", err)
		}
		if _, err := os.Lstat(jPath); !os.IsNotExist(err) {
			t.Fatalf("journal survived successful retry: err=%v", err)
		}
		rawAfter, err := os.ReadFile(srcRecPath)
		if err != nil {
			t.Fatalf("read source RESTORE.json after retry: %v", err)
		}
		var recAfter RestoreRecord
		if err := json.Unmarshal(rawAfter, &recAfter); err != nil {
			t.Fatalf("unmarshal source RESTORE.json after retry: %v", err)
		}
		if recAfter.PutBackAt != j.Restored.SetAsideAt || recAfter.PutBackBy != restoreIDOf(j) {
			t.Fatalf("retry did not persist put-back mark: got (%q, %q), want (%q, %q)", recAfter.PutBackAt, recAfter.PutBackBy, j.Restored.SetAsideAt, restoreIDOf(j))
		}

		native, ok, err := ReadRestoreSettlement(cfg)
		if err != nil || !ok {
			t.Fatalf("ReadRestoreSettlement after retry: ok=%v err=%v", ok, err)
		}
		st, err := store.NewForTest(filepath.Join(home, "assert.db"))
		if err != nil {
			t.Fatalf("store.NewForTest: %v", err)
		}
		defer st.Close()
		rtAssert := New(Wires{
			Active: func(id Identity) Identity { return id },
			Safe:   func() bool { return false },
			Store:  func() *store.Store { return st },
		})
		var asserted []RestoreAssertion
		if err := rtAssert.AssertRestores(cfg, &native, false, func(a RestoreAssertion) error {
			asserted = append(asserted, a)
			return nil
		}); err != nil {
			t.Fatalf("AssertRestores: %v", err)
		}
		for _, a := range asserted {
			m, _ := a["restore"].(map[string]any)
			if sa, _ := m["set_aside"].(string); sa == srcName {
				t.Fatalf("AssertRestores asserted the previously undone source set %q: %+v", srcName, a)
			}
		}
		if len(asserted) != 1 {
			t.Fatalf("AssertRestores wrote %d assertion(s), want 1 (the new native restore only)", len(asserted))
		}
	})

	t.Run("successive_distinct_restores_keep_single_earlier_representation_and_unwind", func(t *testing.T) {
		const srcName = "Restorable-20261203T135500Z-before-restore-to-seq1"
		makeStage := func(t *testing.T, home, tag, ledgerBody, dbBody string) (string, string) {
			t.Helper()
			staging := filepath.Join(stagingParent(home), RestoreStagePrefix+tag)
			setDir := filepath.Join(staging, "set")
			if err := os.MkdirAll(setDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(setDir, "ledger.jsonl"), []byte(ledgerBody), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(setDir, SnapshotDB), []byte(dbBody), 0o600); err != nil {
				t.Fatal(err)
			}
			return staging, setDir
		}
		runToCleanup := func(t *testing.T, cfg Settings, j RestoreJournal) {
			t.Helper()
			type stopAtCleanup struct{}
			stopped := false
			rt := &Runtime{RestoreStep: func(step string) {
				if step == "cleanup" {
					panic(stopAtCleanup{})
				}
			}}
			func() {
				defer func() {
					if r := recover(); r != nil {
						if _, ok := r.(stopAtCleanup); ok {
							stopped = true
							return
						}
						panic(r)
					}
				}()
				if err := rt.finishRestore(cfg, j); err != nil {
					t.Fatalf("finishRestore before cleanup: %v", err)
				}
			}()
			if !stopped {
				t.Fatal("finishRestore did not reach cleanup stop point")
			}
		}

		t.Run("valid_utf8_chain", func(t *testing.T) {
			home := t.TempDir()
			cfg := Settings{Identity: Identity{
				LedgerPath: filepath.Join(home, "ledger.jsonl"),
				DBPath:     filepath.Join(home, "aii.db"),
				KeyPath:    filepath.Join(home, "identity.sec"),
			}}
			if err := os.WriteFile(cfg.Identity.LedgerPath, []byte("live-0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg.Identity.DBPath, []byte("db-0"), 0o600); err != nil {
				t.Fatal(err)
			}
			s0 := RestoreSettlement{
				At:        fixedNow.Add(-2 * time.Minute),
				Source:    SourceSnapshot,
				Name:      "ledger-20261203T135000Z-seq1",
				RestoreID: "rid_gen0",
			}
			s0Raw, err := json.MarshalIndent(s0, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			s0Raw = append(s0Raw, '\n')
			if err := os.WriteFile(restoreSettlePath(cfg), s0Raw, 0o600); err != nil {
				t.Fatal(err)
			}

			st1, set1 := makeStage(t, home, "gen1", "live-1\n", "db-1")
			j1, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, set1, st1, 1, "fp", "Restorable", fixedNow)
			if err != nil {
				t.Fatalf("plan j1: %v", err)
			}
			rt := New(Wires{Active: func(id Identity) Identity { return id }})
			if err := rt.finishRestore(cfg, j1); err != nil {
				t.Fatalf("finishRestore j1: %v", err)
			}
			gen1Raw, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil {
				t.Fatal(err)
			}
			var s1 RestoreSettlement
			if err := json.Unmarshal(gen1Raw, &s1); err != nil {
				t.Fatal(err)
			}
			if s1.RestoreID != restoreIDOf(j1) || s1.Earlier != string(s0Raw) || s1.EarlierPresent || len(s1.EarlierRaw) != 0 {
				t.Fatalf("gen1 did not keep single Earlier representation: id=%q present=%v rawLen=%d", s1.RestoreID, s1.EarlierPresent, len(s1.EarlierRaw))
			}
			if bytes.Contains(gen1Raw, []byte(`"earlier_raw"`)) || bytes.Contains(gen1Raw, []byte(`"earlier_present"`)) {
				t.Fatalf("gen1 JSON duplicated predecessor into earlier_raw/earlier_present: %s", string(gen1Raw))
			}

			st2, set2 := makeStage(t, home, "gen2", "live-2\n", "db-2")
			j2, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, set2, st2, 1, "fp", "Restorable", fixedNow.Add(time.Second))
			if err != nil {
				t.Fatalf("plan j2: %v", err)
			}
			jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
			j2Raw, err := json.MarshalIndent(j2, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(jPath, append(j2Raw, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			runToCleanup(t, cfg, j2)

			gen2Raw, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil {
				t.Fatal(err)
			}
			var s2 RestoreSettlement
			if err := json.Unmarshal(gen2Raw, &s2); err != nil {
				t.Fatal(err)
			}
			if s2.RestoreID != restoreIDOf(j2) || s2.Earlier != string(gen1Raw) || s2.EarlierPresent || len(s2.EarlierRaw) != 0 {
				t.Fatalf("gen2 did not keep single Earlier representation: id=%q present=%v rawLen=%d", s2.RestoreID, s2.EarlierPresent, len(s2.EarlierRaw))
			}
			if bytes.Contains(gen2Raw, []byte(`"earlier_raw"`)) || bytes.Contains(gen2Raw, []byte(`"earlier_present"`)) {
				t.Fatalf("gen2 JSON duplicated predecessor into earlier_raw/earlier_present: %s", string(gen2Raw))
			}

			if err := os.Remove(cfg.Identity.LedgerPath); err != nil {
				t.Fatal(err)
			}
			if err := rt.PerformPendingRestore(t.Context(), cfg, nil); err != nil {
				t.Fatalf("PerformPendingRestore withdraw j2: %v", err)
			}
			afterJ2, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil || !bytes.Equal(afterJ2, gen1Raw) {
				t.Fatalf("withdrawing j2 did not restore gen1Raw verbatim: err=%v len=%d want=%d", err, len(afterJ2), len(gen1Raw))
			}
			if err := rt.retireFinishedMarks(cfg, j1); err != nil {
				t.Fatalf("retireFinishedMarks j1: %v", err)
			}
			afterJ1, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil || !bytes.Equal(afterJ1, s0Raw) {
				t.Fatalf("unwinding j1 did not restore s0Raw verbatim: err=%v len=%d want=%d", err, len(afterJ1), len(s0Raw))
			}
		})

		t.Run("non_utf8_chain_unwinds_through_two_distinct_restores", func(t *testing.T) {
			home := t.TempDir()
			cfg := Settings{Identity: Identity{
				LedgerPath: filepath.Join(home, "ledger.jsonl"),
				DBPath:     filepath.Join(home, "aii.db"),
				KeyPath:    filepath.Join(home, "identity.sec"),
			}}
			if err := os.WriteFile(cfg.Identity.LedgerPath, []byte("live-0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg.Identity.DBPath, []byte("db-0"), 0o600); err != nil {
				t.Fatal(err)
			}
			b0 := []byte{0xff, 0xfe, 0x00, '{', 0x80, 0xc3, 0x28, '\n'}
			hashB0 := sha256.Sum256(b0)
			if err := os.WriteFile(restoreSettlePath(cfg), b0, 0o600); err != nil {
				t.Fatal(err)
			}

			st1, set1 := makeStage(t, home, "bin1", "live-1\n", "db-1")
			j1, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, set1, st1, 1, "fp", "Restorable", fixedNow)
			if err != nil {
				t.Fatalf("plan j1: %v", err)
			}
			rt := New(Wires{Active: func(id Identity) Identity { return id }})
			if err := rt.finishRestore(cfg, j1); err != nil {
				t.Fatalf("finishRestore j1: %v", err)
			}
			gen1Raw, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil {
				t.Fatal(err)
			}
			var s1 RestoreSettlement
			if err := json.Unmarshal(gen1Raw, &s1); err != nil {
				t.Fatal(err)
			}
			if s1.RestoreID != restoreIDOf(j1) || s1.Earlier != "" || !s1.EarlierPresent || !bytes.Equal(s1.EarlierRaw, b0) {
				t.Fatalf("gen1 over non-UTF-8 did not use sole raw representation: id=%q earlier=%q present=%v rawLen=%d", s1.RestoreID, s1.Earlier, s1.EarlierPresent, len(s1.EarlierRaw))
			}
			if bytes.Contains(gen1Raw, []byte(`"earlier":`)) {
				t.Fatalf("gen1 over non-UTF-8 unexpectedly populated Earlier string: %s", string(gen1Raw))
			}

			st2, set2 := makeStage(t, home, "bin2", "live-2\n", "db-2")
			j2, err := planRestoreMovesAt(cfg, RestoreRequest{Source: SourceSetAside, Name: srcName}, set2, st2, 1, "fp", "Restorable", fixedNow.Add(time.Second))
			if err != nil {
				t.Fatalf("plan j2: %v", err)
			}
			jPath := filepath.Join(restoreDir(cfg), RestoreJournalName)
			j2Raw, err := json.MarshalIndent(j2, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(jPath, append(j2Raw, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			runToCleanup(t, cfg, j2)

			gen2Raw, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil {
				t.Fatal(err)
			}
			var s2 RestoreSettlement
			if err := json.Unmarshal(gen2Raw, &s2); err != nil {
				t.Fatal(err)
			}
			if s2.RestoreID != restoreIDOf(j2) || s2.Earlier != string(gen1Raw) || s2.EarlierPresent || len(s2.EarlierRaw) != 0 {
				t.Fatalf("gen2 over gen1 did not use sole Earlier representation: id=%q present=%v rawLen=%d", s2.RestoreID, s2.EarlierPresent, len(s2.EarlierRaw))
			}
			if bytes.Contains(gen2Raw, []byte(`"earlier_raw"`)) || bytes.Contains(gen2Raw, []byte(`"earlier_present"`)) {
				t.Fatalf("gen2 unexpectedly duplicated gen1Raw into earlier_raw/earlier_present: %s", string(gen2Raw))
			}

			if err := os.Remove(cfg.Identity.LedgerPath); err != nil {
				t.Fatal(err)
			}
			if err := rt.PerformPendingRestore(t.Context(), cfg, nil); err != nil {
				t.Fatalf("PerformPendingRestore withdraw j2: %v", err)
			}
			afterJ2, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil || !bytes.Equal(afterJ2, gen1Raw) {
				t.Fatalf("withdrawing j2 did not restore gen1Raw verbatim: err=%v len=%d want=%d", err, len(afterJ2), len(gen1Raw))
			}
			if err := rt.retireFinishedMarks(cfg, j1); err != nil {
				t.Fatalf("retireFinishedMarks j1: %v", err)
			}
			afterJ1, err := os.ReadFile(restoreSettlePath(cfg))
			if err != nil || len(afterJ1) != len(b0) || sha256.Sum256(afterJ1) != hashB0 {
				t.Fatalf("unwinding j1 did not restore b0 verbatim: err=%v len=%d hash=%x wantHash=%x", err, len(afterJ1), sha256.Sum256(afterJ1), hashB0)
			}
		})
	})
}

func stagingParent(home string) string { return canonicalDir(home) }
