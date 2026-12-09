//go:build windows

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/filelock"
	"golang.org/x/sys/windows"
)

func lockFileExclusively(t *testing.T, path string) func() {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatalf("lock %s exclusively: %v", path, err)
	}
	closed := false
	release := func() {
		if !closed {
			closed = true
			_ = windows.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}

func assertNoSetupTempFiles(t *testing.T, dest string) {
	t.Helper()
	entries, err := os.ReadDir(dest)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".aii-setup-new-") || strings.HasPrefix(e.Name(), ".aii-setup-old-") {
			t.Fatalf("leftover installer temp file in %s: %s", dest, e.Name())
		}
	}
}

func TestInstallPayloadRollsBackEarlierFileWhenLaterWriteIsRefused(t *testing.T) {
	dest := t.TempDir()
	v1Launcher := []byte("v1-launcher-bytes")
	v1License := []byte("v1-license-bytes")
	v1CLI := []byte("v1-cli-bytes")

	for name, data := range map[string][]byte{
		"AII OS.exe": v1Launcher,
		"LICENSE":    v1License,
		"aii.exe":    v1CLI,
	} {
		if err := os.WriteFile(filepath.Join(dest, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cliPath := filepath.Join(dest, "aii.exe")
	release := lockFileExclusively(t, cliPath)

	v2FS := fstest.MapFS{
		"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher-bytes")},
		"payload/LICENSE":    &fstest.MapFile{Data: []byte("v2-license-bytes")},
		"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli-bytes")},
		"payload/README.md":  &fstest.MapFile{Data: []byte("ignored-readme")},
	}

	err := installPayload(dest, v2FS)
	release()

	if err == nil {
		t.Fatal("expected installPayload to fail on locked aii.exe")
	}
	if !strings.Contains(err.Error(), cliPath) {
		t.Fatalf("error %q must name the refused destination %q", err.Error(), cliPath)
	}
	for name, want := range map[string][]byte{
		"AII OS.exe": v1Launcher,
		"LICENSE":    v1License,
		"aii.exe":    v1CLI,
	} {
		got, rerr := os.ReadFile(filepath.Join(dest, name))
		if rerr != nil {
			t.Fatalf("read %s after refused install: %v", name, rerr)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("partial replacement detected: %s = %q, want original %q", name, got, want)
		}
	}
	assertNoSetupTempFiles(t, dest)
}

func TestInstallPayloadRemovesNewlyAddedEarlierFileOnLaterWriteRefusal(t *testing.T) {
	dest := t.TempDir()
	v1CLI := []byte("v1-cli-bytes")
	cliPath := filepath.Join(dest, "aii.exe")
	if err := os.WriteFile(cliPath, v1CLI, 0o644); err != nil {
		t.Fatal(err)
	}
	release := lockFileExclusively(t, cliPath)

	v2FS := fstest.MapFS{
		"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher-new")},
		"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli-bytes")},
	}
	err := installPayload(dest, v2FS)
	release()

	if err == nil || !strings.Contains(err.Error(), cliPath) {
		t.Fatalf("expected error naming %q, got %v", cliPath, err)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "AII OS.exe")); !os.IsNotExist(statErr) {
		t.Fatalf("newly added AII OS.exe must be removed on rollback, stat err = %v", statErr)
	}
	got, rerr := os.ReadFile(cliPath)
	if rerr != nil || !bytes.Equal(got, v1CLI) {
		t.Fatalf("aii.exe = (%q, %v), want (%q, nil)", got, rerr, v1CLI)
	}
	assertNoSetupTempFiles(t, dest)
}

func TestInstallPayloadRefusesEmptyPayloadWithoutTouchingExistingFiles(t *testing.T) {
	dest := t.TempDir()
	v1License := []byte("v1-license-bytes")
	licPath := filepath.Join(dest, "LICENSE")
	if err := os.WriteFile(licPath, v1License, 0o644); err != nil {
		t.Fatal(err)
	}
	noExeFS := fstest.MapFS{
		"payload/LICENSE":   &fstest.MapFile{Data: []byte("v2-license-should-not-write")},
		"payload/README.md": &fstest.MapFile{Data: []byte("readme")},
	}
	err := installPayload(dest, noExeFS)
	if err == nil || !strings.Contains(err.Error(), "carries no program") {
		t.Fatalf("expected empty-payload refusal, got %v", err)
	}
	got, rerr := os.ReadFile(licPath)
	if rerr != nil || !bytes.Equal(got, v1License) {
		t.Fatalf("LICENSE was overwritten before payload check: got (%q, %v), want (%q, nil)", got, rerr, v1License)
	}
	assertNoSetupTempFiles(t, dest)
}

