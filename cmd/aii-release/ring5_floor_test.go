package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
)

func serveLiveRing5(t *testing.T, live *genesislive.Artifacts) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/ring5/pubkey.bundle":
			_, _ = w.Write(live.Ring5PubkeyBundle)
		case "/v1/ring5/bundle":
			_, _ = w.Write(live.Ring5Bundle)
		case "/v1/ring5/manifest":
			_, _ = w.Write(live.Ring5Manifest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func captureIO(t *testing.T, fn func(stdout, stderr *os.File) int) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	outF, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	errF, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		outF.Close()
		t.Fatal(err)
	}
	rc := fn(outF, errF)
	outName, errName := outF.Name(), errF.Name()
	_ = outF.Close()
	_ = errF.Close()
	outB, _ := os.ReadFile(outName)
	errB, _ := os.ReadFile(errName)
	return rc, string(outB), string(errB)
}

func runVerbCapture(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return captureIO(t, func(stdout, stderr *os.File) int {
		return run(args, stdout, stderr)
	})
}

func runRing5FloorWithCapture(t *testing.T, firewallURL string, candHashes, candKeys []string, args ...string) (int, string, string) {
	t.Helper()
	return captureIO(t, func(stdout, stderr *os.File) int {
		return runRing5FloorWith(args, firewallURL, candHashes, candKeys, stdout, stderr)
	})
}

