package helpertest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	sampleCommitA = "3c11cdbe9f2ddd37d1331bfb5dbf5d7c96bce3aa"
	sampleCommitB = "1111111111111111111111111111111111111111"
)

func setProvenanceEnv(t *testing.T, st StagedDir) {
	t.Helper()
	t.Setenv(EnvDir, st.Dir)
	t.Setenv(EnvCommit, st.Commit)
	t.Setenv(EnvManifestSHA256, st.ManifestSHA256)
}

func TestResolveUnsetUsesDefaultBuildPath(t *testing.T) {
	t.Setenv(EnvDir, "dummy")
	if err := os.Unsetenv(EnvDir); err != nil {
		t.Fatal(err)
	}
	sel, used, err := Resolve("fakechild")
	if err != nil || used || sel != nil {
		t.Fatalf("unset %s: got (%v, %v, %v), want (nil, false, nil)", EnvDir, sel, used, err)
	}
}

func TestResolveValidHelpersAndFormatLog(t *testing.T) {
	st := StageDir(t, sampleCommitA, "aii-plugin-worker", "fakechild", "aii")
	setProvenanceEnv(t, st)
	sel, used, err := Resolve("aii-plugin-worker", "fakechild", "aii")
	if err != nil || !used || sel == nil {
		t.Fatalf("valid resolve failed: sel=%v used=%v err=%v", sel, used, err)
	}
	if sel.Commit != sampleCommitA || sel.ManifestSHA256 != st.ManifestSHA256 {
		t.Fatalf("unexpected provenance: commit=%q manifest=%q", sel.Commit, sel.ManifestSHA256)
	}
	for _, name := range []string{"aii-plugin-worker", "fakechild", "aii"} {
		if sel.Paths[name] != st.Files[name] {
			t.Errorf("path[%s]=%q, want %q", name, sel.Paths[name], st.Files[name])
		}
		if sel.Digests[name] != st.Digests[PlatformName(name)] {
			t.Errorf("digest[%s]=%q, want %q", name, sel.Digests[name], st.Digests[PlatformName(name)])
		}
	}
	line := FormatLog("pluginhost", sel, "aii-plugin-worker", "fakechild", "aii")
	for _, want := range []string{"mode=prebuilt", sampleCommitA, st.ManifestSHA256, sel.Digests["fakechild"]} {
		if !strings.Contains(line, want) {
			t.Errorf("FormatLog missing %q: %q", want, line)
		}
	}
}

func TestResolveBuildStampLocksProvenance(t *testing.T) {
	st := StageDir(t, sampleCommitA, "fakechild")
	origCommit, origManifest := buildCommit, buildManifestSHA256
	t.Cleanup(func() {
		buildCommit = origCommit
		buildManifestSHA256 = origManifest
	})
	buildCommit = st.Commit
	buildManifestSHA256 = st.ManifestSHA256

	t.Setenv(EnvDir, st.Dir)
	t.Setenv(EnvCommit, "x")
	t.Setenv(EnvManifestSHA256, "x")
	if err := os.Unsetenv(EnvCommit); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(EnvManifestSHA256); err != nil {
		t.Fatal(err)
	}
	if _, used, err := Resolve("fakechild"); !used || err != nil {
		t.Fatalf("build-stamped resolve with EnvDir alone failed: used=%v err=%v", used, err)
	}

	t.Setenv(EnvCommit, sampleCommitB)
	if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "disagrees with build-stamped") {
		t.Fatalf("conflicting env commit must fail closed: used=%v err=%v", used, err)
	}
}

