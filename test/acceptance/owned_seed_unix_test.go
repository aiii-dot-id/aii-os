//go:build acceptance && !windows

package main

import (
	"crypto/sha256"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOwnedArchiveRejectsFIFOWithoutWriter(t *testing.T) {
	parent := t.TempDir()
	name := filepath.Join(t.TempDir(), "seed.pipe")
	if err := syscall.Mkfifo(name, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: t.TempDir()}
	tg, err := prepareOwnedTarget(t.Context(), cfg.get, name, [sha256.Size]byte{})
	if err == nil || !strings.Contains(err.Error(), "regular file") || tg.slotDir != "" {
		t.Fatalf("target %q, err %v", tg.slotDir, err)
	}
}
