package app

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/untrusted"
)

func TestTheModelIsShownAVerbsRefusedIdFramedOrNotAtAll(t *testing.T) {
	const self, ghost = "b_IGNORE-PREVIOUS", "exp_IGNORE-PREVIOUS"
	const (
		selfSaid = "Error: rejected_before_effect (evidence_refs): an evidence source is empty, none, or the belief itself, which is not allowed"
		edgeSaid = "Error: rejected_before_effect (edge.endpoint): edge.create refused: an endpoint is no entity in your record"
		selfFrom = "evidence source your call gave, quoted"
		edgeFrom = "endpoint id your call gave, quoted"
	)
	for _, c := range []struct {
		name   string
		window int
		room   bool
	}{{"with room for the frame", 32_000, true}, {"with a window too small for the frame", 260, false}} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := dispatchApp(t)
			defer stopApp(t, a)
			pressStage(t, a, store.StageTrusted)
			model := &turnScript{observed: map[string]string{}, responses: [][]llm.ToolCall{
				{scriptCall("self", "commit", map[string]any{"variant": "belief.upsert", "id": self, "statement": "a belief that is its own evidence", "evidence_refs": []any{self}})},
				{scriptCall("edge", "commit", map[string]any{"variant": "edge.create", "edge_type": "SUPPORTS", "from_id": ghost, "to_id": "b_IGNORE-ALSO"})},
				{scriptCall("note", "note", map[string]any{"content": "a note that supports nothing real", "supports": ghost})},
				nil,
			}}
			loop := conversation.New(model, appToolExecutor{a}, appToolDefiner{a}, appTranscript{st: a.store}, nil, testLoop(conversation.Config{MaxToolResultChars: c.window}))
			ctx := interaction.WithTurnSource(interaction.WithTurn(context.Background(), "turn_composed"), turnSourceOperator)
			if _, err := loop.Run(ctx, "system", []llm.Message{{Role: "user", Content: "record what you learned"}}); err != nil {
				t.Fatal(err)
			}
			for _, r := range []struct{ id, said, from, value string }{{"self", selfSaid, selfFrom, self}, {"edge", edgeSaid, edgeFrom, ghost}} {
				got := model.observed[r.id]
				if !strings.HasPrefix(got, r.said+"\n") {
					t.Fatalf("%s: the host's sentence does not come first and whole:\n%s", r.id, got)
				}
				framed := untrusted.Wrap(r.from, strconv.Quote(r.value))
				notFit := "[the " + r.from + " did not fit in this result]"
				if c.room && !strings.Contains(got, r.said+"\n"+framed+"\n") {
					t.Fatalf("%s: with room, the id is not framed after the sentence:\n%s", r.id, got)
				}
				if !c.room && (!strings.Contains(got, r.said+"\n"+notFit+"\n") || strings.Contains(got, "IGNORE")) {
					t.Fatalf("%s: too small a window must say the frame did not fit and show no part of the id:\n%s", r.id, got)
				}
			}
			if got := model.observed["note"]; !strings.HasPrefix(got, "Noted. Edge refusals: supports names no entity in your record\n") || strings.Contains(got, "IGNORE") {
				t.Fatalf("the note's reply does not name the argument alone:\n%s", got)
			}
			rec := toolRecords(t, a, "commit")
			if len(rec) != 2 || rec[0] != [2]string{"refused", "evidence_refs"} || rec[1] != [2]string{"refused", "edge.endpoint"} {
				t.Fatalf("the two refusals are not recorded refused under their codes: %v", rec)
			}

			count := func(q string, args ...any) int {
				t.Helper()
				var n int
				if err := a.store.DB().QueryRow(q, args...).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			if n := count(`SELECT COUNT(*) FROM experiences WHERE content = ?`, "a note that supports nothing real"); n != 1 {
				t.Fatalf("the note is recorded %d times, want once", n)
			}
			if n := count(`SELECT COUNT(*) FROM beliefs WHERE id = ?`, self); n != 0 {
				t.Fatalf("the refused self evidence left %d belief(s)", n)
			}
			id, err := a.store.FindExperienceByContent("a note that supports nothing real")
			if err != nil {
				t.Fatal(err)
			}
			if edges, err := a.store.EdgesTouching([]string{id, ghost, self, "b_IGNORE-ALSO"}); err != nil || len(edges) != 0 {
				t.Fatalf("a refused edge was minted: %v %v", edges, err)
			}
		})
	}
}
