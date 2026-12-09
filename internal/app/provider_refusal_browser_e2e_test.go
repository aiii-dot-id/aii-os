package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/coder/websocket"
)

// A provider may decline while returning HTTP 200. The page must say who
// declined, on that turn, even after the client has discarded its live state.
func TestProviderRefusalOnItsTurnInARealBrowser(t *testing.T) {
	chrome := needChrome(t)
	const normalPrompt = "Read the ordinary fixture card."
	const refusalPrompt = "Read the second fixture card."
	const normalReply = "The ordinary card is blue."
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "expected Anthropic messages", http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		text, reason := "ok", "end_turn"
		if last.Role == "user" {
			switch {
			case strings.Contains(string(last.Content), refusalPrompt):
				text, reason = "This is the provider's fixture response.", "refusal"
			case strings.Contains(string(last.Content), normalPrompt):
				text = normalReply
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"msg_fixture","type":"message","role":"assistant","model":"fixture-model","content":[{"type":"text","text":%q}],"stop_reason":%q,"usage":{"input_tokens":10,"output_tokens":5}}`, text, reason)
	}))
	t.Cleanup(provider.Close)
	dir := t.TempDir()
	key, ledger, db := birthFixture(t, dir, "Fixture")
	cfg := safebootConfig(t, dir, "Fixture", key, ledger, db)
	cfg.Dashboard.Port = 0
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: provider.URL, Provider: "anthropic", Model: "fixture-model", APIKey: "fixture", Headers: map[string]string{"anthropic-version": "2023-06-01"}, NoStream: true, MaxOutputTokens: 1024, Retries: -1}))

	origin := a.dashboard.Origin()
	page := openInChrome(t, chrome, origin, "/#/chat")
	op := dialWSS(t, origin)
	defer op.Close(websocket.StatusNormalClosure, "")
	send := func(requestID, prompt string) string {
		t.Helper()
		if err := wsjsonWrite(t.Context(), op, map[string]any{"type": "chat", "message": prompt, "request_id": requestID}); err != nil {
			t.Fatal(err)
		}
		frame := readUntil(t, op, func(m *dashboard.ServerMessage) bool { return m.Type == "chat_receipt" && m.RequestID == requestID })
		row, err := readRecordedTurn(t.Context(), a.QueryInteractions, requestID, []dashboard.ServerMessage{*frame})
		if err != nil {
			t.Fatal(err)
		}
		if row.Content != prompt {
			t.Fatalf("receipt for %s bound to %q", requestID, row.Content)
		}
		return row.TurnID
	}
	await := func(label, js string) {
		t.Helper()
		got, err := page.evalRetry(awaitJS(js, 15000), true, 20*time.Second, 3)
		if err != nil || got != "ok" {
			t.Fatalf("%s: %v %.1200s", label, err, got)
		}
	}
	// data-payload is the page's anchor record. Take the turn from the
	// chat receipt, then read the actual rendered words and their speaker.
	const rows = `const entries = [...document.querySelectorAll('.interaction-item[data-payload]')].map(el => ({el,r:JSON.parse(el.dataset.payload)}));
const why = "The model provider declined this request.";
const visible = (el, words) => el && el.checkVisibility() && el.innerText.includes(words);
`
	ordinary := send("a16-normal", normalPrompt)
	normal := rows + fmt.Sprintf(`const turn = entries.filter(x=>x.r.turn_id===%q);
last = turn.map(x=>[x.r.role,x.r.kind,x.r.content]);
return turn.some(x=>x.r.role==="resident" && visible(x.el.querySelector(".record-message .body"),%q)) &&
 !turn.some(x=>x.r.content?.includes(why)) ? 'ok' : null;`, ordinary, normalReply)
	await("ordinary reply", normal)
	for deadline := time.Now().Add(10 * time.Second); a.TurnActive(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("ordinary turn did not finish")
		}
	}
	refused := send("a16-refusal", refusalPrompt)
	if refused == ordinary {
		t.Fatal("both receipts named the same turn")
	}
	refusal := rows + fmt.Sprintf(`const turn = entries.filter(x=>x.r.turn_id===%q);
last = turn.map(x=>[x.r.role,x.r.kind,x.r.content]);
if (document.querySelectorAll('.record-message .body').length &&
 [...document.querySelectorAll('.record-message.identity .body')].some(el=>el.textContent.includes(why))) return 'attributed to identity';
const notes = turn.filter(x=>x.r.role==="system" && x.r.details?.reason_code==="loop_note" && x.r.content.includes(why));
return notes.length===1 && visible(notes[0].el.querySelector('summary'),why) && !notes[0].el.closest('.record-message.identity') ? 'ok' : null;`, refused)
	await("refusal on first display", refusal)
	await("ordinary reply after refusal", normal)
	if _, err := page.eval(`window.__a16BeforeReload=true; location.reload(); 'reloading'`, false, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	await("fresh document", `return window.__a16BeforeReload===undefined && document.readyState==='complete' ? 'ok' : null;`)
	await("refusal after reload", refusal)
	await("ordinary reply after reload", normal)
}
