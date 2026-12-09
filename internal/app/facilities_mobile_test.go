//go:build android || ios

package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestMobileFacilitySet(t *testing.T) {
	set := hostFacilities()
	for _, want := range []string{
		pluginhost.FacilityTransportLocal,
		pluginhost.FacilityOperatorPresenceFresh,
		pluginhost.FacilityForegroundLifecycle,
	} {
		if !slices.Contains(set, want) {
			t.Fatalf("mobile must advertise %s; set: %v", want, set)
		}
	}
	for _, absent := range []string{"sev_audio.raw_pcm", "sev_keystore.secret"} {
		if slices.Contains(set, absent) {
			t.Fatalf("mobile must NOT advertise %s (no backend exists)", absent)
		}
	}
}

func TestMobileHasNoSupervisedLane(t *testing.T) {

	a := New(&Config{Plugins: PluginsConfig{WorkerBinary: filepath.Join(t.TempDir(), "absent", "worker")}})
	got, args, err := a.resolveWorkerBinary()
	if err != nil || got != "" || args != nil {
		t.Fatalf("mobile resolve = %q %q %v, want empty and no error", got, args, err)
	}
}
