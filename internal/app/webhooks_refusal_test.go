package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestWebhookUnauthenticatedRefusalsShareOneOutwardResponse(t *testing.T) {
	a := liveApp(t)
	logs := logsink.CaptureForTest(t)

	const missingID = "org.example.nosecret"
	installWebhookPlugin(t, a, missingID, pluginhost.WebhookDecl{
		Path:      "hook",
		Operation: "hook.in",
		Signature: &pluginhost.WebhookSignature{
			Scheme:        pluginhost.SchemeHMACSHA256Hex,
			Header:        "X-Signature",
			Prefix:        "sha256=",
			SecretSetting: "auth_token",
		},
		MaxBodyBytes: 256,
	}, `{}`, "hook")
	recMissing := post(a, missingID, "hook", `{"x":1}`, map[string]string{"X-Signature": "sha256=deadbeef"})

	const forgedID = "org.example.forged"
	installWebhookPlugin(t, a, forgedID, pluginhost.WebhookDecl{
		Path:      "hook",
		Operation: "hook.in",
		Signature: &pluginhost.WebhookSignature{
			Scheme:        pluginhost.SchemeHMACSHA256Hex,
			Header:        "X-Signature",
			Prefix:        "sha256=",
			SecretSetting: "auth_token",
		},
		MaxBodyBytes: 256,
	}, `{}`, "hook")
	grantSecret(t, a, forgedID, "auth_token", "svc", "AII_TEST_WH_REFUSAL_SECRET", "s3cr3t")
	recForged := post(a, forgedID, "hook", `{"x":1}`, map[string]string{"X-Signature": "sha256=deadbeef"})

	const oidcID = "org.example.oidc"
	installWebhookPlugin(t, a, oidcID, pluginhost.WebhookDecl{
		Path:      "notify",
		Operation: "mail.notify",
		Signature: &pluginhost.WebhookSignature{
			Scheme:       pluginhost.SchemeGoogleOIDC,
			Header:       "Authorization",
			Prefix:       "Bearer ",
			EmailSetting: "push_account",
		},
		MaxBodyBytes: 256,
	}, `{}`, "mail")
	recOIDC := post(a, oidcID, "notify", `{}`, nil)

	wantBody := webhookUnauthenticatedBody + "\n"
	for name, rec := range map[string]struct {
		code int
		body string
	}{
		"missing_secret": {recMissing.Code, recMissing.Body.String()},
		"forged_sig":     {recForged.Code, recForged.Body.String()},
		"oidc_failure":   {recOIDC.Code, recOIDC.Body.String()},
	} {
		if rec.code != http.StatusUnauthorized || rec.body != wantBody {
			t.Fatalf("%s: got (%d, %q), want (%d, %q)", name, rec.code, rec.body, http.StatusUnauthorized, wantBody)
		}
	}
	if !logs.Contains("no secret to verify with") || !logs.Contains("signature FAILED") || !logs.Contains("org.example.oidc/notify:") {
		t.Fatalf("local diagnostics missing specific reasons:\n%s", logs.String())
	}
}

