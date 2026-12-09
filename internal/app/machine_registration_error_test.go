//go:build (linux && !android) || (darwin && !ios)

package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/machine"
)

func appTestMachineRegPath(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", "id.aiii.aii-os.machine.plist")
	}
	return filepath.Join(home, ".config", "systemd", "user", "aii-os-machine.service")
}

func appTestWriteBrokenReg(t *testing.T, home string) {
	t.Helper()
	p := appTestMachineRegPath(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[Unit]\nDescription=broken machine unit without ExecStart\n"
	if runtime.GOOS == "darwin" {
		body = `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict></dict></plist>`
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appTestWriteValidReg(t *testing.T, home, program string) {
	t.Helper()
	p := appTestMachineRegPath(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[Service]\nExecStart=\"" + program + "\" machine\n"
	if runtime.GOOS == "darwin" {
		body = `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>ProgramArguments</key><array><string>` + program + `</string><string>machine</string></array></dict></plist>`
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMachineLinkRefusesRegistrationReadErrorAndDistinguishesUnregistered(t *testing.T) {
	setup := func(t *testing.T) (home, mdir, slot string, kp *crypto.KeyPair, stopSrv func()) {
		t.Helper()
		home, err := os.MkdirTemp("/tmp", "aiir")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(home) })
		if r, err := filepath.EvalSymlinks(home); err == nil {
			home = r
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("SUDO_USER", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Cleanup(install.AccountHomeForTest(home))
		if runtime.GOOS == "linux" {
			rt := filepath.Join(home, "run")
			if err := os.Mkdir(rt, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_RUNTIME_DIR", rt)
		}
		mdir = filepath.Join(home, ".aii", "machine")
		slot = filepath.Join(home, ".aii", "identity-0")
		if err := os.MkdirAll(slot, 0o700); err != nil {
			t.Fatal(err)
		}
		savedDir := accountMachineDir
		accountMachineDir = func() (string, error) { return mdir, nil }
		t.Cleanup(func() { accountMachineDir = savedDir })

		kp, err = crypto.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		srvCtx, cancelSrv := context.WithCancel(context.Background())
		served := make(chan error, 1)
		go func() {
			served <- machine.NewServer(machine.Options{
				Dir:          mdir,
				StartupSlots: func() ([]string, error) { return []string{slot}, nil },
			}).Serve(srvCtx)
		}()
		stopped := false
		stopSrv = func() {
			if !stopped {
				stopped = true
				cancelSrv()
				<-served
			}
		}
		t.Cleanup(stopSrv)
		link, err := machine.LinkPath(mdir)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(link); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Chdir(slot)
		return home, mdir, slot, kp, stopSrv
	}

	waitView := func(t *testing.T, a *App, pred func(*dashboard.MachineView) bool, desc string) *dashboard.MachineView {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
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
		home, mdir, _, kp, _ := setup(t)
		appTestWriteBrokenReg(t, home)

		cfg := defaultConfig()
		a := &App{cfg: cfg, keyPair: kp}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() {
			cancel()
			a.bgWG.Wait()
		})
		a.startMachineLink(ctx, *cfg)

		v := waitView(t, a, func(v *dashboard.MachineView) bool {
			return v.State == machine.StateDown && v.Reason != ""
		}, "StateDown with registration read error")
		if !strings.Contains(v.Reason, "names no program") {
			t.Fatalf("StateDown Reason %q must preserve registration read error", v.Reason)
		}
		if strings.Contains(v.Remedy, "not registered on this account") {
			t.Fatalf("Remedy %q must not falsely report unregistered when registration read failed", v.Remedy)
		}
		if !strings.Contains(v.Remedy, "names no program") {
			t.Fatalf("Remedy %q must surface the registration read error", v.Remedy)
		}
		slots, err := machine.RecordedSlots(mdir)
		if err != nil {
			t.Fatal(err)
		}
		if len(slots) != 0 {
			t.Fatalf("client linked and recorded slots %v despite registration read error", slots)
		}
	})

	t.Run("intentional unregistered fallback links and reports unregistered remedy when down", func(t *testing.T) {
		_, _, _, kp, stopSrv := setup(t)
		cfg := defaultConfig()
		a := &App{cfg: cfg, keyPair: kp}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() {
			cancel()
			a.bgWG.Wait()
		})
		a.startMachineLink(ctx, *cfg)

		waitView(t, a, func(v *dashboard.MachineView) bool {
			return v.State == machine.StateLinked
		}, "StateLinked on unregistered fallback")
		stopSrv()
		if got := a.machineRemedy(); !strings.Contains(got, "not registered on this account") {
			t.Fatalf("unregistered remedy %q must say it is not registered on this account", got)
		}
	})

	t.Run("valid registered image links and reports service manager remedy when down", func(t *testing.T) {
		home, _, _, kp, stopSrv := setup(t)
		appTestWriteValidReg(t, home, "/opt/aii/aii")
		cfg := defaultConfig()
		a := &App{cfg: cfg, keyPair: kp}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() {
			cancel()
			a.bgWG.Wait()
		})
		a.startMachineLink(ctx, *cfg)

		waitView(t, a, func(v *dashboard.MachineView) bool {
			return v.State == machine.StateLinked
		}, "StateLinked on valid registration")
		stopSrv()
		if got := a.machineRemedy(); !strings.Contains(got, "its service manager restarts it") {
			t.Fatalf("registered remedy %q must name the service manager", got)
		}
	})
}
