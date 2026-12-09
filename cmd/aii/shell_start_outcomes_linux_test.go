//go:build linux && !android

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func shellDiagnosisBefore(t *testing.T, stdout, stderr, at string) {
	t.Helper()
	d := strings.Index(stderr, "init: shell startup check: ")
	a := strings.LastIndex(stderr, at)
	if d < 0 || a < 0 || d > a || !strings.Contains(stderr[d:a], "nsenter") {
		t.Fatalf("the shell diagnosis is not said before %q:\n%s", at, stderr)
	}
	for _, stream := range []string{stdout, stderr} {
		if strings.Contains(stream, shellOffWords) || strings.Contains(stream, "The identity runs") {
			t.Fatalf("a start that failed is told the identity runs:\nstdout %s\nstderr %s", stdout, stderr)
		}
	}
}

func TestInitKeepsARegistrationFailureWhenTheShellCannotStart(t *testing.T) {
	managerHome(t)
	t.Cleanup(tools.ShellWallAsAccountForTest())
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "systemctl"), []byte("#!/bin/sh\necho refused >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if rc := runInit(nil, &stdout, &stderr); rc != 1 {
		t.Fatalf("init exit %d, want 1: %s", rc, stderr.String())
	}
	root, _ := install.Root()
	slot := install.SlotName(0)
	last := fmt.Sprintf("\nThe slot is ready. Start it with:\n  %s\n", install.StartCommand(slot, filepath.Join(root, slot)))
	if !strings.HasSuffix(stderr.String(), last) || strings.Contains(stdout.String(), "Started") {
		t.Fatalf("the registration failure's recovery line is not last:\nstdout %s\nstderr %s", stdout.String(), stderr.String())
	}
	shellDiagnosisBefore(t, stdout.String(), stderr.String(), "init: enable ")
}

func TestInitKeepsAnUnservedStartWhenTheShellCannotStart(t *testing.T) {
	r := newStartRig(t, "idle")
	t.Cleanup(tools.ShellWallAsAccountForTest())
	port := freePort(t)
	startFrom(port)
	servingWait = func(string) time.Duration { return time.Second }
	var stdout, stderr bytes.Buffer
	code := runInit(nil, &stdout, &stderr)
	want := fmt.Sprintf("init: the service manager started %sidentity-0, but this identity did not answer on port %d within 1s.\nIts log is %s. Once what it names is mended, start it again with:\n  aii register identity-0\n",
		install.Unit, port, filepath.Join(r.slot(0), "log", "aii.log"))
	if code != install.ExitNotServing || strings.Contains(stdout.String(), "Started") || !strings.HasSuffix(stderr.String(), want) {
		t.Fatalf("an unserved start: exit %d\nstdout %s\nstderr %s", code, stdout.String(), stderr.String())
	}
	shellDiagnosisBefore(t, stdout.String(), stderr.String(), "init: the service manager started ")
}
