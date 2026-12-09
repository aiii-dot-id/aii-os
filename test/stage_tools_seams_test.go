//go:build !windows

package test

import (
	"debug/buildinfo"
	"os"
	"strings"
	"testing"
)

func TestTheSuitesSeamToolsCarryTheirSeams(t *testing.T) {
	for _, tool := range []struct{ env, tag string }{
		{"AII_SCOPEDECIDE", "scopedecideseams"},
		{"AII_HANDOVER", "handoverseams"},
	} {
		path := os.Getenv(tool.env)
		if path == "" {
			t.Errorf("%s names no copy: the suite's stage programs were not built", tool.env)
			continue
		}
		info, err := buildinfo.ReadFile(path)
		if err != nil {
			t.Errorf("%s names %s, whose build cannot be read: %v", tool.env, path, err)
			continue
		}
		tagged := false
		for _, s := range info.Settings {
			if s.Key == "-tags" {
				for _, tag := range strings.Split(s.Value, ",") {
					tagged = tagged || tag == tool.tag
				}
			}
		}
		if !tagged {
			t.Errorf("%s names %s, built without the %s tag: the fixtures' planted faults would not fire", tool.env, path, tool.tag)
		}
	}
}
