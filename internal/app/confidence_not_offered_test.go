package app

import (
	"context"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestTheModelIsNeverOfferedAConfidenceToState(t *testing.T) {
	app, _ := dispatchApp(t)
	defer stopApp(t, app)
	before := app.door.LastSeq()
	for _, args := range []string{
		`{"variant":"belief.upsert","statement":"anchors hold","evidence_refs":["exp_x"],"confidence":0.9}`,
		`{"variant":"working_style.upsert","content":"diff first","evidence_refs":["exp_x"],"confidence":0.9}`,
	} {
		var tc llm.ToolCall
		tc.Function.Name, tc.Function.Arguments = "commit", args
		o := app.executeToolCall(context.Background(), tc)
		if !o.Refused || o.ReasonCode != tools.ReasonUnknownArgument || !strings.Contains(o.Text, "commit does not take an argument this call gave it; nothing ran.") {
			t.Errorf("a confidence from the model was not refused before the verb: %+v", o)
		}
	}
	if app.door.LastSeq() != before {
		t.Errorf("the record moved: %d → %d", before, app.door.LastSeq())
	}
}
