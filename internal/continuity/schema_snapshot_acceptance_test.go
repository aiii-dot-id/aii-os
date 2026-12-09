package continuity

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

// Opt-in acceptance over an operator-supplied stable snapshot, never a live
// identity directory. No identity starts, credentials load or workers run.
// The ordinary suite's synthetic historical fixtures remain mandatory.
func TestSchemaUpgradeOperatorSnapshot(t *testing.T) {
	dir := os.Getenv("AII_SCHEMA_SNAPSHOT")
	if dir == "" {
		t.Skip("set AII_SCHEMA_SNAPSHOT to an isolated complete snapshot")
	}
	before := snapshotFileHashes(t, dir)
	t.Cleanup(func() {
		if !reflect.DeepEqual(before, snapshotFileHashes(t, dir)) {
			t.Error("snapshot source changed during qualification")
		}
	})
	data, err := os.ReadFile(filepath.Join(dir, snapshotReceiptName))
	if err != nil {
		t.Fatal(err)
	}
	var receipt snapshotReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatal(err)
	}
	r := New(Wires{})
	if err := r.proveSnapshotIn(t.Context(), Settings{}, dir, receipt, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	// The production restore proof verifies the whole signed/witnessed chain,
	// its captured boundary and runtime counts. Additionally compare every
	// pre-existing cell of unchanged runtime tables, not only their counts.
	original, upgraded := filepath.Join(t.TempDir(), "before.db"), filepath.Join(t.TempDir(), "after.db")
	for _, dst := range []string{original, upgraded} {
		if err := copyFile(filepath.Join(dir, SnapshotDB), dst); err != nil {
			t.Fatal(err)
		}
	}
	old, err := store.OpenReadOnly(original)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	current, err := store.OpenAndReplay(t.Context(), upgraded, store.MirrorHead{Seq: receipt.LastSeq, Hash: receipt.LastHash}, func(yield func(*ledger.Event) error) error {
		return ledger.Stream(filepath.Join(dir, "ledger.jsonl"), yield)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	checked, skipped, err := verifySnapshotRuntimeTables(old.DB(), current.DB(), receipt.Runtime.Ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("verified signed snapshot through seq %d; runtime values preserved across %d tables (skipped absent zero-count predecessors: %v); source unchanged", receipt.LastSeq, checked, skipped)
}

func snapshotFileHashes(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("snapshot member is not a regular file: %s", entry.Name())
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		out[path] = [32]byte(h.Sum(nil))
		return closeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func snapshotTableExists(db *sql.DB, table string) (bool, error) {
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=? COLLATE NOCASE)`, table).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

// verifySnapshotRuntimeTables checks every ephemeral table named in a snapshot
// receipt against oldDB and currentDB. A key outside store.Catalog is skipped
// ONLY when it is an authoritative historical predecessor named by
// store.HistoricalCommunicationTables(), proven absent from the source (and
// upgraded) database, AND its captured count is zero; unknown
// non-catalog names, present predecessors (even with zero rows), and absent
// predecessors with nonzero counts are all refused.
func verifySnapshotRuntimeTables(oldDB, currentDB *sql.DB, ephemeral map[string]int64) (int, []string, error) {
	knownPredecessors := make(map[string]bool)
	for _, name := range store.HistoricalCommunicationTables() {
		knownPredecessors[name] = true
	}
	tables := make([]string, 0, len(ephemeral))
	for table := range ephemeral {
		tables = append(tables, table)
	}
	sort.Strings(tables)

	checked := 0
	var skipped []string
	var errs []error
	for _, table := range tables {
		count := ephemeral[table]
		if _, exists := store.Catalog[table]; !exists {
			if !knownPredecessors[table] {
				return checked, skipped, fmt.Errorf("snapshot includes unknown non-catalog table %s (captured count %d)", table, count)
			}
			presentOld, err := snapshotTableExists(oldDB, table)
			if err != nil {
				return checked, skipped, fmt.Errorf("inspect source predecessor table %s: %w", table, err)
			}
			if presentOld {
				return checked, skipped, fmt.Errorf("snapshot includes converted predecessor %s (captured count %d); use its historical fixture proof", table, count)
			}
			presentCurrent, err := snapshotTableExists(currentDB, table)
			if err != nil {
				return checked, skipped, fmt.Errorf("inspect upgraded predecessor table %s: %w", table, err)
			}
			if presentCurrent {
				return checked, skipped, fmt.Errorf("upgraded database includes non-catalog predecessor %s; use its historical fixture proof", table)
			}
			if count != 0 {
				return checked, skipped, fmt.Errorf("snapshot receipt records inconsistent count %d for absent predecessor %s", count, table)
			}
			skipped = append(skipped, table)
			continue
		}
		columns, prior, err := snapshotTableDigestErr(oldDB, table, nil)
		if err != nil {
			return checked, skipped, err
		}
		_, after, err := snapshotTableDigestErr(currentDB, table, columns)
		if err != nil {
			return checked, skipped, err
		}
		if prior != after {
			errs = append(errs, fmt.Errorf("recorded runtime values changed in %s", table))
		}
		checked++
	}
	return checked, skipped, errors.Join(errs...)
}

func snapshotTableDigestErr(db *sql.DB, table string, columns []string) ([]string, [32]byte, error) {
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	if columns == nil {
		rows, err := db.Query("SELECT * FROM " + quote(table) + " LIMIT 0")
		if err != nil {
			return nil, [32]byte{}, err
		}
		columns, err = rows.Columns()
		rows.Close()
		if err != nil {
			return nil, [32]byte{}, err
		}
	}
	quoted := make([]string, len(columns))
	for i, name := range columns {
		quoted[i] = quote(name)
	}
	rows, err := db.Query("SELECT " + strings.Join(quoted, ",") + " FROM " + quote(table))
	if err != nil {
		return nil, [32]byte{}, err
	}
	defer rows.Close()
	values, into := make([]any, len(columns)), make([]any, len(columns))
	for i := range into {
		into[i] = &values[i]
	}
	var digests []string
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return nil, [32]byte{}, err
		}
		h := sha256.New()
		for _, value := range values {
			fmt.Fprintf(h, "%T:%q;", value, fmt.Sprint(value))
		}
		digests = append(digests, string(h.Sum(nil)))
	}
	if err := rows.Err(); err != nil {
		return nil, [32]byte{}, err
	}
	sort.Strings(digests)
	return columns, sha256.Sum256([]byte(strings.Join(digests, ""))), nil
}

func snapshotTableDigest(t *testing.T, db *sql.DB, table string, columns []string) ([]string, [32]byte) {
	t.Helper()
	cols, sum, err := snapshotTableDigestErr(db, table, columns)
	if err != nil {
		t.Fatal(err)
	}
	return cols, sum
}

func TestSnapshotRuntimeDigestChecksValuesAndTypesNotJustCounts(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE sample(value); INSERT INTO sample VALUES ('0012'), (NULL), (x'');`); err != nil {
		t.Fatal(err)
	}
	cols, before := snapshotTableDigest(t, db, "sample", nil)
	_, same := snapshotTableDigest(t, db, "sample", cols)
	if before != same {
		t.Fatal("identical read produced a different digest")
	}
	for _, change := range []string{
		`UPDATE sample SET value='0013' WHERE rowid=1`,
		`UPDATE sample SET value=12 WHERE rowid=1`,
		`UPDATE sample SET value='' WHERE value IS NULL`,
	} {
		if _, err := db.Exec(change); err != nil {
			t.Fatal(err)
		}
		_, after := snapshotTableDigest(t, db, "sample", cols)
		if before == after {
			t.Fatal("same row count concealed a changed runtime value/type")
		}
		before = after
	}
}

// A RETIRED ROW IS CARRIED AS WRITTEN. The standing offer (retired:
// a request's tool list is derived, never chosen) left a
// runtime_meta row in every identity that offered an operation. Opening
// neither reads nor rewrites it, in either of the forms it was written in,
// so the snapshot proof needs no conversion oracle.
func TestARetiredStandingOfferRowIsCarriedAsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "before.db")
	st, err := store.NewForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO runtime_meta VALUES
('tools.standing_offer','["second","first","second"]','choice-time'),
('other-owner','keep exactly','other-time')`); err != nil {
		t.Fatal(err)
	}
	cols, before := snapshotTableDigest(t, st.DB(), "runtime_meta", nil)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.NewForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, after := snapshotTableDigest(t, st.DB(), "runtime_meta", cols); after != before {
		t.Fatal("opening changed a retired runtime row")
	}
}

func TestSchemaUpgradeOperatorSnapshotAcceptsFreshSnapshotWithAbsentPredecessors(t *testing.T) {
	a, _, _ := maintAppWithRecovery(t)
	live(t, a, 2)
	cfg := a.configSnapshot()
	backups := a.backupsDir(cfg)
	res, err := a.continuity.takeSnapshot(t.Context(), cfg, backups, false)
	if err != nil {
		t.Fatalf("takeSnapshot: %v", err)
	}
	snapDir := openFixtureSnapshot(t, a, backups, res.Name)
	t.Setenv("AII_SCHEMA_SNAPSHOT", snapDir)
	TestSchemaUpgradeOperatorSnapshot(t)
}

func TestVerifySnapshotRuntimeTablesPredecessorRules(t *testing.T) {
	openPair := func(t *testing.T) (*store.Store, *store.Store) {
		t.Helper()
		dir := t.TempDir()
		oldSt, err := store.NewForTest(filepath.Join(dir, "old.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { oldSt.Close() })
		curSt, err := store.NewForTest(filepath.Join(dir, "cur.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { curSt.Close() })
		return oldSt, curSt
	}

	t.Run("skips absent predecessor with zero count", func(t *testing.T) {
		oldSt, curSt := openPair(t)
		checked, skipped, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
			"conversations":  0,
			"reach":          0,
			"correspondents": 0,
			"outbox_route":   0,
		})
		if err != nil {
			t.Fatalf("unexpected error for absent zero-count predecessors: %v", err)
		}
		if checked != 1 {
			t.Fatalf("checked = %d, want 1", checked)
		}
		wantSkipped := []string{"correspondents", "outbox_route", "reach"}
		if !reflect.DeepEqual(skipped, wantSkipped) {
			t.Fatalf("skipped = %v, want %v", skipped, wantSkipped)
		}
	})

	t.Run("refuses present predecessor with rows", func(t *testing.T) {
		oldSt, curSt := openPair(t)
		if _, err := oldSt.DB().Exec(`CREATE TABLE reach(id TEXT); INSERT INTO reach VALUES ('r1');`); err != nil {
			t.Fatal(err)
		}
		_, _, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
			"conversations": 0,
			"reach":         1,
		})
		if err == nil || !strings.Contains(err.Error(), "converted predecessor reach") {
			t.Fatalf("expected converted predecessor refusal for present reach, got: %v", err)
		}
	})

	t.Run("refuses present predecessor even when captured count is zero", func(t *testing.T) {
		oldSt, curSt := openPair(t)
		if _, err := oldSt.DB().Exec(`CREATE TABLE correspondents(id TEXT);`); err != nil {
			t.Fatal(err)
		}
		_, _, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
			"conversations":  0,
			"correspondents": 0,
		})
		if err == nil || !strings.Contains(err.Error(), "converted predecessor correspondents") {
			t.Fatalf("expected converted predecessor refusal for empty present correspondents, got: %v", err)
		}
	})

	t.Run("refuses present predecessor case-insensitively", func(t *testing.T) {
		oldSt, curSt := openPair(t)
		if _, err := oldSt.DB().Exec(`CREATE TABLE Reach(id TEXT);`); err != nil {
			t.Fatal(err)
		}
		_, _, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
			"conversations": 0,
			"reach":         0,
		})
		if err == nil || !strings.Contains(err.Error(), "converted predecessor reach") {
			t.Fatalf("expected case-insensitive converted predecessor refusal, got: %v", err)
		}
	})

	t.Run("refuses absent predecessor with nonzero or negative count", func(t *testing.T) {
		oldSt, curSt := openPair(t)
		for _, badCount := range []int64{1, -1} {
			_, _, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
				"conversations": 0,
				"reach":         badCount,
			})
			if err == nil || !strings.Contains(err.Error(), "inconsistent count") {
				t.Fatalf("expected inconsistent count refusal for count=%d, got: %v", badCount, err)
			}
		}
	})

	t.Run("still refuses runtime value drift on catalog tables", func(t *testing.T) {
		oldSt, curSt := openPair(t)
		if err := oldSt.AddConversationTurn("operator", "before"); err != nil {
			t.Fatal(err)
		}
		if err := curSt.AddConversationTurn("operator", "mutated"); err != nil {
			t.Fatal(err)
		}
		_, _, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
			"conversations": 1,
			"reach":         0,
		})
		if err == nil || !strings.Contains(err.Error(), "recorded runtime values changed in conversations") {
			t.Fatalf("expected runtime value drift refusal on conversations, got: %v", err)
		}
	})
}

func TestVerifySnapshotRuntimeTablesRefusesUnknownAbsentZeroCountName(t *testing.T) {
	dir := t.TempDir()
	oldSt, err := store.NewForTest(filepath.Join(dir, "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { oldSt.Close() })
	curSt, err := store.NewForTest(filepath.Join(dir, "cur.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { curSt.Close() })

	// Positive neighbor: authoritative historical predecessor absent with count 0 is skipped.
	checked, skipped, err := verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
		"conversations": 0,
		"reach":         0,
	})
	if err != nil {
		t.Fatalf("positive neighbor (known absent zero-count predecessor) failed: %v", err)
	}
	if checked != 1 || !reflect.DeepEqual(skipped, []string{"reach"}) {
		t.Fatalf("positive neighbor got checked=%d skipped=%v, want 1 [reach]", checked, skipped)
	}

	// Refusal control: unknown non-catalog name absent with count 0 MUST be refused.
	_, _, err = verifySnapshotRuntimeTables(oldSt.DB(), curSt.DB(), map[string]int64{
		"conversations": 0,
		"reach":         0,
		"mystery_table": 0,
	})
	if err == nil || !strings.Contains(err.Error(), "unknown non-catalog") {
		t.Fatalf("expected unknown non-catalog refusal for mystery_table, got: %v", err)
	}
}
