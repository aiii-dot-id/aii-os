package app

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestWebhookUnsignedMetadataAndTwilioBodyControl(t *testing.T) {
	t.Run("non_twilio_strips_unsigned_headers_and_query", func(t *testing.T) {
		a := liveApp(t)
		const id = "org.example.strip"
		const secret = "strip-secret"
		decl := pluginhost.WebhookDecl{
			Path:      "ev",
			Operation: "ev.in",
			Signature: &pluginhost.WebhookSignature{
				Scheme:        pluginhost.SchemeHMACSHA256Hex,
				Header:        "X-Sig",
				Prefix:        "sha256=",
				SecretSetting: "auth_token",
			},
		}
		installWebhookPlugin(t, a, id, decl, `{}`, "")
		grantSecret(t, a, id, "auth_token", "h1", "AII_TEST_BROKER09_STRIP", secret)
		given := webhookArgRecorder(t, a, id, decl.Operation)

		body := `{"ok":true}`
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

		r := httptest.NewRequest(http.MethodPost, "https://identity.example.test/hooks/"+id+"/ev?injected=evil&x=1", strings.NewReader(body))
		r.Header.Set("X-Sig", sig)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("User-Agent", "evil-ua/9.9")
		r.Header.Set("X-Request-Id", "req-unauth-123")
		rec := httptest.NewRecorder()
		a.handleWebhook(rec, r, id, "ev")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if len(*given) != 1 {
			t.Fatalf("plugin calls = %d, want 1", len(*given))
		}
		var args struct {
			Method  string         `json:"method"`
			Path    string         `json:"path"`
			Query   string         `json:"query"`
			Headers map[string]any `json:"headers"`
			Body    string         `json:"body"`
		}
		if err := json.Unmarshal([]byte((*given)[0]), &args); err != nil {
			t.Fatalf("unmarshal recorded args: %v", err)
		}
		if args.Query != "" {
			t.Fatalf("unsigned query leaked to plugin: %q", args.Query)
		}
		if _, ok := args.Headers["User-Agent"]; ok {
			t.Fatalf("unsigned User-Agent leaked to plugin: %+v", args.Headers)
		}
		if _, ok := args.Headers["X-Request-Id"]; ok {
			t.Fatalf("unsigned X-Request-Id leaked to plugin: %+v", args.Headers)
		}
		if got, _ := args.Headers["Content-Type"].(string); got != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", got)
		}
	})

	t.Run("twilio_refuses_non_form_non_empty_body_and_preserves_signed_query", func(t *testing.T) {
		a := liveApp(t)
		const id = "org.example.twiliohard"
		const secret = "tw-secret"
		decl := pluginhost.WebhookDecl{
			Path:      "tw",
			Operation: "tw.in",
			Signature: &pluginhost.WebhookSignature{
				Scheme:        pluginhost.SchemeTwilio,
				Header:        "X-Twilio-Signature",
				SecretSetting: "auth_token",
			},
		}
		installWebhookPlugin(t, a, id, decl, `{}`, "")
		grantSecret(t, a, id, "auth_token", "tw1", "AII_TEST_BROKER09_TW", secret)
		given := webhookArgRecorder(t, a, id, decl.Operation)

		rawURL := "https://identity.example.test/hooks/" + id + "/tw?route=primary"

		mURLOnly := hmac.New(sha1.New, []byte(secret))
		mURLOnly.Write([]byte(rawURL))
		sigURLOnly := base64.StdEncoding.EncodeToString(mURLOnly.Sum(nil))

		for _, ct := range []string{"text/plain", "application/json", "", "application/x-www-form-urlencoded-evil"} {
			r := httptest.NewRequest(http.MethodPost, rawURL, strings.NewReader("injected-unsigned-body"))
			r.Header.Set("X-Twilio-Signature", sigURLOnly)
			if ct != "" {
				r.Header.Set("Content-Type", ct)
			}
			rec := httptest.NewRecorder()
			a.handleWebhook(rec, r, id, "tw")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("twilio non-form body with Content-Type=%q returned %d, want 401", ct, rec.Code)
			}
		}
		if len(*given) != 0 {
			t.Fatalf("non-form twilio bodies invoked plugin %d times, want 0", len(*given))
		}

		formBody := "Body=hello&From=%2B1555"
		mForm := hmac.New(sha1.New, []byte(secret))
		mForm.Write([]byte(rawURL + "BodyhelloFrom+1555"))
		sigForm := base64.StdEncoding.EncodeToString(mForm.Sum(nil))
		r := httptest.NewRequest(http.MethodPost, rawURL, strings.NewReader(formBody))
		r.Header.Set("X-Twilio-Signature", sigForm)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
		r.Header.Set("User-Agent", "tw-ua")
		r.Header.Set("X-Request-Id", "tw-req")
		rec := httptest.NewRecorder()
		a.handleWebhook(rec, r, id, "tw")
		if rec.Code != http.StatusOK || len(*given) != 1 {
			t.Fatalf("valid twilio form request: status=%d calls=%d body=%s", rec.Code, len(*given), rec.Body.String())
		}
		var args struct {
			Query   string         `json:"query"`
			Headers map[string]any `json:"headers"`
		}
		if err := json.Unmarshal([]byte((*given)[0]), &args); err != nil {
			t.Fatalf("unmarshal twilio args: %v", err)
		}
		if args.Query != "route=primary" {
			t.Fatalf("twilio signed query = %q, want route=primary", args.Query)
		}
		if _, ok := args.Headers["User-Agent"]; ok {
			t.Fatalf("twilio User-Agent leaked: %+v", args.Headers)
		}
		if _, ok := args.Headers["X-Request-Id"]; ok {
			t.Fatalf("twilio X-Request-Id leaked: %+v", args.Headers)
		}
	})
}
