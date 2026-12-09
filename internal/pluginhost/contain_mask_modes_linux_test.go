//go:build linux

package pluginhost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestThePluginWallsKeptFoldersCarryNoMode(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bubblewrap is absent: containment refuses instead, which TestContainmentRefusesRatherThanRunningBare covers")
	}
	skipWhereTheSandboxCannotBeEstablished(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(base, "kept")
	if err := os.MkdirAll(filepath.Join(kept, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	argv, _, err := containArgv(context.Background(), []string{"/bin/true"}, nil,
		nativeFiles{read: []string{base}, places: []*firewall.Rule{nativePlace(kept)}})
	if err != nil {
		t.Fatalf("containment refused on a host that can build it: %v", err)
	}
	i := slices.Index(argv, kept)
	if i < 1 || argv[i-1] != "--tmpfs" {
		t.Fatalf("the plugin wall does not hide the kept folder with an empty file system: %q", argv)
	}
	if slices.Contains(argv, "--perms") {
		t.Fatalf("the plugin wall's arguments carry a permission mode, which only the shell wall's do: %q", argv)
	}
}
