package plugincatalog

import (
	"strings"
	"testing"
)

// TestCatalogSupportedByPrereleaseHost pins the three prerelease-host outcomes on host
// 0.2.3-m.1 at the catalog boundary (SupportedBy and SelectForHost), plus
// HostLine and fail-closed unknown refusals.
func TestCatalogSupportedByPrereleaseHost(t *testing.T) {
	if got := HostLine("0.2.3-m.1"); got != "0.2" {
		t.Fatalf("HostLine(0.2.3-m.1) = %q, want 0.2", got)
	}

	makeEntry := func(min, max string) CatalogEntry {
		return CatalogEntry{
			ID:                       "org.example.milestone",
			Version:                  "1.0.0",
			AiiosMinVersion:          min,
			AiiosMaxExclusiveVersion: max,
			Packages: []CatalogPackage{
				{Platform: "macos", Arch: "arm64", URL: "https://example.invalid/pkg.aiiospkg"},
			},
		}
	}

	t.Run("window [0.2.0, 0.3.0) admits 0.2.3-m.1", func(t *testing.T) {
		e := makeEntry("0.2.0", "0.3.0")
		if ok, why := e.SupportedBy("0.2.3-m.1"); !ok {
			t.Fatalf("SupportedBy(0.2.3-m.1) refused [0.2.0, 0.3.0): %s", why)
		}
		idx := &Index{Plugins: []CatalogEntry{e}}
		if _, pkg, err := idx.SelectForHost(e.ID, "macos", "arm64", "0.2.3-m.1"); err != nil || pkg == nil {
			t.Fatalf("SelectForHost refused 0.2.3-m.1 on [0.2.0, 0.3.0): pkg=%v err=%v", pkg, err)
		}
	})

	t.Run("upper-exclusive 0.2.3 admits 0.2.3-m.1", func(t *testing.T) {
		e := makeEntry("0.2.0", "0.2.3")
		if ok, why := e.SupportedBy("0.2.3-m.1"); !ok {
			t.Fatalf("SupportedBy(0.2.3-m.1) refused [0.2.0, 0.2.3): %s", why)
		}
	})

	t.Run("minimum 0.2.3 refuses 0.2.3-m.1 as too old", func(t *testing.T) {
		e := makeEntry("0.2.3", "")
		ok, why := e.SupportedBy("0.2.3-m.1")
		if ok {
			t.Fatal("SupportedBy(0.2.3-m.1) wrongly admitted minimum 0.2.3")
		}
		if !strings.Contains(why, "needs AII OS 0.2.3 or newer") {
			t.Fatalf("expected too-old reason naming 0.2.3, got: %q", why)
		}
	})

	t.Run("build metadata fails closed as unreadable version", func(t *testing.T) {
		e := makeEntry("0.2.0", "0.3.0")
		ok, why := e.SupportedBy("0.2.3+build.1")
		if ok || !strings.Contains(why, "cannot read its own version") {
			t.Fatalf("expected fail-closed unknown reason, got ok=%v why=%q", ok, why)
		}
	})
}
