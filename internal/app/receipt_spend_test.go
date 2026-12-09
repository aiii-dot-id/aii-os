package app

import (
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
)

func TestAWorkReceiptKeepsTheSpendOfAnInterruptedTurn(t *testing.T) {
	a, _ := dispatchApp(t)
	t.Cleanup(func() { stopApp(t, a) })
	const id = "fixture-interrupted"
	ctx := interaction.WithTurnSource(interaction.WithTurn(t.Context(), id), "chat")
	a.recordInterruptedTurnContext(ctx, conversation.Result{
		Usage:       conversation.TurnUsage{Calls: 2, TotalTokens: 17, PromptTokens: 15, CompletionTokens: 2, Silent: 1},
		Interrupted: "operator cancelled",
	}, "")
	h := &dashboard.WSHandler{}
	a.wireInteractionHooks(h)
	identity := a.keyPair.Fingerprint()
	transient, _, _ := a.engine.TransientInteractions()
	for source, inc := range map[string]string{"recorded": a.store.InteractionIncarnation(), "transient": transient} {
		got, matches, err := h.ReceiptSpend(ctx, identity, source, inc, []string{id, "missing"})
		value := got[id]
		if err != nil || !matches || len(got) != 1 || value.Tokens == nil || *value.Tokens != 17 || value.Complete {
			t.Fatalf("%s interrupted turn: %+v, matches=%v, err=%v", source, got, matches, err)
		}
		for _, stale := range [][2]string{{"retired", inc}, {identity, "retired"}} {
			if old, matches, err := h.ReceiptSpend(ctx, stale[0], source, stale[1], []string{id}); err != nil || matches || len(old) != 0 {
				t.Fatalf("%s retired history returned %+v, matches=%v, err=%v", source, old, matches, err)
			}
		}
	}
}
