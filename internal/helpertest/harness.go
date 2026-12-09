package helpertest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	ProbeEnv = "AII_PREBUILT_PROBE"

	ProbeRanPrefix = "PREBUILT_PROBE_RAN="

	ProbeFailText = "prebuilt fixture test failure"
)

type RunResult struct {
	ExitCode int
	Output   string
	TimedOut bool
	RunErr   error
}

type CommandRunner func(ctx context.Context, program string, args, env []string) RunResult

type TestMainSpec struct {
	TestName     string
	Helpers      []string
	RemoveHelper string
	TamperHelper string
	StripEnvKeys []string
	Run          CommandRunner
}

type StagedDir struct {
	Dir            string
	Commit         string
	ManifestSHA256 string
	Files          map[string]string
	Digests        map[string]string
}

func HandleProbe(t *testing.T, selected map[string]string) bool {
	t.Helper()
	probe := os.Getenv(ProbeEnv)
	if probe == "" {
		return false
	}
	t.Logf("%s%s", ProbeRanPrefix, probe)
	for name, got := range selected {
		want := os.Getenv(expectEnvKey(name))
		if got != want {
			t.Fatalf("selected helper %s=%q, want %q", name, got, want)
		}
	}
	if probe == "fail" {
		t.Fatal(ProbeFailText)
	}
	return true
}

func StageDir(t *testing.T, commit string, names ...string) StagedDir {
	t.Helper()
	dir := t.TempDir()
	files := make(map[string]string, len(names))
	digests := make(map[string]string, len(names)+1)
	var b strings.Builder
	fmt.Fprintf(&b, "commit=%s\ngoos=%s\ngoarch=%s\n", commit, runtime.GOOS, runtime.GOARCH)
	for _, name := range names {
		fn := PlatformName(name)
		p := filepath.Join(dir, fn)
		data := []byte("prebuilt-fixture-" + commit + "-" + name + "\n")
		if err := os.WriteFile(p, data, 0o700); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		hexSum := hex.EncodeToString(sum[:])
		files[name] = p
		digests[fn] = hexSum
		fmt.Fprintf(&b, "%s=%s\n", fn, hexSum)
	}
	manifestBytes := []byte(b.String())
	manifestPath := filepath.Join(dir, ManifestName)
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	mSum := sha256.Sum256(manifestBytes)
	mHex := hex.EncodeToString(mSum[:])
	digests[ManifestName] = mHex
	return StagedDir{
		Dir:            dir,
		Commit:         commit,
		ManifestSHA256: mHex,
		Files:          files,
		Digests:        digests,
	}
}

func VerifyPrebuiltTestMain(t *testing.T, spec TestMainSpec) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("tripwire_records_attempted_go", func(t *testing.T) {
		verifyTripwireSelfCheck(t, spec.Run)
	})
	if BuildStamped() {
		verifyStampedTestMain(t, binary, spec)
		return
	}
	verifyUnstampedTestMain(t, binary, spec)
}

type GoTripwire struct {
	Dir     string
	LogPath string
}

func NewGoTripwire(t *testing.T) GoTripwire {
	t.Helper()
	dir, logPath := writeTripwireGo(t)
	return GoTripwire{Dir: dir, LogPath: logPath}
}

func (g GoTripwire) Setenv(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", g.Dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AII_PREBUILT_GO_LOG", g.LogPath)
}

