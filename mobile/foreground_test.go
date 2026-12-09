package mobile

import (
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/foreground"
)

// THE SHELL ANSWERS A NEED BY ITS NUMBER. ReportForegroundState takes
// the number the Need edge carried. A number no edge carried, zero or below,
// or an unknown kind is refused and changes nothing; the four outcomes
// themselves, for a need that was issued, are internal/app's and
// internal/foreground's tests, where a need can be held.
func TestRuntimeForegroundStateRefusesWhatNoNeedCarried(t *testing.T) {
	rt := &Runtime{a: app.New(&app.Config{})}
	if got := rt.ForegroundOSState(); got != "" {
		t.Fatalf("initial ForegroundOSState() = %q, want empty", got)
	}
	for _, tc := range []struct {
		kind string
		need int64
		why  string
	}{
		{foreground.OSGranted, 1, "a need never issued"},
		{foreground.OSGranted, 0, "no need at all"},
		{foreground.OSRefused, -3, "a number below zero"},
		{"invalid", 1, "an unknown kind"},
	} {
		if err := rt.ReportForegroundState(tc.kind, "x", tc.need); err == nil {
			t.Errorf("ReportForegroundState took %s (%q, need %d)", tc.why, tc.kind, tc.need)
		}
	}
	if got := rt.ForegroundOSState(); got != "" {
		t.Fatalf("a refused ReportForegroundState changed the state: got %q", got)
	}
}
