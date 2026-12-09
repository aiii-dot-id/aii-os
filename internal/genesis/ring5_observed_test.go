package genesis

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	slh "github.com/trailofbits/go-slh-dsa/slh_dsa"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

type ring5TestSigner struct {
	env   *sigenvelope.PublicKeyEnvelope
	ml    *crypto.KeyPair
	slhSk *slh.SecretKey
}

type ring5TestAuthority struct {
	root       *ring5TestSigner
	rogueRoot  *ring5TestSigner
	k1         *ring5TestSigner
	k2         *ring5TestSigner
	k3         *ring5TestSigner
	k1Chain    []byte
	k2Chain    []byte
	k3Chain    []byte
	rogueChain []byte
	baseNow    time.Time
}

var (
	sharedRing5AuthOnce sync.Once
	sharedRing5Auth     *ring5TestAuthority
	sharedRing5AuthErr  error
)

func testRing5Authority(t *testing.T) *ring5TestAuthority {
	t.Helper()
	sharedRing5AuthOnce.Do(func() {
		sharedRing5Auth, sharedRing5AuthErr = buildRing5TestAuthority()
	})
	if sharedRing5AuthErr != nil {
		t.Fatalf("build ring5 test authority: %v", sharedRing5AuthErr)
	}
	return sharedRing5Auth
}

func makeTestSigner(keyID, keyType string, notBefore, expiresAt time.Time) (*ring5TestSigner, error) {
	ml, err := crypto.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	slhSkVal, slhPub, err := slh.SLHKeygen(slh.SlhDsaSha2_256s())
	if err != nil {
		return nil, err
	}
	slhPubB64 := base64.StdEncoding.EncodeToString(slhPub.Bytes())
	env := &sigenvelope.PublicKeyEnvelope{
		V:         1,
		Kind:      "aiii.server_key.public",
		KeyID:     keyID,
		KeyType:   keyType,
		Profile:   crypto.ProfileRoot,
		CreatedAt: notBefore.Format(time.RFC3339),
		NotBefore: notBefore.Format(time.RFC3339),
		ExpiresAt: expiresAt.Format(time.RFC3339),
		Keys: []sigenvelope.PublicKeyMaterial{
			{
				Alg:                  crypto.SigAlg,
				PublicKeyB64:         ml.PublicKeyB64(),
				PublicKeyFingerprint: sigenvelope.PublicKeyFingerprint(crypto.SigAlg, keyID, ml.PublicKeyB64()),
			},
			{
				Alg:                  crypto.SLHAlg,
				PublicKeyB64:         slhPubB64,
				PublicKeyFingerprint: sigenvelope.PublicKeyFingerprint(crypto.SLHAlg, keyID, slhPubB64),
			},
		},
	}
	return &ring5TestSigner{env: env, ml: ml, slhSk: &slhSkVal}, nil
}

func (s *ring5TestSigner) sign(artifactKind string, payload []byte) ([]byte, error) {
	canonicalPayload, err := canonicaljson.CanonicalizeV1(payload)
	if err != nil {
		return nil, err
	}
	payloadSHA := sigenvelope.SHA256Prefixed(canonicalPayload)
	entries := make([]sigenvelope.SignatureEntry, 0, 2)
	for _, alg := range []string{crypto.SigAlg, crypto.SLHAlg} {
		mat, ok := s.env.FindPublicKey(alg)
		if !ok {
			return nil, errors.New("missing key material for " + alg)
		}
		in := sigenvelope.SignatureInput(artifactKind, crypto.ProfileRoot, alg, s.env.KeyID, mat.PublicKeyFingerprint, payloadSHA)
		var sig []byte
		switch alg {
		case crypto.SigAlg:
			sig, err = crypto.Sign(s.ml, []byte(in))
		case crypto.SLHAlg:
			sig, err = s.slhSk.Sign(rand.Reader, []byte(in), nil)
		}
		if err != nil {
			return nil, err
		}
		entries = append(entries, sigenvelope.SignatureEntry{
			Alg:                  alg,
			KeyID:                s.env.KeyID,
			PublicKeyFingerprint: mat.PublicKeyFingerprint,
			SignatureInputSHA256: sigenvelope.SHA256Prefixed([]byte(in)),
			SigB64:               base64.StdEncoding.EncodeToString(sig),
		})
	}
	return json.Marshal(sigenvelope.Envelope{
		ArtifactKind:     artifactKind,
		Payload:          payload,
		PayloadSHA256:    payloadSHA,
		Canonicalization: sigenvelope.CanonicalizationV1,
		SignatureProfile: crypto.ProfileRoot,
		Signatures:       entries,
	})
}

