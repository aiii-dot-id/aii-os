package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func composeRing4Text(t *testing.T, st *store.Store) string {
	t.Helper()
	rm := ring.NewManager()
	c := prompt.New(rm, 64000)
	c.SetIdentitySource(st)
	p, err := c.Compose("", 0)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	return p.Text
}

func TestIntentionPausedWireEncodingRing4AndBothCallers(t *testing.T) {
	b := newCognitionBench(t)
	engine := identity.NewEngine(b.st, b.door, ring.NewManager(), nil, identity.Ports{})
	commit := func(args map[string]any) {
		t.Helper()
		if _, err := engine.ExecuteAction(context.Background(), "verb", "commit", args); err != nil {
			t.Fatalf("commit %v: %v", args, err)
		}
	}

	commit(map[string]any{
		"variant":   "intention.create",
		"id":        "int_active",
		"statement": "Keep the gate green",
	})
	commit(map[string]any{
		"variant":   "intention.create",
		"id":        "int_paused",
		"statement": "Code Quality",
	})
	commit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_paused",
		"state":   "paused",
	})

	events, err := ledger.ReadAll(b.ledgerP)
	if err != nil {
		t.Fatal(err)
	}
	sawPausedEvent := false
	for _, ev := range events {
		if ev.Type != ledger.EventIntentionStateChange {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload["state"] == "paused" {
			t.Fatalf("ledger wrote raw state \"paused\": %s", string(ev.Payload))
		}
		if payload["id"] == "int_paused" && payload["state"] == "active" && payload["paused"] == true {
			sawPausedEvent = true
		}
	}
	if !sawPausedEvent {
		t.Fatalf("signed ledger did not carry state:\"active\" with paused:true for int_paused")
	}

	active, err := b.st.ActivePriorities()
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0] != "Keep the gate green" {
		t.Fatalf("ActivePriorities = %v, want [Keep the gate green]", active)
	}
	stale, err := b.st.StaleActiveIntentions(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stale {
		if s.ID == "int_paused" {
			t.Fatalf("paused intention int_paused appeared in StaleActiveIntentions: %+v", stale)
		}
	}

	conv := composeRing4Text(t, b.st)
	fac := (appRingSource{rm: ring.NewManager(), priorities: b.st}).Ring4()
	for name, text := range map[string]string{"conversational": conv, "facility": fac} {
		if !strings.Contains(text, "Active priorities:\n- Keep the gate green") {
			t.Errorf("%s Ring 4 missing active priority: %q", name, text)
		}
		if strings.Contains(text, "- Code Quality") {
			t.Errorf("%s Ring 4 still renders paused intention under Active priorities: %q", name, text)
		}
		if !strings.Contains(text, "Paused by you: Code Quality") {
			t.Errorf("%s Ring 4 missing Paused by you line: %q", name, text)
		}
	}

	commit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_active",
		"state":   "paused",
	})
	convOnlyPaused := composeRing4Text(t, b.st)
	facOnlyPaused := (appRingSource{rm: ring.NewManager(), priorities: b.st}).Ring4()
	for name, text := range map[string]string{"conversational_paused_only": convOnlyPaused, "facility_paused_only": facOnlyPaused} {
		if strings.Contains(text, "Active priorities:") {
			t.Errorf("%s Ring 4 rendered Active priorities with zero active intentions: %q", name, text)
		}
		if !strings.Contains(text, "Paused by you:") || !strings.Contains(text, "Keep the gate green") || !strings.Contains(text, "Code Quality") {
			t.Errorf("%s Ring 4 did not list both paused intentions: %q", name, text)
		}
	}

	commit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_active",
		"state":   "active",
	})
	activeAfterResume, err := b.st.ActivePriorities()
	if err != nil {
		t.Fatal(err)
	}
	if len(activeAfterResume) != 1 || activeAfterResume[0] != "Keep the gate green" {
		t.Fatalf("ActivePriorities after resume = %v, want [Keep the gate green]", activeAfterResume)
	}

	cited, err := b.st.NewerFactCited("", "int_paused", "int_paused is paused for now", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("NewerFactCited: %v", err)
	}
	if !cited {
		t.Errorf("NewerFactCited did not match citing paused state on int_paused")
	}

	events, err = ledger.ReadAll(b.ledgerP)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := store.NewForTest(filepath.Join(t.TempDir(), "replayed.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fresh.Close() })
	if err := fresh.ReplayAll(store.EventSlice(events)); err != nil {
		t.Fatalf("replay: %v", err)
	}
	ints, err := fresh.ListIntentions()
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, it := range ints {
		states[it.ID] = it.State
	}
	if states["int_active"] != "active" || states["int_paused"] != "paused" {
		t.Fatalf("replayed intention states = %v, want int_active=active int_paused=paused", states)
	}
}

func TestIntentionPauseLifecycleRefusalsAndVerdictCounts(t *testing.T) {
	b := newCognitionBench(t)
	engine := identity.NewEngine(b.st, b.door, ring.NewManager(), nil, identity.Ports{})
	execCommit := func(args map[string]any) error {
		_, err := engine.ExecuteAction(context.Background(), "verb", "commit", args)
		return err
	}

	for _, id := range []string{"int_done", "int_drop", "int_p1", "int_p2"} {
		if err := execCommit(map[string]any{
			"variant":   "intention.create",
			"id":        id,
			"statement": "goal " + id,
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	beforeEvents, err := ledger.ReadAll(b.ledgerP)
	if err != nil {
		t.Fatal(err)
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_p1",
		"state":   "paused",
		"outcome": "served: premature verdict",
	}); err == nil {
		t.Fatal("pausing with a verdict-shaped outcome succeeded; want refusal")
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_p1",
		"state":   "active",
		"outcome": "partial: premature verdict",
	}); err == nil {
		t.Fatal("resuming with a verdict-shaped outcome succeeded; want refusal")
	}
	afterRefused, err := ledger.ReadAll(b.ledgerP)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterRefused) != len(beforeEvents) {
		t.Fatalf("refused non-terminal outcomes appended %d event(s) to ledger", len(afterRefused)-len(beforeEvents))
	}
	if s, p, u, err := b.st.VerdictCounts(); err != nil || s != 0 || p != 0 || u != 0 {
		t.Fatalf("VerdictCounts = (%d,%d,%d, err=%v), want (0,0,0)", s, p, u, err)
	}

	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_done",
		"state":   "completed",
		"outcome": "served: finished cleanly",
	}); err != nil {
		t.Fatalf("complete int_done: %v", err)
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_drop",
		"state":   "abandoned",
		"outcome": "unserved: no longer needed",
	}); err != nil {
		t.Fatalf("abandon int_drop: %v", err)
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_done",
		"state":   "paused",
	}); err == nil || !strings.Contains(err.Error(), "completed") {
		t.Fatalf("pausing completed intention: err=%v, want refusal naming \"completed\"", err)
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_drop",
		"state":   "paused",
	}); err == nil || !strings.Contains(err.Error(), "abandoned") {
		t.Fatalf("pausing abandoned intention: err=%v, want refusal naming \"abandoned\"", err)
	}

	for _, id := range []string{"int_p1", "int_p2"} {
		if err := execCommit(map[string]any{
			"variant": "intention.state_change",
			"id":      id,
			"state":   "paused",
		}); err != nil {
			t.Fatalf("pause %s: %v", id, err)
		}
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_p1",
		"state":   "completed",
	}); err == nil {
		t.Fatal("completing paused int_p1 without outcome succeeded; want refusal")
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_p2",
		"state":   "abandoned",
	}); err == nil {
		t.Fatal("abandoning paused int_p2 without outcome succeeded; want refusal")
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_p1",
		"state":   "completed",
		"outcome": "served: completed from paused",
	}); err != nil {
		t.Fatalf("complete paused int_p1: %v", err)
	}
	if err := execCommit(map[string]any{
		"variant": "intention.state_change",
		"id":      "int_p2",
		"state":   "abandoned",
		"outcome": "partial: abandoned from paused",
	}); err != nil {
		t.Fatalf("abandon paused int_p2: %v", err)
	}

	conv := composeRing4Text(t, b.st)
	if strings.Contains(conv, "goal int_p1") || strings.Contains(conv, "goal int_p2") {
		t.Fatalf("closed paused intentions still appeared in Ring 4: %q", conv)
	}
	if s, p, u, err := b.st.VerdictCounts(); err != nil || s != 2 || p != 1 || u != 1 {
		t.Fatalf("VerdictCounts = (%d,%d,%d, err=%v), want (2,1,1)", s, p, u, err)
	}
}

