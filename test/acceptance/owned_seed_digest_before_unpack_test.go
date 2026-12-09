//go:build acceptance

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mutatingSeed struct {
	pass1   []byte
	pass2   []byte
	cur     *bytes.Reader
	rewinds int
}

func newMutatingSeed(pass1, pass2 []byte) *mutatingSeed {
	return &mutatingSeed{
		pass1: pass1,
		pass2: pass2,
		cur:   bytes.NewReader(pass1),
	}
}

func (m *mutatingSeed) Read(p []byte) (int, error) {
	return m.cur.Read(p)
}

func (m *mutatingSeed) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && whence == io.SeekStart {
		m.rewinds++
		if m.rewinds >= 2 {
			m.cur = bytes.NewReader(m.pass2)
			return 0, nil
		}
		m.cur = bytes.NewReader(m.pass1)
		return 0, nil
	}
	return m.cur.Seek(offset, whence)
}

func TestOwnedSeedDigestRefusedBeforeMkdirTemp(t *testing.T) {
	seed := makeTestSeed(t, seedMember{"fixture.txt", tar.TypeReg, "inert payload"})
	goodPin := sha256.Sum256(seed)
	wrongPin := goodPin
	wrongPin[0] ^= 0xff

	t.Run("restoreOwnedSlot_nonexistent_parent_fails_digest_not_mkdir", func(t *testing.T) {
		missingParent := filepath.Join(t.TempDir(), "does-not-exist")
		slot, err := restoreOwnedSlot(t.Context(), missingParent, bytes.NewReader(seed), wrongPin)
		if slot != "" {
			t.Fatalf("expected empty slot, got %q", slot)
		}
		if err == nil {
			t.Fatal("expected digest refusal, got nil")
		}
		if errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restoreOwnedSlot attempted MkdirTemp before verifying digest: %v", err)
		}
		if !strings.Contains(err.Error(), "seed SHA-256 differs from the frozen digest") {
			t.Fatalf("expected digest mismatch refusal, got %v", err)
		}
		if _, statErr := os.Stat(missingParent); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("nonexistent parent state changed: %v", statErr)
		}
	})

	t.Run("prepareOwnedTarget_wrong_pin_refused_before_mkdir", func(t *testing.T) {
		live := t.TempDir()
		notADir := filepath.Join(t.TempDir(), "attempt-parent-is-file")
		if err := os.WriteFile(notADir, []byte("sentinel"), 0600); err != nil {
			t.Fatal(err)
		}
		seedFile := writeSeedFile(t, seed)
		getenv := func(k string) string {
			switch k {
			case "AII_ACCEPTANCE_DISPOSABLE":
				return "1"
			case liveIdentitiesEnv:
				return live
			case "AII_ROOT":
				return notADir
			default:
				return ""
			}
		}
		_, err := prepareOwnedTarget(t.Context(), getenv, seedFile, wrongPin)
		if err == nil {
			t.Fatal("expected digest refusal, got nil")
		}
		if !strings.Contains(err.Error(), "seed SHA-256 differs from the frozen digest") {
			t.Fatalf("prepareOwnedTarget attempted MkdirTemp before verifying digest: %v", err)
		}
	})

	t.Run("valid_pin_positive_case", func(t *testing.T) {
		parent := t.TempDir()
		slot, err := restoreOwnedSlot(t.Context(), parent, bytes.NewReader(seed), goodPin)
		if err != nil {
			t.Fatalf("restoreOwnedSlot valid seed: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(slot, "fixture.txt"))
		if err != nil {
			t.Fatalf("read unpacked fixture: %v", err)
		}
		if string(got) != "inert payload" {
			t.Fatalf("unpacked fixture = %q, want %q", got, "inert payload")
		}
	})
}

func TestOwnedSeedChangedBetweenPassesRefused(t *testing.T) {
	pass1 := makeTestSeed(t, seedMember{"fixture.txt", tar.TypeReg, "original"})
	pass2 := makeTestSeed(t, seedMember{"fixture.txt", tar.TypeReg, "tampered"})
	pin := sha256.Sum256(pass1)

	parent := t.TempDir()
	ms := newMutatingSeed(pass1, pass2)
	slot, err := restoreOwnedSlot(t.Context(), parent, ms, pin)
	if slot != "" {
		t.Fatalf("expected empty slot on between-pass mutation, got %q", slot)
	}
	if err == nil || !strings.Contains(err.Error(), "seed SHA-256 differs from the frozen digest") {
		t.Fatalf("expected second-pass digest refusal, got %v (rewinds=%d)", err, ms.rewinds)
	}
	if ms.rewinds < 2 {
		t.Fatalf("expected initial seek plus rewind before unpack, got rewinds=%d", ms.rewinds)
	}
	items, err := os.ReadDir(parent)
	if err != nil || len(items) != 0 {
		t.Fatalf("expected empty parent after second-pass refusal, got items=%v err=%v", items, err)
	}
}

func TestOwnedSeedCancelDuringFirstPassLeavesNoSlot(t *testing.T) {
	seed := makeTestSeed(t, seedMember{"fixture.txt", tar.TypeReg, "payload"})
	missingParent := filepath.Join(t.TempDir(), "never-created")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	slot, err := restoreOwnedSlot(ctx, missingParent, &cancelSeed{r: bytes.NewReader(seed), cancel: cancel, cancelPass: 1}, sha256.Sum256(seed))
	if slot != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("slot=%q err=%v, want context.Canceled before MkdirTemp", slot, err)
	}
}
