package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

type outcomeDetailsScriptState struct {
	commitStep  atomic.Int32
	noteStep    atomic.Int32
	refusedStep atomic.Int32
	recallStep  atomic.Int32
}

func newOutcomeDetailsProvider(t *testing.T) (*httptest.Server, *outcomeDetailsScriptState) {
	t.Helper()
	st := &outcomeDetailsScriptState{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleOutcomeDetailsLLM(w, r, st)
	}))
	t.Cleanup(srv.Close)
	return srv, st
}

type outcomeLLMRequest struct {
	Messages []outcomeLLMMessage `json:"messages"`
}

type outcomeLLMMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func extractOutcomeMsgText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, part := range parts {
			b.WriteString(part.Text)
		}
		return b.String()
	}
	return ""
}

func latestOutcomeTurn(raw []byte) (lastUser string, hasToolAfter bool, ok bool) {
	var req outcomeLLMRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return "", false, false
	}
	lastIdx := -1
	for i, m := range req.Messages {
		if m.Role == "user" {
			lastIdx = i
		}
	}
	if lastIdx < 0 {
		return "", false, false
	}
	for i := lastIdx + 1; i < len(req.Messages); i++ {
		if req.Messages[i].Role == "tool" {
			hasToolAfter = true
			break
		}
	}
	return extractOutcomeMsgText(req.Messages[lastIdx].Content), hasToolAfter, true
}

func handleOutcomeDetailsLLM(w http.ResponseWriter, r *http.Request, st *outcomeDetailsScriptState) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/models" {
		fmt.Fprint(w, `{"object":"list","data":[{"id":"m-one","object":"model"}]}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	lastUser, hasToolAfter, ok := latestOutcomeTurn(raw)
	if !ok {
		writeOutcomeTextReply(w, "od-probe", "ok")
		return
	}
	switch {
	case strings.Contains(lastUser, "RUN_COMMIT_SAME_NUMBER"):
		st.commitStep.Add(1)
		if !hasToolAfter {
			writeOutcomeToolCall(w, "oc-1", "call_commit_ok", "commit",
				`{"variant":"intention.create","statement":"INTENDED_COMMIT_RECORD_TARGET"}`)
			return
		}
		writeOutcomeTextReply(w, "oc-2", "Recorded the intended commitment.")
	case strings.Contains(lastUser, "RUN_NOTE_WITH_EDGE"):
		st.noteStep.Add(1)
		if !hasToolAfter {
			writeOutcomeToolCall(w, "on-1", "call_note_ok", "note",
				`{"content":"INTENDED_NOTE_EXPERIENCE_TARGET","category":"observation","supports":"b_outcome_target"}`)
			return
		}
		writeOutcomeTextReply(w, "on-2", "Recorded the observation.")
	case strings.Contains(lastUser, "RUN_REFUSED_COMMIT"):
		st.refusedStep.Add(1)
		if !hasToolAfter {
			writeOutcomeToolCall(w, "or-1", "call_commit_bad", "commit", `{}`)
			return
		}
		writeOutcomeTextReply(w, "or-2", "That commit was refused.")
	case strings.Contains(lastUser, "RUN_NONLEDGER_RECALL"):
		st.recallStep.Add(1)
		if !hasToolAfter {
			writeOutcomeToolCall(w, "ol-1", "call_recall_ok", "recall",
				`{"query":"harbor","source":"experiences"}`)
			return
		}
		writeOutcomeTextReply(w, "ol-2", "Checked recorded experiences.")
	default:
		writeOutcomeTextReply(w, "od-probe", "ok")
	}
}

func writeOutcomeToolCall(w http.ResponseWriter, id, callID, name, args string) {
	fmt.Fprintf(w, `{"id":%q,"object":"chat.completion","model":"m-one","choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":15,"completion_tokens":15,"total_tokens":30}}`, id, callID, name, args)
}

func writeOutcomeTextReply(w http.ResponseWriter, id, text string) {
	fmt.Fprintf(w, `{"id":%q,"object":"chat.completion","model":"m-one","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":10,"total_tokens":20}}`, id, text)
}

func seedOutcomeDetailsUnrelatedLedger(t *testing.T, keyPath, ledgerPath string, targetCount int) (unrelatedSeqs map[uint64]string) {
	t.Helper()
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	led, err := ledger.New(ledgerPath)
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	unrelatedSeqs = map[uint64]string{}
	evExp, err := led.Append(ledger.EventExperienceCreate, 3, map[string]any{
		"id":         "exp_outcome_seed",
		"content":    "UNRELATED_SEED_EXPERIENCE",
		"category":   "observation",
		"provenance": "self",
	}, kp)
	if err != nil {
		t.Fatalf("seed experience: %v", err)
	}
	unrelatedSeqs[evExp.Seq] = "UNRELATED_SEED_EXPERIENCE"

	evBel, err := led.Append(ledger.EventBeliefUpsert, 3, map[string]any{
		"id":         "b_outcome_target",
		"statement":  "UNRELATED_SEED_BELIEF",
		"confidence": 0.8,
	}, kp)
	if err != nil {
		t.Fatalf("seed belief: %v", err)
	}
	unrelatedSeqs[evBel.Seq] = "UNRELATED_SEED_BELIEF"

	for i := 1; i <= targetCount; i++ {
		marker := fmt.Sprintf("UNRELATED_SAME_NUMBER_RECORD_%d", i)
		ev, err := led.Append(ledger.EventExperienceCreate, 3, map[string]any{
			"id":         fmt.Sprintf("exp_unrelated_%d", i),
			"content":    marker,
			"category":   "observation",
			"provenance": "self",
		}, kp)
		if err != nil {
			t.Fatalf("seed unrelated %d: %v", i, err)
		}
		unrelatedSeqs[ev.Seq] = marker
	}
	return unrelatedSeqs
}

func setupOutcomeDetailsApp(t *testing.T) (*App, map[uint64]string) {
	t.Helper()
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "OutcomeSeq")

	unrelated := seedOutcomeDetailsUnrelatedLedger(t, keyPath, ledgerPath, 20)

	srv, _ := newOutcomeDetailsProvider(t)
	cfg := safebootConfig(t, dir, "OutcomeSeq", keyPath, ledgerPath, dbPath)
	cfg.Dashboard.Port = 0
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.LLM = withTestProvider(t, dir, "prov", srv.URL, "m-one", "sk-test-key-1234")
	t.Chdir(dir)

	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLive: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	return a, unrelated
}

func queryAllToolResults(t *testing.T, a *App) []interaction.Record {
	t.Helper()
	page, err := a.QueryInteractions(context.Background(), interaction.Query{
		Version: interaction.Version,
		Source:  "recorded",
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("QueryInteractions: %v", err)
	}
	var out []interaction.Record
	for _, r := range page.Rows {
		if r.Kind == interaction.ToolResult {
			out = append(out, r)
		}
	}
	return out
}

func parseLedgerEntryAnnotation(t *testing.T, r interaction.Record) (string, bool) {
	t.Helper()
	raw, ok := r.Annotations["ledger.entry"]
	if !ok {
		return "", false
	}
	var obj struct {
		Seq string `json:"seq"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal ledger.entry on %s: %v (raw=%s)", r.ID, err, string(raw))
	}
	return obj.Seq, true
}

