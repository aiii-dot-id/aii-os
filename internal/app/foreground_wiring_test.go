package app

import (
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/foreground"
)

func TestTurnGripsForegroundNeed(t *testing.T) {
	a := gateApp()
	a.fg = &foreground.Holds{}

	if !a.TryBeginTurn() {
		t.Fatal("free gate refused")
	}
	got := a.fg.Active()
	if len(got) != 1 || got[0] != "turn" {
		t.Fatalf("a held gate must grip the foreground, got %v", got)
	}
	a.releaseTurn()
	if got := a.fg.Active(); len(got) != 0 {
		t.Fatalf("the grip outlived its turn: %v", got)
	}
}

func TestForegroundOSStateDistinguishesGrantRefusalReleaseAndTimeout(t *testing.T) {
	a := gateApp()
	a.fg = &foreground.Holds{}
	release := a.fg.Acquire("turn")
	defer release()

	for _, tc := range []struct {
		kind   string
		detail string
		want   string
	}{
		{foreground.OSGranted, "dataSync", "granted: dataSync"},
		{foreground.OSRefused, "startForeground refused: SecurityException", "refused: startForeground refused: SecurityException"},
		{foreground.OSReleased, "", "released"},
		{foreground.OSTimeout, "dataSync", "timeout: dataSync"},
	} {
		if err := a.ReportForegroundOSState(tc.kind, tc.detail, 1); err != nil {
			t.Fatalf("ReportForegroundOSState(%q, %q): %v", tc.kind, tc.detail, err)
		}
		if got := a.ForegroundOSState(); got != tc.want {
			t.Fatalf("ForegroundOSState() = %q, want %q", got, tc.want)
		}
	}
	if err := a.ReportForegroundOSState("unknown", "", 1); err == nil {
		t.Fatal("ReportForegroundOSState accepted unknown kind")
	}
}
