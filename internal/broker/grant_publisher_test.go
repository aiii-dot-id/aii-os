package broker

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestGrantAppliesToAndDigest(t *testing.T) {
	cases := []struct {
		name        string
		grant       Grant
		tier        packagefmt.Tier
		publisherID string
		packageHash string
		want        bool
	}{
		{
			name:        "certified_same_publisher_v1_and_v2_different_hash",
			grant:       Grant{KV: true, PublisherID: "org.example"},
			tier:        packagefmt.TierT1,
			publisherID: "org.example",
			packageHash: "sha256:v2-different-hash",
			want:        true,
		},
		{
			name:        "certified_different_publisher_denied",
			grant:       Grant{KV: true, PublisherID: "org.example"},
			tier:        packagefmt.TierT1,
			publisherID: "org.other",
			packageHash: "sha256:v2",
			want:        false,
		},
		{
			name:        "certified_grant_denied_for_unsigned_T0",
			grant:       Grant{KV: true, PublisherID: "org.example"},
			tier:        packagefmt.TierT0,
			publisherID: "",
			packageHash: "sha256:t0",
			want:        false,
		},
		{
			name:        "unsigned_T0_same_hash_allowed",
			grant:       Grant{KV: true, PackageHash: "sha256:t0-h1"},
			tier:        packagefmt.TierT0,
			publisherID: "",
			packageHash: "sha256:t0-h1",
			want:        true,
		},
		{
			name:        "unsigned_T0_different_hash_denied",
			grant:       Grant{KV: true, PackageHash: "sha256:t0-h1"},
			tier:        packagefmt.TierT0,
			publisherID: "",
			packageHash: "sha256:t0-h2",
			want:        false,
		},
		{
			name:        "unsigned_T0_grant_denied_for_certified_publisher",
			grant:       Grant{KV: true, PackageHash: "sha256:t0-h1"},
			tier:        packagefmt.TierT2,
			publisherID: "org.example",
			packageHash: "sha256:t0-h1",
			want:        false,
		},
		{
			name:        "unattributed_grant_denied_for_real_certified_release",
			grant:       Grant{KV: true},
			tier:        packagefmt.TierT1,
			publisherID: "org.example",
			packageHash: "sha256:abc",
			want:        false,
		},
		{
			name:        "unattributed_grant_denied_for_real_T0_release",
			grant:       Grant{KV: true},
			tier:        packagefmt.TierT0,
			publisherID: "",
			packageHash: "sha256:abc",
			want:        false,
		},
		{
			name:        "unattributed_grant_matches_empty_harness_Bind",
			grant:       Grant{KV: true},
			tier:        packagefmt.TierT1,
			publisherID: "",
			packageHash: "",
			want:        true,
		},
		{
			name:        "conflicting_publisher_and_hash_fails_closed",
			grant:       Grant{KV: true, PublisherID: "org.example", PackageHash: "sha256:abc"},
			tier:        packagefmt.TierT1,
			publisherID: "org.example",
			packageHash: "sha256:abc",
			want:        false,
		},
		{
			name:        "platform_T3_grant_matches_T3_across_versions",
			grant:       Grant{KV: true, PlatformRelease: true},
			tier:        packagefmt.TierT3,
			publisherID: "",
			packageHash: "sha256:t3-v2",
			want:        true,
		},
		{
			name:        "platform_T3_grant_denied_for_certified_T1_and_T2",
			grant:       Grant{KV: true, PlatformRelease: true},
			tier:        packagefmt.TierT2,
			publisherID: "AII OS",
			packageHash: "sha256:t2",
			want:        false,
		},
		{
			name:        "platform_T3_grant_denied_for_unsigned_T0",
			grant:       Grant{KV: true, PlatformRelease: true},
			tier:        packagefmt.TierT0,
			publisherID: "",
			packageHash: "sha256:t0",
			want:        false,
		},
		{
			name:        "certified_grant_denied_for_platform_T3",
			grant:       Grant{KV: true, PublisherID: "org.example"},
			tier:        packagefmt.TierT3,
			publisherID: "",
			packageHash: "sha256:t3",
			want:        false,
		},
		{
			name:        "unattributed_grant_denied_for_real_platform_T3",
			grant:       Grant{KV: true},
			tier:        packagefmt.TierT3,
			publisherID: "",
			packageHash: "sha256:t3",
			want:        false,
		},
		{
			name:        "conflicting_platform_and_publisher_fails_closed",
			grant:       Grant{KV: true, PlatformRelease: true, PublisherID: "org.example"},
			tier:        packagefmt.TierT3,
			publisherID: "",
			packageHash: "sha256:t3",
			want:        false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.grant.AppliesTo(tc.tier, tc.publisherID, tc.packageHash); got != tc.want {
				t.Fatalf("AppliesTo(%s, %q, %q) = %v, want %v", tc.tier, tc.publisherID, tc.packageHash, got, tc.want)
			}
		})
	}

	if d := (Grant{PublisherID: "org.example", PlatformRelease: true}).Digest(); d != "" {
		t.Fatalf("empty grant must have empty digest, got %q", d)
	}
	g1 := Grant{KV: true, Hosts: []string{"b.test:443", "a.test:443"}, PublisherID: "org.example"}
	g2 := Grant{KV: true, Hosts: []string{"a.test:443", "b.test:443"}, PlatformRelease: true}
	if g1.Digest() == "" || g1.Digest() != g2.Digest() {
		t.Fatalf("expected identical canonical digest across slice order and runtime owner: %q vs %q", g1.Digest(), g2.Digest())
	}
	g3 := Grant{KV: true, Memory: true, Hosts: []string{"a.test:443", "b.test:443"}}
	if g1.Digest() == g3.Digest() {
		t.Fatalf("digest must change when capability changes: %q", g1.Digest())
	}

	raw, err := json.Marshal(Grant{KV: true, PublisherID: "org.example", PlatformRelease: true, PackageHash: "sha256:abc"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "publisher_id") || strings.Contains(string(raw), "platform_release") || strings.Contains(string(raw), "package_hash") {
		t.Fatalf("runtime owner fields must not serialize into config.json: %s", raw)
	}
}

