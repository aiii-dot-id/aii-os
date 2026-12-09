//go:build windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

func startJourneyBrowser(t *testing.T, cmd *exec.Cmd) (<-chan struct{}, func() bool, func() error, error) {
	t.Helper()
	j, err := browsertest.StartWindowsJob(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	return j.Exited(), j.Running, j.Stop, nil
}

func journeyBrowserEnv(t *testing.T, profile string) []string {
	t.Helper()
	home := filepath.Join(profile, "home")
	if err := browsertest.PrepareWindowsHome(home); err != nil {
		t.Fatalf("prepare isolated Windows browser home: %v", err)
	}
	return browsertest.ReplaceEnvCaseInsensitive(os.Environ(), browsertest.WindowsHomeEnv(home))
}
