//go:build acceptance

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestFreshSlotsCannotShareAnOutsideDatabase(t *testing.T) {
	shared := filepath.Join(t.TempDir(), "prior-attempt.db")
	if err := os.WriteFile(shared, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, viaLink := range []bool{false, true} {
		s := newSlot(t, func(_, identity map[string]any) {
			if viaLink {
				identity["db_path"] = "outside-link.db"
			} else {
				identity["db_path"] = shared
			}
		})
		if viaLink {
			if err := os.Symlink(shared, filepath.Join(s.env["AII_ROOT"], s.env["AII_SLOT"], "outside-link.db")); err != nil {
				t.Fatal(err)
			}
		}
		refusedFor(t, s.env, testLiveIdentities, needAttemptDB)
		if len(s.id.said()) != 0 {
			t.Fatal("submitted before checking the attempt database")
		}
	}
}

func TestAttemptReadsTheRestoredSlot(t *testing.T) {
	first := newSlot(t, nil)
	next := newSlot(t, nil)
	var messages bytes.Buffer
	d := first.driver(t, 2*time.Second, &messages)
	fresh, err := resolveTarget(next.env.get, testLiveIdentities)
	if err != nil {
		t.Fatal(err)
	}
	d.target = fresh
	next.id.work = func(_ int) {
		if err := next.st.InsertTurnMetric(store.TurnMetric{TsMs: time.Now().UnixMilli(), Source: "operator", Calls: 17}); err != nil {
			t.Error(err)
		}
	}
	got, err := d.attempt(context.Background(), acceptance.Case{VariantID: "example", Input: "Record this fixture marker."})
	if err != nil {
		t.Fatal(err)
	}
	turns := got.Usage["turn_metrics"]
	if len(turns) != 1 || turns[0]["calls"] != int64(17) {
		t.Fatalf("restored slot's marker missing: %v", turns)
	}
}

type progressWriter func()

func (write progressWriter) Write(p []byte) (int, error) {
	write()
	return len(p), nil
}

func TestDriveStopsBeforeSecondChatWhenConfiguredDatabaseLinkChanges(t *testing.T) {
	s := newSlot(t, func(_, identity map[string]any) {
		identity["db_path"] = "current.db"
	})
	link := filepath.Join(s.dir, "current.db")
	if err := os.Symlink(filepath.Join("data", "aii.db"), link); err != nil {
		t.Fatal(err)
	}
	newDB := filepath.Join(s.dir, "after-restore.db")
	restored, err := store.NewForTest(newDB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { restored.Close() })
	s.id.work = func(turn int) {
		db, calls := s.st, 17
		if turn == 2 {
			db, calls = restored, 91
		}
		if err := db.InsertTurnMetric(store.TurnMetric{TsMs: time.Now().UnixMilli(), Source: "operator", Calls: calls}); err != nil {
			t.Error(err)
		}
	}
	var log bytes.Buffer
	d := s.driver(t, 2*time.Second, &log)
	d.log = progressWriter(sync.OnceFunc(func() {
		if err := os.Symlink(newDB, link+".next"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(link+".next", link); err != nil {
			t.Fatal(err)
		}
	}))
	out, err := os.CreateTemp(t.TempDir(), "observations")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cases := []acceptance.Case{{VariantID: "first", Input: "First fixture marker."}, {VariantID: "second", Input: "Second fixture marker."}}
	err = d.drive(context.Background(), cases, out)
	var refused *refusal
	if !errors.As(err, &refused) || refused.requirement != needAttemptDB {
		t.Fatalf("expected a database-change refusal before the second chat, got %v; submitted %v", err, s.id.said())
	}
	if heard := s.id.said(); len(heard) != 1 || heard[0] != cases[0].Input {
		t.Fatalf("unexpected requests: %v", heard)
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	records := json.NewDecoder(out)
	var observed acceptance.Observation
	if err := records.Decode(&observed); err != nil || observed.VariantID != cases[0].VariantID {
		t.Fatalf("first observation missing or misassigned: %v, %v", observed, err)
	}
	turns := observed.Usage["turn_metrics"]
	if len(turns) != 1 || turns[0]["calls"] != float64(17) {
		t.Fatalf("first observation lost its own database marker: %v", turns)
	}
	if err := records.Decode(&observed); err != io.EOF {
		t.Fatalf("unexpected additional evidence or read error: %v", err)
	}
}
