package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func assertExperienceIDsState(t *testing.T, ledgerPath string, a *App, wantPresent, wantAbsent []string) {
	t.Helper()
	inLedger := map[string]bool{}
	if err := ledger.Stream(ledgerPath, func(evt *ledger.Event) error {
		if evt.Type != ledger.EventExperienceCreate {
			return nil
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(evt.Payload, &p); err == nil && p.ID != "" {
			inLedger[p.ID] = true
		}
		return nil
	}); err != nil {
		t.Fatalf("stream ledger %s: %v", ledgerPath, err)
	}

	inDB := map[string]bool{}
	rows, err := a.store.DB().Query(`SELECT id FROM experiences`)
	if err != nil {
		t.Fatalf("query experiences table: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan experience id: %v", err)
		}
		inDB[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate experiences rows: %v", err)
	}

	for _, id := range wantPresent {
		if !inLedger[id] {
			t.Fatalf("expected experience %q in ledger %s after restart, absent", id, ledgerPath)
		}
		if !inDB[id] {
			t.Fatalf("expected experience %q in SQLite projection after restart, absent", id)
		}
	}
	for _, id := range wantAbsent {
		if inLedger[id] {
			t.Fatalf("post-snapshot experience %q still present in ledger %s after restore", id, ledgerPath)
		}
		if inDB[id] {
			t.Fatalf("post-snapshot experience %q still present in SQLite projection after restore", id)
		}
	}
}

func TestH10L31PendingRestorePathLayouts(t *testing.T) {
	runSuccessJourney := func(t *testing.T, label, tag string, cfg *Config, dataDir string) {
		t.Helper()
		boot := func() *App {
			t.Helper()
			a := New(cfg)
			if err := startLiveForTest(a); err != nil {
				t.Fatalf("%s boot: %v", label, err)
			}
			if reason, safe := a.SafeMode(); safe {
				stopApp(t, a)
				t.Fatalf("%s boot entered SAFE: %s", label, reason)
			}
			return a
		}

		snapIDs := []string{fmt.Sprintf("exp_%s_snap_0", tag), fmt.Sprintf("exp_%s_snap_1", tag)}
		afterIDs := []string{fmt.Sprintf("exp_%s_after_0", tag), fmt.Sprintf("exp_%s_after_1", tag), fmt.Sprintf("exp_%s_after_2", tag)}

		a := boot()
		for _, id := range snapIDs {
			appendFixtureEvent(t, a, cfg.Identity.KeyPath, id)
		}
		fixtureBackupPass(t, a)
		kept := continuityDoor(a).View().Snapshots
		if len(kept) == 0 {
			stopApp(t, a)
			t.Fatalf("%s: expected snapshot after maintenancePass", label)
		}
		snap := kept[0].Name
		at := a.ledger.LastSeq()
		stopApp(t, a)

		a = boot()
		for _, id := range afterIDs {
			appendFixtureEvent(t, a, cfg.Identity.KeyPath, id)
		}
		later := a.ledger.LastSeq()
		if later != at+uint64(len(afterIDs)) {
			stopApp(t, a)
			t.Fatalf("%s: unexpected seq progression: at=%d later=%d", label, at, later)
		}
		if err := askRestore(t, a, continuity.SourceSnapshot, snap); err != nil {
			stopApp(t, a)
			t.Fatalf("%s: askRestore(%s): %v", label, snap, err)
		}
		stopApp(t, a)

		a = boot()
		defer stopApp(t, a)

		if raw, err := os.ReadFile(filepath.Join(dataDir, continuity.RestoreFailedName)); err == nil {
			t.Fatalf("%s: pending restore was refused on restart: %s", label, strings.TrimSpace(string(raw)))
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: stat restore-failed: %v", label, err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, continuity.RestoreRequestName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: restore request file still present after restart: err=%v", label, err)
		}
		if got := a.ledger.LastSeq(); got != at+saidRestore {
			t.Fatalf("%s: restart did not restore to snapshot: got seq=%d, want %d (at=%d + saidRestore=%d; pre-restore later=%d)",
				label, got, at+saidRestore, at, saidRestore, later)
		}
		assertExperienceIDsState(t, cfg.Identity.LedgerPath, a, snapIDs, afterIDs)
		sets := continuityDoor(a).View().SetAside
		if len(sets) != 1 || sets[0].WasThrough != later || sets[0].RestoredTo != at || sets[0].RestoredFrom != snap {
			t.Fatalf("%s: unexpected set-aside state after restore: %+v", label, sets)
		}
	}

	t.Run("default_relative_paths", func(t *testing.T) {
		home := t.TempDir()
		realHome, err := filepath.EvalSymlinks(home)
		if err != nil {
			t.Fatal(err)
		}

		home = realHome
		t.Chdir(home)

		def := defaultConfig()
		wantLedger := filepath.Join("data", "ledger.jsonl")
		wantDB := filepath.Join("data", "aii.db")
		wantKey := filepath.Join("data", "identity.sec")
		if def.Identity.LedgerPath != wantLedger || def.Identity.DBPath != wantDB || def.Identity.KeyPath != wantKey {
			t.Fatalf("unexpected defaultConfig identity paths: %+v", def.Identity)
		}

		if err := fileperm.MkdirOwnerOnly(filepath.Join(home, "data")); err != nil {
			t.Fatal(err)
		}
		keyPath, ledgerPath, dbPath := birthFixture(t, "data", "DefaultRel")
		if keyPath != wantKey || ledgerPath != wantLedger || dbPath != wantDB {
			t.Fatalf("birthFixture paths mismatch: key=%q ledger=%q db=%q", keyPath, ledgerPath, dbPath)
		}
		buildPriorProjection(t, ledgerPath, dbPath)

		cfg := safebootConfig(t, home, "DefaultRel", def.Identity.KeyPath, def.Identity.LedgerPath, def.Identity.DBPath)
		runSuccessJourney(t, "default_relative_paths", "rel", cfg, "data")
	})

	t.Run("parent_directory_symlink_alias", func(t *testing.T) {
		root, realData := privateFixtureHome(t)
		linkData := filepath.Join(root, "linkdata")
		if err := os.Symlink(realData, linkData); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}

		keyPath, ledgerPath, dbPath := birthFixture(t, linkData, "AliasData")
		buildPriorProjection(t, ledgerPath, dbPath)

		cfg := safebootConfig(t, root, "AliasData", keyPath, ledgerPath, dbPath)
		runSuccessJourney(t, "parent_directory_symlink_alias", "alias", cfg, linkData)
	})

	t.Run("separate_directories_refused", func(t *testing.T) {
		root, ledgerDir := privateFixtureHome(t)
		dbDir := filepath.Join(root, "db-dir")
		if err := os.MkdirAll(dbDir, 0o700); err != nil {
			t.Fatal(err)
		}
		keyPath, ledgerPath, origDBPath := birthFixture(t, ledgerDir, "SeparateDirs")
		buildPriorProjection(t, ledgerPath, origDBPath)

		setupCfg := safebootConfig(t, root, "SeparateDirs", keyPath, ledgerPath, origDBPath)
		snapIDs := []string{"exp_sep_snap_0", "exp_sep_snap_1"}
		afterIDs := []string{"exp_sep_after_0", "exp_sep_after_1", "exp_sep_after_2"}

		a := New(setupCfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("separate_dirs boot1: %v", err)
		}
		for _, id := range snapIDs {
			appendFixtureEvent(t, a, keyPath, id)
		}
		fixtureBackupPass(t, a)
		kept := continuityDoor(a).View().Snapshots
		if len(kept) == 0 {
			stopApp(t, a)
			t.Fatal("separate_dirs: expected snapshot after fixtureBackupPass")
		}
		snap := kept[0].Name
		for _, id := range afterIDs {
			appendFixtureEvent(t, a, keyPath, id)
		}
		later := a.ledger.LastSeq()
		stopApp(t, a)

		for _, stale := range []string{origDBPath, origDBPath + "-wal", origDBPath + "-shm", origDBPath + ".lock"} {
			if err := os.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("remove setup db %s: %v", stale, err)
			}
		}
		dbPath := filepath.Join(dbDir, "aii.db")
		buildPriorProjection(t, ledgerPath, dbPath)
		cfg := safebootConfig(t, root, "SeparateDirs", keyPath, ledgerPath, dbPath)

		kp, err := crypto.LoadKeyPair(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		rawReq, err := json.Marshal(continuity.RestoreRequest{
			Source:   continuity.SourceSnapshot,
			Name:     snap,
			Identity: kp.Fingerprint(),
		})
		if err != nil {
			t.Fatal(err)
		}
		reqPath := filepath.Join(ledgerDir, continuity.RestoreRequestName)
		if err := os.WriteFile(reqPath, rawReq, 0o600); err != nil {
			t.Fatal(err)
		}

		a = New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("separate_dirs boot2: %v", err)
		}
		defer stopApp(t, a)
		if reason, safe := a.SafeMode(); safe {
			t.Fatalf("separate_dirs boot2 entered SAFE: %s", reason)
		}

		if got := a.ledger.LastSeq(); got != later {
			t.Fatalf("separate_dirs restore was not refused: seq=%d, want unchanged %d", got, later)
		}
		assertExperienceIDsState(t, ledgerPath, a, append(append([]string{}, snapIDs...), afterIDs...), nil)
		if _, err := os.Stat(reqPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused separate_dirs restore request was not withdrawn: err=%v", err)
		}
		failedBytes, err := os.ReadFile(filepath.Join(ledgerDir, continuity.RestoreFailedName))
		if err != nil {
			t.Fatalf("expected restore-failed.json for separate directories: %v", err)
		}
		if !strings.Contains(string(failedBytes), "different directories") {
			t.Fatalf("restore-failed.json did not name separate-directories refusal: %s", string(failedBytes))
		}
		if sets := continuityDoor(a).View().SetAside; len(sets) != 0 {
			t.Fatalf("separate_dirs refusal created set-aside set: %+v", sets)
		}
	})
}
