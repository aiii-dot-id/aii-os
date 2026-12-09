package dashboard

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

const (
	caLifetime   = 10 * 365 * 24 * time.Hour
	leafLifetime = 2 * 365 * 24 * time.Hour

	renewHeadroom = 30 * 24 * time.Hour
)

type TLSMaterial struct {
	CACertPath  string
	LeafCert    string
	LeafKey     string
	Regenerated bool

	RootMinted bool

	RootReplaced bool

	Unnamed string

	LegacyRootBlocksHost bool

	BoundAddr string
}

func ensureTLS(dir, host string) (*TLSMaterial, error) {

	if abs, aerr := filepath.Abs(dir); aerr == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("tls dir: %w", err)
	}
	unlock, err := lockTLSDir(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	m := &TLSMaterial{
		CACertPath: filepath.Join(dir, "dashboard-ca.crt"),
		LeafCert:   filepath.Join(dir, "dashboard.crt"),
		LeafKey:    filepath.Join(dir, "dashboard.key"),
	}
	if usable(m.LeafCert, m.LeafKey, m.CACertPath, host) {
		ca := parsePEMCert(m.CACertPath)
		m.Unnamed = unnamedBy(ca, host)
		m.LegacyRootBlocksHost = legacyRootBlocksHost(ca, host)
		return m, nil
	}

	caKeyPath := filepath.Join(dir, "dashboard-ca.key")
	caCert, caKey, rootMinted, rootReplaced, err := loadOrMintCA(m.CACertPath, caKeyPath)
	if err != nil {
		return nil, err
	}
	if err := mintLeaf(caCert, caKey, host, m.LeafCert, m.LeafKey); err != nil {
		return nil, err
	}
	m.Unnamed = unnamedBy(caCert, host)
	m.LegacyRootBlocksHost = legacyRootBlocksHost(caCert, host)
	m.Regenerated = true
	m.RootMinted = rootMinted
	m.RootReplaced = rootReplaced
	return m, nil
}

