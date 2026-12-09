package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

// WHAT A SET LEAVES FREE ON DISK REACHES THE PLUGIN HOST FROM THE DOOR, WITH
// NO RESTART. The two are rows of the settings
// table, so the table's own proofs hold each to its bounds at the door and
// the loader and read it back
// (TestEachCognitionSettingRoundTripsFromTheFileThroughTheDoorAndIsRefusedOutsideItsBounds).
// What is theirs alone is where they go: the options every judgment of a
// plugin's sets reads. With none set they are the operator's defaults, 15%
// and 2 GiB; a change at the door is in the options at once; cleared, the
// defaults are again, and neither key stays in the file.
func TestTheDiskFloorSettingsReachThePluginHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := defaultConfig()
	cfg.SourcePath = path
	cfg.Identity.LedgerPath = filepath.Join(t.TempDir(), "identity.ledger")
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	opts, err := a.buildPluginOptions(newAdmissionStore(t, t.TempDir()), tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	a.pluginOpts = opts
	defaults := pluginhost.DiskFloor{Percent: 15, CapBytes: 2 << 30}
	if got := a.pluginOptions().DiskFloor; got != defaults {
		t.Fatalf("with none set the options hold %+v, want the operator's defaults %+v", got, defaults)
	}

	if _, err := a.applyConfigChange(map[string]any{diskFloorPercentSetting.key: 5.0, diskFloorCapSetting.key: 512.0}); err != nil {
		t.Fatalf("the door refused the two: %v", err)
	}
	want := pluginhost.DiskFloor{Percent: 5, CapBytes: 512 << 20}
	if got := a.pluginOptions().DiskFloor; got != want {
		t.Errorf("the options every judgment reads hold %+v, want the operator's %+v", got, want)
	}

	// Out of bounds at the door: refused by its key, and nothing changes.
	for key, v := range map[string]any{diskFloorPercentSetting.key: 101.0, diskFloorCapSetting.key: float64(1<<20 + 1)} {
		_, err := a.applyConfigChange(map[string]any{key: v})
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s = %v: the door answered %v, want a refusal naming the key", key, v, err)
		}
	}
	if got := a.pluginOptions().DiskFloor; got != want {
		t.Errorf("after two refusals the options hold %+v, want %+v unchanged", got, want)
	}

	if _, err := a.applyConfigChange(map[string]any{diskFloorPercentSetting.key: nil, diskFloorCapSetting.key: nil}); err != nil {
		t.Fatalf("null was refused: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"disk_floor_percent", "disk_floor_cap_mb"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Errorf("cleared, %s is still in the file:\n%s", key, raw)
		}
	}
	if got := a.pluginOptions().DiskFloor; got != defaults {
		t.Errorf("cleared, the options hold %+v, want the defaults %+v", got, defaults)
	}
}