func buildRing5TestAuthority() (*ring5TestAuthority, error) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	root, err := makeTestSigner("aiii_platform_testroot", "platform", base.Add(-24*time.Hour), base.Add(365*24*time.Hour))
	if err != nil {
		return nil, err
	}
	rogue, err := makeTestSigner("aiii_platform_rogue", "platform", base.Add(-24*time.Hour), base.Add(365*24*time.Hour))
	if err != nil {
		return nil, err
	}
	k1, err := makeTestSigner("aiii_ring5_20261120_k1", "ring5", base.Add(-time.Hour), base.Add(2*time.Hour))
	if err != nil {
		return nil, err
	}
	k2, err := makeTestSigner("aiii_ring5_20261120_k2", "ring5", base.Add(-time.Hour), base.Add(24*time.Hour))
	if err != nil {
		return nil, err
	}
	k3, err := makeTestSigner("aiii_ring5_20261120_k3", "ring5", base.Add(-time.Hour), base.Add(24*time.Hour))
	if err != nil {
		return nil, err
	}
	signChain := func(signer, domain *ring5TestSigner) ([]byte, error) {
		raw, err := json.Marshal(domain.env)
		if err != nil {
			return nil, err
		}
		return signer.sign("ring5.pubkey", raw)
	}
	k1Chain, err := signChain(root, k1)
	if err != nil {
		return nil, err
	}
	k2Chain, err := signChain(root, k2)
	if err != nil {
		return nil, err
	}
	k3Chain, err := signChain(root, k3)
	if err != nil {
		return nil, err
	}
	rogueChain, err := signChain(rogue, k1)
	if err != nil {
		return nil, err
	}
	return &ring5TestAuthority{
		root: root, rogueRoot: rogue, k1: k1, k2: k2, k3: k3,
		k1Chain: k1Chain, k2Chain: k2Chain, k3Chain: k3Chain, rogueChain: rogueChain,
		baseNow: base,
	}, nil
}

type ring5ServedSet struct {
	chain    []byte
	bundle   []byte
	manifest []byte
	hash     string
}

