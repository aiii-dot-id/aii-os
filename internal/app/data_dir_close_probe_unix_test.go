//go:build !windows

package app

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type readOutcome struct {
	kind   string
	bytes  []byte
	detail string
}

func readAs(path string, cred *syscall.Credential) readOutcome {
	cmd := catCommand(path)
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	return classifyRead(cmd.Run(), stdout.Bytes(), stderr.String())
}

func catCommand(path string) *exec.Cmd {
	cmd := exec.Command("/bin/cat", path)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd
}

func TestTheSecondAccountProbeAsksCatInThePlainLocale(t *testing.T) {
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	t.Setenv("LANG", "fr_FR.UTF-8")
	last := ""
	for _, kv := range catCommand("anything").Env {
		if strings.HasPrefix(kv, "LC_ALL=") {
			last = kv
		}
	}
	if last != "LC_ALL=C" {
		t.Fatalf("cat is asked under %q; want LC_ALL=C, since its words for a refusal are read in English", last)
	}
}

func classifyRead(err error, stdout []byte, stderr string) readOutcome {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return readOutcome{kind: "read", bytes: stdout}
	case errors.As(err, &exit) && strings.Contains(stderr, "Permission denied"):
		return readOutcome{kind: "denied", detail: stderr}
	default:
		return readOutcome{kind: "probe failure", detail: err.Error() + ": " + stderr}
	}
}

func TestTheSecondAccountProbeTellsARefusalFromAFailedProbe(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file closed to everyone")
	}
	dir := t.TempDir()
	readable, closed := filepath.Join(dir, "readable"), filepath.Join(dir, "closed")
	for _, p := range []string{readable, closed} {
		if err := os.WriteFile(p, []byte("SENTINEL"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	if o := readAs(readable, nil); o.kind != "read" || string(o.bytes) != "SENTINEL" {
		t.Fatalf("a readable file: %+v; want read SENTINEL", o)
	}
	if o := readAs(closed, nil); o.kind != "denied" {
		t.Fatalf("a file closed to everyone: %+v; want denied", o)
	}
	if o := readAs(filepath.Join(dir, "missing"), nil); o.kind != "probe failure" {
		t.Fatalf("A MISSING FILE WAS CLASSIFIED %q; want a failed probe, never denied: %+v", o.kind, o)
	}
}
