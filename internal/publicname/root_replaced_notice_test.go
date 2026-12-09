package publicname

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func pnFakeListen(network, _ string) (net.Listener, error) {
	return net.Listen(network, "127.0.0.1:0")
}

func startAndGetMaterial(t *testing.T, host, tlsDir string) *dashboard.TLSMaterial {
	t.Helper()
	s := dashboard.New(host, 0, &dashboard.WSHandler{})
	if _, err := s.StartWithListen(tlsDir, pnFakeListen); err != nil {
		t.Fatalf("StartWithListen(%q, %q): %v", host, tlsDir, err)
	}
	mat := s.TLSMaterial()
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if mat == nil {
		t.Fatal("TLSMaterial returned nil")
	}
	return mat
}

func TestDashboardAdviceRootFirstMintReplacementAndLeafOnlyRenewal(t *testing.T) {
	const host = "10.0.0.5"
	publicStates := []struct {
		label string
		st    dashboard.PublicNameState
	}{
		{"issued", dashboard.PublicNameState{Status: StatusIssued, Origin: "https://ui.abc.example.test:8180"}},
		{"held", dashboard.PublicNameState{Status: StatusHeld, Origin: "https://ui.abc.example.test:8180"}},
		{"claiming", dashboard.PublicNameState{Status: StatusClaiming, Origin: "https://ui.abc.example.test:8180"}},
		{"failing", dashboard.PublicNameState{Status: StatusFailing, Origin: "https://ui.abc.example.test:8180"}},
	}

	t.Run("first_mint_keeps_public_url_first_and_gives_local_https_instruction", func(t *testing.T) {
		tlsDir := filepath.Join(t.TempDir(), "tls")
		mat := startAndGetMaterial(t, host, tlsDir)

		for _, ps := range publicStates {
			t.Run(ps.label, func(t *testing.T) {
				lines := dashboardAdvice(true, host, ps.st, mat, false)
				if len(lines) < 2 {
					t.Fatalf("first mint under %s returned only %d line(s) (early return dropped local root instruction): %q", ps.label, len(lines), strings.Join(lines, "\n"))
				}
				if !strings.HasPrefix(lines[0], "Public name: "+ps.st.Origin) {
					t.Fatalf("first line must remain public URL; got %q", lines[0])
				}
				rest := strings.Join(lines[1:], "\n")
				const wantFirstMint = "If you open the dashboard at its local HTTPS address, install this local root once."
				if !strings.Contains(rest, wantFirstMint) {
					t.Fatalf("first mint advice missing approved wording %q; got:\n%s", wantFirstMint, rest)
				}
				if !strings.Contains(rest, mat.CACertPath) {
					t.Fatalf("first mint advice missing CA cert path %s; got:\n%s", mat.CACertPath, rest)
				}
			})
		}
	})

	t.Run("replacement_keeps_public_url_first_and_names_local_address_and_replacement_root", func(t *testing.T) {
		triggers := []struct {
			label   string
			corrupt func(t *testing.T, tlsDir string)
		}{
			{
				label: "missing_key",
				corrupt: func(t *testing.T, tlsDir string) {
					if err := os.Remove(filepath.Join(tlsDir, "dashboard-ca.key")); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				label: "missing_cert_inverse_half_pair",
				corrupt: func(t *testing.T, tlsDir string) {
					if err := os.Remove(filepath.Join(tlsDir, "dashboard-ca.crt")); err != nil {
						t.Fatal(err)
					}
				},
			},
			{
				label: "pair_mismatch",
				corrupt: func(t *testing.T, tlsDir string) {
					k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
					if err != nil {
						t.Fatal(err)
					}
					der, err := x509.MarshalECPrivateKey(k)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(tlsDir, "dashboard-ca.key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
						t.Fatal(err)
					}
				},
			},
		}

		for _, trig := range triggers {
			t.Run(trig.label, func(t *testing.T) {
				tlsDir := filepath.Join(t.TempDir(), "tls")
				first := startAndGetMaterial(t, host, tlsDir)
				origRoot, err := os.ReadFile(first.CACertPath)
				if err != nil {
					t.Fatal(err)
				}
				trig.corrupt(t, tlsDir)

				if err := os.Remove(first.LeafCert); err != nil {
					t.Fatal(err)
				}
				replaced := startAndGetMaterial(t, host, tlsDir)
				newRoot, err := os.ReadFile(replaced.CACertPath)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Equal(newRoot, origRoot) {
					t.Fatalf("%s did not actually replace the root", trig.label)
				}

				for _, ps := range publicStates {
					lines := dashboardAdvice(true, host, ps.st, replaced, false)
					if len(lines) < 2 {
						t.Fatalf("%s/%s: early return dropped replacement notice: %q", trig.label, ps.label, strings.Join(lines, "\n"))
					}
					if !strings.HasPrefix(lines[0], "Public name: "+ps.st.Origin) {
						t.Fatalf("%s/%s: first line must remain public URL; got %q", trig.label, ps.label, lines[0])
					}
					rest := strings.Join(lines[1:], "\n")
					if !strings.Contains(rest, host) {
						t.Fatalf("%s/%s: replacement notice missing local address %s; got:\n%s", trig.label, ps.label, host, rest)
					}
					if !strings.Contains(rest, replaced.CACertPath) || !strings.Contains(strings.ToLower(rest), "replac") {
						t.Fatalf("%s/%s: replacement notice must name replacement root %s; got:\n%s", trig.label, ps.label, replaced.CACertPath, rest)
					}
				}

				noneLines := dashboardAdvice(true, host, dashboard.PublicNameState{Status: StatusNone}, replaced, false)
				noneJoined := strings.Join(noneLines, "\n")
				if !strings.Contains(noneJoined, host) || !strings.Contains(noneJoined, replaced.CACertPath) || !strings.Contains(strings.ToLower(noneJoined), "replac") {
					t.Fatalf("%s/StatusNone: replacement notice missing local address or replacement root:\n%s", trig.label, noneJoined)
				}
			})
		}
	})

	t.Run("leaf_only_renewal_says_nothing_about_trust", func(t *testing.T) {
		tlsDir := filepath.Join(t.TempDir(), "tls")
		first := startAndGetMaterial(t, "127.0.0.1", tlsDir)
		origRoot, err := os.ReadFile(first.CACertPath)
		if err != nil {
			t.Fatal(err)
		}

		leafRenewed := startAndGetMaterial(t, "192.168.7.2", tlsDir)
		afterRoot, err := os.ReadFile(leafRenewed.CACertPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(origRoot, afterRoot) {
			t.Fatal("host switch unexpectedly replaced the CA root instead of renewing only the leaf")
		}

		for _, tc := range []struct {
			label string
			st    dashboard.PublicNameState
		}{
			{"StatusNone", dashboard.PublicNameState{Status: StatusNone}},
			{"StatusIssued", dashboard.PublicNameState{Status: StatusIssued, Origin: "https://ui.abc.example.test:8180"}},
		} {
			lines := dashboardAdvice(true, "192.168.7.2", tc.st, leafRenewed, false)
			joined := strings.Join(lines, "\n")
			lower := strings.ToLower(joined)
			if strings.Contains(lower, "install this") || strings.Contains(lower, "certutil") || strings.Contains(lower, "add-trusted-cert") || strings.Contains(joined, leafRenewed.CACertPath) {
				t.Fatalf("leaf-only renewal under %s printed root trust-store instructions:\n%s", tc.label, joined)
			}
		}
	})

	t.Run("unchanged_reuse_says_nothing_about_trust", func(t *testing.T) {
		tlsDir := filepath.Join(t.TempDir(), "tls")
		_ = startAndGetMaterial(t, host, tlsDir)
		reused := startAndGetMaterial(t, host, tlsDir)
		for _, st := range []dashboard.PublicNameState{
			{Status: StatusNone},
			{Status: StatusIssued, Origin: "https://ui.abc.example.test:8180"},
		} {
			joined := strings.Join(dashboardAdvice(true, host, st, reused, false), "\n")
			if strings.Contains(joined, "certutil") || strings.Contains(joined, reused.CACertPath) {
				t.Fatalf("unchanged reuse printed root install instructions:\n%s", joined)
			}
		}
	})
}

func TestDashboardAdviceLocalAddressFormattingAndShellQuoting(t *testing.T) {
	issued := dashboard.PublicNameState{Status: StatusIssued, Origin: "https://ui.abc.example.test:8180"}

	t.Run("concrete_host_and_wildcard_bind_with_nondefault_port", func(t *testing.T) {
		mat := &dashboard.TLSMaterial{
			CACertPath:   "/var/lib/aii/tls/dashboard-ca.crt",
			Regenerated:  true,
			RootReplaced: true,
		}

		concrete := dashboardAdviceWithPort(true, "10.0.0.5", 9443, issued, mat, false)
		if len(concrete) != 5 || !strings.HasPrefix(concrete[0], "Public name: "+issued.Origin) {
			t.Fatalf("concrete host advice malformed: %q", strings.Join(concrete, "\n"))
		}
		if !strings.Contains(concrete[1], "https://10.0.0.5:9443") {
			t.Fatalf("concrete host replacement header missing full local HTTPS URL: %q", concrete[1])
		}

		ipv6 := dashboardAdviceWithPort(true, "fd12:3456:789a::1", 9443, issued, mat, false)
		if !strings.Contains(ipv6[1], "https://[fd12:3456:789a::1]:9443") {
			t.Fatalf("IPv6 replacement header missing bracketed local HTTPS URL: %q", ipv6[1])
		}

		for _, bindHost := range []string{"0.0.0.0", "::", ""} {
			lines := dashboardAdviceWithPort(true, bindHost, 9443, issued, mat, false)
			if len(lines) != 5 || !strings.HasPrefix(lines[0], "Public name: "+issued.Origin) {
				t.Fatalf("bind %q advice malformed: %q", bindHost, strings.Join(lines, "\n"))
			}
			rest := strings.Join(lines[1:], "\n")
			if bindHost != "" && strings.Contains(rest, bindHost) {
				t.Fatalf("bind %q leaked wildcard bind value into local address notice:\n%s", bindHost, rest)
			}
			if !strings.Contains(lines[1], "9443") || !strings.Contains(lines[1], mat.CACertPath) {
				t.Fatalf("bind %q header missing nondefault port or cert path: %q", bindHost, lines[1])
			}
			if !strings.Contains(lines[2], "'AII OS local'") {
				t.Fatalf("bind %q Linux certutil line missing safe local nickname: %q", bindHost, lines[2])
			}
		}

		cfg := Settings{TLS: true, Host: "0.0.0.0", Port: 9443}
		r := &Runtime{
			w:      Wires{Settings: func() Settings { return cfg }},
			status: StatusIssued,
			origin: issued.Origin,
		}
		advised := r.Advice(cfg, mat)
		if len(advised) != 5 || strings.Contains(strings.Join(advised[1:], "\n"), "0.0.0.0") || !strings.Contains(advised[1], "9443") {
			t.Fatalf("Runtime.Advice did not honor wildcard+nondefault port: %q", strings.Join(advised, "\n"))
		}
	})

	t.Run("ca_cert_path_with_spaces_is_shell_quoted_on_all_platforms", func(t *testing.T) {
		spacedDir := filepath.Join(t.TempDir(), "my slot.v2", "tls")
		mat := startAndGetMaterial(t, "10.0.0.5", spacedDir)
		if !strings.Contains(mat.CACertPath, "my slot.v2") {
			t.Fatalf("fixture path lost space: %q", mat.CACertPath)
		}

		lines := dashboardAdviceWithPort(true, "10.0.0.5", 9443, issued, mat, false)
		if len(lines) != 5 {
			t.Fatalf("expected 5 lines for first mint with public name, got %d: %q", len(lines), strings.Join(lines, "\n"))
		}
		wantPosix := "'" + mat.CACertPath + "'"
		wantWin := "'" + strings.ReplaceAll(mat.CACertPath, "'", "''") + "'"
		if !strings.HasSuffix(lines[2], " -i "+wantPosix) {
			t.Fatalf("Linux certutil command did not POSIX-quote path with space:\ngot:  %s\nwant suffix: -i %s", lines[2], wantPosix)
		}
		if !strings.HasSuffix(lines[3], " "+wantPosix) {
			t.Fatalf("macOS security command did not POSIX-quote path with space:\ngot:  %s\nwant suffix: %s", lines[3], wantPosix)
		}
		if !strings.HasPrefix(lines[4], "  Windows (PowerShell, as administrator): certutil.exe -addstore -f Root ") || !strings.HasSuffix(lines[4], " "+wantWin) {
			t.Fatalf("Windows PowerShell command did not single-quote path with space:\ngot:  %s\nwant prefix+suffix: Windows (PowerShell, as administrator): certutil.exe -addstore -f Root %s", lines[4], wantWin)
		}

		apos := posixShellQuote("/tmp/o'neal slot/dashboard-ca.crt")
		if apos != `'/tmp/o'\''neal slot/dashboard-ca.crt'` {
			t.Fatalf("posixShellQuote apostrophe = %q", apos)
		}
	})
}

func TestDashboardAdviceUsesServingListenerForWildcardSpellingZero(t *testing.T) {
	dir := t.TempDir()

	listenHost := "0"
	adviceHosts := []string{"0"}
	if runtime.GOOS == "windows" {
		listenHost = "0.0.0.0"
		adviceHosts = []string{"0.0.0.0", "0"}
	}
	s1 := dashboard.New(listenHost, 0, &dashboard.WSHandler{})
	if _, err := s1.Start(dir); err != nil {
		t.Fatalf("s1.Start(%s): %v", listenHost, err)
	}
	if err := s1.Shutdown(context.Background()); err != nil {
		t.Fatalf("s1.Shutdown: %v", err)
	}

	if err := os.Remove(filepath.Join(dir, "dashboard-ca.key")); err != nil {
		t.Fatalf("remove ca key: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "dashboard.crt")); err != nil {
		t.Fatalf("remove leaf cert: %v", err)
	}
	s2 := dashboard.New(listenHost, 0, &dashboard.WSHandler{})
	addr2, err := s2.Start(dir)
	if err != nil {
		t.Fatalf("s2.Start(%s): %v", listenHost, err)
	}
	t.Cleanup(func() { _ = s2.Shutdown(context.Background()) })

	actualHost, actualPort, err := net.SplitHostPort(addr2)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", addr2, err)
	}
	if ip := net.ParseIP(actualHost); ip == nil || !ip.IsUnspecified() {
		t.Fatalf("expected real wildcard listener for configured host %q, got %q", listenHost, addr2)
	}
	mat := s2.TLSMaterial()
	if mat == nil || !mat.RootReplaced {
		t.Fatalf("expected RootReplaced=true on s2, got %+v", mat)
	}

	r := &Runtime{w: Wires{Settings: func() Settings { return Settings{} }}}
	for _, adviceHost := range adviceHosts {
		for _, cfgPort := range []int{0, 9443} {
			lines := r.Advice(Settings{TLS: true, Host: adviceHost, Port: cfgPort}, mat)
			joined := strings.Join(lines, "\n")
			if len(lines) != 5 {
				t.Fatalf("host=%s cfgPort=%d: expected 5 lines, got %d:\n%s", adviceHost, cfgPort, len(lines), joined)
			}
			if strings.Contains(joined, "https://0") || strings.Contains(joined, "0.0.0.0") || strings.Contains(joined, "://::") {
				t.Fatalf("host=%s cfgPort=%d: notice printed bogus wildcard URL:\n%s", adviceHost, cfgPort, joined)
			}
			wantPortText := fmt.Sprintf("local HTTPS port %s", actualPort)
			if !strings.Contains(lines[1], wantPortText) {
				t.Fatalf("host=%s cfgPort=%d: replacement header did not carry serving listener port %q:\n%s", adviceHost, cfgPort, wantPortText, lines[1])
			}
			if strings.Contains(lines[2], "AII OS 0") || !strings.Contains(lines[2], "AII OS local") {
				t.Fatalf("host=%s cfgPort=%d: Linux certutil nickname did not use wildcard 'AII OS local':\n%s", adviceHost, cfgPort, lines[2])
			}
		}
	}
}

func TestDashboardAdvicePort443AndBoundFallback(t *testing.T) {
	issued := dashboard.PublicNameState{Status: StatusIssued, Origin: "https://ui.example.test:8180"}
	baseMat := &dashboard.TLSMaterial{CACertPath: "/tmp/slot/dashboard-ca.crt", RootReplaced: true}

	v4 := dashboardAdviceWithPort(true, "10.0.0.5", 443, issued, baseMat, false)
	if !strings.Contains(v4[1], "https://10.0.0.5 was replaced") || strings.Contains(v4[1], ":443") {
		t.Fatalf("IPv4 port 443 formatting wrong: %q", v4[1])
	}
	v6 := dashboardAdviceWithPort(true, "::1", 443, issued, baseMat, false)
	if !strings.Contains(v6[1], "https://[::1] was replaced") || strings.Contains(v6[1], ":443") {
		t.Fatalf("IPv6 port 443 formatting wrong: %q", v6[1])
	}

	r := &Runtime{
		w:      Wires{Settings: func() Settings { return Settings{} }},
		status: StatusIssued,
		origin: issued.Origin,
		bound:  "9443",
	}
	fallback := r.Advice(Settings{TLS: true, Host: "10.0.0.5", Port: 0}, baseMat)
	if len(fallback) != 5 || !strings.Contains(fallback[1], "https://10.0.0.5:9443") {
		t.Fatalf("Runtime.Advice r.bound fallback failed: %q", strings.Join(fallback, "\n"))
	}
}

func TestDashboardAdviceShellArgumentCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh argument capture runs on Unix; Windows runs TestDashboardAdviceWindowsPowerShellArgumentCapture")
	}

	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "my home", "o'neal")
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	spacedDir := filepath.Join(tmp, "my slot.v2", "o'neal & $HOME %TEMP% (1)", "tls")
	mat := startAndGetMaterial(t, "127.0.0.1", spacedDir)

	lines := (&Runtime{w: Wires{Settings: func() Settings { return Settings{} }}}).Advice(Settings{TLS: true, Host: "127.0.0.1", Port: 0}, mat)
	if len(lines) != 5 {
		t.Fatalf("expected 5 advice lines, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}

	linuxPrefix := "  Linux (sh; Chrome/Firefox keep their own store; needs libnss3-tools): "
	if !strings.HasPrefix(lines[2], linuxPrefix) {
		t.Fatalf("Linux line did not name sh:\n%s", lines[2])
	}
	linuxCmd := strings.TrimPrefix(lines[2], linuxPrefix)

	macPrefix := "  macOS (sh): "
	if !strings.HasPrefix(lines[3], macPrefix) {
		t.Fatalf("macOS line did not name sh:\n%s", lines[3])
	}
	macCmd := strings.TrimPrefix(lines[3], macPrefix)

	winPrefix := "  Windows (PowerShell, as administrator): "
	if !strings.HasPrefix(lines[4], winPrefix) {
		t.Fatalf("Windows line did not name PowerShell:\n%s", lines[4])
	}

	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stubScript := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$AII_TEST_ARGV_OUT\"\n"
	for _, tool := range []string{"certutil", "sudo"} {
		if err := os.WriteFile(filepath.Join(binDir, tool), []byte(stubScript), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	runShCapture := func(label, shellCmd string) []string {
		t.Helper()
		outFile := filepath.Join(tmp, label+".argv")
		cmd := exec.Command("/bin/sh", "-c", shellCmd)
		cmd.Env = []string{
			"HOME=" + fakeHome,
			"PATH=" + binDir + ":/usr/bin:/bin",
			"AII_TEST_ARGV_OUT=" + outFile,
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s /bin/sh -c %q failed: %v\n%s", label, shellCmd, err, out)
		}
		raw, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("%s read captured argv: %v", label, err)
		}
		raw = bytes.TrimSuffix(raw, []byte{0})
		parts := bytes.Split(raw, []byte{0})
		argv := make([]string, len(parts))
		for i, p := range parts {
			argv[i] = string(p)
		}
		return argv
	}

	gotLinux := runShCapture("linux", linuxCmd)
	wantLinux := []string{
		"-d", "sql:" + fakeHome + "/.pki/nssdb",
		"-A",
		"-t", "C,,",
		"-n", "AII OS 127.0.0.1",
		"-i", mat.CACertPath,
	}
	if len(gotLinux) != len(wantLinux) {
		t.Fatalf("Linux sh argv count mismatch:\ngot:  %q\nwant: %q\ncmd:  %s", gotLinux, wantLinux, linuxCmd)
	}
	for i := range wantLinux {
		if gotLinux[i] != wantLinux[i] {
			t.Fatalf("Linux sh argv[%d] = %q, want %q\nfull got:  %q\nfull want: %q", i, gotLinux[i], wantLinux[i], gotLinux, wantLinux)
		}
	}

	gotMac := runShCapture("macos", macCmd)
	wantMac := []string{
		"security", "add-trusted-cert", "-d", "-k", "/Library/Keychains/System.keychain",
		mat.CACertPath,
	}
	if len(gotMac) != len(wantMac) {
		t.Fatalf("macOS sh argv count mismatch:\ngot:  %q\nwant: %q\ncmd:  %s", gotMac, wantMac, macCmd)
	}
	for i := range wantMac {
		if gotMac[i] != wantMac[i] {
			t.Fatalf("macOS sh argv[%d] = %q, want %q\nfull got:  %q\nfull want: %q", i, gotMac[i], wantMac[i], gotMac, wantMac)
		}
	}

	winCmd := strings.TrimPrefix(lines[4], winPrefix)
	wantWinArg := "'" + strings.ReplaceAll(mat.CACertPath, "'", "''") + "'"
	if winCmd != "certutil.exe -addstore -f Root "+wantWinArg {
		t.Fatalf("Windows PowerShell command mismatch:\ngot:  %s\nwant: certutil.exe -addstore -f Root %s", winCmd, wantWinArg)
	}
}

type fixedAddrListener struct {
	net.Listener
	addr net.Addr
}

func (l *fixedAddrListener) Addr() net.Addr { return l.addr }

func parsePEMCertFile(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		t.Fatalf("decode PEM %s: nil block", path)
	}
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatalf("parse cert %s: %v", path, err)
	}
	return cert
}

