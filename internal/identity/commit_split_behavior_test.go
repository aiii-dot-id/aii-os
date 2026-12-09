package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type commitSplitFaultStore struct {
	storePort
	latestWordFn         func() (*store.ConversationTurn, error)
	latestPressFn        func(digest string) (*store.ConversationTurn, error)
	relationshipAsHeldFn func(id string) (*store.Relationship, bool, error)
	addOutboxNoticeFn    func(id, toRole, toIdentity, content string, seq *uint64) (bool, error)
	findBeliefByStmtFn   func(statement, excludeID string) (string, error)
	standingReportForFn  func(id string) (*store.StandingReport, error)
	entityExistsFn       func(id string) (bool, error)
}

func (f *commitSplitFaultStore) LatestOperatorWord() (*store.ConversationTurn, error) {
	if f.latestWordFn != nil {
		return f.latestWordFn()
	}
	return f.storePort.LatestOperatorWord()
}

func (f *commitSplitFaultStore) LatestOperatorPress(digest string) (*store.ConversationTurn, error) {
	if f.latestPressFn != nil {
		return f.latestPressFn(digest)
	}
	return f.storePort.LatestOperatorPress(digest)
}

func (f *commitSplitFaultStore) RelationshipAsHeld(id string) (*store.Relationship, bool, error) {
	if f.relationshipAsHeldFn != nil {
		return f.relationshipAsHeldFn(id)
	}
	return f.storePort.RelationshipAsHeld(id)
}

func (f *commitSplitFaultStore) AddOutboxNoticeOnce(id, toRole, toIdentity, content string, seq *uint64) (bool, error) {
	if f.addOutboxNoticeFn != nil {
		return f.addOutboxNoticeFn(id, toRole, toIdentity, content, seq)
	}
	return f.storePort.AddOutboxNoticeOnce(id, toRole, toIdentity, content, seq)
}

func (f *commitSplitFaultStore) FindBeliefByStatement(statement, excludeID string) (string, error) {
	if f.findBeliefByStmtFn != nil {
		return f.findBeliefByStmtFn(statement, excludeID)
	}
	return f.storePort.FindBeliefByStatement(statement, excludeID)
}

func (f *commitSplitFaultStore) StandingReportFor(id string) (*store.StandingReport, error) {
	if f.standingReportForFn != nil {
		return f.standingReportForFn(id)
	}
	return f.storePort.StandingReportFor(id)
}

func (f *commitSplitFaultStore) EntityExists(id string) (bool, error) {
	if f.entityExistsFn != nil {
		return f.entityExistsFn(id)
	}
	return f.storePort.EntityExists(id)
}

type commitSplitFaultWriter struct {
	EventWriter
	appendFn func(ledger.EventType, int, any, string) (*ledger.Event, error)
}

func (w *commitSplitFaultWriter) Append(et ledger.EventType, ringLevel int, payload any, modelID string) (*ledger.Event, error) {
	if w.appendFn != nil {
		return w.appendFn(et, ringLevel, payload, modelID)
	}
	return w.EventWriter.Append(et, ringLevel, payload, modelID)
}

