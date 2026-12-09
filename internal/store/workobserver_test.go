package store

import (
	"context"
	"testing"
)

// The observer hears every boundary after the write and outside the
// lock, with the actor, the project and the delivery's classes — and
// nothing for a refused write.
func TestWorkObserverHearsBoundariesOutsideTheLock(t *testing.T) {
	s := testStore(t)
	var got []WorkEvent
	s.SetWorkObserver(func(ev WorkEvent) {
		// A store call from inside the observer proves it runs outside
		// the write lock (it would deadlock under it).
		if _, err := s.ActiveWorkSession(); err != nil {
			t.Errorf("observer could not read the store: %v", err)
		}
		got = append(got, ev)
	})
	if err := s.StartWorkSession(t.Context(), "ws_main", "write the report"); err != nil {
		t.Fatal(err)
	}
	queueChild(t, s, "ws_child", "DONE")
	if err := s.StartWorkSession(t.Context(), "ws_child", subagentDescriptionPrefix+"gather the numbers"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeliverWorkSession(t.Context(), "ws_child", "served: the numbers", EvidenceWorkerReportOnly, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeInDelivery(context.Background(), "ws_child", 42, "taken in"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeliverWorkSession(t.Context(), "ws_main", "partial: most of it", EvidenceCompletedLocally, ""); err != nil {
		t.Fatal(err)
	}
	// A replay is refused and tells the observer nothing.
	if err := s.DeliverWorkSession(t.Context(), "ws_main", "served: again", EvidenceCompletedLocally, ""); err == nil {
		t.Fatal("a second delivery over a real result must be refused")
	}
	// Harvesting a session that does not exist changes nothing and says nothing.
	if _, err := s.TakeInDelivery(context.Background(), "ws_absent", 1, "taken in"); err != nil {
		t.Fatal(err)
	}
	want := []WorkEvent{
		{Kind: WorkStarted, ID: "ws_main", Actor: "main"},
		{Kind: WorkStarted, ID: "ws_child", Actor: "subagent"},
		{Kind: WorkDelivered, ID: "ws_child", Actor: "subagent", Outcome: "served", Evidence: EvidenceWorkerReportOnly},
		{Kind: WorkHarvested, ID: "ws_child", Actor: "subagent"},
		{Kind: WorkDelivered, ID: "ws_main", Actor: "main", Outcome: "partial", Evidence: EvidenceCompletedLocally},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if outcomeClass("FAILED: interrupted by a runtime restart before delivery") != "failed" || outcomeClass("unserved: x") != "unserved" || outcomeClass("nothing") != "" {
		t.Fatal("outcome classes")
	}
	s.SetWorkObserver(nil)
	if err := s.StartWorkSession(t.Context(), "ws_quiet", "quiet"); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatal("a cleared observer hears nothing")
	}
}

// A database error while reading a session's event fields must surface as an
// error rather than reading as "no such session" ("", false) and emitting a
// misclassified WorkEvent.
func TestWorkObserverDatabaseErrorSurfacesAsAnError(t *testing.T) {
	s := testStore(t)
	var got []WorkEvent
	s.SetWorkObserver(func(ev WorkEvent) {
		got = append(got, ev)
	})

	queueChild(t, s, "ws_child", "DONE")
	if err := s.StartWorkSession(t.Context(), "ws_child", subagentDescriptionPrefix+"gather the numbers"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeliverWorkSession(t.Context(), "ws_child", "served: the numbers", EvidenceWorkerReportOnly, ""); err != nil {
		t.Fatal(err)
	}
	got = nil

	// True absence ("no such session") still returns nil and says nothing.
	if ids, err := s.TakeInDelivery(context.Background(), "ws_absent", 1, "taken in"); err != nil || len(ids) != 0 || len(got) != 0 {
		t.Fatalf("absent session: ids=%v err=%v events=%+v", ids, err, got)
	}

	// Break work_queue so workRow's query fails with a real SQLite error after
	// TakeInDelivery's UPDATE on work_sessions has matched ws_child.
	if _, err := s.DB().Exec(`DROP TABLE work_queue`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeInDelivery(context.Background(), "ws_child", 42, "taken in"); err == nil {
		t.Errorf("TakeInDelivery succeeded despite workRow database error; emitted events=%+v", got)
	}
	if len(got) != 0 {
		t.Errorf("observer received %+v after workRow database error, want none", got)
	}
	var harvested any
	if err := s.DB().QueryRow(`SELECT harvested_ms FROM work_sessions WHERE id = 'ws_child'`).Scan(&harvested); err != nil {
		t.Fatal(err)
	}
	if harvested != nil {
		t.Errorf("harvested_ms committed as %v despite workRow database error, want nil", harvested)
	}
}

// A failed tx.Commit in DeliverWorkSession rolls back the delivery and must
// neither call the read-view invalidator (SetInteractionObserver) nor emit a
// WorkDelivered event.
func TestDeliverWorkSessionFailedCommitDoesNotInvalidateReadView(t *testing.T) {
	s := testStore(t)
	if err := s.StartWorkSession(t.Context(), "ws_commit_fail", "deliver commit fault"); err != nil {
		t.Fatal(err)
	}
	var workEvents []WorkEvent
	s.SetWorkObserver(func(ev WorkEvent) {
		workEvents = append(workEvents, ev)
	})
	invalidations := 0
	s.SetInteractionObserver(func() {
		invalidations++
	})

	for _, stmt := range []string{
		`CREATE TABLE _test_commit_parent(id INTEGER PRIMARY KEY)`,
		`CREATE TABLE _test_commit_child(pid INTEGER REFERENCES _test_commit_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TRIGGER _test_fail_deliver_commit AFTER UPDATE ON work_sessions BEGIN INSERT INTO _test_commit_child(pid) VALUES (999); END`,
	} {
		if _, err := s.DB().Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.DeliverWorkSession(t.Context(), "ws_commit_fail", "served: done", EvidenceCompletedLocally, ""); err == nil {
		t.Fatal("DeliverWorkSession succeeded despite deferred FK violation at Commit")
	}
	if invalidations != 0 {
		t.Errorf("failed delivery Commit called read-view invalidator %d time(s), want 0", invalidations)
	}
	if len(workEvents) != 0 {
		t.Errorf("failed delivery Commit emitted work events %+v, want none", workEvents)
	}
	var status string
	if err := s.DB().QueryRow(`SELECT status FROM work_sessions WHERE id = 'ws_commit_fail'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == "delivered" {
		t.Errorf("work_sessions status committed as %q despite failed Commit", status)
	}
}
