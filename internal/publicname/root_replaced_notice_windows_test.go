//go:build windows

package publicname

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func isCertutilStubInvocation(exePath, marker string) bool {
	return marker == "1" && strings.EqualFold(filepath.Base(exePath), "certutil.exe")
}

func TestMain(m *testing.M) {
	if marker := os.Getenv("AII_TEST_CERTUTIL_STUB"); marker == "1" {
		if exe, err := os.Executable(); err == nil && isCertutilStubInvocation(exe, marker) {
			out := os.Getenv("AII_TEST_ARGV_OUT")
			if out == "" {
				os.Exit(2)
			}
			if err := os.WriteFile(out, []byte(strings.Join(os.Args[1:], "\x00")), 0o600); err != nil {
				os.Exit(3)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func copySelfAsStubExe(t *testing.T, dst string) {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve running test binary: %v", err)
	}
	in, err := os.Open(selfExe)
	if err != nil {
		t.Fatalf("open test binary %q: %v", selfExe, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		t.Fatalf("create stub %q: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy stub %q: %v", dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close stub %q: %v", dst, err)
	}
}

func envWithPrependedPath(base []string, dir string) []string {
	out := make([]string, 0, len(base)+1)
	found := false
	for _, kv := range base {
		if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
			out = append(out, kv[:5]+dir+";"+kv[5:])
			found = true
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}

func TestCertutilStubMarkerIgnoredByNormalBinary(t *testing.T) {
	if os.Getenv("AII_TEST_CERTUTIL_STUB") == "1" {
		t.Log("normal test binary executed test body despite inherited AII_TEST_CERTUTIL_STUB=1")
		return
	}
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	if isCertutilStubInvocation(selfExe, "1") {
		t.Fatalf("normal test binary %q must not match certutil.exe stub guard", selfExe)
	}
	if !isCertutilStubInvocation(filepath.Join(t.TempDir(), "certutil.exe"), "1") {
		t.Fatalf("copied certutil.exe with marker=1 must match stub guard")
	}
	if isCertutilStubInvocation(filepath.Join(t.TempDir(), "certutil.exe"), "") {
		t.Fatalf("copied certutil.exe without marker must not match stub guard")
	}
	probeOut := filepath.Join(t.TempDir(), "must-not-exist.argv")
	cmd := exec.Command(selfExe, "-test.v", "-test.run=^TestCertutilStubMarkerIgnoredByNormalBinary$")
	cmd.Env = append(os.Environ(),
		"AII_TEST_CERTUTIL_STUB=1",
		"AII_TEST_ARGV_OUT="+probeOut,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child test binary failed with inherited stub marker: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestCertutilStubMarkerIgnoredByNormalBinary") {
		t.Fatalf("child test binary did not execute named test:\n%s", out)
	}
	if _, statErr := os.Stat(probeOut); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("normal test binary unexpectedly wrote stub argv file %q (statErr=%v)", probeOut, statErr)
	}
}

func TestDashboardAdviceWindowsPowerShellArgumentCapture(t *testing.T) {
	tmp := t.TempDir()
	spacedDir := filepath.Join(tmp, "my slot.v2", "o'neal & $HOME %TEMP% (1)", "tls")
	mat := startAndGetMaterial(t, "127.0.0.1", spacedDir)

	lines := (&Runtime{w: Wires{Settings: func() Settings { return Settings{} }}}).Advice(Settings{TLS: true, Host: "127.0.0.1", Port: 0}, mat)
	if len(lines) != 5 {
		t.Fatalf("expected 5 advice lines, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	const winPrefix = "  Windows (PowerShell, as administrator): "
	if !strings.HasPrefix(lines[4], winPrefix) {
		t.Fatalf("Windows line did not name administrator PowerShell:\n%s", lines[4])
	}
	winCmd := strings.TrimPrefix(lines[4], winPrefix)

	stubDir := filepath.Join(tmp, "stub")
	if err := os.MkdirAll(stubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stubExe := filepath.Join(stubDir, "certutil.exe")
	copySelfAsStubExe(t, stubExe)

	outFile := filepath.Join(tmp, "windows.argv")
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", winCmd)
	cmd.Env = append(envWithPrependedPath(os.Environ(), stubDir),
		"AII_TEST_CERTUTIL_STUB=1",
		"AII_TEST_ARGV_OUT="+outFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("powershell.exe -Command %q failed: %v\n%s", winCmd, err, out)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured Windows argv: %v", err)
	}
	parts := bytes.Split(raw, []byte{0})
	got := make([]string, len(parts))
	for i, p := range parts {
		got[i] = string(p)
	}
	want := []string{"-addstore", "-f", "Root", mat.CACertPath}
	if len(got) != len(want) {
		t.Fatalf("Windows PowerShell argv count mismatch:\ngot:  %q\nwant: %q\ncmd:  %s", got, want, winCmd)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Windows PowerShell argv[%d] = %q, want %q\nfull got:  %q\nfull want: %q", i, got[i], want[i], got, want)
		}
	}
	t.Logf("verified Windows PowerShell argv capture via zero-Go stub: %q", got)
}
