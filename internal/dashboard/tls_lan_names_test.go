package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func seedLegacy022RootAndLoopbackLeaf(t *testing.T, dir string) (caCertBytes, caKeyBytes []byte) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1001),
		Subject: pkix.Name{
			CommonName:   "AII OS local dashboard CA (legacy 0.2.2 test fixture)",
			Organization: []string{"AII OS — local, not an AIII root"},
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(caLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		PermittedDNSDomains:   []string{"localhost"},
		PermittedIPRanges: []*net.IPNet{
			{IP: net.IPv4(127, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
			{IP: net.IPv4(10, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
			{IP: net.IPv4(172, 16, 0, 0), Mask: net.CIDRMask(12, 32)},
			{IP: net.IPv4(192, 168, 0, 0), Mask: net.CIDRMask(16, 32)},
			{IP: net.IPv6loopback, Mask: net.CIDRMask(128, 128)},
		},
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caKeyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		t.Fatal(err)
	}
	caKeyPath := filepath.Join(dir, "dashboard-ca.key")
	caCertPath := filepath.Join(dir, "dashboard-ca.crt")
	if err := writePEM(caKeyPath, "EC PRIVATE KEY", caKeyDER, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writePEM(caCertPath, "CERTIFICATE", caDER, 0o644); err != nil {
		t.Fatal(err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1002),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(leafLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePEM(filepath.Join(dir, "dashboard.key"), "EC PRIVATE KEY", leafKeyDER, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writePEM(filepath.Join(dir, "dashboard.crt"), "CERTIFICATE", leafDER, 0o644); err != nil {
		t.Fatal(err)
	}

	caCertBytes, err = os.ReadFile(caCertPath)
	if err != nil {
		t.Fatal(err)
	}
	caKeyBytes, err = os.ReadFile(caKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	return caCertBytes, caKeyBytes
}

func loopbackFakeListen(network, _ string) (net.Listener, error) {
	return net.Listen(network, "127.0.0.1:0")
}

func TestLANNameConstraintsMatrix(t *testing.T) {
	positives := []struct {
		host       string
		verifyName string
	}{
		{"localhost", "localhost"},
		{"box.localhost", "box.localhost"},
		{"studio.local", "studio.local"},
		{"STUDIO.LOCAL.", "studio.local"},
		{"box.home.arpa", "box.home.arpa"},
		{"host.internal", "host.internal"},
		{"192.168.1.20", "192.168.1.20"},
		{"fc00::1", "fc00::1"},
		{"fd12:3456:789a::1", "fd12:3456:789a::1"},
	}
	for _, tc := range positives {
		t.Run("permit/"+tc.host, func(t *testing.T) {
			dir := t.TempDir()
			m, err := ensureTLS(dir, tc.host)
			if err != nil {
				t.Fatalf("ensureTLS(%q): %v", tc.host, err)
			}
			if m.Unnamed != "" {
				t.Fatalf("%q: expected Unnamed==\"\", got %q", tc.host, m.Unnamed)
			}
			if err := verifies(t, m, tc.verifyName); err != nil {
				t.Fatalf("%q: x509.Verify(%q) failed: %v", tc.host, tc.verifyName, err)
			}
			again, err := ensureTLS(dir, tc.host)
			if err != nil {
				t.Fatalf("%q second ensureTLS: %v", tc.host, err)
			}
			if again.Regenerated || again.Unnamed != "" {
				t.Fatalf("%q not reused cleanly: regenerated=%v unnamed=%q", tc.host, again.Regenerated, again.Unnamed)
			}
		})
	}

	negatives := []struct {
		host       string
		verifyName string
	}{
		{"local", "local"},
		{"LOCAL.", "local"},
		{"internal", "internal"},
		{"home.arpa", "home.arpa"},
		{"mybox", "mybox"},
		{"mylocal", "mylocal"},
		{"studio.local.example", "studio.local.example"},
		{"studio.lan", "studio.lan"},
		{"mybox.example", "mybox.example"},
		{"aii.myhouse.net", "aii.myhouse.net"},
		{"192.0.2.2", "192.0.2.2"},
		{"fe80::1", "fe80::1"},
		{"2001:db8::1", "2001:db8::1"},
	}
	for _, tc := range negatives {
		t.Run("refuse/"+tc.host, func(t *testing.T) {
			dir := t.TempDir()
			m, err := ensureTLS(dir, tc.host)
			if err != nil {
				t.Fatalf("ensureTLS(%q): %v", tc.host, err)
			}
			ca := parseLeaf(t, m.CACertPath)
			if permits(ca, tc.host) {
				t.Fatalf("%q: permits(ca, %q) = true, want false", tc.host, tc.host)
			}
			if m.Unnamed != tc.host {
				t.Fatalf("%q: m.Unnamed = %q, want %q", tc.host, m.Unnamed, tc.host)
			}
			if err := verifies(t, m, tc.verifyName); err == nil {
				t.Fatalf("%q: leaf unexpectedly verified for refused name %q", tc.host, tc.verifyName)
			}
			for _, lb := range []string{"localhost", "127.0.0.1", "::1"} {
				if err := verifies(t, m, lb); err != nil {
					t.Fatalf("%q: loopback fallback %q failed: %v", tc.host, lb, err)
				}
			}

			leafNaming(t, m, tc.verifyName, "localhost", "127.0.0.1")
			if err := verifies(t, m, tc.verifyName); err == nil {
				t.Fatalf("%q: forged leaf naming %q unexpectedly passed root Name Constraints", tc.host, tc.verifyName)
			}
		})
	}
}

func TestRootPreservedAcrossPermittedLANAndIPSwitches(t *testing.T) {
	dir := t.TempDir()
	before, err := ensureTLS(dir, "mybox.example")
	if err != nil {
		t.Fatal(err)
	}
	if before.Unnamed != "mybox.example" {
		t.Fatalf("mybox.example: Unnamed=%q, want mybox.example", before.Unnamed)
	}
	heldRoot := parseLeaf(t, before.CACertPath)
	heldPool := x509.NewCertPool()
	heldPool.AddCert(heldRoot)

	if _, err := parseLeaf(t, before.LeafCert).Verify(x509.VerifyOptions{
		DNSName:   "localhost",
		Roots:     heldPool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Fatalf("mybox.example leaf must verify for localhost under held root: %v", err)
	}
	if _, err := parseLeaf(t, before.LeafCert).Verify(x509.VerifyOptions{
		DNSName:   "mybox.example",
		Roots:     heldPool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err == nil {
		t.Fatal("mybox.example leaf must NOT verify for mybox.example under held root")
	}

	for _, host := range []string{"studio.local", "box.home.arpa", "host.internal", "192.168.1.20", "fd12:3456:789a::1"} {
		m, err := ensureTLS(dir, host)
		if err != nil {
			t.Fatalf("ensureTLS(%q): %v", host, err)
		}
		if !m.Regenerated {
			t.Fatalf("%q: expected Regenerated=true on host switch", host)
		}
		if m.Unnamed != "" {
			t.Fatalf("%q: expected Unnamed==\"\", got %q", host, m.Unnamed)
		}
		if !slices.Equal(parseLeaf(t, m.CACertPath).Raw, heldRoot.Raw) {
			t.Fatalf("%q: root CA certificate changed across host switch", host)
		}
		if _, err := parseLeaf(t, m.LeafCert).Verify(x509.VerifyOptions{
			DNSName:   host,
			Roots:     heldPool,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			t.Fatalf("%q: leaf did not verify under original held root: %v", host, err)
		}
	}
}

func TestHealthyLegacyRootWithReusableLeafPreservedAndAnnouncesCommandAtStart(t *testing.T) {
	for _, host := range []string{"studio.local", "fd12:3456:789a::1"} {
		t.Run(host, func(t *testing.T) {
			dir := t.TempDir()
			beforeCert, beforeKey := seedLegacy022RootAndLoopbackLeaf(t, dir)

			if !usable(filepath.Join(dir, "dashboard.crt"), filepath.Join(dir, "dashboard.key"), filepath.Join(dir, "dashboard-ca.crt"), host) {
				t.Fatalf("%q: precondition failed — expected legacy loopback leaf to hit usable() reuse path", host)
			}

			logs := logsink.CaptureForTest(t)

			s := New(host, 0, &WSHandler{})
			if _, err := s.StartWithListen(dir, loopbackFakeListen); err != nil {
				t.Fatalf("StartWithListen(%q): %v", host, err)
			}
			t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

			afterCert, err := os.ReadFile(filepath.Join(dir, "dashboard-ca.crt"))
			if err != nil {
				t.Fatal(err)
			}
			afterKey, err := os.ReadFile(filepath.Join(dir, "dashboard-ca.key"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(beforeCert, afterCert) || !bytes.Equal(beforeKey, afterKey) {
				t.Fatalf("%q: healthy unexpired legacy root was silently replaced on startup", host)
			}

			logged := logs.String()
			if !strings.Contains(logged, host) {
				t.Fatalf("%q: logsink capture missed startup notice altogether; log:\n%s", host, logged)
			}
			if !strings.Contains(logged, "aii dashboard-replace-ca") {
				t.Fatalf("%q: startup notice did not name 'aii dashboard-replace-ca'; log:\n%s", host, logged)
			}
			if !strings.Contains(strings.ToLower(logged), "restart") {
				t.Fatalf("%q: startup notice did not instruct operator to restart the dashboard; log:\n%s", host, logged)
			}
			if !strings.Contains(logged, "on each device that connects") {
				t.Fatalf("%q: startup notice must say 'on each device that connects'; log:\n%s", host, logged)
			}
			if strings.Contains(logged, " — ") {
				t.Fatalf("%q: startup notice must put command on its own line with no dash joining it to the sentence; log:\n%s", host, logged)
			}
			foundOwnLine := false
			for _, ln := range strings.Split(logged, "\n") {
				if strings.HasPrefix(strings.TrimSpace(ln), "aii dashboard-replace-ca ") {
					foundOwnLine = true
					break
				}
			}
			if !foundOwnLine {
				t.Fatalf("%q: startup notice did not place 'aii dashboard-replace-ca ...' on its own line; log:\n%s", host, logged)
			}
		})
	}
}

func TestUnnamedLineStatesPermittedLANNamesAndPublicSuffixBoundary(t *testing.T) {
	line := UnnamedLine("aii.myhouse.net")
	for _, want := range []string{
		"aii.myhouse.net",
		"private address (IPv4, or an IPv6 address beginning fc or fd)",
		".local",
		".home.arpa",
		".internal",
		"public name needs its own trusted certificate",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("UnnamedLine missing %q: %q", want, line)
		}
	}
	if strings.Contains(line, "public-suffix") {
		t.Errorf("UnnamedLine must not use jargon 'public-suffix': %q", line)
	}
}

func TestReplaceCAArchiveVerificationFailureLeavesPairIntact(t *testing.T) {
	t.Run("mismatched_certificate_in_archive_preserves_old_pair", func(t *testing.T) {
		dir := t.TempDir()
		seedLegacy022RootAndLoopbackLeaf(t, dir)

		otherDir := t.TempDir()
		otherCertBytes, _ := seedLegacy022RootAndLoopbackLeaf(t, otherDir)

		origFiles := []string{"dashboard-ca.crt", "dashboard-ca.key", "dashboard.crt", "dashboard.key"}
		before := make(map[string][]byte, len(origFiles))
		for _, name := range origFiles {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			before[name] = b
		}

		afterArchiveWriteForTest = func(archivePath string) error {
			return os.WriteFile(archivePath, otherCertBytes, 0o644)
		}
		t.Cleanup(func() { afterArchiveWriteForTest = nil })

		res, err := ReplaceCA(dir)
		if err == nil {
			t.Fatalf("ReplaceCA unexpectedly succeeded despite mismatched archive certificate: %+v", res)
		}
		if !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("unexpected error for mismatched archive cert: %v", err)
		}
		if archives, _ := filepath.Glob(filepath.Join(dir, "dashboard-ca.crt.replaced-*")); len(archives) != 0 {
			t.Fatalf("unverified archive was left behind: %v", archives)
		}
		for _, name := range origFiles {
			after, rerr := os.ReadFile(filepath.Join(dir, name))
			if rerr != nil {
				t.Fatalf("read %s after failed ReplaceCA: %v", name, rerr)
			}
			if !bytes.Equal(after, before[name]) {
				t.Fatalf("%s was modified despite archive verification failure", name)
			}
		}
	})

	t.Run("positive_readback_archives_old_cert_and_mints_lan_capable_root", func(t *testing.T) {
		dir := t.TempDir()
		beforeCert, _ := seedLegacy022RootAndLoopbackLeaf(t, dir)
		oldCert := parseLeaf(t, filepath.Join(dir, "dashboard-ca.crt"))

		res, err := ReplaceCA(dir)
		if err != nil {
			t.Fatalf("ReplaceCA: %v", err)
		}
		if res.OldFingerprint == "" || res.NewFingerprint == "" || res.OldFingerprint == res.NewFingerprint {
			t.Fatalf("unexpected fingerprints: old=%q new=%q", res.OldFingerprint, res.NewFingerprint)
		}
		archivedBytes, err := os.ReadFile(res.ArchivePath)
		if err != nil {
			t.Fatalf("read archive %s: %v", res.ArchivePath, err)
		}
		if !bytes.Equal(archivedBytes, beforeCert) {
			t.Fatal("archived root PEM bytes differ from original legacy root")
		}
		if !bytes.Equal(parseLeaf(t, res.ArchivePath).Raw, oldCert.Raw) {
			t.Fatal("archived root DER differs from original legacy root")
		}
		if keyBackups, _ := filepath.Glob(filepath.Join(dir, "dashboard-ca.key.*")); len(keyBackups) != 0 {
			t.Fatalf("old CA private key was archived: %v", keyBackups)
		}
		newRoot := parseLeaf(t, filepath.Join(dir, "dashboard-ca.crt"))
		for _, host := range []string{"studio.local", "box.home.arpa", "host.internal", "fd12:3456:789a::1"} {
			if !permits(newRoot, host) {
				t.Fatalf("replacement root does not permit %q", host)
			}
		}
	})
}

func TestOrdinaryStartupPreservesRootOnUnreadableCAKey(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0000 file permissions; non-root account exercises this control")
	}

	t.Run("reusable_leaf_preserved_when_ca_key_unreadable", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := ensureTLS(dir, "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
		origNames := []string{"dashboard-ca.crt", "dashboard-ca.key", "dashboard.crt", "dashboard.key"}
		before := make(map[string][]byte, len(origNames))
		for _, name := range origNames {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			before[name] = b
		}

		caKeyPath := filepath.Join(dir, "dashboard-ca.key")

		readable := unreadableForTest(t, caKeyPath, 0o600)

		m, err := ensureTLS(dir, "127.0.0.1")
		if err != nil {
			t.Fatalf("ensureTLS with valid reusable leaf and unreadable CA key failed: %v", err)
		}
		if m.Regenerated {
			t.Fatal("ordinary startup silently rotated or reminted while valid leaf was reusable and CA key was unreadable")
		}
		if archives, _ := filepath.Glob(filepath.Join(dir, "dashboard-ca.crt.replaced-*")); len(archives) != 0 {
			t.Fatalf("ordinary startup archived installed root on unreadable CA key: %v", archives)
		}
		readable()
		for _, name := range origNames {
			after, rerr := os.ReadFile(filepath.Join(dir, name))
			if rerr != nil {
				t.Fatal(rerr)
			}
			if !bytes.Equal(after, before[name]) {
				t.Fatalf("%s was modified on unreadable CA key", name)
			}
		}
	})

	t.Run("remint_needed_fails_closed_when_ca_key_unreadable", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := ensureTLS(dir, "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
		beforeCert, err := os.ReadFile(filepath.Join(dir, "dashboard-ca.crt"))
		if err != nil {
			t.Fatal(err)
		}
		caKeyPath := filepath.Join(dir, "dashboard-ca.key")
		beforeKey, err := os.ReadFile(caKeyPath)
		if err != nil {
			t.Fatal(err)
		}

		readable := unreadableForTest(t, caKeyPath, 0o600)

		if m, err := ensureTLS(dir, "192.168.1.20"); err == nil {
			t.Fatalf("ensureTLS unexpectedly succeeded and rotated root on unreadable CA key: %+v", m)
		}
		if archives, _ := filepath.Glob(filepath.Join(dir, "dashboard-ca.crt.replaced-*")); len(archives) != 0 {
			t.Fatalf("loadOrMintCA archived installed root on unreadable CA key: %v", archives)
		}
		readable()
		afterCert, _ := os.ReadFile(filepath.Join(dir, "dashboard-ca.crt"))
		afterKey, _ := os.ReadFile(caKeyPath)
		if !bytes.Equal(afterCert, beforeCert) || !bytes.Equal(afterKey, beforeKey) {
			t.Fatal("installed root cert or key was modified despite indeterminate CA key read error")
		}
	})
}

func TestConcurrentReplaceCAAndStartupSerializeRootPublication(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")
	seedLegacy022RootAndLoopbackLeaf(t, dir)
	origCert := parseLeaf(t, filepath.Join(dir, "dashboard-ca.crt"))
	origFP := certFingerprintSHA256(origCert.Raw)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var paused atomic.Bool
	afterArchiveWriteForTest = func(string) error {
		if paused.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return nil
	}
	t.Cleanup(func() { afterArchiveWriteForTest = nil })

	type repOutcome struct {
		res *ReplaceCAResult
		err error
	}
	r1Ch := make(chan repOutcome, 1)
	go func() {
		res, err := ReplaceCA(dir)
		r1Ch <- repOutcome{res, err}
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first ReplaceCA never reached post-archive barrier")
	}

	r2Ch := make(chan repOutcome, 1)
	go func() {
		res, err := ReplaceCA(dir)
		r2Ch <- repOutcome{res, err}
	}()

	type startOutcome struct {
		mat *TLSMaterial
		err error
	}
	sCh := make(chan startOutcome, 1)
	go func() {
		mat, err := ensureTLS(dir, "studio.local")
		sCh <- startOutcome{mat, err}
	}()

	select {
	case out := <-r2Ch:
		close(release)
		t.Fatalf("second ReplaceCA overlapped and completed while first ReplaceCA was still in progress: res=%+v err=%v", out.res, out.err)
	case out := <-sCh:
		close(release)
		t.Fatalf("ensureTLS overlapped and completed while ReplaceCA was still in progress: mat=%+v err=%v", out.mat, out.err)
	case <-time.After(150 * time.Millisecond):
	}

	close(release)
	o1 := <-r1Ch
	o2 := <-r2Ch
	os1 := <-sCh

	if o1.err != nil {
		t.Fatalf("first ReplaceCA failed: %v", o1.err)
	}
	if o2.err != nil {
		t.Fatalf("second ReplaceCA failed: %v", o2.err)
	}
	if os1.err != nil {
		t.Fatalf("concurrent ensureTLS failed: %v", os1.err)
	}
	if o1.res.OldFingerprint != origFP {
		t.Fatalf("first ReplaceCA archived %s, want original %s", o1.res.OldFingerprint, origFP)
	}
	if o2.res.OldFingerprint != o1.res.NewFingerprint {
		t.Fatalf("second ReplaceCA archived %s, want first ReplaceCA's new root %s (generation lost or overlapped)", o2.res.OldFingerprint, o1.res.NewFingerprint)
	}
	finalCA, _, err := loadPair(filepath.Join(dir, "dashboard-ca.crt"), filepath.Join(dir, "dashboard-ca.key"))
	if err != nil {
		t.Fatalf("final CA cert/key pair incoherent after concurrent ReplaceCA + ensureTLS: %v", err)
	}
	finalFP := certFingerprintSHA256(finalCA.Raw)
	if finalFP != o2.res.NewFingerprint {
		t.Fatalf("final on-disk root %s != second ReplaceCA reported %s", finalFP, o2.res.NewFingerprint)
	}

	mFinal, err := ensureTLS(dir, "studio.local")
	if err != nil {
		t.Fatalf("post-concurrency ensureTLS(studio.local): %v", err)
	}
	if err := verifies(t, mFinal, "studio.local"); err != nil {
		t.Fatalf("final leaf does not verify studio.local under final root: %v", err)
	}
	if certFingerprintSHA256(parseLeaf(t, mFinal.CACertPath).Raw) != finalFP {
		t.Fatal("post-concurrency ensureTLS unexpectedly rotated the coherent final root")
	}
}

func TestConcurrentReplaceCAAndStartupSerializeAcrossSymlinkSpelling(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real", "tls")
	linkDir := filepath.Join(base, "link-tls")
	seedLegacy022RootAndLoopbackLeaf(t, realDir)
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("symlink %s -> %s: %v", linkDir, realDir, err)
	}
	origFP := certFingerprintSHA256(parseLeaf(t, filepath.Join(realDir, "dashboard-ca.crt")).Raw)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var paused atomic.Bool
	afterArchiveWriteForTest = func(string) error {
		if paused.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return nil
	}
	t.Cleanup(func() { afterArchiveWriteForTest = nil })

	type repOutcome struct {
		res *ReplaceCAResult
		err error
	}
	r1Ch := make(chan repOutcome, 1)
	go func() {
		res, err := ReplaceCA(linkDir)
		r1Ch <- repOutcome{res, err}
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("ReplaceCA(linkDir) never reached post-archive barrier")
	}

	r2Ch := make(chan repOutcome, 1)
	go func() {
		res, err := ReplaceCA(realDir)
		r2Ch <- repOutcome{res, err}
	}()

	type startOutcome struct {
		mat *TLSMaterial
		err error
	}
	sCh := make(chan startOutcome, 1)
	go func() {
		mat, err := ensureTLS(realDir, "studio.local")
		sCh <- startOutcome{mat, err}
	}()

	select {
	case out := <-r2Ch:
		close(release)
		t.Fatalf("ReplaceCA(realDir) overlapped ReplaceCA(linkDir) via separate lock files: res=%+v err=%v", out.res, out.err)
	case out := <-sCh:
		close(release)
		t.Fatalf("ensureTLS(realDir) overlapped ReplaceCA(linkDir) via separate lock files: mat=%+v err=%v", out.mat, out.err)
	case <-time.After(150 * time.Millisecond):
	}

	close(release)
	o1 := <-r1Ch
	o2 := <-r2Ch
	os1 := <-sCh
	if o1.err != nil {
		t.Fatalf("ReplaceCA(linkDir): %v", o1.err)
	}
	if o2.err != nil {
		t.Fatalf("ReplaceCA(realDir): %v", o2.err)
	}
	if os1.err != nil {
		t.Fatalf("ensureTLS(realDir): %v", os1.err)
	}
	if o1.res.OldFingerprint != origFP || o2.res.OldFingerprint != o1.res.NewFingerprint {
		t.Fatalf("generation chain broken across symlink/canonical calls: orig=%s r1=(%s->%s) r2=(%s->%s)",
			origFP, o1.res.OldFingerprint, o1.res.NewFingerprint, o2.res.OldFingerprint, o2.res.NewFingerprint)
	}
}

func TestStartupAndReplaceCAWorkUnderReadOnlyParentDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0500 directory permissions; non-root account exercises this control")
	}
	parent := filepath.Join(t.TempDir(), "ro-parent")
	tlsDir := filepath.Join(parent, "tls")
	seedLegacy022RootAndLoopbackLeaf(t, tlsDir)

	if matches, _ := filepath.Glob(filepath.Join(parent, ".*.lock")); len(matches) != 0 {
		t.Fatalf("unexpected pre-existing lock file in parent: %v", matches)
	}
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	s := New("127.0.0.1", 0, &WSHandler{})
	if _, err := s.StartWithListen(tlsDir, loopbackFakeListen); err != nil {
		t.Fatalf("StartWithListen(reuse) failed under 0500 read-only parent: %v", err)
	}
	_ = s.Shutdown(context.Background())

	m, err := ensureTLS(tlsDir, "192.168.1.20")
	if err != nil {
		t.Fatalf("ensureTLS(renew) failed under 0500 read-only parent: %v", err)
	}
	if !m.Regenerated {
		t.Fatal("expected leaf regeneration when host switched to 192.168.1.20")
	}

	res, err := ReplaceCA(tlsDir)
	if err != nil {
		t.Fatalf("ReplaceCA failed under 0500 read-only parent: %v", err)
	}
	if res.OldFingerprint == res.NewFingerprint {
		t.Fatal("ReplaceCA did not mint a new root")
	}
}

const (
	tlsLockChildModeEnv = "AII_TEST_TLS_LOCK_CHILD_MODE"
	tlsLockChildDirEnv  = "AII_TEST_TLS_LOCK_CHILD_DIR"
)

func TestLockTLSDirSerializesIndependentProcessesAndSubsequentCaller(t *testing.T) {
	if mode := os.Getenv(tlsLockChildModeEnv); mode != "" {
		dir := os.Getenv(tlsLockChildDirEnv)
		if mode == "contend" {
			var once sync.Once
			tlsLockContentionHook = func() {
				once.Do(func() {
					fmt.Fprintln(os.Stdout, "CONTENDED")
				})
			}
			defer func() { tlsLockContentionHook = nil }()
		}
		unlock, err := lockTLSDir(dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "child(%s) lockTLSDir failed: %v\n", mode, err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, "ACQUIRED")
		if mode == "hold" {
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
		unlock()
		fmt.Fprintln(os.Stdout, "RELEASED")
		os.Exit(0)
	}

	tlsDir := filepath.Join(t.TempDir(), "tls")
	if err := os.MkdirAll(tlsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	spawn := func(mode string) (*exec.Cmd, *bufio.Reader, *bytes.Buffer) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		t.Cleanup(cancel)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLockTLSDirSerializesIndependentProcessesAndSubsequentCaller$")
		cmd.Env = append(os.Environ(), tlsLockChildModeEnv+"="+mode, tlsLockChildDirEnv+"="+tlsDir)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		return cmd, bufio.NewReader(stdout), &stderr
	}

	c1, r1, err1 := spawn("hold")
	in1, err := c1.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c1.Start(); err != nil {
		t.Fatal(err)
	}
	c1Done := false
	t.Cleanup(func() {
		if !c1Done {
			_ = c1.Process.Kill()
			_ = c1.Wait()
		}
	})
	line, err := r1.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ACQUIRED" {
		t.Fatalf("child 1 failed to acquire lock: line=%q err=%v stderr=%s", line, err, err1.String())
	}

	c2, r2, err2 := spawn("contend")
	if err := c2.Start(); err != nil {
		t.Fatal(err)
	}
	c2Done := false
	t.Cleanup(func() {
		if !c2Done {
			_ = c2.Process.Kill()
			_ = c2.Wait()
		}
	})
	firstLine2, err := r2.ReadString('\n')
	if err != nil {
		t.Fatalf("child 2 did not report contention before exit: err=%v stderr=%s", err, err2.String())
	}
	if strings.TrimSpace(firstLine2) != "CONTENDED" {
		t.Fatalf("child 2 first event = %q, want CONTENDED while child 1 holds lock (stderr=%s)", strings.TrimSpace(firstLine2), err2.String())
	}

	_, _ = in1.Write([]byte("go\n"))
	_ = in1.Close()
	if err := c1.Wait(); err != nil {
		t.Fatalf("child 1 exit error: %v stderr=%s", err, err1.String())
	}
	c1Done = true

	var rest2 []string
	for {
		l, rerr := r2.ReadString('\n')
		if l != "" {
			rest2 = append(rest2, strings.TrimSpace(l))
		}
		if rerr != nil {
			break
		}
	}
	if err := c2.Wait(); err != nil {
		t.Fatalf("child 2 failed after child 1 released lock: lines=%v err=%v stderr=%s", rest2, err, err2.String())
	}
	c2Done = true
	if len(rest2) < 2 || rest2[0] != "ACQUIRED" || rest2[1] != "RELEASED" {
		t.Fatalf("child 2 post-contention output = %v, want [ACQUIRED RELEASED] (stderr=%s)", rest2, err2.String())
	}

	c3, r3, err3 := spawn("acquire")
	if err := c3.Start(); err != nil {
		t.Fatal(err)
	}
	var lines3 []string
	for {
		l, rerr := r3.ReadString('\n')
		if l != "" {
			lines3 = append(lines3, strings.TrimSpace(l))
		}
		if rerr != nil {
			break
		}
	}
	if err := c3.Wait(); err != nil {
		t.Fatalf("child 3 failed after sequential release: lines=%v err=%v stderr=%s", lines3, err, err3.String())
	}
	if len(lines3) < 2 || lines3[0] != "ACQUIRED" || lines3[1] != "RELEASED" {
		t.Fatalf("child 3 unexpected output: %v stderr=%s", lines3, err3.String())
	}
}
