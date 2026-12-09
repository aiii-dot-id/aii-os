package genesis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

func TestValidateRing5ManifestRefusesSelfSupersedingActiveHash(t *testing.T) {
	now := time.Now().UTC()
	bundle := []byte("bundle bytes")
	key := &publicKeyEnvelope{KeyID: "aiii_ring5_test"}
	m := ring5Manifest{
		Kind:                     "ring5.manifest",
		SchemaVersion:            1,
		ArtifactVersion:          "test-1",
		ArtifactHash:             sigenvelope.SHA256Prefixed(bundle),
		KeyID:                    key.KeyID,
		SignatureProfile:         crypto.ProfileRoot,
		NotBefore:                now.Add(-time.Hour).Format(time.RFC3339),
		ExpiresAt:                now.Add(time.Hour).Format(time.RFC3339),
		Critical:                 true,
		SupersedesArtifactHashes: []string{sigenvelope.SHA256Prefixed(bundle)},
	}
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	err = validateRing5Manifest(payload, bundle, key, now, version.Authored())
	if err == nil || !strings.Contains(err.Error(), "supersedes active") {
		t.Fatalf("got %v, want refusal naming supersedes active", err)
	}
}

func TestParseRing5RetiredFloorRefusesMalformedDocuments(t *testing.T) {
	h1 := "sha256:" + strings.Repeat("a", 64)
	h2 := "sha256:" + strings.Repeat("b", 64)

	got, err := ParseRing5RetiredFloor([]byte(`{"retired_artifact_hashes":["` + h2 + `","` + h1 + `"]}`))
	if err != nil {
		t.Fatalf("valid document refused: %v", err)
	}
	if !slices.Equal(got, []string{h1, h2}) {
		t.Fatalf("parsed hashes = %v, want sorted [%s %s]", got, h1, h2)
	}

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"missing array", `{}`, "required"},
		{"unknown field", `{"retired_artifact_hashes":[],"extra":true}`, "unknown field"},
		{"trailing content", `{"retired_artifact_hashes":[]}{}`, "trailing"},
		{"missing prefix", `{"retired_artifact_hashes":["` + strings.Repeat("a", 64) + `"]}`, "invalid artifact hash"},
		{"uppercase hex", `{"retired_artifact_hashes":["sha256:` + strings.Repeat("A", 64) + `"]}`, "non-lower-hex"},
		{"duplicate hash", `{"retired_artifact_hashes":["` + h1 + `","` + h1 + `"]}`, "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRing5RetiredFloor([]byte(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestCheckRing5RetiredHashCutEnforcesCumulativeExactUnion(t *testing.T) {
	active := "sha256:" + strings.Repeat("1", 64)
	prevOnly := "sha256:" + strings.Repeat("2", 64)
	liveSup := "sha256:" + strings.Repeat("3", 64)
	liveRev := "sha256:" + strings.Repeat("4", 64)
	extra := "sha256:" + strings.Repeat("5", 64)

	baseLive := Ring5ManifestRetirement{
		ArtifactHash:             active,
		SupersedesArtifactHashes: []string{liveSup},
		RevokedArtifactHashes:    []string{liveRev},
	}

	if err := CheckRing5RetiredHashCut(nil, []string{liveSup, liveRev}, baseLive); err != nil {
		t.Fatalf("first release exact baseline failed: %v", err)
	}
	if err := CheckRing5RetiredHashCut([]string{prevOnly}, []string{prevOnly, liveSup, liveRev}, baseLive); err != nil {
		t.Fatalf("cumulative union failed: %v", err)
	}

	for _, tc := range []struct {
		name string
		prev []string
		cand []string
		live Ring5ManifestRetirement
		want string
	}{
		{
			name: "dropped prior hash",
			prev: []string{prevOnly},
			cand: []string{liveSup, liveRev},
			live: baseLive,
			want: "dropped previously shipped hash",
		},
		{
			name: "omitted live superseded hash",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveRev},
			live: baseLive,
			want: "omits live manifest retired hash",
		},
		{
			name: "omitted live revoked hash",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveSup},
			live: baseLive,
			want: "omits live manifest retired hash",
		},
		{
			name: "extra unsubstantiated hash",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveSup, liveRev, extra},
			live: baseLive,
			want: "carries extra hash",
		},
		{
			// If the active hash was retired in the previous release, subtracting it
			// before comparing sets would silently reverse a prior retirement.
			name: "active hash previously retired omitted from candidate and live",
			prev: []string{active, prevOnly},
			cand: []string{prevOnly},
			live: Ring5ManifestRetirement{ArtifactHash: active},
			want: "already retired in the previous release",
		},
		{
			name: "active hash listed in live retirement fields",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveSup},
			live: Ring5ManifestRetirement{
				ArtifactHash:             active,
				SupersedesArtifactHashes: []string{active, liveSup},
			},
			want: "retires its own active artifact_hash",
		},
		{
			name: "active hash listed in candidate",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveSup, liveRev, active},
			live: baseLive,
			want: "includes the live active artifact_hash",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckRing5RetiredHashCut(tc.prev, tc.cand, tc.live)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestTheLiveRing5IsRefusedWhenItsHashIsRetiredAndAdmittedUnderTheShippedFloor(t *testing.T) {
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 5 comes from the real servers and nowhere else: %v", err)
	}
	const baselineHash = "sha256:622f504700a6bcca7362445fbbd315b9f0c6d0f93acfb7fb7d5f372362be60a2"
	shipped := ShippedRing5RetiredHashes()
	if !slices.Contains(shipped, baselineHash) {
		t.Fatalf("shipped retired floor %v does not hold the 0.2.3 baseline hash %s", shipped, baselineHash)
	}

	now := time.Now().UTC()
	posture, ret, err := VerifyRing5WithRetirement(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now)
	if err != nil {
		t.Fatalf("live unmodified Ring 5 refused under shipped retired floor: %v", err)
	}
	if strings.TrimSpace(posture) == "" {
		t.Fatal("verified Ring 5 posture is empty")
	}
	wantManifestSHA := sha256.Sum256(live.Ring5Manifest)
	if ret.ManifestSHA256 != hex.EncodeToString(wantManifestSHA[:]) {
		t.Fatalf("ManifestSHA256 = %q, want %x", ret.ManifestSHA256, wantManifestSHA)
	}
	if wantHash := sigenvelope.SHA256Prefixed(live.Ring5Bundle); ret.ArtifactHash != wantHash {
		t.Fatalf("ArtifactHash = %q, want %q", ret.ArtifactHash, wantHash)
	}
	if ret.KeyID == "" {
		t.Fatal("authenticated manifest KeyID is empty")
	}

	restore := AddRetiredRing5HashesForTest(ret.ArtifactHash)
	defer restore()

	wantSentence := "The Ring 5 bundle served to this identity has been replaced by the platform: retry once the current bundle is reachable."
	if _, err := VerifyRing5(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now); !errors.Is(err, ErrRing5Superseded) || !strings.Contains(err.Error(), wantSentence) {
		t.Fatalf("VerifyRing5 admitted a retired bundle or lost the ruled wording: %v", err)
	}
	if _, _, err := VerifyRing5WithRetirement(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now); !errors.Is(err, ErrRing5Superseded) || !strings.Contains(err.Error(), wantSentence) {
		t.Fatalf("VerifyRing5WithRetirement admitted a retired bundle or lost the ruled wording: %v", err)
	}
}
