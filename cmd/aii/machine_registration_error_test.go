//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/machine"
)

func machineRegPath(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", "id.aiii.aii-os.machine.plist")
	}
	return filepath.Join(home, ".config", "systemd", "user", "aii-os-machine.service")
}

func writeBrokenMachineReg(t *testing.T, home string) {
	t.Helper()
	p := machineRegPath(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var body string
	if runtime.GOOS == "darwin" {
		body = `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict></dict></plist>`
	} else {
		body = "[Unit]\nDescription=broken machine unit without ExecStart\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeValidMachineReg(t *testing.T, home, program string) {
	t.Helper()
	p := machineRegPath(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var body string
	if runtime.GOOS == "darwin" {
		body = `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>ProgramArguments</key><array><string>` + program + `</string><string>machine</string></array></dict></plist>`
	} else {
		body = "[Service]\nExecStart=\"" + program + "\" machine\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func removeMachineReg(t *testing.T, home string) {
	t.Helper()
	if err := os.Remove(machineRegPath(home)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func freshMachineFixture(t *testing.T) (home, dir, mdir string, kp *crypto.KeyPair) {
	t.Helper()
	home = managerHome(t)
	root := filepath.Join(home, install.Dir)
	dir, kp = bornSlot(t, root, 5)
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
	link, err := machine.LinkPath(mdir)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(link); err == nil {
			return home, dir, mdir, kp
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("machine service never opened its link at %s", link)
	return "", "", "", nil
}

func slotRecorded(t *testing.T, mdir, dir string) bool {
	t.Helper()
	slots, err := machine.RecordedSlots(mdir)
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	return slices.Contains(slots, dir) || (real != "" && slices.Contains(slots, real))
}

func spyMachineRegister(t *testing.T) (*int, *string) {
	t.Helper()
	var calls int
	var gotImage string
	saved := machineRegister
	machineRegister = func(ctx context.Context, dir, slot string, key *crypto.KeyPair, image string, wait time.Duration) (string, error) {
		calls++
		gotImage = image
		return saved(ctx, dir, slot, key, image, wait)
	}
	t.Cleanup(func() { machineRegister = saved })
	return &calls, &gotImage
}

func spyMachineForget(t *testing.T) (*int, *string) {
	t.Helper()
	var calls int
	var gotImage string
	saved := machineForget
	machineForget = func(ctx context.Context, dir, slot string, key *crypto.KeyPair, image string) error {
		calls++
		gotImage = image
		return saved(ctx, dir, slot, key, image)
	}
	t.Cleanup(func() { machineForget = saved })
	return &calls, &gotImage
}

func spyMachinePlace(t *testing.T) (*int, *string) {
	t.Helper()
	var calls int
	var gotImage string
	saved := machinePlace
	machinePlace = func(ctx context.Context, dir, slot string, key *crypto.KeyPair, image, store string) (machine.PlaceResult, error) {
		calls++
		gotImage = image
		return saved(ctx, dir, slot, key, image, store)
	}
	t.Cleanup(func() { machinePlace = saved })
	return &calls, &gotImage
}

func TestRecordWithMachineRefusesRegistrationReadError(t *testing.T) {
	t.Run("read error never reaches machine.Register", func(t *testing.T) {
		home, dir, mdir, _ := freshMachineFixture(t)
		calls, _ := spyMachineRegister(t)
		writeBrokenMachineReg(t, home)
		var stderr bytes.Buffer
		recordWithMachine("identity-5", dir, &stderr)
		if *calls != 0 || slotRecorded(t, mdir, dir) {
			t.Fatalf("recordWithMachine reached machine.Register (calls=%d) despite registration read error; stderr=%q", *calls, stderr.String())
		}
		if !strings.Contains(stderr.String(), "names no program") {
			t.Fatalf("stderr %q must report the registration read error", stderr.String())
		}
	})

	t.Run("intentional unregistered fallback reaches machine.Register with empty image", func(t *testing.T) {
		home, dir, mdir, _ := freshMachineFixture(t)
		calls, gotImage := spyMachineRegister(t)
		removeMachineReg(t, home)
		var stderr bytes.Buffer
		recordWithMachine("identity-5", dir, &stderr)
		if *calls != 1 || *gotImage != "" {
			t.Fatalf("unregistered fallback calls=%d image=%q, want 1 and \"\"", *calls, *gotImage)
		}
		if !slotRecorded(t, mdir, dir) {
			t.Fatalf("unregistered fallback did not record slot; stderr=%q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "recorded identity-5") {
			t.Fatalf("expected recorded note, got stderr=%q", stderr.String())
		}
	})

	t.Run("valid registered image propagates image and records on fresh service", func(t *testing.T) {
		home, dir, mdir, _ := freshMachineFixture(t)
		calls, gotImage := spyMachineRegister(t)
		writeValidMachineReg(t, home, "/opt/aii/aii")
		if slotRecorded(t, mdir, dir) {
			t.Fatal("fixture invariant broken: fresh server already had slot recorded")
		}
		var stderr bytes.Buffer
		recordWithMachine("identity-5", dir, &stderr)
		if *calls != 1 || *gotImage != "/opt/aii/aii" {
			t.Fatalf("valid registration calls=%d image=%q, want 1 and \"/opt/aii/aii\"", *calls, *gotImage)
		}
		if !slotRecorded(t, mdir, dir) {
			t.Fatalf("valid registration did not record slot; stderr=%q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "recorded identity-5") {
			t.Fatalf("expected recorded note, got stderr=%q", stderr.String())
		}
	})
}

func TestForgetWithMachineRefusesRegistrationReadError(t *testing.T) {
	t.Run("read error never reaches machine.Forget", func(t *testing.T) {
		home, dir, mdir, kp := freshMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 10*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		calls, _ := spyMachineForget(t)
		writeBrokenMachineReg(t, home)
		var stderr bytes.Buffer
		forgetWithMachine("identity-5", dir, &stderr)
		if *calls != 0 || !slotRecorded(t, mdir, dir) {
			t.Fatalf("forgetWithMachine reached machine.Forget (calls=%d) despite registration read error; stderr=%q", *calls, stderr.String())
		}
		if !strings.Contains(stderr.String(), "names no program") {
			t.Fatalf("stderr %q must report the registration read error", stderr.String())
		}
	})

	t.Run("intentional unregistered fallback reaches machine.Forget with empty image", func(t *testing.T) {
		home, dir, mdir, kp := freshMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 10*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		calls, gotImage := spyMachineForget(t)
		removeMachineReg(t, home)
		var stderr bytes.Buffer
		forgetWithMachine("identity-5", dir, &stderr)
		if *calls != 1 || *gotImage != "" {
			t.Fatalf("unregistered fallback calls=%d image=%q, want 1 and \"\"", *calls, *gotImage)
		}
		if slotRecorded(t, mdir, dir) {
			t.Fatalf("unregistered fallback did not forget slot; stderr=%q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "let go of identity-5") {
			t.Fatalf("expected let-go note, got stderr=%q", stderr.String())
		}
	})

	t.Run("valid registered image propagates image to machine.Forget", func(t *testing.T) {
		home, dir, mdir, kp := freshMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 10*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		calls, gotImage := spyMachineForget(t)
		writeValidMachineReg(t, home, "/opt/aii/aii")
		var stderr bytes.Buffer
		forgetWithMachine("identity-5", dir, &stderr)
		if *calls != 1 || *gotImage != "/opt/aii/aii" {
			t.Fatalf("valid registration calls=%d image=%q, want 1 and \"/opt/aii/aii\"", *calls, *gotImage)
		}
		if slotRecorded(t, mdir, dir) {
			t.Fatalf("valid registration did not forget slot; stderr=%q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "let go of identity-5") {
			t.Fatalf("expected let-go note, got stderr=%q", stderr.String())
		}
	})
}

func TestMachineStoreRefusesRegistrationReadError(t *testing.T) {
	t.Run("read error refuses before machine.Place", func(t *testing.T) {
		home, dir, mdir, kp := freshMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 10*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		calls, _ := spyMachinePlace(t)
		placed := filepath.Join(home, "moved-plugins")
		writeBrokenMachineReg(t, home)
		var stdout, stderr bytes.Buffer
		code := runMachine([]string{"store", placed, "identity-5"}, &stdout, &stderr)
		if code != 1 || *calls != 0 {
			t.Fatalf("expected exit 1 and 0 calls on registration read error, got code=%d calls=%d; stdout=%q stderr=%q", code, *calls, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "names no program") {
			t.Fatalf("stderr %q must report the registration read error", stderr.String())
		}
		places, err := machine.StorePlaces(mdir)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(places, placed) {
			t.Fatalf("store was placed at %s despite registration read error: %v", placed, places)
		}
	})

	t.Run("intentional unregistered fallback reaches machine.Place with empty image", func(t *testing.T) {
		home, dir, mdir, kp := freshMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 10*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		calls, gotImage := spyMachinePlace(t)
		placed := filepath.Join(home, "moved-plugins")
		removeMachineReg(t, home)
		var stdout, stderr bytes.Buffer
		code := runMachine([]string{"store", placed, "identity-5"}, &stdout, &stderr)
		if code != 0 || *calls != 1 || *gotImage != "" {
			t.Fatalf("unregistered fallback code=%d calls=%d image=%q, want 0, 1, \"\"; stderr=%q", code, *calls, *gotImage, stderr.String())
		}
		places, err := machine.StorePlaces(mdir)
		if err != nil {
			t.Fatal(err)
		}
		realPlaced, _ := filepath.EvalSymlinks(placed)
		if !slices.Contains(places, placed) && (realPlaced == "" || !slices.Contains(places, realPlaced)) {
			t.Fatalf("expected store %s in places %v", placed, places)
		}
	})

	t.Run("valid registered image propagates image to machine.Place", func(t *testing.T) {
		home, dir, mdir, kp := freshMachineFixture(t)
		if _, err := machine.Register(t.Context(), mdir, dir, kp, "", 10*time.Second); err != nil {
			t.Fatalf("seed register: %v", err)
		}
		calls, gotImage := spyMachinePlace(t)
		placed := filepath.Join(home, "moved-plugins")
		writeValidMachineReg(t, home, "/opt/aii/aii")
		var stdout, stderr bytes.Buffer
		code := runMachine([]string{"store", placed, "identity-5"}, &stdout, &stderr)
		if code != 0 || *calls != 1 || *gotImage != "/opt/aii/aii" {
			t.Fatalf("valid registration code=%d calls=%d image=%q, want 0, 1, \"/opt/aii/aii\"; stderr=%q", code, *calls, *gotImage, stderr.String())
		}
		places, err := machine.StorePlaces(mdir)
		if err != nil {
			t.Fatal(err)
		}
		realPlaced, _ := filepath.EvalSymlinks(placed)
		if !slices.Contains(places, placed) && (realPlaced == "" || !slices.Contains(places, realPlaced)) {
			t.Fatalf("expected store %s in places %v", placed, places)
		}
	})
}