func TestMaterializerRefusesRawPausedStateInLedger(t *testing.T) {
	st, err := store.NewForTest(filepath.Join(t.TempDir(), "mat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	createPayload, _ := json.Marshal(map[string]any{"id": "int_raw", "statement": "test"})
	if err := st.Materialize(&ledger.Event{
		Seq: 1, Timestamp: "2026-01-01T00:00:01Z", Type: ledger.EventIntentionCreate, Ring: 3, Payload: createPayload,
	}); err != nil {
		t.Fatalf("materialize create: %v", err)
	}

	rawPausedPayload, _ := json.Marshal(map[string]any{"id": "int_raw", "state": "paused"})
	if err := st.Materialize(&ledger.Event{
		Seq: 2, Timestamp: "2026-01-01T00:00:02Z", Type: ledger.EventIntentionStateChange, Ring: 3, Payload: rawPausedPayload,
	}); err == nil {
		t.Fatal("materializer accepted raw state \"paused\"; want refusal")
	}

	terminalPausedPayload, _ := json.Marshal(map[string]any{"id": "int_raw", "state": "completed", "outcome": "served: x", "paused": true})
	if err := st.Materialize(&ledger.Event{
		Seq: 3, Timestamp: "2026-01-01T00:00:03Z", Type: ledger.EventIntentionStateChange, Ring: 3, Payload: terminalPausedPayload,
	}); err == nil {
		t.Fatal("materializer accepted state \"completed\" with paused:true; want refusal")
	}
}

type interleavedPauseDoor struct {
	inner     identity.EventWriter
	intercept func(ledger.EventType, map[string]any)
}

func (d *interleavedPauseDoor) Append(eventType ledger.EventType, ringLevel int, payload any, modelID string) (*ledger.Event, error) {
	if d.intercept != nil {
		if m, ok := payload.(map[string]any); ok {
			d.intercept(eventType, m)
		}
	}
	return d.inner.Append(eventType, ringLevel, payload, modelID)
}

func TestIntentionPauseRefusedAtSerializedAdmissionAfterInterveningTerminal(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   string
		outcome string
	}{
		{name: "intervening_completion", state: "completed", outcome: "served: completed before pause"},
		{name: "intervening_abandonment", state: "abandoned", outcome: "unserved: abandoned before pause"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newCognitionBench(t)
			direct := identity.NewEngine(b.st, b.door, ring.NewManager(), nil, identity.Ports{})
			if _, err := direct.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
				"variant":   "intention.create",
				"id":        "int_race",
				"statement": "Race target",
			}); err != nil {
				t.Fatalf("create int_race: %v", err)
			}

			var interleaveErr error
			interleaved := false
			door := &interleavedPauseDoor{
				inner: b.door,
				intercept: func(et ledger.EventType, m map[string]any) {
					if et != ledger.EventIntentionStateChange || m["paused"] != true || interleaved {
						return
					}
					interleaved = true
					_, interleaveErr = direct.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
						"variant": "intention.state_change",
						"id":      "int_race",
						"state":   tc.state,
						"outcome": tc.outcome,
					})
				},
			}
			racer := identity.NewEngine(b.st, door, ring.NewManager(), nil, identity.Ports{})
			_, pauseErr := racer.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
				"variant": "intention.state_change",
				"id":      "int_race",
				"state":   "paused",
			})
			if !interleaved {
				t.Fatal("interleaving hook did not fire before serialized admission")
			}
			if interleaveErr != nil {
				t.Fatalf("intervening %s failed: %v", tc.state, interleaveErr)
			}
			if pauseErr == nil {
				t.Fatalf("late pause after intervening %s was admitted; want refusal at serialized admission", tc.state)
			}
			if !errors.Is(pauseErr, store.ErrRefused) || !strings.Contains(pauseErr.Error(), tc.state) {
				t.Fatalf("pause refusal = %v, want store.ErrRefused naming %q", pauseErr, tc.state)
			}

			ints, err := b.st.ListIntentions()
			if err != nil {
				t.Fatal(err)
			}
			var gotState string
			for _, it := range ints {
				if it.ID == "int_race" {
					gotState = it.State
				}
			}
			if gotState != tc.state {
				t.Fatalf("projected state = %q after refused late pause, want %q", gotState, tc.state)
			}
			events, err := ledger.ReadAll(b.ledgerP)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range events {
				if ev.Type != ledger.EventIntentionStateChange {
					continue
				}
				var p struct {
					ID     string `json:"id"`
					Paused bool   `json:"paused"`
				}
				if json.Unmarshal(ev.Payload, &p) == nil && p.ID == "int_race" && p.Paused {
					t.Fatalf("refused pause appended an event to the ledger: seq=%d payload=%s", ev.Seq, string(ev.Payload))
				}
			}
		})
	}

	t.Run("replay_preserves_earlier_wire_records", func(t *testing.T) {
		st, err := store.NewForTest(filepath.Join(t.TempDir(), "replay_hist.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		createP, _ := json.Marshal(map[string]any{"id": "int_hist", "statement": "Historical intention"})
		doneP, _ := json.Marshal(map[string]any{"id": "int_hist", "state": "completed", "outcome": "served: done"})
		pauseP, _ := json.Marshal(map[string]any{"id": "int_hist", "state": "active", "paused": true})
		events := []ledger.Event{
			{Seq: 1, Timestamp: "2026-01-01T00:00:01Z", Type: ledger.EventIntentionCreate, Ring: 3, Payload: createP},
			{Seq: 2, Timestamp: "2026-01-01T00:00:02Z", Type: ledger.EventIntentionStateChange, Ring: 3, Payload: doneP},
			{Seq: 3, Timestamp: "2026-01-01T00:00:03Z", Type: ledger.EventIntentionStateChange, Ring: 3, Payload: pauseP},
		}
		if err := st.ReplayAll(store.EventSlice(events)); err != nil {
			t.Fatalf("replay of earlier wire records failed: %v", err)
		}
	})
}

func TestRing4SnapshotAcrossConcurrentPauseResumeTransitions(t *testing.T) {
	b := newCognitionBench(t)
	engine := identity.NewEngine(b.st, b.door, ring.NewManager(), nil, identity.Ports{})
	const stmt = "Snapshot invariant target"
	if _, err := engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
		"variant":   "intention.create",
		"id":        "int_snap",
		"statement": stmt,
	}); err != nil {
		t.Fatalf("create int_snap: %v", err)
	}

	stop := make(chan struct{})
	errCh := make(chan string, 4)
	var wg sync.WaitGroup

	checkOnce := func(kind, text string) bool {
		n := strings.Count(text, stmt)
		if n != 1 {
			select {
			case errCh <- fmt.Sprintf("%s saw statement count %d (want 1): %s", kind, n, text):
			default:
			}
			return false
		}
		return true
	}

	wg.Add(2)
	go func() {
		defer wg.Done()
		src := appRingSource{rm: ring.NewManager(), priorities: b.st}
		for {
			select {
			case <-stop:
				return
			default:
				if !checkOnce("facility", src.Ring4()) {
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		rm := ring.NewManager()
		c := prompt.New(rm, 64000)
		c.SetIdentitySource(b.st)
		for {
			select {
			case <-stop:
				return
			default:
				p, err := c.Compose("", 0)
				if err != nil {
					select {
					case errCh <- "conversational compose error: " + err.Error():
					default:
					}
					return
				}
				if !checkOnce("conversational", p.Text) {
					return
				}
			}
		}
	}()

	for i := 0; i < 80; i++ {
		nextState := "paused"
		if i%2 == 1 {
			nextState = "active"
		}
		if _, err := engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
			"variant": "intention.state_change",
			"id":      "int_snap",
			"state":   nextState,
		}); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("transition %d to %s: %v", i, nextState, err)
		}
	}
	close(stop)
	wg.Wait()

	select {
	case msg := <-errCh:
		t.Fatal(msg)
	default:
	}
}

