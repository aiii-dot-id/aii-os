package pluginhost

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

// THE HOST IS RANKED AGAINST THREE-PART PACKAGE BOUNDS. The ranking
// section of the shared vectors says, for a host version and a window,
// whether the host runs the package, and when it does not, whether it
// is too old or simply cannot be placed at all. A
// prerelease host version (X.Y.Z-pre) ranks strictly below X.Y.Z; the
// shared testdata/host_window.json stays byte-frozen to the v0.2.2 kit
// pin in test/sdk-compat.rev, so the one
// superseded v0.2.2 prerelease entry (0.2.0-beta.1 against min 0.2.0)
// is asserted for its prerelease-host outcome (too_old=true, unknown=false)
// while the remaining eleven entries run verbatim and the 0.2.3-m.1
// controls live in host_prerelease_test.go.
func TestHostWindowRankingVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/host_window.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Ranking []struct {
			Name, Host, Min, Max string
			Admits               bool `json:"admits"`
			TooOld               bool `json:"too_old"`
			Unknown              bool `json:"unknown"`
		} `json:"ranking"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Ranking) < 8 {
		t.Fatalf("the ranking vectors are thin: %d", len(file.Ranking))
	}
	supersededPrereleaseSeen := 0
	for _, c := range file.Ranking {
		var m *packagefmt.Manifest
		if c.Min != "" || c.Max != "" {
			m = &packagefmt.Manifest{ID: "org.example.rank", Version: "1.0.0", AiiosMinVersion: c.Min, AiiosMaxExclusiveVersion: c.Max}
		} else {
			m = &packagefmt.Manifest{ID: "org.example.rank", Version: "1.0.0"}
		}
		err := checkHostWindow(m, c.Host)
		if c.Admits {
			if err != nil {
				t.Errorf("%s: host %q refused: %v", c.Name, c.Host, err)
			}
			continue
		}
		var hv *HostVersionError
		if !errors.As(err, &hv) {
			t.Errorf("%s: host %q must refuse typed, got %v", c.Name, c.Host, err)
			continue
		}
		wantTooOld, wantUnknown := c.TooOld, c.Unknown
		if c.Host == "0.2.0-beta.1" && c.Min == "0.2.0" && c.Max == "" && c.Unknown && !c.TooOld {
			// test/sdk-compat.rev stays pinned at 97c6bc39d88f,
			// where host_window.json records the older unranked verdict
			// for 0.2.0-beta.1; prerelease ordering ranks it strictly below 0.2.0.
			supersededPrereleaseSeen++
			wantTooOld, wantUnknown = true, false
		}
		if hv.HostTooOld != wantTooOld || hv.Unknown != wantUnknown {
			t.Errorf("%s: too_old=%v unknown=%v, want too_old=%v unknown=%v (%v)", c.Name, hv.HostTooOld, hv.Unknown, wantTooOld, wantUnknown, hv)
		}
	}
	if supersededPrereleaseSeen != 1 {
		t.Fatalf("expected 1 pinned v0.2.2 prerelease ranking vector (0.2.0-beta.1), saw %d", supersededPrereleaseSeen)
	}
	// And a good SDK bound: leading zeros, compared as numbers.
	if !packagefmt.ValidHostBound("00.01.006") || packagefmt.CompareHostBounds("00.01.006", "0.1.6") != 0 {
		t.Fatal("the canonical grammar admits leading zeros and ranks them as numbers")
	}
}
