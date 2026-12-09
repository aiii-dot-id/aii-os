package version

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type sharedVersionVectors struct {
	Schema               string     `json:"schema"`
	CutGrammarRegex      string     `json:"cut_grammar_regex"`
	Ordered              []string   `json:"ordered"`
	CutValid             []string   `json:"cut_valid"`
	CutRefused           []string   `json:"cut_refused"`
	ReadOnlyValid        []string   `json:"read_only_valid"`
	ReadOnlyOrderedPairs [][]string `json:"read_only_ordered_pairs"`
}

func loadVersionOrderVectors(t *testing.T) sharedVersionVectors {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "version_order.json"))
	if err != nil {
		t.Fatalf("read testdata/version_order.json: %v", err)
	}
	var v sharedVersionVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("parse testdata/version_order.json: %v", err)
	}
	return v
}

func TestVersionOrderSharedVectors(t *testing.T) {
	vec := loadVersionOrderVectors(t)
	if reCutVersion.String() != vec.CutGrammarRegex {
		t.Fatalf("reCutVersion = %q, want %q from testdata/version_order.json", reCutVersion.String(), vec.CutGrammarRegex)
	}

	for _, v := range append(append([]string{}, vec.Ordered...), vec.CutValid...) {
		if !ValidCut(v) {
			t.Errorf("ValidCut(%q) = false, want true", v)
		}
		if !Valid(v) {
			t.Errorf("Valid(%q) = false, want true", v)
		}
	}
	for _, bad := range vec.CutRefused {
		if ValidCut(bad) {
			t.Errorf("ValidCut(%q) = true, want false", bad)
		}
	}
	for _, ro := range vec.ReadOnlyValid {
		if !Valid(ro) {
			t.Errorf("Valid(%q) = false, want true (historical read-only SemVer)", ro)
		}
		if ValidCut(ro) {
			t.Errorf("ValidCut(%q) = true, want false (refused for new cuts)", ro)
		}
	}

	for i := 0; i < len(vec.Ordered); i++ {
		if got := Compare(vec.Ordered[i], vec.Ordered[i]); got != 0 {
			t.Errorf("Compare(%q, %q) = %d, want 0", vec.Ordered[i], vec.Ordered[i], got)
		}
		for j := i + 1; j < len(vec.Ordered); j++ {
			a, b := vec.Ordered[i], vec.Ordered[j]
			if got := Compare(a, b); got >= 0 {
				t.Errorf("Compare(%q, %q) = %d, want < 0", a, b, got)
			}
			if got := Compare(b, a); got <= 0 {
				t.Errorf("Compare(%q, %q) = %d, want > 0", b, a, got)
			}
		}
	}
	for _, pair := range vec.ReadOnlyOrderedPairs {
		if len(pair) != 2 {
			t.Fatalf("malformed read_only_ordered_pairs entry: %v", pair)
		}
		if got := Compare(pair[0], pair[1]); got >= 0 {
			t.Errorf("Compare(%q, %q) = %d, want < 0", pair[0], pair[1], got)
		}
	}
}

func TestVersionOrderMatchesGitAndDpkg(t *testing.T) {
	vec := loadVersionOrderVectors(t)

	t.Run("git_versionsort", func(t *testing.T) {
		gitBin, err := exec.LookPath("git")
		if err != nil {
			t.Skip("git not in PATH")
		}
		repo := t.TempDir()
		run := func(args ...string) string {
			t.Helper()
			cmd := exec.Command(gitBin, append([]string{"-C", repo}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
			return string(out)
		}
		run("init", "-q")
		run("commit", "--allow-empty", "-q", "-m", "root")
		for i := len(vec.Ordered) - 1; i >= 0; i-- {
			run("tag", "v"+vec.Ordered[i])
		}
		out := run("-c", "versionsort.suffix=-", "tag", "--sort=v:refname")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != len(vec.Ordered) {
			t.Fatalf("git tag count = %d, want %d", len(lines), len(vec.Ordered))
		}
		for i, want := range vec.Ordered {
			got := strings.TrimPrefix(lines[i], "v")
			if got != want {
				t.Errorf("git sort[%d] = %q, want %q", i, got, want)
			}
		}
	})

	t.Run("dpkg_compare_versions", func(t *testing.T) {
		dpkgBin, err := exec.LookPath("dpkg")
		if err != nil {
			t.Skip("dpkg not in PATH")
		}
		for i := 0; i+1 < len(vec.Ordered); i++ {
			a := strings.Replace(vec.Ordered[i], "-", "~", 1)
			b := strings.Replace(vec.Ordered[i+1], "-", "~", 1)
			cmd := exec.Command(dpkgBin, "--compare-versions", a, "lt", b)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("dpkg --compare-versions %q lt %q failed: %v %s", a, b, err, out)
			}
		}
	})
}

func TestMacOSBuildDMGPlistVersionContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "packaging", "macos", "build-dmg.sh"))
	if err != nil {
		t.Fatalf("read packaging/macos/build-dmg.sh: %v", err)
	}
	script := string(raw)
	if !strings.Contains(script, "<key>CFBundleVersion</key><string>$VERSION</string>") ||
		!strings.Contains(script, "<key>CFBundleShortVersionString</key><string>$VERSION</string>") {
		t.Fatalf("packaging/macos/build-dmg.sh no longer binds both Info.plist version keys to $VERSION")
	}

	appleRelease := regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	for _, rel := range []string{"0.1.0", "0.2.2", "0.2.3"} {
		if !ValidCut(rel) || !appleRelease.MatchString(rel) {
			t.Errorf("release %q failed Apple period-separated integer release check", rel)
		}
	}
	for _, pre := range []string{"0.1.0-beta.12.1", "0.2.3-m.4", "0.2.3-rc.1"} {
		if !ValidCut(pre) || appleRelease.MatchString(pre) {
			t.Errorf("prerelease %q did not separate cleanly from Apple release form", pre)
		}
	}
}
