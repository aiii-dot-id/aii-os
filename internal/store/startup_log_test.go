package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func chainedBeliefEvent(prev MirrorHead, id, statement string) (ledger.Event, MirrorHead) {
	raw, _ := json.Marshal(map[string]any{
		"id":         id,
		"statement":  statement,
		"ring":       3,
		"confidence": 0.8,
	})
	evt := ledger.Event{
		Seq:       prev.Seq + 1,
		Prev:      prev.Hash,
		Timestamp: "2026-11-21T00:00:00Z",
		Type:      ledger.EventBeliefUpsert,
		Ring:      3,
		Payload:   raw,
		Content:   crypto.ContentHash(raw),
		Sig:       "sig",
	}
	return evt, MirrorHead{Seq: evt.Seq, Hash: evt.EntryHash()}
}

func linesForCategory(lines []string, cat string) []string {
	needle := " " + cat + ": "
	var out []string
	for _, line := range lines {
		if strings.Contains(line, needle) {
			out = append(out, line)
		}
	}
	return out
}

func indexForSubstring(lines []string, sub string) int {
	for i, line := range lines {
		if strings.Contains(line, sub) {
			return i
		}
	}
	return -1
}

// H11-sev-ops-08 (D502.5, codex 075002Z, D504.5): OpenForStartup emits exactly
// one store.start line when startup open begins and one store.end line when it
// ends with the verified applied record count and elapsed time, counted
// explicitly by category so store.decision lines cannot mask a missing boundary.
func TestOpenForStartupLogsStartAndEndWithVerifiedCount(t *testing.T) {
	e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "first verified belief")
	e2, h2 := chainedBeliefEvent(h1, "b2", "second verified belief")
	e3, h3 := chainedBeliefEvent(h2, "b3", "third verified belief")
	events := []ledger.Event{e1, e2, e3}

	dbPath := filepath.Join(t.TempDir(), "state.db")
	for _, pass := range []string{"fresh_db", "existing_db"} {
		t.Run(pass, func(t *testing.T) {
			cap := logsink.CaptureForTest(t)
			st, err := OpenForStartup(t.Context(), dbPath, h3, EventSlice(events))
			if err != nil {
				t.Fatalf("OpenForStartup(%s): %v", pass, err)
			}
			captured := append([]string(nil), cap.Lines()...)
			if err := st.Close(); err != nil {
				t.Fatalf("Close(%s): %v", pass, err)
			}

			starts := linesForCategory(captured, "store.start")
			ends := linesForCategory(captured, "store.end")
			if len(starts) != 1 || len(ends) != 1 {
				t.Fatalf("%s: expected 1 store.start and 1 store.end line, got start=%d end=%d; captured (%d total lines):\n%s",
					pass, len(starts), len(ends), len(captured), strings.Join(captured, "\n"))
			}
			if idxStart, idxEnd := indexForSubstring(captured, " store.start: "), indexForSubstring(captured, " store.end: "); idxStart >= idxEnd {
				t.Fatalf("%s: store.start (line %d) did not precede store.end (line %d):\n%s", pass, idxStart, idxEnd, strings.Join(captured, "\n"))
			}
			if want := fmt.Sprintf("(head seq %d)", h3.Seq); !strings.Contains(starts[0], want) {
				t.Fatalf("%s: store.start line missing %q: %s", pass, want, starts[0])
			}
			if want := fmt.Sprintf("store open complete: %d record(s) applied in ", h3.Seq); !strings.Contains(ends[0], want) {
				t.Fatalf("%s: store.end line missing %q: %s", pass, want, ends[0])
			}
		})
	}
}

