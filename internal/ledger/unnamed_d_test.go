package ledger

import (
	"errors"
	"testing"
)

func TestUnnamedDAdmitPayloadMembersAcceptsVersionedEnvelopeAndRefusesBare(t *testing.T) {
	valid := []byte(`{
		"variant":"relationship.upsert",
		"id":"rel_operator_01",
		"ring":1,
		"model_id":"test-model",
		"counterpart_name":"Elena",
		"counterpart_role":"operator",
		"trust_level":"deep",
		"autonomy_level":"trusted",
		"relationship_type":"founding_operator",
		"operator_approval_excerpt":"Yes, Taylor suits you.",
		"operator_approval_turn":7,
		"approval_basis":"conversation_turn",
		"identity_name_record":{
			"schema":"aii.identity_name.v1",
			"name":"Taylor",
			"turn":7,
			"excerpt":"Yes, Taylor suits you.",
			"basis":"conversation_turn"
		}
	}`)
	if err := AdmitPayloadMembers(EventRelationshipUpsert, valid); err != nil {
		t.Fatalf("valid identity_name_record refused at admission: %v", err)
	}
	for _, path := range [][]string{
		{"identity_name_record"},
		{"identity_name_record", "schema"},
		{"identity_name_record", "name"},
		{"identity_name_record", "turn"},
		{"identity_name_record", "excerpt"},
		{"identity_name_record", "basis"},
	} {
		if !DeclaresMember(EventRelationshipUpsert, path) {
			t.Errorf("DeclaresMember(%s, %v) = false, want true", EventRelationshipUpsert, path)
		}
	}

	if DeclaresMember(EventRelationshipUpsert, []string{"identity_name"}) {
		t.Errorf("DeclaresMember(%s, [identity_name]) = true, want false (bare member must stay undeclared)", EventRelationshipUpsert)
	}
	bare := []byte(`{
		"variant":"relationship.upsert",
		"id":"rel_operator_01",
		"ring":1,
		"counterpart_role":"operator",
		"identity_name":"Taylor"
	}`)
	var undeclared *UndeclaredMemberError
	if err := AdmitPayloadMembers(EventRelationshipUpsert, bare); !errors.As(err, &undeclared) || undeclared.Member != "identity_name" {
		t.Fatalf("bare identity_name must fail with UndeclaredMemberError, got: %v", err)
	}

	extraNested := []byte(`{
		"variant":"relationship.upsert",
		"id":"rel_operator_01",
		"ring":1,
		"counterpart_role":"operator",
		"identity_name_record":{
			"schema":"aii.identity_name.v1",
			"name":"Taylor",
			"turn":7,
			"excerpt":"Yes, Taylor suits you.",
			"basis":"conversation_turn",
			"extra":"nope"
		}
	}`)
	undeclared = nil
	if err := AdmitPayloadMembers(EventRelationshipUpsert, extraNested); !errors.As(err, &undeclared) || undeclared.Path != "identity_name_record" || undeclared.Member != "extra" {
		t.Fatalf("undeclared nested member in identity_name_record must fail with UndeclaredMemberError, got: %v", err)
	}
}
