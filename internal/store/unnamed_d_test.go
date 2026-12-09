package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func unnamedDAppendAndMaterialize(t *testing.T, lg *ledger.Ledger, st *Store, kp *crypto.KeyPair, typ ledger.EventType, ring int, payload any) *ledger.Event {
	t.Helper()
	evt, err := lg.Append(typ, ring, payload, kp)
	if err != nil {
		t.Fatalf("append %s: %v", typ, err)
	}
	if err := st.Materialize(evt); err != nil {
		t.Fatalf("materialize %s seq %d: %v", typ, evt.Seq, err)
	}
	return evt
}

func unnamedDNewRig(t *testing.T, birthName string) (*Store, *ledger.Ledger, *crypto.KeyPair, string) {
	t.Helper()
	dir := t.TempDir()
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(dir, "ledger.jsonl")
	lg, err := ledger.New(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := NewForTest(filepath.Join(dir, "aii.db"))
	if err != nil {
		lg.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { lg.Close(); st.Close() })
	unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRing0Genesis, 0, map[string]any{
		"name":        birthName,
		"fingerprint": kp.Fingerprint(),
	})
	return st, lg, kp, ledgerPath
}

func unnamedDNameEnv(name string, turn uint64, excerpt string) map[string]any {
	return map[string]any{
		"schema":  "aii.identity_name.v1",
		"name":    name,
		"turn":    turn,
		"excerpt": excerpt,
		"basis":   "conversation_turn",
	}
}

func unnamedDOpUpsert(id, counterpart, charter string, turn uint64, excerpt string, env any) map[string]any {
	m := map[string]any{
		"id":                        id,
		"counterpart_name":          counterpart,
		"counterpart_role":          "operator",
		"trust_level":               "deep",
		"autonomy_level":            "trusted",
		"relationship_type":         "founding_operator",
		"operator_approval_excerpt": excerpt,
		"operator_approval_turn":    turn,
		"approval_basis":            "conversation_turn",
	}
	if charter != "" {
		m["charter_text"] = charter
	}
	if env != nil {
		m["identity_name_record"] = env
	}
	return m
}

func TestUnnamedDStoreIdentityNameSupersessionAnd4A(t *testing.T) {
	t.Run("unnamed birth then Ring 1 name then 4A rename then charter edit", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Unnamed")
		if got, ok := st.IdentityName(); !ok || got != "" {
			t.Fatalf("initial unnamed birth: got (%q, %v), want (\"\", true)", got, ok)
		}
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Our charter.", 1, "Charter approved.", nil))
		if got, ok := st.IdentityName(); !ok || got != "" {
			t.Fatalf("after charter without name: got (%q, %v), want (\"\", true)", got, ok)
		}
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "", 2, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", 2, "Yes, Taylor suits you.")))
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("after Ring 1 naming: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "", 3, "Sable is even better.", unnamedDNameEnv("Sable", 3, "Sable is even better.")))
		if got, ok := st.IdentityName(); !ok || got != "Sable" {
			t.Fatalf("after 4A rename: got (%q, %v), want (\"Sable\", true)", got, ok)
		}
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Updated charter.", 4, "Updated charter approved.", nil))
		if got, ok := st.IdentityName(); !ok || got != "Sable" {
			t.Fatalf("after charter edit omitting name: got (%q, %v), want (\"Sable\", true)", got, ok)
		}
	})

	t.Run("Ring 1 name supersedes historical birth name", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Mira")
		if got, ok := st.IdentityName(); !ok || got != "Mira" {
			t.Fatalf("initial birth name: got (%q, %v), want (\"Mira\", true)", got, ok)
		}
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Our charter.", 1, "Yes, Taylor.", unnamedDNameEnv("Taylor", 1, "Yes, Taylor.")))
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("Ring 1 over birth name: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}
	})
}

