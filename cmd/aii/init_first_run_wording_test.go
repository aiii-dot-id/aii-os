package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestInitFirstRunWordingFollowsA1Contract(t *testing.T) {
	home := tempHome(t)
	var out strings.Builder
	if code := runInit([]string{"--no-start"}, &out, io.Discard); code != 0 {
		t.Fatalf("aii init --no-start exited %d", code)
	}
	got := out.String()
	slot := filepath.Join(home, install.Dir, install.SlotName(0))
	exe, err := os.Executable()
	if err != nil || exe == "" {
		t.Fatalf("os.Executable: %v", err)
	}
	sh := install.POSIX
	if runtime.GOOS == "windows" {
		sh = install.PowerShell
	}
	wantLink, _ := sh.Command(exe, "dashboard-link", "-dir", slot)
	wantTok, _ := sh.Command(exe, "dashboard-token", "-dir", slot)
	for _, want := range []string{
		wantLink,
		wantTok,
		"one-time sign-in link",
		"Access code",
		"ssh -L ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("aii init output missing %q:\n%s", want, got)
		}
	}
	for _, forbid := range []string{
		"Open http://127.0.0.1:",
		"/auth/link#",
		"sign-in code",
		"sign-in key",
	} {
		if strings.Contains(got, forbid) {
			t.Errorf("aii init output contains forbidden text %q:\n%s", forbid, got)
		}
	}
}