func TestOutcomeDetailsCarriesSignedLedgerSeqNotTurnSeq(t *testing.T) {
	a, unrelated := setupOutcomeDetailsApp(t)
	ctx := t.Context()

	beforeCommit := a.ledger.LastSeq()
	if _, err := a.handleMessage(ctx, "RUN_COMMIT_SAME_NUMBER"); err != nil {
		t.Fatalf("commit turn: %v", err)
	}
	commitSeq := a.ledger.LastSeq()
	if commitSeq <= beforeCommit {
		t.Fatalf("commit turn wrote no signed ledger entry: before=%d after=%d", beforeCommit, commitSeq)
	}

	beforeNote := a.ledger.LastSeq()
	if _, err := a.handleMessage(ctx, "RUN_NOTE_WITH_EDGE"); err != nil {
		t.Fatalf("note turn: %v", err)
	}
	noteExpSeq := beforeNote + 1
	if afterNote := a.ledger.LastSeq(); afterNote < noteExpSeq+1 {
		t.Fatalf("note turn did not write experience + edge: before=%d after=%d", beforeNote, afterNote)
	}

	if _, err := a.handleMessage(ctx, "RUN_REFUSED_COMMIT"); err != nil {
		t.Fatalf("refused commit turn: %v", err)
	}
	if _, err := a.handleMessage(ctx, "RUN_NONLEDGER_RECALL"); err != nil {
		t.Fatalf("recall turn: %v", err)
	}

	results := queryAllToolResults(t, a)
	if len(results) != 4 {
		t.Fatalf("got %d tool_result rows, want 4", len(results))
	}
	var commitRow, noteRow, refusedRow, recallRow *interaction.Record
	for i := range results {
		r := &results[i]
		switch {
		case r.Details.Tool == "commit" && r.Outcome == interaction.Succeeded:
			commitRow = r
		case r.Details.Tool == "note" && r.Outcome == interaction.Succeeded:
			noteRow = r
		case r.Details.Tool == "commit" && r.Outcome != interaction.Succeeded:
			refusedRow = r
		case r.Details.Tool == "recall" && r.Outcome == interaction.Succeeded:
			recallRow = r
		}
	}
	if commitRow == nil || noteRow == nil || refusedRow == nil || recallRow == nil {
		t.Fatalf("missing expected tool_result rows: commit=%v note=%v refused=%v recall=%v", commitRow != nil, noteRow != nil, refusedRow != nil, recallRow != nil)
	}

	if _, collides := unrelated[commitRow.Sequence]; !collides {
		t.Fatalf("fixture error: commit turn_seq=%d does not collide with seeded unrelated ledger entries", commitRow.Sequence)
	}
	if commitRow.Sequence == commitSeq {
		t.Fatalf("fixture error: commit turn_seq=%d unexpectedly equals commitSeq=%d", commitRow.Sequence, commitSeq)
	}
	gotCommit, ok := parseLedgerEntryAnnotation(t, *commitRow)
	if !ok || gotCommit != fmt.Sprint(commitSeq) {
		t.Fatalf("commit tool_result ledger.entry = (%q, %v), want (%q, true) (turn_seq=%d)", gotCommit, ok, fmt.Sprint(commitSeq), commitRow.Sequence)
	}

	gotNote, ok := parseLedgerEntryAnnotation(t, *noteRow)
	if !ok || gotNote != fmt.Sprint(noteExpSeq) {
		t.Fatalf("note tool_result ledger.entry = (%q, %v), want (%q, true) (turn_seq=%d)", gotNote, ok, fmt.Sprint(noteExpSeq), noteRow.Sequence)
	}

	if seq, ok := parseLedgerEntryAnnotation(t, *refusedRow); ok {
		t.Fatalf("failed commit unexpectedly carried ledger.entry=%q", seq)
	}

	if _, collides := unrelated[recallRow.Sequence]; !collides {
		t.Fatalf("fixture error: recall turn_seq=%d does not collide with seeded unrelated ledger entries", recallRow.Sequence)
	}
	if seq, ok := parseLedgerEntryAnnotation(t, *recallRow); ok {
		t.Fatalf("non-ledger recall unexpectedly carried ledger.entry=%q (turn_seq=%d)", seq, recallRow.Sequence)
	}
}

