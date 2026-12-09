package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

func TestActiveAccessCodeDigestLifecycleAndSecretScreenParity(t *testing.T) {
	now := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	s := New("127.0.0.1", 0, &WSHandler{})
	s.now = func() time.Time { return now }
	s.SetAccessToken(true, "dashboard-token-0123456789abcdef")

	if _, _, ok := s.ActiveAccessCodeDigest(); ok {
		t.Fatal("ActiveAccessCodeDigest reported active before any code was issued")
	}

	gen, err := s.issueAccessCode(s.auth.Load(), "", false)
	if err != nil {
		t.Fatalf("issueAccessCode generated: %v", err)
	}
	h, n, ok := s.ActiveAccessCodeDigest()
	if !ok || n != AccessCodeLength {
		t.Fatalf("ActiveAccessCodeDigest generated = (%x, %d, %v), want ok with n=%d", h, n, ok, AccessCodeLength)
	}
	set := secretscreen.Held().WithAccessCodeDigest(h, n)
	variants := []string{
		gen.Code,
		strings.ReplaceAll(gen.Code, "-", ""),
		strings.ToLower(strings.ReplaceAll(gen.Code, "-", " ")),
		"https://abc.id.example.test/auth/link#" + gen.Code,
	}
	for _, v := range variants {
		canon, err := canonicaljson.CanonicalizeV1([]byte(`{"content":"offer ` + v + `","id":"e1"}`))
		if err != nil {
			t.Fatal(err)
		}
		out, hits, err := secretscreen.Screen(ledger.EventExperienceCreate, canon, set)
		if err != nil || len(hits) != 1 || hits[0].Kind != secretscreen.KindHeld {
			t.Fatalf("variant %q: hits=%+v err=%v", v, hits, err)
		}
		if strings.Contains(string(out), v) {
			t.Fatalf("variant %q leaked into %s", v, out)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/auth/token", nil)
	req.RemoteAddr = "127.0.0.1:42424"
	if _, redeemed, ended := s.redeemAccessCode(gen.Code, req); !redeemed || ended != nil {
		t.Fatalf("code became unusable after screening: redeemed=%v ended=%v", redeemed, ended)
	}
	if _, _, ok := s.ActiveAccessCodeDigest(); ok {
		t.Fatal("ActiveAccessCodeDigest stayed active after code was spent")
	}

	ownCases := []struct {
		name    string
		own     string
		variant string
	}{
		{"operator_mixed_confusables", "My-Custom-Code-0123", "my custom cOde ol23"},
		{"operator_digits_only", "123456789012", "1234-5678-9012"},
		{"operator_unicode", "café-naïve-résumé", "CAFÉ NAÏVE RÉSUMÉ"},
	}
	for _, tc := range ownCases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := s.issueAccessCode(s.auth.Load(), tc.own, false)
			if err != nil {
				t.Fatalf("issueAccessCode %q: %v", tc.own, err)
			}
			h, n, ok := s.ActiveAccessCodeDigest()
			if !ok {
				t.Fatal("ActiveAccessCodeDigest inactive immediately after issuance")
			}
			canon, err := canonicaljson.CanonicalizeV1([]byte(`{"content":"pasted ` + tc.variant + `","id":"e2"}`))
			if err != nil {
				t.Fatal(err)
			}
			out, hits, err := secretscreen.Screen(ledger.EventExperienceCreate, canon, secretscreen.Held().WithAccessCodeDigest(h, n))
			if err != nil || len(hits) != 1 || hits[0].Kind != secretscreen.KindHeld {
				t.Fatalf("variant %q not screened: hits=%+v err=%v", tc.variant, hits, err)
			}
			if strings.Contains(string(out), tc.variant) {
				t.Fatalf("variant %q leaked in %s", tc.variant, out)
			}

			s.cancelAccessCode(st.ID)
			if _, _, ok := s.ActiveAccessCodeDigest(); ok {
				t.Fatal("ActiveAccessCodeDigest stayed active after cancelAccessCode")
			}
		})
	}

	s.SetAccessCodeSeconds(60)
	if _, err := s.issueAccessCode(s.auth.Load(), "expiry-check-code-2026", false); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.ActiveAccessCodeDigest(); !ok {
		t.Fatal("expected active digest before expiry")
	}
	now = now.Add(61 * time.Second)
	if _, _, ok := s.ActiveAccessCodeDigest(); ok {
		t.Fatal("ActiveAccessCodeDigest stayed active past expiry without intervening redemption")
	}

	if _, err := s.issueAccessCode(s.auth.Load(), "rotation-check-code-2026", false); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.ActiveAccessCodeDigest(); !ok {
		t.Fatal("expected active digest before rotation")
	}
	s.SetAccessToken(true, "rotated-dashboard-token-0123456789")
	if _, _, ok := s.ActiveAccessCodeDigest(); ok {
		t.Fatal("ActiveAccessCodeDigest stayed active after token rotation")
	}
}
