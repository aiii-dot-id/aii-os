package app

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestTheShellWallNamesTheDataDirectorysOwnPlacesOnLinux(t *testing.T) {
	for _, layout := range []string{"nested", "equal", "disjoint"} {
		t.Run(layout, func(t *testing.T) { shellWallNamesDataPlaces(t, layout) })
	}
}

func shellWallNamesDataPlaces(t *testing.T, layout string) {
	t.Setenv("HOME", t.TempDir())
	base := t.TempDir()
	home := filepath.Join(base, "slot")
	data := map[string]string{"nested": filepath.Join(home, "data"), "equal": home, "disjoint": filepath.Join(base, "data")}[layout]
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(data, "identity.sec"), LedgerPath: filepath.Join(data, "ledger.jsonl"), DBPath: filepath.Join(data, "aii.db")}
	cfg.Tools.CWD = home
	places, err := shellWallPlaces(home, *cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, p := range places {
		named[firewall.ResolvePath(p.Path)] = true
	}
	for _, want := range []string{cfg.Identity.LedgerPath, cfg.Identity.KeyPath, cfg.Identity.DBPath, filepath.Join(data, "credentials")} {
		if got := named[firewall.ResolvePath(want)]; got != (runtime.GOOS == "linux") {
			t.Errorf("on %s the shell's wall is handed %s by a rule of its own: %v, want %v", runtime.GOOS, want, got, runtime.GOOS == "linux")
		}
	}
}
