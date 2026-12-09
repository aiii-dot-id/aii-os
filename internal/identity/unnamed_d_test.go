package identity

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestUnnamedDCommit2BNameOnlyPreservesCharterAndSupports4A(t *testing.T) {
	e, st, lg, _ := citingEngine(t)
	ctx := context.Background()

	if err := e.RecordConversationTurn("operator", "Yes, I approve our founding charter."); err != nil {
		t.Fatal(err)
	}
	charterTurn, err := st.LatestOperatorWord()
	if err != nil || charterTurn == nil {
		t.Fatalf("charter operator word: %v %v", charterTurn, err)
	}
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_operator_01",
		"counterpart_name":  "Elena",
		"counterpart_role":  "operator",
		"trust_level":       "deep",
		"autonomy_level":    "trusted",
		"relationship_type": "founding_operator",
		"charter_text":      "Our founding charter.",
	}); err != nil {
		t.Fatalf("founding charter commit: %v", err)
	}
	charterSeq := lastOfType(t, lg, ledger.EventRelationshipUpsert).Seq

	if err := e.RecordConversationTurn("operator", "Yes, Taylor suits you well."); err != nil {
		t.Fatal(err)
	}
	nameTurn, err := st.LatestOperatorWord()
	if err != nil || nameTurn == nil {
		t.Fatalf("naming operator word: %v %v", nameTurn, err)
	}
	res, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_01",
		"identity_name": "  Taylor  ",
		"identity_name_record": map[string]any{
			"schema":  "aii.identity_name.v1",
			"name":    "Forged",
			"turn":    999,
			"excerpt": "forged words",
			"basis":   "conversation_turn",
		},
	})
	if err != nil {
		t.Fatalf("2B name-only commit refused: %v", err)
	}
	if !strings.Contains(res, "Taylor") {
		t.Errorf("commit result does not mention recorded name Taylor: %q", res)
	}

	evt := lastOfType(t, lg, ledger.EventRelationshipUpsert)
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(evt.Payload, &rawMap); err != nil {
		t.Fatal(err)
	}
	if _, hasBare := rawMap["identity_name"]; hasBare {
		t.Errorf("signed payload must not retain bare identity_name: %s", string(evt.Payload))
	}
	var signed struct {
		CharterText      string `json:"charter_text"`
		CounterpartName  string `json:"counterpart_name"`
		TrustLevel       string `json:"trust_level"`
		AutonomyLevel    string `json:"autonomy_level"`
		OperatorApproval string `json:"operator_approval_excerpt"`
		ApprovalTurn     uint64 `json:"operator_approval_turn"`
		ApprovalBasis    string `json:"approval_basis"`
		NameRecord       struct {
			Schema  string `json:"schema"`
			Name    string `json:"name"`
			Turn    uint64 `json:"turn"`
			Excerpt string `json:"excerpt"`
			Basis   string `json:"basis"`
		} `json:"identity_name_record"`
	}
	if err := json.Unmarshal(evt.Payload, &signed); err != nil {
		t.Fatal(err)
	}
	if signed.CharterText != "" {
		t.Errorf("2B name-only signed event wrote non-empty charter_text: %q", signed.CharterText)
	}
	if signed.CounterpartName != "Elena" || signed.TrustLevel != "deep" || signed.AutonomyLevel != "trusted" {
		t.Errorf("2B name-only event did not carry held relationship fields verbatim: %+v", signed)
	}
	if signed.NameRecord.Schema != "aii.identity_name.v1" || signed.NameRecord.Name != "Taylor" ||
		signed.NameRecord.Turn != nameTurn.TurnSeq || signed.NameRecord.Turn != signed.ApprovalTurn ||
		signed.NameRecord.Excerpt != nameTurn.Content || signed.NameRecord.Excerpt != signed.OperatorApproval ||
		signed.NameRecord.Basis != "conversation_turn" {
		t.Errorf("identity_name_record mismatch vs outer signed fields: %+v (want turn=%d excerpt=%q)", signed, nameTurn.TurnSeq, nameTurn.Content)
	}

	rel, err := st.CurrentOperatorRelationship()
	if err != nil || rel == nil {
		t.Fatalf("CurrentOperatorRelationship: %v %v", rel, err)
	}
	if rel.CounterpartName != "Elena" || rel.TrustLevel != "deep" || rel.AutonomyLevel != "trusted" || rel.CharterText != "Our founding charter." {
		t.Errorf("2B commit altered relationship projection: %+v", rel)
	}
	ca, err := st.CharterApproval(rel)
	if err != nil {
		t.Fatalf("CharterApproval: %v", err)
	}
	if ca.Seq != charterSeq || ca.Turn != charterTurn.TurnSeq || ca.Excerpt != charterTurn.Content {
		t.Errorf("CharterApproval changed after 2B naming: got %+v, want seq=%d turn=%d", ca, charterSeq, charterTurn.TurnSeq)
	}

	msgs, err := st.UndeliveredMessages()
	if err != nil {
		t.Fatal(err)
	}
	foundNotice := false
	for _, m := range msgs {
		if strings.Contains(m.Content, "[ring 1]") && strings.Contains(m.Content, "Taylor") {
			foundNotice = true
			break
		}
	}
	if !foundNotice {
		t.Errorf("expected [ring 1] outbox notice mentioning Taylor; got %d messages", len(msgs))
	}

	if got, ok := st.IdentityName(); !ok || got != "Taylor" {
		t.Fatalf("Store.IdentityName after 2B naming: got (%q, %v), want (\"Taylor\", true)", got, ok)
	}

	longReply := "Yes, Sable is your name now — " + strings.Repeat("affirmed ", 40)
	if err := e.RecordConversationTurn("operator", longReply); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_01",
		"identity_name": "Sable",
	}); err != nil {
		t.Fatalf("4A rename with long operator turn refused: %v", err)
	}
	if got, ok := st.IdentityName(); !ok || got != "Sable" {
		t.Fatalf("Store.IdentityName after 4A long-turn rename: got (%q, %v), want (\"Sable\", true)", got, ok)
	}
	evt2 := lastOfType(t, lg, ledger.EventRelationshipUpsert)
	var signed2 struct {
		OperatorApproval string `json:"operator_approval_excerpt"`
		NameRecord       struct {
			Excerpt string `json:"excerpt"`
		} `json:"identity_name_record"`
	}
	if err := json.Unmarshal(evt2.Payload, &signed2); err != nil {
		t.Fatal(err)
	}
	if signed2.NameRecord.Excerpt != signed2.OperatorApproval || signed2.NameRecord.Excerpt != longReply {
		t.Errorf("long-turn outer vs envelope excerpt diverged: outer=%d runes env=%d runes", len(signed2.OperatorApproval), len(signed2.NameRecord.Excerpt))
	}
}