func postOutcomeLLMForTest(t *testing.T, url string, msgs []map[string]any) (finish, toolName, content string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"model": "m-one", "messages": msgs})
	if err != nil {
		t.Fatalf("marshal llm request: %v", err)
	}
	resp, err := http.Post(url+"/v1/chat/completions", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("post llm request: %v", err)
	}
	defer resp.Body.Close()
	var parsed struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					Function struct {
						Name string `json:"name"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil || len(parsed.Choices) != 1 {
		t.Fatalf("decode llm response: err=%v choices=%d", err, len(parsed.Choices))
	}
	c := parsed.Choices[0]
	if len(c.Message.ToolCalls) > 0 {
		toolName = c.Message.ToolCalls[0].Function.Name
	}
	return c.FinishReason, toolName, c.Message.Content
}

func TestOutcomeDetailsLLMHandlerRoutesLatestUserMessageWithPriorHistory(t *testing.T) {
	srv, _ := newOutcomeDetailsProvider(t)
	history := []map[string]any{
		{"role": "system", "content": "system prompt"},
		{"role": "user", "content": "RUN_COMMIT_SAME_NUMBER"},
		{"role": "assistant", "content": ""},
		{"role": "tool", "tool_call_id": "call_commit_ok", "content": "Committed: intention.create (seq 25)"},
		{"role": "assistant", "content": "Recorded the intended commitment."},
	}

	noteTurn := append(append([]map[string]any{}, history...), map[string]any{"role": "user", "content": "RUN_NOTE_WITH_EDGE"})
	if fin, tool, _ := postOutcomeLLMForTest(t, srv.URL, noteTurn); fin != "tool_calls" || tool != "note" {
		t.Fatalf("note turn with prior commit history = (%q, %q), want (tool_calls, note)", fin, tool)
	}
	noteDone := append(append([]map[string]any{}, noteTurn...),
		map[string]any{"role": "assistant", "content": ""},
		map[string]any{"role": "tool", "tool_call_id": "call_note_ok", "content": "Noted experience"},
	)
	if fin, tool, txt := postOutcomeLLMForTest(t, srv.URL, noteDone); fin != "stop" || tool != "" || txt != "Recorded the observation." {
		t.Fatalf("note terminal reply = (%q, %q, %q), want (stop, empty, Recorded the observation.)", fin, tool, txt)
	}

	recallTurn := append(append([]map[string]any{}, noteDone...),
		map[string]any{"role": "assistant", "content": "Recorded the observation."},
		map[string]any{"role": "user", "content": "RUN_NONLEDGER_RECALL"},
	)
	if fin, tool, _ := postOutcomeLLMForTest(t, srv.URL, recallTurn); fin != "tool_calls" || tool != "recall" {
		t.Fatalf("recall turn with prior commit+note history = (%q, %q), want (tool_calls, recall)", fin, tool)
	}
	recallDone := append(append([]map[string]any{}, recallTurn...),
		map[string]any{"role": "assistant", "content": ""},
		map[string]any{"role": "tool", "tool_call_id": "call_recall_ok", "content": "Recalled experiences"},
	)
	if fin, tool, txt := postOutcomeLLMForTest(t, srv.URL, recallDone); fin != "stop" || tool != "" || txt != "Checked recorded experiences." {
		t.Fatalf("recall terminal reply = (%q, %q, %q), want (stop, empty, Checked recorded experiences.)", fin, tool, txt)
	}
}
