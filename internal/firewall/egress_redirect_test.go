package firewall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type hop struct {
	path, method, body string
	header             http.Header
}

type origin struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hops []hop
}

func newOrigin(t *testing.T, routes func(r *http.Request) (int, string)) *origin {
	t.Helper()
	o := &origin{}
	o.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		o.mu.Lock()
		o.hops = append(o.hops, hop{path: r.URL.Path, method: r.Method, body: string(b), header: r.Header.Clone()})
		o.mu.Unlock()
		code, loc := routes(r)
		if loc != "" {
			w.Header().Set("Location", loc)
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(o.srv.Close)
	return o
}

func (o *origin) seen() []hop {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]hop(nil), o.hops...)
}

func admitAll(context.Context, string) error { return nil }

func carries(h http.Header, marker string) []string {
	var out []string
	for k, vs := range h {
		for _, v := range vs {
			if strings.Contains(v, marker) {
				out = append(out, k)
			}
		}
	}
	return out
}

func TestARedirectCarriesNoURLAndNoCallerValueToAnotherOrigin(t *testing.T) {
	c := newOrigin(t, func(*http.Request) (int, string) { return http.StatusOK, "" })
	b := newOrigin(t, func(*http.Request) (int, string) { return http.StatusFound, c.srv.URL + "/c?tok=MARK-B" })
	a := newOrigin(t, func(r *http.Request) (int, string) {
		if r.URL.Path == "/start" {
			return http.StatusFound, "/same?tok=MARK-A2"
		}
		return http.StatusFound, b.srv.URL + "/b?tok=MARK-A3"
	})
	req, err := http.NewRequest(http.MethodGet, a.srv.URL+"/start?tok=MARK-A1", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"User-Agent": "ua MARK", "Range": "bytes=MARK-", "Accept": "MARK/accept",
		"X-Custom": "custom MARK", "Authorization": "Bearer MARK"} {
		req.Header.Set(k, v)
	}
	resp, err := GuardedClient(5*time.Second, admitAll, nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want the chain to reach C", resp.StatusCode)
	}
	as := a.seen()
	if len(as) != 2 || as[1].path != "/same" {
		t.Fatalf("A saw %d request(s), want the first and its same-origin hop", len(as))
	}
	for _, name := range []string{"User-Agent", "Range", "Accept", "X-Custom", "Authorization"} {
		if !strings.Contains(as[1].header.Get(name), "MARK") {
			t.Errorf("the same-origin hop lost the caller's %s", name)
		}
	}
	for _, o := range []struct {
		name string
		hops []hop
	}{{"A's own hop", as[1:]}, {"B", b.seen()}, {"C", c.seen()}} {
		if len(o.hops) != 1 {
			t.Fatalf("%s saw %d request(s), want 1", o.name, len(o.hops))
		}
		if ref := o.hops[0].header.Get("Referer"); ref != "" {
			t.Errorf("%s received Referer %q", o.name, ref)
		}
	}
	for _, o := range []struct {
		name string
		h    http.Header
	}{{"B", b.seen()[0].header}, {"C", c.seen()[0].header}} {
		if got := carries(o.h, "MARK"); len(got) > 0 {
			t.Errorf("%s received caller values under %v", o.name, got)
		}
	}
}

func TestAReturnToTheFirstOriginGetsWhatGoBuildsForIt(t *testing.T) {
	t.Run("ports alone", func(t *testing.T) {
		var a *origin
		b := newOrigin(t, func(*http.Request) (int, string) { return http.StatusFound, a.srv.URL + "/back" })
		a = newOrigin(t, func(r *http.Request) (int, string) {
			if r.URL.Path == "/back" {
				return http.StatusOK, ""
			}
			return http.StatusFound, b.srv.URL + "/b?tok=MARK"
		})
		req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/start?tok=MARK", nil)
		req.Header.Set("X-Custom", "custom MARK")
		req.Header.Set("Authorization", "Bearer MARK")
		resp, err := GuardedClient(5*time.Second, admitAll, nil).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		back := a.seen()[1]
		if back.header.Get("Referer") != "" {
			t.Errorf("the return carried Referer %q", back.header.Get("Referer"))
		}

		if back.header.Get("X-Custom") == "" || back.header.Get("Authorization") == "" {
			t.Errorf("the return lost what Go builds for the first origin: %v", back.header)
		}
		if got := carries(b.seen()[0].header, "MARK"); len(got) > 0 {
			t.Errorf("B received %v", got)
		}
	})
	t.Run("after Go's own suppression", func(t *testing.T) {
		var a *origin
		b := newOrigin(t, func(*http.Request) (int, string) { return http.StatusFound, a.srv.URL + "/back" })
		a = newOrigin(t, func(r *http.Request) (int, string) {
			if r.URL.Path == "/back" {
				return http.StatusOK, ""
			}
			return http.StatusFound, strings.Replace(b.srv.URL, "127.0.0.1", "localhost", 1) + "/b"
		})
		req, _ := http.NewRequest(http.MethodGet, a.srv.URL+"/start", nil)
		req.Header.Set("X-Custom", "custom MARK")
		req.Header.Set("Authorization", "Bearer MARK")
		req.Header.Set("Cookie", "c=MARK")
		resp, err := GuardedClient(5*time.Second, admitAll, nil).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		back := a.seen()[1]
		if back.header.Get("Authorization") != "" || back.header.Get("Cookie") != "" {
			t.Errorf("the return carried what Go had dropped: %v", back.header)
		}
		if back.header.Get("Referer") != "" {
			t.Errorf("the return carried Referer")
		}
	})
	t.Run("a method change", func(t *testing.T) {
		a := newOrigin(t, func(r *http.Request) (int, string) {
			switch r.URL.Path {
			case "/post":
				return http.StatusSeeOther, "/get"
			case "/get":
				return http.StatusFound, "/back"
			}
			return http.StatusOK, ""
		})
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+"/post", strings.NewReader("payload"))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := GuardedClient(5*time.Second, admitAll, nil).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the chain ended %d, want 200 at /back", resp.StatusCode)
		}
		hs := a.seen()
		if len(hs) != 3 || hs[0].path != "/post" || hs[1].path != "/get" || hs[2].path != "/back" {
			t.Fatalf("A saw %d request(s), want /post, /get and /back", len(hs))
		}
		for _, h := range hs[1:] {
			if h.method != http.MethodGet || h.body != "" || h.header.Get("Content-Type") != "" {
				t.Errorf("%s after the 303: %s, body %q, Content-Type %q", h.path, h.method, h.body, h.header.Get("Content-Type"))
			}
		}
	})
}

