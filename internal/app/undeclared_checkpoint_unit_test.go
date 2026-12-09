package app

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
)

func TestUndeclaredCheckpointCapReasonAndSubagentNotice(t *testing.T) {
	if got := capReasonOf(conversation.Result{ContinuedAtCap: true, ContinuedAtUndeclaredCap: true}); got != capUndeclared {
		t.Fatalf("undeclared result mapped to %v, want capUndeclared", got)
	}
	if got := capReasonOf(conversation.Result{ContinuedAtCap: true}); got != capDeclared {
		t.Fatalf("declared result mapped to %v, want capDeclared", got)
	}
	if got := capReasonOf(conversation.Result{ContinuedAtRounds: true}); got != capRounds {
		t.Fatalf("round result mapped to %v, want capRounds", got)
	}
	if got := subagentNotice("audit", "partial: UNFINISHED — the sub-agent stopped "+capUndeclared.how()+" before it was done."); !strings.HasSuffix(got, "— partial (undeclared checkpoint)") {
		t.Fatalf("undeclared subagent notice = %q", got)
	}
	if got := subagentNotice("audit", "partial: UNFINISHED — the sub-agent stopped "+capDeclared.how()+" before it was done."); !strings.HasSuffix(got, "— partial (declared budget)") {
		t.Fatalf("declared subagent notice = %q", got)
	}
}