func TestInstallPayloadWithMidSwapRefusalRollbackFailureAndHappyPath(t *testing.T) {
	t.Run("mid-swap staged->target refusal restores both earlier and current originals", func(t *testing.T) {
		dest := t.TempDir()
		v1Launcher := []byte("v1-launcher")
		v1CLI := []byte("v1-cli")
		if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), v1Launcher, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "aii.exe"), v1CLI, 0o644); err != nil {
			t.Fatal(err)
		}
		v2FS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli")},
		}
		refuseErr := errors.New("injected sharing violation on staged->aii.exe")
		cliPath := filepath.Join(dest, "aii.exe")
		err := installPayloadWith(dest, v2FS, func(oldpath, newpath string) error {
			if newpath == cliPath && strings.Contains(filepath.Base(oldpath), ".aii-setup-new-") {
				return refuseErr
			}
			return os.Rename(oldpath, newpath)
		})
		if !errors.Is(err, refuseErr) || !strings.Contains(err.Error(), cliPath) {
			t.Fatalf("expected error wrapping %v and naming %q, got %v", refuseErr, cliPath, err)
		}
		for name, want := range map[string][]byte{"AII OS.exe": v1Launcher, "aii.exe": v1CLI} {
			got, rerr := os.ReadFile(filepath.Join(dest, name))
			if rerr != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s = (%q, %v), want (%q, nil)", name, got, rerr, want)
			}
		}
		assertNoSetupTempFiles(t, dest)
	})

	t.Run("rollback restore failure is surfaced alongside original write refusal", func(t *testing.T) {
		dest := t.TempDir()
		if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), []byte("v1-launcher"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "aii.exe"), []byte("v1-cli"), 0o644); err != nil {
			t.Fatal(err)
		}
		v2FS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli")},
		}
		refuseErr := errors.New("later write refused")
		rbErr := errors.New("backup restore refused")
		cliPath := filepath.Join(dest, "aii.exe")
		launcherPath := filepath.Join(dest, "AII OS.exe")
		err := installPayloadWith(dest, v2FS, func(oldpath, newpath string) error {
			if oldpath == cliPath && strings.Contains(filepath.Base(newpath), ".aii-setup-old-") {
				return refuseErr
			}
			if newpath == launcherPath && strings.Contains(filepath.Base(oldpath), ".aii-setup-old-") {
				return rbErr
			}
			return os.Rename(oldpath, newpath)
		})
		if !errors.Is(err, refuseErr) || !errors.Is(err, rbErr) || !strings.Contains(err.Error(), "partial installation remains") {
			t.Fatalf("expected original refusal, rollback error, and partial-state wording, got %v", err)
		}
	})

	t.Run("identified in-tree stop failure stops install before first write", func(t *testing.T) {
		dest := t.TempDir()
		v1Launcher := []byte("v1-launcher-untouched")
		if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), v1Launcher, 0o644); err != nil {
			t.Fatal(err)
		}
		v2FS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher-must-not-write")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli-must-not-write")},
		}
		stopCause := errors.New("access denied")
		err := runInstallWith(dest, v2FS, installHooks{
			stop: func(dir string) error {
				return &StopProcessError{PID: 4242, Path: filepath.Join(dir, "aii.exe"), Err: stopCause}
			},
			rename: os.Rename,
		})
		if !errors.Is(err, stopCause) {
			t.Fatalf("expected stop error %v, got %v", stopCause, err)
		}
		var stopErr *StopProcessError
		if !errors.As(err, &stopErr) || stopErr.PID != 4242 {
			t.Fatalf("expected *StopProcessError for pid 4242, got %v", err)
		}
		got, rerr := os.ReadFile(filepath.Join(dest, "AII OS.exe"))
		if rerr != nil || !bytes.Equal(got, v1Launcher) {
			t.Fatalf("AII OS.exe was modified despite stop failure: got (%q, %v)", got, rerr)
		}
		if _, statErr := os.Stat(filepath.Join(dest, "aii.exe")); !os.IsNotExist(statErr) {
			t.Fatalf("aii.exe was created despite stop failure: stat err=%v", statErr)
		}
		assertNoSetupTempFiles(t, dest)
	})

	t.Run("happy path replaces existing files and leaves no temp files", func(t *testing.T) {
		dest := t.TempDir()
		if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), []byte("v1-launcher"), 0o644); err != nil {
			t.Fatal(err)
		}
		v2FS := fstest.MapFS{
			"payload/AII OS.exe":           &fstest.MapFile{Data: []byte("v2-launcher")},
			"payload/aii.exe":              &fstest.MapFile{Data: []byte("v2-cli")},
			"payload/LICENSE":              &fstest.MapFile{Data: []byte("v2-license")},
			"payload/THIRD_PARTY_LICENSES": &fstest.MapFile{Data: []byte("v2-tp")},
			"payload/README.md":            &fstest.MapFile{Data: []byte("must-not-install")},
		}
		if err := installPayload(dest, v2FS); err != nil {
			t.Fatalf("installPayload: %v", err)
		}
		for name, want := range map[string][]byte{
			"AII OS.exe":           []byte("v2-launcher"),
			"aii.exe":              []byte("v2-cli"),
			"LICENSE":              []byte("v2-license"),
			"THIRD_PARTY_LICENSES": []byte("v2-tp"),
		} {
			got, rerr := os.ReadFile(filepath.Join(dest, name))
			if rerr != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s = (%q, %v), want (%q, nil)", name, got, rerr, want)
			}
		}
		if _, err := os.Stat(filepath.Join(dest, "README.md")); !os.IsNotExist(err) {
			t.Fatalf("README.md must not be installed: stat err=%v", err)
		}
		assertNoSetupTempFiles(t, dest)
	})
}