func TestTheOriginIsSchemeHostAndEffectivePort(t *testing.T) {
	u := func(s string) *url.URL { v, _ := url.Parse(s); return v }
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"https://h/x", "https://h:443/y", true},
		{"https://H/", "https://h/", true},
		{"http://h/", "http://h:80/", true},
		{"https://h", "https://h:8443", false},
		{"http://h", "https://h", false},
		{"https://h", "https://g", false},
		{"https://h:0443/", "https://h/", true},
		{"http://h:080/", "http://h/", true},
		{"https://h:/", "https://h/", false},
		{"https://h:99999/", "https://h:99999/", false},
		{"ftp://h/", "ftp://h/", false},
	} {
		if got := sameOrigin(u(c.a), u(c.b)); got != c.same {
			t.Errorf("sameOrigin(%s, %s) = %t, want %t", c.a, c.b, got, c.same)
		}
	}
}

func TestABodyIsNotFollowedToAnotherOrigin(t *testing.T) {
	b := newOrigin(t, func(*http.Request) (int, string) { return http.StatusOK, "" })
	a := newOrigin(t, func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/away":
			return http.StatusTemporaryRedirect, b.srv.URL + "/b"
		case "/here":
			return http.StatusTemporaryRedirect, "/again"
		}
		return http.StatusOK, ""
	})
	post := func(path string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, a.srv.URL+path, strings.NewReader("payload"))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := GuardedClient(5*time.Second, admitAll, nil).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if resp := post("/away"); resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") == "" {
		t.Errorf("a body to another origin: status %d, want the 307 itself with its Location", resp.StatusCode)
	}
	if n := len(b.seen()); n != 0 {
		t.Errorf("the other origin received %d request(s)", n)
	}
	if resp := post("/here"); resp.StatusCode != http.StatusOK {
		t.Errorf("a body to the same origin: status %d, want it followed", resp.StatusCode)
	}
	again := a.seen()[len(a.seen())-1]
	if again.path != "/again" || again.body != "payload" || again.header.Get("Content-Type") != "text/plain" {
		t.Errorf("the same-origin 307: %s, body %q, Content-Type %q", again.path, again.body, again.header.Get("Content-Type"))
	}
}

func TestARefusedHopStaysTheGuardsTypedRefusal(t *testing.T) {
	b := newOrigin(t, func(*http.Request) (int, string) { return http.StatusOK, "" })
	a := newOrigin(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			return http.StatusTemporaryRedirect, b.srv.URL + "/b"
		}
		return http.StatusFound, b.srv.URL + "/b"
	})
	refuseB := func(_ context.Context, raw string) error {
		if strings.HasPrefix(raw, b.srv.URL) {
			return fmt.Errorf("%w: test refuses B", ErrEgressBlocked)
		}
		return nil
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader("payload")
		}
		req, _ := http.NewRequest(method, a.srv.URL+"/start", body)
		resp, err := GuardedClient(5*time.Second, refuseB, nil).Do(req)
		if err == nil {
			resp.Body.Close()
			t.Errorf("%s: the refused hop was answered with %d", method, resp.StatusCode)
			continue
		}
		if !errors.Is(err, ErrEgressBlocked) {
			t.Errorf("%s: %v is not ErrEgressBlocked", method, err)
		}
	}
	if n := len(b.seen()); n != 0 {
		t.Errorf("the refused origin received %d request(s)", n)
	}
}
