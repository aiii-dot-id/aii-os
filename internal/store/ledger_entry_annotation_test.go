package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
)

func TestToolResultLedgerEntryAnnotation(t *testing.T) {
	s, err := NewForTest(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := t.Context()

	notice := interaction.Input{
		ID:      "spoof_notice",
		Kind:    interaction.Notice,
		Role:    interaction.System,
		Content: "attempt",
	}
	if _, err := s.RecordInteractionAnnotated(ctx, notice, &RowAnnotation{
		Kind:    AnnotationLedgerEntry,
		Key:     "7",
		Payload: `{"seq":"7"}`,
	}); err == nil {
		t.Fatal("RecordInteractionAnnotated accepted reserved AnnotationLedgerEntry")
	}

	const bigSeq uint64 = 9007199254740993
	if err := s.RecordToolStart("t1", 1, "resident", "m1", "c1", "commit", `{}`); err != nil {
		t.Fatalf("RecordToolStart commit: %v", err)
	}
	if err := s.RecordToolDoneMeasured("t1", 1, "commit", `{}`, "ok", interaction.Succeeded, false, ToolMeasurement{LedgerSeq: bigSeq}); err != nil {
		t.Fatalf("RecordToolDoneMeasured commit: %v", err)
	}

	if err := s.RecordToolStart("t2", 1, "resident", "m1", "c2", "shell", `{}`); err != nil {
		t.Fatalf("RecordToolStart shell: %v", err)
	}
	if err := s.RecordToolDoneMeasured("t2", 1, "shell", `{}`, "ok", interaction.Succeeded, false, ToolMeasurement{}); err != nil {
		t.Fatalf("RecordToolDoneMeasured shell: %v", err)
	}

	page, err := s.QueryInteractions(ctx, interaction.Query{Version: interaction.Version, Source: "recorded", Limit: 20})
	if err != nil {
		t.Fatalf("QueryInteractions: %v", err)
	}
	var foundCommit, foundShell bool
	for _, r := range page.Rows {
		if r.Kind != interaction.ToolResult {
			continue
		}
		switch r.Details.Tool {
		case "commit":
			foundCommit = true
			if r.Sequence == bigSeq {
				t.Fatalf("fixture error: commit turn_seq unexpectedly equals bigSeq")
			}
			got := string(r.Annotations[AnnotationLedgerEntry])
			want := `{"seq":"9007199254740993"}`
			if got != want {
				t.Fatalf("commit annotation = %q, want %q", got, want)
			}
		case "shell":
			foundShell = true
			if raw, ok := r.Annotations[AnnotationLedgerEntry]; ok {
				t.Fatalf("shell unexpectedly carried ledger.entry annotation %q", string(raw))
			}
		}
	}
	if !foundCommit || !foundShell {
		t.Fatalf("missing tool results: commit=%v shell=%v", foundCommit, foundShell)
	}
}

func TestAnnotateTurnReservesLedgerEntry(t *testing.T) {
	s, err := NewForTest(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := t.Context()

	msgSeq, err := s.AddConversationTurnSeq(string(interaction.Operator), "eligible operator message")
	if err != nil || msgSeq == 0 {
		t.Fatalf("AddConversationTurnSeq: seq=%d err=%v", msgSeq, err)
	}

	if err := s.AnnotateTurn(msgSeq, AnnotationVoice, "v1", `{"session":"s1"}`); err != nil {
		t.Fatalf("AnnotateTurn refused ordinary AnnotationVoice on eligible message turn: %v", err)
	}

	if err := s.AnnotateTurn(msgSeq, AnnotationLedgerEntry, "42", `{"seq":"42"}`); err == nil {
		t.Fatal("AnnotateTurn accepted reserved AnnotationLedgerEntry on eligible message turn")
	} else if !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("AnnotateTurn rejected AnnotationLedgerEntry for wrong reason: %v", err)
	}

	tx, err := s.w().Begin()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	txErr := s.annotateTurnTx(ctx, tx, msgSeq, AnnotationLedgerEntry, "43", `{"seq":"43"}`)
	_ = tx.Rollback()
	if txErr == nil {
		t.Fatal("annotateTurnTx accepted reserved AnnotationLedgerEntry on eligible message turn")
	}
	if !strings.Contains(txErr.Error(), "reserved") {
		t.Fatalf("annotateTurnTx rejected AnnotationLedgerEntry for wrong reason: %v", txErr)
	}

	const bigSeq uint64 = 9007199254740993
	if err := s.RecordToolStart("t1", 1, "resident", "m1", "c1", "commit", `{}`); err != nil {
		t.Fatalf("RecordToolStart commit: %v", err)
	}
	if err := s.RecordToolDoneMeasured("t1", 1, "commit", `{}`, "ok", interaction.Succeeded, false, ToolMeasurement{LedgerSeq: bigSeq}); err != nil {
		t.Fatalf("RecordToolDoneMeasured commit: %v", err)
	}
	if err := s.RecordToolStart("t2", 1, "resident", "m1", "c2", "shell", `{}`); err != nil {
		t.Fatalf("RecordToolStart shell: %v", err)
	}
	if err := s.RecordToolDoneMeasured("t2", 1, "shell", `{}`, "ok", interaction.Succeeded, false, ToolMeasurement{}); err != nil {
		t.Fatalf("RecordToolDoneMeasured shell: %v", err)
	}

	page, err := s.QueryInteractions(ctx, interaction.Query{Version: interaction.Version, Source: "recorded", Limit: 20})
	if err != nil {
		t.Fatalf("QueryInteractions initial: %v", err)
	}
	var commitSeq, shellSeq uint64
	for _, r := range page.Rows {
		if r.Kind != interaction.ToolResult {
			continue
		}
		switch r.Details.Tool {
		case "commit":
			commitSeq = r.Sequence
		case "shell":
			shellSeq = r.Sequence
		}
	}
	if commitSeq == 0 || shellSeq == 0 {
		t.Fatalf("missing tool results: commitSeq=%d shellSeq=%d", commitSeq, shellSeq)
	}

	if err := s.AnnotateTurn(shellSeq, AnnotationLedgerEntry, "42", `{"seq":"42"}`); err == nil {
		t.Fatal("AnnotateTurn accepted reserved AnnotationLedgerEntry on tool result without signed entry")
	} else if !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("AnnotateTurn on shell tool result failed for wrong reason: %v", err)
	}
	if err := s.AnnotateTurn(commitSeq, AnnotationLedgerEntry, "999", `{"seq":"999"}`); err == nil {
		t.Fatal("AnnotateTurn allowed replacing genuine AnnotationLedgerEntry reference")
	} else if !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("AnnotateTurn on commit tool result failed for wrong reason: %v", err)
	}

	after, err := s.QueryInteractions(ctx, interaction.Query{Version: interaction.Version, Source: "recorded", Limit: 20})
	if err != nil {
		t.Fatalf("QueryInteractions after: %v", err)
	}
	var sawMsg, sawCommit, sawShell bool
	for _, r := range after.Rows {
		if r.Sequence == msgSeq {
			sawMsg = true
			if raw, ok := r.Annotations[AnnotationLedgerEntry]; ok {
				t.Fatalf("eligible message unexpectedly gained ledger.entry %q after refused AnnotateTurn", string(raw))
			}
			if got := string(r.Annotations[AnnotationVoice]); got != `{"session":"s1"}` {
				t.Fatalf("eligible message ordinary voice annotation = %q, want %q", got, `{"session":"s1"}`)
			}
			continue
		}
		if r.Kind != interaction.ToolResult {
			continue
		}
		switch r.Details.Tool {
		case "shell":
			sawShell = true
			if raw, ok := r.Annotations[AnnotationLedgerEntry]; ok {
				t.Fatalf("shell unexpectedly gained ledger.entry %q after refused AnnotateTurn", string(raw))
			}
		case "commit":
			sawCommit = true
			if got := string(r.Annotations[AnnotationLedgerEntry]); got != `{"seq":"9007199254740993"}` {
				t.Fatalf("commit ledger.entry altered: got %q, want %q", got, `{"seq":"9007199254740993"}`)
			}
		}
	}
	if !sawMsg || !sawCommit || !sawShell {
		t.Fatalf("missing readback rows: msg=%v commit=%v shell=%v", sawMsg, sawCommit, sawShell)
	}
}
