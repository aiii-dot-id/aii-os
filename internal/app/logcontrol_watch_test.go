package app

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const logControlWatcherModeEnv = "AII_TEST_LOGCONTROL_WATCHER_MODE"

func withEnv(base []string, key, value string) []string {
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, key) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

func registerConfigWatcherStop(t *testing.T, a *App) func(cfgPath string) <-chan struct{} {
	t.Helper()
	var exited chan struct{}
	t.Cleanup(func() {
		if exited == nil {
			return
		}
		select {
		case <-exited:
		default:
			t.Error("watchConfig was still running when log-level and directory cleanup began")
		}
	})
	t.Cleanup(func() { stopAppBackground(t, a) })
	return func(cfgPath string) <-chan struct{} {
		t.Helper()
		ch := make(chan struct{})
		if !a.runBackground(func() {
			defer close(ch)
			a.watchConfig(cfgPath)
		}) {
			t.Fatal("app refused to start config watcher")
		}
		exited = ch
		return ch
	}
}

func TestTheOverlayReachesARunningIdentity(t *testing.T) {
	switch mode := os.Getenv(logControlWatcherModeEnv); mode {
	case "":
		runLogControlWatcherInSubprocess(t, "TestTheOverlayReachesARunningIdentity")
		return
	case "watcher":
	default:
		t.Fatalf("unexpected %s=%q", logControlWatcherModeEnv, mode)
	}
	restoreLevels(t)
	t.Setenv(logsink.EnvDirective, "")
	logsink.SetLevels(slog.LevelWarn, nil)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	body := []byte(`{"logs":{"dir":"log","level":"warn"},"llm":{"provider":"test","model":"m1"}}`)
	if err := os.WriteFile(cfgPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	startWatcher := registerConfigWatcherStop(t, a)
	a.live.Store(true)

	a.watchEvery = 10 * time.Minute
	a.SetForeground(true)

	if err := os.MkdirAll(filepath.Join(dir, LogControlDirName), 0o700); err != nil {
		t.Fatal(err)
	}

	startWatcher(cfgPath)
	time.Sleep(100 * time.Millisecond)

	if def, _ := logsink.Levels(); def != slog.LevelWarn {
		t.Fatalf("before the overlay the level is %v, want the config's warn", def)
	}

	if err := SetLogControl(LogControlPathIn(dir), "debug", map[string]string{"voice": "trace"}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		def, cats := logsink.Levels()
		if def == slog.LevelDebug && cats["voice"] == logsink.LevelTrace {

			after, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(body) {
				t.Fatalf("the running identity rewrote its own config: %s", after)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	def, cats := logsink.Levels()
	t.Fatalf("the overlay never reached the running identity: level=%v voice=%v", def, cats["voice"])
}

func TestClearingTheOverlayReachesARunningIdentity(t *testing.T) {
	switch mode := os.Getenv(logControlWatcherModeEnv); mode {
	case "":
		runLogControlWatcherInSubprocess(t, "TestClearingTheOverlayReachesARunningIdentity")
		return
	case "watcher":
	default:
		t.Fatalf("unexpected %s=%q", logControlWatcherModeEnv, mode)
	}
	restoreLevels(t)
	t.Setenv(logsink.EnvDirective, "")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"logs":{"dir":"log","level":"warn"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetLogControl(LogControlPathIn(dir), "debug", nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	startWatcher := registerConfigWatcherStop(t, a)
	a.live.Store(true)

	a.watchEvery = 10 * time.Minute
	a.SetForeground(true)

	applyLogLevels(*cfg, LogControlPathIn(dir))
	if def, _ := logsink.Levels(); def != slog.LevelDebug {
		t.Fatalf("the overlay did not apply at boot: %v", def)
	}

	startWatcher(cfgPath)
	time.Sleep(100 * time.Millisecond)

	if err := ClearLogControl(LogControlPathIn(dir)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if def, _ := logsink.Levels(); def == slog.LevelWarn {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	def, _ := logsink.Levels()
	t.Fatalf("clearing the overlay never reached the running identity: level=%v", def)
}

func TestLogControlWatcherExitsBeforeLevelsAndTempDirCleanup(t *testing.T) {
	switch mode := os.Getenv(logControlWatcherModeEnv); mode {
	case "":
		runLogControlWatcherInSubprocess(t, "TestLogControlWatcherExitsBeforeLevelsAndTempDirCleanup",
			"after_overlay_applied", "early_return_before_overlay")
	case "watcher":
		runLogControlWatcherExitsBeforeLevelsAndTempDirCleanupChild(t)
	default:
		t.Fatalf("unexpected %s=%q", logControlWatcherModeEnv, mode)
	}
}

func runLogControlWatcherInSubprocess(t *testing.T, testName string, wantSubtests ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe,
		"-test.run=^"+testName+"$",
		"-test.count=1",
		"-test.v",
	)
	cmd.Dir = t.TempDir()
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = withEnv(os.Environ(), logControlWatcherModeEnv, "watcher")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s subprocess failed: %v\n%s", testName, err, out)
	}

	wantPrefixes := make([]string, 0, len(wantSubtests)+1)
	for _, sub := range wantSubtests {
		wantPrefixes = append(wantPrefixes, "--- PASS: "+testName+"/"+sub+" (")
	}
	wantPrefixes = append(wantPrefixes, "--- PASS: "+testName+" (")
	found := make([]bool, len(wantPrefixes))
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "--- SKIP:") {
			t.Fatalf("%s subprocess reported unexpected skip %q:\n%s", testName, line, out)
		}
		for i, prefix := range wantPrefixes {
			if strings.HasPrefix(line, prefix) {
				found[i] = true
			}
		}
	}
	for i, ok := range found {
		if !ok {
			t.Fatalf("%s subprocess output missing line prefix %q:\n%s", testName, wantPrefixes[i], out)
		}
	}
}

func runLogControlWatcherExitsBeforeLevelsAndTempDirCleanupChild(t *testing.T) {
	t.Helper()
	const (
		childLiveTap  = "llm.return"
		childShortTap = "llm.prompt"
	)

	for _, earlyReturn := range []bool{false, true} {
		name := "after_overlay_applied"
		if earlyReturn {
			name = "early_return_before_overlay"
		}
		var events []string
		var exited <-chan struct{}
		var subDir string

		logsink.SetGroups(map[string][]string{"childgroup": {"voice"}})
		logsink.SetTaps(map[string]time.Time{
			childLiveTap:  time.Now().Add(time.Minute),
			childShortTap: time.Now().Add(time.Minute),
		})
		if !logsink.TapEnabled(childLiveTap) || !logsink.TapEnabled(childShortTap) {
			t.Fatalf("%s child failed to seed taps before subtest", name)
		}
		origDef, origCats := logsink.Levels()

		t.Run(name, func(t *testing.T) {
			record := func(step string) {
				if exited == nil {
					t.Errorf("watcher channel missing at %s", step)
					return
				}
				select {
				case <-exited:
				default:
					t.Errorf("watchConfig was still running at %s", step)
				}
				events = append(events, step)
			}
			restoreLevels(t)
			t.Cleanup(func() { record("before_levels_restore") })
			t.Setenv(logsink.EnvDirective, "")
			logsink.SetLevels(slog.LevelWarn, nil)

			dir := t.TempDir()
			subDir = dir
			t.Cleanup(func() { record("before_tempdir_removal") })
			cfgPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfgPath, []byte(`{"logs":{"dir":"log","level":"warn"}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(dir, LogControlDirName), 0o700); err != nil {
				t.Fatal(err)
			}
			a := New(cfg)
			a.live.Store(true)
			a.watchEvery = 10 * time.Minute
			a.SetForeground(true)

			t.Cleanup(func() { record("after_watcher_join") })
			startWatcher := registerConfigWatcherStop(t, a)
			exited = startWatcher(cfgPath)

			readyDeadline := time.Now().Add(10 * time.Second)
			ready := false
			for time.Now().Before(readyDeadline) {
				if err := SetLogControl(LogControlPathIn(dir), "info", map[string]string{"ready": "debug"}); err != nil {
					t.Fatal(err)
				}
				def, cats := logsink.Levels()
				if def == slog.LevelInfo && cats["ready"] == slog.LevelDebug &&
					len(logsink.Groups()) == 0 && !logsink.TapEnabled(childLiveTap) && !logsink.TapEnabled(childShortTap) {
					ready = true
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if !ready {
				t.Fatalf("watchConfig never completed initial readiness applyLogOverlay pass (groups=%v liveTap=%v shortTap=%v)",
					logsink.Groups(), logsink.TapEnabled(childLiveTap), logsink.TapEnabled(childShortTap))
			}

			select {
			case <-exited:
				t.Fatal("watchConfig exited prematurely before teardown")
			default:
			}
			if earlyReturn {
				return
			}
			if err := SetLogControl(LogControlPathIn(dir), "debug", map[string]string{"voice": "trace"}); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				def, cats := logsink.Levels()
				if def == slog.LevelDebug && cats["voice"] == logsink.LevelTrace {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatal("overlay never reached running watcher")
		})

		want := []string{"after_watcher_join", "before_tempdir_removal", "before_levels_restore"}
		if !slices.Equal(events, want) {
			t.Fatalf("%s cleanup order = %v, want %v", name, events, want)
		}
		select {
		case <-exited:
		default:
			t.Fatalf("%s returned with watchConfig still running", name)
		}
		if _, err := os.Stat(subDir); !os.IsNotExist(err) {
			t.Fatalf("%s left TempDir %s present after cleanup (err=%v)", name, subDir, err)
		}
		gotDef, gotCats := logsink.Levels()
		if gotDef != origDef || !maps.Equal(gotCats, origCats) {
			t.Fatalf("%s left process log levels (%v, %v) after restore, want (%v, %v)", name, gotDef, gotCats, origDef, origCats)
		}
	}
}
