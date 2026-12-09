package identity

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func commitRows(t *testing.T, s *store.Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, table := range []string{"beliefs", "edges", "intentions", "commitments", "relationships", "self_model_synthesis", "skill_proposals"} {
		var columns, rows string
		const columnList = `SELECT group_concat(printf('"%w"', name), ',' ORDER BY cid)
               FROM pragma_table_info(?)`
		err := s.QueryRowForTest(columnList, table).Scan(&columns)
		if err != nil {
			t.Fatal(err)
		}
		err = s.QueryRowForTest("SELECT json_group_array(json_array(" + columns + ") ORDER BY id) FROM " + table).Scan(&rows)
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		out[table] = rows
	}
	return out
}

func TestEveryAdvertisedCommitVariantPreservesItsMeaning(t *testing.T) {
	type args = map[string]any
	cases := []struct {
		variant     string
		input       args
		rejectField string
		rejectValue any
		row         string
	}{

		{"belief.upsert", args{"id": "b_new", "statement": "A verified claim", "evidence_refs": "x_self"},
			"evidence_refs", "missing",
			"beliefs WHERE id='b_new' AND statement='A verified claim' AND ring=3"},

		{"belief.promote", args{"id": "b_ready", "ring": 2},
			"ring", 3,
			"beliefs WHERE id='b_ready' AND ring=2"},

		{"belief.archive", args{"id": "b_self"},
			"id", 17,
			"beliefs WHERE id='b_self' AND archived=1"},

		{"belief.supersede", args{"old_id": "b_self", "new_id": "b_ready", "reason": "better evidence"},
			"new_id", 17,
			"beliefs WHERE id='b_self' AND superseded_by='b_ready'"},

		{"relationship.upsert", args{"id": "rel_contract01", "counterpart_name": "A fixture peer", "counterpart_role": "peer", "relationship_type": "peer"},
			"id", "wrong",
			"relationships WHERE id='rel_contract01' AND counterpart_name='A fixture peer' AND counterpart_role='peer'"},

		{"self_model.synthesize", args{},
			"source_entity_refs", []any{},
			"self_model_synthesis WHERE id='syn_fixture' AND synthesis_text='I am learning to trust evidence.'"},

		{"edge.create", args{"id": "edge_contract", "from_id": "x_self", "to_id": "b_self", "edge_type": "INTERPRETS"},
			"from_id", "missing",
			"edges WHERE id='edge_contract' AND from_id='x_self' AND to_id='b_self' AND edge_type='INTERPRETS'"},

		{"edge.archive", args{"id": "edge_old"},
			"id", 17,
			"edges WHERE id='edge_old' AND archived=1"},

		{"intention.create", args{"id": "i_new", "statement": "Finish the check", "why": "Requested"},
			"statement", 17,
			"intentions WHERE id='i_new' AND statement='Finish the check' AND why='Requested'"},

		{"intention.state_change", args{"id": "i_self", "state": "completed", "outcome": "served: check completed"},
			"outcome", "unfinished",
			"intentions WHERE id='i_self' AND state='completed' AND outcome='served: check completed'"},

		{"commitment.promised", args{"id": "cm_new", "description": "Report the result", "counterpart_id": "rel_self"},
			"counterpart_id", "missing",
			"commitments WHERE id='cm_new' AND counterpart_id='rel_self' AND description='Report the result'"},

		{"commitment.state_change", args{"id": "cm_old", "state": "completed", "result": "served: delivered"},
			"state", "invalid",
			"commitments WHERE id='cm_old' AND state='completed' AND result='served: delivered'"},

		{"working_style.upsert", args{"id": "style_new", "content": "Read the receipt", "evidence_refs": "x_self"},
			"evidence_refs", "missing",
			"beliefs WHERE id='style_new' AND node_type='working_style' AND statement='Read the receipt'"},

		{"skill.propose", args{"title": "Cross-check", "delta": "Read both receipts", "evidence": "Two fixture reports differed"},
			"evidence", "",
			"skill_proposals WHERE title='Cross-check' AND delta='Read both receipts' AND evidence='Two fixture reports differed'"},
	}
	props := lookupVerb("commit").Params["properties"].(map[string]any)
	advertised := slices.Clone(props["variant"].(map[string]any)["enum"].([]string))
	var covered []string
	for _, c := range cases {
		covered = append(covered, c.variant)
	}
	slices.Sort(covered)
	slices.Sort(advertised)
	if !slices.Equal(advertised, covered) {
		t.Fatalf("advertised %v; tested %v", advertised, covered)
	}

	for _, c := range cases {
		t.Run(c.variant, func(t *testing.T) {
			e, live, lg, key, _ := setupEngine(t)
			refs := selfModelSources(t, live, lg, key)
			lg.SetModelID("fixture-model")
			ctx := context.Background()
			prepare := func(verb string, input args) {
				t.Helper()
				if _, err := e.ExecuteAction(ctx, "verb", verb, input); err != nil {
					t.Fatal(err)
				}
			}
			input := maps.Clone(c.input)
			switch c.variant {
			case "belief.promote", "belief.supersede":
				prepare("commit", args{"variant": "belief.upsert", "id": "b_ready", "statement": "Careful verification matters", "evidence_refs": "exp_test_origin"})
				if c.variant == "belief.promote" {
					prepare("note", args{"content": "The first independent result", "supports": "b_ready"})
					prepare("note", args{"content": "The second independent result", "supports": "b_ready"})
				}
			case "relationship.upsert":
				if err := e.RecordConversationTurn("operator", "Yes, approved."); err != nil {
					t.Fatal(err)
				}
			case "self_model.synthesize":
				input = selfModelArgs("syn_fixture", refs)
			case "edge.archive":
				prepare("commit", args{"variant": "edge.create", "id": "edge_old", "from_id": "x_self", "to_id": "b_self", "edge_type": "INTERPRETS"})
			case "commitment.state_change":
				prepare("commit", args{"variant": "commitment.promised", "id": "cm_old", "description": "Deliver it", "counterpart_id": "rel_self"})
			}
			input["variant"] = c.variant
			expect := func(s *store.Store, n int) {
				t.Helper()
				var count int
				if err := s.QueryRowForTest("SELECT count(*) FROM " + c.row).Scan(&count); err != nil || count != n {
					t.Fatalf("wanted %d matching rows, got %d (%v)", n, count, err)
				}
			}
			expect(live, 0)
			head := lg.LastSeq()
			before := commitRows(t, live)
			bad := maps.Clone(input)
			bad[c.rejectField] = c.rejectValue
			if _, err := e.ExecuteAction(ctx, "verb", "commit", bad); err == nil {
				t.Fatalf("invalid %s accepted", c.rejectField)
			}
			if lg.LastSeq() != head || !maps.Equal(before, commitRows(t, live)) {
				t.Fatal("rejected act changed ledger or row")
			}
			if _, err := e.ExecuteAction(ctx, "verb", "commit", input); err != nil {
				t.Fatal(err)
			}
			expect(live, 1)
			state := commitRows(t, live)
			proposal := c.variant == "skill.propose"
			if proposal {
				if lg.LastSeq() != head {
					t.Fatal("store-only proposal advanced the ledger")
				}
				if before["skill_proposals"] == state["skill_proposals"] {
					t.Fatal("proposal was not saved")
				}
			} else {
				ev := lastOfType(t, lg, ledger.EventType(c.variant))
				if ev.Seq != head+1 || lg.LastSeq() != ev.Seq {
					t.Fatal("expected exactly one signed commit")
				}
				ring := 3
				switch c.variant {
				case "relationship.upsert":
					ring = 1
				case "belief.promote":
					ring = 2
				}
				var stamp struct {
					ModelID string `json:"model_id"`
				}
				mustUnmarshal(t, ev.Payload, &stamp)
				if ev.Ring != ring || stamp.ModelID != "fixture-model" {
					t.Fatalf("signed ring/model = %d/%q, want %d/fixture-model", ev.Ring, stamp.ModelID, ring)
				}
			}
			if _, err := ledger.VerifyChain(lg.Path(), key.PublicKeyBytes(), nil); err != nil {
				t.Fatal(err)
			}
			fresh, err := store.NewForTest(filepath.Join(t.TempDir(), "replay.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Close()
			if err := fresh.ReplayFromFile(lg.Path()); err != nil {
				t.Fatal(err)
			}
			if proposal {
				expect(fresh, 0)
				state["skill_proposals"] = before["skill_proposals"]
				for name, rows := range state {
					if before[name] != rows {
						t.Fatalf("store-only proposal changed %s", name)
					}
				}
			} else {
				expect(fresh, 1)
			}
			replay := commitRows(t, fresh)
			for table, want := range state {
				if replay[table] != want {
					t.Errorf("%s differs on replay: live %s, replay %s", table, want, replay[table])
				}
			}
		})
	}
}
