//go:build acceptance && linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
)

func TestOwnedAttemptKeepsSlotWhenStopReportsGroupAlive(t *testing.T) {
	exe, exeSHA := selfBinaryAndSHA(t)
	parent, live := t.TempDir(), t.TempDir()
	port := freeLoopbackPort(t)
	seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
	seedBytes, err := hex.DecodeString(seedSHA)
	if err != nil || len(seedBytes) != sha256.Size {
		t.Fatalf("bad seed sha: %v", err)
	}
	var seedDigest [sha256.Size]byte
	copy(seedDigest[:], seedBytes)

	var trapped *ownedChild
	origStop := stopOwnedChildFn
	stopOwnedChildFn = func(c *ownedChild, _ time.Duration) error {
		trapped = c
		return errors.New("simulated live process group")
	}
	t.Cleanup(func() {
		stopOwnedChildFn = origStop
		if trapped != nil {
			_ = trapped.stop(childStopGrace)
		}
		entries, _ := os.ReadDir(parent)
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	})

	e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
	d := &ownedDriver{
		binding: acceptance.RunBinding{
			ID:              "keep-slot-test",
			Set:             acceptance.Development,
			ManifestSHA256:  strings.Repeat("a", 64),
			CandidateCommit: strings.Repeat("b", 40),
			BinarySHA256:    exeSHA,
			SeedSHA256:      seedSHA,
		},
		getenv:     e.get,
		binary:     exe,
		seedPath:   seedPath,
		seedDigest: seedDigest,
		timeout:    10 * time.Second,
		poll:       50 * time.Millisecond,
		log:        io.Discard,
	}
	obs, err := d.attempt(t.Context(), acceptance.OwnedCase{
		Case: acceptance.Case{VariantID: "v-keep", Input: "Hello."},
	})
	if trapped == nil {
		t.Fatal("stop seam was never reached")
	}
	if err == nil {
		t.Fatal("attempt succeeded despite failed process-group stop")
	}
	if obs.AttemptID != "" {
		t.Fatalf("returned non-zero observation on failed teardown: %+v", obs)
	}
	entries, rerr := os.ReadDir(parent)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var slots []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "slot-") {
			slots = append(slots, filepath.Join(parent, entry.Name()))
		}
	}
	if len(slots) != 1 {
		t.Fatalf("expected preserved slot while group remained alive, found %v", slots)
	}
	wantGroup := fmt.Sprintf("process group %d", trapped.pid)
	if !strings.Contains(err.Error(), slots[0]) || !strings.Contains(err.Error(), wantGroup) {
		t.Fatalf("error must name preserved slot %q and %q, got: %v", slots[0], wantGroup, err)
	}
}