func usable(certPath, keyPath, caPath, host string) bool {
	c, _, err := loadPair(certPath, keyPath)
	if err != nil {
		return false
	}
	if time.Now().Add(renewHeadroom).After(c.NotAfter) {
		return false
	}
	caKeyPath := filepath.Join(filepath.Dir(caPath), "dashboard-ca.key")
	ca, _, err := loadPair(caPath, caKeyPath)
	if err != nil {
		if !isIndeterminateReadErr(err) {
			return false
		}

		ca = parsePEMCert(caPath)
		if ca == nil {
			return false
		}
	}
	if time.Now().Add(renewHeadroom).After(ca.NotAfter) {
		return false
	}

	roots := x509.NewCertPool()
	roots.AddCert(ca)
	_, err = c.Verify(x509.VerifyOptions{
		DNSName:   openedBy(ca, host),
		Roots:     roots,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	return err == nil
}

func normalizeDNSName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func permitsConstraints(dnsDomains []string, ipRanges []*net.IPNet, name string) bool {
	if ip := net.ParseIP(name); ip != nil {
		if len(ipRanges) == 0 {
			return true
		}
		for _, r := range ipRanges {
			if r.Contains(ip) {
				return true
			}
		}
		return false
	}
	if len(dnsDomains) == 0 {
		return true
	}
	name = normalizeDNSName(name)
	if name == "" || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return false
	}
	for _, d := range dnsDomains {
		d = strings.ToLower(d)
		if strings.HasPrefix(d, ".") {
			if len(name) > len(d) && strings.HasSuffix(name, d) {
				return true
			}
			continue
		}
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return false
}

func permits(ca *x509.Certificate, name string) bool {
	return permitsConstraints(ca.PermittedDNSDomains, ca.PermittedIPRanges, name)
}

func defaultPermittedDNSDomains() []string {
	return []string{"localhost", ".local", ".home.arpa", ".internal"}
}

func defaultPermittedIPRanges() []*net.IPNet {
	return []*net.IPNet{
		{IP: net.IPv4(127, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
		{IP: net.IPv4(10, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
		{IP: net.IPv4(172, 16, 0, 0), Mask: net.CIDRMask(12, 32)},
		{IP: net.IPv4(192, 168, 0, 0), Mask: net.CIDRMask(16, 32)},
		{IP: net.IPv6loopback, Mask: net.CIDRMask(128, 128)},
		{IP: net.ParseIP("fc00::"), Mask: net.CIDRMask(7, 128)},
	}
}

func permitsCurrentLocalPolicy(host string) bool {
	return !isWildcard(host) && permitsConstraints(defaultPermittedDNSDomains(), defaultPermittedIPRanges(), host)
}

func legacyRootBlocksHost(ca *x509.Certificate, host string) bool {
	return unnamedBy(ca, host) != "" && permitsCurrentLocalPolicy(host)
}

func unnamedBy(ca *x509.Certificate, host string) string {
	if ca == nil || isWildcard(host) || permits(ca, host) {
		return ""
	}
	return host
}

func UnnamedLine(host string) string {
	return "This dashboard's local certificate cannot name " + host + ". To connect from another device, set 'Listens on' to this computer's private address (IPv4, or an IPv6 address beginning fc or fd) or to a local name ending in .local, .home.arpa or .internal. A public name needs its own trusted certificate; the local certificate cannot cover one."
}

func openedBy(ca *x509.Certificate, host string) string {
	if isWildcard(host) || !permits(ca, host) {
		return "localhost"
	}
	if net.ParseIP(host) != nil {
		return host
	}
	return normalizeDNSName(host)
}

var errPairMismatch = errors.New("the key is not the certificate's")

func isIndeterminateReadErr(err error) bool {
	if err == nil || errors.Is(err, os.ErrNotExist) || errors.Is(err, errPairMismatch) {
		return false
	}
	var pe *os.PathError
	return errors.As(err, &pe)
}

func loadPair(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, err
	}
	cb, _ := pem.Decode(certPEM)
	if cb == nil {
		return nil, nil, fmt.Errorf("%s holds no certificate", certPath)
	}
	c, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%s holds no certificate: %w", certPath, err)
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, err
	}
	kb, _ := pem.Decode(keyPEM)
	if kb == nil {
		return nil, nil, fmt.Errorf("%s holds no PEM block", keyPath)
	}
	k, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return nil, nil, err
	}
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&k.PublicKey) {
		return nil, nil, errPairMismatch
	}
	return c, k, nil
}

func parsePEMCert(path string) *x509.Certificate {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return c
}

func rootAbsent(certPath, keyPath string) bool {
	_, certErr := os.Lstat(certPath)
	_, keyErr := os.Lstat(keyPath)
	return os.IsNotExist(certErr) && os.IsNotExist(keyErr)
}

func loadOrMintCA(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, bool, bool, error) {

	var replaceMsg string
	switch c, k, err := loadPair(certPath, keyPath); {
	case isIndeterminateReadErr(err):

		return nil, nil, false, false, fmt.Errorf("read TLS root pair: %w", err)
	case errors.Is(err, errPairMismatch):

		replaceMsg = "TLS root cert and key do not correspond — reminted the root; install the replacement"
	case err != nil:

		if !rootAbsent(certPath, keyPath) {
			replaceMsg = fmt.Sprintf("TLS root could not be loaded (%v) — reminted the root; install the replacement", err)
		}
	case time.Now().Add(renewHeadroom).After(c.NotAfter):
		replaceMsg = "TLS root is expiring — reminted the root; install the replacement"
	default:

		return c, k, false, false, nil
	}

	setAside := func() {
		if _, serr := os.Stat(certPath); serr == nil {
			if aside, ok := freeAsideName(certPath); ok {
				if rerr := os.Rename(certPath, aside); rerr == nil {
					logsink.Info("dashboard.decision", "previous TLS root set aside as %s", filepath.Base(aside))
				}
			}
		}
	}
	cert, key, err := mintRootCA(certPath, keyPath, setAside)
	if err != nil {
		return nil, nil, false, false, err
	}

	if replaceMsg != "" {
		logsink.Warn("dashboard.decision", "%s %s once", replaceMsg, certPath)
		return cert, key, false, true, nil
	}
	return cert, key, true, false, nil
}

func freeAsideName(certPath string) (string, bool) {
	base := certPath + ".replaced-" + time.Now().UTC().Format("20060102T150405Z")
	for i := 0; i < 100; i++ {
		aside := base
		if i > 0 {
			aside = fmt.Sprintf("%s.%d", base, i)
		}
		if _, err := os.Lstat(aside); errors.Is(err, os.ErrNotExist) {
			return aside, true
		} else if err != nil {
			return "", false
		}
	}
	return "", false
}

func mintRootCA(certPath, keyPath string, beforeCert func()) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{

			CommonName:   "AII OS local dashboard CA (this machine only)",
			Organization: []string{"AII OS — local, not an AIII root"},
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(caLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,

		PermittedDNSDomains:         defaultPermittedDNSDomains(),
		PermittedDNSDomainsCritical: false,
		PermittedIPRanges:           defaultPermittedIPRanges(),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}

	if err := writeRootPEM(keyPath, "EC PRIVATE KEY", kder, 0o600); err != nil {
		return nil, nil, err
	}
	if beforeCert != nil {
		beforeCert()
	}
	if err := writeRootPEM(certPath, "CERTIFICATE", der, 0o644); err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

var writeRootPEM = writePEM

func mintLeaf(ca *x509.Certificate, caKey *ecdsa.PrivateKey, host, certPath, keyPath string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(leafLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	names := []string{"localhost"}
	if !isWildcard(host) && permits(ca, host) {
		if net.ParseIP(host) != nil {
			names = append([]string{host}, names...)
		} else if norm := normalizeDNSName(host); norm != "" && norm != "localhost" {
			names = append([]string{norm}, names...)
		}
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, name)
		}
	}
	tmpl.IPAddresses = append(tmpl.IPAddresses, net.IPv4(127, 0, 0, 1), net.IPv6loopback)

	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}

	if err := writePEM(keyPath, "EC PRIVATE KEY", kder, 0o600); err != nil {
		return err
	}
	return writePEM(certPath, "CERTIFICATE", der, 0o644)
}

func writePEM(path, blockType string, der []byte, mode os.FileMode) error {
	published, err := atomicfile.WriteReplace(path, pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}), mode)
	if err != nil {
		if published {

			return fmt.Errorf("write %s: published but not durable: %w", filepath.Base(path), err)
		}
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}