func (a *ring5TestAuthority) mintSet(t *testing.T, signer *ring5TestSigner, chain []byte, versionLabel, posture string, notBefore, expiresAt time.Time, supersedes, revokedHashes, revokedKeys []string) ring5ServedSet {
	t.Helper()
	bundlePayload, err := json.Marshal(map[string]any{
		"purpose":       "security-posture",
		"ring5_version": 1,
		"ordinal":       1,
		"timestamp":     a.baseNow.Unix(),
		"posture":       posture,
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := signer.sign("ring5.bundle", bundlePayload)
	if err != nil {
		t.Fatal(err)
	}
	bundleHash := sigenvelope.SHA256Prefixed(bundle)
	manifestPayload, err := json.Marshal(ring5Manifest{
		Kind:                     "ring5.manifest",
		SchemaVersion:            1,
		ArtifactVersion:          versionLabel,
		ArtifactHash:             bundleHash,
		KeyID:                    signer.env.KeyID,
		SignatureProfile:         crypto.ProfileRoot,
		NotBefore:                notBefore.Format(time.RFC3339),
		ExpiresAt:                expiresAt.Format(time.RFC3339),
		Critical:                 true,
		SupersedesArtifactHashes: supersedes,
		RevokedArtifactHashes:    revokedHashes,
		RevokedKeyIDs:            revokedKeys,
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := signer.sign("ring5.manifest", manifestPayload)
	if err != nil {
		t.Fatal(err)
	}
	return ring5ServedSet{chain: chain, bundle: bundle, manifest: manifest, hash: bundleHash}
}

func serveRing5Set(t *testing.T, initial ring5ServedSet) (string, func(ring5ServedSet)) {
	t.Helper()
	var mu sync.RWMutex
	cur := initial
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		s := cur
		mu.RUnlock()
		switch r.URL.Path {
		case "/v1/ring5/pubkey.bundle":
			_, _ = w.Write(s.chain)
		case "/v1/ring5/bundle":
			_, _ = w.Write(s.bundle)
		case "/v1/ring5/manifest":
			_, _ = w.Write(s.manifest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func(next ring5ServedSet) {
		mu.Lock()
		cur = next
		mu.Unlock()
	}
}

func newTestObservedClient(auth *ring5TestAuthority, url, dir string, now time.Time) *GenesisClient {
	c := NewClient("", url, "").WithPatience(1, 5*time.Second)
	if dir != "" {
		c = c.WithRing5ObservedDir(dir)
	}
	c.SetTrustRootForTest(auth.root.env)
	c.clock = func() time.Time { return now }
	return c
}

func TestRing5ObservedPersistsPostCutRetirementAndRevocationAcrossRestart(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()

	s1 := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-1", "Ring 5 posture v1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), nil, nil, nil)
	s2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-2", "Ring 5 posture v2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), []string{s1.hash}, nil, []string{auth.k1.env.KeyID})
	s1OnK2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-1b", "Ring 5 posture v1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	s2RetiresS1OnK2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-3", "Ring 5 posture v3", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), []string{s1.hash, s1OnK2.hash}, nil, []string{auth.k1.env.KeyID})

	url, swap := serveRing5Set(t, s2RetiresS1OnK2)

	res, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5()
	if err != nil {
		t.Fatalf("first fetch of current set failed: %v", err)
	}
	if res.Content != "Ring 5 posture v3" {
		t.Fatalf("content = %q", res.Content)
	}
	if _, err := os.Stat(filepath.Join(dir, Ring5ObservedFileName)); err != nil {
		t.Fatalf("%s not created: %v", Ring5ObservedFileName, err)
	}

	swap(s1)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5KeyRevoked) {
		t.Fatalf("replayed revoked key K1 after restart: got %v, want ErrRing5KeyRevoked", err)
	}

	swap(s1OnK2)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
		t.Fatalf("replayed retired bundle after restart: got %v, want ErrRing5Superseded", err)
	}

	unbound := newTestObservedClient(auth, url, "", auth.baseNow)
	if _, _, err := unbound.FetchRing5WithRetirement(); err != nil {
		t.Fatalf("unbound release floor reader was affected by host-local sidecar: %v", err)
	}
	_ = s2
}

func TestRing5ObservedExpiredSignerAndManifestDoNotBlockFreshBootOrEraseRetirements(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()

	h0 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-0", "Ring 5 posture v0", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	m1 := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-1", "Ring 5 posture v1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{h0.hash}, nil, nil)

	h2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-2", "Ring 5 posture v2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)

	url, swap := serveRing5Set(t, m1)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
		t.Fatalf("initial observation under K1 failed: %v", err)
	}

	later := auth.baseNow.Add(4 * time.Hour)

	swap(h2)
	if res, err := newTestObservedClient(auth, url, dir, later).FetchRing5(); err != nil || res.Content != "Ring 5 posture v2" {
		t.Fatalf("fresh boot blocked by expired historical observation: res=%v err=%v", res, err)
	}

	swap(h0)
	if _, err := newTestObservedClient(auth, url, dir, later).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
		t.Fatalf("retirement of H0 erased after signer/manifest expiry: got %v, want ErrRing5Superseded", err)
	}

	swap(m1)
	if _, err := newTestObservedClient(auth, url, dir, later).FetchRing5(); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired signer K1 admitted on live fetch: got %v", err)
	}
}