func TestBrokerBindReleaseEnforcesGrantPublisherBinding(t *testing.T) {
	st := newStore(t)
	h := newHost(t, st, Config{
		Grants: map[string]Grant{
			"p": {KV: true, PublisherID: "org.example"},
		},
	})
	kvPut := `{"operation":"kv.put","target":{"key":"k"},"arguments":{"value":"v"}}`

	bA := h.BindRelease("p", packagefmt.TierT1, []string{"ring4.kv"}, Release{
		Version: "2.0.0", PackageHash: "sha256:v2", PublisherID: "org.example",
	})
	defer bA.Close()
	wantResult(t, dispatch(t, bA, kvPut), statusSucceeded, "")

	bB := h.BindRelease("p", packagefmt.TierT1, []string{"ring4.kv"}, Release{
		Version: "2.0.0", PackageHash: "sha256:v2b", PublisherID: "org.other",
	})
	defer bB.Close()
	wantErrorReason(t, dispatch(t, bB, kvPut), reasonPolicyDeny)

	bT0 := h.BindRelease("p", packagefmt.TierT0, []string{"ring4.kv"}, Release{
		Version: "2.0.0", PackageHash: "sha256:t0",
	})
	defer bT0.Close()
	wantErrorReason(t, dispatch(t, bT0, kvPut), reasonPolicyDeny)

	h.ReplacePolicy(map[string]Grant{"p": {KV: true}}, nil)
	wantErrorReason(t, dispatch(t, bA, kvPut), reasonPolicyDeny)
	wantErrorReason(t, dispatch(t, bT0, kvPut), reasonPolicyDeny)
}