func TestVerbCommitRing1PressDigestStrippedWhenNoPressAndStampedWhenPressed(t *testing.T) {
	ctx := context.Background()

	t.Run("strips_forged_approval_digest_when_no_matching_press", func(t *testing.T) {
		engine, _, lg, _, _ := setupEngine(t)
		ref, err := engine.RecordConversationRef(ctx, "operator", "Yes, record this charter.", interaction.Details{Said: interaction.SaidTyped})
		if err != nil {
			t.Fatal(err)
		}
		var sawDigest string
		engine.store = &commitSplitFaultStore{
			storePort: engine.store,
			latestPressFn: func(digest string) (*store.ConversationTurn, error) {
				sawDigest = digest
				return nil, nil
			},
		}

		args := ring1Args("rel_press_strip1")
		args["autonomy_level"] = store.StageTrusted
		args["approval_digest"] = "forged-caller-digest"
		args["approval_press_turn"] = uint64(999)

		out, err := engine.ExecuteAction(ctx, "verb", "commit", args)
		if _, leaked := args["approval_digest"]; leaked {
			t.Fatalf("forged approval_digest leaked into args (err=%v): %v", err, args["approval_digest"])
		}
		if _, leaked := args["approval_press_turn"]; leaked {
			t.Fatalf("forged approval_press_turn leaked into args (err=%v): %v", err, args["approval_press_turn"])
		}
		if err != nil {
			t.Fatalf("relationship.upsert without matching press failed: %v", err)
		}
		wantDigest := store.AutonomyApprovalDigest("rel_press_strip1", store.StageTrusted)
		if sawDigest != wantDigest {
			t.Fatalf("LatestOperatorPress digest = %q, want %q", sawDigest, wantDigest)
		}
		if args["approval_basis"] != "conversation_turn" {
			t.Fatalf("approval_basis = %v, want conversation_turn", args["approval_basis"])
		}
		if !strings.Contains(out, fmt.Sprintf("citing the operator's words at turn %d", ref.Sequence)) {
			t.Fatalf("unexpected commit output: %s", out)
		}

		events, err := ledger.ReadAll(lg.Path())
		if err != nil {
			t.Fatal(err)
		}
		var signed map[string]any
		for _, ev := range events {
			if ev.Type == ledger.EventRelationshipUpsert {
				if uErr := json.Unmarshal(ev.Payload, &signed); uErr != nil {
					t.Fatal(uErr)
				}
			}
		}
		if signed == nil {
			t.Fatal("missing signed EventRelationshipUpsert in ledger")
		}
		if _, leaked := signed["approval_digest"]; leaked {
			t.Fatalf("forged approval_digest leaked into signed ledger event: %v", signed["approval_digest"])
		}
		if _, leaked := signed["approval_press_turn"]; leaked {
			t.Fatalf("forged approval_press_turn leaked into signed ledger event: %v", signed["approval_press_turn"])
		}
	})

	t.Run("deletes_forged_digest_before_failing_press_lookup", func(t *testing.T) {
		engine, _, _, _, _ := setupEngine(t)
		if _, err := engine.RecordConversationRef(ctx, "operator", "Yes, proceed.", interaction.Details{Said: interaction.SaidTyped}); err != nil {
			t.Fatal(err)
		}
		engine.store = &commitSplitFaultStore{
			storePort: engine.store,
			latestPressFn: func(string) (*store.ConversationTurn, error) {
				return nil, errors.New("press table unreadable")
			},
		}
		args := ring1Args("rel_press_err1")
		args["autonomy_level"] = store.StageTrusted
		args["approval_digest"] = "forged-before-err"
		args["approval_press_turn"] = uint64(42)

		_, err := engine.ExecuteAction(ctx, "verb", "commit", args)
		if _, leaked := args["approval_digest"]; leaked {
			t.Fatalf("forged approval_digest leaked into args before press lookup error: %v", args["approval_digest"])
		}
		if _, leaked := args["approval_press_turn"]; leaked {
			t.Fatalf("forged approval_press_turn leaked into args before press lookup error: %v", args["approval_press_turn"])
		}
		if err == nil || !strings.Contains(err.Error(), "the operator's press could not be read") {
			t.Fatalf("expected press read refusal, got %v", err)
		}
	})

	t.Run("stamps_digest_and_press_turn_when_matching_press_exists", func(t *testing.T) {
		engine, st, lg, _, _ := setupEngine(t)
		if _, err := engine.RecordConversationRef(ctx, "operator", "Yes, trusted.", interaction.Details{Said: interaction.SaidTyped}); err != nil {
			t.Fatal(err)
		}
		wantDigest := store.AutonomyApprovalDigest("rel_press_ok1", store.StageTrusted)
		pressRef, err := st.RecordOperatorPress(ctx, "Quinn's identity", store.StageTrusted, wantDigest)
		if err != nil {
			t.Fatalf("RecordOperatorPress: %v", err)
		}
		args := ring1Args("rel_press_ok1")
		args["autonomy_level"] = store.StageTrusted
		args["approval_digest"] = "stale-caller-value"

		if _, err := engine.ExecuteAction(ctx, "verb", "commit", args); err != nil {
			t.Fatalf("relationship.upsert with matching press failed: %v", err)
		}
		if args["approval_digest"] != wantDigest {
			t.Fatalf("approval_digest = %v, want %q", args["approval_digest"], wantDigest)
		}
		if args["approval_press_turn"] != pressRef.Sequence {
			t.Fatalf("approval_press_turn = %v, want %d", args["approval_press_turn"], pressRef.Sequence)
		}
		events, err := ledger.ReadAll(lg.Path())
		if err != nil {
			t.Fatal(err)
		}
		var signed map[string]any
		for _, ev := range events {
			if ev.Type == ledger.EventRelationshipUpsert {
				if uErr := json.Unmarshal(ev.Payload, &signed); uErr != nil {
					t.Fatal(uErr)
				}
			}
		}
		if signed == nil {
			t.Fatal("missing signed EventRelationshipUpsert in ledger")
		}
		if signed["approval_digest"] != wantDigest {
			t.Fatalf("signed approval_digest = %v, want %q", signed["approval_digest"], wantDigest)
		}
		if gotTurn, ok := signed["approval_press_turn"].(float64); !ok || uint64(gotTurn) != pressRef.Sequence {
			t.Fatalf("signed approval_press_turn = %#v, want %d", signed["approval_press_turn"], pressRef.Sequence)
		}
	})
}

