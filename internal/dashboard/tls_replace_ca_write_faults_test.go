package dashboard

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func standIn[T any](t *testing.T, v *T, with T) {
	t.Helper()
	prev := *v
	*v = with
	t.Cleanup(func() { *v = prev })
}

var errStoodIn = errors.New("stood-in failure")

func writePublishedNotDurable(path, blockType string, der []byte, mode os.FileMode) error {
	if err := writePEM(path, blockType, der, mode); err != nil {
		return err
	}
	return errors.New("write " + filepath.Base(path) + ": published but not durable: stood-in")
}

func failingRootWrite(blockType string, fail func(path, blockType string, der []byte, mode os.FileMode) error) func(string, string, []byte, os.FileMode) error {
	return func(path, bt string, der []byte, mode os.FileMode) error {
		if bt == blockType {
			return fail(path, bt, der, mode)
		}
		return writePEM(path, bt, der, mode)
	}
}

func certRefused(string, string, []byte, os.FileMode) error { return errStoodIn }

func TestAReplaceWhoseRootWriteFailsKeepsTheRootItFound(t *testing.T) {
	faults := map[string]func(string, string, []byte, os.FileMode) error{
		"key_published_not_durable":  failingRootWrite("EC PRIVATE KEY", writePublishedNotDurable),
		"cert_not_published":         failingRootWrite("CERTIFICATE", certRefused),
		"cert_published_not_durable": failingRootWrite("CERTIFICATE", writePublishedNotDurable),
	}
	for label, fault := range faults {
		for _, keyThere := range []bool{true, false} {
			name := label + "/key_there"
			if !keyThere {
				name = label + "/key_absent"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				seedLegacy022RootAndLoopbackLeaf(t, dir)
				if !keyThere {
					if err := os.Remove(filepath.Join(dir, "dashboard-ca.key")); err != nil {
						t.Fatal(err)
					}
				}
				before := readRootPair(t, dir)
				standIn(t, &writeRootPEM, fault)
				_, err := ReplaceCA(dir)
				assertFailedReplaceLeftTheRootItFound(t, dir, before, keyThere, err)
			})
		}
	}

	t.Run("retry_from_a_mismatched_pair_leaves_it_as_found", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		torn, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalECPrivateKey(torn)
		if err != nil {
			t.Fatal(err)
		}
		if err := writePEM(filepath.Join(dir, "dashboard-ca.key"), "EC PRIVATE KEY", der, 0o600); err != nil {
			t.Fatal(err)
		}
		before := readRootPair(t, dir)
		if before.matches(t, dir) {
			t.Fatal("the torn starting pair corresponds")
		}
		standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
		_, err = ReplaceCA(dir)
		assertFailedReplaceLeftTheRootItFound(t, dir, before, false, err)
	})
}

