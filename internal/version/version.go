package version

import (
	_ "embed"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

var reCutVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(alpha|beta|m|rc)\.(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*))?)?$`)

//go:embed VERSION
var raw string

func Authored() string { return strings.TrimSpace(raw) }

func Valid(v string) bool {
	core := v
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	return strings.Count(core, ".") == 2 && semver.IsValid("v"+v)
}

func ValidCut(v string) bool { return reCutVersion.MatchString(v) }

func Compare(a, b string) int { return semver.Compare("v"+a, "v"+b) }
