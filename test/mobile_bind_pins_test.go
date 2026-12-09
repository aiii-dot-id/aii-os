//go:build !windows

package test_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func escapeModPath(p string) string {
	var b strings.Builder
	for _, r := range p {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestMobileBindInputsManifestMatchesGoSum(t *testing.T) {
	root := filepath.Clean("..")
	rawManifest, err := os.ReadFile(filepath.Join(root, "test", "mobile_bind_inputs.sha256"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(rawManifest), "\n"), "\n")
	if len(lines) == 0 {
		t.Fatal("manifest is empty")
	}
	entries := make(map[string]string, len(lines))
	paths := make([]string, 0, len(lines))
	for i, line := range lines {
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 || len(parts[0]) != 64 {
			t.Fatalf("manifest line %d malformed: %q", i+1, line)
		}
		if _, err := hex.DecodeString(parts[0]); err != nil || parts[0] != strings.ToLower(parts[0]) {
			t.Fatalf("manifest line %d invalid lowercase sha256: %q", i+1, parts[0])
		}
		rel := parts[1]
		if strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") || strings.Contains(rel, "\\") {
			t.Fatalf("manifest line %d unsafe path: %q", i+1, rel)
		}
		if strings.HasSuffix(rel, ".ziphash") || strings.HasSuffix(rel, ".lock") {
			t.Fatalf("manifest line %d must not list transient file %q", i+1, rel)
		}
		if _, dup := entries[rel]; dup {
			t.Fatalf("manifest line %d duplicate path: %q", i+1, rel)
		}
		entries[rel] = parts[0]
		paths = append(paths, rel)
	}
	if !sort.StringsAreSorted(paths) {
		t.Fatal("manifest paths are not sorted in byte order")
	}

	rawGoSum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatalf("read go.sum: %v", err)
	}
	for _, raw := range strings.Split(string(rawGoSum), "\n") {
		fields := strings.Fields(raw)
		if len(fields) != 3 {
			continue
		}
		mod, ver := fields[0], fields[1]
		ext := ".zip"
		if strings.HasSuffix(ver, "/go.mod") {
			ver = strings.TrimSuffix(ver, "/go.mod")
			ext = ".mod"
		}
		escMod, escVer := escapeModPath(mod), escapeModPath(ver)
		need := filepath.ToSlash(filepath.Join("cache/download", escMod, "@v", escVer+ext))
		if _, ok := entries[need]; !ok {
			t.Errorf("go.sum input missing from test/mobile_bind_inputs.sha256: %s", need)
		}
		needInfo := filepath.ToSlash(filepath.Join("cache/download", escMod, "@v", escVer+".info"))
		if _, ok := entries[needInfo]; !ok {
			t.Errorf("go.sum module .info missing from test/mobile_bind_inputs.sha256: %s", needInfo)
		}
	}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func writeFilePerm(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatal(err)
	}
}

type markerState int

const (
	markerAbsent markerState = iota
	markerPresent
	markerObservationError
)

func readGomobileMarker(path string) (markerState, string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return markerAbsent, "", nil
		}
		return markerObservationError, "", err
	}
	if !fi.Mode().IsRegular() {
		return markerObservationError, "", fmt.Errorf("marker %s is not a regular file (mode %s)", path, fi.Mode())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return markerObservationError, "", err
	}
	return markerPresent, strings.TrimSpace(string(raw)), nil
}