func TestRing5ObservedLaterSignerRevocationKeepsPriorRetirements(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()

	h0 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-0", "Ring 5 posture v0", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	m1 := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-1", "Ring 5 posture v1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{h0.hash}, nil, nil)
	h1 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-1c", "Ring 5 posture v1c", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	m2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-2", "Ring 5 posture v2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), []string{h1.hash}, nil, []string{auth.k1.env.KeyID})

	url, swap := serveRing5Set(t, m1)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
		t.Fatalf("observe M1 failed: %v", err)
	}
	swap(m2)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
		t.Fatalf("observe M2 revoking K1 failed: %v", err)
	}

	swap(m1)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5KeyRevoked) {
		t.Fatalf("revoked K1: got %v, want ErrRing5KeyRevoked", err)
	}
	swap(h1)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
		t.Fatalf("retired H1: got %v, want ErrRing5Superseded", err)
	}
	swap(h0)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
		t.Fatalf("H0 retired by later-revoked K1: got %v, want ErrRing5Superseded", err)
	}
}

func TestRing5ObservedMutuallyRevokingAuthenticatedSetVsSequentialAdmission(t *testing.T) {
	auth := testRing5Authority(t)

	h1 := auth.mintSet(t, auth.k3, auth.k3Chain, "2026.11.20-h1", "Ring 5 posture h1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	h2 := auth.mintSet(t, auth.k3, auth.k3Chain, "2026.11.20-h2", "Ring 5 posture h2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	h3 := auth.mintSet(t, auth.k3, auth.k3Chain, "2026.11.20-h3", "Ring 5 posture h3", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)

	m1 := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-m1", "Ring 5 posture m1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{h1.hash}, nil, []string{auth.k2.env.KeyID})
	m2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-m2", "Ring 5 posture m2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), []string{h2.hash}, nil, []string{auth.k1.env.KeyID})

	rec1 := ring5ObservedRecord{
		PubkeyBundle:   base64.StdEncoding.EncodeToString(m1.chain),
		ManifestBundle: base64.StdEncoding.EncodeToString(m1.manifest),
	}
	rec2 := ring5ObservedRecord{
		PubkeyBundle:   base64.StdEncoding.EncodeToString(m2.chain),
		ManifestBundle: base64.StdEncoding.EncodeToString(m2.manifest),
	}

	for _, tc := range []struct {
		name string
		obs  []ring5ObservedRecord
	}{
		{"order M1 then M2", []ring5ObservedRecord{rec1, rec2}},
		{"order M2 then M1", []ring5ObservedRecord{rec2, rec1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			raw, err := json.Marshal(ring5ObservedDoc{SchemaVersion: 1, Observations: tc.obs})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, Ring5ObservedFileName), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			url, swap := serveRing5Set(t, m1)
			if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5KeyRevoked) {
				t.Fatalf("K1: got %v, want ErrRing5KeyRevoked", err)
			}
			swap(m2)
			if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5KeyRevoked) {
				t.Fatalf("K2: got %v, want ErrRing5KeyRevoked", err)
			}
			swap(h1)
			if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
				t.Fatalf("H1: got %v, want ErrRing5Superseded", err)
			}
			swap(h2)
			if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
				t.Fatalf("H2: got %v, want ErrRing5Superseded", err)
			}
			swap(h3)
			if res, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil || res.Content != "Ring 5 posture h3" {
				t.Fatalf("K3+H3 should admit: res=%v err=%v", res, err)
			}
		})
	}

	t.Run("sequential live admission K1 then K2", func(t *testing.T) {
		dir := t.TempDir()
		url, swap := serveRing5Set(t, m1)
		if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
			t.Fatalf("first sequential admission K1 failed: %v", err)
		}
		swap(m2)
		if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5KeyRevoked) {
			t.Fatalf("second sequential admission K2: got %v, want ErrRing5KeyRevoked", err)
		}

		swap(m1)
		if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
			t.Fatalf("K1 should still admit after rejected M2: %v", err)
		}
	})
}

