package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

// A background goroutine panic with stderr routed to /dev/null must leave both
// an operational log entry in aii.log (via runBackground recovery + re-panic)
// and a full Go runtime crash dump in crash.log (via debug.SetCrashOutput).
func TestBackgroundPanicPersistsCrashOutputWithNullStderr(t *testing.T) {
	if logDir := os.Getenv("AII_TEST_CRASH_LOG_DIR"); logDir != "" {
		a := New(&Config{
			SourcePath: filepath.Join(filepath.Dir(logDir), "config.json"),
			Logs:       LogsConfig{Dir: logDir},
		})
		if err := a.installLogSink(); err != nil {
			os.Exit(11)
		}
		if !a.runBackground(func() {
			panic("H11-sev-ops-07-crash-sentinel")
		}) {
			os.Exit(12)
		}
		time.Sleep(5 * time.Second)
		os.Exit(13)
	}

	home := t.TempDir()
	logDir := filepath.Join(home, "log")
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestBackgroundPanicPersistsCrashOutputWithNullStderr$")
	cmd.Env = append(os.Environ(), "AII_TEST_CRASH_LOG_DIR="+logDir)
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	runErr := cmd.Run()
	if runErr == nil {
		t.Fatal("background panic helper exited 0; expected crash exit")
	}

	crashPath := filepath.Join(logDir, logsink.CrashName)
	crashRaw, err := os.ReadFile(crashPath)
	if err != nil {
		t.Fatalf("crash.log missing after panic with null stderr: %v", err)
	}
	crashText := string(crashRaw)
	if !strings.Contains(crashText, "H11-sev-ops-07-crash-sentinel") || !strings.Contains(crashText, "goroutine") {
		t.Fatalf("crash.log did not capture panic report:\n%s", crashText)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(crashPath); err == nil && fi.Mode().Perm()&0o077 != 0 {
			t.Fatalf("crash.log permissions = %04o, want owner-only (0600)", fi.Mode().Perm())
		}
	}

	liveRaw, err := os.ReadFile(filepath.Join(logDir, logsink.LiveName))
	if err != nil {
		t.Fatalf("aii.log missing after panic: %v", err)
	}
	liveText := string(liveRaw)
	if !strings.Contains(liveText, "background task panicked: H11-sev-ops-07-crash-sentinel") {
		t.Fatalf("aii.log did not record background panic before crash:\n%s", liveText)
	}
}