var httpsURLRe = regexp.MustCompile(`https://[^\s,;)]+`)

func TestReplacementNoticeEmittedURLVerifiedByIssuedLeaf(t *testing.T) {
	cases := []struct {
		name           string
		cfgHost        string
		boundIP        string
		boundPort      int
		wantURL        string
		wantUnnamed    string
		wantNoHTTPSURL bool
	}{
		{
			name:           "hex-alias-cafe-to-non-loopback-lan",
			cfgHost:        "cafe",
			boundIP:        "10.0.0.5",
			boundPort:      9443,
			wantUnnamed:    "cafe",
			wantNoHTTPSURL: true,
		},
		{
			name:           "hex-alias-deadbeef-to-non-loopback-lan",
			cfgHost:        "deadbeef",
			boundIP:        "192.168.1.44",
			boundPort:      9443,
			wantUnnamed:    "deadbeef",
			wantNoHTTPSURL: true,
		},
		{
			name:           "hex-alias-cafe-to-loopback",
			cfgHost:        "cafe",
			boundIP:        "127.0.0.1",
			boundPort:      9443,
			wantUnnamed:    "cafe",
			wantNoHTTPSURL: true,
		},
		{
			name:           "public-name-example-com-unnamed",
			cfgHost:        "example.com",
			boundIP:        "198.51.100.10",
			boundPort:      9443,
			wantUnnamed:    "example.com",
			wantNoHTTPSURL: true,
		},
		{
			name:      "permitted-alias-localhost-on-non-loopback-ip",
			cfgHost:   "localhost",
			boundIP:   "10.0.0.5",
			boundPort: 9443,
			wantURL:   "https://localhost:9443",
		},
		{
			name:      "permitted-private-ip-10-0-0-5",
			cfgHost:   "10.0.0.5",
			boundIP:   "10.0.0.5",
			boundPort: 9443,
			wantURL:   "https://10.0.0.5:9443",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tlsDir := filepath.Join(t.TempDir(), "tls")
			fakeListen := func(network, _ string) (net.Listener, error) {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					return nil, err
				}
				return &fixedAddrListener{
					Listener: ln,
					addr:     &net.TCPAddr{IP: net.ParseIP(tc.boundIP), Port: tc.boundPort},
				}, nil
			}

			s1 := dashboard.New(tc.cfgHost, tc.boundPort, &dashboard.WSHandler{})
			if _, err := s1.StartWithListen(tlsDir, fakeListen); err != nil {
				t.Fatalf("first boot StartWithListen(%q): %v", tc.cfgHost, err)
			}
			_ = s1.Shutdown(context.Background())

			if err := os.Remove(filepath.Join(tlsDir, "dashboard-ca.key")); err != nil {
				t.Fatalf("remove dashboard-ca.key: %v", err)
			}
			if err := os.Remove(filepath.Join(tlsDir, "dashboard.crt")); err != nil {
				t.Fatalf("remove dashboard.crt: %v", err)
			}

			s2 := dashboard.New(tc.cfgHost, tc.boundPort, &dashboard.WSHandler{})
			if _, err := s2.StartWithListen(tlsDir, fakeListen); err != nil {
				t.Fatalf("replacement boot StartWithListen(%q): %v", tc.cfgHost, err)
			}
			defer s2.Shutdown(context.Background())

			mat := s2.TLSMaterial()
			if mat == nil || !mat.RootReplaced {
				t.Fatalf("expected RootReplaced material, got %+v", mat)
			}
			if mat.Unnamed != tc.wantUnnamed {
				t.Fatalf("mat.Unnamed = %q, want %q", mat.Unnamed, tc.wantUnnamed)
			}

			rt := &Runtime{w: Wires{Settings: func() Settings { return Settings{} }}}
			lines := rt.Advice(Settings{TLS: true, Host: tc.cfgHost, Port: tc.boundPort}, mat)
			joined := strings.Join(lines, "\n")

			leaf := parsePEMCertFile(t, mat.LeafCert)
			ca := parsePEMCertFile(t, mat.CACertPath)
			roots := x509.NewCertPool()
			roots.AddCert(ca)

			emitted := httpsURLRe.FindAllString(joined, -1)
			if tc.wantNoHTTPSURL {
				if len(emitted) != 0 {
					t.Fatalf("unexpected https URL(s) %v emitted for unnamed host %q:\n%s", emitted, tc.cfgHost, joined)
				}
			} else {
				if len(emitted) == 0 {
					t.Fatalf("expected emitted URL %q, found none:\n%s", tc.wantURL, joined)
				}
				foundWant := false
				for _, rawURL := range emitted {
					if rawURL == tc.wantURL {
						foundWant = true
					}
				}
				if !foundWant {
					t.Fatalf("emitted URLs %v do not contain %q:\n%s", emitted, tc.wantURL, joined)
				}
			}

			for _, rawURL := range emitted {
				u, err := url.Parse(rawURL)
				if err != nil {
					t.Fatalf("parse emitted URL %q: %v", rawURL, err)
				}
				host := u.Hostname()
				if err := leaf.VerifyHostname(host); err != nil {
					t.Fatalf("emitted URL %q (host %q) fails issued leaf VerifyHostname: %v\nnotice:\n%s", rawURL, host, err, joined)
				}
				if _, err := leaf.Verify(x509.VerifyOptions{
					DNSName:   host,
					Roots:     roots,
					KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
				}); err != nil {
					t.Fatalf("emitted URL %q (host %q) fails chain Verify against replacement root: %v\nnotice:\n%s", rawURL, host, err, joined)
				}
			}
		})
	}
}