func TestPauseRefusalOnTerminalIntentionKeepsIDOutOfHostObservation(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	pressStage(t, a, store.StageTrusted)
	ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_c1_obs"), turnSourceOperator)

	const (
		doneID = "int_done_SENTINEL_7182"
		dropID = "int_drop_SENTINEL_9341"
	)
	for _, call := range []struct {
		id   string
		args map[string]any
	}{
		{"c_mk_done", map[string]any{"variant": "intention.create", "id": doneID, "statement": "finished goal"}},
		{"c_mk_drop", map[string]any{"variant": "intention.create", "id": dropID, "statement": "dropped goal"}},
		{"c_done", map[string]any{"variant": "intention.state_change", "id": doneID, "state": "completed", "outcome": "served: finished"}},
		{"c_drop", map[string]any{"variant": "intention.state_change", "id": dropID, "state": "abandoned", "outcome": "unserved: dropped"}},
	} {
		obs := a.executeToolCall(ctx, scriptCall(call.id, "commit", call.args))
		if obs.Failed {
			t.Fatalf("setup %s failed: %+v", call.id, obs)
		}
	}

	beforeSeq := a.ledger.LastSeq()
	for _, tc := range []struct {
		callID    string
		id        string
		wantState string
	}{
		{"c_pause_done", doneID, "completed"},
		{"c_pause_drop", dropID, "abandoned"},
	} {
		obs := a.executeToolCall(ctx, scriptCall(tc.callID, "commit", map[string]any{
			"variant": "intention.state_change",
			"id":      tc.id,
			"state":   "paused",
		}))
		if !obs.Failed || !obs.Refused || observedOutcome(obs) != interaction.Refused {
			t.Fatalf("pausing %s intention: failed=%t refused=%t outcome=%q, want failed=true refused=true outcome=%q: %+v", tc.wantState, obs.Failed, obs.Refused, observedOutcome(obs), interaction.Refused, obs)
		}
		if !strings.Contains(obs.Text, tc.wantState) {
			t.Fatalf("pausing %s intention omitted terminal state from observation: %q", tc.wantState, obs.Text)
		}
		if strings.Contains(obs.Text, tc.id) || strings.Contains(obs.HostNote, tc.id) {
			t.Fatalf("pausing %s intention echoed supplied ID %q in host observation: text=%q hostNote=%q", tc.wantState, tc.id, obs.Text, obs.HostNote)
		}
	}
	if afterSeq := a.ledger.LastSeq(); afterSeq != beforeSeq {
		t.Fatalf("refused terminal pause mutated ledger: before=%d after=%d", beforeSeq, afterSeq)
	}
}