// App-level wiring for launchd's fixed <slot>/log/stderr.log: both custom
// logs.dir and empty logs.dir (file persistence disabled) must pass the slot's
// launchd stderr destination into logsink so normal log lines do not accumulate
// in unrotated <slot>/log/stderr.log, while direct fd-2 writes and interactive
// stderr keep working.
func TestAppInstallLogSinkDedupesSlotStderrAcrossCustomAndEmptyLogsDir(t *testing.T) {
	if mode := os.Getenv("AII_TEST_APP_STDERR_MODE"); mode != "" {
		home := os.Getenv("AII_TEST_APP_STDERR_HOME")
		logDir := os.Getenv("AII_TEST_APP_STDERR_LOGDIR")
		a := New(&Config{
			SourcePath: filepath.Join(home, "config.json"),
			Logs:       LogsConfig{Dir: logDir},
		})
		if err := a.installLogSink(); err != nil {
			os.Exit(31)
		}
		logsink.Info("boot.start", "app-slot-stderr-line")
		_, _ = os.Stderr.WriteString("app-raw-fd2-line\n")
		_ = a.Shutdown(context.Background())
		os.Exit(0)
	}

	runAppChild := func(t *testing.T, mode, home, logDir, fd2Path string) string {
		t.Helper()
		f, err := os.OpenFile(fd2Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestAppInstallLogSinkDedupesSlotStderrAcrossCustomAndEmptyLogsDir$")
		cmd.Env = append(os.Environ(),
			"AII_TEST_APP_STDERR_MODE="+mode,
			"AII_TEST_APP_STDERR_HOME="+home,
			"AII_TEST_APP_STDERR_LOGDIR="+logDir,
		)
		cmd.Stderr = f
		err = cmd.Run()
		_ = f.Close()
		if err != nil {
			t.Fatalf("app stderr child (%s) failed: %v", mode, err)
		}
		raw, err := os.ReadFile(fd2Path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	t.Run("custom_logs_dir_with_slot_stderr", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, "log"), 0o700); err != nil {
			t.Fatal(err)
		}
		customDir := filepath.Join(t.TempDir(), "custom-logs")
		slotStderr := filepath.Join(home, "log", logsink.StderrName)
		stderrText := runAppChild(t, "custom", home, customDir, slotStderr)
		if strings.Contains(stderrText, "app-slot-stderr-line") {
			t.Fatalf("slot stderr.log duplicated app log under custom logs.dir:\n%s", stderrText)
		}
		if !strings.Contains(stderrText, "app-raw-fd2-line") {
			t.Fatalf("slot stderr.log lost direct fd-2 write:\n%s", stderrText)
		}
		liveRaw, err := os.ReadFile(filepath.Join(customDir, logsink.LiveName))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(liveRaw), "app-slot-stderr-line") {
			t.Fatalf("custom aii.log missed app log:\n%s", string(liveRaw))
		}
	})

	t.Run("empty_logs_dir_with_slot_stderr", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, "log"), 0o700); err != nil {
			t.Fatal(err)
		}
		slotStderr := filepath.Join(home, "log", logsink.StderrName)
		stderrText := runAppChild(t, "empty", home, "", slotStderr)
		if strings.Contains(stderrText, "app-slot-stderr-line") {
			t.Fatalf("slot stderr.log persisted ordinary app log with empty logs.dir:\n%s", stderrText)
		}
		if !strings.Contains(stderrText, "app-raw-fd2-line") {
			t.Fatalf("slot stderr.log lost direct fd-2 write:\n%s", stderrText)
		}
	})

	t.Run("empty_logs_dir_with_interactive_stderr_keeps_console", func(t *testing.T) {
		home := t.TempDir()
		otherStderr := filepath.Join(t.TempDir(), "interactive.err")
		stderrText := runAppChild(t, "interactive", home, "", otherStderr)
		if !strings.Contains(stderrText, "app-slot-stderr-line") || !strings.Contains(stderrText, "app-raw-fd2-line") {
			t.Fatalf("interactive stderr lost output with empty logs.dir:\n%s", stderrText)
		}
	})
}

