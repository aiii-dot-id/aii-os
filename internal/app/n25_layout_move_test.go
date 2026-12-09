package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestN25AStartMovesAnOldLayoutHomeOnWindowsAndLinuxByItsOwnRule(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("on " + runtime.GOOS + " a start leaves an old-layout home as it is: TestOffWindowsAStartLeavesAnOldLayoutHomeAsItIs")
	}
	home := bornHome(t)
	want := layOldLayout(t, home)
	t.Chdir(home)
	cfg, err := LoadConfig(install.ConfigPathIn(""))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MarkChosenByLayout()
	a := New(cfg)
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		t.Fatal(err)
	}
	a.ring5Content = ring5
	_ = store.SeedForTest(cfg.Identity.DBPath)
	t.Cleanup(func() { stopApp(t, a) })
	if err := a.StartEmbedded(); err != nil {
		t.Fatal(err)
	}
	if !layoutMoveAtStart {
		t.Errorf("N25 B1: the product's rule does not move an old-layout home at a start on %s", runtime.GOOS)
	}
	if _, err := os.Lstat(filepath.Join(home, ConfigFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("N25 B1: config.json is still beside the program after a start on %s: %v", runtime.GOOS, err)
	}
	if _, err := os.Lstat(filepath.Join(home, ConfigDirName, ConfigFileName)); err != nil {
		t.Errorf("N25 B1: config.json is not in the config folder after a start on %s: %v", runtime.GOOS, err)
	}
	delete(want, ConfigFileName)
	checkInConfigFolder(t, home, want)
	if got := a.configSnapshot().SourcePath; got != filepath.Join(ConfigDirName, ConfigFileName) {
		t.Errorf("N25 B1: the configuration in force is %s, not the moved file", got)
	}
	live, err := os.ReadFile(filepath.Join(home, "log", logsink.LiveName))
	if err != nil || !strings.Contains(string(live), layoutMoved) {
		t.Errorf("N25 B1: the operator's log does not say the move (%v):\n%s", err, live)
	}
	for _, line := range strings.Split(string(live), "\n") {
		if strings.Contains(line, "config folder") {
			t.Logf("N25_SAID on %s: %s", runtime.GOOS, line)
		}
	}
}
