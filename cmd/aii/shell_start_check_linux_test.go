//go:build linux && !android

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestInitRegistersTheSlotWhenTheShellCannotStart(t *testing.T) {
	r := newStartRig(t, "serve")
	t.Cleanup(tools.ShellWallAsAccountForTest())
	port := freePort(t)
	startFrom(port)
	var stdout, stderr bytes.Buffer
	if rc := runInit(nil, &stdout, &stderr); rc != 0 {
		t.Fatalf("init exit %d, want 0: %s", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Started "+install.Unit+"identity-0") {
		t.Fatalf("the slot was not started:\n%s", stdout.String())
	}
	calls, err := os.ReadFile(filepath.Join(r.state, "calls"))
	if err != nil || !strings.Contains(string(calls), "enable --now "+install.Unit+"identity-0") {
		t.Fatalf("the slot was not registered (%v): %s", err, calls)
	}
	lines := strings.Split(strings.TrimRight(stderr.String(), "\n"), "\n")
	at := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "init: shell startup check: ") {
			at = i
		}
	}
	if at < 0 || !strings.Contains(lines[at], "nsenter") || at != len(lines)-2 ||
		lines[len(lines)-1] != "The identity runs without its shell until this is fixed. Once it is, the shell works, and init does not need to run again." {
		t.Fatalf("the diagnosis and its remedy are not init's last lines:\n%s", stderr.String())
	}
	slot := r.slot(0)
	stderr.Reset()
	if rc, handled := dispatch([]string{"_check-shell-wall", slot}, &stdout, &stderr); !handled || rc != 1 || !strings.Contains(stderr.String(), "nsenter") {
		t.Fatalf("service-context check handled=%v rc=%d: %s", handled, rc, stderr.String())
	}
}

func TestShellStartupUsesTheSlotsDisabledTools(t *testing.T) {
	t.Cleanup(tools.ShellWallAsAccountForTest())
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct {
		name   string
		config string
		skip   bool
	}{
		{"legacy", `{"tools":{"disabled":["bash"]}}`, true},
		{"current", `{"tools":{"disabled":["shell"]}}`, true},
		{"enabled", `{"tools":{"disabled":[]}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slot := t.TempDir()
			file := install.ConfigPathIn(slot)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			err := checkSlotShell(slot)
			if tc.skip && err != nil {
				t.Fatalf("disabled shell triggered startup probe: %v", err)
			}
			if !tc.skip && (err == nil || !strings.Contains(err.Error(), "nsenter")) {
				t.Fatalf("enabled shell missing launcher: %v", err)
			}
		})
	}
}