// Subprocess ownership controls (codex 131304Z):
//  1. Installing App A then App B, then shutting down App A, must leave Go's
//     runtime crash output bound to App B's crash.log (A cannot clear B).
//  2. Installing App A then shutting down App A must actually clear Go's runtime
//     crash output (even on Darwin where unlinking an open file succeeds).
func TestCrashOutputOwnershipAndReleaseInSubprocess(t *testing.T) {
	if mode := os.Getenv("AII_TEST_CRASH_OWN_MODE"); mode != "" {
		dirA := os.Getenv("AII_TEST_CRASH_OWN_A")
		dirB := os.Getenv("AII_TEST_CRASH_OWN_B")
		a := New(&Config{
			SourcePath: filepath.Join(filepath.Dir(dirA), "config.json"),
			Logs:       LogsConfig{Dir: dirA},
		})
		if err := a.installLogSink(); err != nil {
			os.Exit(41)
		}
		switch mode {
		case "a_shutdown_keeps_b":
			b := New(&Config{
				SourcePath: filepath.Join(filepath.Dir(dirB), "config.json"),
				Logs:       LogsConfig{Dir: dirB},
			})
			if err := b.installLogSink(); err != nil {
				os.Exit(42)
			}
			_ = a.Shutdown(context.Background())
			panic("H11-sev-ops-07-ownership-b")
		case "owner_shutdown_clears":
			_ = a.Shutdown(context.Background())
			panic("H11-sev-ops-07-released-a")
		default:
			os.Exit(43)
		}
	}

	runCrash := func(t *testing.T, mode, dirA, dirB string, captureStderr bool) string {
		t.Helper()
		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer devNull.Close()
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashOutputOwnershipAndReleaseInSubprocess$")
		cmd.Env = append(os.Environ(),
			"AII_TEST_CRASH_OWN_MODE="+mode,
			"AII_TEST_CRASH_OWN_A="+dirA,
			"AII_TEST_CRASH_OWN_B="+dirB,
		)
		cmd.Stdout = devNull
		var stderrBuf bytes.Buffer
		if captureStderr {
			cmd.Stderr = &stderrBuf
		} else {
			cmd.Stderr = devNull
		}
		if err := cmd.Run(); err == nil {
			t.Fatalf("crash helper (%s) exited 0; expected panic exit", mode)
		}
		return stderrBuf.String()
	}

	t.Run("shutdown_of_earlier_app_preserves_newer_apps_crash_output", func(t *testing.T) {
		dirA := filepath.Join(t.TempDir(), "logA")
		dirB := filepath.Join(t.TempDir(), "logB")
		runCrash(t, "a_shutdown_keeps_b", dirA, dirB, false)

		rawB, err := os.ReadFile(filepath.Join(dirB, logsink.CrashName))
		if err != nil {
			t.Fatalf("read B crash.log: %v", err)
		}
		if !strings.Contains(string(rawB), "H11-sev-ops-07-ownership-b") || !strings.Contains(string(rawB), "goroutine") {
			t.Fatalf("App B crash.log missed panic after App A Shutdown:\n%s", string(rawB))
		}
		rawA, err := os.ReadFile(filepath.Join(dirA, logsink.CrashName))
		if err != nil {
			t.Fatalf("read A crash.log: %v", err)
		}
		if len(rawA) != 0 {
			t.Fatalf("App A crash.log should be empty after App B took ownership, got %d bytes", len(rawA))
		}
	})

	t.Run("shutdown_of_owner_clears_runtime_crash_output", func(t *testing.T) {
		dirA := filepath.Join(t.TempDir(), "logA")
		stderrText := runCrash(t, "owner_shutdown_clears", dirA, "", true)

		if !strings.Contains(stderrText, "H11-sev-ops-07-released-a") || !strings.Contains(stderrText, "goroutine") {
			t.Fatalf("child stderr missed post-shutdown panic marker (child may have exited before panicking):\n%s", stderrText)
		}
		rawA, err := os.ReadFile(filepath.Join(dirA, logsink.CrashName))
		if err != nil {
			t.Fatalf("read A crash.log: %v", err)
		}
		if len(rawA) != 0 {
			t.Fatalf("App A crash.log captured %d bytes after Shutdown released crash output:\n%s", len(rawA), string(rawA))
		}
	})
}

// Paired control: normal installLogSink + Shutdown leaves crash.log empty,
// releases the runtime crash output binding, and serializes concurrent
// install/release calls cleanly under -race.
func TestInstallLogSinkShutdownReleasesCrashOutput(t *testing.T) {
	home := t.TempDir()
	logDir := filepath.Join(home, "log")
	a := New(&Config{
		SourcePath: filepath.Join(home, "config.json"),
		Logs:       LogsConfig{Dir: logDir},
	})
	if err := a.installLogSink(); err != nil {
		t.Fatal(err)
	}
	if err := a.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	crashPath := filepath.Join(logDir, logsink.CrashName)
	fi, err := os.Stat(crashPath)
	if err != nil {
		t.Fatalf("crash.log not created on installLogSink: %v", err)
	}
	if fi.Size() != 0 {
		t.Fatalf("normal shutdown wrote %d bytes to crash.log, want 0", fi.Size())
	}
	if err := os.Remove(crashPath); err != nil {
		t.Fatalf("crash.log could not be removed after Shutdown (handle leaked): %v", err)
	}

	// Concurrent installCrashOutput / releaseCrashOutput serialization check.
	apps := make([]*App, 4)
	for i := range apps {
		d := filepath.Join(t.TempDir(), "log")
		sink, err := logsink.Install(logsink.Config{Dir: d})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sink.Close)
		apps[i] = &App{logSink: sink}
	}
	var wg sync.WaitGroup
	for _, app := range apps {
		wg.Add(1)
		go func(cur *App) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				cur.installCrashOutput()
				cur.releaseCrashOutput()
			}
		}(app)
	}
	wg.Wait()
	for _, app := range apps {
		app.releaseCrashOutput()
	}
}