// H11-sev-ops-08 (D502.5, codex 075002Z): mid-replay marker control proving the
// capture observes lines emitted strictly inside OpenForStartup's replay stream,
// and after the fix brackets the marker strictly between store.start and store.end.
func TestOpenForStartupMidReplayMarkerObservedByCapture(t *testing.T) {
	e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "first")
	e2, h2 := chainedBeliefEvent(h1, "b2", "second")
	events := []ledger.Event{e1, e2}

	cap := logsink.CaptureForTest(t)
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st, err := OpenForStartup(t.Context(), dbPath, h2, func(yield func(*ledger.Event) error) error {
		if err := yield(&events[0]); err != nil {
			return err
		}
		logsink.Info("store.decision", "ops08-mid-replay-marker")
		return yield(&events[1])
	})
	if err != nil {
		t.Fatalf("OpenForStartup: %v", err)
	}
	captured := append([]string(nil), cap.Lines()...)
	_ = st.Close()

	idxMarker := indexForSubstring(captured, "ops08-mid-replay-marker")
	if idxMarker < 0 {
		t.Fatalf("capture failed to observe injected mid-replay marker; captured:\n%s", strings.Join(captured, "\n"))
	}
	starts := linesForCategory(captured, "store.start")
	ends := linesForCategory(captured, "store.end")
	if len(starts) != 1 || len(ends) != 1 {
		t.Fatalf("marker observed at line %d, but startup boundaries missing (store.start=%d, store.end=%d); captured:\n%s",
			idxMarker, len(starts), len(ends), strings.Join(captured, "\n"))
	}
	idxStart := indexForSubstring(captured, " store.start: ")
	idxEnd := indexForSubstring(captured, " store.end: ")
	if !(idxStart < idxMarker && idxMarker < idxEnd) {
		t.Fatalf("expected store.start (%d) < marker (%d) < store.end (%d); captured:\n%s",
			idxStart, idxMarker, idxEnd, strings.Join(captured, "\n"))
	}
}

