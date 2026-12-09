package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"filippo.io/age"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
)

func TestEscrowRestoreCreatesMissingDistinctKeyDirsOwnerOnlyAndPreservesExisting(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	idBytes, err := crypto.KeyFileBytes(kp)
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	contents := escrow.Contents{
		IdentityKey: idBytes,
		SnapshotKey: []byte(hybrid.String() + "\n"),
	}
	recipient := hybrid.Recipient().String()

	ancestor := filepath.Join(t.TempDir(), "open-root")
	if err := os.Mkdir(ancestor, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(ancestor, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keyDir := filepath.Join(ancestor, "id-parent", "keys")
	snapDir := filepath.Join(ancestor, "snap-parent", "vault")
	var out, errb bytes.Buffer
	refuse := func(format string, args ...any) int {
		fmt.Fprintf(&errb, format, args...)
		return 1
	}
	rc := escrowRestore(contents, kp, recipient, "", false,
		filepath.Join(keyDir, "identity.sec"),
		filepath.Join(snapDir, "snapshot.key"),
		&out, &errb, refuse)
	if rc != 0 {
		t.Fatalf("escrowRestore distinct parents failed (%d): %s %s", rc, out.String(), errb.String())
	}
	for _, created := range []string{
		filepath.Join(ancestor, "id-parent"),
		keyDir,
		filepath.Join(ancestor, "snap-parent"),
		snapDir,
	} {
		ok, err := fileperm.IsOwnerOnlyDir(created)
		if err != nil || !ok {
			t.Fatalf("escrowRestore created dir %s is not owner-only: (%v, %v)", created, ok, err)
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

	existingKeyDir := filepath.Join(t.TempDir(), "existing-open-keys")
	if err := os.Mkdir(existingKeyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(existingKeyDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	newSnapBase := filepath.Join(t.TempDir(), "open-snap-base")
	if err := os.Mkdir(newSnapBase, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(newSnapBase, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	newSnapDir := filepath.Join(newSnapBase, "mid", "snap")
	out.Reset()
	errb.Reset()
	rc = escrowRestore(contents, kp, recipient, "", false,
		filepath.Join(existingKeyDir, "identity.sec"),
		filepath.Join(newSnapDir, "snapshot.key"),
		&out, &errb, refuse)
	if rc != 0 {
		t.Fatalf("escrowRestore mixed parents failed (%d): %s %s", rc, out.String(), errb.String())
	}
	for _, created := range []string{filepath.Join(newSnapBase, "mid"), newSnapDir} {
		ok, err := fileperm.IsOwnerOnlyDir(created)
		if err != nil || !ok {
			t.Fatalf("escrowRestore created snap dir %s is not owner-only: (%v, %v)", created, ok, err)
		}
	}
	if runtime.GOOS != "windows" {
		for _, preserved := range []string{existingKeyDir, newSnapBase} {
			fi, err := os.Stat(preserved)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got != 0o755 {
				t.Fatalf("existing dir %s mode altered by escrowRestore: got %#o, want 0755", preserved, got)
			}
		}
	}
}