func TestAReplaceWhoseRestoreFailsSaysWhatIsThere(t *testing.T) {
	t.Run("old_pair_back_but_its_write_back_not_proven_durable", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		before := readRootPair(t, dir)
		standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
		standIn(t, &rootRestoreWrite, func(path string, data []byte, mode os.FileMode) (bool, error) {
			if published, err := atomicfile.WriteReplace(path, data, mode); err != nil {
				return published, err
			}
			return true, errors.New("sync after put back: stood-in")
		})
		_, err := ReplaceCA(dir)
		after := readRootPair(t, dir)
		if err == nil || !bytes.Equal(after.cert, before.cert) || !bytes.Equal(after.key, before.key) || !after.matches(t, dir) {
			t.Fatalf("expected a reported failure with the old pair back: err=%v", err)
		}
		for _, want := range []string{"stood-in failure", "is in place again, but writing it back reported an error", "sync after put back: stood-in"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("the failure does not say %q: %v", want, err)
			}
		}
	})

	t.Run("new_key_removed_but_its_removal_not_proven_durable", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		if err := os.Remove(filepath.Join(dir, "dashboard-ca.key")); err != nil {
			t.Fatal(err)
		}
		before := readRootPair(t, dir)
		var synced []string
		standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
		standIn(t, &rootRestoreSyncDir, func(path string) error {
			synced = append(synced, path)
			return errors.New("directory sync: stood-in")
		})
		_, err := ReplaceCA(dir)
		after := readRootPair(t, dir)
		if err == nil || !bytes.Equal(after.cert, before.cert) || after.keyThere {
			t.Fatalf("expected a reported failure with the old certificate and no key: err=%v key there %v", err, after.keyThere)
		}
		if len(synced) != 1 || filepath.Clean(synced[0]) != filepath.Clean(dir) {
			t.Fatalf("the directory sync after removing the new key was not asked for once, of %s: %q", dir, synced)
		}
		for _, want := range []string{"stood-in failure", "is in place again, but writing it back reported an error", "after removing the new root key", "directory sync: stood-in"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("the failure does not say %q: %v", want, err)
			}
		}
		if strings.Contains(err.Error(), "was left in place") {
			t.Fatalf("a removal not proven durable was reported as the root left in place: %v", err)
		}
	})

	t.Run("refused_cert_rollback_keeps_the_new_pair_whole", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		before := readRootPair(t, dir)
		certPath := filepath.Join(dir, "dashboard-ca.crt")
		standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", writePublishedNotDurable))
		standIn(t, &rootRestoreWrite, func(path string, data []byte, mode os.FileMode) (bool, error) {
			if path == certPath {
				return false, errors.New("cert put back refused: stood-in")
			}
			return atomicfile.WriteReplace(path, data, mode)
		})
		_, err := ReplaceCA(dir)
		after := readRootPair(t, dir)
		if err == nil {
			t.Fatal("the replace reported success although the certificate write failed")
		}
		if bytes.Equal(after.cert, before.cert) || bytes.Equal(after.key, before.key) {
			t.Fatalf("expected the new pair to stay whole when the certificate could not be put back: err=%v", err)
		}
		if !after.matches(t, dir) {
			t.Fatalf("THE OLD KEY WAS PUT BESIDE THE NEW CERTIFICATE: the new pair no longer corresponds: %v", err)
		}
		for _, want := range []string{"a new local root and its key are in place and correspond", "Install the new local root on each device that connects", "cert put back refused: stood-in"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("the failure does not say %q: %v", want, err)
			}
		}
	})

	t.Run("failed_read_back_says_it_cannot_tell", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		before := readRootPair(t, dir)
		standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
		standIn(t, &rootReadBack, func(string) ([]byte, error) { return nil, errors.New("read back: stood-in") })
		_, err := ReplaceCA(dir)
		if err == nil || !strings.Contains(err.Error(), "certificate could not be read back to tell what is in place now") || !strings.Contains(err.Error(), "read back: stood-in") || !strings.Contains(err.Error(), rootCertUnreadableRecovery(dir)) {
			t.Fatalf("the failure does not say the pair could not be read back, and how to recover: %v", err)
		}
		if strings.Contains(err.Error(), "was left in place") {
			t.Fatalf("a pair that could not be read back was said to be left in place: %v", err)
		}
		after := readRootPair(t, dir)
		t.Logf("pair on disk: old cert %v, old key %v", bytes.Equal(after.cert, before.cert), bytes.Equal(after.key, before.key))
	})

	t.Run("old_key_not_put_back_says_they_do_not_correspond", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		err := replaceLeavingAMismatch(t, dir)
		for _, want := range []string{"do not correspond", "key put back refused: stood-in", rootMismatchRecovery(dir), replaceCACommand(dir)} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("the failure does not say %q: %v", want, err)
			}
		}
	})

	t.Run("the_named_action_recovers_the_mismatch_left_behind", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		_ = replaceLeavingAMismatch(t, dir)
		left := readRootPair(t, dir)
		if left.matches(t, dir) {
			t.Fatal("the failed rollback did not leave a pair that does not correspond")
		}
		res, err := ReplaceCA(dir)
		if err != nil {
			t.Fatalf("running the replace again, as the message says, did not recover: %v", err)
		}
		after := readRootPair(t, dir)
		if bytes.Equal(after.cert, left.cert) || bytes.Equal(after.key, left.key) || !after.matches(t, dir) {
			t.Fatal("running the replace again did not leave a new certificate and key that correspond")
		}
		archived, rerr := os.ReadFile(res.ArchivePath)
		if rerr != nil || !bytes.Equal(archived, left.cert) {
			t.Fatalf("the certificate the mismatch held was not archived by the recovering replace: %v", rerr)
		}
	})

	t.Run("the_next_start_mints_a_new_root_from_the_mismatch_as_said", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		_ = replaceLeavingAMismatch(t, dir)
		left := readRootPair(t, dir)
		certPath, keyPath := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
		before := asideFiles(t, certPath)
		if _, _, _, replaced, err := loadOrMintCA(certPath, keyPath); err != nil || !replaced {
			t.Fatalf("the next start did not mint a new root from the mismatch: replaced=%v err=%v", replaced, err)
		}
		after := readRootPair(t, dir)
		if bytes.Equal(after.cert, left.cert) || !after.matches(t, dir) {
			t.Fatal("after the next start the root is not a new pair that corresponds")
		}
		assertOneMoreAside(t, certPath, before, left.cert)
	})
}

func replaceLeavingAMismatch(t *testing.T, dir string) error {
	t.Helper()
	keyPath := filepath.Join(dir, "dashboard-ca.key")
	prevMint, prevRestore := writeRootPEM, rootRestoreWrite
	writeRootPEM = failingRootWrite("CERTIFICATE", certRefused)
	rootRestoreWrite = func(path string, data []byte, mode os.FileMode) (bool, error) {
		if path == keyPath {
			return false, errors.New("key put back refused: stood-in")
		}
		return atomicfile.WriteReplace(path, data, mode)
	}
	_, err := ReplaceCA(dir)
	writeRootPEM, rootRestoreWrite = prevMint, prevRestore
	if err == nil {
		t.Fatal("the replace with its certificate write and key put-back refused reported success")
	}
	return err
}

func asideFiles(t *testing.T, certPath string) map[string][]byte {
	t.Helper()
	names, err := filepath.Glob(certPath + ".replaced-*")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = b
	}
	return out
}

func assertOneMoreAside(t *testing.T, certPath string, before map[string][]byte, want []byte) {
	t.Helper()
	after := asideFiles(t, certPath)
	for n, b := range before {
		if !bytes.Equal(after[n], b) {
			t.Fatalf("%s, there before the start, was changed or removed by it", filepath.Base(n))
		}
	}
	var added []string
	for n := range after {
		if _, ok := before[n]; !ok {
			added = append(added, n)
		}
	}
	if len(added) != 1 || !bytes.Equal(after[added[0]], want) {
		t.Fatalf("the start set aside %d new files (%q); want exactly one holding the certificate it replaced", len(added), added)
	}
}
