package genesislive

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestARedirectedFetchIsRefusedWithNoSecondRequest(t *testing.T) {
	const token = "inert-test-token-not-a-genesis-token"
	var elsewhere, elsewhereWithToken, asked atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		if r.Header.Get("X-Genesis-Token") == token {
			elsewhereWithToken.Add(1)
		}
		_, _ = w.Write([]byte("reached"))
	}))
	t.Cleanup(target.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Redirect(w, r, target.URL+"/elsewhere", http.StatusFound)
	}))
	t.Cleanup(origin.Close)
	reset := func() { elsewhere.Store(0); elsewhereWithToken.Store(0); asked.Store(0) }

	b, err := Get(origin.URL+"/v1/bootstrap", token)
	t.Logf("ROW redirected, this package's client: %v, origin asked %d, elsewhere asked %d", err, asked.Load(), elsewhere.Load())
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") || b != nil {
		t.Fatalf("a redirected fetch must fail on the redirect itself: %q %v", b, err)
	}
	if asked.Load() != 1 || elsewhere.Load() != 0 {
		t.Fatalf("the redirect was followed: origin asked %d, elsewhere asked %d", asked.Load(), elsewhere.Load())
	}

	reset()
	b, err = Get(target.URL+"/v1/bootstrap", token)
	if err != nil || string(b) != "reached" || elsewhereWithToken.Load() != 1 {
		t.Fatalf("a direct fetch must still succeed with its token: %q %v (with token %d)", b, err, elsewhereWithToken.Load())
	}

	var torn atomic.Int64
	tornOrigin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		torn.Add(1)
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("rig: no hijacker")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 302 Found\r\nLocation: " + target.URL + "/elsewhere\r\nContent-Length: 100\r\nConnection: close\r\n\r\nshort")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(tornOrigin.Close)
	savedPause := pause
	var paused atomic.Int64
	pause = func(time.Duration) { paused.Add(1) }
	t.Cleanup(func() { pause = savedPause })
	reset()
	_, err = Get(tornOrigin.URL+"/v1/bootstrap", token)
	t.Logf("ROW a redirect with a torn body: %v, asked %d, paused %d, elsewhere %d", err, torn.Load(), paused.Load(), elsewhere.Load())
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") || torn.Load() != 1 || paused.Load() != 0 || elsewhere.Load() != 0 {
		t.Fatalf("a redirect whose body could not be read must be refused on its status with one request: %v, asked %d, paused %d", err, torn.Load(), paused.Load())
	}

	reset()
	saved := seam
	t.Cleanup(func() { seam = saved })
	seam = &http.Client{Transport: ownTransport()}
	_, _ = Get(origin.URL+"/v1/bootstrap", token)
	t.Logf("ROW control, no redirect policy: origin asked %d, elsewhere asked %d, with the token %d", asked.Load(), elsewhere.Load(), elsewhereWithToken.Load())
	if elsewhereWithToken.Load() != 1 {
		t.Fatalf("control: without the policy the redirect must reach the other server with the token, or this test shows nothing (elsewhere %d, with token %d)", elsewhere.Load(), elsewhereWithToken.Load())
	}
}
