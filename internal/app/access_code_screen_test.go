package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestDashboardAccessCodeScreenedAtLedgerDoor(t *testing.T) {
	dir, kp, lg := newAdmissionLedger(t)
	st := newAdmissionStore(t, dir)

	const tok = "dashboard-token-for-screen-test-0123456789"
	dash := dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{})
	dash.SetAccessToken(true, tok)
	if _, err := dash.Start(""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dash.Shutdown(context.Background()) })

	a := &App{}
	a.dashboard = dash
	a.dash.dashboardAccessToken = tok
	door := &ledgerAdapter{Ledger: lg, kp: kp, st: st, held: a.heldSecrets}

	resp, err := http.Post(dash.Origin()+"/auth/launcher", "text/plain", strings.NewReader(tok))
	if err != nil {
		t.Fatal(err)
	}
	var link dashboard.LauncherLink
	if err := json.NewDecoder(resp.Body).Decode(&link); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("launcher status=%d", resp.StatusCode)
	}
	_, genCode, ok := strings.Cut(link.Link, "#")
	if !ok || genCode == "" {
		t.Fatalf("missing code fragment in %q", link.Link)
	}

	spaced := strings.ToLower(genCode[:4] + " " + genCode[4:8] + " " + genCode[8:])
	evt, hits, err := door.AppendTelling(ledger.EventExperienceCreate, 3, map[string]any{
		"id":      "exp_gen_code",
		"content": "link " + link.Link + " and typed " + spaced,
	}, "test-model")
	if err != nil {
		t.Fatalf("AppendTelling generated code: %v", err)
	}
	if len(hits) != 2 || hits[0].Kind != secretscreen.KindHeld || hits[1].Kind != secretscreen.KindHeld {
		t.Fatalf("generated code hits = %+v, want 2 KindHeld hits", hits)
	}
	rawLedger, err := os.ReadFile(lg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawLedger, []byte(genCode)) || bytes.Contains(rawLedger, []byte(spaced)) {
		t.Fatalf("generated access code leaked into ledger on disk: %s", evt.Payload)
	}

	redeemReq, err := http.NewRequest(http.MethodPost, dash.Origin()+"/auth/token", strings.NewReader(genCode))
	if err != nil {
		t.Fatal(err)
	}
	redeemReq.Header.Set("Origin", dash.Origin())
	redeemReq.Header.Set("Content-Type", "text/plain")
	redeemResp, err := http.DefaultClient.Do(redeemReq)
	if err != nil {
		t.Fatal(err)
	}
	redeemResp.Body.Close()
	if redeemResp.StatusCode != http.StatusNoContent && redeemResp.StatusCode != http.StatusOK {
		t.Fatalf("still-valid access code failed to redeem after screening: status=%d", redeemResp.StatusCode)
	}
	pageKey := redeemResp.Header.Get("Aii-Page-Key")
	var authCookie string
	for _, c := range redeemResp.Cookies() {
		if strings.HasPrefix(c.Name, "aii_token_") {
			authCookie = c.Name + "=" + c.Value
		}
	}
	if pageKey == "" || authCookie == "" {
		t.Fatalf("redemption did not grant sign-in cookie and page key (cookie=%q pageKey=%q)", authCookie, pageKey)
	}

	if _, _, active := dash.ActiveAccessCodeDigest(); active {
		t.Fatal("spent access code still reported active")
	}

	issueOwn := func(own string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		wsURL := "ws" + strings.TrimPrefix(dash.Origin(), "http") + "/ws?interaction_version=1"
		conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{
			"Origin": []string{dash.Origin()},
			"Cookie": []string{authCookie},
		}})
		if err != nil {
			t.Fatalf("ws dial: %v", err)
		}
		defer conn.CloseNow()
		if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","page_key":"`+pageKey+`"}`)); err != nil {
			t.Fatal(err)
		}
		reqMsg, _ := json.Marshal(map[string]any{"type": "access_code", "request_id": "own", "access_code": own})
		if err := conn.Write(ctx, websocket.MessageText, reqMsg); err != nil {
			t.Fatal(err)
		}
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("ws read for %q: %v", own, err)
			}
			var m dashboard.ServerMessage
			if json.Unmarshal(raw, &m) == nil && m.RequestID == "own" {
				if m.Type != "access_code" || m.AccessCode == nil {
					t.Fatalf("ws access_code for %q failed: %+v", own, m)
				}
				return
			}
		}
	}

	const ownText = "operator-phrase-2026"
	issueOwn(ownText)
	ownEvt, ownHits, err := door.AppendTelling(ledger.EventExperienceCreate, 3, map[string]any{
		"id":      "exp_own_text",
		"content": "secret: OPERATOR PHRASE 2026!",
	}, "test-model")
	if err != nil {
		t.Fatalf("AppendTelling operator text code: %v", err)
	}
	if len(ownHits) != 1 || ownHits[0].Kind != secretscreen.KindHeld {
		t.Fatalf("operator text code hits = %+v, want 1 KindHeld", ownHits)
	}
	rawLedger, _ = os.ReadFile(lg.Path())
	if bytes.Contains(rawLedger, []byte("OPERATOR PHRASE 2026")) || !bytes.Contains(ownEvt.Payload, []byte(secretscreen.Marker(secretscreen.KindHeld))) {
		t.Fatalf("operator text code leaked: %s", ownEvt.Payload)
	}

	const ownDigits = "123456789012"
	issueOwn(ownDigits)

	if _, _, err := door.AppendTelling(ledger.EventExperienceCreate, 3, map[string]any{
		"id":          "exp_own_digits_num",
		"content":     "numeric check",
		"source_turn": json.Number(ownDigits),
	}, "test-model"); !errors.Is(err, store.ErrRefused) {
		t.Fatalf("digit-only code in numeric source_turn = %v; want store.ErrRefused after screening", err)
	}
	rawLedger, _ = os.ReadFile(lg.Path())
	if bytes.Contains(rawLedger, []byte(ownDigits)) {
		t.Fatalf("digit-only numeric code leaked into ledger on disk")
	}

	numEvt, numHits, err := door.AppendTelling(ledger.EventExperienceCreate, 3, map[string]any{
		"id":          "exp_own_digits_str",
		"content":     "typed " + ownDigits,
		"source_turn": 123456789013,
	}, "test-model")
	if err != nil {
		t.Fatalf("AppendTelling operator digit-only string + unrelated source_turn: %v", err)
	}
	if len(numHits) != 1 || numHits[0] != (secretscreen.Hit{Field: "content", Kind: secretscreen.KindHeld}) {
		t.Fatalf("operator digit-only string hits = %+v, want [{content held secret}]", numHits)
	}
	rawLedger, _ = os.ReadFile(lg.Path())
	if bytes.Contains(rawLedger, []byte(ownDigits)) {
		t.Fatalf("operator digit-only code leaked into ledger on disk: %s", numEvt.Payload)
	}
	for _, want := range []string{`"source_turn":123456789013`, `"content":"typed [secret removed: held secret]"`} {
		if !bytes.Contains(numEvt.Payload, []byte(want)) {
			t.Errorf("screened payload missing %s: %s", want, numEvt.Payload)
		}
	}
}