func TestRing5ObservedConcurrentNoLostUpdatesAndInFlightRevocation(t *testing.T) {
	auth := testRing5Authority(t)

	t.Run("disjoint concurrent observations keep both", func(t *testing.T) {
		dir := t.TempDir()
		hOld := auth.mintSet(t, auth.k3, auth.k3Chain, "2026.11.20-old", "Ring 5 old", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
		mA := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-a", "Ring 5 A", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{hOld.hash}, nil, nil)
		mB := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-b", "Ring 5 B", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, []string{"aiii_ring5_20260101_retired9"})

		urlA, _ := serveRing5Set(t, mA)
		urlB, _ := serveRing5Set(t, mB)

		var arrived sync.WaitGroup
		arrived.Add(2)
		release := make(chan struct{})
		barrier := func() {
			arrived.Done()
			<-release
		}

		cA := newTestObservedClient(auth, urlA, dir, auth.baseNow)
		cA.beforeObservedLock = barrier
		cB := newTestObservedClient(auth, urlB, dir, auth.baseNow)
		cB.beforeObservedLock = barrier

		errCh := make(chan error, 2)
		go func() { _, err := cA.FetchRing5(); errCh <- err }()
		go func() { _, err := cB.FetchRing5(); errCh <- err }()
		arrived.Wait()
		close(release)

		for i := 0; i < 2; i++ {
			if err := <-errCh; err != nil {
				t.Fatalf("concurrent fetch %d failed: %v", i, err)
			}
		}

		floor, err := loadRing5Observed(dir, auth.root.env)
		if err != nil {
			t.Fatalf("reload observed floor: %v", err)
		}
		if !floor.hasRetiredHash(hOld.hash) {
			t.Fatalf("lost update: retired hash %s missing after concurrent writes", hOld.hash)
		}
		if !floor.hasRevokedKey("aiii_ring5_20260101_retired9") {
			t.Fatalf("lost update: revoked key missing after concurrent writes")
		}
	})

	t.Run("revocation persisted while another fetch is in flight refuses under lock", func(t *testing.T) {
		dir := t.TempDir()
		hOld := auth.mintSet(t, auth.k3, auth.k3Chain, "2026.11.20-old2", "Ring 5 old2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
		m1 := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-k1", "Ring 5 K1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{hOld.hash}, nil, nil)
		m2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-k2", "Ring 5 K2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, []string{auth.k1.env.KeyID})

		url1, _ := serveRing5Set(t, m1)
		url2, _ := serveRing5Set(t, m2)

		paused := make(chan struct{})
		resume := make(chan struct{})
		c1 := newTestObservedClient(auth, url1, dir, auth.baseNow)
		c1.beforeObservedLock = func() {
			close(paused)
			<-resume
		}

		err1Ch := make(chan error, 1)
		go func() {
			_, err := c1.FetchRing5()
			err1Ch <- err
		}()
		<-paused

		if _, err := newTestObservedClient(auth, url2, dir, auth.baseNow).FetchRing5(); err != nil {
			t.Fatalf("c2 revoking K1 failed: %v", err)
		}
		close(resume)

		if err := <-err1Ch; !errors.Is(err, ErrRing5KeyRevoked) {
			t.Fatalf("in-flight fetch under just-revoked K1: got %v, want ErrRing5KeyRevoked", err)
		}
		floor, err := loadRing5Observed(dir, auth.root.env)
		if err != nil {
			t.Fatalf("reload observed floor: %v", err)
		}
		if floor.hasRetiredHash(hOld.hash) {
			t.Fatal("refused in-flight K1 observation was persisted despite revocation")
		}
	})
}

