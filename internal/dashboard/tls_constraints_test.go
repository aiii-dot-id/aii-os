package dashboard

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func verifies(t *testing.T, m *TLSMaterial, name string) error {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(parseLeaf(t, m.CACertPath))
	_, err := parseLeaf(t, m.LeafCert).Verify(x509.VerifyOptions{DNSName: name, Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	return err
}

func leafNaming(t *testing.T, m *TLSMaterial, names ...string) {
	t.Helper()
	ca, caKey, _, _, err := loadOrMintCA(m.CACertPath, filepath.Join(filepath.Dir(m.CACertPath), "dashboard-ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: names[0]},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(leafLifetime),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePEM(m.LeafKey, "EC PRIVATE KEY", kder, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writePEM(m.LeafCert, "CERTIFICATE", der, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAStoredLeafTheRootsConstraintsRefuseIsNotReused(t *testing.T) {
	for _, host := range []string{"mybox.example", "192.0.2.2"} {
		dir := t.TempDir()
		m, err := ensureTLS(dir, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		leafNaming(t, m, host, "localhost", "127.0.0.1")
		if err := verifies(t, m, host); err == nil {
			t.Fatalf("%s: a constraint-enforcing client accepted the leaf; the case shows nothing", host)
		}
		if usable(m.LeafCert, m.LeafKey, m.CACertPath, host) {
			t.Fatalf("%s: a leaf such a client refuses was called usable", host)
		}
	}
}

func TestAHostTheRootCannotNameIsLeftOffTheLeaf(t *testing.T) {
	for _, c := range []struct{ host, line string }{
		{"mybox.example", "cannot name mybox.example. To connect from another device, set 'Listens on' to this computer's private address (IPv4, or an IPv6 address beginning fc or fd) or to a local name ending in .local, .home.arpa or .internal."},
		{"192.0.2.2", "cannot name 192.0.2.2. To connect from another device, set 'Listens on' to this computer's private address (IPv4, or an IPv6 address beginning fc or fd) or to a local name ending in .local, .home.arpa or .internal."},
	} {
		dir := t.TempDir()
		m, err := ensureTLS(dir, c.host)
		if err != nil {
			t.Fatal(err)
		}
		leaf := parseLeaf(t, m.LeafCert)
		if slices.Contains(leaf.DNSNames, c.host) || slices.ContainsFunc(leaf.IPAddresses, func(ip net.IP) bool { return ip.String() == c.host }) {
			t.Fatalf("%s is on the leaf: %v %v", c.host, leaf.DNSNames, leaf.IPAddresses)
		}
		for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
			if err := verifies(t, m, name); err != nil {
				t.Fatalf("%s: the leaf does not verify for %s: %v", c.host, name, err)
			}
		}
		if m.Unnamed != c.host || UnnamedLine(m.Unnamed) == "" || !strings.Contains(UnnamedLine(m.Unnamed), c.line) {
			t.Fatalf("%s: said %q (%q)", c.host, m.Unnamed, UnnamedLine(m.Unnamed))
		}
		again, err := ensureTLS(dir, c.host)
		if err != nil {
			t.Fatal(err)
		}
		if again.Regenerated || again.Unnamed != c.host {
			t.Fatalf("%s: reminted at the next start (%v), or not said (%q)", c.host, again.Regenerated, again.Unnamed)
		}
	}
}

func TestAHostTheRootPermitsIsStillNamed(t *testing.T) {
	for _, host := range []string{"192.168.1.20", "10.1.2.3", "localhost", "box.localhost"} {
		dir := t.TempDir()
		m, err := ensureTLS(dir, host)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifies(t, m, host); err != nil || m.Unnamed != "" {
			t.Fatalf("%s: %v, said %q", host, err, m.Unnamed)
		}
		if again, err := ensureTLS(dir, host); err != nil || again.Regenerated {
			t.Fatalf("%s: not reused: %v %v", host, again, err)
		}
	}
	for _, host := range []string{"0.0.0.0", "::"} {
		m, err := ensureTLS(t.TempDir(), host)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifies(t, m, "127.0.0.1"); err != nil || m.Unnamed != "" {
			t.Fatalf("wildcard %s: %v, said %q", host, err, m.Unnamed)
		}
	}
}

func TestChangingTheHostToAPrivateAddressReplacesTheSavedLeaf(t *testing.T) {
	dir := t.TempDir()
	before, err := ensureTLS(dir, "mybox.example")
	if err != nil {
		t.Fatal(err)
	}
	if before.Unnamed != "mybox.example" {
		t.Fatalf("mybox.example was not said to be left off: %q", before.Unnamed)
	}
	if err := verifies(t, before, "192.168.1.20"); err == nil {
		t.Fatal("the leaf minted for mybox.example verifies for 192.168.1.20")
	}
	first := parseLeaf(t, before.LeafCert).Raw
	root := parseLeaf(t, before.CACertPath)
	after, err := ensureTLS(dir, "192.168.1.20")
	if err != nil {
		t.Fatal(err)
	}
	if !after.Regenerated || slices.Equal(parseLeaf(t, after.LeafCert).Raw, first) {
		t.Fatal("the saved leaf was kept after the setting changed")
	}
	if err := verifies(t, after, "192.168.1.20"); err != nil || after.Unnamed != "" {
		t.Fatalf("the leaf minted for 192.168.1.20 does not verify for it: %v, said %q", err, after.Unnamed)
	}

	if !slices.Equal(parseLeaf(t, after.CACertPath).Raw, root.Raw) {
		t.Fatal("changing the host replaced the root a client had installed")
	}
	held := x509.NewCertPool()
	held.AddCert(root)
	if _, err := parseLeaf(t, after.LeafCert).Verify(x509.VerifyOptions{DNSName: "192.168.1.20", Roots: held, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Fatalf("the new leaf does not verify under the root held before the change: %v", err)
	}
}