func TestUnnamedDStoreCitationAgreementAndConflictUnread(t *testing.T) {
	t.Run("matching positive including long verbatim excerpt", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Unnamed")
		longWords := "Yes, Taylor suits you — " + strings.Repeat("agreed ", 45)
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Our charter.", 7, longWords, unnamedDNameEnv("Taylor", 7, longWords)))
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("matching long citation: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}
	})

	t.Run("conflicting turn is unread", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Mira")
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Our charter.", 7, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", 8, "Yes, Taylor suits you.")))
		if got, ok := st.IdentityName(); ok || got != "" {
			t.Fatalf("conflicting turn: got (%q, %v), want (\"\", false) [unread]", got, ok)
		}
	})

	t.Run("conflicting excerpt is unread", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Mira")
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Our charter.", 7, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", 7, "Some other operator words.")))
		if got, ok := st.IdentityName(); ok || got != "" {
			t.Fatalf("conflicting excerpt: got (%q, %v), want (\"\", false) [unread]", got, ok)
		}
	})

	t.Run("ValidateEvent refuses disagreeing citation, malformed envelope, peer, and superseded operator", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Unnamed")
		turn1, err := st.AddConversationTurnSeq("operator", "Charter approved.")
		if err != nil {
			t.Fatal(err)
		}
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Charter.", turn1, "Charter approved.", nil))
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, map[string]any{
			"id":                "rel_peer_0001",
			"counterpart_name":  "Casey",
			"counterpart_role":  "peer",
			"relationship_type": "peer",
		})

		turn2, err := st.AddConversationTurnSeq("operator", "Yes, Taylor suits you.")
		if err != nil {
			t.Fatal(err)
		}
		marshal := func(v any) []byte {
			t.Helper()
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}

		good := unnamedDOpUpsert("rel_operator_01", "Elena", "", turn2, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", turn2, "Yes, Taylor suits you."))
		if err := st.ValidateEvent(ledger.EventRelationshipUpsert, 1, marshal(good)); err != nil {
			t.Fatalf("valid identity_name_record refused by ValidateEvent: %v", err)
		}

		badTurn := unnamedDOpUpsert("rel_operator_01", "Elena", "", turn2, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", turn2+1, "Yes, Taylor suits you."))
		if err := st.ValidateEvent(ledger.EventRelationshipUpsert, 1, marshal(badTurn)); err == nil {
			t.Errorf("ValidateEvent accepted disagreeing envelope turn")
		}

		badExcerpt := unnamedDOpUpsert("rel_operator_01", "Elena", "", turn2, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", turn2, "Different words."))
		if err := st.ValidateEvent(ledger.EventRelationshipUpsert, 1, marshal(badExcerpt)); err == nil {
			t.Errorf("ValidateEvent accepted disagreeing envelope excerpt")
		}

		badName := unnamedDOpUpsert("rel_operator_01", "Elena", "", turn2, "Yes, Taylor suits you.", unnamedDNameEnv("Unnamed", turn2, "Yes, Taylor suits you."))
		if err := st.ValidateEvent(ledger.EventRelationshipUpsert, 1, marshal(badName)); err == nil {
			t.Errorf("ValidateEvent accepted Unnamed in identity_name_record")
		}

		heldPeer := unnamedDOpUpsert("rel_peer_0001", "Casey", "", turn2, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", turn2, "Yes, Taylor suits you."))
		if err := st.ValidateEvent(ledger.EventRelationshipUpsert, 1, marshal(heldPeer)); err == nil {
			t.Errorf("ValidateEvent accepted identity_name_record on held peer relationship")
		}

		succ := unnamedDOpUpsert("rel_operator_02", "Elena", "New charter.", turn2, "Yes, Taylor suits you.", nil)
		succ["supersedes"] = "rel_operator_01"
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, succ)
		superseded := unnamedDOpUpsert("rel_operator_01", "Elena", "", turn2, "Yes, Taylor suits you.", unnamedDNameEnv("Ghost", turn2, "Yes, Taylor suits you."))
		if err := st.ValidateEvent(ledger.EventRelationshipUpsert, 1, marshal(superseded)); err == nil {
			t.Errorf("ValidateEvent accepted identity_name_record on superseded operator relationship")
		}
	})
}