func TestWebhookDuplicateRefusalDiagnosticsCoalesceWithFirstReasonAndCount(t *testing.T) {
	a := liveApp(t)
	now := time.Date(2026, 11, 21, 21, 0, 0, 0, time.UTC)
	a.webhookRefusals.now = func() time.Time { return now }
	a.webhookRefusals.window = 60 * time.Second
	logs := logsink.CaptureForTest(t)

	const id = "org.example.flood"
	calls := installWebhookPlugin(t, a, id, pluginhost.WebhookDecl{
		Path:      "sms",
		Operation: "sms.in",
		Signature: &pluginhost.WebhookSignature{
			Scheme:        pluginhost.SchemeHMACSHA256Hex,
			Header:        "X-Signature",
			Prefix:        "sha256=",
			SecretSetting: "auth_token",
		},
		MaxBodyBytes: 256,
	}, `{"response":{"status":200,"content_type":"text/plain","body":"ok"}}`, "sms")
	grantSecret(t, a, id, "auth_token", "svc", "AII_TEST_WH_COALESCE_SECRET", "s3cr3t")

	for i := 0; i < 5; i++ {
		rec := post(a, id, "sms", `{"n":1}`, map[string]string{"X-Signature": "sha256=bad"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i, rec.Code)
		}
	}
	countLines := func(substr string) int {
		n := 0
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, substr) {
				n++
			}
		}
		return n
	}
	if got := countLines("webhook.refusal"); got != 1 {
		t.Fatalf("expected 1 coalesced refusal log during burst of 5, got %d:\n%s", got, logs.String())
	}

	now = now.Add(61 * time.Second)
	if rec := post(a, id, "sms", `{"n":2}`, map[string]string{"X-Signature": "sha256=bad"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("post-window refusal: got %d, want 401", rec.Code)
	}
	if !logs.Contains("4 repeated refusal(s) suppressed") || !logs.Contains("first reason: signature FAILED") {
		t.Fatalf("missing coalesced summary with count=4 and first reason:\n%s", logs.String())
	}

	for i := 0; i < 2; i++ {
		if rec := post(a, id, "sms", `{"n":3}`, map[string]string{"X-Signature": "sha256=bad"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("second burst %d: got %d, want 401", i, rec.Code)
		}
	}
	body := `{"valid":true}`
	m := hmac.New(sha256.New, []byte("s3cr3t"))
	m.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(m.Sum(nil))
	rec := post(a, id, "sms", body, map[string]string{"X-Signature": sig})
	if rec.Code != http.StatusOK || len(*calls) != 1 {
		t.Fatalf("valid webhook after burst: code=%d calls=%d body=%q", rec.Code, len(*calls), rec.Body.String())
	}
	if !logs.Contains("2 repeated refusal(s) suppressed") {
		t.Fatalf("valid delivery did not flush pending coalesced count=2:\n%s", logs.String())
	}
}

func TestWebhookRefusalCoalescerPreservesCountsOnEviction(t *testing.T) {
	countSubstr := func(s, sub string) int {
		n := 0
		for _, line := range strings.Split(s, "\n") {
			if strings.Contains(line, sub) {
				n++
			}
		}
		return n
	}

	t.Run("expired_eviction_preserves_total_in_one_bounded_diagnostic", func(t *testing.T) {
		a := liveApp(t)
		now := time.Date(2026, 11, 21, 22, 0, 0, 0, time.UTC)
		a.webhookRefusals.now = func() time.Time { return now }
		a.webhookRefusals.window = 60 * time.Second
		logs := logsink.CaptureForTest(t)

		for i := 0; i < maxWebhookRefusalKeys; i++ {
			rec := httptest.NewRecorder()
			a.refuseUnauthenticatedWebhook(rec, fmt.Sprintf("org.example.p%03d", i), "hook", "signature FAILED")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("fill %d: got %d, want 401", i, rec.Code)
			}
		}

		for i := 0; i < 3; i++ {
			a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), "org.example.p000", "hook", "signature FAILED")
		}
		for i := 0; i < 5; i++ {
			a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), "org.example.p001", "hook", "signature FAILED")
		}

		now = now.Add(61 * time.Second)
		rec := httptest.NewRecorder()
		a.refuseUnauthenticatedWebhook(rec, "org.example.fresh", "hook", "no secret to verify with")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("post-expiry refusal: got %d, want 401", rec.Code)
		}

		a.webhookRefusals.mu.Lock()
		nEntries := len(a.webhookRefusals.entries)
		a.webhookRefusals.mu.Unlock()
		if nEntries != 1 {
			t.Fatalf("entries after expired sweep = %d, want 1", nEntries)
		}
		want := "evicted 2 expired webhook refusal key(s) with 8 suppressed refusal(s)"
		if !logs.Contains(want) {
			t.Fatalf("missing expired-eviction summary %q in logs:\n%s", want, logs.String())
		}
		if got := countSubstr(logs.String(), "evicted "); got != 1 {
			t.Fatalf("expected 1 bounded eviction summary line, got %d:\n%s", got, logs.String())
		}
	})

	t.Run("capacity_eviction_preserves_oldest_active_count_and_first_reason", func(t *testing.T) {
		a := liveApp(t)
		now := time.Date(2026, 11, 21, 22, 10, 0, 0, time.UTC)
		a.webhookRefusals.now = func() time.Time { return now }
		a.webhookRefusals.window = 60 * time.Second
		logs := logsink.CaptureForTest(t)

		for i := 0; i < maxWebhookRefusalKeys; i++ {
			now = now.Add(time.Millisecond)
			reason := "signature FAILED"
			if i == 0 {
				reason = "no secret to verify with"
			}
			a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), fmt.Sprintf("org.example.p%03d", i), "hook", reason)
		}

		for i := 0; i < 7; i++ {
			a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), "org.example.p000", "hook", "signature FAILED")
		}

		now = now.Add(time.Millisecond)
		rec := httptest.NewRecorder()
		a.refuseUnauthenticatedWebhook(rec, "org.example.overflow", "hook", "signature FAILED")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("overflow refusal: got %d, want 401", rec.Code)
		}

		a.webhookRefusals.mu.Lock()
		nEntries := len(a.webhookRefusals.entries)
		_, stillPresent := a.webhookRefusals.entries["org.example.p000/hook"]
		a.webhookRefusals.mu.Unlock()
		if nEntries != maxWebhookRefusalKeys {
			t.Fatalf("entries after capacity eviction = %d, want %d", nEntries, maxWebhookRefusalKeys)
		}
		if stillPresent {
			t.Fatalf("oldest key org.example.p000/hook was not evicted at capacity")
		}
		want := "org.example.p000/hook: 7 repeated refusal(s) suppressed since 2026-11-21T22:10:00Z before capacity eviction (first reason: no secret to verify with)"
		if !logs.Contains(want) {
			t.Fatalf("missing capacity-eviction summary %q in logs:\n%s", want, logs.String())
		}
		if got := countSubstr(logs.String(), "before capacity eviction"); got != 1 {
			t.Fatalf("expected 1 bounded capacity-eviction line, got %d:\n%s", got, logs.String())
		}

		if flushed := a.webhookRefusals.flush("org.example.p000/hook"); flushed != "" {
			t.Fatalf("flush after eviction should be empty, got %q", flushed)
		}
	})

	t.Run("zero_suppressed_eviction_emits_no_spurious_summary", func(t *testing.T) {
		a := liveApp(t)
		now := time.Date(2026, 11, 21, 22, 20, 0, 0, time.UTC)
		a.webhookRefusals.now = func() time.Time { return now }
		a.webhookRefusals.window = 60 * time.Second
		logs := logsink.CaptureForTest(t)

		for i := 0; i < maxWebhookRefusalKeys; i++ {
			now = now.Add(time.Millisecond)
			a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), fmt.Sprintf("org.example.z%03d", i), "hook", "signature FAILED")
		}

		now = now.Add(time.Millisecond)
		a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), "org.example.zoverflow", "hook", "signature FAILED")
		if logs.Contains("before capacity eviction") || logs.Contains("evicted ") {
			t.Fatalf("unexpected eviction summary when suppressed==0:\n%s", logs.String())
		}

		now = now.Add(61 * time.Second)
		a.refuseUnauthenticatedWebhook(httptest.NewRecorder(), "org.example.zfresh", "hook", "signature FAILED")
		if logs.Contains("before capacity eviction") || logs.Contains("evicted ") {
			t.Fatalf("unexpected expired-eviction summary when suppressed==0:\n%s", logs.String())
		}
	})
}