func TestReadGomobileMarkerDistinguishesAbsentPresentAndUnreadable(t *testing.T) {
	base := t.TempDir()
	presentPath := filepath.Join(base, "present.marker")
	writeFilePerm(t, presentPath, []byte("  GOWORK=off GOENV=off\n"), 0o644)

	t.Run("absent_path", func(t *testing.T) {
		absentPath := filepath.Join(base, "absent.marker")
		if state, body, err := readGomobileMarker(absentPath); state != markerAbsent || body != "" || err != nil {
			t.Fatalf("absent marker: got state=%v body=%q err=%v, want markerAbsent", state, body, err)
		}
	})

	t.Run("readable_regular_file", func(t *testing.T) {
		if state, body, err := readGomobileMarker(presentPath); state != markerPresent || body != "GOWORK=off GOENV=off" || err != nil {
			t.Fatalf("present marker: got state=%v body=%q err=%v, want markerPresent", state, body, err)
		}
	})

	t.Run("directory_at_marker_path", func(t *testing.T) {
		dirPath := filepath.Join(base, "dir-as-marker")
		if err := os.Mkdir(dirPath, 0o755); err != nil {
			t.Fatal(err)
		}
		if state, body, err := readGomobileMarker(dirPath); state != markerObservationError || body != "" || err == nil {
			t.Fatalf("directory at marker path: got state=%v body=%q err=%v, want markerObservationError", state, body, err)
		}
	})

	t.Run("broken_symlink_at_marker_path", func(t *testing.T) {
		brokenLink := filepath.Join(base, "broken.marker")
		if err := os.Symlink(filepath.Join(base, "does-not-exist"), brokenLink); err != nil {
			t.Fatal(err)
		}
		if state, body, err := readGomobileMarker(brokenLink); state != markerObservationError || body != "" || err == nil {
			t.Fatalf("broken symlink at marker path: got state=%v body=%q err=%v, want markerObservationError", state, body, err)
		}
	})

	t.Run("non_directory_parent", func(t *testing.T) {
		notDirChild := filepath.Join(presentPath, "child.marker")
		if state, body, err := readGomobileMarker(notDirChild); state != markerObservationError || body != "" || err == nil {
			t.Fatalf("non-directory parent at marker path: got state=%v body=%q err=%v, want markerObservationError", state, body, err)
		}
	})

	t.Run("unreadable_0000_regular_file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("requires non-root euid: root bypasses mode 0000 read permissions")
		}
		unreadablePath := filepath.Join(base, "unreadable.marker")
		writeFilePerm(t, unreadablePath, []byte("GOWORK=off\n"), 0o000)
		t.Cleanup(func() { _ = os.Chmod(unreadablePath, 0o600) })
		if state, body, err := readGomobileMarker(unreadablePath); state != markerObservationError || body != "" || err == nil {
			t.Fatalf("unreadable 0000 marker: got state=%v body=%q err=%v, want markerObservationError", state, body, err)
		}
	})
}

