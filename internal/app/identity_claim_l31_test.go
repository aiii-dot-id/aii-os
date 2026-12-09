package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestL31DatabaseClaimTypedSymlinkRefusalAndAncestorResolution(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(root, "linkdir")
	if err := os.Symlink(realDir, dirLink); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	gotA, err := dbClaimPathFor(filepath.Join(realDir, "sub", "aii.db"))
	if err != nil {
		t.Fatalf("dbClaimPathFor(real): %v", err)
	}
	gotB, err := dbClaimPathFor(filepath.Join(dirLink, "sub", "aii.db"))
	if err != nil {
		t.Fatalf("dbClaimPathFor(linkdir): %v", err)
	}
	if gotA != gotB {
		t.Fatalf("ancestor symlink did not resolve to canonical path: %q != %q", gotB, gotA)
	}

	realDB := filepath.Join(realDir, "aii.db")
	if err := os.WriteFile(realDB, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliasDB := filepath.Join(root, "alias.db")
	if err := os.Symlink(realDB, aliasDB); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	if _, err := a.claimDatabase("", aliasDB); !errors.Is(err, errDatabaseSymlink) {
		t.Fatalf("final-component DB symlink: got %v, want errDatabaseSymlink", err)
	}

	targetDB := filepath.Join(root, "plain.db")
	decoy := filepath.Join(root, "decoy.lock")
	if err := os.WriteFile(decoy, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoy, targetDB+".lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.claimDatabase("", targetDB); !errors.Is(err, errDatabaseSymlink) {
		t.Fatalf("lockfile symlink: got %v, want errDatabaseSymlink", err)
	}
}
