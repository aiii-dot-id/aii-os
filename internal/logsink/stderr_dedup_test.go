package logsink

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// When launchd directs StandardErrorPath to <slot>/log/stderr.log, logsink must
// not duplicate rotated aii.log records into unrotated stderr.log (whether
// logs.dir is default or custom) and must not persist ordinary console lines
// into stderr.log when file persistence is disabled (logs.dir empty), while
// direct writes to os.Stderr still land there and unrelated/interactive stderr
// keeps receiving console output as before (H11-sev-ops-07).
func TestInstallDoesNotDuplicateLogLinesIntoLaunchdStderrFile(t *testing.T) {
	if mode := os.Getenv("AII_TEST_STDERR_DEDUP_MODE"); mode != "" {
		dir := os.Getenv("AII_TEST_STDERR_DEDUP_DIR")
		svcStderr := os.Getenv("AII_TEST_STDERR_DEDUP_SVC")
		sink, err := Install(Config{Dir: dir, ServiceStderrPath: svcStderr})
		if err != nil {
			os.Exit(21)
		}
		Info("boot.start", "logsink-dedup-line")
		_, _ = os.Stderr.WriteString("raw-stderr-line\n")
		sink.Close()
		os.Exit(0)
	}

	runChild := func(t *testing.T, mode, logDir, svcStderr, fd2Path string) string {
		t.Helper()
		f, err := os.OpenFile(fd2Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestInstallDoesNotDuplicateLogLinesIntoLaunchdStderrFile$")
		cmd.Env = append(os.Environ(),
			"AII_TEST_STDERR_DEDUP_MODE="+mode,
			"AII_TEST_STDERR_DEDUP_DIR="+logDir,
			"AII_TEST_STDERR_DEDUP_SVC="+svcStderr,
		)
		cmd.Stderr = f
		err = cmd.Run()
		_ = f.Close()
		if err != nil {
			t.Fatalf("child (%s) failed: %v", mode, err)
		}
		raw, err := os.ReadFile(fd2Path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	t.Run("stderr_is_logdir_stderr_log_deduped", func(t *testing.T) {
		dir := t.TempDir()
		stderrPath := filepath.Join(dir, StderrName)
		stderrText := runChild(t, "default", dir, stderrPath, stderrPath)
		if strings.Contains(stderrText, "logsink-dedup-line") {
			t.Fatalf("stderr.log received duplicated logsink line:\n%s", stderrText)
		}
		if !strings.Contains(stderrText, "raw-stderr-line") {
			t.Fatalf("stderr.log missed direct fd-2 output:\n%s", stderrText)
		}
		liveRaw, err := os.ReadFile(filepath.Join(dir, LiveName))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(liveRaw), "logsink-dedup-line") {
			t.Fatalf("aii.log missed logsink line:\n%s", string(liveRaw))
		}
	})

	t.Run("custom_log_dir_with_launchd_stderr_file_deduped", func(t *testing.T) {
		slotLogDir := filepath.Join(t.TempDir(), "slot-log")
		if err := os.MkdirAll(slotLogDir, 0o700); err != nil {
			t.Fatal(err)
		}
		customLogDir := filepath.Join(t.TempDir(), "custom-log")
		slotStderr := filepath.Join(slotLogDir, StderrName)
		stderrText := runChild(t, "custom", customLogDir, slotStderr, slotStderr)
		if strings.Contains(stderrText, "logsink-dedup-line") {
			t.Fatalf("launchd slot stderr.log received duplicated line under custom logs.dir:\n%s", stderrText)
		}
		if !strings.Contains(stderrText, "raw-stderr-line") {
			t.Fatalf("launchd slot stderr.log missed direct fd-2 output:\n%s", stderrText)
		}
		liveRaw, err := os.ReadFile(filepath.Join(customLogDir, LiveName))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(liveRaw), "logsink-dedup-line") {
			t.Fatalf("custom logs.dir aii.log missed logsink line:\n%s", string(liveRaw))
		}
	})

	t.Run("empty_log_dir_with_launchd_stderr_file_suppresses_console_persistence", func(t *testing.T) {
		slotLogDir := filepath.Join(t.TempDir(), "slot-log")
		if err := os.MkdirAll(slotLogDir, 0o700); err != nil {
			t.Fatal(err)
		}
		slotStderr := filepath.Join(slotLogDir, StderrName)
		stderrText := runChild(t, "disabled", "", slotStderr, slotStderr)
		if strings.Contains(stderrText, "logsink-dedup-line") {
			t.Fatalf("launchd slot stderr.log persisted ordinary console line with logs.dir empty:\n%s", stderrText)
		}
		if !strings.Contains(stderrText, "raw-stderr-line") {
			t.Fatalf("launchd slot stderr.log missed direct fd-2 output:\n%s", stderrText)
		}
		if _, err := os.Stat(filepath.Join(slotLogDir, LiveName)); !os.IsNotExist(err) {
			t.Fatalf("unexpected aii.log created with logs.dir empty: err=%v", err)
		}
	})

	t.Run("unrelated_stderr_keeps_console_output_with_and_without_log_dir", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			logDir string
		}{
			{"with_log_dir", t.TempDir()},
			{"empty_log_dir", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				slotStderr := filepath.Join(t.TempDir(), "slot-log", StderrName)
				otherStderr := filepath.Join(t.TempDir(), "other.err")
				stderrText := runChild(t, "other-"+tc.name, tc.logDir, slotStderr, otherStderr)
				if !strings.Contains(stderrText, "logsink-dedup-line") {
					t.Fatalf("interactive/unrelated stderr (%s) lost console line:\n%s", tc.name, stderrText)
				}
				if !strings.Contains(stderrText, "raw-stderr-line") {
					t.Fatalf("interactive/unrelated stderr (%s) lost raw line:\n%s", tc.name, stderrText)
				}
			})
		}
	})

	t.Run("stderr_and_crash_names_never_match_rotated_prefix", func(t *testing.T) {
		for _, name := range []string{StderrName, CrashName} {
			if strings.HasPrefix(name, rotatedPrefix) {
				t.Fatalf("%q matches rotatedPrefix %q and could be pruned by retention", name, rotatedPrefix)
			}
		}
	})
}
