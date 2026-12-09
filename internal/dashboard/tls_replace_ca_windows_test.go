//go:build windows

package dashboard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func isReplaceCAStubInvocation(exePath, marker string) bool {
	return marker == "1" && strings.EqualFold(filepath.Base(exePath), "aii.exe")
}

func maybeRunReplaceCAStub() {
	if marker := os.Getenv("AII_TEST_REPLACE_CA_STUB"); marker == "1" {
		if exe, err := os.Executable(); err == nil && isReplaceCAStubInvocation(exe, marker) {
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
}

func copySelfAsReplaceCAStubExe(t *testing.T, dst string) {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	in, err := os.Open(selfExe)
	if err != nil {
		t.Fatalf("open test binary %s: %v", selfExe, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		t.Fatalf("create stub exe %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy stub exe %s: %v", dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close stub exe %s: %v", dst, err)
	}
}

func envWithPrependedPathWindows(env []string, dir string) []string {
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
			out = append(out, kv[:5]+dir+string(os.PathListSeparator)+kv[5:])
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

func extractNoticeCommandLine(t *testing.T, logged string) string {
	t.Helper()
	for _, ln := range strings.Split(logged, "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "aii dashboard-replace-ca ") {
			return trimmed
		}
	}
	t.Fatalf("startup notice did not emit standalone 'aii dashboard-replace-ca ...' line:\n%s", logged)
	return ""
}

func TestReplaceCAStubMarkerIgnoredByNormalBinary(t *testing.T) {
	if os.Getenv("AII_TEST_REPLACE_CA_STUB") == "1" {
		return
	}
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	if isReplaceCAStubInvocation(selfExe, "1") {
		t.Fatalf("normal test binary %q must not match aii.exe stub guard", selfExe)
	}
	if !isReplaceCAStubInvocation(filepath.Join(t.TempDir(), "aii.exe"), "1") {
		t.Fatal("copied aii.exe with marker=1 must match stub guard")
	}
	if isReplaceCAStubInvocation(filepath.Join(t.TempDir(), "aii.exe"), "") {
		t.Fatal("copied aii.exe without marker must not match stub guard")
	}
	probeOut := filepath.Join(t.TempDir(), "must-not-exist.argv")
	cmd := exec.Command(selfExe, "-test.v", "-test.run=^TestReplaceCAStubMarkerIgnoredByNormalBinary$")
	cmd.Env = append(os.Environ(),
		"AII_TEST_REPLACE_CA_STUB=1",
		"AII_TEST_ARGV_OUT="+probeOut,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child test binary failed with inherited stub marker: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestReplaceCAStubMarkerIgnoredByNormalBinary") {
		t.Fatalf("child test binary did not execute named test:\n%s", out)
	}
	if _, statErr := os.Stat(probeOut); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("normal test binary unexpectedly wrote stub argv file %q (statErr=%v)", probeOut, statErr)
	}
}

func assertWindowsPowerShellReplaceNoticeArgv(t *testing.T, relParts ...string) {
	t.Helper()
	tmp := t.TempDir()
	parts := append([]string{tmp}, relParts...)
	spacedDir := filepath.Join(parts...)
	if err := os.MkdirAll(spacedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	absDir, err := filepath.Abs(spacedDir)
	if err != nil {
		t.Fatal(err)
	}
	seedLegacy022RootAndLoopbackLeaf(t, absDir)

	logs := logsink.CaptureForTest(t)
	s := New("studio.local", 0, &WSHandler{})
	if _, err := s.StartWithListen(absDir, loopbackFakeListen); err != nil {
		t.Fatalf("StartWithListen: %v", err)
	}
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	emittedCmd := extractNoticeCommandLine(t, logs.String())

	stubDir := filepath.Join(tmp, "stub")
	if err := os.MkdirAll(stubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	copySelfAsReplaceCAStubExe(t, filepath.Join(stubDir, "aii.exe"))

	outFile := filepath.Join(tmp, "windows.argv")
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", emittedCmd)
	cmd.Env = append(envWithPrependedPathWindows(os.Environ(), stubDir),
		"AII_TEST_REPLACE_CA_STUB=1",
		"AII_TEST_ARGV_OUT="+outFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("powershell.exe -Command %q failed: %v\n%s", emittedCmd, err, out)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured Windows argv: %v", err)
	}
	rawParts := bytes.Split(raw, []byte{0})
	got := make([]string, len(rawParts))
	for i, p := range rawParts {
		got[i] = string(p)
	}
	want := []string{"dashboard-replace-ca", "-tls-dir", absDir}
	if len(got) != len(want) {
		t.Fatalf("Windows PowerShell argv count mismatch:\ngot:  %q\nwant: %q\ncmd:  %s", got, want, emittedCmd)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Windows PowerShell argv[%d] = %q, want %q\nfull got:  %q\nfull want: %q\ncmd: %s", i, got[i], want[i], got, want, emittedCmd)
		}
	}
}

func TestLegacyRootReplaceNoticeWindowsPowerShellArgumentCapture(t *testing.T) {
	assertWindowsPowerShellReplaceNoticeArgv(t, "my slot.v2", "o'neal & $HOME %TEMP% (1)", "tls")
}

func TestLegacyRootReplaceNoticeWindowsPowerShellTypographicQuotesArgumentCapture(t *testing.T) {
	t.Run("left_and_right_single_quotes", func(t *testing.T) {
		assertWindowsPowerShellReplaceNoticeArgv(t, "my slot.v2", "\u2018O\u2019Neal\u2019 & $HOME %TEMP% (1)", "tls")
	})
	t.Run("all_powershell_single_quote_delimiters", func(t *testing.T) {
		assertWindowsPowerShellReplaceNoticeArgv(t, "my slot.v2", "o'neal \u2018a\u2019 \u201ab\u201b & (1)", "tls")
	})
}