func writeJSONFile(t *testing.T, dir, name string, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRing5FloorVerbEnforcesCumulativeUnionAndBindsManifest(t *testing.T) {
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 5 comes from the real servers and nowhere else: %v", err)
	}
	_, ret, err := genesis.VerifyRing5WithRetirement(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, genesis.PinnedRoot(), time.Now().UTC())
	if err != nil {
		t.Fatalf("live Ring 5 verification failed: %v", err)
	}
	url := serveLiveRing5(t, live)

	// Production CLI must reject alternate candidate lists and alternate firewall URLs
	// so a release cut can only certify the exact embedded lists against firewall.aiii.id.
	for _, tc := range []struct {
		name string
		flag string
	}{
		{"candidate retired hashes flag refused", "-candidate-retired-hashes"},
		{"candidate revoked keys flag refused", "-candidate-revoked-keys"},
		{"alternate firewall url flag refused", "-firewall-url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outFile := filepath.Join(t.TempDir(), "must-not-exist.json")
			rc, _, errS := runVerbCapture(t, "ring5-floor", tc.flag, "override", "-out", outFile)
			if rc != 2 || !strings.Contains(errS, "flag provided but not defined") {
				t.Fatalf("got rc=%d stderr=%q, want rc=2 undefined flag", rc, errS)
			}
			if _, err := os.Stat(outFile); !os.IsNotExist(err) {
				t.Fatalf("refused flag wrote output file %s", outFile)
			}
		})
	}

	liveHashes := append(slices.Clone(ret.SupersedesArtifactHashes), ret.RevokedArtifactHashes...)
	liveKeys := slices.Clone(ret.RevokedKeyIDs)
	priorHash := "sha256:" + strings.Repeat("9", 64)
	extraHash := "sha256:" + strings.Repeat("8", 64)
	priorKey := "aiii_ring5_20250101_k01"
	extraKey := "aiii_ring5_20250102_k02"

	dir := t.TempDir()

	// 1. First-release baseline passes and binds manifest sha256 + fields + lists.
	recPath := filepath.Join(dir, "baseline-record.json")
	rc, outS, errS := runRing5FloorWithCapture(t, url, liveHashes, liveKeys, "-out", recPath)
	if rc != 0 {
		t.Fatalf("baseline ring5-floor failed rc=%d stderr=%s", rc, errS)
	}
	wantManifestSHA := sha256.Sum256(live.Ring5Manifest)
	wantManifestHex := hex.EncodeToString(wantManifestSHA[:])
	if !strings.Contains(outS, "RING5_FLOOR_PASS manifest_sha256="+wantManifestHex) {
		t.Fatalf("unexpected stdout: %s", outS)
	}
	rawRec, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatalf("missing cut record: %v", err)
	}
	var rec ring5FloorRecord
	if err := json.Unmarshal(rawRec, &rec); err != nil {
		t.Fatalf("unmarshal cut record: %v", err)
	}
	if rec.LiveManifestSHA256 != wantManifestHex || rec.LiveArtifactHash != ret.ArtifactHash || rec.LiveKeyID != ret.KeyID || rec.BaselineNote == "" {
		t.Fatalf("cut record did not bind live manifest and baseline note: %+v", rec)
	}

	// 2. Cumulative successor retaining a prior hash + prior key no longer in live manifest passes.
	prevHashes := writeJSONFile(t, dir, "prev_hashes.json", map[string]any{"retired_artifact_hashes": []string{priorHash}})
	prevKeys := writeJSONFile(t, dir, "prev_keys.json", map[string]any{"revoked_key_ids": []string{priorKey}})
	unionHashes := append([]string{priorHash}, liveHashes...)
	unionKeys := append([]string{priorKey}, liveKeys...)
	succRecPath := filepath.Join(dir, "successor-record.json")
	rc, _, errS = runRing5FloorWithCapture(t, url, unionHashes, unionKeys,
		"-prev-retired-hashes", prevHashes,
		"-prev-revoked-keys", prevKeys,
		"-out", succRecPath)
	if rc != 0 {
		t.Fatalf("cumulative successor ring5-floor failed rc=%d stderr=%s", rc, errS)
	}

	// 3. Negative controls: every violation refuses and writes no record file.
	extraHashes := append([]string{priorHash, extraHash}, liveHashes...)
	extraKeys := append([]string{priorKey, extraKey}, liveKeys...)
	prevWithActiveHash := writeJSONFile(t, dir, "prev_active_hash.json", map[string]any{"retired_artifact_hashes": []string{ret.ArtifactHash, priorHash}})
	prevWithActiveKey := writeJSONFile(t, dir, "prev_active_key.json", map[string]any{"revoked_key_ids": []string{ret.KeyID, priorKey}})
	badSrv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(badSrv.Close)

	for _, tc := range []struct {
		name       string
		serverURL  string
		candHashes []string
		candKeys   []string
		args       []string
		want       string
	}{
		{
			name:       "dropped prior hash",
			serverURL:  url,
			candHashes: liveHashes,
			candKeys:   unionKeys,
			args:       []string{"-prev-retired-hashes", prevHashes, "-prev-revoked-keys", prevKeys},
			want:       "dropped previously shipped hash",
		},
		{
			name:       "dropped prior key",
			serverURL:  url,
			candHashes: unionHashes,
			candKeys:   liveKeys,
			args:       []string{"-prev-retired-hashes", prevHashes, "-prev-revoked-keys", prevKeys},
			want:       "dropped previously shipped key_id",
		},
		{
			name:       "extra unsubstantiated hash",
			serverURL:  url,
			candHashes: extraHashes,
			candKeys:   unionKeys,
			args:       []string{"-prev-retired-hashes", prevHashes, "-prev-revoked-keys", prevKeys},
			want:       "carries extra hash",
		},
		{
			name:       "extra unsubstantiated key",
			serverURL:  url,
			candHashes: unionHashes,
			candKeys:   extraKeys,
			args:       []string{"-prev-retired-hashes", prevHashes, "-prev-revoked-keys", prevKeys},
			want:       "carries extra key_id",
		},
		{
			name:       "active hash previously retired",
			serverURL:  url,
			candHashes: unionHashes,
			candKeys:   unionKeys,
			args:       []string{"-prev-retired-hashes", prevWithActiveHash, "-prev-revoked-keys", prevKeys},
			want:       "already retired in the previous release",
		},
		{
			name:       "active key previously revoked",
			serverURL:  url,
			candHashes: unionHashes,
			candKeys:   unionKeys,
			args:       []string{"-prev-retired-hashes", prevHashes, "-prev-revoked-keys", prevWithActiveKey},
			want:       "already revoked in the previous release",
		},
		{
			name:       "unreachable firewall",
			serverURL:  badSrv.URL,
			candHashes: liveHashes,
			candKeys:   liveKeys,
			args:       nil,
			want:       "fetch and verification failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outFile := filepath.Join(t.TempDir(), "should-not-exist.json")
			fullArgs := append(slices.Clone(tc.args), "-out", outFile)
			rc, _, errS := runRing5FloorWithCapture(t, tc.serverURL, tc.candHashes, tc.candKeys, fullArgs...)
			if rc == 0 || !strings.Contains(errS, tc.want) {
				t.Fatalf("got rc=%d stderr=%q, want non-zero containing %q", rc, errS, tc.want)
			}
			if _, err := os.Stat(outFile); !os.IsNotExist(err) {
				t.Fatalf("failed ring5-floor left output file %s", outFile)
			}
		})
	}
}

