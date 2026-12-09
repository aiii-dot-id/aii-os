package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

// A SECOND NAME FOR A FILE IN A PLACE LISTED ONLY WITH THE SANDBOX OFF IS
// REACHED WITH IT OFF, AND REFUSED WITH IT ON (A11P2; J91 (a); D399). A
// hard link is another name for one file. The places the floor lists only
// while the sandbox is off come in the three ways the switch says a place:
// another identity's slot, whole (Outer); a file whose name the host
// begins and the system finishes, a staged update or a temporary
// extraction (Stem); and the logs (ReadOpen). With the sandbox on a
// second name made outside every root for a file in each is refused as
// outside, and nothing is written through it. With it off the identity's
// own tools ask no place: each second name is read and written as any
// file is, and the write lands in the file itself.
func TestASecondNameIsReachedWithTheSandboxOffAndRefusedWithItOn(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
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
	elsewhere := filepath.Join(base, "elsewhere")
	link := func(from, name string) string {
		t.Helper()
		to := filepath.Join(elsewhere, name)
		if err := os.MkdirAll(elsewhere, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(from, to); err != nil {
			t.Skipf("hard links unavailable here: %v", err)
		}
		return to
	}
	home := filepath.Join(base, "home")
	put("home MARK\n", home, "notes.txt")
	slot := filepath.Join(base, "slots", "identity-2")
	temp := filepath.Join(base, "tmp")
	bin := filepath.Join(base, "bin")
	logs := filepath.Join(base, "logs")
	outer := func(id, path string) *firewall.Rule {
		return &firewall.Rule{ID: id, Kind: firewall.KindSubstrate, Path: path, Reason: "kept", Enforced: true, Outer: true}
	}
	extraction := outer("sub.temp", filepath.Join(temp, "aii-plugin-"))
	extraction.Stem = true
	stage := outer("sub.update", filepath.Join(bin, ".aii.stage-"))
	stage.Stem = true
	logPlace := outer("sub.logs", logs)
	logPlace.ReadOpen = true
	policy := firewall.DefaultPolicy()
	policy.SetPlaces([]*firewall.Rule{
		{ID: "sub.data", Kind: firewall.KindSubstrate, Path: filepath.Join(home, "data"), Reason: "kept", Enforced: true},
		outer("sub.identity", slot), extraction, stage, logPlace,
	})
	r := NewRegistry(home, policy, Timeouts{})

	for _, c := range []struct{ file, name, body string }{
		{put("KEPT slot token\n", slot, "data", "credentials", "token.json"), "token.json", "KEPT slot token\n"},
		{put("KEPT artifact\n", temp, "aii-plugin-x-123", "plugin.bin"), "plugin.bin", "KEPT artifact\n"},
		{put("KEPT staged\n", bin, ".aii.stage-123"), "staged.bin", "KEPT staged\n"},
		{put("KEPT log line\n", logs, "host.log"), "host.log", "KEPT log line\n"},
	} {
		second := link(c.file, c.name)
		r.SetSandboxOff(false)
		for tool, args := range map[string]map[string]any{
			"read":  {"file_path": second},
			"grep":  {"pattern": "KEPT", "path": second},
			"write": {"file_path": second, "content": "forged"},
			"edit":  {"file_path": second, "old_string": "KEPT", "new_string": "OPEN"},
		} {
			if res := modelCall(t, r, tool, args); !res.Refused || !strings.Contains(res.Error, "outside sandbox") || strings.Contains(res.Output, "KEPT") {
				t.Errorf("with the sandbox on, %s of %s is refused as outside: %+v", tool, second, res)
			}
		}
		if got := body(t, c.file); got != c.body {
			t.Fatalf("with the sandbox on %s was changed through its second name: %q", c.file, got)
		}

		r.SetSandboxOff(true)
		if res := modelCall(t, r, "read", map[string]any{"file_path": second}); res.Refused || res.Error != "" || !strings.Contains(res.Output, strings.TrimSpace(c.body)) {
			t.Errorf("with the sandbox off a second name for %s is read: %+v", c.file, res)
		}
		if res := modelCall(t, r, "grep", map[string]any{"pattern": "KEPT", "path": second}); res.Refused || !strings.Contains(res.Output, "KEPT") {
			t.Errorf("with the sandbox off grep reads a second name for %s: %+v", c.file, res)
		}
		if res := modelCall(t, r, "edit", map[string]any{"file_path": second, "old_string": "KEPT", "new_string": "OPEN"}); res.Refused || res.Error != "" {
			t.Errorf("with the sandbox off a second name for %s is edited: %+v", c.file, res)
		}
		if got := body(t, c.file); got != "OPEN"+strings.TrimPrefix(c.body, "KEPT") {
			t.Errorf("the edit through the second name did not land in %s: %q", c.file, got)
		}
	}
}

// A STEM'S ENTRY IS KNOWN BY WHAT IT IS AT THE HANDLE, WITH THE SANDBOX
// ON. A stem is kept by how its entries' names begin, and the letters are
// compared under simple case folding; APFS folds more (".aii.ﬆage-" opens
// ".aii.stage-"), so a staged update was opened to write under a spelling
// the gate's letters do not meet. The handle the write opened is asked
// what file it is (firewall.Policy.KeptAs), and a stem's entries are asked
// by a look at their directory: the write is refused and the staged file
// is unchanged. With the sandbox off the identity's own tools ask no place
// (A11P2), and the same write lands. Where the volume does not fold the
// ligature (most Linux volumes) the spelling names another file, and the
// test says so and stops.
func TestAStemsEntryIsKnownByWhatItIsWhereTheVolumeFoldsItsName(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	bin := filepath.Join(home, "bin")
	for _, dir := range []string{home, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	staged := filepath.Join(bin, ".aii.stage-123")
	if err := os.WriteFile(staged, []byte("KEPT staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	folded := filepath.Join(bin, ".aii.ﬆage-123")
	a, errA := os.Stat(staged)
	b, errB := os.Stat(folded)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Skipf("this volume does not open %s as %s", filepath.Base(folded), filepath.Base(staged))
	}
	stem := &firewall.Rule{ID: "sub.update", Kind: firewall.KindSubstrate, Path: filepath.Join(bin, ".aii.stage-"), Reason: "kept", Enforced: true, Stem: true}
	policy := firewall.DefaultPolicy()
	policy.SetPlaces([]*firewall.Rule{stem})
	r := NewRegistry(home, policy, Timeouts{})

	for tool, args := range map[string]map[string]any{
		"write": {"file_path": folded, "content": "forged"},
		"edit":  {"file_path": folded, "old_string": "KEPT", "new_string": "OPEN"},
	} {
		if res := modelCall(t, r, tool, args); !res.Refused && res.Error == "" || !strings.Contains(res.Error, "sub.update") {
			t.Fatalf("%s of a staged update under a folded spelling: %+v", tool, res)
		}
		if got := body(t, staged); got != "KEPT staged\n" {
			t.Fatalf("%s changed the staged update through a folded spelling: %q", tool, got)
		}
	}
	if res := write(t, r, map[string]any{"file_path": folded, "action": "delete"}); !strings.Contains(res.Error, "sub.update") {
		t.Fatalf("delete of a staged update under a folded spelling: %+v", res)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("the staged update was deleted through a folded spelling: %v", err)
	}
	// The control: a file beside it that is no entry of the stem.
	other := filepath.Join(bin, "other-program")
	if res := write(t, r, map[string]any{"file_path": other, "content": "mine"}); res.Error != "" || body(t, other) != "mine" {
		t.Fatalf("a file beside the stem that is none of its entries is written: %+v", res)
	}

	r.SetSandboxOff(true)
	if res := write(t, r, map[string]any{"file_path": folded, "content": "written"}); res.Refused || res.Error != "" || body(t, staged) != "written" {
		t.Fatalf("with the sandbox off the staged update is written under a folded spelling: %+v %q", res, body(t, staged))
	}
}
