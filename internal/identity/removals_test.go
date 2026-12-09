package identity

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/llm/wire"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

// tellingTestWriter is testEventWriter through the screen, as the door is (app/adapters.go).
type tellingTestWriter struct{ *testEventWriter }

func (w tellingTestWriter) AppendTelling(eventType ledger.EventType, ring int, payload any, modelID string) (*ledger.Event, []secretscreen.Hit, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var hits []secretscreen.Hit
	prepared, err := w.ledger.PreparePayloadScreened(eventType, payload, modelID, func(t ledger.EventType, b []byte) ([]byte, error) {
		out, found, err := secretscreen.Screen(t, b, secretscreen.HeldSet{})
		hits = found
		return out, err
	})
	if err != nil {
		return nil, nil, err
	}
	if err := w.store.ValidateEvent(eventType, ring, prepared.Bytes()); err != nil {
		return nil, nil, err
	}
	evt, err := w.ledger.AppendPrepared(eventType, ring, prepared, w.key)
	if err != nil {
		return nil, nil, err
	}
	return evt, hits, w.store.Materialize(evt)
}

func setupTellingEngine(t *testing.T) (*Engine, *ledger.Ledger) {
	t.Helper()
	engine, _, lg, _, _ := setupEngine(t)
	engine.ledger = tellingTestWriter{engine.ledger.(*testEventWriter)}
	return engine, lg
}

// THE CALL THAT WROTE IS TOLD: a note carrying a secret is signed
// with the marker in its place, the value in no byte of the record, and the verb's result says
// the field and the kind, never the value.
func TestTheCallThatWroteIsToldWhatWasRemoved(t *testing.T) {
	engine, lg := setupTellingEngine(t)
	key := "sk-ant-api03-" + strings.Repeat("Vb7", 10)
	out, err := engine.ExecuteAction(context.Background(), "verb", "note",
		map[string]any{"content": "the operator pasted " + key + " by mistake"})
	if err != nil {
		t.Fatal(err)
	}
	want := "Removed before it was signed: an api key in content. The record shows the marker in its place."
	if !strings.HasSuffix(out, want) {
		t.Fatalf("the result does not tell: %q", out)
	}
	if strings.Contains(out, "Vb7Vb7") {
		t.Fatalf("the result carries the value: %q", out)
	}
	raw, err := os.ReadFile(lg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("Vb7Vb7")) || !bytes.Contains(raw, []byte("the operator pasted [secret removed: api key] by mistake")) {
		t.Fatalf("the record: %s", raw)
	}

	// A note with nothing to remove says nothing more.
	plain, err := engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{"content": "an ordinary note"})
	if err != nil || strings.Contains(plain, "Removed before") {
		t.Fatalf("an ordinary note: %q %v", plain, err)
	}
}

// THE OPERATOR'S APPROVAL EXCERPT KEEPS HIS WORDS with the marker in place of the span, and the relationship act's result says so.
func TestTheApprovalExcerptKeepsTheOperatorsWords(t *testing.T) {
	engine, lg := setupTellingEngine(t)
	card := "4111 1111 1111 1111"
	if err := engine.RecordConversationTurn("operator", "Yes — approved. Charge "+card+" for the plan."); err != nil {
		t.Fatal(err)
	}
	out, err := engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
		"variant": "relationship.upsert", "id": "rel_screen_01",
		"counterpart_name": "Quinn", "relationship_type": "operator",
		"charter_text": "Quinn is my operator.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Removed before it was signed: a card number in operator_approval_excerpt. The record shows the marker in its place.") {
		t.Fatalf("the act's result does not tell: %q", out)
	}
	raw, err := os.ReadFile(lg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("1111 1111")) || !bytes.Contains(raw, []byte(`"operator_approval_excerpt":"Yes — approved. Charge [secret removed: card number] for the plan."`)) {
		t.Fatalf("the record: %s", raw)
	}
}

// A MODEL STAMP WITH A SECRET'S SHAPE REFUSES the verb, and nothing is written.
func TestAShapedModelStampRefusesTheVerb(t *testing.T) {
	engine, lg := setupTellingEngine(t)
	before := lg.LastSeq()
	ctx := wire.WithModelID(context.Background(), "sk-ant-api03-"+strings.Repeat("Md1", 10))
	_, err := engine.ExecuteAction(ctx, "verb", "note", map[string]any{"content": "a note"})
	if !errors.Is(err, secretscreen.ErrRefused) || strings.Contains(err.Error(), "Md1Md1") {
		t.Fatalf("refusal: %v", err)
	}
	if lg.LastSeq() != before {
		t.Fatal("a record was written")
	}
}