func TestVerbCommitRing1PostAppendNoticeFailureAndRelationshipAsHeldFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("outbox_notice_failure_preserves_durable_mint_seq_and_wording", func(t *testing.T) {
		engine, _, lg, _, _ := setupEngine(t)
		ref, err := engine.RecordConversationRef(ctx, "operator", "Yes, hold this charter.", interaction.Details{Said: interaction.SaidTyped})
		if err != nil {
			t.Fatal(err)
		}
		var noticeID string
		var noticeSeq *uint64
		engine.store = &commitSplitFaultStore{
			storePort: engine.store,
			addOutboxNoticeFn: func(id, toRole, toIdentity, content string, seq *uint64) (bool, error) {
				noticeID = id
				noticeSeq = seq
				return false, errors.New("outbox disk full")
			},
		}

		out, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_outbox_fail1"))
		if err != nil {
			t.Fatalf("post-append outbox failure must not fail the commit: %v", err)
		}
		events, err := ledger.ReadAll(lg.Path())
		if err != nil {
			t.Fatal(err)
		}
		var minted []ledger.Event
		for _, ev := range events {
			if ev.Type == ledger.EventRelationshipUpsert {
				minted = append(minted, ev)
			}
		}
		if len(minted) != 1 {
			t.Fatalf("expected 1 durable EventRelationshipUpsert, got %d", len(minted))
		}
		seq := minted[0].Seq
		if noticeID != fmt.Sprintf("ring1_%d", seq) || noticeSeq == nil || *noticeSeq != seq {
			t.Fatalf("unexpected outbox notice key/seq: id=%q seq=%v want ring1_%d", noticeID, noticeSeq, seq)
		}
		wantPrefix := fmt.Sprintf("Committed: relationship.upsert (seq %d), citing the operator's words at turn %d as the affirmation:", seq, ref.Sequence)
		wantSuffix := "; the notice of it to the operator could not be written (outbox disk full): tell them yourself"
		if !strings.HasPrefix(out, wantPrefix) || !strings.HasSuffix(out, wantSuffix) {
			t.Fatalf("unexpected outbox-failure result:\ngot:  %q\nwant prefix: %q\nwant suffix: %q", out, wantPrefix, wantSuffix)
		}
	})

	t.Run("relationship_as_held_error_sends_unread_fallback_notice", func(t *testing.T) {
		engine, _, _, _, _ := setupEngine(t)
		if _, err := engine.RecordConversationRef(ctx, "operator", "Yes, charter approved.", interaction.Details{Said: interaction.SaidTyped}); err != nil {
			t.Fatal(err)
		}
		var capturedNotice string
		engine.store = &commitSplitFaultStore{
			storePort: engine.store,
			relationshipAsHeldFn: func(string) (*store.Relationship, bool, error) {
				return nil, false, errors.New("sqlite busy")
			},
			addOutboxNoticeFn: func(id, toRole, toIdentity, content string, seq *uint64) (bool, error) {
				capturedNotice = content
				return true, nil
			},
		}

		if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_unread_err1")); err != nil {
			t.Fatalf("relationship.upsert failed on RelationshipAsHeld error: %v", err)
		}
		want := "The relationship as it now stands could not be read (sqlite busy): the name and the role are the entry's own, and it may be your charter."
		if !strings.Contains(capturedNotice, want) {
			t.Fatalf("notice missing unread fallback sentence:\ngot:  %s\nwant: %s", capturedNotice, want)
		}
	})

	t.Run("relationship_as_held_nil_sends_none_held_fallback_notice", func(t *testing.T) {
		engine, _, _, _, _ := setupEngine(t)
		if _, err := engine.RecordConversationRef(ctx, "operator", "Yes, charter approved.", interaction.Details{Said: interaction.SaidTyped}); err != nil {
			t.Fatal(err)
		}
		var capturedNotice string
		engine.store = &commitSplitFaultStore{
			storePort: engine.store,
			relationshipAsHeldFn: func(string) (*store.Relationship, bool, error) {
				return nil, false, nil
			},
			addOutboxNoticeFn: func(id, toRole, toIdentity, content string, seq *uint64) (bool, error) {
				capturedNotice = content
				return true, nil
			},
		}

		if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_unread_nil1")); err != nil {
			t.Fatalf("relationship.upsert failed on nil RelationshipAsHeld: %v", err)
		}
		want := "The relationship as it now stands could not be read (none is held under that id): the name and the role are the entry's own, and it may be your charter."
		if !strings.Contains(capturedNotice, want) {
			t.Fatalf("notice missing none-held fallback sentence:\ngot:  %s\nwant: %s", capturedNotice, want)
		}
	})
}

