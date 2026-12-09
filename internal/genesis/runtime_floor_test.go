package genesis

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

// A RUNTIME IS HELD TO THE FLOOR ITS RING 5 NAMES. The manifest carries min_runtime_version, and the client
// dropped it at decode: a runtime older than Ring 5 asks for ran under it.
// The comparison is internal/version's, the updater's own.
func TestARuntimeIsHeldToTheFloorItsRing5Names(t *testing.T) {
	for _, c := range []struct {
		min, running string
		meets        bool
	}{
		{"0.1.0", "0.2.2", true},       // the live manifest's floor, this tree's VERSION
		{"0.2.2", "0.2.2", true},       // equal meets it
		{"0.3.0", "0.3.0-rc.1", false}, // a prerelease is below its release
		{"0.3.0", "0.2.2", false},
		{"", "0.2.2", true},      // a manifest that names no floor asks for none
		{"soon", "0.2.2", false}, // a floor that is not a version is refused
	} {
		err := runtimeMeets(c.min, c.running)
		if (err == nil) != c.meets {
			t.Errorf("floor %q, running %q: %v, want meets=%v", c.min, c.running, err, c.meets)
			continue
		}
		if !c.meets && c.min != "soon" && (!errors.Is(err, ErrRuntimeTooOld) || !strings.Contains(err.Error(), c.min) || !strings.Contains(err.Error(), c.running)) {
			t.Errorf("floor %q, running %q: %v, want ErrRuntimeTooOld naming both", c.min, c.running, err)
		}
		if c.min == "soon" && (err == nil || !strings.Contains(err.Error(), `"soon"`)) {
			t.Errorf("a floor that is not a version: %v, want it named", err)
		}
	}
}

// THE LIVE RING 5, UNCHANGED, HELD TO ITS OWN FLOOR. The bytes the platform
// serves (genesislive, under the shipped pinned root), with only the running
// version given: this build's version passes, and one just below the floor
// the authenticated manifest names is refused, naming both. The floor is
// read from the manifest, so a platform that raises it does not break the
// control. No manifest is issued, nothing is kept.
func TestTheLiveRing5IsHeldToTheFloorItNames(t *testing.T) {
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 5 comes from the real servers and nowhere else: %v", err)
	}
	now := time.Now().UTC()
	pubkey, err := domainKeyFrom(live.Ring5PubkeyBundle, "ring5.pubkey", PinnedRoot())
	if err != nil {
		t.Fatal(err)
	}
	payload, err := verifyBundlePayload(live.Ring5Manifest, pubkey, "ring5.manifest")
	if err != nil {
		t.Fatal(err)
	}
	var m ring5Manifest
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatal(err)
	}
	below, ok := versionBelow(m.MinRuntimeVersion)
	t.Logf("the live manifest's floor %q; this build %q; below the floor %q", m.MinRuntimeVersion, version.Authored(), below)
	if _, err := verifyRing5(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now, version.Authored()); err != nil {
		t.Fatalf("the live Ring 5 refused this build's version: %v", err)
	}
	if !ok {
		t.Skipf("the live manifest's floor %q has no version below it", m.MinRuntimeVersion)
	}
	_, err = verifyRing5(live.Ring5PubkeyBundle, live.Ring5Bundle, live.Ring5Manifest, PinnedRoot(), now, below)
	if !errors.Is(err, ErrRuntimeTooOld) || !strings.Contains(err.Error(), m.MinRuntimeVersion) || !strings.Contains(err.Error(), below) {
		t.Fatalf("A RUNTIME BELOW THE LIVE MANIFEST'S FLOOR WAS ADMITTED: %v", err)
	}
}

// versionBelow is a version strictly below v: the lowest valid version,
// 0.0.0-0, when internal/version's comparison places it under v, or false
// .
func versionBelow(v string) (string, bool) {
	const lowest = "0.0.0-0"
	if !version.Valid(v) || version.Compare(lowest, v) >= 0 {
		return "", false
	}
	return lowest, true
}