func TestRing5ObservedTamperAndCorruptSidecarFailClosed(t *testing.T) {
	auth := testRing5Authority(t)
	hCur := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-cur", "Ring 5 cur", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	mRogue := auth.mintSet(t, auth.k1, auth.rogueChain, "2026.11.20-rogue", "Ring 5 rogue", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{"sha256:" + strings.Repeat("b", 64)}, nil, nil)
	mEmpty := auth.mintSet(t, auth.k1, auth.k1Chain, "2026.11.20-empty", "Ring 5 empty", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), nil, nil, nil)

	url, _ := serveRing5Set(t, hCur)

	rogueDoc, _ := json.Marshal(ring5ObservedDoc{
		SchemaVersion: 1,
		Observations: []ring5ObservedRecord{{
			PubkeyBundle:   base64.StdEncoding.EncodeToString(mRogue.chain),
			ManifestBundle: base64.StdEncoding.EncodeToString(mRogue.manifest),
		}},
	})
	emptyRetDoc, _ := json.Marshal(ring5ObservedDoc{
		SchemaVersion: 1,
		Observations: []ring5ObservedRecord{{
			PubkeyBundle:   base64.StdEncoding.EncodeToString(mEmpty.chain),
			ManifestBundle: base64.StdEncoding.EncodeToString(mEmpty.manifest),
		}},
	})

	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"truncated json", []byte(`{"schema_version":1,"observations":[`)},
		{"unknown field", []byte(`{"schema_version":1,"observations":[],"extra":true}`)},
		{"wrong schema version", []byte(`{"schema_version":2,"observations":[]}`)},
		{"rogue root signature", rogueDoc},
		{"observation with no retirements", emptyRetDoc},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, Ring5ObservedFileName), tc.raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err == nil {
				t.Fatalf("tampered/corrupt sidecar (%s) was silently ignored", tc.name)
			}
		})
	}

	t.Run("non-directory parent path fails closed", func(t *testing.T) {
		notDir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := newTestObservedClient(auth, url, notDir, auth.baseNow).FetchRing5(); err == nil {
			t.Fatal("non-directory observed dir was treated as absent")
		}
	})
}

func TestRing5ObservedWriteReplaceSyncErrorWithPublishedTrueFailsClosedAndNextReadReconciles(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()

	hOld := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-sync-old", "Ring 5 sync old", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	mNew := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-sync-new", "Ring 5 sync new", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), []string{hOld.hash}, nil, nil)

	url, swap := serveRing5Set(t, mNew)

	origWrite := writeRing5ObservedFile
	t.Cleanup(func() { writeRing5ObservedFile = origWrite })
	simSyncErr := errors.New("simulated directory sync failure")
	writeRing5ObservedFile = func(path string, data []byte, perm os.FileMode) (bool, error) {
		published, err := atomicfile.WriteReplace(path, data, perm)
		if err != nil {
			return published, err
		}
		if !published {
			return false, errors.New("expected WriteReplace to publish file before simulated sync error")
		}
		return true, simSyncErr
	}

	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, simSyncErr) {
		t.Fatalf("WriteReplace(published=true, err!=nil) did not fail admission closed: got %v, want %v", err, simSyncErr)
	}

	writeRing5ObservedFile = origWrite
	swap(hOld)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
		t.Fatalf("next read did not reconcile visible sidecar on disk: got %v, want ErrRing5Superseded", err)
	}
}

type countingReadCloser struct {
	io.ReadCloser
	n *atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if n > 0 {
		c.n.Add(int64(n))
	}
	return n, err
}

func TestRing5ObservedRenewalsWithSameDenySetDoNotGrowSidecarAndLaterNewRevocationPersists(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()

	hOld1 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-ren-old1", "old 1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	hOld2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-ren-old2", "old 2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)

	m1 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-ren-1", "renewal 1", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), []string{hOld1.hash}, nil, nil)
	m2 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-ren-2", "renewal 2", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(18*time.Hour), []string{hOld1.hash}, nil, nil)
	m3 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-ren-3", "renewal 3", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(24*time.Hour), []string{hOld1.hash}, nil, nil)

	m4 := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-ren-4", "new rev", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(30*time.Hour), []string{hOld1.hash}, []string{hOld2.hash}, nil)

	url, swap := serveRing5Set(t, m1)
	readCount := func() int {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, Ring5ObservedFileName))
		if err != nil {
			t.Fatalf("read sidecar: %v", err)
		}
		var doc ring5ObservedDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal sidecar: %v", err)
		}
		return len(doc.Observations)
	}

	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
		t.Fatalf("admit m1: %v", err)
	}
	if got := readCount(); got != 1 {
		t.Fatalf("after m1: observations=%d, want 1", got)
	}

	swap(m2)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
		t.Fatalf("admit renewal m2: %v", err)
	}
	if got := readCount(); got != 1 {
		t.Fatalf("equivalent renewal m2 grew sidecar: observations=%d, want 1", got)
	}

	raceDir := t.TempDir()
	swap(m1)
	cRace := newTestObservedClient(auth, url, raceDir, auth.baseNow)
	cRace.beforeObservedLock = func() {

		url3, _ := serveRing5Set(t, m3)
		if _, err := newTestObservedClient(auth, url3, raceDir, auth.baseNow).FetchRing5(); err != nil {
			t.Errorf("concurrent equivalent m3 failed: %v", err)
		}
	}
	if _, err := cRace.FetchRing5(); err != nil {
		t.Fatalf("raced equivalent renewal m1 failed: %v", err)
	}
	rawRace, err := os.ReadFile(filepath.Join(raceDir, Ring5ObservedFileName))
	if err != nil {
		t.Fatalf("read race sidecar: %v", err)
	}
	var raceDoc ring5ObservedDoc
	if err := json.Unmarshal(rawRace, &raceDoc); err != nil {
		t.Fatalf("unmarshal race sidecar: %v", err)
	}
	if len(raceDoc.Observations) != 1 {
		t.Fatalf("write-lock deduplication failed on raced equivalent renewal: observations=%d, want 1", len(raceDoc.Observations))
	}

	swap(m4)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); err != nil {
		t.Fatalf("admit m4 with new revocation: %v", err)
	}
	if got := readCount(); got != 2 {
		t.Fatalf("after genuinely new revocation m4: observations=%d, want 2", got)
	}
	swap(hOld2)
	if _, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5(); !errors.Is(err, ErrRing5Superseded) {
		t.Fatalf("fresh client after restart did not enforce newly persisted hOld2 revocation: got %v, want ErrRing5Superseded", err)
	}
}

