package plugincatalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewerVersionSharedOrderAndLegacyFallback(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "version", "testdata", "version_order.json"))
	if err != nil {
		t.Fatalf("read shared version_order.json: %v", err)
	}
	var vec struct {
		Ordered []string `json:"ordered"`
	}
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("parse version_order.json: %v", err)
	}
	for i := 0; i < len(vec.Ordered); i++ {
		if NewerVersion(vec.Ordered[i], vec.Ordered[i]) {
			t.Errorf("NewerVersion(%q, %q) = true, want false", vec.Ordered[i], vec.Ordered[i])
		}
		for j := i + 1; j < len(vec.Ordered); j++ {
			lo, hi := vec.Ordered[i], vec.Ordered[j]
			if !NewerVersion(hi, lo) {
				t.Errorf("NewerVersion(%q, %q) = false, want true", hi, lo)
			}
			if NewerVersion(lo, hi) {
				t.Errorf("NewerVersion(%q, %q) = true, want false", lo, hi)
			}
		}
	}

	if !NewerVersion("1.2.0", "1.1") {
		t.Errorf("NewerVersion(1.2.0, 1.1) = false, want true (legacy installed fallback)")
	}
	if NewerVersion("1.0.0", "1.1") {
		t.Errorf("NewerVersion(1.0.0, 1.1) = true, want false (legacy installed fallback)")
	}
}

func TestCatalogValidationRefusesNonSemVerAndSignedPayloadEnforcesCutGrammar(t *testing.T) {
	pkgs := []CatalogPackage{{
		Platform: "*", Arch: "*", URL: "https://example.org/p.aiiospkg",
		SHA256: strings.Repeat("a", 64), Size: 1,
	}}

	badCat := Index{Version: 1, Plugins: []CatalogEntry{{
		ID: "org.example.legacy", Version: "1.2", Tier: "T1", Summary: "s", Packages: pkgs,
	}}}
	if err := badCat.validate(); err == nil || !strings.Contains(err.Error(), "org.example.legacy") || !strings.Contains(err.Error(), "non-SemVer") {
		t.Fatalf("validate() on non-SemVer entry = %v, want named refusal", err)
	}

	histCat := Index{Version: 1, MustUnderstand: []string{"host_line"}, Plugins: []CatalogEntry{{
		ID: "org.example.hist", Version: "0.1.16-sdk.1", Tier: "T1", Summary: "s", Packages: pkgs,
	}}}
	if err := histCat.validate(); err != nil {
		t.Fatalf("validate() unexpectedly refused historical SemVer 0.1.16-sdk.1: %v", err)
	}
	histJSON, err := json.MarshalIndent(histCat, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	histMD := []byte("# Catalog\n\n```json\n" + string(histJSON) + "\n```\n")
	if _, err := SignedPayload(histMD, "0.2.3", "2026-11-21T00:00:00Z", nil); err == nil || !strings.Contains(err.Error(), "cut version grammar") {
		t.Fatalf("SignedPayload admitted historical -sdk.1 entry: %v", err)
	}

	goodCat := Index{Version: 1, MustUnderstand: []string{"host_line"}, Plugins: []CatalogEntry{{
		ID: "org.example.voice", Version: "0.1.0-beta.12.1", Tier: "T3", Summary: "s", Packages: pkgs,
	}}}
	goodJSON, err := json.MarshalIndent(goodCat, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	goodMD := []byte("# Catalog\n\n```json\n" + string(goodJSON) + "\n```\n")
	if _, err := SignedPayload(goodMD, "0.2.3-m.4", "2026-11-21T00:00:00Z", nil); err != nil {
		t.Fatalf("SignedPayload refused valid cut versions (0.1.0-beta.12.1 / 0.2.3-m.4): %v", err)
	}
	for _, badHost := range []string{"0.2.3-beta2", "0.2.3-m.03", "0.2.3-beta.12.1.1", "0.2.3-ma.1", "v0.2.3", " 0.2.3 "} {
		if _, err := SignedPayload(goodMD, badHost, "2026-11-21T00:00:00Z", nil); err == nil {
			t.Errorf("SignedPayload admitted cut-refused host_release %q", badHost)
		}
	}
}

func TestSignedPayloadEnforcesRawCutVersionVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "version", "testdata", "version_order.json"))
	if err != nil {
		t.Fatalf("read shared version_order.json: %v", err)
	}
	var vec struct {
		Ordered    []string `json:"ordered"`
		CutValid   []string `json:"cut_valid"`
		CutRefused []string `json:"cut_refused"`
	}
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("parse version_order.json: %v", err)
	}

	pkgs := []CatalogPackage{{
		Platform: "*", Arch: "*", URL: "https://example.org/p.aiiospkg",
		SHA256: strings.Repeat("a", 64), Size: 1,
	}}
	makeMD := func(pluginVer string) []byte {
		t.Helper()
		cat := Index{
			Version:        1,
			MustUnderstand: []string{"host_line"},
			Plugins: []CatalogEntry{{
				ID: "org.example.demo", Version: pluginVer, Tier: "T1", Summary: "s", Packages: pkgs,
			}},
		}
		b, err := json.MarshalIndent(cat, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return []byte("# Catalog\n\n```json\n" + string(b) + "\n```\n")
	}

	validMD := makeMD("1.2.3")
	for _, okVer := range append(append([]string{}, vec.Ordered...), vec.CutValid...) {
		if _, err := SignedPayload(makeMD(okVer), "0.2.3", "2026-11-21T00:00:00Z", nil); err != nil {
			t.Errorf("SignedPayload refused valid plugin version %q: %v", okVer, err)
		}
		if _, err := SignedPayload(validMD, okVer, "2026-11-21T00:00:00Z", nil); err != nil {
			t.Errorf("SignedPayload refused valid host_release %q: %v", okVer, err)
		}
	}

	refused := append(append([]string{}, vec.CutRefused...), "v1.2.3", " 1.2.3", "1.2.3 ", " v1.2.3 ")
	for _, badVer := range refused {
		if _, err := SignedPayload(makeMD(badVer), "0.2.3", "2026-11-21T00:00:00Z", nil); err == nil {
			t.Errorf("SignedPayload admitted disallowed raw plugin version %q", badVer)
		}
		if _, err := SignedPayload(validMD, badVer, "2026-11-21T00:00:00Z", nil); err == nil {
			t.Errorf("SignedPayload admitted disallowed raw host_release %q", badVer)
		}
	}
}