func TestUnnamedDStoreHeldRoleActiveSuccessionAndPreR246(t *testing.T) {
	t.Run("held peer ignored across all 3 role inputs and held operator governed across all 3", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Mira")

		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Charter.", 1, "Taylor.", unnamedDNameEnv("Taylor", 1, "Taylor.")))
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, map[string]any{
			"id":                "rel_peer_0001",
			"counterpart_name":  "Casey",
			"counterpart_role":  "peer",
			"relationship_type": "peer",
		})

		peerLiteral := unnamedDOpUpsert("rel_peer_0001", "Casey", "", 2, "Peer literal.", unnamedDNameEnv("FakePeerLiteral", 2, "Peer literal."))
		peerLiteral["counterpart_role"] = "peer"
		peerLiteral["relationship_type"] = "peer"
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, peerLiteral)
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("held peer with literal role=peer after Taylor: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}

		insertMirror := func(payload map[string]any) {
			t.Helper()
			evt, err := lg.Append(ledger.EventRelationshipUpsert, 1, payload, kp)
			if err != nil {
				t.Fatalf("append mirror event: %v", err)
			}
			if _, err := st.db.Exec(
				`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, ?, ?, ?, ?, ?, '')`,
				evt.Seq, evt.Prev, evt.Timestamp, string(evt.Type), evt.Ring, string(evt.Payload),
			); err != nil {
				t.Fatalf("insert ledger mirror row seq %d: %v", evt.Seq, err)
			}
		}
		peerOmitted := unnamedDOpUpsert("rel_peer_0001", "Casey", "", 3, "Peer omitted.", unnamedDNameEnv("FakePeerOmitted", 3, "Peer omitted."))
		delete(peerOmitted, "counterpart_role")
		insertMirror(peerOmitted)
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("held peer with omitted role after Taylor: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}

		peerContrary := unnamedDOpUpsert("rel_peer_0001", "Casey", "", 4, "Peer contrary op.", unnamedDNameEnv("FakePeerOperator", 4, "Peer contrary op."))
		peerContrary["counterpart_role"] = "operator"
		insertMirror(peerContrary)
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("held peer with contrary role=operator after Taylor: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}

		opWithPeerPayload := unnamedDOpUpsert("rel_operator_01", "Elena", "", 5, "Alder.", unnamedDNameEnv("Alder", 5, "Alder."))
		opWithPeerPayload["counterpart_role"] = "peer"
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, opWithPeerPayload)
		if got, ok := st.IdentityName(); !ok || got != "Alder" {
			t.Fatalf("held operator with contrary role=peer: got (%q, %v), want (\"Alder\", true)", got, ok)
		}
		opWithOmittedRole := unnamedDOpUpsert("rel_operator_01", "Elena", "", 6, "Sable.", unnamedDNameEnv("Sable", 6, "Sable."))
		delete(opWithOmittedRole, "counterpart_role")
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, opWithOmittedRole)
		if got, ok := st.IdentityName(); !ok || got != "Sable" {
			t.Fatalf("held operator with omitted role: got (%q, %v), want (\"Sable\", true)", got, ok)
		}
	})

	t.Run("succession former vs current operator relationship", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Unnamed")
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Charter 1.", 1, "Taylor.", unnamedDNameEnv("Taylor", 1, "Taylor.")))
		succ := unnamedDOpUpsert("rel_operator_02", "Nora", "Charter 2.", 2, "Successor charter.", nil)
		succ["supersedes"] = "rel_operator_01"
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, succ)
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("succession omitting name: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}

		ghostEvt, err := lg.Append(ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "", 3, "Ghost.", unnamedDNameEnv("Ghost", 3, "Ghost.")), kp)
		if err != nil {
			t.Fatalf("append ghost event: %v", err)
		}
		if err := st.Materialize(ghostEvt); err == nil {
			t.Fatalf("materialize accepted post-succession upsert on superseded rel_operator_01")
		}
		if _, err := st.db.Exec(
			`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, ?, ?, ?, ?, ?, '')`,
			ghostEvt.Seq, ghostEvt.Prev, ghostEvt.Timestamp, string(ghostEvt.Type), ghostEvt.Ring, string(ghostEvt.Payload),
		); err != nil {
			t.Fatalf("insert historical mirror row seq %d: %v", ghostEvt.Seq, err)
		}
		if got, ok := st.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("naming on superseded rel_operator_01: got (%q, %v), want (\"Taylor\", true)", got, ok)
		}

		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_02", "Nora", "", 4, "Sable.", unnamedDNameEnv("Sable", 4, "Sable.")))
		if got, ok := st.IdentityName(); !ok || got != "Sable" {
			t.Fatalf("naming on active rel_operator_02: got (%q, %v), want (\"Sable\", true)", got, ok)
		}
	})

	t.Run("older historical fields ignored cleanly", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Mira")
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Charter.", 1, "Approved.", nil))
		for i, extra := range []map[string]any{
			{"identity_name": "OldGuess"},
			{"identity_name": nil},
			{"identity_name": 123},
			{"identity_name_record": nil},
			{"identity_name_record": 123},
			{"identity_name_record": map[string]any{"other": 1}},
			{"identity_name_record": map[string]any{"schema": "other.v0", "name": "Ignored"}},
		} {
			p := unnamedDOpUpsert("rel_operator_01", "Elena", "", uint64(i+2), "Historical.", nil)
			for k, v := range extra {
				p[k] = v
			}
			unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1, p)
		}
		if got, ok := st.IdentityName(); !ok || got != "Mira" {
			t.Fatalf("older extra fields altered name or unread: got (%q, %v), want (\"Mira\", true)", got, ok)
		}
	})

	t.Run("malformed v1 before later valid v1 latches unread", func(t *testing.T) {
		st, lg, kp, _ := unnamedDNewRig(t, "Mira")
		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "Charter.", 1, "Approved.", nil))

		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "", 2, "Bad.", unnamedDNameEnv("Bad\u202eName", 2, "Bad.")))

		unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
			unnamedDOpUpsert("rel_operator_01", "Elena", "", 3, "Taylor.", unnamedDNameEnv("Taylor", 3, "Taylor.")))
		if got, ok := st.IdentityName(); ok || got != "" {
			t.Fatalf("malformed v1 before later valid v1: got (%q, %v), want (\"\", false) [unread]", got, ok)
		}
	})
}

