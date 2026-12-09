package dashboard

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

type ReplaceCAResult struct {
	TLSDir         string
	CACertPath     string
	ArchivePath    string
	OldFingerprint string
	NewFingerprint string
}

var afterArchiveWriteForTest func(archivePath string) error

func LegacyRootReplaceNotice(host, tlsDir string) string {
	return legacyRootReplaceNoticeForGOOS(host, tlsDir, runtime.GOOS)
}

func legacyRootReplaceNoticeForGOOS(host, tlsDir, goos string) string {
	absDir := tlsDir
	if goos == runtime.GOOS {
		if abs, err := filepath.Abs(tlsDir); err == nil {
			absDir = abs
		}
	}
	cmd := "aii dashboard-replace-ca -tls-dir " + quoteReplaceCAShellArg(absDir, goos)
	return fmt.Sprintf("This dashboard's existing local root certificate cannot name %s, which the current local root policy allows. The existing root was kept untouched so installed trust is not broken silently. To mint a replacement local root covering %s, run:\n%s\nThen restart the dashboard and install the new local root on each device that connects.", host, host, cmd)
}

func quoteReplaceCAShellArg(s, goos string) string {
	if goos == "windows" {
		return powershellSingleQuote(s)
	}
	return posixShellQuote(s)
}

func isPowerShellSingleQuote(r rune) bool {
	switch r {
	case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
		return true
	default:
		return false
	}
}

func powershellSingleQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for _, r := range s {
		b.WriteRune(r)
		if isPowerShellSingleQuote(r) {
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func ReplaceCA(tlsDir string) (*ReplaceCAResult, error) {
	if strings.TrimSpace(tlsDir) == "" {
		return nil, errors.New("tls directory is required")
	}
	if abs, err := filepath.Abs(tlsDir); err == nil {
		tlsDir = abs
	}
	unlock, err := lockTLSDir(tlsDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	certPath := filepath.Join(tlsDir, "dashboard-ca.crt")
	keyPath := filepath.Join(tlsDir, "dashboard-ca.key")

	if err := rootNameIsPlainFile(certPath, "cert"); err != nil {
		return nil, err
	}
	if err := rootNameIsPlainFile(keyPath, "key"); err != nil {
		return nil, err
	}
	oldPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("read existing root cert %s: %w", certPath, err)
	}
	oldCert, err := parseStrictPEMCert(oldPEM)
	if err != nil {
		return nil, fmt.Errorf("parse existing root cert %s: %w", certPath, err)
	}

	oldKey, kerr := os.ReadFile(keyPath)
	keyWasThere := kerr == nil
	if kerr != nil && !errors.Is(kerr, fs.ErrNotExist) {
		return nil, fmt.Errorf("read existing root key %s: %w", keyPath, kerr)
	}

	archivePath, err := archiveAndVerifyRootCert(tlsDir, certPath, oldPEM, oldCert)
	if err != nil {
		return nil, err
	}

	newCert, _, err := mintRootCA(certPath, keyPath, nil)
	if err != nil {

		asFound, rerr := restoreRootPair(certPath, keyPath, oldPEM, oldKey, keyWasThere, fmt.Errorf("mint replacement local root: %w", err))
		if asFound {
			rerr = removeOwnArchive(tlsDir, archivePath, oldPEM, rerr)
		}
		return nil, rerr
	}

	return &ReplaceCAResult{
		TLSDir:         tlsDir,
		CACertPath:     certPath,
		ArchivePath:    archivePath,
		OldFingerprint: certFingerprintSHA256(oldCert.Raw),
		NewFingerprint: certFingerprintSHA256(newCert.Raw),
	}, nil
}

func rootNameIsPlainFile(path, half string) error {
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode().IsRegular():
		return nil
	case err == nil:
		return fmt.Errorf("existing root %s %s is not a regular file (%s), so a failed replace could not put it back as it was; nothing was replaced. To run a replace, put an ordinary file at that name (for a link, a copy of the file it leads to), then run the command again", half, path, info.Mode().Type())
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("look at existing root %s %s: %w", half, path, err)
	}
}

func archiveAndVerifyRootCert(tlsDir, certPath string, oldPEM []byte, oldCert *x509.Certificate) (string, error) {
	archivePath, err := writeUniqueArchive(certPath, oldPEM)
	if err != nil {
		err = fmt.Errorf("archive existing root cert: %w", err)
		if archivePath != "" {

			return "", cleanupUnverifiedArchive(tlsDir, archivePath, err)
		}
		return "", err
	}
	if afterArchiveWriteForTest != nil {
		if herr := afterArchiveWriteForTest(archivePath); herr != nil {
			return "", cleanupUnverifiedArchive(tlsDir, archivePath, fmt.Errorf("post-write archive hook: %w", herr))
		}
	}
	if verr := verifyArchivedRootCert(archivePath, oldPEM, oldCert); verr != nil {
		return "", cleanupUnverifiedArchive(tlsDir, archivePath, verr)
	}
	return archivePath, nil
}

func removeOwnArchive(tlsDir, archivePath string, oldPEM []byte, cause error) error {
	left := func(why string) error {
		return errors.Join(cause, fmt.Errorf("the copy of the old root certificate at %s was left where it is, because %s", archivePath, why))
	}
	unchecked := func(err error) error {
		return errors.Join(cause, fmt.Errorf("this replace did not remove the copy of the old root certificate at %s, and could not check whether it is still there or what it holds: %w", archivePath, err))
	}
	info, err := os.Lstat(archivePath)
	if err != nil {
		return unchecked(err)
	}
	if !info.Mode().IsRegular() {
		return left("it is no longer the plain file this replace wrote")
	}
	got, err := archiveReadBack(archivePath)
	if err != nil {
		return unchecked(err)
	}
	if !bytes.Equal(got, oldPEM) {
		return left("it no longer holds the certificate this replace archived")
	}
	if rerr := archiveRemove(archivePath); rerr != nil {
		return errors.Join(cause, fmt.Errorf("the copy of the old root certificate at %s could not be removed: %w", archivePath, rerr))
	}
	if serr := archiveSyncDir(tlsDir); serr != nil {
		return errors.Join(cause, fmt.Errorf("the copy of the old root certificate at %s was removed, but the folder %s could not be synced, so the removal may not survive a crash: %w", archivePath, tlsDir, serr))
	}
	return cause
}

var (
	archiveReadBack = os.ReadFile
	archiveRemove   = os.Remove
	archiveSyncDir  = atomicfile.SyncDir
)

func writeUniqueArchive(certPath string, oldPEM []byte) (string, error) {
	base := certPath + ".replaced-" + time.Now().UTC().Format("20060102T150405Z")
	for i := 0; i < 100; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s.%d", base, i)
		}
		published, err := archiveWriteNew(candidate, oldPEM, 0o644)
		if err == nil {
			return candidate, nil
		}
		if published {
			return candidate, err
		}

		var left *atomicfile.LeftoverError
		if errors.Is(err, os.ErrExist) && !errors.As(err, &left) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("archive path exhausted for %s", base)
}