func TestVerbCommitRing1CharterAndSpokenWordErrors(t *testing.T) {
	ctx := context.Background()

	engine, _, _, _, _ := setupEngine(t)
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "relationship.upsert"}); err == nil || !strings.Contains(err.Error(), "requires an explicit id") {
		t.Fatalf("expected missing id refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "relationship.upsert", "id": "bad"}); err == nil || !strings.Contains(err.Error(), "relationship.upsert id rejected") {
		t.Fatalf("expected pattern refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "relationship.upsert", "id": "rel_charter_req1", "charter_text": "   "}); err == nil || !strings.Contains(err.Error(), "requires charter_text") {
		t.Fatalf("expected charter_text refusal, got %v", err)
	}

	fs := &commitSplitFaultStore{storePort: engine.store}
	engine.store = fs
	fs.latestWordFn = func() (*store.ConversationTurn, error) {
		return nil, &store.UnidentifiedSpeechError{TurnSeq: 9, Why: "no speaker matched"}
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_unident_01")); err == nil || !strings.Contains(err.Error(), "identified its speaker as your primary human operator") {
		t.Fatalf("expected UnidentifiedSpeechError refusal, got %v", err)
	}

	fs.latestWordFn = func() (*store.ConversationTurn, error) {
		return nil, &store.UnconfirmedSpeechError{TurnSeq: 12}
	}
	engine.confirmWord = nil
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_unconf_nil1")); err == nil || !strings.Contains(err.Error(), "no page can ask them here") {
		t.Fatalf("expected nil-confirmWord refusal, got %v", err)
	}
	engine.confirmWord = func(uint64) error { return errors.New("card channel down") }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_unconf_err1")); err == nil || !strings.Contains(err.Error(), "could not be put on their page (card channel down)") {
		t.Fatalf("expected failing confirmWord refusal, got %v", err)
	}
	var gotTurn uint64
	engine.confirmWord = func(turn uint64) error { gotTurn = turn; return nil }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_unconf_ok1")); err == nil || !strings.Contains(err.Error(), "a card on their page now shows them those words to confirm") || gotTurn != 12 {
		t.Fatalf("expected confirmWord card refusal for turn 12, got err=%v turn=%d", err, gotTurn)
	}

	fs.latestWordFn = func() (*store.ConversationTurn, error) { return nil, errors.New("db error") }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_word_err1")); err == nil || !strings.Contains(err.Error(), "ring 1 authority check failed") {
		t.Fatalf("expected generic authority check error, got %v", err)
	}
	fs.latestWordFn = func() (*store.ConversationTurn, error) { return nil, nil }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", ring1Args("rel_word_nil1")); err == nil || !strings.Contains(err.Error(), "no turn they typed or spoke to you is on record") {
		t.Fatalf("expected nil-turn refusal, got %v", err)
	}

	fs.latestWordFn = nil
	if _, err := engine.RecordConversationRef(ctx, "operator", "Yes, add this peer.", interaction.Details{Said: interaction.SaidTyped}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant": "relationship.upsert", "id": "rel_peer_nochart1", "counterpart_role": "peer", "counterpart_name": "PeerA", "relationship_type": "peer",
	}); err != nil {
		t.Fatalf("non-operator relationship without charter_text should succeed: %v", err)
	}
}

