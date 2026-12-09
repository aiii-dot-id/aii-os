package identity

import (
	"context"
	"maps"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestAnIntentionKeepsItsDeclaredMeaningAcrossAdmissionAndReplay(t *testing.T) {
	e, live, lg, key := citingEngine(t)
	lg.SetModelID("fixture-model")
	ctx := context.Background()
	input := map[string]any{"variant": "intention.create", "id": "int_contract", "statement": "a fixture intention", "why": "a fixture reason"}
	before := lg.LastSeq()
	if _, err := e.ExecuteAction(ctx, "verb", "commit", maps.Clone(input)); err != nil {
		t.Fatal(err)
	}
	ev := lastOfType(t, lg, ledger.EventIntentionCreate)
	if ev.Seq != before+1 || ev.Ring != 3 {
		t.Fatalf("event seq=%d ring=%d, want %d and 3", ev.Seq, ev.Ring, before+1)
	}
	var payload map[string]any
	mustUnmarshal(t, ev.Payload, &payload)
	for _, field := range []string{"id", "statement", "why"} {
		if payload[field] != input[field] {
			t.Errorf("signed %s=%v, want %v", field, payload[field], input[field])
		}
	}
	if payload["model_id"] != "fixture-model" {
		t.Errorf("signed model_id=%v", payload["model_id"])
	}
	check := func(t *testing.T, s *store.Store) {
		t.Helper()
		var count int
		if err := s.QueryRowForTest("SELECT count(*) FROM intentions").Scan(&count); err != nil || count != 1 {
			t.Fatalf("projection has %d intentions, want one: %v", count, err)
		}
		var id, statement, why, state string
		var created, updated uint64
		err := s.QueryRowForTest("SELECT id, statement, why, state, created_seq, updated_seq FROM intentions").Scan(&id, &statement, &why, &state, &created, &updated)
		if err != nil || id != input["id"] || statement != input["statement"] || why != input["why"] || state != "active" || created != ev.Seq || updated != created {
			t.Fatalf("projection id=%q statement=%q why=%q state=%q created=%d updated=%d err=%v", id, statement, why, state, created, updated, err)
		}
	}
	check(t, live)
	for _, c := range []struct {
		name, field string
		value       any
	}{
		{"undeclared", "mood", "quiet"}, {"missing statement", "statement", nil}, {"wrong statement type", "statement", 23}, {"wrong reason type", "why", 23},
	} {
		t.Run(c.name, func(t *testing.T) {
			args := maps.Clone(input)
			args["id"] = "int_refused"
			if c.value == nil {
				delete(args, c.field)
			} else {
				args[c.field] = c.value
			}
			if _, err := e.ExecuteAction(ctx, "verb", "commit", args); err == nil {
				t.Errorf("accepted %s", c.name)
			}
			if got := lg.LastSeq(); got != ev.Seq {
				t.Errorf("rejection changed the ledger to seq %d", got)
			}
			check(t, live)
		})
	}
	if _, err := ledger.VerifyChain(lg.Path(), key.PublicKeyBytes(), nil); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := store.NewForTest(filepath.Join(t.TempDir(), "rebuilt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer rebuilt.Close()
	if err := rebuilt.ReplayFromFile(lg.Path()); err != nil {
		t.Fatal(err)
	}
	check(t, rebuilt)
}