func TestMobileBindPinsPreBindControlsSpaceSafetyAndProbe(t *testing.T) {
	realPython, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not on PATH")
	}
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	pinsScript := filepath.Join(repoRoot, "test", "mobile_bind_pins.sh")
	seedScript := filepath.Join(repoRoot, "test", "mobile_bind_seed.sh")

	base := t.TempDir()
	srcCache := filepath.Join(base, "src-cache")
	fileA := "cache/download/example.invalid/mod/@v/v1.0.0.mod"
	fileB := "cache/download/example.invalid/mod/@v/v1.0.0.info"
	dataA := []byte("module example.invalid/mod\n\ngo 1.27\n")
	dataB := []byte(`{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}` + "\n")
	writeFilePerm(t, filepath.Join(srcCache, fileA), dataA, 0o644)
	writeFilePerm(t, filepath.Join(srcCache, fileB), dataB, 0o644)

	writeFilePerm(t, filepath.Join(srcCache, "cache/download/example.invalid/extra/@v/v9.9.9.mod"), []byte("module extra\n"), 0o644)

	manifestPath := filepath.Join(base, "inputs.sha256")
	manifestText := fmt.Sprintf("%s  %s\n%s  %s\n", sha256Hex(dataB), fileB, sha256Hex(dataA), fileA)
	writeFilePerm(t, manifestPath, []byte(manifestText), 0o644)

	gosumLine := "example.invalid/mod v1.0.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	gosumPath := filepath.Join(base, "go.sum")
	writeFilePerm(t, gosumPath, []byte(gosumLine+"\n"), 0o644)

	seeded := filepath.Join(base, "seeded-cache")
	cmdSeed := exec.Command("sh", seedScript, srcCache, seeded, manifestPath)
	if out, err := cmdSeed.CombinedOutput(); err != nil {
		t.Fatalf("mobile_bind_seed.sh failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(seeded, "cache/download/example.invalid/extra/@v/v9.9.9.mod")); !os.IsNotExist(err) {
		t.Fatalf("mobile_bind_seed.sh copied unlisted file from source cache: %v", err)
	}
	if out, err := exec.Command("sh", seedScript, srcCache, seeded, manifestPath).CombinedOutput(); err == nil {
		t.Fatalf("mobile_bind_seed.sh allowed non-empty destination:\n%s", out)
	}

	binDir := filepath.Join(base, "bin")
	pyWrapper := fmt.Sprintf(`#!/bin/sh
if [ "${1:-}" = "-I" ] && [ "${2:-}" = "-c" ] && [ -n "${FAKE_PROBE:-}" ]; then
  printf '%%s\n' "$FAKE_PROBE"
  exit 0
fi
exec %q "$@"
`, realPython)
	writeFilePerm(t, filepath.Join(binDir, "python3"), []byte(pyWrapper), 0o755)

	gomobileStub := `#!/bin/sh
set -eu
if [ -n "${GOMOBILE_MARKER:-}" ]; then
  printf 'GOWORK=%s GOENV=%s GOFLAGS=%s GOPROXY=%s GOSUMDB=%s GOPRIVATE=%s GONOPROXY=%s GONOSUMDB=%s GOTOOLCHAIN=%s\n' \
    "${GOWORK:-}" "${GOENV:-}" "${GOFLAGS:-}" "${GOPROXY:-}" "${GOSUMDB:-}" \
    "${GOPRIVATE:-}" "${GONOPROXY:-}" "${GONOSUMDB:-}" "${GOTOOLCHAIN:-}" > "$GOMOBILE_MARKER"
fi
w=$(mktemp -d "${TMPDIR%/}/gomobile work.XXXXXX")
mkdir -p "$w/gobind"
if [ "${FAKE_EMPTY_GOSUM:-}" = "1" ]; then
  printf '   \n\n' > "$w/gobind/go.sum"
else
  printf '%s\n' "$FAKE_GOSUM_LINE" > "$w/gobind/go.sum"
fi
if [ "${FAKE_UNREADABLE_WORK_SUBDIR:-}" = "1" ]; then
  mkdir -p "$w/locked-subdir"
  chmod 000 "$w/locked-subdir"
fi
printf 'WORK=%s\n' "$w"
`
	writeFilePerm(t, filepath.Join(binDir, "gomobile"), []byte(gomobileStub), 0o755)

	runPinsInDir := func(t *testing.T, dir, cacheDir, tmpDir, probe, reqOffline, gosumLineOut string, extraEnv []string) (string, bool, string, error) {
		t.Helper()
		marker := filepath.Join(t.TempDir(), "gomobile.called")
		outTarget := filepath.Join(t.TempDir(), "out.xcframework")
		cmd := exec.Command("sh", pinsScript, outTarget, "-target=ios")
		cmd.Dir = dir
		env := []string{
			"PATH=" + binDir + ":" + os.Getenv("PATH"),
			"TMPDIR=" + tmpDir,
			"GOMODCACHE=" + cacheDir,
			"AII_BIND_INPUTS=" + manifestPath,
			"AII_BIND_GOSUM=" + gosumPath,
			"AII_BIND_REQUIRE_OFFLINE=" + reqOffline,
			"FAKE_PROBE=" + probe,
			"FAKE_GOSUM_LINE=" + gosumLineOut,
			"GOMOBILE_MARKER=" + marker,
		}
		env = append(env, extraEnv...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		state, observedEnv, markerErr := readGomobileMarker(marker)
		if state == markerObservationError {
			t.Fatalf("observe gomobile marker %s: %v", marker, markerErr)
		}
		return string(out), state == markerPresent, observedEnv, err
	}
	runPinsExtra := func(t *testing.T, cacheDir, tmpDir, probe, reqOffline, gosumLineOut string, extraEnv []string) (string, bool, string, error) {
		t.Helper()
		return runPinsInDir(t, repoRoot, cacheDir, tmpDir, probe, reqOffline, gosumLineOut, extraEnv)
	}

	spaceTmp := filepath.Join(base, "tmp with spaces")
	if err := os.MkdirAll(spaceTmp, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("positive_under_spaces_ENETUNREACH_and_hostile_ambient_go_env", func(t *testing.T) {
		absentHostile := filepath.Join(t.TempDir(), "absent-hostile")
		extra := []string{
			"GOWORK=" + filepath.Join(absentHostile, "rogue", "go.work"),
			"GOENV=" + filepath.Join(absentHostile, "rogue", "go.env"),
			"GOFLAGS=-overlay=" + filepath.Join(absentHostile, "overlay.json") + " -modfile=" + filepath.Join(absentHostile, "go.mod"),
			"GOPRIVATE=*",
			"GONOPROXY=*",
			"GONOSUMDB=*",
			"GOTOOLCHAIN=auto",
		}
		out, called, observedEnv, err := runPinsExtra(t, seeded, spaceTmp, "ENETUNREACH", "1", gosumLine, extra)
		if err != nil {
			t.Fatalf("expected pass under ENETUNREACH + spaces: %v\n%s", err, out)
		}
		if !called {
			t.Fatalf("expected gomobile to be invoked:\n%s", out)
		}
		wantEnv := "GOWORK=off GOENV=off GOFLAGS= GOPROXY=off GOSUMDB=off GOPRIVATE= GONOPROXY= GONOSUMDB= GOTOOLCHAIN=local"
		if observedEnv != wantEnv {
			t.Fatalf("gomobile saw isolated env %q, want %q", observedEnv, wantEnv)
		}
		if !strings.Contains(out, "no network (ENETUNREACH)") || !strings.Contains(out, "every one pinned") {
			t.Fatalf("unexpected output:\n%s", out)
		}
	})

	t.Run("control_listed_hash_changed_stops_before_gomobile", func(t *testing.T) {
		badCache := filepath.Join(t.TempDir(), "bad-hash-cache")
		if out, err := exec.Command("sh", seedScript, srcCache, badCache, manifestPath).CombinedOutput(); err != nil {
			t.Fatalf("seed: %v\n%s", err, out)
		}
		writeFilePerm(t, filepath.Join(badCache, fileA), append(append([]byte{}, dataA...), '\n'), 0o644)
		out, called, _, err := runPinsExtra(t, badCache, spaceTmp, "ENETUNREACH", "1", gosumLine, nil)
		if err == nil {
			t.Fatalf("expected failure on modified listed file:\n%s", out)
		}
		if called {
			t.Fatalf("gomobile was invoked despite SHA-256 mismatch:\n%s", out)
		}
		if !strings.Contains(out, "SHA-256 mismatch") || !strings.Contains(out, fileA) {
			t.Fatalf("failure must name modified file %s:\n%s", fileA, out)
		}
	})

	t.Run("control_unlisted_file_added_stops_before_gomobile", func(t *testing.T) {
		badCache := filepath.Join(t.TempDir(), "unlisted-cache")
		if out, err := exec.Command("sh", seedScript, srcCache, badCache, manifestPath).CombinedOutput(); err != nil {
			t.Fatalf("seed: %v\n%s", err, out)
		}
		unlisted := "cache/download/example.invalid/rogue/@v/v0.0.1.mod"
		writeFilePerm(t, filepath.Join(badCache, unlisted), []byte("module rogue\n"), 0o644)
		out, called, _, err := runPinsExtra(t, badCache, spaceTmp, "ENETUNREACH", "1", gosumLine, nil)
		if err == nil {
			t.Fatalf("expected failure on unlisted file:\n%s", out)
		}
		if called {
			t.Fatalf("gomobile was invoked despite unlisted cache file:\n%s", out)
		}
		if !strings.Contains(out, "unlisted file") || !strings.Contains(out, unlisted) {
			t.Fatalf("failure must name unlisted file %s:\n%s", unlisted, out)
		}
	})

	t.Run("control_unreadable_cache_dir_stops_before_gomobile", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("requires non-root user so chmod 000 blocks directory read")
		}
		badCache := filepath.Join(t.TempDir(), "unreadable-cache")
		if out, err := exec.Command("sh", seedScript, srcCache, badCache, manifestPath).CombinedOutput(); err != nil {
			t.Fatalf("seed: %v\n%s", err, out)
		}
		locked := filepath.Join(badCache, "cache", "download", "unreadable-subtree")
		if err := os.MkdirAll(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(locked, 0o700)
		out, called, _, err := runPinsExtra(t, badCache, spaceTmp, "ENETUNREACH", "1", gosumLine, nil)
		if err == nil {
			t.Fatalf("expected failure on unreadable cache directory:\n%s", out)
		}
		if called {
			t.Fatalf("gomobile was invoked despite incomplete cache inventory:\n%s", out)
		}
		if !strings.Contains(out, "cannot scan bind cache directory") || !strings.Contains(out, "unreadable-subtree") {
			t.Fatalf("failure must name unscanned cache path:\n%s", out)
		}
	})

	t.Run("control_local_replace_escape_alternative_formatting_stops_before_gomobile", func(t *testing.T) {
		parent := t.TempDir()
		outside := filepath.Join(parent, "outside-dep")
		rogueRepo := filepath.Join(parent, "repo")
		writeFilePerm(t, filepath.Join(outside, "go.mod"), []byte("module example.invalid/mod\n\ngo 1.27\n"), 0o644)

		writeFilePerm(t, filepath.Join(rogueRepo, "go.mod"), []byte("module github.com/aiii-dot-id/aii-os\n\ngo 1.27\n\nreplace(\n\t\"example.invalid/mod\"\t=>\t\"../outside-dep\" // comment\n)\n"), 0o644)
		out, called, _, err := runPinsInDir(t, rogueRepo, seeded, spaceTmp, "ENETUNREACH", "1", gosumLine, nil)
		if err == nil {
			t.Fatalf("expected failure on local replace escaping tree:\n%s", out)
		}
		if called {
			t.Fatalf("gomobile was invoked despite escaping local replace:\n%s", out)
		}
		if !strings.Contains(out, "local replace escapes frozen tree") {
			t.Fatalf("failure must name escaping local replace:\n%s", out)
		}
	})

	t.Run("control_missing_or_wrong_gomod_stops_before_gomobile", func(t *testing.T) {
		emptyDir := t.TempDir()
		out, called, _, err := runPinsInDir(t, emptyDir, seeded, spaceTmp, "ENETUNREACH", "1", gosumLine, nil)
		if err == nil || called || !strings.Contains(out, "no go.mod") {
			t.Fatalf("expected missing go.mod refusal before gomobile (called=%v):\n%s", called, out)
		}
		wrongModDir := t.TempDir()
		writeFilePerm(t, filepath.Join(wrongModDir, "go.mod"), []byte("module example.invalid/wrong\n\ngo 1.27\n"), 0o644)
		out, called, _, err = runPinsInDir(t, wrongModDir, seeded, spaceTmp, "ENETUNREACH", "1", gosumLine, nil)
		if err == nil || called || !strings.Contains(out, "unexpected root module") {
			t.Fatalf("expected wrong root module refusal before gomobile (called=%v):\n%s", called, out)
		}
	})

	t.Run("control_empty_gosum_records_fails_post_bind", func(t *testing.T) {
		out, called, _, err := runPinsExtra(t, seeded, spaceTmp, "ENETUNREACH", "1", "", []string{"FAKE_EMPTY_GOSUM=1"})
		if err == nil || !called {
			t.Fatalf("expected post-bind failure on zero go.sum records (called=%v):\n%s", called, out)
		}
		if !strings.Contains(out, "wrote zero go.sum records") {
			t.Fatalf("expected zero-record failure diagnostic:\n%s", out)
		}
	})

	t.Run("control_unreadable_work_dir_fails_post_bind", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("requires non-root user so chmod 000 blocks directory read")
		}
		out, called, _, err := runPinsExtra(t, seeded, spaceTmp, "ENETUNREACH", "1", gosumLine, []string{"FAKE_UNREADABLE_WORK_SUBDIR=1"})
		if err == nil || !called {
			t.Fatalf("expected post-bind failure on unreadable work subdir (called=%v):\n%s", called, out)
		}
		if !strings.Contains(out, "cannot scan bind work directory") || !strings.Contains(out, "locked-subdir") {
			t.Fatalf("failure must name unscanned work path:\n%s", out)
		}
	})

	t.Run("control_unpinned_gosum_line_under_spaces_fails", func(t *testing.T) {
		extraLine := "example.invalid/unpinned v0.1.0/go.mod h1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB="
		out, called, _, err := runPinsExtra(t, seeded, spaceTmp, "ENETUNREACH", "1", extraLine, nil)
		if err == nil || !called {
			t.Fatalf("expected post-bind go.sum failure (called=%v):\n%s", called, out)
		}
		if !strings.Contains(out, extraLine) {
			t.Fatalf("expected unpinned line in failure:\n%s", out)
		}
	})

	t.Run("probe_distinguishes_sandbox_EPERM_EACCES_vs_reachable_network", func(t *testing.T) {
		for _, code := range []string{"EPERM", "EACCES"} {
			out, called, _, err := runPinsExtra(t, seeded, spaceTmp, code, "1", gosumLine, nil)
			if err == nil || called {
				t.Fatalf("AII_BIND_REQUIRE_OFFLINE=1 must reject %s before gomobile (called=%v):\n%s", code, called, out)
			}
			if !strings.Contains(out, "sandbox/policy refusal, not ENETUNREACH") || !strings.Contains(out, code) {
				t.Fatalf("expected sandbox/policy refusal classification for %s:\n%s", code, out)
			}
			out, called, _, err = runPinsExtra(t, seeded, spaceTmp, code, "0", gosumLine, nil)
			if err != nil || !called {
				t.Fatalf("non-gate run under %s should succeed with explicit notice: %v\n%s", code, err, out)
			}
			if !strings.Contains(out, "SANDBOX/POLICY REFUSED ("+code+", NOT ENETUNREACH)") {
				t.Fatalf("expected SANDBOX/POLICY REFUSED classification for %s:\n%s", code, out)
			}
		}
		out, called, _, err := runPinsExtra(t, seeded, spaceTmp, "CONNECTED", "1", gosumLine, nil)
		if err == nil || called {
			t.Fatalf("AII_BIND_REQUIRE_OFFLINE=1 must reject CONNECTED before gomobile (called=%v):\n%s", called, out)
		}
		out, called, _, err = runPinsExtra(t, seeded, spaceTmp, "CONNECTED", "0", gosumLine, nil)
		if err != nil || !called {
			t.Fatalf("non-gate run under CONNECTED should print NOT OFFLINE: %v\n%s", err, out)
		}
		if !strings.Contains(out, "NOT OFFLINE (network reachable or unblocked)") {
			t.Fatalf("expected NOT OFFLINE classification for CONNECTED:\n%s", out)
		}
	})
}