func TestVerbCommitSafeModeAndSkillProposeBypass(t *testing.T) {
	ctx := context.Background()
	engine, _, _, _, _ := setupEngine(t)

	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{}); err == nil || !strings.Contains(err.Error(), "commit requires variant") {
		t.Fatalf("expected missing variant refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "no.such.variant"}); err == nil || err.Error() != "unknown commit variant" {
		t.Fatalf("expected unknown commit variant, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.attest"}); err == nil || !strings.Contains(err.Error(), "belief.attest was removed") {
		t.Fatalf("expected belief.attest removed refusal, got %v", err)
	}

	engine.SetSafeMode("integrity hold")
	wantHeld := engine.refusedHeld("commit").Error()
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.archive", "id": "b1"}); err == nil || err.Error() != wantHeld {
		t.Fatalf("expected SAFE mode hold error %q, got %v", wantHeld, err)
	}

	out, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":  "skill.propose",
		"title":    "safe-mode bypass check",
		"delta":    "record proposal even when self-model commits are held",
		"evidence": "verbCommit routes skill.propose before inSafeMode",
	})
	if err != nil || !strings.Contains(out, "Skill proposal sp_") {
		t.Fatalf("skill.propose under SAFE mode must succeed, got err=%v out=%q", err, out)
	}
	list, err := engine.ExecuteAction(ctx, "verb", "recall", map[string]any{"source": "skills"})
	if err != nil || !strings.Contains(list, "safe-mode bypass check") {
		t.Fatalf("recall source=skills missing SAFE-mode proposal: err=%v list=%q", err, list)
	}
}

func TestVerbCommitWorkingStylePositionalCleanupOnRefusal(t *testing.T) {
	ctx := context.Background()
	engine, _, _, _, _ := setupEngine(t)

	argsEmpty := map[string]any{"variant": "working_style.upsert", "_positional": ""}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", argsEmpty); err == nil || !strings.Contains(err.Error(), "working_style.upsert requires content") {
		t.Fatalf("expected empty content refusal, got %v", err)
	}
	if _, exists := argsEmpty["_positional"]; exists {
		t.Fatalf("_positional must be deleted before empty content refusal")
	}

	argsPos := map[string]any{"variant": "working_style.upsert", "_positional": "keep functions focused"}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", argsPos); err == nil || !strings.Contains(err.Error(), "working_style.upsert requires evidence_refs") {
		t.Fatalf("expected evidence_refs refusal, got %v", err)
	}
	if _, exists := argsPos["_positional"]; exists {
		t.Fatalf("_positional must be deleted before evidence_refs refusal")
	}
	if argsPos["content"] != "keep functions focused" {
		t.Fatalf("expected _positional promoted into content, got %v", argsPos["content"])
	}
}

