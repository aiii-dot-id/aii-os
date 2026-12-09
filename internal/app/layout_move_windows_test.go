//go:build windows

package app

import (
	"context"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const keptInLowWords = "a file the host keeps lies directly in a folder your shell may write"

func TestOnWindowsAnOldLayoutHomesShellIsRefusedAndRunsOnceItsStartMovesIt(t *testing.T) {
	home := bornHome(t)
	layOldLayout(t, home)
	shell := func(a *App) (out, refusal string) {
		t.Helper()
		res, err := a.toolReg.Execute(context.Background(), "shell", map[string]any{"command": "Write-Output ran"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Error, "needs an interactive Windows session") {
			t.Skip("the shell's wall runs only in an interactive session: run this through the scheduled task with an Interactive logon")
		}
		return res.Output, res.Error
	}

	t.Chdir(home)
	cfg, err := LoadConfig(install.ConfigPathIn(""))
	if err != nil {
		t.Fatal(err)
	}
	before := New(cfg)
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		t.Fatal(err)
	}
	before.ring5Content = ring5
	_ = store.SeedForTest(cfg.Identity.DBPath)
	if err := before.StartEmbedded(); err != nil {
		stopApp(t, before)
		t.Fatal(err)
	}
	out, refusal := shell(before)
	stopApp(t, before)
	if !strings.Contains(refusal, keptInLowWords) || strings.Contains(out, "ran") {
		t.Fatalf("the old layout's shell call was not refused at the home (%q): %q", refusal, out)
	}

	after := startChosenByLayout(t, home)
	if out, refusal := shell(after); !strings.Contains(out, "ran") || refusal != "" {
		t.Fatalf("after the move the shell call did not run: %q (%q)", out, refusal)
	}
}
