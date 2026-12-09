package dashboard

import (
	"bytes"
	"crypto/x509"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readBackFailing(t *testing.T, path string, err error) {
	t.Helper()
	standIn(t, &rootReadBack, func(p string) ([]byte, error) {
		if p == path {
			return nil, &fs.PathError{Op: "open", Path: p, Err: err}
		}
		return os.ReadFile(p)
	})
}

func makeUnreadable(t *testing.T, path string) (putBack func()) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func failedReplaceSays(t *testing.T, dir string, want ...string) {
	t.Helper()
	standIn(t, &writeRootPEM, failingRootWrite("CERTIFICATE", certRefused))
	_, err := ReplaceCA(dir)
	if err == nil {
		t.Fatal("the replace with its certificate write refused reported success")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("the failure does not say %q:\n%v", w, err)
		}
	}
	if strings.Contains(err.Error(), "was left in place") {
		t.Fatalf("a state that is not the root found was said to be left in place: %v", err)
	}
}

func TestEachRootStateAFailedReplaceLeavesIsSaidAsStartupTreatsIt(t *testing.T) {
	t.Run("missing_certificate", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		certPath, keyPath := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
		readBackFailing(t, certPath, fs.ErrNotExist)
		failedReplaceSays(t, dir, "certificate is missing", rootCertMissingRecovery)
		rootReadBack = os.ReadFile
		writeRootPEM = writeRootPEMForStates

		if err := os.Remove(certPath); err != nil {
			t.Fatal(err)
		}
		if _, err := ReplaceCA(dir); err == nil {
			t.Fatal("a replace ran without a certificate")
		}
		if _, _, minted, replaced, err := loadOrMintCA(certPath, keyPath); err != nil || !(minted || replaced) {
			t.Fatalf("the next start did not mint a new root: minted=%v replaced=%v err=%v", minted, replaced, err)
		}
		if !readRootPair(t, dir).matches(t, dir) {
			t.Fatal("the new root's certificate and key do not correspond")
		}
	})
	t.Run("unreadable_certificate", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		certPath, keyPath := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
		readBackFailing(t, certPath, fs.ErrPermission)
		failedReplaceSays(t, dir, "certificate could not be read back", rootCertUnreadableRecovery(dir), replaceCACommand(dir))
		rootReadBack = os.ReadFile
		writeRootPEM = writeRootPEMForStates

		keyBefore, _ := os.ReadFile(keyPath)
		putBack := makeUnreadable(t, certPath)
		if _, err := ensureTLS(dir, "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "read TLS root pair") {
			t.Fatalf("with the certificate unreadable the dashboard started, or failed for another reason: %v", err)
		}
		if keyAfter, _ := os.ReadFile(keyPath); !bytes.Equal(keyAfter, keyBefore) {
			t.Fatal("with the certificate unreadable, startup changed the key")
		}

		putBack()
		if _, err := ReplaceCA(dir); err != nil {
			t.Fatalf("the named action did not recover: %v", err)
		}
	})
	t.Run("unreadable_key", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		certPath, keyPath := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
		if _, err := ensureTLS(dir, "127.0.0.1"); err != nil {
			t.Fatalf("fixture: %v", err)
		}
		readBackFailing(t, keyPath, fs.ErrPermission)
		failedReplaceSays(t, dir, "key could not be read back", rootKeyUnreadableRecovery(dir), replaceCACommand(dir))
		rootReadBack = os.ReadFile
		writeRootPEM = writeRootPEMForStates

		certBefore, _ := os.ReadFile(certPath)
		putBack := makeUnreadable(t, keyPath)
		m, err := ensureTLS(dir, "127.0.0.1")
		if err != nil || m.Regenerated {
			t.Fatalf("with the key unreadable and a certificate that chains, startup did not serve it unchanged: %+v %v", m, err)
		}
		if certAfter, _ := os.ReadFile(certPath); !bytes.Equal(certAfter, certBefore) {
			t.Fatal("startup changed the root certificate")
		}

		putBack()
		leafPath := filepath.Join(dir, "dashboard.crt")
		root := parsePEMCert(certPath)
		reissue(t, leafPath, time.Now().Add(renewHeadroom/2), root, readECKey(t, keyPath), readECKey(t, filepath.Join(dir, "dashboard.key")))
		pool := x509.NewCertPool()
		pool.AddCert(root)
		if leaf := parsePEMCert(leafPath); leaf == nil || time.Now().After(leaf.NotAfter) {
			t.Fatal("control: the reissued leaf does not parse or has already expired")
		} else if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
			t.Fatalf("control: the reissued leaf does not chain to the root in place: %v", err)
		}
		leafBefore, _ := os.ReadFile(leafPath)
		putBack = makeUnreadable(t, keyPath)
		if _, err := ensureTLS(dir, "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "read TLS root pair") {
			t.Fatalf("with the key unreadable and a certificate that chains but is due for renewal, the dashboard started, or failed for another reason: %v", err)
		}
		if leafAfter, _ := os.ReadFile(leafPath); !bytes.Equal(leafAfter, leafBefore) {
			t.Fatal("with the key unreadable, startup changed the certificate due for renewal")
		}

		for _, n := range []string{"dashboard.crt", "dashboard.key"} {
			if err := os.Remove(filepath.Join(dir, n)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ensureTLS(dir, "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "read TLS root pair") {
			t.Fatalf("with the key unreadable and no certificate to serve, the dashboard started, or failed for another reason: %v", err)
		}
		putBack()
		if _, err := ReplaceCA(dir); err != nil {
			t.Fatalf("the named action did not recover: %v", err)
		}
	})
	t.Run("missing_key", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)
		certPath, keyPath := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
		readBackFailing(t, keyPath, fs.ErrNotExist)
		failedReplaceSays(t, dir, "key is missing", rootMismatchRecovery(dir), replaceCACommand(dir))
		rootReadBack = os.ReadFile
		writeRootPEM = writeRootPEMForStates

		if err := os.Remove(keyPath); err != nil {
			t.Fatal(err)
		}
		if _, err := ReplaceCA(dir); err != nil {
			t.Fatalf("the named action did not recover from a missing key: %v", err)
		}
		if !readRootPair(t, dir).matches(t, dir) {
			t.Fatal("after the replace the certificate and key do not correspond")
		}
		_ = certPath
	})
}

var writeRootPEMForStates = writeRootPEM

func TestTheNextStartNeverSetsARootAsideOverAnother(t *testing.T) {
	dir := t.TempDir()
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	_ = replaceLeavingAMismatch(t, dir)
	left := readRootPair(t, dir)
	certPath, keyPath := filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key")
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		name := certPath + ".replaced-" + now.Add(time.Duration(i)*time.Second).Format("20060102T150405Z")
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			if err := os.WriteFile(name, []byte("taken before the start\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := asideFiles(t, certPath)
	if _, _, _, replaced, err := loadOrMintCA(certPath, keyPath); err != nil || !replaced {
		t.Fatalf("the next start did not mint a new root from the mismatch: replaced=%v err=%v", replaced, err)
	}
	assertOneMoreAside(t, certPath, before, left.cert)
}