func TestVerbCommitVariantValidationContracts(t *testing.T) {
	ctx := context.Background()
	engine, _, _, _, _ := setupEngine(t)
	fs := &commitSplitFaultStore{storePort: engine.store}
	engine.store = fs

	fs.findBeliefByStmtFn = func(string, string) (string, error) { return "", errors.New("dup query failed") }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant": "belief.upsert", "statement": "water is wet", "evidence_refs": []any{"exp_1"},
	}); err == nil || !strings.Contains(err.Error(), "the duplicate check could not run") {
		t.Fatalf("expected dup check error, got %v", err)
	}
	fs.findBeliefByStmtFn = func(string, string) (string, error) { return "bel_existing", nil }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant": "belief.upsert", "statement": "water is wet", "evidence_refs": []any{"exp_1"},
	}); err == nil || !strings.Contains(err.Error(), "a live belief already states exactly this (bel_existing)") {
		t.Fatalf("expected duplicate refusal, got %v", err)
	}
	fs.findBeliefByStmtFn = nil

	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.promote"}); err == nil || !strings.Contains(err.Error(), "belief.promote requires id") {
		t.Fatalf("expected promote missing id refusal, got %v", err)
	}
	fs.standingReportForFn = func(string) (*store.StandingReport, error) { return nil, errors.New("graph unreadable") }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.promote", "id": "bel_1", "ring": 2}); err == nil || !strings.Contains(err.Error(), "standing cannot be proven") {
		t.Fatalf("expected standing error refusal, got %v", err)
	}
	fs.standingReportForFn = func(string) (*store.StandingReport, error) {
		return &store.StandingReport{Standing: "suspect", Eligible: false, DistinctSources: 3, DistinctOrigins: 2, OriginsUnopened: 1, Contradicted: true}, nil
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.promote", "id": "bel_1", "ring": 2}); err == nil || !strings.Contains(err.Error(), "left 1 source(s) unopened") || !strings.Contains(err.Error(), "a live contradiction") {
		t.Fatalf("expected ineligible standing details, got %v", err)
	}
	fs.standingReportForFn = func(string) (*store.StandingReport, error) {
		return &store.StandingReport{Standing: "confirmed", Eligible: true, DistinctSources: 3, DistinctOrigins: 3}, nil
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.promote", "id": "bel_1"}); err == nil || !strings.Contains(err.Error(), "belief.promote requires explicit ring") {
		t.Fatalf("expected explicit ring refusal on belief.promote, got %v", err)
	}
	fs.standingReportForFn = nil

	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "edge.create", "edge_type": "BOGUS"}); err == nil || !strings.Contains(err.Error(), "canonical 7") {
		t.Fatalf("expected invalid edge_type refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "edge.create", "edge_type": "SUPPORTS", "from_id": "a"}); err == nil || !strings.Contains(err.Error(), "requires from_id and to_id") {
		t.Fatalf("expected missing endpoint id refusal, got %v", err)
	}
	fs.entityExistsFn = func(string) (bool, error) { return false, nil }
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "edge.create", "edge_type": "SUPPORTS", "from_id": "a", "to_id": "b"}); err == nil || !strings.Contains(err.Error(), "no entity in your record") {
		t.Fatalf("expected missing entity refusal, got %v", err)
	}
	fs.entityExistsFn = nil

	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "intention.create"}); err == nil || !strings.Contains(err.Error(), "intention.create requires statement") {
		t.Fatalf("expected intention.create refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "intention.state_change", "state": "bogus"}); err == nil || !strings.Contains(err.Error(), "active|paused|completed|abandoned") {
		t.Fatalf("expected intention.state_change bad state refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "intention.state_change", "state": "completed", "outcome": "done"}); err == nil || !strings.Contains(err.Error(), "served: | partial: | unserved:") {
		t.Fatalf("expected intention.state_change outcome refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "commitment.promised"}); err == nil || !strings.Contains(err.Error(), "requires counterpart_id") {
		t.Fatalf("expected commitment.promised counterpart refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "commitment.promised", "counterpart_id": "operator"}); err == nil || !strings.Contains(err.Error(), "requires description") {
		t.Fatalf("expected commitment.promised description refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "commitment.state_change", "state": "nope"}); err == nil || !strings.Contains(err.Error(), "promised|in_progress|completed|abandoned|repaired") {
		t.Fatalf("expected commitment.state_change refusal, got %v", err)
	}
	if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.supersede", "old_id": "b1"}); err == nil || !strings.Contains(err.Error(), "requires old_id and new_id") {
		t.Fatalf("expected belief.supersede refusal, got %v", err)
	}
}

func TestVerbCommitRingCanonicalizationAndSelfModelUnchanged(t *testing.T) {
	ctx := context.Background()

	t.Run("ring_canonicalization_and_refusals", func(t *testing.T) {
		engine, _, _, _, _ := setupEngine(t)
		if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{
			"variant":       "belief.upsert",
			"id":            "b_canon_1",
			"statement":     "integral float ring canonicalizes cleanly",
			"evidence_refs": "exp_test_origin",
		}); err != nil {
			t.Fatalf("seed belief b_canon_1 failed: %v", err)
		}

		if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.archive", "id": "b_canon_1", "ring": 3.5}); err == nil || !strings.Contains(err.Error(), "ring must be an integer") {
			t.Fatalf("expected non-integral float ring refusal, got %v", err)
		}
		if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.archive", "id": "b_canon_1", "ring": "3"}); err == nil || !strings.Contains(err.Error(), "ring must be an integer") {
			t.Fatalf("expected string ring refusal, got %v", err)
		}
		if _, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{"variant": "belief.archive", "id": "b_canon_1", "ring": 2}); err == nil || !strings.Contains(err.Error(), "ring is owner-derived: ring 2 not valid for belief.archive") {
			t.Fatalf("expected wrong ring refusal, got %v", err)
		}
		argsFloat := map[string]any{"variant": "belief.archive", "id": "b_canon_1", "ring": float64(3)}
		if _, err := engine.ExecuteAction(ctx, "verb", "commit", argsFloat); err != nil {
			t.Fatalf("integral float64 ring should canonicalize and succeed: %v", err)
		}
		if rv, ok := argsFloat["ring"].(int); !ok || rv != 3 {
			t.Fatalf("args[ring] = %#v (%T), want int(3)", argsFloat["ring"], argsFloat["ring"])
		}
	})

	t.Run("self_model_unchanged_reaches_writer_and_returns_benign_message", func(t *testing.T) {
		engine, _, _, _, _ := setupEngine(t)
		writerCalled := false
		engine.ledger = &commitSplitFaultWriter{
			EventWriter: engine.ledger,
			appendFn: func(et ledger.EventType, ringLevel int, payload any, modelID string) (*ledger.Event, error) {
				writerCalled = true
				if et != ledger.EventSelfModelSynthesize {
					t.Fatalf("unexpected event type %s", et)
				}
				p, ok := payload.(ledger.SelfModelSynthesisPayload)
				if !ok {
					t.Fatalf("expected typed ledger.SelfModelSynthesisPayload, got %T", payload)
				}
				if p.ID != "syn_unchanged_1" || p.SynthesisText != "calm builder grounded in evidence" || p.ContinuityThread != "steady across turns" {
					t.Fatalf("unexpected self-model payload fields: %+v", p)
				}
				if len(p.SourceEntityRefs) != 1 || p.SourceEntityRefs[0].Class != "experiences" || p.SourceEntityRefs[0].ID != "exp_test_origin" {
					t.Fatalf("unexpected self-model source_entity_refs: %+v", p.SourceEntityRefs)
				}
				return nil, store.ErrSelfModelUnchanged
			},
		}
		out, err := engine.ExecuteAction(ctx, "verb", "commit", map[string]any{
			"variant":           "self_model.synthesize",
			"id":                "syn_unchanged_1",
			"synthesis_text":    "calm builder grounded in evidence",
			"continuity_thread": "steady across turns",
			"source_entity_refs": []any{
				map[string]any{"class": "experiences", "id": "exp_test_origin"},
			},
		})
		if err != nil {
			t.Fatalf("ErrSelfModelUnchanged should return nil error, got %v", err)
		}
		if !writerCalled {
			t.Fatal("expected self_model.synthesize to reach injected EventWriter before ErrSelfModelUnchanged")
		}
		wantNoChange := "No change: the current self-model already has the same portrait, continuity, and grounding"
		if out != wantNoChange {
			t.Fatalf("out = %q, want %q", out, wantNoChange)
		}
	})
}