func TestPauseRefusalOnUnknownIntentionDoesNotClaimSignedOrEchoID(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	pressStage(t, a, store.StageTrusted)
	ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_c1_absent"), turnSourceOperator)

	const absentID = "int_absent_SENTINEL_5521"
	beforeSeq := a.ledger.LastSeq()
	obs := a.executeToolCall(ctx, scriptCall("c_pause_absent", "commit", map[string]any{
		"variant": "intention.state_change",
		"id":      absentID,
		"state":   "paused",
	}))
	if !obs.Failed || !obs.Refused || observedOutcome(obs) != interaction.Refused {
		t.Fatalf("pausing absent intention: failed=%t refused=%t outcome=%q, want failed=true refused=true outcome=%q: %+v", obs.Failed, obs.Refused, observedOutcome(obs), interaction.Refused, obs)
	}
	lower := strings.ToLower(obs.Text)
	if !strings.Contains(lower, "unknown intention") {
		t.Fatalf("pausing absent intention did not report unknown intention: %q", obs.Text)
	}
	if strings.Contains(obs.Text, absentID) || strings.Contains(obs.HostNote, absentID) {
		t.Fatalf("pausing absent intention echoed supplied ID %q: text=%q hostNote=%q", absentID, obs.Text, obs.HostNote)
	}
	if strings.Contains(lower, "signed") {
		t.Fatalf("live admission pause refusal falsely claimed an event was signed: %q", obs.Text)
	}
	if afterSeq := a.ledger.LastSeq(); afterSeq != beforeSeq {
		t.Fatalf("refused absent-intention pause mutated ledger: before=%d after=%d", beforeSeq, afterSeq)
	}
}