func TestRing5FloorVerbReportsWriteErrorVisibilityAndCause(t *testing.T) {
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 5 comes from the real servers and nowhere else: %v", err)
	}
	_, ret, err := genesis.VerifyRing5WithRetirement(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, genesis.PinnedRoot(), time.Now().UTC())
	if err != nil {
		t.Fatalf("live Ring 5 verification failed: %v", err)
	}
	url := serveLiveRing5(t, live)
	liveHashes := append(slices.Clone(ret.SupersedesArtifactHashes), ret.RevokedArtifactHashes...)
	liveKeys := slices.Clone(ret.RevokedKeyIDs)

	t.Run("published_with_replacement_error", func(t *testing.T) {
		prev := ring5FloorWriteRecord
		ring5FloorWriteRecord = func(path string, data []byte, perm os.FileMode) (bool, error) {
			return true, errors.New("remove previous backup failed")
		}
		t.Cleanup(func() { ring5FloorWriteRecord = prev })

		outFile := filepath.Join(t.TempDir(), "record.json")
		rc, outS, errS := runRing5FloorWithCapture(t, url, liveHashes, liveKeys, "-out", outFile)
		if rc != 1 {
			t.Fatalf("rc=%d, want 1 (stderr=%q)", rc, errS)
		}
		if outS != "" {
			t.Fatalf("stdout=%q, want empty on write error", outS)
		}
		if !strings.Contains(errS, "published; replacement reported an error") || !strings.Contains(errS, "remove previous backup failed") {
			t.Fatalf("stderr=%q, want visibility ('published; replacement reported an error') and underlying cause", errS)
		}
		if strings.Contains(errS, "not durable") || strings.Contains(errS, "not published") {
			t.Fatalf("stderr=%q must not misclassify published replacement error as not durable or not published", errS)
		}
	})

	t.Run("not_published_write_error", func(t *testing.T) {
		prev := ring5FloorWriteRecord
		ring5FloorWriteRecord = func(path string, data []byte, perm os.FileMode) (bool, error) {
			return false, errors.New("no space left on device")
		}
		t.Cleanup(func() { ring5FloorWriteRecord = prev })

		outFile := filepath.Join(t.TempDir(), "record.json")
		rc, outS, errS := runRing5FloorWithCapture(t, url, liveHashes, liveKeys, "-out", outFile)
		if rc != 1 {
			t.Fatalf("rc=%d, want 1 (stderr=%q)", rc, errS)
		}
		if outS != "" {
			t.Fatalf("stdout=%q, want empty on write error", outS)
		}
		if !strings.Contains(errS, "not published") || !strings.Contains(errS, "no space left on device") {
			t.Fatalf("stderr=%q, want visibility ('not published') and underlying cause", errS)
		}
		if strings.Contains(errS, "published;") || strings.Contains(errS, "not durable") {
			t.Fatalf("stderr=%q must not claim record was published on unpublished error", errS)
		}
	})

	t.Run("real_atomicfile_not_published_on_directory_target", func(t *testing.T) {
		targetDir := filepath.Join(t.TempDir(), "existing-dir")
		if err := os.Mkdir(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}
		rc, outS, errS := runRing5FloorWithCapture(t, url, liveHashes, liveKeys, "-out", targetDir)
		if rc != 1 {
			t.Fatalf("rc=%d, want 1 (stderr=%q)", rc, errS)
		}
		if outS != "" {
			t.Fatalf("stdout=%q, want empty on write error", outS)
		}
		if !strings.Contains(errS, "not published") {
			t.Fatalf("stderr=%q, want 'not published' when real atomicfile.WriteReplace fails before replacement", errS)
		}
	})
}