func TestInstallPayloadRefusesDirectoryAtDestinationWithoutMovingAnything(t *testing.T) {
	dest := t.TempDir()
	v1Launcher := []byte("v1-launcher-untouched")
	if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), v1Launcher, 0o644); err != nil {
		t.Fatal(err)
	}
	dirTarget := filepath.Join(dest, "aii.exe")
	if err := os.Mkdir(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dirTarget, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	v2FS := fstest.MapFS{
		"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher")},
		"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli")},
	}
	err := installPayload(dest, v2FS)
	if err == nil || !strings.Contains(err.Error(), dirTarget) || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular refusal naming %q, got %v", dirTarget, err)
	}
	gotLauncher, rerr := os.ReadFile(filepath.Join(dest, "AII OS.exe"))
	if rerr != nil || !bytes.Equal(gotLauncher, v1Launcher) {
		t.Fatalf("AII OS.exe was altered despite directory refusal: got (%q, %v)", gotLauncher, rerr)
	}
	fi, serr := os.Lstat(dirTarget)
	if serr != nil || !fi.IsDir() {
		t.Fatalf("directory %s was moved or replaced: fi=%v err=%v", dirTarget, fi, serr)
	}
	gotSentinel, rerr := os.ReadFile(sentinel)
	if rerr != nil || string(gotSentinel) != "precious" {
		t.Fatalf("directory contents lost: got (%q, %v)", gotSentinel, rerr)
	}
	assertNoSetupTempFiles(t, dest)
}

func assertDestLockHeld(t *testing.T, dest string) {
	t.Helper()
	lockPath := filepath.Join(dest, destLockName)
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open destination lock probe %s: %v", lockPath, err)
	}
	defer f.Close()
	if err := filelock.Lock(f); !errors.Is(err, filelock.ErrHeld) {
		t.Fatalf("expected destination lock %s to be held (ErrHeld), got %v", lockPath, err)
	}
}

