package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func TestClaimIdentityCreatesMissingNestedDataDirOwnerOnlyAndPreservesExisting(t *testing.T) {
	ancestor := filepath.Join(t.TempDir(), "existing-open")
	if err := os.Mkdir(ancestor, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(ancestor, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	dataDir := filepath.Join(ancestor, "nested", "data")
	a := &App{}
	release, err := a.claimIdentity(dataDir)
	if err != nil {
		t.Fatalf("claimIdentity(%s): %v", dataDir, err)
	}
	t.Cleanup(release)

	for _, created := range []string{filepath.Join(ancestor, "nested"), dataDir} {
		ok, err := fileperm.IsOwnerOnlyDir(created)
		if err != nil || !ok {
			t.Fatalf("claimIdentity created dir %s is not owner-only: (%v, %v)", created, ok, err)
		}
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(ancestor)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o755 {
			t.Fatalf("existing ancestor mode changed: got %#o, want 0755", got)
		}
	}

	existing := filepath.Join(t.TempDir(), "preexisting-data")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(existing, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a2 := &App{}
	rel2, err := a2.claimIdentity(existing)
	if err != nil {
		t.Fatalf("claimIdentity(existing): %v", err)
	}
	t.Cleanup(rel2)
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(existing)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o755 {
			t.Fatalf("existing claimed dir mode changed: got %#o, want 0755", got)
		}
	}
}
