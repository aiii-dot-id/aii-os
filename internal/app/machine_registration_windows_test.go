//go:build windows

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/machine"
)

func TestWindowsMachineLinkPreservesReadErrorAndKnownImageCheck(t *testing.T) {
	setup := func(t *testing.T) (mdir, subkey string, kp *crypto.KeyPair) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("USERPROFILE", home)
		t.Setenv("HOME", home)
		t.Setenv("SUDO_USER", "")
		t.Cleanup(install.AccountHomeForTest(home))

		subkey = fmt.Sprintf(`Software\AII OS app test %d %d\Run`, os.Getpid(), time.Now().UnixNano())
		parent := strings.TrimSuffix(subkey, `\Run`)
		t.Cleanup(install.RunKeyForTest(subkey))
		t.Cleanup(func() {
			_ = registry.DeleteKey(registry.CURRENT_USER, subkey)
			_ = registry.DeleteKey(registry.CURRENT_USER, parent)
		})

		mdir = filepath.Join(home, ".aii", "machine")
		slot := filepath.Join(home, ".aii", "identity-0")
		if err := os.MkdirAll(slot, 0o700); err != nil {
			t.Fatal(err)
		}
		savedDir := accountMachineDir
		accountMachineDir = func() (string, error) { return mdir, nil }
		t.Cleanup(func() { accountMachineDir = savedDir })

		var err error
		kp, err = crypto.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		srvCtx, stopSrv := context.WithCancel(context.Background())
		served := make(chan error, 1)
		go func() {
			served <- machine.NewServer(machine.Options{
				Dir:          mdir,
				StartupSlots: func() ([]string, error) { return []string{slot}, nil },
			}).Serve(srvCtx)
		}()
		t.Cleanup(func() { stopSrv(); <-served })
		t.Chdir(slot)
		return mdir, subkey, kp
	}

	setRun := func(t *testing.T, subkey, val string) {
		t.Helper()
		k, _, err := registry.CreateKey(registry.CURRENT_USER, subkey, registry.SET_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer k.Close()
		if err := k.SetStringValue(install.MachineValue, val); err != nil {
			t.Fatal(err)
		}
	}

	waitView := func(t *testing.T, a *App, pred func(*dashboard.MachineView) bool, desc string) *dashboard.MachineView {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if v := a.machineView(); v != nil && pred(v) {
				return v
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("machineView never satisfied %s: %+v", desc, a.machineView())
		return nil
	}

	t.Run("read error refuses dial and reports read error in remedy", func(t *testing.T) {
		mdir, subkey, kp := setup(t)
		setRun(t, subkey, "malformed-unquoted-entry")
		cfg := defaultConfig()
		a := &App{cfg: cfg, keyPair: kp}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() { cancel(); a.bgWG.Wait() })
		a.startMachineLink(ctx, *cfg)

		v := waitView(t, a, func(v *dashboard.MachineView) bool {
			return v.State == machine.StateDown && strings.Contains(v.Reason, "names no program")
		}, "StateDown with registration read error")
		if !strings.Contains(v.Remedy, "names no program") {
			t.Fatalf("Remedy %q must surface registration read error", v.Remedy)
		}
		slots, err := machine.RecordedSlots(mdir)
		if err != nil {
			t.Fatal(err)
		}
		if len(slots) != 0 {
			t.Fatalf("client linked despite registration read error: %v", slots)
		}
	})

	t.Run("registered mismatched image triggers verifyPipeServer refusal", func(t *testing.T) {
		_, subkey, kp := setup(t)
		otherExe := filepath.Join(t.TempDir(), "aii.exe")
		setRun(t, subkey, `"`+otherExe+`" --machine`)
		cfg := defaultConfig()
		a := &App{cfg: cfg, keyPair: kp}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() { cancel(); a.bgWG.Wait() })
		a.startMachineLink(ctx, *cfg)

		waitView(t, a, func(v *dashboard.MachineView) bool {
			return v.State == machine.StateDown && strings.Contains(v.Reason, "not served by this account's machine service")
		}, "StateDown with verifyPipeServer mismatch refusal")
	})

	t.Run("genuine absence takes unregistered fallback and links", func(t *testing.T) {
		_, _, kp := setup(t)
		cfg := defaultConfig()
		a := &App{cfg: cfg, keyPair: kp}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() { cancel(); a.bgWG.Wait() })
		a.startMachineLink(ctx, *cfg)

		waitView(t, a, func(v *dashboard.MachineView) bool {
			return v.State == machine.StateLinked
		}, "StateLinked on unregistered fallback")
	})
}