var archiveWriteNew = func(path string, data []byte, perm os.FileMode) (bool, error) {
	return atomicfile.WriteNew(path, data, perm)
}

func verifyArchivedRootCert(archivePath string, wantPEM []byte, wantCert *x509.Certificate) error {
	gotPEM, err := os.ReadFile(archivePath)
	if err != nil {
		return fmt.Errorf("verify archive %s: read back: %w", archivePath, err)
	}
	gotCert, err := parseStrictPEMCert(gotPEM)
	if err != nil {
		return fmt.Errorf("verify archive %s: parse: %w", archivePath, err)
	}
	if !bytes.Equal(gotCert.Raw, wantCert.Raw) || !bytes.Equal(gotPEM, wantPEM) {
		return fmt.Errorf("verify archive %s: archived certificate does not match original root", archivePath)
	}
	return nil
}

func cleanupUnverifiedArchive(tlsDir, archivePath string, cause error) error {
	if rerr := os.Remove(archivePath); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return errors.Join(cause, fmt.Errorf("remove unverified archive %s: %w", archivePath, rerr))
	}
	if serr := atomicfile.SyncDir(tlsDir); serr != nil {
		return errors.Join(cause, fmt.Errorf("sync tls dir after removing unverified archive: %w", serr))
	}
	return cause
}

func parseStrictPEMCert(raw []byte) (*x509.Certificate, error) {
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("not a PEM CERTIFICATE")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("unexpected trailing data after PEM CERTIFICATE")
	}
	return x509.ParseCertificate(block.Bytes)
}

func certFingerprintSHA256(der []byte) string {
	sum := sha256.Sum256(der)
	hexStr := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return strings.Join(parts, ":")
}

func posixShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '/' || c == '@' || c == ':' || c == '+' || c == '-') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