func TestUnnamedDCommitIdentityNameRefusalsAndSuccession(t *testing.T) {
	ctx := context.Background()

	t.Run("refused without operator turn", func(t *testing.T) {
		e, _, lg, _ := citingEngine(t)
		before := lg.LastSeq()
		if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
			"variant":          "relationship.upsert",
			"id":               "rel_operator_01",
			"counterpart_name": "Elena",
			"counterpart_role": "operator",
			"charter_text":     "Charter.",
			"identity_name":    "Taylor",
		}); err == nil {
			t.Fatal("naming commit without operator turn must be refused")
		}
		if lg.LastSeq() != before {
			t.Fatalf("refused commit appended to ledger")
		}
	})

	e, st, lg, _ := citingEngine(t)
	if err := e.RecordConversationTurn("operator", "Yes, charter and naming approved."); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_operator_01",
		"counterpart_name":  "Elena",
		"counterpart_role":  "operator",
		"trust_level":       "deep",
		"autonomy_level":    "trusted",
		"relationship_type": "founding_operator",
		"charter_text":      "Charter.",
		"identity_name":     "Taylor",
	}); err != nil {
		t.Fatalf("founding charter+name commit failed: %v", err)
	}
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_peer_0001",
		"counterpart_name":  "Casey",
		"counterpart_role":  "peer",
		"relationship_type": "peer",
	}); err != nil {
		t.Fatalf("peer relationship setup failed: %v", err)
	}

	badNames := []struct {
		label string
		val   any
	}{
		{"empty", ""},
		{"blank", "   \t "},
		{"Unnamed exact", "Unnamed"},
		{"unnamed lower", "unnamed"},
		{"UNNAMED upper", "UNNAMED"},
		{"control NUL", "Bad\x00Name"},
		{"newline", "Line1\nLine2"},
		{"bidi override", "Bad\u202eName"},
		{"over 64 runes", strings.Repeat("a", 65)},
		{"non-string int", 42},
		{"non-string nil", nil},
	}
	for _, tc := range badNames {
		before := lg.LastSeq()
		if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
			"variant":       "relationship.upsert",
			"id":            "rel_operator_01",
			"identity_name": tc.val,
		}); err == nil {
			t.Errorf("invalid identity_name (%s) was not refused", tc.label)
		}
		if lg.LastSeq() != before {
			t.Errorf("invalid identity_name (%s) appended to ledger", tc.label)
		}
	}

	for _, mut := range []map[string]any{
		{"counterpart_name": "Other"},
		{"trust_level": "building"},
		{"autonomy_level": "supervised"},
		{"relationship_type": "operator"},
		{"counterpart_role": "peer"},
		{"supersedes": "rel_operator_00"},
	} {
		args := map[string]any{
			"variant":       "relationship.upsert",
			"id":            "rel_operator_01",
			"identity_name": "Sable",
		}
		for k, v := range mut {
			args[k] = v
		}
		before := lg.LastSeq()
		if _, err := e.ExecuteAction(ctx, "verb", "commit", args); err == nil {
			t.Errorf("2B charter-less commit silently allowed mutation %v", mut)
		}
		if lg.LastSeq() != before {
			t.Errorf("refused 2B mutation %v appended to ledger", mut)
		}
	}

	for _, roleArg := range []any{"peer", "", "operator"} {
		args := map[string]any{
			"variant":          "relationship.upsert",
			"id":               "rel_peer_0001",
			"counterpart_name": "Casey",
			"charter_text":     "Peer note.",
			"identity_name":    "PeerName",
		}
		if roleArg != "" {
			args["counterpart_role"] = roleArg
		}
		before := lg.LastSeq()
		if _, err := e.ExecuteAction(ctx, "verb", "commit", args); err == nil {
			t.Errorf("held peer relationship with role=%v accepted identity_name", roleArg)
		}
		if lg.LastSeq() != before {
			t.Errorf("held peer refusal appended to ledger")
		}
	}

	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_operator_02",
		"supersedes":        "rel_operator_01",
		"counterpart_name":  "Nora",
		"counterpart_role":  "operator",
		"relationship_type": "operator",
		"charter_text":      "Successor charter.",
	}); err != nil {
		t.Fatalf("operator succession failed: %v", err)
	}
	if got, ok := st.IdentityName(); !ok || got != "Taylor" {
		t.Fatalf("succession omitting identity_name: got (%q, %v), want (\"Taylor\", true)", got, ok)
	}
	before := lg.LastSeq()
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_01",
		"identity_name": "Ghost",
	}); err == nil {
		t.Errorf("naming on superseded operator relationship rel_operator_01 was not refused")
	}
	if lg.LastSeq() != before {
		t.Errorf("superseded operator naming appended to ledger")
	}
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_02",
		"identity_name": "Sable",
	}); err != nil {
		t.Fatalf("naming on active successor rel_operator_02 failed: %v", err)
	}
	if got, ok := st.IdentityName(); !ok || got != "Sable" {
		t.Fatalf("after successor naming: got (%q, %v), want (\"Sable\", true)", got, ok)
	}
}

