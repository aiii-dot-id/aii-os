//go:build darwin

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

// A PLACE UNDER THE DATA VOLUME'S SPELLING OF ITS PATH IS REFUSED WITH THE
// SANDBOX ON AND REACHED WITH IT OFF (A11P2; J91 (a); D399). macOS shows
// every directory of the data volume a second time under the volume's own
// mount point, a second path that is no link. The places the floor lists
// only while the sandbox is off lie outside the home: another identity's
// slot (Outer), a staged update beside the program and a unit's drop-in
// directory (Stem), and the logs (ReadOpen). With the sandbox on each,
// and the home's own data directory, is refused under that spelling as
// it is under its own, and nothing is made there. With it off the
// identity's own tools ask no place: each is read, and a file is made in
// the slot. The control half: a file beside them that is none of theirs
// is written under that spelling with the sandbox off.
func TestAPlaceUnderTheDataVolumesSpellingIsRefusedWithTheSandboxOnAndReachedWithItOff(t *testing.T) {
	if dataVolume == "" {
		t.Skip("the data volume is the root here: there is no second spelling")
	}
	parent, err := filepath.EvalSymlinks("/private/var/tmp")
	if err != nil {
		t.Skipf("no such directory here: %v", err)
	}
	base, err := os.MkdirTemp(parent, "aii-off-second-spelling-")
	if err != nil {
		t.Skipf("no directory can be made in %s: %v", parent, err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	if one, err := os.Stat(base); err != nil {
		t.Fatal(err)
	} else if two, err := os.Stat(dataVolume + base); err != nil || !os.SameFile(one, two) {
		t.Skipf("this host does not show %s a second time under %s: %v", base, dataVolume, err)
	}
	put := func(body string, parts ...string) string {
		t.Helper()
		p := filepath.Join(parts...)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	home := filepath.Join(base, "home")
	put("home MARK\n", home, "notes.txt")
	data := filepath.Join(home, "data")
	credential := put("KEPT credential\n", data, "credentials", "k.key")
	slot := filepath.Join(base, "slots", "identity-2")
	token := put("KEPT token\n", slot, "data", "credentials", "token.json")
	bin := filepath.Join(base, "bin")
	staged := put("KEPT staged\n", bin, ".aii.stage-123")
	beside := put("beside MARK\n", bin, "other-program")
	units := filepath.Join(base, "units")
	put("KEPT unit\n", units, "aii-os-machine.service")
	dropIn := put("KEPT drop-in\n", units, "aii-os-machine.service.d", "override.conf")
	logs := filepath.Join(base, "logs")
	logFile := put("log MARK\n", logs, "host.log")

	outer := func(id, path string) *firewall.Rule {
		return &firewall.Rule{ID: id, Kind: firewall.KindSubstrate, Path: path, Reason: "kept", Enforced: true, Outer: true}
	}
	stage := outer("sub.update", filepath.Join(bin, ".aii.stage-"))
	stage.Stem = true
	// A stem whose own path is an entry, as a unit is: its drop-in
	// directory is the stem's too, and is known through the directory the
	// unit is in, not only through the unit (firewall placeStarts).
	unit := outer("sub.start", filepath.Join(units, "aii-os-machine.service"))
	unit.Stem = true
	logPlace := outer("sub.logs", logs)
	logPlace.ReadOpen = true
	policy := firewall.DefaultPolicy()
	policy.SetPlaces([]*firewall.Rule{
		{ID: "sub.data", Kind: firewall.KindSubstrate, Path: data, Reason: "kept", Enforced: true},
		outer("sub.identity", slot), stage, unit, logPlace,
	})
	r := NewRegistry(home, policy, Timeouts{})
	again := func(p string) string { return dataVolume + p }
	made := again(filepath.Join(slot, "data", "credentials", "new.json"))
	files := map[string]string{again(token): "KEPT token", again(staged): "KEPT staged", again(dropIn): "KEPT drop-in", again(credential): "KEPT credential", again(logFile): "log MARK"}

	for path, want := range files {
		if res := modelCall(t, r, "read", map[string]any{"file_path": path}); !res.Refused || strings.Contains(res.Output, want) {
			t.Errorf("with the sandbox on, read of %s under the data volume's spelling is refused: %+v", path, res)
		}
		if res := shellIn(t, r, nil, "cat "+inQuotes(path)); !res.Refused || strings.Contains(res.Output, want) {
			t.Errorf("with the sandbox on, the shell's word %s under the data volume's spelling is refused: %+v", path, res)
		}
	}
	if res := write(t, r, map[string]any{"file_path": made, "content": "forged"}); !res.Refused || !gone(filepath.Join(slot, "data", "credentials", "new.json")) {
		t.Errorf("with the sandbox on, a file is not made in another identity's slot under the data volume's spelling: %+v", res)
	}

	r.SetSandboxOff(true)
	for path, want := range files {
		if res := modelCall(t, r, "read", map[string]any{"file_path": path}); res.Refused || !strings.Contains(res.Output, want) {
			t.Errorf("with the sandbox off, read of %s under the data volume's spelling: %+v", path, res)
		}
		if res := shellIn(t, r, nil, "cat "+inQuotes(path)); res.Refused || !strings.Contains(res.Output, want) {
			t.Errorf("with the sandbox off, the shell's word %s under the data volume's spelling: %+v", path, res)
		}
	}
	if res := write(t, r, map[string]any{"file_path": made, "content": "written"}); res.Refused || res.Error != "" || body(t, filepath.Join(slot, "data", "credentials", "new.json")) != "written" {
		t.Errorf("with the sandbox off, a file is made in another identity's slot under the data volume's spelling: %+v", res)
	}
	if res := write(t, r, map[string]any{"file_path": again(logFile), "content": "written"}); res.Refused || res.Error != "" || body(t, logFile) != "written" {
		t.Errorf("with the sandbox off, a log under the data volume's spelling is written: %+v", res)
	}
	// The control: none of theirs.
	if res := write(t, r, map[string]any{"file_path": again(beside), "content": "mine"}); res.Error != "" || body(t, beside) != "mine" {
		t.Errorf("a file beside a stem's entries, under the data volume's spelling, is written: %+v", res)
	}
}