// H11-sev-ops-08 (codex 075002Z, D504.5): failure paths pair every emitted
// store.start with store.end, count only materialized records as "processed",
// and never emit "applied", "complete", or "without committing".
func TestOpenForStartupFailureLogsProcessedCountAndHonestOutcome(t *testing.T) {
	t.Run("replay_refusal_counts_only_materialized_records", func(t *testing.T) {
		e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "first materialized")
		e2, h2 := chainedBeliefEvent(h1, "b2", "second materialized")
		raw3 := []byte(`{"id":"future"}`)
		e3 := ledger.Event{
			Seq:       3,
			Prev:      h2.Hash,
			Timestamp: "2026-11-21T00:00:00Z",
			Type:      ledger.EventType("a.kind.of.the.future"),
			Ring:      3,
			Payload:   raw3,
			Content:   crypto.ContentHash(raw3),
			Sig:       "sig",
		}
		h3 := MirrorHead{Seq: e3.Seq, Hash: e3.EntryHash()}

		cap := logsink.CaptureForTest(t)
		dbPath := filepath.Join(t.TempDir(), "state.db")
		st, err := OpenForStartup(t.Context(), dbPath, h3, EventSlice([]ledger.Event{e1, e2, e3}))
		if st != nil {
			_ = st.Close()
		}
		var refused *ReplayRefusedError
		if !errors.As(err, &refused) || refused.Seq != 3 {
			t.Fatalf("expected ReplayRefusedError at seq 3, got st=%v err=%v", st, err)
		}

		captured := cap.Lines()
		starts := linesForCategory(captured, "store.start")
		ends := linesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("expected 1 store.start and 1 store.end, got start=%d end=%d:\n%s",
				len(starts), len(ends), strings.Join(captured, "\n"))
		}
		if !strings.Contains(ends[0], "store open failed (2 record(s) processed in ") {
			t.Fatalf("unexpected replay-refusal store.end line: %s", ends[0])
		}
		for _, forbidden := range []string{"applied", "complete", "without committing"} {
			if strings.Contains(strings.ToLower(ends[0]), forbidden) {
				t.Fatalf("failure store.end must not contain %q: %s", forbidden, ends[0])
			}
		}
	})

	t.Run("early_open_error_pairs_start_and_end", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blocker, []byte("file"), 0600); err != nil {
			t.Fatal(err)
		}
		cap := logsink.CaptureForTest(t)
		st, err := OpenForStartup(t.Context(), filepath.Join(blocker, "state.db"), MirrorHead{Seq: 5, Hash: "h"}, EventSlice(nil))
		if st != nil {
			_ = st.Close()
		}
		if err == nil {
			t.Fatal("expected early MkdirAll error when parent path is a regular file")
		}
		captured := cap.Lines()
		starts := linesForCategory(captured, "store.start")
		ends := linesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("expected paired 1 store.start and 1 store.end on early open error, got start=%d end=%d:\n%s",
				len(starts), len(ends), strings.Join(captured, "\n"))
		}
		if !strings.Contains(ends[0], "store open failed (0 record(s) processed in ") {
			t.Fatalf("unexpected early-error store.end line: %s", ends[0])
		}
		for _, forbidden := range []string{"applied", "complete", "without committing"} {
			if strings.Contains(strings.ToLower(ends[0]), forbidden) {
				t.Fatalf("early-error store.end must not contain %q: %s", forbidden, ends[0])
			}
		}
	})

	t.Run("committed_readback_failure_reports_committed_not_rolled_back", func(t *testing.T) {
		e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "committed one")
		e2, h2 := chainedBeliefEvent(h1, "b2", "committed two")
		path := filepath.Join(t.TempDir(), "state.db")
		seed, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seed.db.Exec("ALTER TABLE outbox ADD COLUMN empty_old_field TEXT"); err != nil {
			t.Fatal(err)
		}
		baseDriver := seed.db.Driver()
		_ = seed.Close()

		d := &schemaCleanupDriver{
			Driver:    baseDriver,
			fault:     errors.New("injected cleanup failure"),
			reopenErr: errors.New("injected fresh readback failure"),
		}
		driverName := "ops08-committed-readback-fail-" + rand.Text()
		sql.Register(driverName, d)
		d.armed.Store(true)

		cap := logsink.CaptureForTest(t)
		opened, err := openSchemaWithOpener(t.Context(), path, &h2, EventSlice([]ledger.Event{e1, e2}), nil, true, func(p string) (*sql.DB, error) {
			db, err := sql.Open(driverName, sqliteDSN(p))
			if err != nil {
				return nil, err
			}
			db.SetMaxOpenConns(1)
			return db, nil
		})
		if opened != nil {
			_ = opened.Close()
		}
		var outcome *SchemaFailure
		if opened != nil || !errors.Is(err, d.reopenErr) || !errors.As(err, &outcome) || outcome.Outcome != SchemaCommitted {
			t.Fatalf("expected SchemaCommitted readback failure, got opened=%v err=%v", opened, err)
		}

		captured := cap.Lines()
		starts := linesForCategory(captured, "store.start")
		ends := linesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("expected 1 store.start and 1 store.end, got start=%d end=%d:\n%s",
				len(starts), len(ends), strings.Join(captured, "\n"))
		}
		if !strings.Contains(ends[0], "store open failed (schema committed; readback verification failed; 2 record(s) processed in ") {
			t.Fatalf("unexpected committed-readback-failure store.end line: %s", ends[0])
		}
		for _, forbidden := range []string{"applied", "complete", "without committing", "rolled back"} {
			if strings.Contains(strings.ToLower(ends[0]), forbidden) {
				t.Fatalf("committed-readback-failure store.end must not contain %q: %s", forbidden, ends[0])
			}
		}
	})

	t.Run("committed_readback_recovery_succeeds_and_reports_applied", func(t *testing.T) {
		e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "recovered one")
		e2, h2 := chainedBeliefEvent(h1, "b2", "recovered two")
		path := filepath.Join(t.TempDir(), "state.db")
		seed, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := seed.db.Exec("ALTER TABLE outbox ADD COLUMN empty_old_field TEXT"); err != nil {
			t.Fatal(err)
		}
		baseDriver := seed.db.Driver()
		_ = seed.Close()

		d := &schemaCleanupDriver{
			Driver: baseDriver,
			fault:  errors.New("injected cleanup failure"),
		}
		driverName := "ops08-committed-readback-ok-" + rand.Text()
		sql.Register(driverName, d)
		d.armed.Store(true)

		cap := logsink.CaptureForTest(t)
		opened, err := openSchemaWithOpener(t.Context(), path, &h2, EventSlice([]ledger.Event{e1, e2}), nil, true, func(p string) (*sql.DB, error) {
			db, err := sql.Open(driverName, sqliteDSN(p))
			if err != nil {
				return nil, err
			}
			db.SetMaxOpenConns(1)
			return db, nil
		})
		if err != nil {
			t.Fatalf("expected verified committed recovery to succeed, got %v", err)
		}
		captured := append([]string(nil), cap.Lines()...)
		_ = opened.Close()

		starts := linesForCategory(captured, "store.start")
		ends := linesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("expected 1 store.start and 1 store.end alongside store.decision, got start=%d end=%d:\n%s",
				len(starts), len(ends), strings.Join(captured, "\n"))
		}
		if !strings.Contains(ends[0], "store open complete: 2 record(s) applied in ") {
			t.Fatalf("unexpected verified-recovery store.end line: %s", ends[0])
		}
	})

	for _, mode := range []string{"before", "after"} {
		t.Run("commit_unknown_"+mode+"_reports_unknown_without_commit_claim", func(t *testing.T) {
			e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "unknown one")
			e2, h2 := chainedBeliefEvent(h1, "b2", "unknown two")
			path := filepath.Join(t.TempDir(), "state.db")
			seed, err := New(path)
			if err != nil {
				t.Fatal(err)
			}
			baseDriver := seed.db.Driver()
			_ = seed.Close()

			d := &schemaCleanupDriver{
				Driver:      baseDriver,
				fault:       errors.New("injected commit failure"),
				commitFault: mode,
			}
			driverName := "ops08-commit-unknown-" + mode + "-" + rand.Text()
			sql.Register(driverName, d)

			cap := logsink.CaptureForTest(t)
			opened, err := openSchemaWithOpener(t.Context(), path, &h2, EventSlice([]ledger.Event{e1, e2}), nil, true, func(p string) (*sql.DB, error) {
				db, err := sql.Open(driverName, sqliteDSN(p))
				if err != nil {
					return nil, err
				}
				db.SetMaxOpenConns(1)
				return db, nil
			})
			if opened != nil {
				_ = opened.Close()
			}
			var outcome *SchemaFailure
			if opened != nil || !errors.As(err, &outcome) || outcome.Outcome != SchemaUnknown {
				t.Fatalf("expected SchemaUnknown commit failure (%s), got opened=%v err=%v", mode, opened, err)
			}

			captured := cap.Lines()
			starts := linesForCategory(captured, "store.start")
			ends := linesForCategory(captured, "store.end")
			if len(starts) != 1 || len(ends) != 1 {
				t.Fatalf("expected 1 store.start and 1 store.end, got start=%d end=%d:\n%s",
					len(starts), len(ends), strings.Join(captured, "\n"))
			}
			if !strings.Contains(ends[0], "store open failed (commit outcome unknown; 2 record(s) processed in ") {
				t.Fatalf("unexpected commit-unknown (%s) store.end line: %s", mode, ends[0])
			}
			for _, forbidden := range []string{"applied", "complete", "without committing", "rolled back"} {
				if strings.Contains(strings.ToLower(ends[0]), forbidden) {
					t.Fatalf("commit-unknown (%s) store.end must not contain %q: %s", mode, forbidden, ends[0])
				}
			}
		})
	}

	t.Run("event_source_panic_preserves_panic_and_never_logs_complete", func(t *testing.T) {
		e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "before panic")
		_, h2 := chainedBeliefEvent(h1, "b2", "after panic")
		sentinel := errors.New("ops08-sentinel-source-panic")

		cap := logsink.CaptureForTest(t)
		dbPath := filepath.Join(t.TempDir(), "state.db")
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_, _ = OpenForStartup(t.Context(), dbPath, h2, func(yield func(*ledger.Event) error) error {
				if err := yield(&e1); err != nil {
					return err
				}
				panic(sentinel)
			})
		}()
		if recovered != sentinel {
			t.Fatalf("expected sentinel panic to propagate, got %v", recovered)
		}

		captured := cap.Lines()
		starts := linesForCategory(captured, "store.start")
		ends := linesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("expected 1 store.start and 1 store.end on source panic, got start=%d end=%d:\n%s",
				len(starts), len(ends), strings.Join(captured, "\n"))
		}
		if !strings.Contains(ends[0], "store open failed (1 record(s) processed in ") {
			t.Fatalf("unexpected source-panic store.end line: %s", ends[0])
		}
		for _, forbidden := range []string{"applied", "complete", "without committing", "rolled back"} {
			if strings.Contains(strings.ToLower(ends[0]), forbidden) {
				t.Fatalf("source-panic store.end must not contain %q: %s", forbidden, ends[0])
			}
		}
	})

	t.Run("opener_panic_preserves_panic_and_never_logs_complete", func(t *testing.T) {
		e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "opener panic")
		sentinel := errors.New("ops08-sentinel-opener-panic")

		cap := logsink.CaptureForTest(t)
		dbPath := filepath.Join(t.TempDir(), "state.db")
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_, _ = openSchemaWithOpener(t.Context(), dbPath, &h1, EventSlice([]ledger.Event{e1}), nil, true, func(string) (*sql.DB, error) {
				panic(sentinel)
			})
		}()
		if recovered != sentinel {
			t.Fatalf("expected sentinel panic to propagate, got %v", recovered)
		}

		captured := cap.Lines()
		starts := linesForCategory(captured, "store.start")
		ends := linesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("expected 1 store.start and 1 store.end on opener panic, got start=%d end=%d:\n%s",
				len(starts), len(ends), strings.Join(captured, "\n"))
		}
		if !strings.Contains(ends[0], "store open failed (0 record(s) processed in ") {
			t.Fatalf("unexpected opener-panic store.end line: %s", ends[0])
		}
		for _, forbidden := range []string{"applied", "complete", "without committing", "rolled back"} {
			if strings.Contains(strings.ToLower(ends[0]), forbidden) {
				t.Fatalf("opener-panic store.end must not contain %q: %s", forbidden, ends[0])
			}
		}
	})
}

// H11-sev-ops-08: non-startup New and OpenAndReplay paths do not emit the
// startup open/replay boundary lines.
func TestNonStartupStoreOpenDoesNotEmitStartupBoundaryLines(t *testing.T) {
	e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "non-startup")

	cap := logsink.CaptureForTest(t)
	s1, err := New(filepath.Join(t.TempDir(), "plain.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_ = s1.Close()

	s2, err := OpenAndReplay(t.Context(), filepath.Join(t.TempDir(), "replay.db"), h1, EventSlice([]ledger.Event{e1}))
	if err != nil {
		t.Fatalf("OpenAndReplay: %v", err)
	}
	_ = s2.Close()

	captured := cap.Lines()
	starts := linesForCategory(captured, "store.start")
	ends := linesForCategory(captured, "store.end")
	if len(starts) != 0 || len(ends) != 0 {
		t.Fatalf("non-startup store open emitted startup boundary lines (start=%d end=%d):\n%s",
			len(starts), len(ends), strings.Join(captured, "\n"))
	}
}
