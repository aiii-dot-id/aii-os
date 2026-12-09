package dashboard

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type rootPairFiles struct {
	cert, key []byte
	keyThere  bool
}

func readRootPair(t *testing.T, dir string) rootPairFiles {
	t.Helper()
	var p rootPairFiles
	var err error
	if p.cert, err = os.ReadFile(filepath.Join(dir, "dashboard-ca.crt")); err != nil {
		t.Fatalf("read root cert: %v", err)
	}
	p.key, err = os.ReadFile(filepath.Join(dir, "dashboard-ca.key"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		t.Fatalf("read root key: %v", err)
	default:
		p.keyThere = true
	}
	return p
}

func (p rootPairFiles) matches(t *testing.T, dir string) bool {
	t.Helper()
	_, _, err := loadPair(filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key"))
	return err == nil
}

func assertFailedReplaceLeftTheRootItFound(t *testing.T, dir string, before rootPairFiles, beforeMatched bool, replaceErr error) {
	t.Helper()
	if replaceErr == nil {
		t.Fatal("the replace was expected to report failure")
	}
	after := readRootPair(t, dir)
	if !bytes.Equal(after.cert, before.cert) {
		t.Fatalf("the replace reported failure (%v) but the root certificate is not the one it found", replaceErr)
	}
	if after.keyThere != before.keyThere || !bytes.Equal(after.key, before.key) {
		t.Fatalf("THE REPLACE REPORTED FAILURE (%v) BUT THE ROOT KEY IS NOT THE ONE IT FOUND (there before %v, after %v)", replaceErr, before.keyThere, after.keyThere)
	}
	if beforeMatched && !after.matches(t, dir) {
		t.Fatalf("after a failed replace the root certificate and key no longer correspond: %v", replaceErr)
	}
	if !strings.Contains(replaceErr.Error(), "the local root found before the replace was left in place") {
		t.Fatalf("the failure does not say the root it found was left in place: %v", replaceErr)
	}
}

func assertReplacedWithANewPair(t *testing.T, dir string, before rootPairFiles, replaceErr error) {
	t.Helper()
	if replaceErr != nil {
		t.Fatalf("the replace was expected to succeed: %v", replaceErr)
	}
	after := readRootPair(t, dir)
	if bytes.Equal(after.cert, before.cert) || bytes.Equal(after.key, before.key) {
		t.Fatal("the replace reported success but the root certificate or key is the one it found")
	}
	if !after.matches(t, dir) {
		t.Fatal("after a successful replace the new root certificate and key do not correspond")
	}
}

func TestAReplaceOverAReadOnlyRootCertKeepsItsWord(t *testing.T) {
	dir := t.TempDir()
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	certPath := filepath.Join(dir, "dashboard-ca.crt")
	if err := os.Chmod(certPath, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(certPath, 0o644) })
	before := readRootPair(t, dir)
	if !before.matches(t, dir) {
		t.Fatal("the seeded root certificate and key do not correspond")
	}
	_, err := ReplaceCA(dir)
	t.Logf("read-only root certificate on %s: replace answered %v", runtime.GOOS, err)
	if runtime.GOOS != "windows" {
		assertReplacedWithANewPair(t, dir, before, err)
		return
	}
	if err == nil || !strings.Contains(err.Error(), "write dashboard-ca.crt") {
		t.Fatalf("on Windows the replace was expected to fail writing the read-only root certificate, got %v", err)
	}
	assertFailedReplaceLeftTheRootItFound(t, dir, before, true, err)
}