func TestRing5ObservedOversizedSidecarStopsAtLimitPlusOne(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()
	m := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-cap", "cap check", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)
	url, _ := serveRing5Set(t, m)

	bigSize := maxRing5ObservedBytes + (1 << 20)
	if err := os.WriteFile(filepath.Join(dir, Ring5ObservedFileName), make([]byte, bigSize), 0o600); err != nil {
		t.Fatal(err)
	}

	var bytesRead atomic.Int64
	origOpen := openRing5ObservedFile
	t.Cleanup(func() { openRing5ObservedFile = origOpen })
	openRing5ObservedFile = func(path string) (io.ReadCloser, error) {
		rc, err := origOpen(path)
		if err != nil {
			return nil, err
		}
		return &countingReadCloser{ReadCloser: rc, n: &bytesRead}, nil
	}

	_, err := newTestObservedClient(auth, url, dir, auth.baseNow).FetchRing5()
	if !errors.Is(err, ErrRing5Observed) {
		t.Fatalf("oversized sidecar err = %v, want ErrRing5Observed", err)
	}
	if got := bytesRead.Load(); got == 0 || got > int64(maxRing5ObservedBytes+1) {
		t.Fatalf("oversized sidecar read %d bytes, want in (0, %d]", got, maxRing5ObservedBytes+1)
	}
}

func TestRing5ObservedClockExpiryDuringLockWaitRefusesLiveAdmission(t *testing.T) {
	auth := testRing5Authority(t)
	dir := t.TempDir()

	hOld := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-clk-old", "old", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(12*time.Hour), nil, nil, nil)

	mExpiring := auth.mintSet(t, auth.k2, auth.k2Chain, "2026.11.20-clk-exp", "expiring", auth.baseNow.Add(-time.Hour), auth.baseNow.Add(2*time.Hour), []string{hOld.hash}, nil, nil)
	url, _ := serveRing5Set(t, mExpiring)

	var clockMu sync.Mutex
	curNow := auth.baseNow
	c := newTestObservedClient(auth, url, dir, auth.baseNow)
	c.clock = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	c.beforeObservedLock = func() {
		clockMu.Lock()
		curNow = auth.baseNow.Add(3 * time.Hour)
		clockMu.Unlock()
	}

	_, err := c.FetchRing5()
	if err == nil {
		t.Fatal("manifest that expired before write-lock admission was admitted")
	}
	if errors.Is(err, ErrRing5Observed) {
		t.Fatalf("live expiry during lock wait was misclassified as ErrRing5Observed: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(dir, Ring5ObservedFileName)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("expired manifest wrote %s despite locked refusal: stat err=%v", Ring5ObservedFileName, serr)
	}
}