func TestResolveFailsClosedOnBadInputs(t *testing.T) {
	t.Run("empty_env", func(t *testing.T) {
		t.Setenv(EnvDir, "   ")
		if _, used, err := Resolve("fakechild"); !used || err == nil {
			t.Fatalf("empty env must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("missing_expected_provenance", func(t *testing.T) {
		st := StageDir(t, sampleCommitA, "fakechild")
		t.Setenv(EnvDir, st.Dir)
		t.Setenv(EnvCommit, "x")
		t.Setenv(EnvManifestSHA256, "x")
		_ = os.Unsetenv(EnvCommit)
		_ = os.Unsetenv(EnvManifestSHA256)
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "missing expected") {
			t.Fatalf("unpinned manifest must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("wrong_commit_with_matching_hashes", func(t *testing.T) {
		stB := StageDir(t, sampleCommitB, "fakechild")
		t.Setenv(EnvDir, stB.Dir)
		t.Setenv(EnvCommit, sampleCommitA)
		t.Setenv(EnvManifestSHA256, stB.ManifestSHA256)
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "does not match expected commit") {
			t.Fatalf("wrong commit must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("wrong_manifest_digest_with_matching_hashes", func(t *testing.T) {
		stA := StageDir(t, sampleCommitA, "fakechild")
		t.Setenv(EnvDir, stA.Dir)
		t.Setenv(EnvCommit, stA.Commit)
		t.Setenv(EnvManifestSHA256, strings.Repeat("f", 64))
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "manifest sha256 mismatch") {
			t.Fatalf("wrong manifest digest must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("wrong_target_os", func(t *testing.T) {
		st := StageDir(t, sampleCommitA, "fakechild")
		otherOS := "windows"
		if runtime.GOOS == "windows" {
			otherOS = "linux"
		}
		p := filepath.Join(st.Dir, ManifestName)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		bad := strings.Replace(string(raw), "goos="+runtime.GOOS, "goos="+otherOS, 1)
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		badHex, err := hashFile(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(EnvDir, st.Dir)
		t.Setenv(EnvCommit, st.Commit)
		t.Setenv(EnvManifestSHA256, badHex)
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "does not match runtime") {
			t.Fatalf("wrong goos must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("missing_helper_in_manifest", func(t *testing.T) {
		st := StageDir(t, sampleCommitA, "aii")
		setProvenanceEnv(t, st)
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "missing from") {
			t.Fatalf("unlisted helper must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("missing_helper_on_disk", func(t *testing.T) {
		st := StageDir(t, sampleCommitA, "fakechild")
		if err := os.Remove(st.Files["fakechild"]); err != nil {
			t.Fatal(err)
		}
		setProvenanceEnv(t, st)
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "stat helper") {
			t.Fatalf("missing file must fail closed, got used=%v err=%v", used, err)
		}
	})
	t.Run("digest_mismatch", func(t *testing.T) {
		st := StageDir(t, sampleCommitA, "fakechild")
		if err := os.WriteFile(st.Files["fakechild"], []byte("tampered"), 0o700); err != nil {
			t.Fatal(err)
		}
		setProvenanceEnv(t, st)
		if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("mismatch must fail closed, got used=%v err=%v", used, err)
		}
	})
	if runtime.GOOS != "windows" {
		t.Run("symlink_helper_refused", func(t *testing.T) {
			st := StageDir(t, sampleCommitA, "fakechild")
			target := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.WriteFile(target, []byte("prebuilt-fixture-"+sampleCommitA+"-fakechild\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(st.Files["fakechild"]); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, st.Files["fakechild"]); err != nil {
				t.Fatal(err)
			}
			setProvenanceEnv(t, st)
			if _, used, err := Resolve("fakechild"); !used || err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("symlink helper must fail closed, got used=%v err=%v", used, err)
			}
		})
	}
}

func TestWithoutEnvStripsAllSelectorsCaseInsensitively(t *testing.T) {
	in := []string{
		"FOO=1",
		EnvDir + "=/tmp/a",
		strings.ToLower(EnvCommit) + "=" + sampleCommitA,
		EnvManifestSHA256 + "=" + strings.Repeat("a", 64),
		"BAR=2",
	}
	got := WithoutEnv(in)
	if len(got) != 2 || got[0] != "FOO=1" || got[1] != "BAR=2" {
		t.Fatalf("WithoutEnv=%v, want [FOO=1 BAR=2]", got)
	}
}

func TestCopyPlacesTheVerifiedHelperInTheTestsFolder(t *testing.T) {
	t.Setenv(EnvDir, "dummy")
	if err := os.Unsetenv(EnvDir); err != nil {
		t.Fatal(err)
	}
	if got, used, err := Copy("wallprobe", t.TempDir()); got != "" || used || err != nil {
		t.Fatalf("unset %s: got (%q, %v, %v), want (\"\", false, nil)", EnvDir, got, used, err)
	}
	st := StageDir(t, sampleCommitA, "wallprobe")
	setProvenanceEnv(t, st)
	dir := t.TempDir()
	got, used, err := Copy("wallprobe", dir)
	if err != nil || !used || got != filepath.Join(dir, PlatformName("wallprobe")) {
		t.Fatalf("valid copy: got (%q, %v, %v)", got, used, err)
	}
	if h, err := hashFile(got); err != nil || h != st.Digests[PlatformName("wallprobe")] {
		t.Fatalf("copied bytes: sha256 %s err %v, want %s", h, err, st.Digests[PlatformName("wallprobe")])
	}
	if _, used, err := Copy("wallprobe", dir); !used || err == nil || !strings.Contains(err.Error(), "copy helper") {
		t.Fatalf("a second copy over the first must fail closed: used=%v err=%v", used, err)
	}
	if err := os.WriteFile(st.Files["wallprobe"], []byte("tampered"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, used, err := Copy("wallprobe", t.TempDir()); !used || err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("a tampered helper must fail closed: used=%v err=%v", used, err)
	}
}

func TestGoTripwireRecordsZeroArgInvocation(t *testing.T) {
	trip := NewGoTripwire(t)
	trip.Setenv(t)
	trip.AssertUnused(t)

	out, err := exec.Command("go").CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 99 {
		t.Fatalf("zero-arg go tripwire err=%v out=%s, want exit 99", err, out)
	}
	got := readTripwireLog(t, trip.LogPath, true)
	if !strings.Contains(got, "INVOKED") {
		t.Fatalf("zero-arg go tripwire log=%q, want INVOKED marker", got)
	}

	if err := os.WriteFile(trip.LogPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if emptyGot := readTripwireLog(t, trip.LogPath, false); emptyGot == "" {
		t.Fatalf("existing empty tripwire log returned empty string")
	}
}
