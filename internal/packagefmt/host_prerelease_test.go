package packagefmt

import (
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/version"
)

func TestCompareHostToBoundPrereleaseOrdering(t *testing.T) {
	// X.Y.Z-pre ranks strictly below X.Y.Z without stripping the
	// suffix, matching version.Compare, while package bounds remain strictly
	// three-part (ValidHostBound).
	for _, tc := range []struct {
		name    string
		host    string
		bound   string
		wantCmp int
		wantOK  bool
	}{
		{"milestone above 0.2.0", "0.2.3-m.1", "0.2.0", 1, true},
		{"milestone below 0.3.0", "0.2.3-m.1", "0.3.0", -1, true},
		{"milestone strictly below 0.2.3", "0.2.3-m.1", "0.2.3", -1, true},
		{"milestone strictly below leading-zero 00.02.003", "0.2.3-m.1", "00.02.003", -1, true},
		{"milestone below huge bound", "0.2.3-m.1", "999999999999999999999999999999999999.0.0", -1, true},
		{"final equal to 0.2.3", "0.2.3", "0.2.3", 0, true},
		{"beta prerelease strictly below 0.2.0", "0.2.0-beta.1", "0.2.0", -1, true},
		{"build metadata on host is unknown", "0.2.3+build.1", "0.2.0", 0, false},
		{"milestone with build metadata is unknown", "0.2.3-m.1+build.1", "0.2.0", 0, false},
		{"empty prerelease suffix is unknown", "0.2.3-", "0.2.0", 0, false},
		{"leading-zero numeric prerelease is unknown", "0.2.3-m.01", "0.2.0", 0, false},
		{"leading-v host is unknown", "v0.2.3-m.1", "0.2.0", 0, false},
		{"non-version host is unknown", "not-a-version", "0.2.0", 0, false},
		{"prerelease package bound is refused", "0.2.3-m.1", "0.2.3-m.1", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotCmp, gotOK := CompareHostToBound(tc.host, tc.bound)
			if gotOK != tc.wantOK || gotCmp != tc.wantCmp {
				t.Fatalf("CompareHostToBound(%q, %q) = (%d, %v), want (%d, %v)",
					tc.host, tc.bound, gotCmp, gotOK, tc.wantCmp, tc.wantOK)
			}
			// Where both sides are valid SemVer, CompareHostToBound must agree
			// with version.Compare's ordering (the suffix is never stripped).
			if tc.wantOK && version.Valid(tc.host) && version.Valid(tc.bound) {
				if vc := version.Compare(tc.host, tc.bound); vc != gotCmp {
					t.Fatalf("CompareHostToBound(%q, %q) = %d disagrees with version.Compare = %d",
						tc.host, tc.bound, gotCmp, vc)
				}
			}
		})
	}
}
