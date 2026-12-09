package dashboard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestTokenQueryIsScrubbedWithoutAuthenticating(t *testing.T) {
	const token = "right-token"
	s := &Server{}
	s.SetAccessToken(true, token)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/plugins?tab=store&token="+token, nil)
	if !scrubTokenQuery(w, r) {
		t.Fatal("the obsolete token parameter remained in the browser URL")
	}
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", w.Code)
	}
	loc := w.Header().Get("Location")
	if strings.Contains(loc, token) || strings.Contains(loc, "token=") || !strings.Contains(loc, "tab=store") {
		t.Fatalf("query scrub produced %q", loc)
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("a query credential installed a cookie")
	}
	if s.tokenAuthorized(r) {
		t.Fatal("a query credential authenticated the request")
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("the scrub response can retain or refer the obsolete credential")
	}

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/api/x?token="+token, strings.NewReader("{}"))
	if scrubTokenQuery(w, r) {
		t.Fatal("a POST was redirected and lost its body")
	}
}

func TestAccessTokenLoginUsesCookieSafeVerifier(t *testing.T) {
	const token = "right;token"

	s := New("example.test", 8443, nil)
	s.AllowHost("example.test:8443")
	s.SetAccessToken(true, token)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "https://example.test:8443/auth/token", nil)
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", w.Code)
	}

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "https://example.test:8443/auth/token", strings.NewReader("wrong-token"))
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Fatal("a refused login installed a cookie")
	}

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "https://example.test:8443/auth/token", strings.NewReader(token))
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("correct login status = %d, want 204", w.Code)
	}
	want := sha256.Sum256([]byte(token))
	cookie := findCookie(w.Result().Cookies(), tlsCookieName("8443"))
	if cookie == nil || cookie.Value != hex.EncodeToString(want[:]) || !cookie.HttpOnly || !cookie.Secure || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("login did not install the fixed server verifier: %+v", cookie)
	}
	if strings.Contains(cookie.Value, ";") || cookie.Value == token {
		t.Fatalf("configured token bytes reached the cookie: %q", cookie.Value)
	}
	key := w.Header().Get(pageKeyHeader)
	if !pageKeyValid(s.auth.Load(), key) {
		t.Fatalf("login did not answer the page key: %q", key)
	}

	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "https://example.test:8443/auth/token", nil)
	r.AddCookie(cookie)
	r.Header.Set(pageKeyHeader, key)
	s.server.Handler.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("authenticated status = %d, want 204", w.Code)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("the login route lacks credential response protections")
	}
}

func TestExistingRawTokenCookiesNoLongerAdmit(t *testing.T) {
	const token = "right-token"
	for _, tc := range []struct {
		name       string
		cookieName string
		expiresOld bool
	}{
		{name: "port scoped", cookieName: "aii_token_8443"},
		{name: "unscoped legacy", cookieName: legacyDashboardCookieName, expiresOld: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{}
			s.SetAccessToken(true, token)
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "https://example.test:8443/auth/token", nil)
			r.AddCookie(&http.Cookie{Name: tc.cookieName, Value: token})
			s.handleAccessToken(w, r)
			if w.Code != http.StatusUnauthorized || w.Header().Get(pageKeyHeader) != "" {
				t.Fatalf("an older cookie: status %d, key %q; want 401 and none", w.Code, w.Header().Get(pageKeyHeader))
			}
			if cookies := w.Result().Cookies(); len(cookies) != 0 {
				t.Fatalf("an older cookie was replaced in place: %+v", cookies)
			}
			w = httptest.NewRecorder()
			r = httptest.NewRequest(http.MethodPost, "https://example.test:8443/auth/token", strings.NewReader(token))
			r.AddCookie(&http.Cookie{Name: tc.cookieName, Value: token})
			s.handleAccessToken(w, r)
			cookies := w.Result().Cookies()
			if fresh := findCookie(cookies, tlsCookieName("8443")); w.Code != http.StatusNoContent || fresh == nil || fresh.Value != s.accessHash() {
				t.Fatalf("the sign-in that follows: %d %+v", w.Code, cookies)
			}
			if old := findCookie(cookies, legacyDashboardCookieName); tc.expiresOld != (old != nil && old.MaxAge < 0) {
				t.Fatalf("the unscoped cookie's clearing: %+v", cookies)
			}
		})
	}
}

func TestDashboardPortsKeepIndependentBrowserLogins(t *testing.T) {
	serve := func(token string) *httptest.Server {
		s := &Server{}
		s.SetAccessToken(true, token)
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/auth/token" {
				s.handleAccessToken(w, r)
				return
			}
			if !s.tokenAuthorized(r) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	a, b := serve("token-a"), serve("token-b")
	defer a.Close()
	defer b.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	for _, login := range []struct{ url, token string }{
		{a.URL + "/auth/token", "token-a"},
		{b.URL + "/auth/token", "token-b"},
	} {
		resp, err := client.Post(login.url, "text/plain", strings.NewReader(login.token))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("login %s returned %d", login.url, resp.StatusCode)
		}
	}
	for _, url := range []string{a.URL, b.URL} {
		resp, err := client.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("another port overwrote login %s: %d", url, resp.StatusCode)
		}
	}
}

func TestARefusedLoginIsSlowedAndLogged(t *testing.T) {
	s := New("127.0.0.1", 0, &WSHandler{GetConfig: func() *ConfigState { return &ConfigState{} }})
	s.SetAccessToken(true, "the-right-token")
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	lines := logsink.CaptureForTest(t)
	began := time.Now()
	resp, err := testClient.Post("https://"+addr+"/auth/token", "text/plain", strings.NewReader("a-wrong-guess"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a wrong token was answered %d", resp.StatusCode)
	}
	if took := time.Since(began); took < refusedLoginDelay {
		t.Fatalf("a wrong token was answered in %s — at wire speed", took)
	}
	if !strings.Contains(lines.String(), "access token refused from") {
		t.Fatalf("the refusal left no line: %q", lines.String())
	}
	if strings.Contains(lines.String(), "a-wrong-guess") {
		t.Fatal("the offered value was written down")
	}
}

func TestTheTokenScrubStaysOnThisOrigin(t *testing.T) {
	s := New("example.test", 8443, nil)
	s.AllowHost("example.test:8443")
	s.SetAccessToken(true, "right-token")
	origin, _ := url.Parse("https://example.test:8443/plugins")
	for _, target := range []string{
		"//evil.example/x?tab=store&token=t",
		"///evil.example/x?tab=store&token=t",
		"/%2Fevil.example/x?tab=store&token=t",
		`/\evil.example/x?tab=store&token=t`,
		"/plugins?tab=store&token=t",
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "https://example.test:8443"+target, nil)
		r.RequestURI = target
		s.server.Handler.ServeHTTP(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%s: status %d, want the scrub's 303", target, w.Code)
		}
		loc := w.Header().Get("Location")
		to, err := origin.Parse(loc)
		if err != nil || to.Scheme != "https" || to.Host != "example.test:8443" {
			t.Fatalf("THE SCRUB SENT THE BROWSER OFF THIS ORIGIN: %s -> Location %q (%v)", target, loc, to)
		}
		if strings.Contains(loc, "token") || to.Query().Get("tab") != "store" {
			t.Fatalf("%s: Location %q", target, loc)
		}
	}
}