func TestUnnamedDStore2BPreservesCharterApprovalAndOrdinaryUpdatesUnchanged(t *testing.T) {
	st, lg, kp, ledgerPath := unnamedDNewRig(t, "Unnamed")
	charterEvt := unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
		unnamedDOpUpsert("rel_operator_01", "Elena", "Our founding charter.", 3, "Yes, I approve this charter.", nil))

	unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
		unnamedDOpUpsert("rel_operator_01", "Elena", "", 9, "Yes, Taylor suits you.", unnamedDNameEnv("Taylor", 9, "Yes, Taylor suits you.")))

	check2B := func(label string, s *Store) {
		t.Helper()
		rel, err := s.CurrentOperatorRelationship()
		if err != nil || rel == nil {
			t.Fatalf("%s: CurrentOperatorRelationship: %v %v", label, rel, err)
		}
		if rel.CounterpartName != "Elena" || rel.TrustLevel != "deep" || rel.AutonomyLevel != "trusted" || rel.CharterText != "Our founding charter." {
			t.Fatalf("%s: 2B naming altered relationship fields: %+v", label, rel)
		}
		ca, err := s.CharterApproval(rel)
		if err != nil {
			t.Fatalf("%s: CharterApproval: %v", label, err)
		}
		if ca.Seq != charterEvt.Seq || ca.Turn != 3 || ca.Excerpt != "Yes, I approve this charter." {
			t.Fatalf("%s: CharterApproval displaced by 2B naming: got %+v, want seq=%d turn=3", label, ca, charterEvt.Seq)
		}
		var rawApproval string
		if err := s.db.QueryRow(`SELECT operator_approval FROM relationships WHERE id = ?`, "rel_operator_01").Scan(&rawApproval); err != nil {
			t.Fatalf("%s: query operator_approval: %v", label, err)
		}
		if rawApproval != "Yes, I approve this charter." {
			t.Fatalf("%s: raw relationships.operator_approval = %q, want preserved %q", label, rawApproval, "Yes, I approve this charter.")
		}
		if got, ok := s.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("%s: IdentityName = (%q, %v), want (\"Taylor\", true)", label, got, ok)
		}
	}

	check2B("live", st)

	rebuilt, err := NewForTest(filepath.Join(t.TempDir(), "rebuilt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer rebuilt.Close()
	if err := rebuilt.ReplayFromFile(ledgerPath); err != nil {
		t.Fatalf("replay into fresh DB: %v", err)
	}
	check2B("rebuilt", rebuilt)

	unnamedDAppendAndMaterialize(t, lg, st, kp, ledger.EventRelationshipUpsert, 1,
		unnamedDOpUpsert("rel_operator_01", "Elena", "", 12, "Ordinary charter-less update.", nil))
	checkAfterOrdinary := func(label string, s *Store) (string, uint64, uint64, string) {
		t.Helper()
		var raw string
		if err := s.db.QueryRow(`SELECT operator_approval FROM relationships WHERE id = ?`, "rel_operator_01").Scan(&raw); err != nil {
			t.Fatalf("%s: query raw operator_approval: %v", label, err)
		}
		if raw != "Ordinary charter-less update." {
			t.Fatalf("%s: ordinary charter-less update raw operator_approval = %q, want %q", label, raw, "Ordinary charter-less update.")
		}
		rel, err := s.CurrentOperatorRelationship()
		if err != nil {
			t.Fatalf("%s: CurrentOperatorRelationship: %v", label, err)
		}
		ca, err := s.CharterApproval(rel)
		if err != nil || ca.Seq != charterEvt.Seq || ca.Turn != 3 || ca.Excerpt != "Yes, I approve this charter." {
			t.Fatalf("%s: CharterApproval after ordinary update: %+v %v", label, ca, err)
		}
		if got, ok := s.IdentityName(); !ok || got != "Taylor" {
			t.Fatalf("%s: IdentityName after ordinary update = (%q, %v), want (\"Taylor\", true)", label, got, ok)
		}
		return raw, ca.Seq, ca.Turn, ca.Excerpt
	}
	liveRaw, liveSeq, liveTurn, liveExc := checkAfterOrdinary("live-after-ordinary", st)

	rebuiltAfterOrd, err := NewForTest(filepath.Join(t.TempDir(), "rebuilt-after-ordinary.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer rebuiltAfterOrd.Close()
	if err := rebuiltAfterOrd.ReplayFromFile(ledgerPath); err != nil {
		t.Fatalf("replay after ordinary update: %v", err)
	}
	rebuiltRaw, rebuiltSeq, rebuiltTurn, rebuiltExc := checkAfterOrdinary("rebuilt-after-ordinary", rebuiltAfterOrd)
	if rebuiltRaw != liveRaw || rebuiltSeq != liveSeq || rebuiltTurn != liveTurn || rebuiltExc != liveExc {
		t.Fatalf("live vs rebuilt mismatch after ordinary update: raw (%q vs %q), CA ((%d,%d,%q) vs (%d,%d,%q))",
			liveRaw, rebuiltRaw, liveSeq, liveTurn, liveExc, rebuiltSeq, rebuiltTurn, rebuiltExc)
	}
}
