//go:build acceptance

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
)

func hashRegularFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("candidate binary: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("candidate binary must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash candidate binary: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// captureBinding fingerprints the supplied candidate artifact. The release
// launcher must also establish that the responding process is its own child.
func captureBinding(m *acceptance.Manifest, set, commit, binary, seal string) (acceptance.RunBinding, error) {
	r := acceptance.RunBinding{ID: rand.Text(), Set: set, ManifestSHA256: m.SHA256, CandidateCommit: commit, HeldoutSealSHA256: seal}
	sum, err := hashRegularFile(binary)
	if err != nil {
		return r, err
	}
	r.BinarySHA256 = sum
	return r, r.Validate()
}

// captureOwnedBinding pins the candidate executable, seed digest, and v2
// manifest into one run binding before any attempt spawns a child.
func captureOwnedBinding(m *acceptance.OwnedManifest, set, commit, binary, wantBinarySHA, seedSHA, seal string) (acceptance.RunBinding, error) {
	r := acceptance.RunBinding{
		ID:                rand.Text(),
		Set:               set,
		ManifestSHA256:    m.SHA256,
		CandidateCommit:   commit,
		SeedSHA256:        seedSHA,
		HeldoutSealSHA256: seal,
	}
	sum, err := hashRegularFile(binary)
	if err != nil {
		return r, err
	}
	if wantBinarySHA != "" && sum != strings.ToLower(wantBinarySHA) {
		return r, fmt.Errorf("candidate binary SHA-256 %s differs from expected %s", sum, wantBinarySHA)
	}
	r.BinarySHA256 = sum
	if seedSHA == "" {
		return r, fmt.Errorf("owned run requires -seed-sha256")
	}
	return r, r.Validate()
}
