package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func certFingerprintSHA256(der []byte) string {
	sum := sha256.Sum256(der)
	hexStr := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return strings.Join(parts, ":")
}

func parsePEMCertFile(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatalf("%s has no PEM block", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert %s: %v", path, err)
	}
	return cert
}

func writeTestPEM(t *testing.T, path, typ string, der []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func verifySlotConfigResolution(t *testing.T, dirArg, cfgArg, wantCfgPath, wantLedgerPath, wantTLSDir string) {
	t.Helper()
	resolved := operatorConfigPath(dirArg, cfgArg)
	if filepath.Clean(resolved) != filepath.Clean(wantCfgPath) {
		t.Fatalf("operatorConfigPath(%q, %q) = %q, want %q", dirArg, cfgArg, resolved, wantCfgPath)
	}
	cfg, err := app.ReadConfig(resolved)
	if err != nil {
		t.Fatalf("app.ReadConfig(%q) failed on test fixture: %v", resolved, err)
	}
	if filepath.Clean(cfg.Identity.LedgerPath) != filepath.Clean(wantLedgerPath) {
		t.Fatalf("app.ReadConfig(%q) LedgerPath = %q, want %q", resolved, cfg.Identity.LedgerPath, wantLedgerPath)
	}
	gotTLSDir := filepath.Join(filepath.Dir(cfg.Identity.LedgerPath), "tls")
	if filepath.Clean(gotTLSDir) != filepath.Clean(wantTLSDir) {
		t.Fatalf("app.ReadConfig(%q) derived tlsDir = %q, want %q", resolved, gotTLSDir, wantTLSDir)
	}
}

func seedLegacySlotFixtureAt(t *testing.T, slotDir, cfgRelPath, host string) (cfgPath, ledgerPath, tlsDir string, oldRoot *x509.Certificate) {
	t.Helper()
	dataDir := filepath.Join(slotDir, "data")
	tlsDir = filepath.Join(dataDir, "tls")
	if err := os.MkdirAll(tlsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledgerPath = filepath.Join(dataDir, "ledger.jsonl")
	if err := os.WriteFile(ledgerPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if cfgRelPath == "" {
		cfgPath = install.ConfigPathIn(slotDir)
	} else {
		cfgPath = filepath.Join(slotDir, cfgRelPath)
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgDoc := map[string]any{
		"identity": map[string]any{
			"ledger_path": ledgerPath,
		},
		"dashboard": map[string]any{
			"host": host,
			"port": 0,
			"tls":  true,
		},
	}
	cfgBody, err := json.MarshalIndent(cfgDoc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, append(cfgBody, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, ipv4Loop, _ := net.ParseCIDR("127.0.0.0/8")
	_, ipv410, _ := net.ParseCIDR("10.0.0.0/8")
	_, ipv4172, _ := net.ParseCIDR("172.16.0.0/12")
	_, ipv4192, _ := net.ParseCIDR("192.168.0.0/16")
	_, ipv6Loop, _ := net.ParseCIDR("::1/128")
	caTmpl := &x509.Certificate{
		SerialNumber:                big.NewInt(1001),
		Subject:                     pkix.Name{CommonName: "AII OS local dashboard CA (legacy 0.2.2 fixture)"},
		NotBefore:                   time.Now().Add(-time.Hour),
		NotAfter:                    time.Now().Add(5 * 365 * 24 * time.Hour),
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLen:                  0,
		MaxPathLenZero:              true,
		PermittedDNSDomains:         []string{"localhost"},
		PermittedDNSDomainsCritical: false,
		PermittedIPRanges:           []*net.IPNet{ipv4Loop, ipv410, ipv4172, ipv4192, ipv6Loop},
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	oldRoot, err = x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caKeyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		t.Fatal(err)
	}
	writeTestPEM(t, filepath.Join(tlsDir, "dashboard-ca.key"), "EC PRIVATE KEY", caKeyDER, 0o600)
	writeTestPEM(t, filepath.Join(tlsDir, "dashboard-ca.crt"), "CERTIFICATE", caDER, 0o644)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2002),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, oldRoot, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	writeTestPEM(t, filepath.Join(tlsDir, "dashboard.key"), "EC PRIVATE KEY", leafKeyDER, 0o600)
	writeTestPEM(t, filepath.Join(tlsDir, "dashboard.crt"), "CERTIFICATE", leafDER, 0o644)
	return cfgPath, ledgerPath, tlsDir, oldRoot
}

func seedLegacySlotFixture(t *testing.T, host string) (slotDir, cfgPath, tlsDir string, oldRoot *x509.Certificate) {
	t.Helper()
	slotDir = t.TempDir()
	var ledgerPath string
	cfgPath, ledgerPath, tlsDir, oldRoot = seedLegacySlotFixtureAt(t, slotDir, "", host)
	verifySlotConfigResolution(t, slotDir, "", cfgPath, ledgerPath, tlsDir)
	return slotDir, cfgPath, tlsDir, oldRoot
}

func cmdLoopbackFakeListen(network, _ string) (net.Listener, error) {
	return net.Listen(network, "127.0.0.1:0")
}

func extractPrintedReplaceCommand(noticeLog string) ([]string, string, error) {
	return extractPrintedReplaceCommandForGOOS(noticeLog, runtime.GOOS)
}

func extractPrintedReplaceCommandForGOOS(noticeLog, goos string) ([]string, string, error) {
	const prefix = "aii dashboard-replace-ca"
	idx := strings.Index(noticeLog, prefix)
	if idx < 0 {
		return nil, "", fmt.Errorf("startup notice did not print %q", prefix)
	}
	rest := noticeLog[idx:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}
	if goos == "windows" {
		rawCmd := strings.TrimSpace(strings.TrimSuffix(rest, "\r"))
		tokens, err := splitPowerShellArgs(rawCmd)
		if err != nil {
			return nil, rawCmd, err
		}
		return tokens, rawCmd, nil
	}

	var cmdBuf strings.Builder
	var inSingle, inDouble, escaped bool
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if escaped {
			cmdBuf.WriteByte(ch)
			escaped = false
			continue
		}
		if !inSingle && ch == '\\' {
			cmdBuf.WriteByte(ch)
			escaped = true
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			cmdBuf.WriteByte(ch)
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			cmdBuf.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if strings.HasPrefix(rest[i:], " — ") || strings.HasPrefix(rest[i:], " -- ") {
				break
			}
		}
		cmdBuf.WriteByte(ch)
	}
	rawCmd := strings.TrimSpace(cmdBuf.String())
	tokens, err := splitShellArgs(rawCmd)
	if err != nil {
		return nil, rawCmd, err
	}
	return tokens, rawCmd, nil
}

func isPowerShellSingleQuote(r rune) bool {
	switch r {
	case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
		return true
	default:
		return false
	}
}

func splitPowerShellArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	runes := []rune(s)
	inToken := false
	inSingle := false
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if inSingle {
			if isPowerShellSingleQuote(r) {
				if i+1 < len(runes) && isPowerShellSingleQuote(runes[i+1]) {
					cur.WriteRune(runes[i+1])
					i++
				} else {
					inSingle = false
				}
			} else {
				cur.WriteRune(r)
			}
			inToken = true
			continue
		}
		if r == ' ' || r == '\t' {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		if isPowerShellSingleQuote(r) {
			inSingle = true
			inToken = true
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	if inSingle {
		return nil, fmt.Errorf("unterminated PowerShell single quote in command %q", s)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func splitShellArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			inToken = true
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(ch)
			}
			inToken = true
			continue
		}
		if inDouble {
			if ch == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\' || s[i+1] == '$' || s[i+1] == '`') {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			} else {
				cur.WriteByte(ch)
			}
			inToken = true
			continue
		}
		switch ch {
		case ' ', '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case '\\':
			escaped = true
			inToken = true
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if inSingle || inDouble || escaped {
		return nil, fmt.Errorf("unterminated quote or escape in command %q", s)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func TestDashboardReplaceCAFollowsPrintedNoticeVerifiesArchiveAndServesNewLeafAfterRestart(t *testing.T) {
	base := t.TempDir()
	targetSlot := filepath.Join(base, "target slot \u2018o'neal\u2019.v2")
	decoySlot := filepath.Join(base, "decoy cwd.v1")
	targetCfg, targetLedger, tlsDir, oldRoot := seedLegacySlotFixtureAt(t, targetSlot, "custom config.v2.json", "studio.local")
	decoyCfg, decoyLedger, decoyTLSDir, _ := seedLegacySlotFixtureAt(t, decoySlot, "", "decoy.local")
	verifySlotConfigResolution(t, "", targetCfg, targetCfg, targetLedger, tlsDir)
	verifySlotConfigResolution(t, decoySlot, "", decoyCfg, decoyLedger, decoyTLSDir)

	decoyCertBefore, err := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.crt"))
	if err != nil {
		t.Fatal(err)
	}
	decoyKeyBefore, err := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.key"))
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(decoySlot)
	verifySlotConfigResolution(t, "", "", install.ConfigPathIn(""), decoyLedger, decoyTLSDir)
	oldFP := certFingerprintSHA256(oldRoot.Raw)
	oldPool := x509.NewCertPool()
	oldPool.AddCert(oldRoot)

	logs := logsink.CaptureForTest(t)

	s1 := dashboard.New("studio.local", 0, &dashboard.WSHandler{})
	addr1, err := s1.StartWithListen(tlsDir, cmdLoopbackFakeListen)
	if err != nil {
		t.Fatalf("s1.StartWithListen: %v", err)
	}
	defer func() { _ = s1.Shutdown(context.Background()) }()

	preConn, err := tls.Dial("tcp", addr1, &tls.Config{ServerName: "localhost", RootCAs: oldPool})
	if err != nil {
		t.Fatalf("pre-replacement tls.Dial(localhost) against old root failed: %v", err)
	}
	preState := preConn.ConnectionState()
	preConn.Close()
	if len(preState.PeerCertificates) == 0 {
		t.Fatal("pre-replacement handshake presented no peer certificates")
	}
	leafBeforeDER := append([]byte(nil), preState.PeerCertificates[0].Raw...)

	noticeLog := logs.String()
	if !strings.Contains(noticeLog, "studio.local") {
		t.Fatalf("logsink capture missed startup notice altogether; log:\n%s", noticeLog)
	}
	tokens, rawCmd, err := extractPrintedReplaceCommand(noticeLog)
	if err != nil {
		t.Fatalf("%v; log:\n%s", err, noticeLog)
	}
	if len(tokens) < 2 || tokens[0] != "aii" || tokens[1] != "dashboard-replace-ca" {
		t.Fatalf("unexpected printed command %q -> tokens=%q", rawCmd, tokens)
	}
	if !strings.Contains(strings.ToLower(noticeLog), "restart") {
		t.Fatalf("startup notice did not tell operator to restart; log:\n%s", noticeLog)
	}

	var stdout, stderr bytes.Buffer
	code, ok := dispatch(tokens[1:], &stdout, &stderr)
	if !ok {
		t.Fatalf("dispatch(%q) returned ok=false (verb not registered)", tokens[1:])
	}
	if code != 0 {
		t.Fatalf("dispatch(%q) exited %d; stdout:\n%s\nstderr:\n%s", tokens[1:], code, stdout.String(), stderr.String())
	}

	decoyCertAfter, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.crt"))
	decoyKeyAfter, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.key"))
	if !bytes.Equal(decoyCertAfter, decoyCertBefore) || !bytes.Equal(decoyKeyAfter, decoyKeyBefore) {
		t.Fatal("printed command mutated the decoy slot in CWD instead of targeting only the intended installation")
	}

	outStr := stdout.String()
	if !strings.Contains(outStr, oldFP) {
		t.Fatalf("replace-ca output missing archived old root SHA-256 %s; stdout:\n%s", oldFP, outStr)
	}
	if !strings.Contains(strings.ToLower(outStr), "restart") {
		t.Fatalf("replace-ca output missing restart instruction; stdout:\n%s", outStr)
	}
	if !strings.Contains(outStr, "on each device that connects") {
		t.Fatalf("replace-ca output must say 'on each device that connects'; stdout:\n%s", outStr)
	}

	archivedMatches, err := filepath.Glob(filepath.Join(tlsDir, "dashboard-ca.crt.replaced-*"))
	if err != nil || len(archivedMatches) != 1 {
		t.Fatalf("expected exactly 1 archived old root cert, got %v (err=%v)", archivedMatches, err)
	}
	archivedCert := parsePEMCertFile(t, archivedMatches[0])
	if !bytes.Equal(archivedCert.Raw, oldRoot.Raw) {
		t.Fatalf("archived root DER differs from original legacy root")
	}
	if keyBackups, _ := filepath.Glob(filepath.Join(tlsDir, "dashboard-ca.key.*")); len(keyBackups) != 0 {
		t.Fatalf("old CA private key must NOT be archived/kept, found: %v", keyBackups)
	}

	newRoot := parsePEMCertFile(t, filepath.Join(tlsDir, "dashboard-ca.crt"))
	if bytes.Equal(newRoot.Raw, oldRoot.Raw) {
		t.Fatalf("new dashboard-ca.crt is identical to old root")
	}
	newFP := certFingerprintSHA256(newRoot.Raw)
	if !strings.Contains(outStr, newFP) {
		t.Fatalf("replace-ca output missing new root SHA-256 %s; stdout:\n%s", newFP, outStr)
	}

	newPool := x509.NewCertPool()
	newPool.AddCert(newRoot)

	postPreRestartConn, err := tls.Dial("tcp", addr1, &tls.Config{ServerName: "localhost", RootCAs: oldPool})
	if err != nil {
		t.Fatalf("pre-restart tls.Dial(localhost) under old root failed (listener not serving old leaf): %v", err)
	}
	postPreRestartState := postPreRestartConn.ConnectionState()
	postPreRestartConn.Close()
	if len(postPreRestartState.PeerCertificates) == 0 || !bytes.Equal(postPreRestartState.PeerCertificates[0].Raw, leafBeforeDER) {
		t.Fatal("pre-restart running listener did not keep serving the exact same old leaf DER")
	}
	if conn, derr := tls.Dial("tcp", addr1, &tls.Config{ServerName: "studio.local", RootCAs: newPool}); derr == nil {
		conn.Close()
		t.Fatal("pre-restart running listener unexpectedly presented a leaf chaining to the new root before restart")
	}

	if err := s1.Shutdown(context.Background()); err != nil {
		t.Fatalf("s1.Shutdown: %v", err)
	}
	s2 := dashboard.New("studio.local", 0, &dashboard.WSHandler{})
	addr2, err := s2.StartWithListen(tlsDir, cmdLoopbackFakeListen)
	if err != nil {
		t.Fatalf("s2.StartWithListen after restart: %v", err)
	}
	defer func() { _ = s2.Shutdown(context.Background()) }()

	conn, err := tls.Dial("tcp", addr2, &tls.Config{ServerName: "studio.local", RootCAs: newPool})
	if err != nil {
		t.Fatalf("post-restart tls.Dial(studio.local) failed against new root: %v", err)
	}
	state := conn.ConnectionState()
	conn.Close()
	if len(state.PeerCertificates) == 0 {
		t.Fatal("post-restart TLS handshake presented no peer certificates")
	}
	if bytes.Equal(state.PeerCertificates[0].Raw, leafBeforeDER) {
		t.Fatal("post-restart listener still served the pre-replacement leaf DER")
	}
	if _, verr := state.PeerCertificates[0].Verify(x509.VerifyOptions{
		DNSName:   "studio.local",
		Roots:     newPool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); verr != nil {
		t.Fatalf("presented leaf failed x509.Verify(studio.local) against new root: %v", verr)
	}

	if oldConn, oerr := tls.Dial("tcp", addr2, &tls.Config{ServerName: "studio.local", RootCAs: oldPool}); oerr == nil {
		oldConn.Close()
		t.Fatal("post-restart TLS handshake unexpectedly succeeded against archived old root")
	}
}

const (
	replacePhaseCertRead     = "read existing root cert "
	replacePhaseArchiveWrite = "archive existing root cert: "
	replacePhaseMint         = "mint replacement local root: "
)

func replaceRefusedAtPhase(code int, stderr, phase string) error {
	if code == 0 {
		return errors.New("the replace exited 0")
	}
	if want := "dashboard-replace-ca: " + phase; !strings.HasPrefix(stderr, want) {
		return fmt.Errorf("the replace exited %d, but not at the phase this arm is about (want stderr to begin %q); stderr:\n%s", code, want, stderr)
	}
	return nil
}

func premiseRefusedForPermission(probeErr error) error {
	if probeErr == nil {
		return errors.New("the probe was not refused")
	}
	if !errors.Is(probeErr, fs.ErrPermission) {
		return fmt.Errorf("the probe was refused, but not for permission: %w", probeErr)
	}
	return nil
}

func TestAReplaceArmsPremiseProbeTakesOnlyAPermissionRefusal(t *testing.T) {
	if premiseRefusedForPermission(nil) == nil {
		t.Fatal("a probe that was not refused passes as a premise")
	}
	notThere := os.WriteFile(filepath.Join(t.TempDir(), "no-such-folder", "premise-probe"), nil, 0o600)
	if notThere == nil || errors.Is(notThere, fs.ErrPermission) {
		t.Fatalf("this test's own premise does not hold: a write under a folder that is not there answered %v", notThere)
	}
	if premiseRefusedForPermission(notThere) == nil {
		t.Fatalf("a probe refused for another reason passes as a premise: %v", notThere)
	}
	if err := premiseRefusedForPermission(&fs.PathError{Op: "open", Path: "premise-probe", Err: fs.ErrPermission}); err != nil {
		t.Fatalf("a probe refused for permission does not pass: %v", err)
	}
}

func TestAReplaceArmsPhaseCheckRefusesAnEarlierFailure(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code, ok := dispatch([]string{"dashboard-replace-ca", "-config", filepath.Join(t.TempDir(), "no-such-config.json")}, &stdout, &stderr)
	if !ok || code == 0 {
		t.Fatalf("this test's own premise does not hold: a replace with no config answered ok=%v code=%d", ok, code)
	}
	for _, phase := range []string{replacePhaseCertRead, replacePhaseArchiveWrite, replacePhaseMint} {
		if replaceRefusedAtPhase(code, stderr.String(), phase) == nil {
			t.Fatalf("a replace that failed at its config passes as refused at %q; stderr:\n%s", phase, stderr.String())
		}
		at := "dashboard-replace-ca: " + phase + "stood-in\n"
		if err := replaceRefusedAtPhase(1, at, phase); err != nil {
			t.Fatalf("a replace refused at %q does not pass: %v", phase, err)
		}
		if replaceRefusedAtPhase(0, at, phase) == nil {
			t.Fatalf("a replace that exited 0 passes as refused at %q", phase)
		}
	}
	if replaceRefusedAtPhase(1, "dashboard-replace-ca: "+replacePhaseCertRead+"stood-in\n", replacePhaseArchiveWrite) == nil {
		t.Fatal("a replace refused at the certificate read passes as refused at the archive write")
	}
}

func TestDashboardReplaceCAArchiveFailureLeavesPairIntact(t *testing.T) {
	snapshotFiles := func(t *testing.T, tlsDir string) map[string][]byte {
		t.Helper()
		out := map[string][]byte{}
		err := filepath.WalkDir(tlsDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == tlsDir {
				return nil
			}
			rel, err := filepath.Rel(tlsDir, path)
			if err != nil {
				return err
			}
			if d.IsDir() {
				out[rel] = []byte("<DIR>")
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				target, err := os.Readlink(path)
				if err != nil {
					return err
				}
				out[rel] = []byte("<SYMLINK:" + target + ">")
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[rel] = b
			return nil
		})
		if err != nil {
			t.Fatalf("snapshot %s: %v", tlsDir, err)
		}
		return out
	}
	assertFilesUnchanged := func(t *testing.T, label, tlsDir string, before map[string][]byte) {
		t.Helper()
		after := snapshotFiles(t, tlsDir)
		if len(after) != len(before) {
			t.Fatalf("%s changed entry set in %s: before=%d after=%d", label, tlsDir, len(before), len(after))
		}
		for name, want := range before {
			got, ok := after[name]
			if !ok || !bytes.Equal(got, want) {
				t.Fatalf("%s modified or removed original path %s", label, name)
			}
		}
	}

	seed := func(t *testing.T) (cfgPath, tlsDir string) {
		t.Helper()
		_, cfgPath, tlsDir, _ = seedLegacySlotFixture(t, "studio.local")
		if dashboard.TLSDirLockName != "" {
			if err := os.WriteFile(filepath.Join(tlsDir, dashboard.TLSDirLockName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return cfgPath, tlsDir
	}

	t.Run("corrupt_cert_refuses_before_touching_key", func(t *testing.T) {
		cfgPath, tlsDir := seed(t)
		certPath := filepath.Join(tlsDir, "dashboard-ca.crt")
		corrupt := []byte("NOT A VALID PEM CERTIFICATE\n")
		if err := os.WriteFile(certPath, corrupt, 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotFiles(t, tlsDir)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca) returned ok=false (verb not registered)")
		}
		if code == 0 {
			t.Fatalf("expected non-zero exit on corrupt old root cert, got 0; stdout:\n%s", stdout.String())
		}
		assertFilesUnchanged(t, "corrupt_cert", tlsDir, before)
	})

	t.Run("readonly_tls_dir_refuses_before_touching_key", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0500 directory permissions; non-root account exercises this arm")
		}
		cfgPath, tlsDir := seed(t)
		before := snapshotFiles(t, tlsDir)

		writable := unwritableDirForTest(t, tlsDir)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca) returned ok=false (verb not registered)")
		}
		if code == 0 {
			t.Fatalf("expected non-zero exit when archive write fails on 0500 dir, got 0; stdout:\n%s", stdout.String())
		}

		if err := replaceRefusedAtPhase(code, stderr.String(), replacePhaseArchiveWrite); err != nil {
			t.Fatal(err)
		}
		writable()
		assertFilesUnchanged(t, "readonly_tls_dir", tlsDir, before)
	})

	t.Run("unreadable_cert_refuses_before_touching_key", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0000 file permissions; non-root account exercises this arm")
		}
		cfgPath, tlsDir := seed(t)
		certPath := filepath.Join(tlsDir, "dashboard-ca.crt")
		before := snapshotFiles(t, tlsDir)

		readable := unreadableForTest(t, certPath, 0o644)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca) returned ok=false (verb not registered)")
		}
		if code == 0 {
			t.Fatalf("expected non-zero exit on unreadable old root cert, got 0; stdout:\n%s", stdout.String())
		}

		if err := replaceRefusedAtPhase(code, stderr.String(), replacePhaseCertRead); err != nil {
			t.Fatal(err)
		}
		readable()
		assertFilesUnchanged(t, "unreadable_cert", tlsDir, before)
	})

	t.Run("missing_cert_refuses_before_touching_key", func(t *testing.T) {
		cfgPath, tlsDir := seed(t)
		if err := os.Remove(filepath.Join(tlsDir, "dashboard-ca.crt")); err != nil {
			t.Fatal(err)
		}
		before := snapshotFiles(t, tlsDir)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca) returned ok=false (verb not registered)")
		}
		if code == 0 {
			t.Fatalf("expected non-zero exit when old root cert is missing, got 0; stdout:\n%s", stdout.String())
		}
		assertFilesUnchanged(t, "missing_cert", tlsDir, before)
	})

	t.Run("readable_cert_whose_replacement_is_refused_leaves_the_folder_as_found", func(t *testing.T) {
		cfgPath, tlsDir := seed(t)
		certPath := filepath.Join(tlsDir, "dashboard-ca.crt")
		keyPath := filepath.Join(tlsDir, "dashboard-ca.key")
		before := snapshotFiles(t, tlsDir)
		foundCert, foundKey := before["dashboard-ca.crt"], before["dashboard-ca.key"]
		if len(foundCert) == 0 || len(foundKey) == 0 {
			t.Fatal("the fixture has no root pair to find")
		}
		lift, can := refuseReplacing(t, certPath)
		if !can {
			t.Skip("an ordinary account has no way here to refuse the replacement of a file it can read; this arm runs on Windows and macOS")
		}
		t.Cleanup(lift)

		if got, err := os.ReadFile(certPath); err != nil || !bytes.Equal(got, foundCert) {
			t.Fatalf("this arm's premise does not hold: the root certificate cannot be read as it was found: %v", err)
		}
		probe := filepath.Join(tlsDir, "premise-probe")
		if err := os.WriteFile(probe, foundCert, 0o644); err != nil {
			t.Fatal(err)
		}
		probeErr := os.Rename(probe, certPath)
		if err := os.Remove(probe); err != nil && probeErr != nil {
			t.Fatal(err)
		}
		if err := premiseRefusedForPermission(probeErr); err != nil {
			t.Fatalf("this arm's premise does not hold for a rename over the root certificate: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca) returned ok=false (verb not registered)")
		}
		lift()
		if err := replaceRefusedAtPhase(code, stderr.String(), replacePhaseMint); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr.String(), "the local root found before the replace was left in place") {
			t.Fatalf("the refused replace does not say the root it found was left in place; stderr:\n%s", stderr.String())
		}
		after := snapshotFiles(t, tlsDir)
		var added, removed, changed []string
		for name := range after {
			if _, there := before[name]; !there {
				added = append(added, name)
			}
		}
		for name, want := range before {
			if got, there := after[name]; !there {
				removed = append(removed, name)
			} else if !bytes.Equal(got, want) {
				changed = append(changed, name)
			}
		}
		sort.Strings(added)
		sort.Strings(removed)
		sort.Strings(changed)
		if len(added)+len(removed)+len(changed) != 0 {
			t.Fatalf("the refused replace did not leave the TLS folder as it found it: added %v, removed %v, changed %v; stderr:\n%s", added, removed, changed, stderr.String())
		}
		gotCert, cerr := os.ReadFile(certPath)
		gotKey, kerr := os.ReadFile(keyPath)
		if cerr != nil || kerr != nil || !bytes.Equal(gotCert, foundCert) || !bytes.Equal(gotKey, foundKey) {
			t.Fatalf("the root pair in place is not the pair found (cert read: %v, key read: %v)", cerr, kerr)
		}
		if _, err := tls.X509KeyPair(gotCert, gotKey); err != nil {
			t.Fatalf("the root pair in place does not correspond: %v", err)
		}
	})

	t.Run("refusal_in_a_folder_without_the_lock_entry_adds_only_that_entry", func(t *testing.T) {
		_, cfgPath, tlsDir, _ := seedLegacySlotFixture(t, "studio.local")
		certPath := filepath.Join(tlsDir, "dashboard-ca.crt")
		if err := os.WriteFile(certPath, []byte("NOT A VALID PEM CERTIFICATE\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotFiles(t, tlsDir)
		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca) returned ok=false (verb not registered)")
		}
		if code == 0 {
			t.Fatalf("expected non-zero exit on corrupt old root cert, got 0; stdout:\n%s", stdout.String())
		}
		after := snapshotFiles(t, tlsDir)
		var added []string
		for name := range after {
			if _, there := before[name]; !there {
				added = append(added, name)
			}
		}
		for name, want := range before {
			if got, there := after[name]; !there || !bytes.Equal(got, want) {
				t.Fatalf("refused replace modified or removed original path %s", name)
			}
		}
		if dashboard.TLSDirLockName == "" {
			if len(added) != 0 {
				t.Fatalf("refused replace added %v", added)
			}
			return
		}
		if len(added) != 1 || added[0] != dashboard.TLSDirLockName {
			t.Fatalf("refused replace added %v, want exactly %s", added, dashboard.TLSDirLockName)
		}
		if len(after[dashboard.TLSDirLockName]) != 0 {
			t.Fatalf("the lock entry %s holds %d bytes, want 0", dashboard.TLSDirLockName, len(after[dashboard.TLSDirLockName]))
		}
	})
}

func TestDashboardReplaceCAExplicitFlagsAndPostKeyWriteRecovery(t *testing.T) {
	t.Run("nondefault_config_with_space_and_period_from_decoy_cwd", func(t *testing.T) {
		base := t.TempDir()
		targetSlot := filepath.Join(base, "slot alpha.v2")
		decoySlot := filepath.Join(base, "decoy beta.v1")
		cfgPath, targetLedger, tlsDir, oldRoot := seedLegacySlotFixtureAt(t, targetSlot, "operator cfg.v2.json", "studio.local")
		decoyCfg, decoyLedger, decoyTLSDir, _ := seedLegacySlotFixtureAt(t, decoySlot, "", "decoy.local")
		verifySlotConfigResolution(t, "", cfgPath, cfgPath, targetLedger, tlsDir)
		verifySlotConfigResolution(t, decoySlot, "", decoyCfg, decoyLedger, decoyTLSDir)
		decoyCertBefore, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.crt"))
		decoyKeyBefore, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.key"))

		t.Chdir(decoySlot)
		verifySlotConfigResolution(t, "", "", install.ConfigPathIn(""), decoyLedger, decoyTLSDir)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca -config) returned ok=false (verb not registered)")
		}
		if code != 0 {
			t.Fatalf("dispatch(-config %q) exited %d; stderr:\n%s", cfgPath, code, stderr.String())
		}
		newRoot := parsePEMCertFile(t, filepath.Join(tlsDir, "dashboard-ca.crt"))
		if bytes.Equal(newRoot.Raw, oldRoot.Raw) {
			t.Fatal("-config replacement did not replace target root")
		}
		decoyCertAfter, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.crt"))
		decoyKeyAfter, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.key"))
		if !bytes.Equal(decoyCertAfter, decoyCertBefore) || !bytes.Equal(decoyKeyAfter, decoyKeyBefore) {
			t.Fatal("-config replacement touched decoy slot in CWD")
		}
	})

	t.Run("explicit_dir_flag_from_decoy_cwd", func(t *testing.T) {
		base := t.TempDir()
		targetSlot := filepath.Join(base, "slot gamma.v2")
		decoySlot := filepath.Join(base, "decoy delta.v1")
		targetCfg, targetLedger, tlsDir, oldRoot := seedLegacySlotFixtureAt(t, targetSlot, "", "studio.local")
		decoyCfg, decoyLedger, decoyTLSDir, _ := seedLegacySlotFixtureAt(t, decoySlot, "", "decoy.local")
		verifySlotConfigResolution(t, targetSlot, "", targetCfg, targetLedger, tlsDir)
		verifySlotConfigResolution(t, decoySlot, "", decoyCfg, decoyLedger, decoyTLSDir)
		decoyCertBefore, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.crt"))
		decoyKeyBefore, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.key"))

		t.Chdir(decoySlot)
		verifySlotConfigResolution(t, "", "", install.ConfigPathIn(""), decoyLedger, decoyTLSDir)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-dir", targetSlot}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca -dir) returned ok=false (verb not registered)")
		}
		if code != 0 {
			t.Fatalf("dispatch(-dir %q) exited %d; stderr:\n%s", targetSlot, code, stderr.String())
		}
		newRoot := parsePEMCertFile(t, filepath.Join(tlsDir, "dashboard-ca.crt"))
		if bytes.Equal(newRoot.Raw, oldRoot.Raw) {
			t.Fatal("-dir replacement did not replace root")
		}
		decoyCertAfter, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.crt"))
		decoyKeyAfter, _ := os.ReadFile(filepath.Join(decoyTLSDir, "dashboard-ca.key"))
		if !bytes.Equal(decoyCertAfter, decoyCertBefore) || !bytes.Equal(decoyKeyAfter, decoyKeyBefore) {
			t.Fatal("-dir replacement touched decoy slot in CWD")
		}
	})

	t.Run("ordinary_startup_first_operation_after_new_key_old_cert_interruption", func(t *testing.T) {
		_, _, tlsDir, oldRoot := seedLegacySlotFixture(t, "studio.local")
		tornKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tornDER, err := x509.MarshalECPrivateKey(tornKey)
		if err != nil {
			t.Fatal(err)
		}
		writeTestPEM(t, filepath.Join(tlsDir, "dashboard-ca.key"), "EC PRIVATE KEY", tornDER, 0o600)

		logs := logsink.CaptureForTest(t)
		s := dashboard.New("studio.local", 0, &dashboard.WSHandler{})
		addr, err := s.StartWithListen(tlsDir, cmdLoopbackFakeListen)
		if err != nil {
			t.Fatalf("ordinary StartWithListen after new-key/old-cert interruption failed: %v", err)
		}
		defer func() { _ = s.Shutdown(context.Background()) }()

		newRoot := parsePEMCertFile(t, filepath.Join(tlsDir, "dashboard-ca.crt"))
		if bytes.Equal(newRoot.Raw, oldRoot.Raw) {
			t.Fatalf("ordinary startup missed new-key/old-cert interruption (reused old root via usable() fast path); log:\n%s", logs.String())
		}
		pool := x509.NewCertPool()
		pool.AddCert(newRoot)
		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: "studio.local", RootCAs: pool})
		if err != nil {
			t.Fatalf("tls.Dial(studio.local) after ordinary-startup recovery failed: %v", err)
		}
		conn.Close()
	})

	t.Run("explicit_retry_after_new_key_old_cert_interruption", func(t *testing.T) {
		_, cfgPath, tlsDir, oldRoot := seedLegacySlotFixture(t, "studio.local")
		tornKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tornDER, err := x509.MarshalECPrivateKey(tornKey)
		if err != nil {
			t.Fatal(err)
		}
		writeTestPEM(t, filepath.Join(tlsDir, "dashboard-ca.key"), "EC PRIVATE KEY", tornDER, 0o600)

		var stdout, stderr bytes.Buffer
		code, ok := dispatch([]string{"dashboard-replace-ca", "-config", cfgPath}, &stdout, &stderr)
		if !ok {
			t.Fatal("dispatch(dashboard-replace-ca -config) returned ok=false (verb not registered)")
		}
		if code != 0 {
			t.Fatalf("recovery replace-ca exited %d; stderr:\n%s", code, stderr.String())
		}

		newRoot := parsePEMCertFile(t, filepath.Join(tlsDir, "dashboard-ca.crt"))
		if bytes.Equal(newRoot.Raw, oldRoot.Raw) {
			t.Fatal("torn-state explicit retry did not mint a new root")
		}
		pool := x509.NewCertPool()
		pool.AddCert(newRoot)
		s := dashboard.New("studio.local", 0, &dashboard.WSHandler{})
		addr, err := s.StartWithListen(tlsDir, cmdLoopbackFakeListen)
		if err != nil {
			t.Fatalf("StartWithListen after explicit retry recovery: %v", err)
		}
		defer func() { _ = s.Shutdown(context.Background()) }()

		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: "studio.local", RootCAs: pool})
		if err != nil {
			t.Fatalf("tls.Dial(studio.local) after explicit retry failed: %v", err)
		}
		conn.Close()
	})
}

func TestExtractPrintedReplaceCommandForWindowsPowerShellAndPOSIX(t *testing.T) {
	winCases := []struct {
		name string
		path string
		line string
	}{
		{
			name: "straight_apostrophe",
			path: `C:\Users\target slot o'neal.v2\tls`,
			line: `aii dashboard-replace-ca -tls-dir 'C:\Users\target slot o''neal.v2\tls'`,
		},
		{
			name: "typographic_single_quotes",
			path: "C:\\Users\\target slot \u2018O\u2019Neal\u2019 \u201aa\u201b.v2\\tls",
			line: "aii dashboard-replace-ca -tls-dir 'C:\\Users\\target slot \u2018\u2018O\u2019\u2019Neal\u2019\u2019 \u201a\u201aa\u201b\u201b.v2\\tls'",
		},
		{
			name: "mixed_single_quote_pair_retains_second_rune",
			path: "C:\\Users\\O\u2019Neal o'neal\\tls",
			line: "aii dashboard-replace-ca -tls-dir 'C:\\Users\\O'\u2019Neal o\u2019'neal\\tls'",
		},
	}
	for _, tc := range winCases {
		t.Run("windows_"+tc.name, func(t *testing.T) {
			winLog := "notice\n" + tc.line + "\nThen restart."
			tokens, _, err := extractPrintedReplaceCommandForGOOS(winLog, "windows")
			if err != nil {
				t.Fatalf("windows extract failed: %v", err)
			}
			wantWin := []string{"aii", "dashboard-replace-ca", "-tls-dir", tc.path}
			if len(tokens) != len(wantWin) {
				t.Fatalf("windows tokens = %q, want %q", tokens, wantWin)
			}
			for i := range wantWin {
				if tokens[i] != wantWin[i] {
					t.Fatalf("windows token[%d] = %q, want %q", i, tokens[i], wantWin[i])
				}
			}
		})
	}

	t.Run("windows_unescaped_typographic_quote_fails", func(t *testing.T) {
		badLog := "notice\naii dashboard-replace-ca -tls-dir 'C:\\Users\\O\u2019Neal\\tls'\nThen restart."
		if tokens, _, err := extractPrintedReplaceCommandForGOOS(badLog, "windows"); err == nil {
			t.Fatalf("expected error on unescaped PowerShell typographic single quote, got tokens=%q", tokens)
		}
	})

	unixCases := []struct {
		name string
		path string
		line string
	}{
		{
			name: "straight_apostrophe",
			path: `/tmp/target slot o'neal.v2/tls`,
			line: `aii dashboard-replace-ca -tls-dir '/tmp/target slot o'\''neal.v2/tls'`,
		},
		{
			name: "typographic_single_quotes",
			path: "/tmp/target slot \u2018O\u2019Neal\u2019.v2/tls",
			line: "aii dashboard-replace-ca -tls-dir '/tmp/target slot \u2018O\u2019Neal\u2019.v2/tls'",
		},
	}
	for _, tc := range unixCases {
		t.Run("linux_"+tc.name, func(t *testing.T) {
			unixLog := "notice\n" + tc.line + "\nThen restart."
			uTokens, _, err := extractPrintedReplaceCommandForGOOS(unixLog, "linux")
			if err != nil {
				t.Fatalf("linux extract failed: %v", err)
			}
			wantUnix := []string{"aii", "dashboard-replace-ca", "-tls-dir", tc.path}
			if len(uTokens) != len(wantUnix) {
				t.Fatalf("linux tokens = %q, want %q", uTokens, wantUnix)
			}
			for i := range wantUnix {
				if uTokens[i] != wantUnix[i] {
					t.Fatalf("linux token[%d] = %q, want %q", i, uTokens[i], wantUnix[i])
				}
			}
		})
	}
}