func TestConcurrentSetupInvocationsSerializeAndFailedRollbackNeverAltersCommittedFiles(t *testing.T) {
	noopStop := func(string) error { return nil }

	t.Run("failed first transaction rolls back before second commits v2", func(t *testing.T) {
		dest := t.TempDir()
		if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), []byte("v1-launcher"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "aii.exe"), []byte("v1-cli"), 0o644); err != nil {
			t.Fatal(err)
		}
		vBadFS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("bad-launcher")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("bad-cli")},
		}
		vGoodFS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-launcher")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-cli")},
		}

		pausedMidSwap := make(chan struct{})
		releaseA := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseA) }) }
		defer release()

		bContended := make(chan struct{})
		var contendedOnce sync.Once
		var bEntered atomic.Bool
		cliPath := filepath.Join(dest, "aii.exe")
		refuseErr := errors.New("injected refusal for invocation A")

		aDone := make(chan error, 1)
		go func() {
			aDone <- runInstallWith(dest, vBadFS, installHooks{
				stop: noopStop,
				rename: func(oldpath, newpath string) error {
					if oldpath == cliPath && strings.Contains(filepath.Base(newpath), ".aii-setup-old-") {
						close(pausedMidSwap)
						<-releaseA
						return refuseErr
					}
					return os.Rename(oldpath, newpath)
				},
			})
		}()

		select {
		case <-pausedMidSwap:
		case <-time.After(10 * time.Second):
			t.Fatal("invocation A never reached mid-swap barrier")
		}
		assertDestLockHeld(t, dest)

		bDone := make(chan error, 1)
		go func() {
			bDone <- runInstallWith(dest, vGoodFS, installHooks{
				stop: func(string) error {
					bEntered.Store(true)
					return nil
				},
				rename: os.Rename,
				onLockContended: func() {
					contendedOnce.Do(func() { close(bContended) })
				},
			})
		}()

		select {
		case <-bContended:
		case <-time.After(10 * time.Second):
			t.Fatal("invocation B never observed destination lock contention while A was mid-swap")
		}
		if bEntered.Load() {
			t.Fatal("invocation B entered stop/replace while invocation A still held destination lock")
		}
		release()

		if errA := <-aDone; !errors.Is(errA, refuseErr) {
			t.Fatalf("invocation A: expected %v, got %v", refuseErr, errA)
		}
		if errB := <-bDone; errB != nil {
			t.Fatalf("invocation B: unexpected error %v", errB)
		}
		if !bEntered.Load() {
			t.Fatal("invocation B never entered after A released destination lock")
		}
		for name, want := range map[string]string{"AII OS.exe": "v2-launcher", "aii.exe": "v2-cli"} {
			got, err := os.ReadFile(filepath.Join(dest, name))
			if err != nil || string(got) != want {
				t.Fatalf("after A rollback + B commit, %s = (%q, %v), want %q", name, got, err, want)
			}
		}
		assertNoSetupTempFiles(t, dest)
	})

	t.Run("lock held through launcher start and second failing transaction cannot alter committed files", func(t *testing.T) {
		dest := t.TempDir()
		if err := os.WriteFile(filepath.Join(dest, "AII OS.exe"), []byte("v1-launcher"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, "aii.exe"), []byte("v1-cli"), 0o644); err != nil {
			t.Fatal(err)
		}
		vGoodFS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v2-committed-launcher")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("v2-committed-cli")},
		}
		vBadFS := fstest.MapFS{
			"payload/AII OS.exe": &fstest.MapFile{Data: []byte("v3-aborted-launcher")},
			"payload/aii.exe":    &fstest.MapFile{Data: []byte("v3-aborted-cli")},
		}

		pausedInLaunch := make(chan struct{})
		releaseA := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseA) }) }
		defer release()

		bContended := make(chan struct{})
		var contendedOnce sync.Once
		var bEntered atomic.Bool
		var aLaunched atomic.Bool
		cliPath := filepath.Join(dest, "aii.exe")
		refuseErr := errors.New("injected refusal for invocation B")

		aDone := make(chan error, 1)
		go func() {
			aDone <- runInstallWith(dest, vGoodFS, installHooks{
				stop:   noopStop,
				rename: os.Rename,
				launch: func(launcher, _ string) error {
					close(pausedInLaunch)
					<-releaseA
					aLaunched.Store(true)
					return nil
				},
			})
		}()

		select {
		case <-pausedInLaunch:
		case <-time.After(10 * time.Second):
			t.Fatal("invocation A never reached launcher hand-off while holding lock")
		}
		assertDestLockHeld(t, dest)

		bDone := make(chan error, 1)
		go func() {
			bDone <- runInstallWith(dest, vBadFS, installHooks{
				stop: func(string) error {
					bEntered.Store(true)
					return nil
				},
				rename: func(oldpath, newpath string) error {
					if oldpath == cliPath && strings.Contains(filepath.Base(newpath), ".aii-setup-old-") {
						return refuseErr
					}
					return os.Rename(oldpath, newpath)
				},
				onLockContended: func() {
					contendedOnce.Do(func() { close(bContended) })
				},
			})
		}()

		select {
		case <-bContended:
		case <-time.After(10 * time.Second):
			t.Fatal("invocation B never observed destination lock contention during A launcher hand-off")
		}
		if bEntered.Load() {
			t.Fatal("invocation B entered stop/swap while invocation A was still in launcher hand-off")
		}
		release()

		if errA := <-aDone; errA != nil {
			t.Fatalf("invocation A: unexpected error %v", errA)
		}
		if errB := <-bDone; !errors.Is(errB, refuseErr) {
			t.Fatalf("invocation B: expected %v, got %v", refuseErr, errB)
		}
		if !aLaunched.Load() || !bEntered.Load() {
			t.Fatalf("expected both A launch (%v) and B serialized entry (%v)", aLaunched.Load(), bEntered.Load())
		}
		for name, want := range map[string]string{
			"AII OS.exe": "v2-committed-launcher",
			"aii.exe":    "v2-committed-cli",
		} {
			got, err := os.ReadFile(filepath.Join(dest, name))
			if err != nil || string(got) != want {
				t.Fatalf("failed invocation B altered A's committed %s: got (%q, %v), want %q", name, got, err, want)
			}
		}
		assertNoSetupTempFiles(t, dest)
	})
}
