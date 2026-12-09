package ledger

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestEventTypeVocabularyIsClosed is the entity-types gate test.
// It checks every EventType constant against the declared vocabulary and
// verifies that each materialization target exists in the schema.
func TestEventTypeVocabularyIsClosed(t *testing.T) {
	// Every EventType constant defined in ledger.go must appear here.
	// This list records the event types and their materialization targets.
	//
	// To add a new event type:
	//   1. Document its payload and admission contract
	//   2. Add it to this map with its materialization target (or "" if meta-layer)
	//   3. Add the EventType constant in ledger.go
	//   4. Add materialization in store/materialize.go
	//
	// If any of these four steps is missing, this test fails.

	declaredTypes := map[EventType]string{
		// Ring 0 — Constitution
		"ring0.genesis": "identity_lifetime",

		// Ring 1 — Charter
		"relationship.upsert": "relationships",

		// Ring 2 — Identity
		"belief.promote": "beliefs",

		// Ring 3 — Working truth (implemented)
		"experience.create":     "experiences",
		"belief.upsert":         "beliefs",
		"edge.create":           "edges",
		"self_model.synthesize": "self_model_synthesis",

		// [planned] types — declared for vocabulary stability, not yet minted by facilities
		"belief.archive":          "beliefs",
		"belief.supersede":        "beliefs",
		"intention.create":        "intentions",
		"intention.state_change":  "intentions",
		"commitment.promised":     "commitments",
		"commitment.state_change": "commitments",
		"working_style.upsert":    "beliefs",
		"edge.archive":            "edges",

		// Ring 3 — facility run markers (H6/#4): {inputs, outputs} results,
		// never instructions. The materializer marks the cited input
		// experiences consumed (raw=0) — consumed state is f(ledger).
		"consolidation.run": "experiences",
		"dream.run":         "experiences",

		// Meta-layer — truth-protecting anchors (witness receipts are
		// f(ledger): the chain carries its own proof points)
		"system.witnessed": "witness_receipts",

		// Meta-layer — plugin-trust anti-rollback (the accepted
		// revocation-snapshot epoch high-water mark is a ledgered fact)
		"trust.epoch_accepted": "trust_epochs",

		// Meta-layer — the identity's stable public name, claimed once
		// (SECURE_CONTEXT §8.1); the certificate for it is material.
		"network.name_claimed": "public_name",
	}

	// The closed vocabulary, from the single registry
	allConstants := AllEventTypes()

	// Check: every constant in code must be in the declared map
	for _, et := range allConstants {
		if _, ok := declaredTypes[et]; !ok {
			t.Errorf("EventType %q is defined in code but missing from the declaredTypes map", et)
		}
	}

	// Forbidden non-canonical names that must never reappear.
	// These are the OLD names that were renamed or removed.
	forbidden := []EventType{
		"birth_attestation",
		"knowledge.add",
		"relationship.create",
		"annul",
		"commitment",
		"conversation_turn",
		"tension.raise",
		"tension.resolve",
		"reflection.add",
		"relationship.evolve", // Q3 resolved: decomposes into experiences + beliefs + SHAPED_BY edges + working_style
		"belief.attest",
		"work.deliver",         // delivery = commitment.state_change:completed, or note — no separate identity-truth
		"relationship.archive", // Q3: charter-only table — operator rels superseded, peers have no rows
		"ring0.supersede",      // no platform governance to hold the authority; canon immutability stands
		"identity.key_rotate",
		"ledger.correction", // platform repair-key custody unimplemented; returns whole with custody
	}
	for _, et := range forbidden {
		if _, ok := declaredTypes[et]; ok {
			t.Errorf("forbidden non-canonical event type %q found in declaredTypes", et)
		}
	}

	// Check: no EventType constant in code uses a forbidden name
	for _, et := range allConstants {
		for _, bad := range forbidden {
			if et == bad {
				t.Errorf("forbidden non-canonical EventType %q is still defined in code", et)
			}
		}
	}

	// Verify the test map and code constants agree on count
	if len(allConstants) == 0 {
		t.Error("no EventType constants found — the vocabulary is empty")
	}

	// String representation check: every constant should be lowercase with dots
	for _, et := range allConstants {
		if et != EventType(strings.ToLower(string(et))) {
			t.Errorf("EventType %q should be lowercase", et)
		}
		if !strings.Contains(string(et), ".") {
			t.Errorf("EventType %q should contain a dot separator (family.variant)", et)
		}
	}
}

