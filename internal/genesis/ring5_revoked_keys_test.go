package genesis

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
)

func TestParseRing5RevokedKeysRefusesMalformedDocuments(t *testing.T) {
	k1 := "aiii_ring5_20260601_k12"
	k2 := "aiii_ring5_20260602_k13"

	got, err := ParseRing5RevokedKeys([]byte(`{"revoked_key_ids":["` + k2 + `","` + k1 + `"]}`))
	if err != nil {
		t.Fatalf("valid document refused: %v", err)
	}
	if !slices.Equal(got, []string{k1, k2}) {
		t.Fatalf("parsed keys = %v, want sorted [%s %s]", got, k1, k2)
	}

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"missing array", `{}`, "required"},
		{"unknown field", `{"revoked_key_ids":[],"extra":true}`, "unknown field"},
		{"trailing content", `{"revoked_key_ids":[]}{}`, "trailing"},
		{"wrong prefix", `{"revoked_key_ids":["aiii_ring0_20260602_k14"]}`, "invalid Ring 5 key_id"},
		{"empty suffix", `{"revoked_key_ids":["aiii_ring5_"]}`, "invalid Ring 5 key_id"},
		{"whitespace", `{"revoked_key_ids":["aiii_ring5_bad key"]}`, "invalid Ring 5 key_id"},
		{"duplicate key", `{"revoked_key_ids":["` + k1 + `","` + k1 + `"]}`, "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRing5RevokedKeys([]byte(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestCheckRing5RevokedKeyCutEnforcesCumulativeExactUnion(t *testing.T) {
	active := "aiii_ring5_20260602_k14"
	prevOnly := "aiii_ring5_20260501_k11"
	liveRev := "aiii_ring5_20260515_k12"
	extra := "aiii_ring5_20260520_k13"

	baseLive := Ring5ManifestRetirement{
		KeyID:         active,
		RevokedKeyIDs: []string{liveRev},
	}

	if err := CheckRing5RevokedKeyCut(nil, []string{liveRev}, baseLive); err != nil {
		t.Fatalf("first release exact baseline failed: %v", err)
	}
	if err := CheckRing5RevokedKeyCut([]string{prevOnly}, []string{prevOnly, liveRev}, baseLive); err != nil {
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
			name: "dropped prior key",
			prev: []string{prevOnly},
			cand: []string{liveRev},
			live: baseLive,
			want: "dropped previously shipped key_id",
		},
		{
			name: "omitted live revoked key",
			prev: []string{prevOnly},
			cand: []string{prevOnly},
			live: baseLive,
			want: "omits live manifest revoked key_id",
		},
		{
			name: "extra unsubstantiated key",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveRev, extra},
			live: baseLive,
			want: "carries extra key_id",
		},
		{
			// If the active key_id was revoked in the previous release, subtracting it
			// before comparing sets would silently reverse a prior revocation.
			name: "active key previously revoked omitted from candidate and live",
			prev: []string{active, prevOnly},
			cand: []string{prevOnly},
			live: Ring5ManifestRetirement{KeyID: active},
			want: "already revoked in the previous release",
		},
		{
			name: "active key listed in live revoked_key_ids",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveRev},
			live: Ring5ManifestRetirement{
				KeyID:         active,
				RevokedKeyIDs: []string{active, liveRev},
			},
			want: "revokes its own active key_id",
		},
		{
			name: "active key listed in candidate",
			prev: []string{prevOnly},
			cand: []string{prevOnly, liveRev, active},
			live: baseLive,
			want: "includes the live active key_id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckRing5RevokedKeyCut(tc.prev, tc.cand, tc.live)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestTheLiveRing5ChainIsRefusedWhenItsKeyIsRevokedAndAdmittedWhenUnrevoked(t *testing.T) {
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 5 comes from the real servers and nowhere else: %v", err)
	}
	now := time.Now().UTC()

	// Unrevoked key on the unmodified live chain verifies under the shipped list.
	posture, ret, err := VerifyRing5WithRetirement(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now)
	if err != nil {
		t.Fatalf("unmodified live Ring 5 refused under shipped revoked-key list: %v", err)
	}
	if strings.TrimSpace(posture) == "" || ret.KeyID == "" {
		t.Fatalf("unexpected empty posture or key_id: key=%q", ret.KeyID)
	}

	// Simulate an older otherwise-valid chain whose domain key was revoked later
	// (the presented manifest does not list the key in revoked_key_ids).
	restore := AddRevokedRing5KeysForTest(ret.KeyID)
	defer restore()

	const wantSentence = "The Ring 5 key served to this identity has been revoked by the platform: retry once the current chain is reachable."
	if _, err := VerifyRing5(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now); !errors.Is(err, ErrRing5KeyRevoked) || !strings.Contains(err.Error(), wantSentence) {
		t.Fatalf("VerifyRing5 admitted a revoked domain key or lost the ruled wording: %v", err)
	}
	if _, _, err := VerifyRing5WithRetirement(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now); !errors.Is(err, ErrRing5KeyRevoked) || !strings.Contains(err.Error(), wantSentence) {
		t.Fatalf("VerifyRing5WithRetirement admitted a revoked domain key or lost the ruled wording: %v", err)
	}
}
