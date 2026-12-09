//go:build !windows

package dashboard

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func maybeRunReplaceCAStub() {}

func assertPOSIXShellReplaceNoticeArgv(t *testing.T, relParts ...string) {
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

	var emittedCmd string
	for _, ln := range strings.Split(logs.String(), "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "aii dashboard-replace-ca ") {
			emittedCmd = trimmed
			break
		}
	}
	if emittedCmd == "" {
		t.Fatalf("startup notice did not emit standalone 'aii dashboard-replace-ca ...' line:\n%s", logs.String())
	}

	stubDir := filepath.Join(tmp, "stub")
	if err := os.MkdirAll(stubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stubScript := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$AII_TEST_ARGV_OUT\"\n"
	if err := os.WriteFile(filepath.Join(stubDir, "aii"), []byte(stubScript), 0o700); err != nil {
		t.Fatal(err)
	}

	outFile := filepath.Join(tmp, "posix.argv")
	cmd := exec.Command("/bin/sh", "-c", emittedCmd)
	cmd.Env = append(os.Environ(),
		"PATH="+stubDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AII_TEST_ARGV_OUT="+outFile,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("/bin/sh -c %q failed: %v\n%s", emittedCmd, err, out)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured POSIX argv: %v", err)
	}
	raw = bytes.TrimSuffix(raw, []byte{0})
	rawParts := bytes.Split(raw, []byte{0})
	got := make([]string, len(rawParts))
	for i, p := range rawParts {
		got[i] = string(p)
	}
	want := []string{"dashboard-replace-ca", "-tls-dir", absDir}
	if len(got) != len(want) {
		t.Fatalf("POSIX sh argv count mismatch:\ngot:  %q\nwant: %q\ncmd:  %s", got, want, emittedCmd)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("POSIX sh argv[%d] = %q, want %q\nfull got:  %q\nfull want: %q\ncmd: %s", i, got[i], want[i], got, want, emittedCmd)
		}
	}
}

func TestLegacyRootReplaceNoticePOSIXShellArgumentCapture(t *testing.T) {
	assertPOSIXShellReplaceNoticeArgv(t, "my slot.v2", "o'neal & $HOME (1)", "tls")
	t.Run("typographic_single_quotes", func(t *testing.T) {
		assertPOSIXShellReplaceNoticeArgv(t, "my slot.v2", "\u2018O\u2019Neal\u2019 & o'neal $HOME (1)", "tls")
	})
}
