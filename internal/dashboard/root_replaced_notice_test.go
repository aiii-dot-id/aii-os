package dashboard

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestRootReplacedNoticeCoversAllReplacementCausesAndFailedWrite(t *testing.T) {
	seedPair := func(t *testing.T) (dir, caCert, caKey, leafCert string, origRoot []byte) {
		t.Helper()
		dir = t.TempDir()
		m, err := ensureTLS(dir, "127.0.0.1")
		if err != nil {
			t.Fatalf("seed ensureTLS: %v", err)
		}
		caCert = m.CACertPath
		caKey = filepath.Join(dir, "dashboard-ca.key")
		leafCert = m.LeafCert
		origRoot, err = os.ReadFile(caCert)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	forceLoadOrMintCA := func(t *testing.T, leafCert string) {
		t.Helper()
		if err := os.Remove(leafCert); err != nil {
			t.Fatalf("remove leaf to force loadOrMintCA: %v", err)
		}
	}

	writeMismatchedKey := func(t *testing.T, caKey string) {
		t.Helper()
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(caKey, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("first_mint_both_root_files_absent_emits_no_replacement_warning", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "tls")
		logs := logsink.CaptureForTest(t)
		m, err := ensureTLS(dir, "127.0.0.1")
		if err != nil {
			t.Fatalf("first mint ensureTLS: %v", err)
		}
		if _, err := os.Stat(m.CACertPath); err != nil {
			t.Fatalf("first mint did not write CA cert: %v", err)
		}
		logText := strings.ToLower(logs.String())
		if strings.Contains(logText, "remint") || strings.Contains(logText, "replac") {
			t.Fatalf("first mint with both root files absent emitted spurious replacement warning:\n%s", logs.String())
		}
	})

	t.Run("missing_key_with_cert_present_warns_about_replacement_root", func(t *testing.T) {
		dir, caCert, caKey, leafCert, origRoot := seedPair(t)
		if err := os.Remove(caKey); err != nil {
			t.Fatal(err)
		}
		forceLoadOrMintCA(t, leafCert)

		logs := logsink.CaptureForTest(t)
		m, err := ensureTLS(dir, "127.0.0.1")
		if err != nil {
			t.Fatalf("ensureTLS after missing key: %v", err)
		}
		afterRoot, _ := os.ReadFile(m.CACertPath)
		if string(afterRoot) == string(origRoot) {
			t.Fatal("missing-key recovery did not mint a new root")
		}
		logText := logs.String()
		if !strings.Contains(logText, caCert) || (!strings.Contains(strings.ToLower(logText), "install") && !strings.Contains(strings.ToLower(logText), "replac")) {
			t.Fatalf("missing key with cert present replaced root silently; log:\n%s", logText)
		}
	})

	t.Run("inverse_half_pair_missing_cert_with_key_present_warns_about_replacement_root", func(t *testing.T) {
		dir, caCert, _, leafCert, _ := seedPair(t)
		if err := os.Remove(caCert); err != nil {
			t.Fatal(err)
		}
		forceLoadOrMintCA(t, leafCert)

		logs := logsink.CaptureForTest(t)
		if _, err := ensureTLS(dir, "127.0.0.1"); err != nil {
			t.Fatalf("ensureTLS after missing cert: %v", err)
		}
		logText := logs.String()
		if !strings.Contains(logText, caCert) || (!strings.Contains(strings.ToLower(logText), "install") && !strings.Contains(strings.ToLower(logText), "replac")) {
			t.Fatalf("missing cert with key present replaced root silently (misclassified as first mint); log:\n%s", logText)
		}
	})

	t.Run("corrupt_cert_with_key_present_warns_about_replacement_root", func(t *testing.T) {
		dir, caCert, _, leafCert, _ := seedPair(t)
		if err := os.WriteFile(caCert, []byte("CORRUPT CERT BYTES\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		forceLoadOrMintCA(t, leafCert)

		logs := logsink.CaptureForTest(t)
		if _, err := ensureTLS(dir, "127.0.0.1"); err != nil {
			t.Fatalf("ensureTLS after corrupt cert: %v", err)
		}
		logText := logs.String()
		if !strings.Contains(logText, caCert) || (!strings.Contains(strings.ToLower(logText), "install") && !strings.Contains(strings.ToLower(logText), "replac")) {
			t.Fatalf("corrupt cert replaced root silently; log:\n%s", logText)
		}
	})

	t.Run("genuine_read_error_unreadable_key_fails_closed_without_replacement_notice", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0000 read permissions; unprivileged runs exercise this arm")
		}
		dir, caCert, caKey, leafCert, origRoot := seedPair(t)

		unreadableForTest(t, caKey, 0o600)
		forceLoadOrMintCA(t, leafCert)

		logs := logsink.CaptureForTest(t)
		if m, err := ensureTLS(dir, "127.0.0.1"); err == nil {
			t.Fatalf("ensureTLS on an unreadable root key succeeded: %+v", m)
		}
		afterRoot, _ := os.ReadFile(caCert)
		if string(afterRoot) != string(origRoot) {
			t.Fatal("an unreadable root key replaced the installed root")
		}
		if archives, _ := filepath.Glob(caCert + ".replaced-*"); len(archives) != 0 {
			t.Fatalf("an unreadable root key set the installed root aside: %v", archives)
		}
		logText := strings.ToLower(logs.String())
		if strings.Contains(logText, "install the replacement") || strings.Contains(logText, "reminted") {
			t.Fatalf("an unreadable root key said a replacement was made:\n%s", logs.String())
		}
	})

	t.Run("failed_root_write_emits_no_replacement_succeeded_notice", func(t *testing.T) {
		t.Run("readonly_dir_on_mismatch", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root bypasses 0500 dir permissions; unprivileged runs exercise this arm")
			}
			dir, _, caKey, leafCert, _ := seedPair(t)
			writeMismatchedKey(t, caKey)
			forceLoadOrMintCA(t, leafCert)

			unwritableDirForTest(t, dir)

			logs := logsink.CaptureForTest(t)
			_, err := ensureTLS(dir, "127.0.0.1")
			if err == nil {
				t.Fatal("expected ensureTLS to fail when tls dir is 0500")
			}
			logText := strings.ToLower(logs.String())
			if strings.Contains(logText, "install the new") || strings.Contains(logText, "install this") || strings.Contains(logText, "replacement root") {
				t.Fatalf("failed root write falsely emitted replacement-install notice:\n%s", logs.String())
			}
		})

		t.Run("nonempty_dir_blocking_cert_write_even_as_root", func(t *testing.T) {
			dir, caCert, caKey, leafCert, _ := seedPair(t)

			if err := os.Remove(caKey); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(caKey, "blocker"), 0o700); err != nil {
				t.Fatal(err)
			}
			forceLoadOrMintCA(t, leafCert)

			logs := logsink.CaptureForTest(t)
			_, err := ensureTLS(dir, "127.0.0.1")
			if err == nil {
				t.Fatalf("expected ensureTLS to fail when %s is blocked by a non-empty directory", caKey)
			}
			logText := strings.ToLower(logs.String())
			if strings.Contains(logText, "install the new") || strings.Contains(logText, "install this") || strings.Contains(logText, "replacement root") || strings.Contains(logs.String(), caCert) {
				t.Fatalf("failed root write falsely emitted replacement-install notice:\n%s", logs.String())
			}
		})
	})
}