func TestPauseAdmissionStorageFaultStaysFailedNotRefused(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	pressStage(t, a, store.StageTrusted)
	ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_c1_fault"), turnSourceOperator)

	fault := fmt.Errorf("read intention before pause admission: %w", readOnlyWrite(t))
	a.door.mu.Lock()
	orig := a.door.st
	a.door.st = preflightProjection{fault}
	a.door.mu.Unlock()
	defer func() {
		a.door.mu.Lock()
		a.door.st = orig
		a.door.mu.Unlock()
	}()

	beforeSeq := a.ledger.LastSeq()
	obs := a.executeToolCall(ctx, scriptCall("c_pause_fault", "commit", map[string]any{
		"variant": "intention.state_change",
		"id":      "int_fault_probe",
		"state":   "paused",
	}))
	if !obs.Failed || obs.Refused || observedOutcome(obs) != interaction.Failed {
		t.Fatalf("storage fault during pause admission: failed=%t refused=%t outcome=%q, want failed=true refused=false outcome=%q: %+v", obs.Failed, obs.Refused, observedOutcome(obs), interaction.Failed, obs)
	}
	if !strings.Contains(obs.Text, "admission could not run") {
		t.Fatalf("storage fault observation did not report admission failure: %q", obs.Text)
	}
	if afterSeq := a.ledger.LastSeq(); afterSeq != beforeSeq {
		t.Fatalf("faulted pause admission mutated ledger: before=%d after=%d", beforeSeq, afterSeq)
	}
}
