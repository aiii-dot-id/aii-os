package app

import (
	"slices"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestTheLeftJobsLinesCarryTheNamedLimitsClauseOnMacOSAndLinux(t *testing.T) {
	const (
		sent    = "sent KILL to the groups the shell had left running: 1 read with no live member after, 0 still showing a member, 0 not known"
		refused = "2 group(s) the shell had left refused KILL and were then read with nothing live"
		macOS   = "; on macOS a process a job started in a session of its own is not among them and may still be running"
		linux   = "; on Linux a process a job started in a session of its own is not among these groups; one that ran behind the operating system's wall ends when that sandbox does"
	)
	for _, c := range []struct {
		name  string
		rep   tools.LeftJobsReport
		lines []string
	}{
		{"nothing kept", tools.LeftJobsReport{}, nil},
		{"sent alone", tools.LeftJobsReport{ReadEmpty: 1}, []string{sent}},
		{"refused alone", tools.LeftJobsReport{RefusedEmpty: 2}, []string{refused}},
		{"both", tools.LeftJobsReport{ReadEmpty: 1, RefusedEmpty: 2}, []string{sent, refused}},
	} {
		if got := leftJobsLines(c.rep, "windows"); !slices.Equal(got, c.lines) {
			t.Errorf("%s on windows: %q, want %q", c.name, got, c.lines)
		}
		for _, sys := range []struct{ goos, clause string }{{"darwin", macOS}, {"linux", linux}} {
			want := slices.Clone(c.lines)
			if len(want) > 0 {
				want[len(want)-1] += sys.clause
			}
			if got := leftJobsLines(c.rep, sys.goos); !slices.Equal(got, want) {
				t.Errorf("%s on %s: %q, want %q", c.name, sys.goos, got, want)
			}
		}
	}
}
