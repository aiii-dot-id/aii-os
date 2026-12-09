package pluginhost

import (
	"errors"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

// TestPrereleaseHostWindowControls pins the three prerelease-host outcomes on host
// 0.2.3-m.1 (each failing on main prior to VERSION.prerelease-host) plus
// fail-closed unknown refusals for malformed or build-tagged host versions.
func TestPrereleaseHostWindowControls(t *testing.T) {
	if version.Compare("0.2.3-m.1", "0.2.3") >= 0 {
		t.Fatal("precondition: version.Compare must place 0.2.3-m.1 strictly below 0.2.3")
	}
	win := func(min, max string) *packagefmt.Manifest {
		return &packagefmt.Manifest{
			ID:                       "org.example.milestone",
			Version:                  "1.0.0",
			AiiosMinVersion:          min,
			AiiosMaxExclusiveVersion: max,
		}
	}

	t.Run("window [0.2.0, 0.3.0) admits 0.2.3-m.1", func(t *testing.T) {
		if err := checkHostWindow(win("0.2.0", "0.3.0"), "0.2.3-m.1"); err != nil {
			t.Fatalf("0.2.3-m.1 must be admitted by [0.2.0, 0.3.0), got: %v", err)
		}
	})

	t.Run("upper-exclusive 0.2.3 admits 0.2.3-m.1", func(t *testing.T) {
		if err := checkHostWindow(win("0.2.0", "0.2.3"), "0.2.3-m.1"); err != nil {
			t.Fatalf("0.2.3-m.1 must be admitted below upper-exclusive 0.2.3, got: %v", err)
		}
	})

	t.Run("minimum 0.2.3 refuses 0.2.3-m.1 as too old", func(t *testing.T) {
		err := checkHostWindow(win("0.2.3", ""), "0.2.3-m.1")
		var hv *HostVersionError
		if !errors.As(err, &hv) {
			t.Fatalf("expected typed *HostVersionError, got: %v", err)
		}
		if !hv.HostTooOld || hv.Unknown {
			t.Fatalf("expected HostTooOld=true Unknown=false, got HostTooOld=%v Unknown=%v (%v)",
				hv.HostTooOld, hv.Unknown, hv)
		}
	})

	for _, badHost := range []string{"0.2.3+build.1", "0.2.3-m.1+build.1", "0.2.3-", "0.2.3-m.01", "v0.2.3-m.1"} {
		t.Run("bad host "+badHost+" fails closed as unknown", func(t *testing.T) {
			err := checkHostWindow(win("0.2.0", "0.3.0"), badHost)
			var hv *HostVersionError
			if !errors.As(err, &hv) || !hv.Unknown || hv.HostTooOld {
				t.Fatalf("expected HostVersionError{Unknown:true, HostTooOld:false} for %q, got: %v", badHost, err)
			}
		})
	}
}