func TestUnnamedDCommitSchemaAdvertisesIdentityName(t *testing.T) {
	var props map[string]any
	for _, v := range verbRegistry {
		if v.Name == "commit" {
			props, _ = v.Params["properties"].(map[string]any)
		}
	}
	raw, ok := props["identity_name"].(map[string]any)
	if !ok {
		t.Fatalf("commit schema does not advertise identity_name")
	}
	if raw["type"] != "string" {
		t.Errorf("identity_name schema type = %v, want string", raw["type"])
	}
	desc, _ := raw["description"].(string)
	if strings.TrimSpace(desc) == "" || !strings.Contains(strings.ToLower(desc), "operator") {
		t.Errorf("identity_name schema description must name operator turn citation: %q", desc)
	}
}

func TestUnnamedDCommit2BWhitespaceCharterAndUnapprovedAutonomyPreserved(t *testing.T) {
	e, st, lg, kp := citingEngine(t)
	ctx := context.Background()

	if err := e.RecordConversationTurn("operator", "Yes, I approve our founding charter."); err != nil {
		t.Fatal(err)
	}
	charterTurn, err := st.LatestOperatorWord()
	if err != nil || charterTurn == nil {
		t.Fatalf("charter operator word: %v %v", charterTurn, err)
	}
	const wantCharter = "Our founding charter — exact bytes."
	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_operator_01",
		"counterpart_name":  "Elena",
		"counterpart_role":  "operator",
		"trust_level":       "deep",
		"autonomy_level":    "trusted",
		"relationship_type": "founding_operator",
		"charter_text":      wantCharter,
	}); err != nil {
		t.Fatalf("founding charter commit: %v", err)
	}
	charterSeq := lastOfType(t, lg, ledger.EventRelationshipUpsert).Seq

	beforeRel, err := st.CurrentOperatorRelationship()
	if err != nil || beforeRel == nil {
		t.Fatalf("before CurrentOperatorRelationship: %v %v", beforeRel, err)
	}
	if beforeRel.ApprovalDigest != "" || beforeRel.ApprovedLevel != "" {
		t.Fatalf("expected unapproved held relationship before naming, got digest=%q level=%q", beforeRel.ApprovalDigest, beforeRel.ApprovedLevel)
	}

	pressDigest := store.AutonomyApprovalDigest("rel_operator_01", "trusted")
	if _, err := st.RecordOperatorPress(ctx, "Elena", "trusted", pressDigest); err != nil {
		t.Fatalf("RecordOperatorPress: %v", err)
	}
	if err := e.RecordConversationTurn("operator", "Yes, let us call you Sable."); err != nil {
		t.Fatal(err)
	}

	if _, err := e.ExecuteAction(ctx, "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_01",
		"charter_text":  "   \t\n  ",
		"identity_name": "Sable",
	}); err != nil {
		t.Fatalf("2B naming commit with whitespace charter refused: %v", err)
	}

	evt := lastOfType(t, lg, ledger.EventRelationshipUpsert)
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(evt.Payload, &rawMap); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"charter_text", "approval_digest", "approval_press_turn"} {
		if _, present := rawMap[forbidden]; present {
			t.Errorf("2B name-only signed payload must not carry %s: %s", forbidden, string(evt.Payload))
		}
	}

	checkState := func(label string, checkStore *store.Store) {
		t.Helper()
		rel, err := checkStore.CurrentOperatorRelationship()
		if err != nil || rel == nil {
			t.Fatalf("%s: CurrentOperatorRelationship: %v %v", label, rel, err)
		}
		if rel.CharterText != wantCharter {
			t.Errorf("%s: CharterText = %q, want %q", label, rel.CharterText, wantCharter)
		}
		if rel.AutonomyLevel != "trusted" {
			t.Errorf("%s: AutonomyLevel = %q, want trusted", label, rel.AutonomyLevel)
		}
		if rel.ApprovalDigest != "" || rel.ApprovedLevel != "" {
			t.Errorf("%s: 2B naming commit stamped autonomy approval: digest=%q approved_level=%q, want both empty", label, rel.ApprovalDigest, rel.ApprovedLevel)
		}
		ca, err := checkStore.CharterApproval(rel)
		if err != nil {
			t.Fatalf("%s: CharterApproval: %v", label, err)
		}
		if ca.Seq != charterSeq || ca.Turn != charterTurn.TurnSeq || ca.Excerpt != charterTurn.Content {
			t.Errorf("%s: CharterApproval = %+v, want seq=%d turn=%d excerpt=%q", label, ca, charterSeq, charterTurn.TurnSeq, charterTurn.Content)
		}
		name, ok := checkStore.IdentityName()
		if !ok || name != "Sable" {
			t.Errorf("%s: IdentityName = (%q, %v), want (Sable, true)", label, name, ok)
		}
	}

	checkState("live", st)

	replayed, err := store.New(filepath.Join(t.TempDir(), "replayed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer replayed.Close()
	if _, err := ledger.VerifyChainVisiting(lg.Path(), kp.PublicKey, nil, func(ev *ledger.Event) error {
		return replayed.Materialize(ev)
	}); err != nil {
		t.Fatalf("replay ledger: %v", err)
	}
	checkState("replayed", replayed)
}
