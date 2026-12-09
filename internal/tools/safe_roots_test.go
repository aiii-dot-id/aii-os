package tools

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// WHILE SAFE HOLDS THE TOOLS ADMIT FIRST BOOT'S ROOTS, NOT THE GRANTS.
// SAFE's sandbox is first boot's: on, with the roots first boot gives and
// none the operator granted since. SAFE is asked at every check, so a SAFE
// that begins while the host runs closes a grant at the next call:
//   - read, grep and ls under a granted folder are refused as outside, and
//     the home is still read;
//   - the shell's argument check refuses a path in the grant;
//   - the shell's wall input holds first boot's roots and not the grant.
//     That is the wall's own result; the dispatcher's refusal of the shell
//     in SAFE is another, checked apart from it;
//   - the saved grants are kept: Roots lists them, RootsInForce does not.
//
// A root first boot gives is admitted in SAFE, and out of SAFE the grants
// are in force again.
func TestWhileSAFEHoldsTheToolsAdmitFirstBootsRootsNotTheGrants(t *testing.T) {
	g := newOffRig(t)
	safe := false
	g.r.SetSafeSource(func() (string, bool) { return "the record did not verify", safe })
	inWork := filepath.Join(g.work, "proj", "main.go")
	if res := modelCall(t, g.r, "read", map[string]any{"file_path": inWork}); !strings.Contains(res.Output, "work MARK") {
		t.Fatalf("out of SAFE a granted folder is read: %+v", res)
	}
	if w, err := g.r.shellWallData(); err != nil || !slices.Contains(w.roots, g.work) {
		t.Fatalf("out of SAFE the shell's wall holds the grant: %+v %v", w.roots, err)
	}

	safe = true
	for tool, args := range map[string]map[string]any{
		"read": {"file_path": inWork},
		"grep": {"pattern": "MARK", "path": g.work},
		"ls":   {"path": g.work},
	} {
		if res := modelCall(t, g.r, tool, args); !res.Refused || res.ReasonCode != ReasonPathRefused || !strings.Contains(res.Error, ErrOutsideSandbox.Error()) {
			t.Errorf("in SAFE %s under a granted folder must be refused as outside: %+v", tool, res)
		}
	}
	if res := modelCall(t, g.r, "read", map[string]any{"file_path": "notes.txt"}); !strings.Contains(res.Output, "home note") {
		t.Fatalf("SAFE's read-only surface is still the home: %+v", res)
	}
	if why := g.r.shellRefusal(`cat "` + inWork + `"`); !strings.Contains(why, "is outside the sandbox") {
		t.Errorf("in SAFE the shell's argument check refuses a path in the grant: %q", why)
	}
	w, err := g.r.shellWallData()
	if err != nil || w.none || !w.boundary || len(w.roots) != 0 {
		t.Errorf("in SAFE the shell's wall input is first boot's: no grant, the boundary up: roots %v none %v boundary %v %v", w.roots, w.none, w.boundary, err)
	}
	// The dispatcher's own refusal, apart from the wall's.
	if res := modelCall(t, g.r, "shell", map[string]any{"command": `cat "` + inWork + `"`}); !res.Refused || res.ReasonCode != ReasonSafeSuspended {
		t.Errorf("in SAFE the dispatcher refuses the shell itself: %+v", res)
	}
	if _, saved := g.r.Roots(); !slices.Equal(saved, []string{g.work}) {
		t.Errorf("SAFE keeps the saved grants: %v", saved)
	}
	if in := g.r.RootsInForce(); len(in) != 0 {
		t.Errorf("while SAFE holds the roots in force are first boot's, none: %v", in)
	}

	// A root first boot gives is SAFE's own.
	g.r.SetFirstBootRoots([]string{g.work})
	if res := modelCall(t, g.r, "read", map[string]any{"file_path": inWork}); !strings.Contains(res.Output, "work MARK") {
		t.Errorf("in SAFE a root first boot gives is admitted: %+v", res)
	}
	g.r.SetFirstBootRoots(nil)

	safe = false
	if res := modelCall(t, g.r, "read", map[string]any{"file_path": inWork}); !strings.Contains(res.Output, "work MARK") {
		t.Fatalf("out of SAFE the grants are in force again: %+v", res)
	}
	if in := g.r.RootsInForce(); !slices.Equal(in, []string{g.work}) {
		t.Fatalf("out of SAFE the roots in force are the grants: %v", in)
	}
}
