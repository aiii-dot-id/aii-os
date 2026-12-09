package dashboard

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestSnapshotDownloadHTTPBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, origin, site string
		authorized, fail   bool
		status             int
	}{
		{"authenticated", "http://localhost", "same-origin", true, false, 200},
		{"token-required", "http://localhost", "same-origin", false, false, 401},
		{"foreign-origin", "https://foreign.invalid", "same-origin", true, false, 403},
		{"opaque-origin", "null", "same-origin", true, false, 403},
		{"failed-download", "http://localhost", "same-origin", true, true, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			body := "fixture ciphertext"
			s := New("localhost", 0, &WSHandler{Continuity: &ContinuityHooks{Download: func(name string) (io.ReadCloser, int64, error) {
				called = true
				if tc.fail {
					return nil, 0, errors.New("injected download refusal")
				}
				return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
			}}})
			s.SetAccessToken(true, "test-token")
			r := httptest.NewRequest(http.MethodPost, "http://localhost/backups/download", strings.NewReader("name=fixture.tar.age"))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Sec-Fetch-Site", tc.site)
			if tc.authorized {
				r.AddCookie(&http.Cookie{Name: dashboardCookieName(r), Value: s.accessHash()})
				r.Header.Set(pageKeyHeader, pageKeyFor(s))
			}
			w := httptest.NewRecorder()
			// Through the server's own handler, as the browser reaches it: the
			// private headers are the route's (the route table's wall), not the body's.
			s.AllowHost(r.Host)
			s.server.Handler.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if called != (tc.status == 200 || tc.fail) {
				t.Fatalf("download called=%v", called)
			}
			if tc.status == 200 && (w.Body.String() != body || w.Header().Get("Content-Disposition") != `attachment; filename="fixture.tar.age"`) {
				t.Fatalf("wrong snapshot: %v %s", w.Header(), w.Body)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("private download can be cached")
			}
		})
	}
}

// Private same-origin downloads retain the document's referrer policy.
func TestDownloadFormDocumentHasSameOriginReferrerPolicy(t *testing.T) {
	s := New("127.0.0.1", 0, &WSHandler{})
	for _, tc := range []struct{ path, want string }{
		{"/", "same-origin"},
		{"/index.html", "same-origin"},
		{"/app.js", "no-referrer"},
	} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8180"+tc.path, nil)
		s.AllowHost(r.Host)
		w := httptest.NewRecorder()
		s.server.Handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d", tc.path, w.Code)
		}
		if got := w.Header().Get("Referrer-Policy"); got != tc.want {
			t.Errorf("GET %s: Referrer-Policy = %q, want %q", tc.path, got, tc.want)
		}
	}
}

// A foreign page cannot trigger the dashboard's snapshot download by navigation.
func TestSnapshotDownloadIsNotReachableByNavigation(t *testing.T) {
	// The route is POST, which the Lax cookie does not follow cross-site: a
	// GET — what a link on another page makes — is not served at all.
	// Not served at all: the mux answers a method it has no route for, and
	// what answers instead never reads the database.
	if got := downloadRouteStatus(t, http.MethodGet, "/backups/download"); got != http.StatusMethodNotAllowed && got != http.StatusNotFound {
		t.Fatalf("a GET of the snapshot answered %d: a cross-site navigation carries the Lax cookie to it", got)
	}
	if got := downloadRouteStatus(t, http.MethodPost, "/backups/download"); got == http.StatusMethodNotAllowed || got == http.StatusNotFound {
		t.Fatalf("a POST of the snapshot answered %d: the page cannot ask for it", got)
	}
	// And where the browser says what kind of request this is, it is held to.
	for _, tc := range []struct {
		what, site string
		status     int
	}{
		{"a page of this dashboard", "same-origin", 200},
		{"the address bar", "none", 200},
		{"another site", "cross-site", 403},
		{"a sibling site", "same-site", 403},
		{"a browser that says nothing", "", 200},
	} {
		t.Run(tc.what, func(t *testing.T) {
			body := "fixture ciphertext"
			called := false
			s := New("localhost", 0, &WSHandler{Continuity: &ContinuityHooks{Download: func(name string) (io.ReadCloser, int64, error) {
				called = true
				return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
			}}})
			s.SetAccessToken(true, "test-token")
			r := httptest.NewRequest(http.MethodPost, "http://localhost/backups/download", strings.NewReader("name=fixture.tar.age"))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
				r.Header.Set("Sec-Fetch-Mode", "navigate")
			}
			r.AddCookie(&http.Cookie{Name: dashboardCookieName(r), Value: s.accessHash()})
			r.Header.Set(pageKeyHeader, pageKeyFor(s))
			w := httptest.NewRecorder()
			s.handleSnapshotDownload(w, r)
			if w.Code != tc.status || called != (tc.status == 200) {
				t.Fatalf("%s: status %d (want %d), the database was read=%v", tc.what, w.Code, tc.status, called)
			}
		})
	}
}

// The same cookie and page key authorize the fixture snapshot and still cannot
// open a raw database download, even on an explicit same-origin POST.
func TestAuthenticatedDatabaseDownloadIsRemoved(t *testing.T) {
	if got := downloadRouteStatus(t, http.MethodPost, "/backups/download"); got != http.StatusOK {
		t.Fatalf("authorized snapshot fixture returned %d", got)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if got := downloadRouteStatus(t, method, "/database/export"); got != http.StatusMethodNotAllowed && got != http.StatusNotFound {
			t.Errorf("%s of former database download returned %d", method, got)
		}
	}
}

func downloadRouteStatus(t *testing.T, method, path string) int {
	t.Helper()
	// 127.0.0.1, because this probe goes through the whole handler — the
	// host gate included — and httptest binds there.
	s := New("127.0.0.1", 0, &WSHandler{Continuity: &ContinuityHooks{Download: func(string) (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader("x")), 1, nil
	}}})
	s.SetAccessToken(true, "test-token")
	srv := httptest.NewServer(s.server.Handler)
	defer srv.Close()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.AllowHost(req.Host) // the port is the test server's, not the configured one
	req.AddCookie(&http.Cookie{Name: dashboardCookieName(req), Value: s.accessHash()})
	req.Header.Set(pageKeyHeader, pageKeyFor(s))
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// AN INTERRUPTED DOWNLOAD IS THE DASHBOARD'S FAILURE, LOGGED AS ONE (deep
// dive T48). The copy to the browser stopped short — the snapshot provider had
// already answered — so the line belongs to dashboard.error, where an
// operator filtering the dashboard finds it, not to store.error.
func TestAnInterruptedSnapshotDownloadIsLoggedAsTheDashboards(t *testing.T) {
	body := "short fixture"
	s := New("localhost", 0, &WSHandler{Continuity: &ContinuityHooks{Download: func(name string) (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader(body)), int64(len(body)) + 10, nil
	}}})
	r := httptest.NewRequest(http.MethodPost, "http://localhost/backups/download", strings.NewReader("name=fixture.tar.age"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	lines := logsink.CaptureForTest(t)
	s.handleSnapshotDownload(httptest.NewRecorder(), r)
	if !strings.Contains(lines.String(), "dashboard.error: snapshot download interrupted") {
		t.Fatalf("the interrupted download was not logged as dashboard.error: %q", lines.String())
	}
}
