package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

func TestRing5AdmissionReportsTheSignedArtifact(t *testing.T) {
	origin := genesistest.Ring5Server(t)
	const bundlePath = "/v1/ring5/bundle"
	const manifestPath = "/v1/ring5/manifest"
	bodies := make(map[string][]byte)
	for _, path := range []string{"/v1/ring5/pubkey.bundle", bundlePath, manifestPath} {
		resp, err := http.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || len(b) == 0 {
			t.Fatalf("fixture %s: status %d, read error %v, length %d", path, resp.StatusCode, err, len(b))
		}
		bodies[path] = b
	}
	var manifest struct {
		Payload struct {
			Version string `json:"artifact_version"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(bodies[manifestPath], &manifest); err != nil || manifest.Payload.Version == "" {
		t.Fatalf("no version in signed manifest: %v", err)
	}
	bundle := bodies[bundlePath]
	want := fmt.Sprintf("version %s, bundle sha256:%x", manifest.Payload.Version, sha256.Sum256(bundle))
	var env sigenvelope.Envelope
	if err := json.Unmarshal(bundle, &env); err != nil || len(env.Signatures) == 0 || len(env.Signatures[0].SigB64) == 0 {
		t.Fatalf("missing bundle signature: %v", err)
	}
	sig := env.Signatures[0].SigB64
	if bytes.Count(bundle, []byte(sig)) != 1 {
		t.Fatal("signature bytes are not unique in fixture")
	}
	pos := bytes.Index(bundle, []byte(sig))
	corrupt := bytes.Clone(bundle)
	if corrupt[pos] == 'A' {
		corrupt[pos] = 'B'
	} else {
		corrupt[pos] = 'A'
	}
	for _, tc := range []struct {
		name           string
		first, damaged bool
	}{
		{"first boot admitted", true, false}, {"existing identity admitted", false, false},
		{"first boot refused", true, true}, {"existing identity refused", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fetched atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, ok := bodies[r.URL.Path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path == bundlePath {
					fetched.Add(1)
					if tc.damaged {
						b = corrupt
					}
				}
				_, _ = w.Write(b)
			}))
			defer srv.Close()
			capture := logsink.CaptureForTest(t)
			var a *App
			if tc.first {
				a, _ = newNetworkReturnApp(t, srv.URL)
				if err := a.startFirstboot(); err != nil {
					t.Fatal(err)
				}
			} else {
				dir, key, record, db := recordedBy(t, "Ring5 report", nil)
				cfg := safebootConfig(t, dir, "Ring5 report", key, record, db)
				cfg.Genesis.FirewallURL, cfg.Genesis.FetchAttempts = srv.URL, 1
				a = New(cfg)
				if err := a.startLive(); err != nil {
					t.Fatal(err)
				}
			}
			defer stopApp(t, a)
			if n := fetched.Load(); n != 1 {
				t.Fatalf("bundle requested %d times, want once", n)
			}
			if verified := a.currentFounding().ring5Content != ""; verified == tc.damaged {
				t.Fatalf("admitted=%v on damaged=%v", verified, tc.damaged)
			}
			prefix := "Ring 5 fetched from " + srv.URL
			if tc.first {
				prefix = "Ring 5 verified ("
			}
			seen := 0
			for _, line := range strings.Split(capture.String(), "\n") {
				if strings.Contains(line, prefix) {
					seen++
					if !strings.Contains(line, want) {
						t.Errorf("admission line %q, want %q", line, want)
					}
				}
			}
			if tc.damaged {
				if seen != 0 || !capture.Contains("Ring 5 bundle verification failed") {
					t.Fatalf("damaged bundle: %d admission lines; bundle refusal observed=%v", seen, capture.Contains("Ring 5 bundle verification failed"))
				}
			} else if seen != 1 {
				t.Errorf("got %d admission lines, want one", seen)
			}
		})
	}
}
