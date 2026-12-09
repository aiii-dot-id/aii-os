package store

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
)

func TestToolRecordIDsMatchRecordedRowsAndRejectInvalidInputs(t *testing.T) {
	if got := ToolCallRecordID("", 1); got != "" {
		t.Fatalf("ToolCallRecordID empty turn = %q, want empty", got)
	}
	if got := ToolCallRecordID("turn-1", 0); got != "" {
		t.Fatalf("ToolCallRecordID zero ordinal = %q, want empty", got)
	}
	if got := ToolResultRecordID("", 1); got != "" {
		t.Fatalf("ToolResultRecordID empty turn = %q, want empty", got)
	}
	if got := ToolResultRecordID("turn-1", 0); got != "" {
		t.Fatalf("ToolResultRecordID zero ordinal = %q, want empty", got)
	}

	s, err := NewMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const turnID = "turn-record-id-check"
	if err := s.RecordToolStart(turnID, 2, "identity", "fake-model", "call-2", "write", `{"file_path":"a.txt"}`); err != nil {
		t.Fatalf("RecordToolStart: %v", err)
	}
	callID := ToolCallRecordID(turnID, 2)
	if !strings.HasPrefix(callID, "tool_call_tex_") {
		t.Fatalf("unexpected ToolCallRecordID: %q", callID)
	}
	callRec, err := s.RecordedInteraction(t.Context(), interaction.ReadRequest{
		Version:     1,
		Source:      "recorded",
		ID:          callID,
		Incarnation: s.InteractionIncarnation(),
		SHA256:      strings.Repeat("0", 64),
	})
	if err != nil {
		t.Fatalf("RecordedInteraction(callID %q): %v", callID, err)
	}
	if callRec.Kind != interaction.ToolCall || callRec.TurnID != turnID || callRec.Details.Ordinal != 2 {
		t.Fatalf("unexpected callRec: %+v", callRec)
	}

	resultID := ToolResultRecordID(turnID, 2)
	if !strings.HasPrefix(resultID, "tool_result_tex_") {
		t.Fatalf("unexpected ToolResultRecordID: %q", resultID)
	}

	if _, err := s.RecordedInteraction(t.Context(), interaction.ReadRequest{
		Version:     1,
		Source:      "recorded",
		ID:          resultID,
		Incarnation: s.InteractionIncarnation(),
		SHA256:      strings.Repeat("0", 64),
	}); err == nil {
		t.Fatalf("expected missing tool_result row %q before completion", resultID)
	}

	if err := s.RecordToolDoneMeasured(turnID, 2, "write", `{"file_path":"a.txt"}`, "ok", interaction.Outcome("succeeded"), false, ToolMeasurement{}); err != nil {
		t.Fatalf("RecordToolDoneMeasured: %v", err)
	}
	resRec, err := s.RecordedInteraction(t.Context(), interaction.ReadRequest{
		Version:     1,
		Source:      "recorded",
		ID:          resultID,
		Incarnation: s.InteractionIncarnation(),
		SHA256:      strings.Repeat("0", 64),
	})
	if err != nil {
		t.Fatalf("RecordedInteraction(resultID %q): %v", resultID, err)
	}
	if resRec.Kind != interaction.ToolResult || resRec.TurnID != turnID || resRec.Details.Ordinal != 2 || resRec.RelatedID != callID {
		t.Fatalf("unexpected resRec: %+v (want related=%q)", resRec, callID)
	}
}
