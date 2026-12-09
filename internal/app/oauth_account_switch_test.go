package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/oauth"
)

// SIGNING IN TO A DIFFERENT ACCOUNT KEEPS THE ONE IN FORCE UNTIL THE NEW ONE
// IS SIGNED IN (UL3.ACCT).
// The page offers that sign-in beside a token in hand. Behind it, the
// existing credential file is replaced only by a successful exchange: an
// authority that refuses the code, a sign-in that did not grant the scope
// the entry requires, or one cancelled while its exchange is in flight leaves
// the file byte for byte as it was.
func TestASignInToAnotherAccountKeepsTheAccountInForceUntilItSucceeds(t *testing.T) {
	for _, end := range []string{"refused", "scope shortfall", "cancelled", "succeeded"} {
		t.Run(end, func(t *testing.T) {
			f := newSignInFixture(t, "codex")
			dest, err := f.a.ownedCredentialPath("codex")
			if err != nil {
				t.Fatal(err)
			}
			if err := oauth.WriteTokenFile(dest, &oauth.Tokens{Access: testJWT(t, "the-account-in-force"), Refresh: "in-force-refresh"}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(dest)
			if err != nil {
				t.Fatal(err)
			}

			// The token includes an expiry. Compare with what the provider
			// actually issues, even if the exchange crosses a clock second.
			issued := testJWT(t, "another-account")
			entered, release := make(chan struct{}, 1), make(chan struct{})
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				entered <- struct{}{}
				if end == "cancelled" {
					<-release
				}
				switch end {
				case "refused":
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				case "scope shortfall":
					json.NewEncoder(w).Encode(map[string]any{"access_token": issued, "refresh_token": "other-refresh", "expires_in": 3600, "scope": "openid"})
				default:
					json.NewEncoder(w).Encode(map[string]any{"access_token": issued, "refresh_token": "other-refresh", "expires_in": 3600})
				}
			}))
			defer server.Close()
			f.a.oauthTransport = server.Client().Transport
			f.a.oauthGuard = func(context.Context, string) error { return nil }
			reg, err := f.a.loadProviders()
			if err != nil {
				t.Fatal(err)
			}
			reg.Providers[0].CredentialOptions["oauth_token_url"] = server.URL
			if end == "scope shortfall" {
				reg.Providers[0].CredentialOptions["required_scope"] = "model.request"
			}
			if _, err := saveProvidersFile(f.a.providersPath(), reg); err != nil {
				t.Fatal(err)
			}

			auth, err := f.a.SignInProvider(f.name)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- f.a.CompleteSignIn(f.name, f.redirect+"?code=c&state="+stateOf(t, auth)) }()
			<-entered
			if end == "cancelled" {
				if err := f.a.CancelSignIn(f.name); err != nil {
					t.Fatal(err)
				}
				close(release)
			}
			err = <-done

			after, rerr := os.ReadFile(dest)
			if rerr != nil {
				t.Fatalf("the credential file is gone after a sign-in that %s: %v", end, rerr)
			}
			if end == "succeeded" {
				if err != nil {
					t.Fatalf("the sign-in to another account failed: %v", err)
				}
				if bytes.Equal(after, before) {
					t.Fatal("successful sign-in: credential contents identical")
				}
				var stored struct {
					AccessToken string `json:"access_token"`
				}
				if err := json.Unmarshal(after, &stored); err != nil {
					t.Fatalf("read stored credential after successful sign-in: %v", err)
				}
				if stored.AccessToken != issued {
					t.Fatal("successful sign-in: new token absent from stored access_token")
				}
				return
			}
			if err == nil {
				t.Fatalf("a sign-in that %s reported success", end)
			}
			if !bytes.Equal(after, before) {
				t.Fatalf("A SIGN-IN THAT %s CHANGED THE ACCOUNT IN FORCE", end)
			}
		})
	}
}
