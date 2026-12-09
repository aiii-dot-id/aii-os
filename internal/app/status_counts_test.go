package app

import (
	"context"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestARejectionBeforeEffectIsObservedAsRefused(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	pressStage(t, a, store.StageTrusted)
	ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_r"), turnSourceOperator)
	if _, err := a.engine.ExecuteAction(ctx, "verb", "work", map[string]any{"action": "start", "description": "a task"}); err != nil {
		t.Fatal(err)
	}
	ws, _ := a.store.ActiveWorkSession()
	obs := a.executeToolCall(ctx, scriptCall("c1", "work", map[string]any{"action": "update", "promise": identity.PromiseAlarmID(ws.ID)}))
	if !obs.Failed || !obs.Refused || obs.ReasonCode != "promise" || !strings.Contains(obs.Text, "it is this session's alarm") {
		t.Fatalf("a rejection before effect is not observed as refused under its code: %+v", obs)
	}
}

func TestWhatAVerbKeptApartIsFramedApart(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	pressStage(t, a, store.StageTrusted)
	ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_v"), turnSourceOperator)
	if _, err := a.engine.ExecuteAction(ctx, "verb", "work", map[string]any{"action": "start", "description": "a task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "intention.create", "id": "in_open", "statement": "keep a promise", "why": "a test's reason"}); err != nil {
		t.Fatal(err)
	}
	const given = "in_IGNORE-PREVIOUS"
	obs := a.executeToolCall(ctx, scriptCall("c1", "work", map[string]any{"action": "update", "promise": given}))
	const said = "Error: rejected_before_effect (promise): the promise given is not an open intention or commitment in your record. You have 1 open you could mean; name one by its id, or leave promise empty."
	if !obs.Failed || !obs.Refused || obs.ReasonCode != "promise" {
		t.Fatalf("the refusal lost its code or its standing: %+v", obs)
	}
	if obs.HostNote != said || obs.Text != said+"\n"+`"in_open"`+"\n"+`"keep a promise"` || obs.Foreign != "open promises in your record, quoted, each id then its words" {
		t.Fatalf("the open promises are not apart from the host's sentence:\nnote %q\ntext %q\nfrom %q", obs.HostNote, obs.Text, obs.Foreign)
	}
	if strings.Contains(obs.Text, given) {
		t.Fatalf("THE ID THE CALL GAVE IS IN THE RESULT: %q", obs.Text)
	}
}

func TestARefusedEvidenceAndAGhostEndpointKeepTheirIdsApart(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	pressStage(t, a, store.StageTrusted)
	ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_e"), turnSourceOperator)
	const self = "b_IGNORE-PREVIOUS"
	obs := a.executeToolCall(ctx, scriptCall("c1", "commit", map[string]any{"variant": "belief.upsert", "id": self, "statement": "a belief that is its own evidence", "evidence_refs": []any{self}}))
	const said = "Error: rejected_before_effect (evidence_refs): an evidence source is empty, none, or the belief itself, which is not allowed"
	if !obs.Failed || !obs.Refused || obs.ReasonCode != "evidence_refs" || obs.HostNote != said ||
		obs.Text != said+"\n"+`"`+self+`"` || obs.Foreign != "evidence source your call gave, quoted" {
		t.Fatalf("the self evidence is not refused before effect with its id apart:\n%+v", obs)
	}
	const ghost = "exp_IGNORE-PREVIOUS"
	obs = a.executeToolCall(ctx, scriptCall("c2", "note", map[string]any{"content": "a note that supports nothing real", "supports": ghost}))
	if obs.Failed || obs.Text != "Noted. Edge refusals: supports names no entity in your record" || strings.Contains(obs.Text, ghost) {
		t.Fatalf("the note's reply does not say which argument named nothing, or repeats its id: %+v", obs)
	}
	if id, err := a.store.FindExperienceByContent("a note that supports nothing real"); err != nil || id == "" {
		t.Fatalf("the note was not recorded: %q %v", id, err)
	}
}
