package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Published docs and packaging scripts must not falsely claim that the
// platform_release signing key is held air-gapped offline or never reaches a
// build host while signing runs on the release host in an operator ceremony.
func checkReleaseKeyCustodyDoc(path, content string) []string {
	// Normalize whitespace so line-wrapped assertions (e.g. "signing\nis offline")
	// cannot slip past phrase checks.
	norm := strings.ToLower(strings.Join(strings.Fields(content), " "))

	var target string
	switch path {
	case "rulings.md":
		// Scope the check in a rulings fixture to the R188 section so
		// historical superseded record entries are not altered.
		const startMarker = "## r188 —"
		const endMarker = "## r189 —"
		i := strings.Index(norm, startMarker)
		if i < 0 {
			return []string{"rulings.md: missing R188 section"}
		}
		rest := norm[i:]
		if j := strings.Index(rest, endMarker); j > 0 {
			rest = rest[:j]
		}
		target = rest
	default:
		target = norm
	}

	forbidden := []string{
		"never reaches a build host",
		"keeping the signing key offline",
		"signing is offline",
		"made offline",
	}
	var problems []string
	for _, phrase := range forbidden {
		if strings.Contains(target, phrase) {
			problems = append(problems, fmt.Sprintf("%s: still claims %q", path, phrase))
		}
	}
	if !strings.Contains(target, "release host") {
		problems = append(problems, fmt.Sprintf("%s: does not state current release-host key custody", path))
	}
	return problems
}

func TestPublishedDocsMatchReleaseKeyCustodyTruth(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	files := []string{
		"packaging/README.md",
		"packaging/release.sh",
	}
	for _, rel := range files {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for _, p := range checkReleaseKeyCustodyDoc(rel, string(raw)) {
			t.Error(p)
		}
	}

	// Discrimination controls: the checker must reject each legacy false line
	// (including wrapped lines) and accept an honest statement.
	t.Run("fixture_discrimination", func(t *testing.T) {
		badCases := []struct {
			path    string
			content string
		}{
			{"rulings.md", "## R188 — title\n(two post-quantum signatures, made offline; the root never reaches a build host)\n## R189 — next"},
			{"threat-model-updates.md", "Mitigated by keeping the signing key offline and rotating on compromise."},
			{"packaging/README.md", "The installers are built by hand and signing\nis offline because the platform_release key is held by AIII."},
			{"packaging/release.sh", "# WHY IT STOPS TWICE: signing is offline by doctrine (the\n# platform_release key is held by AIII and never reaches a build host),"},
		}
		for _, tc := range badCases {
			if probs := checkReleaseKeyCustodyDoc(tc.path, tc.content); len(probs) == 0 {
				t.Errorf("checker accepted stale assertion for %s: %q", tc.path, tc.content)
			}
		}
		good := "Signing runs outside CI in an operator-confirmed ceremony on the release host."
		if probs := checkReleaseKeyCustodyDoc("packaging/README.md", good); len(probs) != 0 {
			t.Errorf("checker rejected honest custody text: %v", probs)
		}
	})
}