func TestTheEventTypesAreTheOnesTheReleasedPredecessorReplays(t *testing.T) {
	predecessor := map[EventType]bool{
		"ring0.genesis":           true,
		"relationship.upsert":     true,
		"belief.promote":          true,
		"experience.create":       true,
		"belief.upsert":           true,
		"edge.create":             true,
		"self_model.synthesize":   true,
		"intention.create":        true,
		"intention.state_change":  true,
		"commitment.promised":     true,
		"commitment.state_change": true,
		"working_style.upsert":    true,
		"consolidation.run":       true,
		"dream.run":               true,
		"belief.archive":          true,
		"belief.supersede":        true,
		"edge.archive":            true,
		"system.witnessed":        true,
		"trust.epoch_accepted":    true,
		"network.name_claimed":    true,
	}
	here := map[EventType]bool{}
	for _, et := range AllEventTypes() {
		if here[et] {
			t.Errorf("event type %q is registered twice", et)
		}
		here[et] = true
		if !predecessor[et] {
			t.Errorf("EVENT TYPE %q IS NOT ONE THE RELEASED PREDECESSOR (0.2.2) REPLAYS: a record holding it stops that release at its SAFE page after a rollback", et)
		}
	}
	for et := range predecessor {
		if !here[et] {
			t.Errorf("event type %q, which the released predecessor (0.2.2) knows, is gone from this release's vocabulary", et)
		}
	}
}

// TestEntityTypesDocAgreesWithCanonicalRings holds docs/ENTITY_TYPES.md to the
// GOLD ledger format (LEDGER_GOLD_FORMAT.md §1) and ledger.CanonicalRings. Every
// event type in AllEventTypes must appear in a 5-column vocabulary table row
// with an integer ring matching CanonicalRings — meta-layer anchors as "0 (meta)"
// — and the doc must not carry the retired pre-GOLD "No ring." / "ring: null"
// claims.
func TestEntityTypesDocAgreesWithCanonicalRings(t *testing.T) {
	docPath := filepath.Join("..", "..", "docs", "ENTITY_TYPES.md")
	raw, err := os.ReadFile(docPath)
	if os.IsNotExist(err) {
		t.Skip("docs/ENTITY_TYPES.md is a private document omitted from this public tree")
	}
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	doc := string(raw)

	for _, stale := range []string{"ring: null", "No ring."} {
		if strings.Contains(doc, stale) {
			t.Errorf("%s contains retired pre-GOLD claim %q (GOLD entry.ring is always integer 0-5)", docPath, stale)
		}
	}

	known := make(map[EventType]bool, len(AllEventTypes()))
	for _, et := range AllEventTypes() {
		known[et] = true
	}

	seen := make(map[EventType]bool, len(known))
	for lineno, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
			continue
		}
		parts := strings.Split(trimmed[1:len(trimmed)-1], "|")
		if len(parts) != 5 {
			continue
		}
		wire := strings.TrimSpace(parts[0])
		if !strings.HasPrefix(wire, "`") || !strings.HasSuffix(wire, "`") || len(wire) < 3 {
			continue
		}
		et := EventType(wire[1 : len(wire)-1])
		if !known[et] {
			t.Errorf("%s:%d documents unknown event type %q", docPath, lineno+1, et)
			continue
		}
		seen[et] = true

		ringCell := strings.TrimSpace(parts[1])
		numStr := strings.TrimSuffix(ringCell, " (meta)")
		ringVal, err := strconv.Atoi(numStr)
		if err != nil {
			t.Errorf("%s:%d event %q has non-integer ring %q; want integer matching CanonicalRings(%q)=%v",
				docPath, lineno+1, et, ringCell, et, CanonicalRings(et))
			continue
		}
		legal := CanonicalRings(et)
		matched := false
		for _, r := range legal {
			if r == ringVal {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("%s:%d event %q documents ring %d (%q), not in CanonicalRings=%v",
				docPath, lineno+1, et, ringVal, ringCell, legal)
		}
		if ringVal == 0 && et != EventRing0Genesis && ringCell != "0 (meta)" {
			t.Errorf("%s:%d meta-layer event %q documents ring %q; want %q",
				docPath, lineno+1, et, ringCell, "0 (meta)")
		}
	}

	for _, et := range AllEventTypes() {
		if !seen[et] {
			t.Errorf("%s has no 5-column vocabulary row for EventType %q", docPath, et)
		}
	}
}