func (g GoTripwire) VerifySelfCheck(t *testing.T, run CommandRunner) {
	t.Helper()
	g.Setenv(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res := run(ctx, "go", []string{"version", "tripwire-self-check"}, os.Environ())
	if res.TimedOut || res.RunErr != nil {
		t.Fatalf("tripwire self-check failed to run: timedOut=%v err=%v out=%s", res.TimedOut, res.RunErr, res.Output)
	}
	if res.ExitCode != 99 {
		t.Fatalf("tripwire exit=%d, want 99 (out=%s)", res.ExitCode, res.Output)
	}
	got := readTripwireLog(t, g.LogPath, true)
	if !strings.Contains(got, "tripwire-self-check") {
		t.Fatalf("tripwire log did not record attempted go invocation: %q", got)
	}
	if err := os.Remove(g.LogPath); err != nil {
		t.Fatal(err)
	}
}

func (g GoTripwire) AssertUnused(t *testing.T) {
	t.Helper()
	if _, err := os.Lstat(g.LogPath); err == nil {
		got := readTripwireLog(t, g.LogPath, true)
		t.Fatalf("unexpected go invocation recorded by tripwire: %q", got)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat tripwire log %s: %v", g.LogPath, err)
	}
}

func verifyTripwireSelfCheck(t *testing.T, run CommandRunner) {
	t.Helper()
	NewGoTripwire(t).VerifySelfCheck(t, run)
}

func verifyUnstampedTestMain(t *testing.T, binary string, spec TestMainSpec) {
	t.Helper()
	const (
		commitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		commitB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	selRun := "-test.run=^" + spec.TestName + "$"
	for _, probe := range []string{"pass", "fail"} {
		t.Run("valid_"+probe, func(t *testing.T) {
			st := StageDir(t, commitA, spec.Helpers...)
			assertValidArm(t, binary, spec, selRun, st, true, probe)
		})
	}
	t.Run("missing_helper_fails_closed", func(t *testing.T) {
		st := StageDir(t, commitA, spec.Helpers...)
		if err := os.Remove(st.Files[spec.RemoveHelper]); err != nil {
			t.Fatal(err)
		}
		assertNegativeArm(t, binary, spec, selRun, st.Dir, st.Commit, st.ManifestSHA256, st.Files, "stat helper")
	})
	t.Run("mismatched_digest_fails_closed", func(t *testing.T) {
		st := StageDir(t, commitA, spec.Helpers...)
		if err := os.WriteFile(st.Files[spec.TamperHelper], []byte("tampered"), 0o700); err != nil {
			t.Fatal(err)
		}
		assertNegativeArm(t, binary, spec, selRun, st.Dir, st.Commit, st.ManifestSHA256, st.Files, "sha256 mismatch")
	})
	t.Run("wrong_build_provenance_commit_with_matching_hashes_fails_closed", func(t *testing.T) {
		stB := StageDir(t, commitB, spec.Helpers...)
		assertNegativeArm(t, binary, spec, selRun, stB.Dir, commitA, stB.ManifestSHA256, stB.Files, "does not match expected commit")
	})
	t.Run("wrong_build_provenance_manifest_digest_with_matching_hashes_fails_closed", func(t *testing.T) {
		stA := StageDir(t, commitA, spec.Helpers...)
		wrongManifestHex := strings.Repeat("c", 64)
		if wrongManifestHex == stA.ManifestSHA256 {
			wrongManifestHex = strings.Repeat("d", 64)
		}
		assertNegativeArm(t, binary, spec, selRun, stA.Dir, stA.Commit, wrongManifestHex, stA.Files, "manifest sha256 mismatch")
	})
	t.Run("discovery_independent_of_helper_dir", func(t *testing.T) {
		assertDiscoveryArm(t, binary, spec, commitA, strings.Repeat("0", 64))
	})
}

func verifyStampedTestMain(t *testing.T, binary string, spec TestMainSpec) {
	t.Helper()
	realDir := strings.TrimSpace(os.Getenv(EnvDir))
	if realDir == "" {
		t.Fatalf("build-stamped binary requires %s to verify actual stamped helpers", EnvDir)
	}
	st := snapshotRealDir(t, realDir, spec.Helpers)
	otherCommit := strings.Repeat("f", 40)
	if otherCommit == st.Commit {
		otherCommit = strings.Repeat("e", 40)
	}
	selRun := "-test.run=^" + spec.TestName + "$"
	for _, probe := range []string{"pass", "fail"} {
		t.Run("stamped_valid_"+probe, func(t *testing.T) {
			assertValidArm(t, binary, spec, selRun, st, false, probe)
		})
	}
	t.Run("stamped_missing_helper_fails_closed", func(t *testing.T) {
		copyDir := cloneDir(t, realDir)
		if err := os.Remove(filepath.Join(copyDir, PlatformName(spec.RemoveHelper))); err != nil {
			t.Fatal(err)
		}
		assertNegativeArm(t, binary, spec, selRun, copyDir, "", "", map[string]string{}, "stat helper")
	})
	t.Run("stamped_mismatched_digest_fails_closed", func(t *testing.T) {
		copyDir := cloneDir(t, realDir)
		if err := os.WriteFile(filepath.Join(copyDir, PlatformName(spec.TamperHelper)), []byte("tampered"), 0o700); err != nil {
			t.Fatal(err)
		}
		assertNegativeArm(t, binary, spec, selRun, copyDir, "", "", map[string]string{}, "sha256 mismatch")
	})
	t.Run("stamped_wrong_build_provenance_fails_closed", func(t *testing.T) {
		stOther := StageDir(t, otherCommit, spec.Helpers...)
		assertNegativeArm(t, binary, spec, selRun, stOther.Dir, "", "", stOther.Files, "does not match expected commit")
	})
	t.Run("stamped_env_override_refused", func(t *testing.T) {
		assertNegativeArm(t, binary, spec, selRun, realDir, otherCommit, "", st.Files, "disagrees with build-stamped")
	})
	t.Run("discovery_independent_of_helper_dir", func(t *testing.T) {
		assertDiscoveryArm(t, binary, spec, "", "")
	})
}

func runPrebuiltChild(t *testing.T, binary string, spec TestMainSpec, sel, dir, expCommit, expManifest, probe string, files map[string]string) (RunResult, string) {
	t.Helper()
	tripDir, goLog := writeTripwireGo(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	env := WithoutEnv(os.Environ())
	for _, k := range spec.StripEnvKeys {
		env = stripKey(env, k)
	}
	env = stripKey(env, ProbeEnv)
	env = withTripwirePath(env, tripDir, goLog)
	env = append(env, EnvDir+"="+dir, ProbeEnv+"="+probe)
	if expCommit != "" {
		env = append(env, EnvCommit+"="+expCommit)
	}
	if expManifest != "" {
		env = append(env, EnvManifestSHA256+"="+expManifest)
	}
	for _, name := range spec.Helpers {
		env = append(env, expectEnvKey(name)+"="+files[name])
	}
	res := spec.Run(ctx, binary, []string{sel, "-test.v"}, env)
	if res.TimedOut {
		t.Fatalf("child timed out:\n%s", res.Output)
	}
	if res.RunErr != nil {
		t.Fatalf("child failed to start/wait: %v\n%s", res.RunErr, res.Output)
	}
	return res, readTripwireLog(t, goLog, false)
}

func assertValidArm(t *testing.T, binary string, spec TestMainSpec, selRun string, st StagedDir, passEnvProv bool, probe string) {
	t.Helper()
	expCommit, expManifest := "", ""
	if passEnvProv {
		expCommit, expManifest = st.Commit, st.ManifestSHA256
	}
	wantExit := 0
	if probe == "fail" {
		wantExit = 1
	}
	res, goCalls := runPrebuiltChild(t, binary, spec, selRun, st.Dir, expCommit, expManifest, probe, st.Files)
	if res.ExitCode != wantExit {
		t.Fatalf("exit=%d, want %d:\n%s", res.ExitCode, wantExit, res.Output)
	}
	if goCalls != "" {
		t.Fatalf("TestMain invoked go in prebuilt mode: %q", goCalls)
	}
	if !strings.Contains(res.Output, ProbeRanPrefix+probe) {
		t.Errorf("selected probe did not run (%s%s missing):\n%s", ProbeRanPrefix, probe, res.Output)
	}
	if probe == "fail" && !strings.Contains(res.Output, ProbeFailText) {
		t.Errorf("valid_fail exited 1 without intended failure diagnostic %q:\n%s", ProbeFailText, res.Output)
	}
	if !strings.Contains(res.Output, "mode=prebuilt") || !strings.Contains(res.Output, st.Commit) || !strings.Contains(res.Output, st.ManifestSHA256) {
		t.Errorf("stderr provenance missing mode/commit/manifest digest:\n%s", res.Output)
	}
	for _, h := range spec.Helpers {
		want := st.Digests[PlatformName(h)]
		if !strings.Contains(res.Output, want) {
			t.Errorf("stderr provenance missing digest %s for %s:\n%s", want, h, res.Output)
		}
	}
	assertFolderUnchanged(t, st)
}

func assertNegativeArm(t *testing.T, binary string, spec TestMainSpec, selRun, dir, expCommit, expManifest string, files map[string]string, wantDiag string) {
	t.Helper()
	res, goCalls := runPrebuiltChild(t, binary, spec, selRun, dir, expCommit, expManifest, "pass", files)
	if res.ExitCode == 0 {
		t.Fatalf("expected non-zero exit for %s:\n%s", wantDiag, res.Output)
	}
	if goCalls != "" {
		t.Fatalf("negative arm fell back to go build: %q", goCalls)
	}
	if strings.Contains(res.Output, ProbeRanPrefix) {
		t.Fatalf("negative arm reached m.Run() unexpectedly:\n%s", res.Output)
	}
	if !strings.Contains(res.Output, wantDiag) {
		t.Fatalf("expected diagnostic %q in output:\n%s", wantDiag, res.Output)
	}
}

func assertDiscoveryArm(t *testing.T, binary string, spec TestMainSpec, expCommit, expManifest string) {
	t.Helper()
	res, goCalls := runPrebuiltChild(t, binary, spec, "-test.list=^"+spec.TestName+"$", filepath.Join(t.TempDir(), "absent"), expCommit, expManifest, "", map[string]string{})
	if res.ExitCode != 0 || !strings.Contains(res.Output, spec.TestName) {
		t.Fatalf("discovery exit=%d:\n%s", res.ExitCode, res.Output)
	}
	if goCalls != "" {
		t.Fatalf("discovery invoked go: %q", goCalls)
	}
}

func snapshotRealDir(t *testing.T, dir string, names []string) StagedDir {
	t.Helper()
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	commit, manifestHex := StampedProvenance()
	entries, err := os.ReadDir(absDir)
	if err != nil {
		t.Fatal(err)
	}
	digests := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		h, err := hashFile(filepath.Join(absDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		digests[e.Name()] = h
	}
	files := make(map[string]string, len(names))
	for _, name := range names {
		files[name] = filepath.Join(absDir, PlatformName(name))
	}
	return StagedDir{
		Dir:            absDir,
		Commit:         commit,
		ManifestSHA256: manifestHex,
		Files:          files,
		Digests:        digests,
	}
}

func cloneDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), raw, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

func expectEnvKey(name string) string {
	return "AII_PREBUILT_EXPECT_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

func writeTripwireGo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "go.log")
	if runtime.GOOS == "windows" {
		script := fmt.Sprintf("@echo INVOKED %%*>>\"%s\"\r\n@exit /b 99\r\n", logPath)
		if err := os.WriteFile(filepath.Join(dir, "go.cmd"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return dir, logPath
	}
	script := "#!/bin/sh\nprintf 'INVOKED %s\\n' \"$*\" >> \"$AII_PREBUILT_GO_LOG\"\nexit 99\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, logPath
}

func withTripwirePath(env []string, tripDir, goLog string) []string {
	out := stripKey(env, "PATH")
	out = stripKey(out, "AII_PREBUILT_GO_LOG")
	return append(out,
		"PATH="+tripDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AII_PREBUILT_GO_LOG="+goLog,
	)
}

func stripKey(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func readTripwireLog(t *testing.T, logPath string, mustExist bool) string {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		if !mustExist && os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read tripwire log %s: %v", logPath, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "<empty tripwire log existed>"
	}
	return trimmed
}

func assertFolderUnchanged(t *testing.T, st StagedDir) {
	t.Helper()
	entries, err := os.ReadDir(st.Dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", st.Dir, err)
	}
	if len(entries) != len(st.Digests) {
		t.Fatalf("shared folder entry count=%d, want %d", len(entries), len(st.Digests))
	}
	for fn, want := range st.Digests {
		got, err := hashFile(filepath.Join(st.Dir, fn))
		if err != nil {
			t.Fatalf("hash %s after run: %v", fn, err)
		}
		if got != want {
			t.Errorf("shared helper file %s changed: got %s, want %s", fn, got, want)
		}
	}
}
