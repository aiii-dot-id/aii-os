//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/machine"
)

func winMachineTestRunKey(t *testing.T) string {
	t.Helper()
	subkey := fmt.Sprintf(`Software\AII OS cmd test %d %d\Run`, os.Getpid(), time.Now().UnixNano())
	parent := strings.TrimSuffix(subkey, `\Run`)
	t.Cleanup(install.RunKeyForTest(subkey))
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, subkey)
		_ = registry.DeleteKey(registry.CURRENT_USER, parent)
	})
	return subkey
}

func setWinMachineRunValue(t *testing.T, subkey, val string) {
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

func freshWinMachineFixture(t *testing.T) (home, dir, mdir, runSubkey string, kp *crypto.KeyPair) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	t.Cleanup(install.AccountHomeForTest(home))
	runSubkey = winMachineTestRunKey(t)

	root := filepath.Join(home, install.Dir)
	var err error
	dir, err = install.Create(root, 5)
	if err != nil {
		t.Fatal(err)
	}
	kp, err = crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.SaveKeyPair(kp, filepath.Join(dir, "data", "identity.sec")); err != nil {
		t.Fatal(err)
	}
	mdir = filepath.Join(root, install.MachineDirName)

	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = machine.NewServer(machine.Options{
			Dir:          mdir,
			StartupSlots: func() ([]string, error) { return []string{dir}, nil },
		}).Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-ended
	})

	probeKey, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	probeSlot := t.TempDir()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, err := machine.Register(t.Context(), mdir, probeSlot, probeKey, "", 200*time.Millisecond)
		var ref *machine.Refusal
		if err == nil || errors.As(err, &ref) {
			return home, dir, mdir, runSubkey, kp
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("windows machine service never answered at %s", mdir)
	return "", "", "", "", nil
}

func winSlotRecorded(t *testing.T, mdir, dir string) bool {
	t.Helper()
	slots, err := machine.RecordedSlots(mdir)
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	return slices.Contains(slots, dir) || (real != "" && slices.Contains(slots, real))
}

func TestWindowsMachineCallersPreserveReadErrorAndPropagateKnownImage(t *testing.T) {
	t.Run("recordWithMachine read error never calls machine.Register", func(t *testing.T) {
		_, dir, mdir, subkey, _ := freshWinMachineFixture(t)
		setWinMachineRunValue(t, subkey, "malformed-unquoted-entry")
		var calls int
		saved := machineRegister
		machineRegister = func(ctx context.Context, d, s string, k *crypto.KeyPair, img string, w time.Duration) (string, error) {
			calls++
			return saved(ctx, d, s, k, img, w)
		}
		t.Cleanup(func() { machineRegister = saved })

		var stderr bytes.Buffer
		recordWithMachine("identity-5", dir, &stderr)
		if calls != 0 || winSlotRecorded(t, mdir, dir) {
			t.Fatalf("recordWithMachine reached machine.Register (calls=%d) on read error; stderr=%q", calls, stderr.String())
		}
		if !strings.Contains(stderr.String(), "names no program") {
			t.Fatalf("stderr %q must report the registration read error", stderr.String())
		}
	})

	t.Run("recordWithMachine propagates registered image into verifyPipeServer refusal", func(t *testing.T) {
		_, dir, mdir, subkey, _ := freshWinMachineFixture(t)
		otherExe := filepath.Join(t.TempDir(), "aii.exe")
		setWinMachineRunValue(t, subkey, `"`+otherExe+`" --machine`)

		var stderr bytes.Buffer
		recordWithMachine("identity-5", dir, &stderr)
		if winSlotRecorded(t, mdir, dir) {
			t.Fatalf("recordWithMachine dropped registered image and bypassed verifyPipeServer; stderr=%q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "not served by this account's machine service") {
			t.Fatalf("expected verifyPipeServer refusal naming mismatch, got stderr=%q", stderr.String())
		}
	})

	t.Run("recordWithMachine genuine absence takes unregistered fallback", func(t *testing.T) {
		_, dir, mdir, _, _ := freshWinMachineFixture(t)
		var stderr bytes.Buffer
		recordWithMachine("identity-5", dir, &stderr)
		if !winSlotRecorded(t, mdir, dir) {
			t.Fatalf("unregistered fallback did not record slot; stderr=%q", stderr.String())
		}
	})

	t.Run("forgetWithMachine read error and known-image refusal", func(t *testing.T) {
		_, dir, mdir, subkey, kp := freshWinMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 5*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}

		setWinMachineRunValue(t, subkey, "malformed-unquoted-entry")
		var calls int
		saved := machineForget
		machineForget = func(ctx context.Context, d, s string, k *crypto.KeyPair, img string) error {
			calls++
			return saved(ctx, d, s, k, img)
		}
		t.Cleanup(func() { machineForget = saved })
		var stderr bytes.Buffer
		forgetWithMachine("identity-5", dir, &stderr)
		if calls != 0 || !winSlotRecorded(t, mdir, dir) {
			t.Fatalf("forgetWithMachine reached machine.Forget (calls=%d) on read error; stderr=%q", calls, stderr.String())
		}

		otherExe := filepath.Join(t.TempDir(), "aii.exe")
		setWinMachineRunValue(t, subkey, `"`+otherExe+`" --machine`)
		stderr.Reset()
		forgetWithMachine("identity-5", dir, &stderr)
		if calls != 1 || !winSlotRecorded(t, mdir, dir) || !strings.Contains(stderr.String(), "not served by this account's machine service") {
			t.Fatalf("expected verifyPipeServer refusal on mismatched image, calls=%d stderr=%q", calls, stderr.String())
		}
	})

	t.Run("runMachine store read error and known-image refusal", func(t *testing.T) {
		home, dir, mdir, subkey, kp := freshWinMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 5*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		placed := filepath.Join(home, "moved-plugins")

		setWinMachineRunValue(t, subkey, "malformed-unquoted-entry")
		var calls int
		saved := machinePlace
		machinePlace = func(ctx context.Context, d, s string, k *crypto.KeyPair, img, st string) (machine.PlaceResult, error) {
			calls++
			return saved(ctx, d, s, k, img, st)
		}
		t.Cleanup(func() { machinePlace = saved })
		var stdout, stderr bytes.Buffer
		if code := runMachine([]string{"store", placed, "identity-5"}, &stdout, &stderr); code != 1 || calls != 0 || !strings.Contains(stderr.String(), "names no program") {
			t.Fatalf("read error: code=%d calls=%d stderr=%q", code, calls, stderr.String())
		}

		otherExe := filepath.Join(t.TempDir(), "aii.exe")
		setWinMachineRunValue(t, subkey, `"`+otherExe+`" --machine`)
		stdout.Reset()
		stderr.Reset()
		if code := runMachine([]string{"store", placed, "identity-5"}, &stdout, &stderr); code != 1 || calls != 1 || !strings.Contains(stderr.String(), "not served by this account's machine service") {
			t.Fatalf("known wrong image: code=%d calls=%d stderr=%q", code, calls, stderr.String())
		}
	})
}
