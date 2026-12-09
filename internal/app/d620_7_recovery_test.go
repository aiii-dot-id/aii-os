package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

func TestD6207CatalogAndPendingRecoveryMatrix(t *testing.T) {
	t.Run("refused_canonical_with_newer_compatible_propagates_to_pending_and_catalog", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		const id = "aiii.voice"
		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		oldPkg := filepath.Join(slot, id+"-0.1.0-beta.12.aiiospkg")
		if err := os.WriteFile(oldPkg, []byte("refused beta12 archive bytes"), 0o640); err != nil {
			t.Fatal(err)
		}
		wantFromSHA, err := archiveSHA256(oldPkg)
		if err != nil {
			t.Fatal(err)
		}
		const wantTargetSHA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		catDir, _, root := signedCatalogDir(t, dir, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "0.1.0-beta.13", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: "https://example.test/voice-beta13.aiiospkg", SHA256: wantTargetSHA, Size: 123,
				}},
			}},
		})
		a := New(defaultConfig())
		a.catalog.Open(catDir, "", root, nil)
		_, patErr := jsonschema.Compile(map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": map[string]any{"type": "string", "pattern": strings.Repeat("a", 1025)}},
		})
		if patErr == nil {
			t.Fatal("expected overlength pattern compile error")
		}
		ref := &pluginfacility.Refusal{
			PluginID: id, Version: "0.1.0-beta.12", Stage: pluginfacility.StageRegister,
			Class: pluginfacility.ClassPermanent, Cause: fmt.Errorf("operation %q: %w", "speak", patErr),
			Remedy: "Install a corrected release.", Evidence: "tool speak: schema pattern 1025 bytes",
			WakeOn:  []pluginfacility.Input{pluginfacility.InputPackage},
			Cleanup: errors.New("socket busy"),
		}
		a.pluginMu.Lock()
		a.pluginLife = map[string]pluginLifecycle{
			id: {
				version: "0.1.0-beta.12", phase: lifeRefused, reason: refusalReason(ref), since: time.Now().UTC(),
				view: pluginfacility.InstanceView{
					ID: id, Version: "0.1.0-beta.12", State: pluginfacility.StateRefused,
					Dir: slot, Package: oldPkg, ArchiveSHA256: wantFromSHA, Refusal: ref,
				},
			},
		}
		a.pluginMu.Unlock()

		st := a.pluginsState(a.cfg)
		if st.CatalogUpdates != 1 {
			t.Fatalf("CatalogUpdates = %d, want 1", st.CatalogUpdates)
		}
		if len(st.Catalog) != 1 {
			t.Fatalf("Catalog len = %d, want 1", len(st.Catalog))
		}
		ce := st.Catalog[0]
		if ce.Installed || !ce.Available || !ce.UpdateAvailable || ce.ManualRecovery {
			t.Fatalf("unexpected CatalogEntryView: %+v", ce)
		}
		if ce.TargetSHA256 != wantTargetSHA || ce.FromSHA256 != wantFromSHA {
			t.Fatalf("catalog digests target=%q from=%q, want %q / %q", ce.TargetSHA256, ce.FromSHA256, wantTargetSHA, wantFromSHA)
		}
		if len(st.Pending) != 1 {
			t.Fatalf("Pending len = %d, want 1", len(st.Pending))
		}
		pv := st.Pending[0]
		if pv.UpdateVersion != "0.1.0-beta.13" || pv.UpdateBuild != "system" || pv.TargetSHA256 != wantTargetSHA || pv.FromSHA256 != wantFromSHA {
			t.Fatalf("pending successor fields not propagated: %+v", pv)
		}
		if pv.Refusal == nil || !pv.Refusal.HostLimit || pv.Refusal.PackageFault ||
			pv.Refusal.Cleanup != "socket busy" || len(pv.Refusal.WakesOn) != 1 || pv.Refusal.WakesOn[0] != "package" {
			t.Fatalf("pending refusal lost typed host_limit/wakes/cleanup fields: %+v", pv.Refusal)
		}
	})

	t.Run("version_and_compatibility_and_phase_gates", func(t *testing.T) {
		onSystem(t, "12.0")
		portable := []plugincatalog.CatalogPackage{{
			Platform: "*", Arch: "*", URL: "https://example.test/p.aiiospkg",
			SHA256: "sha256:2222222222222222222222222222222222222222222222222222222222222222", Size: 50,
		}}
		osTooNew := []plugincatalog.CatalogPackage{{
			Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), OSMinVersion: "99.0",
			URL:    "https://example.test/os.aiiospkg",
			SHA256: "sha256:3333333333333333333333333333333333333333333333333333333333333333", Size: 50,
		}}
		wrongOS := []plugincatalog.CatalogPackage{{
			Platform: "plan9", Arch: "mips", URL: "https://example.test/none.aiiospkg",
			SHA256: "sha256:4444444444444444444444444444444444444444444444444444444444444444", Size: 50,
		}}
		cat := &plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{ID: "p.same", Version: "1.0.0", Tier: "T3", Packages: portable},
				{ID: "p.older", Version: "0.9.0", Tier: "T3", Packages: portable},
				{ID: "p.hostincompat", Version: "2.0.0", Tier: "T3", AiiosMinVersion: "99.0.0", Packages: portable},
				{ID: "p.osincompat", Version: "2.0.0", Tier: "T3", Packages: osTooNew},
				{ID: "p.active.osincompat", Version: "2.0.0", Tier: "T3", Packages: osTooNew},
				{ID: "p.active.hostincompat", Version: "2.0.0", Tier: "T3", AiiosMinVersion: "99.0.0", Packages: portable},
				{ID: "p.nobuild", Version: "2.0.0", Tier: "T3", Packages: wrongOS},
				{ID: "p.unknownver", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.customdir", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.fetching", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.waiting", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.ready", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.starting", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.retiring", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.held", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.missingdigest", Version: "2.0.0", Tier: "T3", Packages: portable},
				{ID: "p.unstarted", Version: "2.0.0", Tier: "T3", Packages: portable},
			},
		}
		installed := map[string]installedRelease{
			"p.active.osincompat":   {version: "1.0.0", tier: "T3"},
			"p.active.hostincompat": {version: "1.0.0", tier: "T3"},
		}
		const validFrom = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		pending := map[string]pendingMark{
			"p.same":          {phase: lifeRefused, version: "1.0.0", fromSHA256: validFrom},
			"p.older":         {phase: lifeRefused, version: "1.0.0", fromSHA256: validFrom},
			"p.hostincompat":  {phase: lifeRefused, version: "1.0.0", fromSHA256: validFrom},
			"p.osincompat":    {phase: lifeRefused, version: "1.0.0", fromSHA256: validFrom},
			"p.nobuild":       {phase: lifeRefused, version: "1.0.0", fromSHA256: validFrom},
			"p.unknownver":    {phase: lifeRefused, version: "", fromSHA256: validFrom},
			"p.missingdigest": {phase: lifeRefused, version: "1.0.0"},
			"p.customdir":     {phase: lifeRefused, version: "1.0.0", fromSHA256: validFrom, packageDir: "plugins/custom-dir", manualRecov: true},
			"p.fetching":      {phase: "fetching", version: "1.0.0"},
			"p.waiting":       {phase: "waiting", version: "1.0.0"},
			"p.ready":         {phase: "ready", version: "1.0.0"},
			"p.starting":      {phase: lifeStarting, version: "1.0.0"},
			"p.retiring":      {phase: lifeRetiring, version: "1.0.0"},
			"p.held":          {phase: lifeHeld, version: "1.0.0"},
			"p.unstarted":     {phase: lifeUnstarted, version: "1.0.0", startSHA256: "sha256:5555"},
		}
		views := catalogViewsFor(cat, installed, pending)
		byID := map[string]dashboard.CatalogEntryView{}
		for _, v := range views {
			byID[v.ID] = v
			if v.UpdateAvailable {
				t.Errorf("%s: UpdateAvailable = true, want false (%+v)", v.ID, v)
			}
		}
		for _, id := range []string{"p.hostincompat", "p.osincompat", "p.active.osincompat", "p.active.hostincompat"} {
			v := byID[id]
			if v.Available || v.Requires == "" || v.TargetSHA256 != "" {
				t.Errorf("%s: incompatible build must clear Available/TargetSHA256 and set Requires, got %+v", id, v)
			}
		}
		if v := byID["p.customdir"]; !v.ManualRecovery || v.PackageDir != "plugins/custom-dir" {
			t.Errorf("p.customdir: want ManualRecovery=true and PackageDir, got %+v", v)
		}
		if v := byID["p.unstarted"]; v.StartVersion != "1.0.0" || v.StartSHA256 != "sha256:5555" {
			t.Errorf("p.unstarted: want StartVersion/StartSHA256 propagated, got %+v", v)
		}
		if n := countUpdates(views); n != 0 {
			t.Errorf("countUpdates = %d, want 0", n)
		}
	})
}

func TestD6207RefusalReasonAndViewSingleRemedyWithCleanup(t *testing.T) {
	const remedy = "Install a corrected release."
	ref := &pluginfacility.Refusal{
		PluginID: "aiii.voice", Version: "0.1.0-beta.12", Stage: pluginfacility.StageRegister,
		Class:  pluginfacility.ClassPermanent,
		Cause:  errors.New("pattern length exceeds 512 bytes"),
		Remedy: remedy, Evidence: "tool speak: schema pattern 574 bytes",
		Cleanup: errors.New("socket busy"),
	}
	got := refusalReason(ref)
	if n := strings.Count(got, remedy); n != 1 {
		t.Fatalf("refusalReason repeated Remedy %d times, want 1: %q", n, got)
	}
	for _, want := range []string{"register refused", "pattern length exceeds 512 bytes", remedy, "tool speak: schema pattern 574 bytes", "cleanup did not complete: socket busy"} {
		if !strings.Contains(got, want) {
			t.Errorf("refusalReason missing %q in %q", want, got)
		}
	}
	rv := refusalView(ref)
	if rv == nil || rv.Stage != "register" || rv.Class != "permanent" || rv.Cause != "pattern length exceeds 512 bytes" ||
		rv.Remedy != remedy || rv.Evidence != "tool speak: schema pattern 574 bytes" || rv.Cleanup != "socket busy" {
		t.Fatalf("refusalView lost field: %+v", rv)
	}
}

func TestRefusalViewPreservesWakesLimitsAndCleanup(t *testing.T) {
	_, budgetErr := jsonschema.Compile(map[string]any{
		"type":       "object",
		"properties": map[string]any{"id": map[string]any{"type": "string", "pattern": "^a{257}$"}},
	})
	if budgetErr == nil {
		t.Fatal("expected pattern budget compile error")
	}
	limitRef := &pluginfacility.Refusal{
		PluginID: "org.example.limit", Version: "1.0.0", Stage: pluginfacility.StageRegister,
		Class:   pluginfacility.ClassPermanent,
		Cause:   fmt.Errorf("wrap: %w", budgetErr),
		Remedy:  "Install a release that fits.",
		WakeOn:  []pluginfacility.Input{pluginfacility.InputPackage},
		Cleanup: errors.New("socket busy"),
	}
	rv := refusalView(limitRef)
	if rv == nil || !rv.HostLimit || rv.PackageFault || rv.Cleanup != "socket busy" || len(rv.WakesOn) != 1 || rv.WakesOn[0] != "package" {
		t.Fatalf("refusalView lost wakes/host_limit/cleanup fields: %+v", rv)
	}

	faultRef := &pluginfacility.Refusal{
		PluginID: "org.example.fault", Version: "1.0.0", Stage: pluginfacility.StageRegister,
		Class:   pluginfacility.ClassPermanent,
		Cause:   fmt.Errorf("activate: %w", &pluginhost.ToolNameError{PluginID: "org.example.fault", Name: "pl_dup", Reason: "dup", Duplicate: true}),
		Remedy:  "Install a corrected release.",
		WakeOn:  []pluginfacility.Input{pluginfacility.InputPackage, pluginfacility.InputConfig},
		Cleanup: errors.New("dir busy"),
	}
	rv2 := refusalView(faultRef)
	if rv2 == nil || rv2.HostLimit || !rv2.PackageFault || rv2.Cleanup != "dir busy" || len(rv2.WakesOn) != 2 || rv2.WakesOn[0] != "package" || rv2.WakesOn[1] != "config" {
		t.Fatalf("refusalView lost wakes/package_fault/cleanup fields: %+v", rv2)
	}
}

func TestD6207BoundRecoverySuccessAndSameVersionChangedBytesControls(t *testing.T) {

	dir := t.TempDir()
	const id = "org.example.recov"
	dirOld := filepath.Join(dir, "old")
	dirA := filepath.Join(dir, "buildA")
	for _, d := range []string{dirOld, dirA} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	pkgOldPath := buildResponderVer(t, dirOld, id, "1.0.0", "")
	pkgNewAPath := buildResponderVer(t, dirA, id, "1.1.0", "")
	rawOld, err := os.ReadFile(pkgOldPath)
	if err != nil {
		t.Fatal(err)
	}
	rawNewA, err := os.ReadFile(pkgNewAPath)
	if err != nil {
		t.Fatal(err)
	}
	urlA, shaA := servePackage(t, rawNewA)
	oldArchiveSHA, err := archiveSHA256(pkgOldPath)
	if err != nil {
		t.Fatal(err)
	}

	verRes, err := pluginhost.Verify(pkgOldPath, nil)
	if err != nil {
		t.Fatalf("verify old responder: %v", err)
	}
	if oldArchiveSHA == verRes.PackageHash {
		t.Fatalf("complete archive digest %q unexpectedly matched manifest content digest %q", oldArchiveSHA, verRes.PackageHash)
	}

	makeEnv := func(t *testing.T, withHold bool) (*App, string, string, string, string) {
		t.Helper()
		wd := t.TempDir()
		t.Chdir(wd)
		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		oldSlotPkg := filepath.Join(slot, id+"-1.0.0.aiiospkg")
		if err := os.WriteFile(oldSlotPkg, rawOld, 0o640); err != nil {
			t.Fatal(err)
		}
		if withHold {
			if _, err := writeHeldMark(slot); err != nil {
				t.Fatal(err)
			}
		}
		catDir, priv, root := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.1.0", Tier: "T1",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: "*", Arch: "*", URL: urlA, SHA256: shaA, Size: int64(len(rawNewA)),
				}},
			}},
		})
		cfg := defaultConfig()
		cfg.Plugins.Grants = map[string]broker.Grant{id: {Memory: true}}
		a := New(cfg)
		a.sweepPoke = make(chan struct{}, 4)
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()

		_ = priv
		return a, wd, slot, oldSlotPkg, catDir
	}

	t.Run("unchanged_refused_package_passes_bound_update", func(t *testing.T) {
		a, _, slot, oldSlotPkg, _ := makeEnv(t, false)
		door := &dashboard.WSHandler{}
		a.wirePluginHooks(door)
		err := door.PluginAct(dashboard.PluginAction{
			Action: "install", ID: id,
			TargetVersion: "1.1.0", TargetSHA256: shaA, FromSHA256: oldArchiveSHA,
		})
		if err != nil {
			t.Fatalf("bound recovery over unchanged refused package failed: %v", err)
		}
		if _, err := os.Stat(oldSlotPkg); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old refused package still present: %v", err)
		}
		gotSHA, err := singleSlotArchiveSHA256(slot)
		if err != nil || gotSHA != shaA {
			t.Fatalf("slot archive after recovery = %q (%v), want %q", gotSHA, err, shaA)
		}
		if !a.configSnapshot().Plugins.Grants[id].Memory {
			t.Fatalf("existing plugin grant was lost on recovery update")
		}
	})

	t.Run("same_version_changed_bytes_refused_slot_rejected", func(t *testing.T) {
		a, _, slot, oldSlotPkg, _ := makeEnv(t, true)
		tampered := append([]byte(nil), rawOld...)
		tampered[len(tampered)-1] ^= 0x01

		if err := os.WriteFile(oldSlotPkg, tampered, 0o640); err != nil {
			t.Fatal(err)
		}
		err := a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaA, FromSHA256: oldArchiveSHA,
		})
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "stale_slot" {
			t.Fatalf("pre-fetch changed refused slot: got %v, want stale_slot", err)
		}

		if err := os.WriteFile(oldSlotPkg, rawOld, 0o640); err != nil {
			t.Fatal(err)
		}
		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" {
				_ = os.WriteFile(oldSlotPkg, tampered, 0o640)
			}
		}
		t.Cleanup(func() { installStep = wasStep })
		err = a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaA, FromSHA256: oldArchiveSHA,
		})
		if !errors.As(err, &ref) || ref.Reason != "stale_slot" {
			t.Fatalf("mid-download changed refused slot: got %v, want stale_slot", err)
		}
		gotBytes, _ := os.ReadFile(oldSlotPkg)
		if string(gotBytes) != string(tampered) {
			t.Fatalf("stale_slot refusal altered slot bytes")
		}
		if !heldMark(slot) || !a.configSnapshot().Plugins.Grants[id].Memory {
			t.Fatalf("stale_slot refusal altered hold or grants")
		}
		if m := stagingLeftovers("."); len(m) != 0 {
			t.Fatalf("staging leftovers after stale_slot: %v", m)
		}
	})

	t.Run("same_version_changed_digest_catalog_refresh_rejected", func(t *testing.T) {

		rootsA, pkgNatA := componentSetsPackage(t, "1.1.0", fullSet, smallSet)
		rootsB, pkgNatB := componentSetsPackage(t, "1.1.0", smallSet, fullSet)
		rawNatA, err := os.ReadFile(pkgNatA)
		if err != nil {
			t.Fatal(err)
		}
		rawNatB, err := os.ReadFile(pkgNatB)
		if err != nil {
			t.Fatal(err)
		}
		urlNatA, shaNatA := servePackage(t, rawNatA)
		urlNatB, shaNatB := servePackage(t, rawNatB)
		if shaNatA == shaNatB {
			t.Fatal("expected distinct archive digests for same-version builds A and B")
		}
		wd := t.TempDir()
		t.Chdir(wd)
		slot := filepath.Join("plugins", componentSetsID)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		oldSlotPkg := filepath.Join(slot, componentSetsID+"-1.0.0.aiiospkg")
		if err := os.WriteFile(oldSlotPkg, rawOld, 0o640); err != nil {
			t.Fatal(err)
		}
		if _, err := writeHeldMark(slot); err != nil {
			t.Fatal(err)
		}
		catBaseA := filepath.Join(wd, "catA")
		catBaseB := filepath.Join(wd, "catB")
		if err := os.MkdirAll(catBaseA, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(catBaseB, 0o750); err != nil {
			t.Fatal(err)
		}
		catDirA, _, rootA := signedCatalogDir(t, catBaseA, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: componentSetsID, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlNatA, SHA256: shaNatA, Size: int64(len(rawNatA)),
				}},
			}},
		})
		catDirB, _, rootB := signedCatalogDir(t, catBaseB, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: componentSetsID, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlNatB, SHA256: shaNatB, Size: int64(len(rawNatB)),
				}},
			}},
		})
		cfg := defaultConfig()
		cfg.Plugins.Grants = map[string]broker.Grant{componentSetsID: {Memory: true}}
		a := New(cfg)
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: rootsA}
		a.catalog.Open(catDirA, "", rootA, nil)
		a.pkgFetch = loopbackFetcher()

		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" {
				a.catalog.Open(catDirB, "", rootB, nil)
			}
		}
		t.Cleanup(func() { installStep = wasStep })
		err = a.InstallFromCatalogBound(context.Background(), componentSetsID, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaNatA, FromSHA256: oldArchiveSHA,
		})
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "stale_selection" {
			t.Fatalf("mid-download same-version changed-digest refresh: got %v, want stale_selection", err)
		}
		installStep = wasStep

		err = a.InstallFromCatalogBound(context.Background(), componentSetsID, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaNatA, FromSHA256: oldArchiveSHA,
		})
		if !errors.As(err, &ref) || ref.Reason != "stale_selection" {
			t.Fatalf("post-refresh stale target_sha256: got %v, want stale_selection", err)
		}

		gotSHA, serr := singleSlotArchiveSHA256(slot)
		if serr != nil || gotSHA != oldArchiveSHA {
			t.Fatalf("refused slot changed after stale_selection: %q (%v), want %q", gotSHA, serr, oldArchiveSHA)
		}
		if !heldMark(slot) || !a.configSnapshot().Plugins.Grants[componentSetsID].Memory {
			t.Fatalf("stale_selection refusal altered hold or grants")
		}
		if m := stagingLeftovers("."); len(m) != 0 {
			t.Fatalf("staging leftovers after stale_selection: %v", m)
		}

		a.pluginOpts = &pluginhost.Options{Roots: rootsB}
		if err := a.InstallFromCatalogBound(context.Background(), componentSetsID, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaNatB, FromSHA256: oldArchiveSHA,
		}); err != nil {
			t.Fatalf("fresh bound install for build B failed: %v", err)
		}
		if gotSHA, serr = singleSlotArchiveSHA256(slot); serr != nil || gotSHA != shaNatB {
			t.Fatalf("slot archive after build B install = %q (%v), want %q", gotSHA, serr, shaNatB)
		}
	})
}

func TestD6207NativeRecoveryHoldSurvivesConcurrentStaleAndLegacyStartAcrossReload(t *testing.T) {
	rootsOld, pkgOld := componentSetsPackage(t, "1.0.0", fullSet, smallSet)
	_ = rootsOld
	roots, pkgNew := componentSetsPackage(t, "1.1.0", fullSet, smallSet)
	rawOld, err := os.ReadFile(pkgOld)
	if err != nil {
		t.Fatal(err)
	}
	rawNew, err := os.ReadFile(pkgNew)
	if err != nil {
		t.Fatal(err)
	}
	urlNew, shaNew := servePackage(t, rawNew)
	shaOld, err := archiveSHA256(pkgOld)
	if err != nil {
		t.Fatal(err)
	}

	wd := t.TempDir()
	t.Chdir(wd)
	slot := filepath.Join("plugins", componentSetsID)
	if err := os.MkdirAll(slot, 0o750); err != nil {
		t.Fatal(err)
	}
	oldSlotPkg := filepath.Join(slot, componentSetsID+"-1.0.0.aiiospkg")
	if err := os.WriteFile(oldSlotPkg, rawOld, 0o640); err != nil {
		t.Fatal(err)
	}

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{{
			ID: componentSetsID, Version: "1.1.0", Tier: "T3",
			Packages: []plugincatalog.CatalogPackage{{
				Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				URL: urlNew, SHA256: shaNew, Size: int64(len(rawNew)),
			}},
		}},
	})

	a := &App{sweepPoke: make(chan struct{}, 4)}
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()
	door := &dashboard.WSHandler{}
	a.wirePluginHooks(door)

	atMark := make(chan struct{})
	releaseMark := make(chan struct{})
	a.placeAfterMark = func() {
		close(atMark)
		<-releaseMark
	}

	installErr := make(chan error, 1)
	go func() {
		installErr <- door.PluginAct(dashboard.PluginAction{
			Action: "install", ID: componentSetsID,
			TargetVersion: "1.1.0", TargetSHA256: shaNew, FromSHA256: shaOld,
		})
	}()

	<-atMark
	var staleDone, legacyDone atomic.Bool
	staleErr := make(chan error, 1)
	legacyErr := make(chan error, 1)
	go func() {
		err := door.PluginAct(dashboard.PluginAction{
			Action: "start", ID: componentSetsID,
			TargetVersion: "1.0.0", TargetSHA256: shaOld,
		})
		staleDone.Store(true)
		staleErr <- err
	}()
	go func() {

		err := door.PluginAct(dashboard.PluginAction{Action: "start", ID: componentSetsID})
		legacyDone.Store(true)
		legacyErr <- err
	}()

	time.Sleep(50 * time.Millisecond)
	if staleDone.Load() || legacyDone.Load() {
		t.Fatalf("Start bypassed installMu while placement held the slot: stale=%v legacy=%v", staleDone.Load(), legacyDone.Load())
	}

	close(releaseMark)
	if err := <-installErr; err != nil {
		t.Fatalf("native recovery install failed: %v", err)
	}
	if err := <-staleErr; err == nil {
		t.Fatal("stale version-bound Start unexpectedly succeeded on newly published native successor")
	}
	if err := <-legacyErr; err == nil {
		t.Fatal("legacy ID-only Start unexpectedly succeeded on newly published native successor")
	}

	rec, exists, rerr := readHeldMark(slot)
	if rerr != nil || !exists || !rec.RequireBound || rec.Version != "1.1.0" || rec.SHA256 != shaNew {
		t.Fatalf("durable release-bound hold mark corrupted: rec=%+v exists=%v err=%v", rec, exists, rerr)
	}

	a2 := &App{cfg: &Config{Plugins: PluginsConfig{Autoload: "T1"}}, sweepPoke: make(chan struct{}, 4)}
	a2.pluginOpts = &pluginhost.Options{Roots: roots}
	rt := &auditDiscoveryRuntime{a: a2}
	f2 := pluginfacility.New(pluginfacility.Config{
		Runtime:  nativeByVer{auditDiscoveryRuntime: rt, version: "1.1.0"},
		Discover: a2.discoverPlugins,
	})
	a2.facilityOnce.Do(func() { a2.facility = f2 })
	ctx, cancel := context.WithCancel(context.Background())
	f2.Attach(ctx)
	t.Cleanup(func() { cancel(); f2.Close() })
	scan := func() { f2.Rescan(a2.pluginPolicy(*a2.cfg, packagefmt.TierT1, false)) }

	scan()
	if rt.starts.Load() != 0 || a2.activePlugin(componentSetsID) != nil {
		t.Fatalf("after reload native successor auto-started without its own Start: starts=%d", rt.starts.Load())
	}
	var unstartedCard *dashboard.PluginPendingView
	for _, pv := range a2.pluginPendingViews() {
		if pv.ID == componentSetsID {
			cp := pv
			unstartedCard = &cp
		}
	}
	if unstartedCard == nil || unstartedCard.Phase != lifeUnstarted || unstartedCard.Version != "1.1.0" || unstartedCard.StartSHA256 != shaNew {
		t.Fatalf("after reload expected unstarted card bound to 1.1.0 / %s, got %+v", shaNew, unstartedCard)
	}

	door2 := &dashboard.WSHandler{}
	a2.wirePluginHooks(door2)

	for _, bad := range []dashboard.PluginAction{
		{Action: "start", ID: componentSetsID},
		{Action: "start", ID: componentSetsID, TargetVersion: "1.0.0", TargetSHA256: shaOld},
		{Action: "start", ID: componentSetsID, TargetVersion: "1.1.0", TargetSHA256: "sha256:deadbeef"},
	} {
		if err := door2.PluginAct(bad); err == nil {
			t.Fatalf("post-reload invalid Start %+v unexpectedly succeeded", bad)
		}
		if !heldMark(slot) {
			t.Fatalf("post-reload invalid Start %+v removed hold mark", bad)
		}
	}
	scan()
	if rt.starts.Load() != 0 {
		t.Fatalf("native successor started after refused Starts: starts=%d", rt.starts.Load())
	}

	if err := door2.PluginAct(dashboard.PluginAction{
		Action: "start", ID: componentSetsID,
		TargetVersion: unstartedCard.Version, TargetSHA256: unstartedCard.StartSHA256,
	}); err != nil {
		t.Fatalf("fresh bound Start for displayed successor failed: %v", err)
	}
	if heldMark(slot) {
		t.Fatal("fresh bound Start left hold mark behind")
	}
	scan()
	auditDiscoveryWait(t, "recovered native successor to activate after fresh bound Start", func() bool {
		return rt.starts.Load() == 1 && a2.activePlugin(componentSetsID) != nil
	})
}

type nativeByVer struct {
	*auditDiscoveryRuntime
	version string
}

func (r nativeByVer) Verify(_ context.Context, pkg string) (pluginfacility.Evidence, error) {
	sha, _ := archiveSHA256(pkg)
	return pluginfacility.Evidence{
		ID: filepath.Base(filepath.Dir(pkg)), Version: r.version, Package: pkg,
		PackageHash: "hash:" + pkg, ArchiveSHA256: sha, Tier: "T3", Native: true, Capabilities: []string{"fs.private"},
	}, nil
}

func TestD6207CustomDirectoryRefusesDirectRecoveryWithoutSecondSlot(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	const id = "aiii.voice"
	customDir := filepath.Join("plugins", "custom-voice")
	if err := os.MkdirAll(customDir, 0o750); err != nil {
		t.Fatal(err)
	}
	customPkg := filepath.Join(customDir, "voice-0.1.0-beta.12.aiiospkg")
	if err := os.WriteFile(customPkg, []byte("hand-placed custom-dir package"), 0o640); err != nil {
		t.Fatal(err)
	}

	var fetched atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	catDir, _, root := signedCatalogDir(t, dir, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{{
			ID: id, Version: "0.1.0-beta.13", Tier: "T3",
			Packages: []plugincatalog.CatalogPackage{{
				Platform: "*", Arch: "*", URL: srv.URL + "/voice.aiiospkg",
				SHA256: "sha256:9999999999999999999999999999999999999999999999999999999999999999", Size: 10,
			}},
		}},
	})

	a := New(defaultConfig())
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()
	ref := &pluginfacility.Refusal{
		PluginID: id, Version: "0.1.0-beta.12", Stage: pluginfacility.StageRegister,
		Class: pluginfacility.ClassPermanent, Cause: errors.New("schema refused"),
		Remedy: "Install a corrected release.",
	}
	a.pluginMu.Lock()
	a.pluginLife = map[string]pluginLifecycle{
		id: {
			version: "0.1.0-beta.12", phase: lifeRefused, reason: refusalReason(ref), since: time.Now().UTC(),
			view: pluginfacility.InstanceView{
				ID: id, Version: "0.1.0-beta.12", State: pluginfacility.StateRefused,
				Dir: customDir, Package: customPkg, Refusal: ref,
			},
		},
	}
	a.pluginMu.Unlock()

	st := a.pluginsState(a.cfg)
	if st.CatalogUpdates != 0 {
		t.Fatalf("custom-directory refused slot must not count as CatalogUpdates, got %d", st.CatalogUpdates)
	}
	if len(st.Pending) != 1 || !st.Pending[0].ManualRecovery || st.Pending[0].PackageDir != "plugins/custom-voice" || st.Pending[0].UpdateVersion != "" {
		t.Fatalf("custom-directory pending view wrong: %+v", st.Pending)
	}
	if len(st.Catalog) != 1 || !st.Catalog[0].ManualRecovery || st.Catalog[0].PackageDir != "plugins/custom-voice" || st.Catalog[0].UpdateAvailable {
		t.Fatalf("custom-directory catalog view wrong: %+v", st.Catalog)
	}

	err := a.InstallFromCatalog(context.Background(), id)
	var refusal *CatalogInstallRefusal
	if !errors.As(err, &refusal) || refusal.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-voice") {
		t.Fatalf("direct recovery over custom-directory slot must refuse with custom_slot naming actual dir, got %v", err)
	}
	if fetched.Load() != 0 {
		t.Fatalf("direct recovery fetched %d times instead of refusing before download", fetched.Load())
	}
	if _, serr := os.Stat(filepath.Join("plugins", id)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("direct recovery created a second canonical slot plugins/%s", id)
	}
}

type realVerifyFakeStartRuntime struct {
	*auditDiscoveryRuntime
	real pluginRuntime
}

func (r realVerifyFakeStartRuntime) Verify(ctx context.Context, pkg string) (pluginfacility.Evidence, error) {
	return r.real.Verify(ctx, pkg)
}

var (
	d6207SharedRoleOnce sync.Once
	d6207SharedRole     *packagetest.Role
	d6207SharedStatus   []byte
	d6207SharedRoleErr  error
	d6207PkgCacheMu     sync.Mutex
	d6207PkgCache       = map[string][]byte{}
)

func newD6207TestRole(t *testing.T) (*packagetest.Role, packagefmt.TrustRoots) {
	t.Helper()
	d6207SharedRoleOnce.Do(func() {
		d6207SharedRole, d6207SharedStatus, d6207SharedRoleErr = packagetest.NewPlatformRelease("aiii_d6207_test_platform")
	})
	if d6207SharedRoleErr != nil {
		t.Fatal(d6207SharedRoleErr)
	}
	trust := t.TempDir()
	if err := os.WriteFile(filepath.Join(trust, packagetest.StatusFilePlatform), d6207SharedStatus, 0o600); err != nil {
		t.Fatal(err)
	}
	roots := packagefmt.TrustRoots{PlatformRelease: d6207SharedRole.Env}
	roots.Revocation = packagefmt.LoadRevocationStatus(trust, roots, nil)
	return d6207SharedRole, roots
}

func signD6207NativePkg(t *testing.T, role *packagetest.Role, id, ver string, caps []string, payload string) []byte {
	t.Helper()
	key := fmt.Sprintf("%p|%s|%s|%s|%s", role, id, ver, strings.Join(caps, ","), payload)
	d6207PkgCacheMu.Lock()
	if cached, ok := d6207PkgCache[key]; ok {
		d6207PkgCacheMu.Unlock()
		return bytes.Clone(cached)
	}
	d6207PkgCacheMu.Unlock()

	files := map[string][]byte{
		"interfaces/quarantine.probe.v1.schema.json": []byte(`{"interface":"quarantine.probe","v":1}`),
		"variants/native/child":                      []byte("native-child-" + payload),
	}
	variants := []packagetest.VariantSpec{{
		ID: "native", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), Topology: packagefmt.HostTopology(),
		Runtime: "native_t3_component", Profile: "platform_reserved", Entrypoint: "variants/native/child",
		Capabilities: caps,
	}}
	manifest := packagetest.BuildManifestJSON(id, ver,
		[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1, SchemaFile: "interfaces/quarantine.probe.v1.schema.json", Methods: []string{"ping"}}},
		variants, files, map[string]any{"capability_envelope": caps})
	spec := packagetest.PackageSpec{Root: id + "-" + ver, Manifest: manifest, InstallFiles: files}
	if err := role.SignT3(&spec); err != nil {
		t.Fatal(err)
	}
	built := packagetest.Build(spec)
	d6207PkgCacheMu.Lock()
	d6207PkgCache[key] = bytes.Clone(built)
	d6207PkgCacheMu.Unlock()
	return built
}

func TestD6207ReadFetchedRefusesVersionMismatch(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const id = "org.example.vercheck"
	rawOld := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "old")
	rawMismatch := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "wrong-ver")
	rawMatch := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "right-ver")

	urlMismatch, shaMismatch := servePackage(t, rawMismatch)
	urlMatch, shaMatch := servePackage(t, rawMatch)

	wd := t.TempDir()
	t.Chdir(wd)
	slot := filepath.Join("plugins", id)
	if err := os.MkdirAll(slot, 0o750); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(slot, id+"-1.0.0.aiiospkg")
	if err := os.WriteFile(oldPath, rawOld, 0o640); err != nil {
		t.Fatal(err)
	}
	shaOld, err := archiveSHA256(oldPath)
	if err != nil {
		t.Fatal(err)
	}

	vres, verr := packagefmt.VerifyFile(oldPath, roots)
	if verr != nil || vres.ArchiveSHA256 != shaOld {
		t.Fatalf("VerifyFile ArchiveSHA256 = %q (err=%v), want %q", vres.ArchiveSHA256, verr, shaOld)
	}

	catBadBase := filepath.Join(wd, "catBad")
	catGoodBase := filepath.Join(wd, "catGood")
	for _, d := range []string{catBadBase, catGoodBase} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	catBadDir, _, rootBad := signedCatalogDir(t, catBadBase, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{{
			ID: id, Version: "1.1.0", Tier: "T3",
			Packages: []plugincatalog.CatalogPackage{{
				Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				URL: urlMismatch, SHA256: shaMismatch, Size: int64(len(rawMismatch)),
			}},
		}},
	})
	catGoodDir, _, rootGood := signedCatalogDir(t, catGoodBase, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{{
			ID: id, Version: "1.1.0", Tier: "T3",
			Packages: []plugincatalog.CatalogPackage{{
				Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				URL: urlMatch, SHA256: shaMatch, Size: int64(len(rawMatch)),
			}},
		}},
	})

	cfg := defaultConfig()
	cfg.Plugins.Grants = map[string]broker.Grant{id: {Memory: true}}
	a := New(cfg)
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catBadDir, "", rootBad, nil)
	a.pkgFetch = loopbackFetcher()

	err = a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
		TargetVersion: "1.1.0", TargetSHA256: shaMismatch, FromSHA256: shaOld,
	})
	var ref *CatalogInstallRefusal
	if !errors.As(err, &ref) || ref.Reason != "identity" {
		t.Fatalf("manifest/catalog version mismatch: got %v, want identity refusal", err)
	}
	if cur, serr := singleSlotArchiveSHA256(slot); serr != nil || cur != shaOld {
		t.Fatalf("slot changed after version-mismatch refusal: %q (%v), want %q", cur, serr, shaOld)
	}
	if heldMark(slot) || !a.configSnapshot().Plugins.Grants[id].Memory {
		t.Fatalf("version-mismatch refusal altered hold or grants")
	}
	if m := stagingLeftovers("."); len(m) != 0 {
		t.Fatalf("staging leftovers after version-mismatch refusal: %v", m)
	}

	a.catalog.Open(catGoodDir, "", rootGood, nil)
	if err := a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
		TargetVersion: "1.1.0", TargetSHA256: shaMatch, FromSHA256: shaOld,
	}); err != nil {
		t.Fatalf("matching manifest version failed: %v", err)
	}
	rec, exists, rerr := readHeldMark(slot)
	if rerr != nil || !exists || rec.Version != "1.1.0" || rec.SHA256 != shaMatch || !rec.RequireBound {
		t.Fatalf("hold mark after matching install: rec=%+v exists=%v err=%v", rec, exists, rerr)
	}
}

func TestD6207StartCardSelfConsistentAcrossSameVersionSwap(t *testing.T) {
	for _, tc := range []struct {
		name       string
		legacyMark bool
	}{
		{name: "legacy_zero_byte_mark", legacyMark: true},
		{name: "bound_json_mark", legacyMark: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			role, roots := newD6207TestRole(t)
			const id = "org.example.capswap"
			rawA := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "buildA")
			rawB := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private", "memory.read"}, "buildB")

			wd := t.TempDir()
			t.Chdir(wd)
			slot := filepath.Join("plugins", id)
			if err := os.MkdirAll(slot, 0o750); err != nil {
				t.Fatal(err)
			}
			pkgPath := filepath.Join(slot, id+"-1.0.0.aiiospkg")
			if err := os.WriteFile(pkgPath, rawA, 0o640); err != nil {
				t.Fatal(err)
			}
			shaA, err := archiveSHA256(pkgPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.legacyMark {
				if _, err := writeHeldMark(slot); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{Version: "1.0.0", SHA256: shaA, RequireBound: true}); err != nil {
					t.Fatal(err)
				}
			}

			cfg := defaultConfig()
			cfg.Plugins.Autoload = "T1"
			a := New(cfg)
			a.sweepPoke = make(chan struct{}, 4)
			a.pluginOpts = &pluginhost.Options{Roots: roots}
			rt := &auditDiscoveryRuntime{a: a}
			f := pluginfacility.New(pluginfacility.Config{
				Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a)},
				Discover: a.discoverPlugins,
			})
			a.facilityOnce.Do(func() { a.facility = f })
			ctx, cancel := context.WithCancel(context.Background())
			f.Attach(ctx)
			t.Cleanup(func() { cancel(); f.Close() })
			scan := func() { f.Rescan(a.pluginPolicy(*a.cfg, packagefmt.TierT1, false)) }

			scan()

			if err := os.WriteFile(pkgPath, rawB, 0o640); err != nil {
				t.Fatal(err)
			}
			future := time.Now().Add(5 * time.Second)
			if err := os.Chtimes(pkgPath, future, future); err != nil {
				t.Fatal(err)
			}
			shaB, err := archiveSHA256(pkgPath)
			if err != nil {
				t.Fatal(err)
			}
			if shaA == shaB {
				t.Fatal("expected distinct digests for build A and build B")
			}
			if !tc.legacyMark {

				if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{Version: "1.0.0", SHA256: shaB, RequireBound: true}); err != nil {
					t.Fatal(err)
				}
			}

			st := a.pluginsState(a.cfg)
			if len(st.Pending) != 1 {
				t.Fatalf("expected 1 pending card, got %+v", st.Pending)
			}
			cardA := st.Pending[0]
			if cardA.Phase != lifeUnstarted || cardA.StartSHA256 != shaA {
				t.Fatalf("pre-rescan card mixed live disk digest: got sha=%q, want build A %q (%+v)", cardA.StartSHA256, shaA, cardA)
			}
			if strings.Contains(cardA.Summary, "memory.read") || !strings.Contains(cardA.Summary, "fs.private") {
				t.Fatalf("pre-rescan card summary unexpected: %q", cardA.Summary)
			}

			if err := a.StartPluginBound(id, cardA.Version, cardA.StartSHA256); err == nil {
				t.Fatal("stale Start from build A card unexpectedly approved swapped build B")
			}
			if !heldMark(slot) || rt.starts.Load() != 0 {
				t.Fatalf("refused stale Start altered hold or started plugin: held=%v starts=%d", heldMark(slot), rt.starts.Load())
			}

			scan()
			st2 := a.pluginsState(a.cfg)
			if len(st2.Pending) != 1 {
				t.Fatalf("post-rescan expected 1 pending card, got %+v", st2.Pending)
			}
			cardB := st2.Pending[0]
			if cardB.Phase != lifeUnstarted || cardB.StartSHA256 != shaB || !strings.Contains(cardB.Summary, "memory.read") {
				t.Fatalf("post-rescan card did not update to build B caps+digest: %+v", cardB)
			}
			if err := a.StartPluginBound(id, cardB.Version, cardB.StartSHA256); err != nil {
				t.Fatalf("fresh bound Start for displayed build B failed: %v", err)
			}
			scan()
			auditDiscoveryWait(t, "build B to activate after fresh bound Start", func() bool {
				return rt.starts.Load() == 1 && a.activePlugin(id) != nil
			})
		})
	}
}

func TestD6207MissingDigestAndIncompleteRecoveryFailClosed(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const id = "org.example.boundreq"
	const freshID = "org.example.freshok"
	rawOld := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "old")
	rawNew := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "new")
	rawFresh := signD6207NativePkg(t, role, freshID, "1.0.0", []string{"fs.private"}, "fresh")

	var fetches atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/new.aiiospkg", func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		_, _ = w.Write(rawNew)
	})
	mux.HandleFunc("/fresh.aiiospkg", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(rawFresh)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	wd := t.TempDir()
	t.Chdir(wd)
	slot := filepath.Join("plugins", id)
	if err := os.MkdirAll(slot, 0o750); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(slot, id+"-1.0.0.aiiospkg")
	if err := os.WriteFile(oldPath, rawOld, 0o640); err != nil {
		t.Fatal(err)
	}
	shaOld, err := archiveSHA256(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	tmpNew := filepath.Join(wd, "new.tmp")
	if err := os.WriteFile(tmpNew, rawNew, 0o640); err != nil {
		t.Fatal(err)
	}
	shaNew, err := archiveSHA256(tmpNew)
	if err != nil {
		t.Fatal(err)
	}
	tmpFresh := filepath.Join(wd, "fresh.tmp")
	if err := os.WriteFile(tmpFresh, rawFresh, 0o640); err != nil {
		t.Fatal(err)
	}
	shaFresh, err := archiveSHA256(tmpFresh)
	if err != nil {
		t.Fatal(err)
	}

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{
			{
				ID: id, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: srv.URL + "/new.aiiospkg", SHA256: shaNew, Size: int64(len(rawNew)),
				}},
			},
			{
				ID: freshID, Version: "1.0.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: srv.URL + "/fresh.aiiospkg", SHA256: shaFresh, Size: int64(len(rawFresh)),
				}},
			},
		},
	})

	cfg := defaultConfig()
	cfg.Plugins.Grants = map[string]broker.Grant{id: {Memory: true}}
	a := New(cfg)
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()

	ref := &pluginfacility.Refusal{
		PluginID: id, Version: "1.0.0", Stage: pluginfacility.StageRegister,
		Class: pluginfacility.ClassPermanent, Cause: errors.New("schema refused"),
	}

	a.pluginMu.Lock()
	a.pluginLife = map[string]pluginLifecycle{
		id: {
			version: "1.0.0", phase: lifeRefused, reason: refusalReason(ref), since: time.Now().UTC(),
			view: pluginfacility.InstanceView{
				ID: id, Version: "1.0.0", State: pluginfacility.StateRefused,
				Dir: slot, Package: oldPath, ArchiveSHA256: "", Refusal: ref,
			},
		},
	}
	a.pluginMu.Unlock()
	st := a.pluginsState(a.cfg)
	if st.CatalogUpdates != 0 {
		t.Fatalf("missing verified ArchiveSHA256 must suppress CatalogUpdates, got %d", st.CatalogUpdates)
	}
	for _, ce := range st.Catalog {
		if ce.ID == id && ce.UpdateAvailable {
			t.Fatalf("missing verified ArchiveSHA256 offered UpdateAvailable: %+v", ce)
		}
	}

	for _, incomplete := range []CatalogInstallExpect{
		{},
		{TargetVersion: "1.1.0", TargetSHA256: shaNew},
		{TargetVersion: "1.1.0", FromSHA256: shaOld},
		{TargetSHA256: shaNew, FromSHA256: shaOld},
	} {
		err := a.InstallFromCatalogBound(context.Background(), id, incomplete)
		var cre *CatalogInstallRefusal
		if !errors.As(err, &cre) || (cre.Reason != "stale_slot" && cre.Reason != "stale_selection") {
			t.Fatalf("incomplete recovery %+v: got %v, want stale_slot/stale_selection", incomplete, err)
		}
	}
	if fetches.Load() != 0 {
		t.Fatalf("incomplete recovery requests downloaded %d times, want 0", fetches.Load())
	}
	if cur, serr := singleSlotArchiveSHA256(slot); serr != nil || cur != shaOld {
		t.Fatalf("incomplete recovery modified refused slot: %q (%v)", cur, serr)
	}
	if !a.configSnapshot().Plugins.Grants[id].Memory {
		t.Fatal("incomplete recovery altered grants")
	}

	if err := a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
		TargetVersion: "1.1.0", TargetSHA256: shaNew, FromSHA256: shaOld,
	}); err != nil {
		t.Fatalf("complete bound recovery failed: %v", err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("complete bound recovery fetch count = %d, want 1", fetches.Load())
	}

	if err := a.InstallFromCatalog(context.Background(), freshID); err != nil {
		t.Fatalf("ordinary fresh InstallFromCatalog failed: %v", err)
	}
}

func TestD6207CrashAfterMarkBeforeReplacePreservesPriorHoldAndRejectsMalformedMark(t *testing.T) {
	t.Run("crash_at_placeAfterMark_boundary", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.crashhold"
		rawV1 := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
		rawV2 := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private", "memory.read"}, "v2")
		urlV2, shaV2 := servePackage(t, rawV2)

		liveDir := t.TempDir()
		crashDir := t.TempDir()
		t.Chdir(liveDir)

		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		v1Path := filepath.Join(slot, id+"-1.0.0.aiiospkg")
		if err := os.WriteFile(v1Path, rawV1, 0o640); err != nil {
			t.Fatal(err)
		}
		shaV1, err := archiveSHA256(v1Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{Version: "1.0.0", SHA256: shaV1, RequireBound: true}); err != nil {
			t.Fatal(err)
		}

		catDir, _, root := signedCatalogDir(t, liveDir, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlV2, SHA256: shaV2, Size: int64(len(rawV2)),
				}},
			}},
		})

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()

		a.placeAfterMark = func() {
			crashSlot := filepath.Join(crashDir, "plugins", id)
			if err := os.MkdirAll(crashSlot, 0o750); err != nil {
				t.Errorf("mkdir crashSlot: %v", err)
				return
			}
			entries, err := os.ReadDir(slot)
			if err != nil {
				t.Errorf("readdir slot: %v", err)
				return
			}
			for _, e := range entries {
				data, rerr := os.ReadFile(filepath.Join(slot, e.Name()))
				if rerr != nil {
					t.Errorf("read %s: %v", e.Name(), rerr)
					return
				}
				if werr := os.WriteFile(filepath.Join(crashSlot, e.Name()), data, 0o640); werr != nil {
					t.Errorf("write %s: %v", e.Name(), werr)
					return
				}
			}
		}

		if err := a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaV2, FromSHA256: shaV1,
		}); err != nil {
			t.Fatalf("live replacement failed: %v", err)
		}

		liveRec, exists, rerr := readHeldMark(slot)
		if rerr != nil || !exists || liveRec.Version != "1.1.0" || liveRec.SHA256 != shaV2 || liveRec.Prior != nil {
			t.Fatalf("live finalized hold mark unexpected: rec=%+v exists=%v err=%v", liveRec, exists, rerr)
		}

		t.Chdir(crashDir)
		crashSlot := filepath.Join("plugins", id)
		crashRec, exists, rerr := readHeldMark(crashSlot)
		if rerr != nil || !exists || crashRec.Prior == nil || crashRec.Prior.SHA256 != shaV1 {
			t.Fatalf("crash snapshot missing Prior binding: rec=%+v exists=%v err=%v", crashRec, exists, rerr)
		}

		cfg2 := defaultConfig()
		cfg2.Plugins.Autoload = "T1"
		a2 := New(cfg2)
		a2.sweepPoke = make(chan struct{}, 4)
		a2.pluginOpts = &pluginhost.Options{Roots: roots}
		rt := &auditDiscoveryRuntime{a: a2}
		f2 := pluginfacility.New(pluginfacility.Config{
			Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a2)},
			Discover: a2.discoverPlugins,
		})
		a2.facilityOnce.Do(func() { a2.facility = f2 })
		ctx, cancel := context.WithCancel(context.Background())
		f2.Attach(ctx)
		t.Cleanup(func() { cancel(); f2.Close() })
		scan := func() { f2.Rescan(a2.pluginPolicy(*a2.cfg, packagefmt.TierT1, false)) }

		scan()
		if rt.starts.Load() != 0 || a2.activePlugin(id) != nil {
			t.Fatalf("crashed prior native release auto-started on restart: starts=%d", rt.starts.Load())
		}
		pending := a2.pluginPendingViews()
		if len(pending) != 1 || pending[0].Phase != lifeUnstarted || pending[0].Version != "1.0.0" || pending[0].StartSHA256 != shaV1 {
			t.Fatalf("crashed restart pending card unexpected: %+v", pending)
		}

		if err := a2.StartPlugin(id); err == nil {
			t.Fatal("legacy ID-only Start unexpectedly succeeded on crash-recovered slot")
		}
		if err := a2.StartPluginBound(id, "1.1.0", shaV2); err == nil {
			t.Fatal("never-placed successor Start unexpectedly succeeded on crash-recovered slot")
		}
		if !heldMark(crashSlot) || rt.starts.Load() != 0 {
			t.Fatalf("refused Starts altered hold or started plugin: held=%v starts=%d", heldMark(crashSlot), rt.starts.Load())
		}

		if err := a2.StartPluginBound(id, pending[0].Version, pending[0].StartSHA256); err != nil {
			t.Fatalf("bound Start for displayed prior release failed (stranded): %v", err)
		}
		if heldMark(crashSlot) {
			t.Fatal("bound Start for displayed prior release left hold mark behind")
		}
		scan()
		auditDiscoveryWait(t, "prior 1.0.0 release to activate after bound Start", func() bool {
			return rt.starts.Load() == 1 && a2.activePlugin(id) != nil
		})
	})

	t.Run("malformed_and_incomplete_json_marks_fail_closed", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		const id = "org.example.badmark"
		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(slot, id+"-1.0.0.aiiospkg"), []byte("pkg"), 0o640); err != nil {
			t.Fatal(err)
		}
		const validHex = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

		if err := os.WriteFile(filepath.Join(slot, heldFile), nil, 0o640); err != nil {
			t.Fatal(err)
		}
		if rec, exists, err := readHeldMark(slot); err != nil || !exists || rec.SHA256 != "" || rec.Version != "" {
			t.Fatalf("0-byte legacy mark rejected: rec=%+v exists=%v err=%v", rec, exists, err)
		}

		a := New(defaultConfig())
		badMarks := []string{
			"{}",
			`{"version":"1.0.0"}`,
			`{"sha256":"` + validHex + `"}`,
			`{"version":"1.0.0","sha256":"not-a-digest"}`,
			`{"version":"../bad","sha256":"` + validHex + `"}`,
			`{"version":"1.0.0","sha256":"` + validHex + `","unknown":true}`,
			`{"version":"1.0.0","sha256":"` + validHex + `"} trailing`,
			"   \n",
		}
		for _, body := range badMarks {
			if err := os.WriteFile(filepath.Join(slot, heldFile), []byte(body), 0o640); err != nil {
				t.Fatal(err)
			}
			if _, exists, err := readHeldMark(slot); err == nil || !exists {
				t.Fatalf("readHeldMark accepted malformed mark %q: exists=%v err=%v", body, exists, err)
			}
			if err := a.StartPlugin(id); err == nil {
				t.Fatalf("StartPlugin accepted malformed mark %q", body)
			}
			if err := a.StartPluginBound(id, "1.0.0", validHex); err == nil {
				t.Fatalf("StartPluginBound accepted malformed mark %q", body)
			}
			if !heldMark(slot) {
				t.Fatalf("Start removed malformed mark %q", body)
			}
		}
	})
}

func TestD6207ReadPathsDoNotRehashArchivesOnRender(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const heldID = "org.example.heldread"
	const refusedID = "org.example.refusedread"
	rawHeld := signD6207NativePkg(t, role, heldID, "1.0.0", []string{"fs.private"}, "held")

	wd := t.TempDir()
	t.Chdir(wd)
	heldSlot := filepath.Join("plugins", heldID)
	if err := os.MkdirAll(heldSlot, 0o750); err != nil {
		t.Fatal(err)
	}
	heldPkg := filepath.Join(heldSlot, heldID+"-1.0.0.aiiospkg")
	if err := os.WriteFile(heldPkg, rawHeld, 0o640); err != nil {
		t.Fatal(err)
	}
	wantHeldSHA, err := archiveSHA256(heldPkg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeHeldMark(heldSlot); err != nil {
		t.Fatal(err)
	}

	cfg := defaultConfig()
	cfg.Plugins.Autoload = "T1"
	a := New(cfg)
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	rt := &auditDiscoveryRuntime{a: a}
	f := pluginfacility.New(pluginfacility.Config{
		Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a)},
		Discover: a.discoverPlugins,
	})
	a.facilityOnce.Do(func() { a.facility = f })
	ctx, cancel := context.WithCancel(context.Background())
	f.Attach(ctx)
	t.Cleanup(func() { cancel(); f.Close() })

	if views := a.catalogViews(); views != nil {
		t.Fatalf("catalogViews with nil catalog = %+v, want nil", views)
	}
	if n := a.catalogUpdateCount(); n != 0 {
		t.Fatalf("catalogUpdateCount with nil catalog = %d, want 0", n)
	}

	f.Rescan(a.pluginPolicy(*a.cfg, packagefmt.TierT1, false))

	const wantRefusedSHA = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const wantTargetSHA = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	ref := &pluginfacility.Refusal{
		PluginID: refusedID, Version: "1.0.0", Stage: pluginfacility.StageRegister,
		Class: pluginfacility.ClassPermanent, Cause: errors.New("schema refused"),
	}
	a.pluginMu.Lock()
	a.pluginLife = map[string]pluginLifecycle{
		refusedID: {
			version: "1.0.0", phase: lifeRefused, reason: refusalReason(ref), since: time.Now().UTC(),
			view: pluginfacility.InstanceView{
				ID: refusedID, Version: "1.0.0", State: pluginfacility.StateRefused,
				Dir: filepath.Join("plugins", refusedID), Package: filepath.Join("plugins", refusedID, "absent.aiiospkg"),
				ArchiveSHA256: wantRefusedSHA, Refusal: ref,
			},
		},
	}
	a.pluginMu.Unlock()

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{
			{
				ID: refusedID, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: "https://example.test/refused-1.1.0.aiiospkg", SHA256: wantTargetSHA, Size: 50,
				}},
			},
		},
	})
	a.catalog.Open(catDir, "", root, nil)

	if err := os.Remove(heldPkg); err != nil {
		t.Fatal(err)
	}
	st := a.pluginsState(a.cfg)
	if st.CatalogUpdates != 1 || a.catalogUpdateCount() != 1 {
		t.Fatalf("CatalogUpdates = %d / %d, want 1", st.CatalogUpdates, a.catalogUpdateCount())
	}
	var gotHeld, gotRefused string
	for _, pv := range st.Pending {
		if pv.ID == heldID {
			gotHeld = pv.StartSHA256
		}
		if pv.ID == refusedID {
			gotRefused = pv.FromSHA256
		}
	}
	if gotHeld != wantHeldSHA {
		t.Fatalf("held StartSHA256 after archive removal = %q, want verified %q", gotHeld, wantHeldSHA)
	}
	if gotRefused != wantRefusedSHA {
		t.Fatalf("refused FromSHA256 without disk file = %q, want verified %q", gotRefused, wantRefusedSHA)
	}
}

func TestD6207PreDiscoveryCustomDirectoryRefusesBeforeScan(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const id = "org.example.predisc"
	rawCustom := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "custom")
	rawNew := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "new")

	var fetches atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		_, _ = w.Write(rawNew)
	}))
	t.Cleanup(srv.Close)

	wd := t.TempDir()
	t.Chdir(wd)
	tmpNew := filepath.Join(wd, "new.tmp")
	if err := os.WriteFile(tmpNew, rawNew, 0o640); err != nil {
		t.Fatal(err)
	}
	shaNew, err := archiveSHA256(tmpNew)
	if err != nil {
		t.Fatal(err)
	}

	customDir := filepath.Join("plugins", "custom-voice")
	if err := os.MkdirAll(customDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customDir, "hand-placed.aiiospkg"), rawCustom, 0o640); err != nil {
		t.Fatal(err)
	}

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{{
			ID: id, Version: "1.1.0", Tier: "T3",
			Packages: []plugincatalog.CatalogPackage{{
				Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				URL: srv.URL + "/new.aiiospkg", SHA256: shaNew, Size: int64(len(rawNew)),
			}},
		}},
	})

	a := New(defaultConfig())
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()

	err = a.InstallFromCatalog(context.Background(), id)
	var ref *CatalogInstallRefusal
	if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-voice") {
		t.Fatalf("pre-discovery custom-dir install: got %v, want custom_slot naming plugins/custom-voice", err)
	}
	if fetches.Load() != 0 {
		t.Fatalf("pre-discovery custom-dir install fetched %d times, want 0", fetches.Load())
	}
	if _, serr := os.Stat(filepath.Join("plugins", id)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("pre-discovery custom-dir install created second canonical slot plugins/%s", id)
	}

	if err := os.RemoveAll(customDir); err != nil {
		t.Fatal(err)
	}
	if err := a.InstallFromCatalog(context.Background(), id); err != nil {
		t.Fatalf("install after removing custom directory failed: %v", err)
	}
}

func TestD6207PostPublishInterruptedAndFailedCleanupConvergeHeldRelease(t *testing.T) {
	copyDirFiles := func(t *testing.T, src, dst string) {
		t.Helper()
		if err := os.MkdirAll(dst, 0o750); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			raw, rerr := os.ReadFile(filepath.Join(src, e.Name()))
			if rerr != nil {
				t.Fatal(rerr)
			}
			if werr := os.WriteFile(filepath.Join(dst, e.Name()), raw, 0o640); werr != nil {
				t.Fatal(werr)
			}
		}
	}

	t.Run("crash_after_replace_before_keepOnly_converges_on_reopen", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.postpub"
		rawV1 := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
		rawV2 := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private", "memory.read"}, "v2")
		urlV2, shaV2 := servePackage(t, rawV2)

		liveDir := t.TempDir()
		crashDir := t.TempDir()
		t.Chdir(liveDir)

		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		v1Path := filepath.Join(slot, id+"-1.0.0.aiiospkg")
		if err := os.WriteFile(v1Path, rawV1, 0o640); err != nil {
			t.Fatal(err)
		}
		shaV1, err := archiveSHA256(v1Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{Version: "1.0.0", SHA256: shaV1, RequireBound: true}); err != nil {
			t.Fatal(err)
		}

		catDir, _, root := signedCatalogDir(t, liveDir, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlV2, SHA256: shaV2, Size: int64(len(rawV2)),
				}},
			}},
		})

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()

		a.placeAfterPublish = func() {
			copyDirFiles(t, slot, filepath.Join(crashDir, "plugins", id))
		}

		if err := a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaV2, FromSHA256: shaV1,
		}); err != nil {
			t.Fatalf("live replacement failed: %v", err)
		}

		t.Chdir(crashDir)
		crashSlot := filepath.Join("plugins", id)
		pkgsBefore, err := slotPackageFiles(crashSlot)
		if err != nil || len(pkgsBefore) != 2 {
			t.Fatalf("expected 2 archives in crash snapshot, got %v (err=%v)", pkgsBefore, err)
		}

		cfg2 := defaultConfig()
		cfg2.Plugins.Autoload = "T1"
		a2 := New(cfg2)
		a2.sweepPoke = make(chan struct{}, 4)
		a2.pluginOpts = &pluginhost.Options{Roots: roots}
		rt := &auditDiscoveryRuntime{a: a2}
		f2 := pluginfacility.New(pluginfacility.Config{
			Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a2)},
			Discover: a2.discoverPlugins,
		})
		a2.facilityOnce.Do(func() { a2.facility = f2 })
		ctx, cancel := context.WithCancel(context.Background())
		f2.Attach(ctx)
		t.Cleanup(func() { cancel(); f2.Close() })
		scan := func() { f2.Rescan(a2.pluginPolicy(*a2.cfg, packagefmt.TierT1, false)) }

		scan()
		for _, sk := range f2.Snapshot().Skips {
			if sk.Kind == pluginfacility.SkipAmbiguous {
				t.Fatalf("post-publish crash reported SkipAmbiguous instead of converging: %+v", sk)
			}
		}
		pkgsAfter, err := slotPackageFiles(crashSlot)
		if err != nil || len(pkgsAfter) != 1 || filepath.Base(pkgsAfter[0]) != id+"-1.1.0.aiiospkg" {
			t.Fatalf("slot did not converge to sole 1.1.0 archive: %v (err=%v)", pkgsAfter, err)
		}
		if rt.starts.Load() != 0 || a2.activePlugin(id) != nil {
			t.Fatalf("converged held release auto-started without Start: starts=%d", rt.starts.Load())
		}
		rec, exists, rerr := readHeldMark(crashSlot)
		if rerr != nil || !exists || rec.Version != "1.1.0" || rec.SHA256 != shaV2 || rec.Prior != nil {
			t.Fatalf("converged hold mark unexpected: rec=%+v exists=%v err=%v", rec, exists, rerr)
		}
		pending := a2.pluginPendingViews()
		if len(pending) != 1 || pending[0].Phase != lifeUnstarted || pending[0].Version != "1.1.0" || pending[0].StartSHA256 != shaV2 {
			t.Fatalf("converged Start card unexpected: %+v", pending)
		}

		if err := a2.StartPluginBound(id, "1.0.0", shaV1); err == nil {
			t.Fatal("stale 1.0.0 Start unexpectedly succeeded on converged 1.1.0 slot")
		}
		if err := a2.StartPlugin(id); err == nil {
			t.Fatal("legacy ID-only Start unexpectedly succeeded on converged 1.1.0 slot")
		}
		if !heldMark(crashSlot) || rt.starts.Load() != 0 {
			t.Fatalf("refused Starts altered hold or started plugin: held=%v starts=%d", heldMark(crashSlot), rt.starts.Load())
		}

		if err := a2.StartPluginBound(id, pending[0].Version, pending[0].StartSHA256); err != nil {
			t.Fatalf("bound Start for converged 1.1.0 failed: %v", err)
		}
		scan()
		auditDiscoveryWait(t, "converged 1.1.0 release to activate after bound Start", func() bool {
			return rt.starts.Load() == 1 && a2.activePlugin(id) != nil
		})
	})

	t.Run("persistent_keepOnly_failure_preserves_prior_and_recovers_once_removable", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.persistfail"
		rawV1 := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
		rawV2 := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private", "memory.read"}, "v2")
		urlV2, shaV2 := servePackage(t, rawV2)

		wd := t.TempDir()
		t.Chdir(wd)
		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		v1Path := filepath.Join(slot, id+"-1.0.0.aiiospkg")
		if err := os.WriteFile(v1Path, rawV1, 0o640); err != nil {
			t.Fatal(err)
		}
		shaV1, err := archiveSHA256(v1Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{Version: "1.0.0", SHA256: shaV1, RequireBound: true}); err != nil {
			t.Fatal(err)
		}

		catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlV2, SHA256: shaV2, Size: int64(len(rawV2)),
				}},
			}},
		})

		var blockOldRemove atomic.Bool
		blockOldRemove.Store(true)
		remover := func(path string) error {
			if blockOldRemove.Load() && strings.HasSuffix(path, id+"-1.0.0.aiiospkg") {
				return &fs.PathError{Op: "remove", Path: path, Err: fs.ErrPermission}
			}
			return os.Remove(path)
		}

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()
		a.removePkgFile = remover

		err = a.InstallFromCatalogBound(context.Background(), id, CatalogInstallExpect{
			TargetVersion: "1.1.0", TargetSHA256: shaV2, FromSHA256: shaV1,
		})
		if err == nil || !strings.Contains(err.Error(), "is in place, but") {
			t.Fatalf("expected post-publish cleanup warning, got %v", err)
		}
		rec, exists, rerr := readHeldMark(slot)
		if rerr != nil || !exists || rec.Version != "1.1.0" || rec.SHA256 != shaV2 || rec.Prior == nil || rec.Prior.SHA256 != shaV1 {
			t.Fatalf("failed keepOnly cleared or damaged Prior on hold mark: rec=%+v exists=%v err=%v", rec, exists, rerr)
		}

		cfg2 := defaultConfig()
		cfg2.Plugins.Autoload = "T1"
		a2 := New(cfg2)
		a2.sweepPoke = make(chan struct{}, 4)
		a2.pluginOpts = &pluginhost.Options{Roots: roots}
		a2.removePkgFile = remover
		rt := &auditDiscoveryRuntime{a: a2}
		f2 := pluginfacility.New(pluginfacility.Config{
			Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a2)},
			Discover: a2.discoverPlugins,
		})
		a2.facilityOnce.Do(func() { a2.facility = f2 })
		ctx, cancel := context.WithCancel(context.Background())
		f2.Attach(ctx)
		t.Cleanup(func() { cancel(); f2.Close() })
		scan := func() { f2.Rescan(a2.pluginPolicy(*a2.cfg, packagefmt.TierT1, false)) }

		scan()
		for _, sk := range f2.Snapshot().Skips {
			if sk.Kind == pluginfacility.SkipAmbiguous {
				t.Fatalf("persistent two-file slot reported SkipAmbiguous: %+v", sk)
			}
		}
		pending := a2.pluginPendingViews()
		if len(pending) != 1 || pending[0].Phase != lifeUnstarted || pending[0].Version != "1.1.0" || pending[0].StartSHA256 != shaV2 {
			t.Fatalf("persistent two-file Start card unexpected: %+v", pending)
		}

		if err := a2.StartPluginBound(id, "1.0.0", shaV1); err == nil {
			t.Fatal("stale 1.0.0 Start unexpectedly succeeded")
		}
		if err := a2.StartPlugin(id); err == nil {
			t.Fatal("legacy Start unexpectedly succeeded")
		}
		if err := a2.StartPluginBound(id, "1.1.0", shaV2); err == nil {
			t.Fatal("bound Start removed hold mark even though superseded archive could not be deleted")
		}
		if rec, exists, rerr = readHeldMark(slot); rerr != nil || !exists || rec.Prior == nil || rt.starts.Load() != 0 {
			t.Fatalf("refused Start under persistent cleanup failure altered hold/Prior or started plugin: rec=%+v exists=%v err=%v starts=%d", rec, exists, rerr, rt.starts.Load())
		}

		blockOldRemove.Store(false)
		if err := a2.StartPluginBound(id, "1.1.0", shaV2); err != nil {
			t.Fatalf("bound Start after cleanup unblocked failed: %v", err)
		}
		pkgsFinal, err := slotPackageFiles(slot)
		if err != nil || len(pkgsFinal) != 1 || filepath.Base(pkgsFinal[0]) != id+"-1.1.0.aiiospkg" {
			t.Fatalf("slot archives after recovery = %v (err=%v)", pkgsFinal, err)
		}
		scan()
		auditDiscoveryWait(t, "1.1.0 to activate after cleanup unblocked", func() bool {
			return rt.starts.Load() == 1 && a2.activePlugin(id) != nil
		})
	})

	t.Run("three_entry_slots_fail_closed_and_preserve_every_path", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.realambig"
		rawV1 := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
		rawV2 := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "v2")
		rawV3 := signD6207NativePkg(t, role, id, "1.2.0", []string{"fs.private"}, "v3")

		cases := []struct {
			name  string
			files map[string][]byte
		}{
			{
				name: "v1_v2_plus_unrelated_v3",
				files: map[string][]byte{
					id + "-1.0.0.aiiospkg": rawV1,
					id + "-1.1.0.aiiospkg": rawV2,
					id + "-1.2.0.aiiospkg": rawV3,
				},
			},
			{
				name: "v1_v2_plus_extra_same_content_predecessor_copy",
				files: map[string][]byte{
					id + "-1.0.0.aiiospkg":        rawV1,
					id + "-1.0.0-backup.aiiospkg": rawV1,
					id + "-1.1.0.aiiospkg":        rawV2,
				},
			},
			{
				name: "v1_v2_plus_extra_same_content_intended_copy",
				files: map[string][]byte{
					id + "-1.0.0.aiiospkg":      rawV1,
					id + "-1.1.0.aiiospkg":      rawV2,
					id + "-1.1.0-copy.aiiospkg": rawV2,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				wd := t.TempDir()
				t.Chdir(wd)
				slot := filepath.Join("plugins", id)
				if err := os.MkdirAll(slot, 0o750); err != nil {
					t.Fatal(err)
				}
				for name, raw := range tc.files {
					if err := os.WriteFile(filepath.Join(slot, name), raw, 0o640); err != nil {
						t.Fatal(err)
					}
				}
				shaV1, err := archiveSHA256(filepath.Join(slot, id+"-1.0.0.aiiospkg"))
				if err != nil {
					t.Fatal(err)
				}
				shaV2, err := archiveSHA256(filepath.Join(slot, id+"-1.1.0.aiiospkg"))
				if err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{
					Version: "1.1.0", SHA256: shaV2, RequireBound: true, Prior: &heldMarkTarget{Version: "1.0.0", SHA256: shaV1},
				}); err != nil {
					t.Fatal(err)
				}

				a := New(defaultConfig())
				a.pluginOpts = &pluginhost.Options{Roots: roots}
				disc := a.discoverPlugins()
				if len(disc.Ambiguous) != 1 || len(disc.Found) != 0 {
					t.Fatalf("%s: expected Ambiguous, got %+v", tc.name, disc)
				}
				if err := a.StartPluginBound(id, "1.1.0", shaV2); err == nil {
					t.Fatalf("%s: Start unexpectedly succeeded on three-entry slot", tc.name)
				}

				for name, wantBytes := range tc.files {
					gotBytes, rerr := os.ReadFile(filepath.Join(slot, name))
					if rerr != nil || !bytes.Equal(gotBytes, wantBytes) {
						t.Fatalf("%s: path %s was deleted or altered (err=%v)", tc.name, name, rerr)
					}
				}
				rec, exists, rerr := readHeldMark(slot)
				if rerr != nil || !exists || rec.SHA256 != shaV2 || rec.Prior == nil || rec.Prior.SHA256 != shaV1 {
					t.Fatalf("%s: hold mark altered on ambiguous three-entry slot: rec=%+v exists=%v err=%v", tc.name, rec, exists, rerr)
				}
			})
		}
	})
}

func TestD6207BracketedCustomDirAndTransientSiblingReadFailure(t *testing.T) {
	t.Run("bracketed_custom_dir_refused_before_first_discovery", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.bracketed"
		rawCustom := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "custom")
		rawNew := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "new")

		var fetches atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fetches.Add(1)
			_, _ = w.Write(rawNew)
		}))
		t.Cleanup(srv.Close)

		wd := t.TempDir()
		t.Chdir(wd)
		tmpNew := filepath.Join(wd, "new.tmp")
		if err := os.WriteFile(tmpNew, rawNew, 0o640); err != nil {
			t.Fatal(err)
		}
		shaNew, err := archiveSHA256(tmpNew)
		if err != nil {
			t.Fatal(err)
		}

		customDir := filepath.Join("plugins", "custom[old]")
		if err := os.MkdirAll(customDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(customDir, "bundle.aiiospkg"), rawCustom, 0o640); err != nil {
			t.Fatal(err)
		}

		catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.1.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: srv.URL + "/new.aiiospkg", SHA256: shaNew, Size: int64(len(rawNew)),
				}},
			}},
		})

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()

		if disc := a.discoverPlugins(); len(disc.Found) != 1 || disc.Found[0].Dir != customDir {
			t.Fatalf("discoverPlugins did not find bracketed dir: %+v", disc)
		}

		err = a.InstallFromCatalog(context.Background(), id)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom[old]") {
			t.Fatalf("bracketed custom dir install: got %v, want custom_slot naming plugins/custom[old]", err)
		}
		if fetches.Load() != 0 {
			t.Fatalf("bracketed custom dir fetched %d times, want 0", fetches.Load())
		}
		if _, serr := os.Stat(filepath.Join("plugins", id)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("bracketed custom dir created second canonical slot plugins/%s", id)
		}
	})

	t.Run("dot_prefixed_custom_dir_refused_before_first_discovery", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.dotcustom"
		const okID = "org.example.dotunrelated"
		rawCustom := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "dot-custom")
		rawNew := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "dot-new")
		rawOK := signD6207NativePkg(t, role, okID, "1.0.0", []string{"fs.private"}, "dot-ok")

		var fetches atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fetches.Add(1)
			if strings.HasSuffix(r.URL.Path, "/ok.aiiospkg") {
				_, _ = w.Write(rawOK)
				return
			}
			_, _ = w.Write(rawNew)
		}))
		t.Cleanup(srv.Close)

		wd := t.TempDir()
		t.Chdir(wd)
		tmpNew := filepath.Join(wd, "new.tmp")
		_ = os.WriteFile(tmpNew, rawNew, 0o640)
		shaNew, _ := archiveSHA256(tmpNew)
		tmpOK := filepath.Join(wd, "ok.tmp")
		_ = os.WriteFile(tmpOK, rawOK, 0o640)
		shaOK, _ := archiveSHA256(tmpOK)

		dotDir := filepath.Join("plugins", ".custom-hidden")
		if err := os.MkdirAll(dotDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dotDir, "bundle.aiiospkg"), rawCustom, 0o640); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join("plugins", ".kept-other+other-1.0.0.aiiospkg"), []byte("staging"), 0o640); err != nil {
			t.Fatal(err)
		}

		catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{
					ID: id, Version: "1.1.0", Tier: "T3",
					Packages: []plugincatalog.CatalogPackage{{
						Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
						URL: srv.URL + "/new.aiiospkg", SHA256: shaNew, Size: int64(len(rawNew)),
					}},
				},
				{
					ID: okID, Version: "1.0.0", Tier: "T3",
					Packages: []plugincatalog.CatalogPackage{{
						Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
						URL: srv.URL + "/ok.aiiospkg", SHA256: shaOK, Size: int64(len(rawOK)),
					}},
				},
			},
		})

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()

		if disc := a.discoverPlugins(); len(disc.Found) != 1 || disc.Found[0].Dir != dotDir {
			t.Fatalf("discoverPlugins did not recognize dot-prefixed dir: %+v", disc)
		}

		err := a.InstallFromCatalog(context.Background(), id)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/.custom-hidden") {
			t.Fatalf("dot-prefixed custom dir install: got %v, want custom_slot naming plugins/.custom-hidden", err)
		}
		if fetches.Load() != 0 {
			t.Fatalf("dot-prefixed custom dir fetched %d times, want 0", fetches.Load())
		}
		if _, serr := os.Stat(filepath.Join("plugins", id)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("dot-prefixed custom dir created canonical slot plugins/%s", id)
		}

		if err := a.InstallFromCatalog(context.Background(), okID); err != nil {
			t.Fatalf("unrelated install beside dot-prefixed custom dir failed: %v", err)
		}
	})

	t.Run("transient_sibling_read_failure_refuses_then_retry_succeeds", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const id = "org.example.readfail"
		const sibID = "org.example.othersib"
		rawSib := signD6207NativePkg(t, role, sibID, "1.0.0", []string{"fs.private"}, "sib")
		rawNew := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "new")

		var fetches atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fetches.Add(1)
			_, _ = w.Write(rawNew)
		}))
		t.Cleanup(srv.Close)

		wd := t.TempDir()
		t.Chdir(wd)
		tmpNew := filepath.Join(wd, "new.tmp")
		if err := os.WriteFile(tmpNew, rawNew, 0o640); err != nil {
			t.Fatal(err)
		}
		shaNew, err := archiveSHA256(tmpNew)
		if err != nil {
			t.Fatal(err)
		}

		sibDir := filepath.Join("plugins", "other-sib")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		sibPath := filepath.Join(sibDir, "other.aiiospkg")
		if err := os.WriteFile(sibPath, rawSib, 0o640); err != nil {
			t.Fatal(err)
		}

		catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.0.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: srv.URL + "/new.aiiospkg", SHA256: shaNew, Size: int64(len(rawNew)),
				}},
			}},
		})

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", root, nil)
		a.pkgFetch = loopbackFetcher()

		var failRead atomic.Bool
		failRead.Store(true)
		a.verifySiblingFile = func(path string, r packagefmt.TrustRoots) (*packagefmt.Result, error) {
			if failRead.Load() {
				return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
			}
			return packagefmt.VerifyFile(path, r)
		}
		err = a.InstallFromCatalog(context.Background(), id)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "place" {
			t.Fatalf("transient pre-fetch read failure: got %v, want place refusal", err)
		}
		if fetches.Load() != 0 {
			t.Fatalf("transient pre-fetch read failure fetched %d times, want 0", fetches.Load())
		}
		if _, serr := os.Stat(filepath.Join("plugins", id)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("transient pre-fetch read failure created slot plugins/%s", id)
		}

		failRead.Store(false)
		loopDir := filepath.Join("plugins", "loop-sib")
		if err := os.MkdirAll(loopDir, 0o750); err != nil {
			t.Fatal(err)
		}
		loopPath := filepath.Join(loopDir, "loop.aiiospkg")
		if err := os.Symlink("loop.aiiospkg", loopPath); err != nil {
			t.Fatal(err)
		}
		err = a.InstallFromCatalog(context.Background(), id)
		if !errors.As(err, &ref) || ref.Reason != "place" {
			t.Fatalf("ELOOP sibling stat failure: got %v, want place refusal", err)
		}
		if fetches.Load() != 0 {
			t.Fatalf("ELOOP sibling stat failure fetched %d times, want 0", fetches.Load())
		}
		if err := os.RemoveAll(loopDir); err != nil {
			t.Fatal(err)
		}

		lateDir := filepath.Join("plugins", "late-unreadable")
		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" {
				failRead.Store(true)
				_ = os.MkdirAll(lateDir, 0o750)
				_ = os.WriteFile(filepath.Join(lateDir, "late.aiiospkg"), rawSib, 0o640)
			}
		}
		t.Cleanup(func() { installStep = wasStep })
		err = a.InstallFromCatalog(context.Background(), id)
		installStep = wasStep
		if !errors.As(err, &ref) || ref.Reason != "place" {
			t.Fatalf("mid-download transient read failure: got %v, want place refusal", err)
		}
		if _, serr := os.Stat(filepath.Join("plugins", id)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("mid-download transient read failure created slot plugins/%s", id)
		}
		if m := stagingLeftovers("."); len(m) != 0 {
			t.Fatalf("staging leftovers after mid-download refusal: %v", m)
		}

		failRead.Store(false)
		if err := a.InstallFromCatalog(context.Background(), id); err != nil {
			t.Fatalf("retry after transient read failure cleared failed: %v", err)
		}
	})
}

func TestD6207SiblingVerificationMemoizedAndNeverHoldsInstallMu(t *testing.T) {
	role, roots := newD6207TestRole(t)
	wd := t.TempDir()
	t.Chdir(wd)

	var fixedSibPaths []string
	for i := 1; i <= 4; i++ {
		sibID := "org.example.sib" + string(rune('0'+i))
		raw := signD6207NativePkg(t, role, sibID, "1.0.0", []string{"fs.private"}, sibID)
		dir := filepath.Join("plugins", "sib-"+string(rune('0'+i)))
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, sibID+"-1.0.0.aiiospkg")
		if err := os.WriteFile(p, raw, 0o640); err != nil {
			t.Fatal(err)
		}
		fixedSibPaths = append(fixedSibPaths, p)
	}
	corruptDir := filepath.Join("plugins", "sib-corrupt")
	if err := os.MkdirAll(corruptDir, 0o750); err != nil {
		t.Fatal(err)
	}
	corruptPath := filepath.Join(corruptDir, "bad.aiiospkg")
	if err := os.WriteFile(corruptPath, []byte("not a valid gzip tar archive"), 0o640); err != nil {
		t.Fatal(err)
	}
	fixedSibPaths = append(fixedSibPaths, corruptPath)

	rawA := signD6207NativePkg(t, role, "org.example.insta", "1.0.0", []string{"fs.private"}, "A")
	rawB := signD6207NativePkg(t, role, "org.example.instb", "1.0.0", []string{"fs.private"}, "B")
	rawC := signD6207NativePkg(t, role, "org.example.instc", "1.0.0", []string{"fs.private"}, "C")
	urlA, shaA := servePackage(t, rawA)
	urlB, shaB := servePackage(t, rawB)
	urlC, shaC := servePackage(t, rawC)

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{
			{
				ID: "org.example.insta", Version: "1.0.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlA, SHA256: shaA, Size: int64(len(rawA)),
				}},
			},
			{
				ID: "org.example.instb", Version: "1.0.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlB, SHA256: shaB, Size: int64(len(rawB)),
				}},
			},
			{
				ID: "org.example.instc", Version: "1.0.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlC, SHA256: shaC, Size: int64(len(rawC)),
				}},
			},
		},
	})

	a := New(defaultConfig())
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()

	var mu sync.Mutex
	callsByPath := map[string]int{}
	a.verifySiblingFile = func(path string, r packagefmt.TrustRoots) (*packagefmt.Result, error) {

		if !a.installMu.TryLock() {
			t.Errorf("verifySiblingFile(%s) executed while installMu was held!", path)
		} else {
			a.installMu.Unlock()
		}
		mu.Lock()
		callsByPath[filepath.Clean(path)]++
		mu.Unlock()
		return packagefmt.VerifyFile(path, r)
	}

	if err := a.InstallFromCatalog(context.Background(), "org.example.insta"); err != nil {
		t.Fatalf("install instA failed: %v", err)
	}
	for _, p := range fixedSibPaths {
		if got := callsByPath[filepath.Clean(p)]; got != 1 {
			t.Fatalf("after instA: verify calls for %s = %d, want 1", p, got)
		}
	}

	if err := a.InstallFromCatalog(context.Background(), "org.example.instb"); err != nil {
		t.Fatalf("install instB failed: %v", err)
	}
	for _, p := range fixedSibPaths {
		if got := callsByPath[filepath.Clean(p)]; got != 1 {
			t.Fatalf("after instB: verify calls for unchanged sibling %s = %d, want 1", p, got)
		}
	}

	lateDir := filepath.Join("plugins", "custom-late")
	latePath := filepath.Join(lateDir, "late-c.aiiospkg")
	wasStep := installStep
	installStep = func(step string) {
		if step == "fetched" {
			_ = os.MkdirAll(lateDir, 0o750)
			_ = os.WriteFile(latePath, rawC, 0o640)
		}
	}
	t.Cleanup(func() { installStep = wasStep })
	err := a.InstallFromCatalog(context.Background(), "org.example.instc")
	installStep = wasStep
	var ref *CatalogInstallRefusal
	if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-late") {
		t.Fatalf("mid-download custom sibling: got %v, want custom_slot naming plugins/custom-late", err)
	}
	if _, serr := os.Stat(filepath.Join("plugins", "org.example.instc")); !errors.Is(serr, os.ErrNotExist) {
		t.Fatal("mid-download custom sibling still created canonical slot plugins/org.example.instc")
	}
	if got := callsByPath[filepath.Clean(latePath)]; got != 1 {
		t.Fatalf("late custom sibling verify calls = %d, want 1", got)
	}
	for _, p := range fixedSibPaths {
		if got := callsByPath[filepath.Clean(p)]; got != 1 {
			t.Fatalf("after instC: verify calls for unchanged sibling %s = %d, want 1", p, got)
		}
	}
}

func TestD6207ConcurrentRecoveryAndNextInstallHoldOrdering(t *testing.T) {
	setupInterrupted := func(t *testing.T, id string) (roots packagefmt.TrustRoots, rawV1, rawV2, rawV3 []byte, shaV1, shaV2, shaV3, slot, catDir string, catRoot *sigenvelope.PublicKeyEnvelope) {
		t.Helper()
		role, r := newD6207TestRole(t)
		roots = r
		rawV1 = signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
		rawV2 = signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private", "memory.read"}, "v2")
		rawV3 = signD6207NativePkg(t, role, id, "1.2.0", []string{"fs.private", "memory.read", "fs.workspace"}, "v3")
		var urlV3 string
		urlV3, shaV3 = servePackage(t, rawV3)

		wd := t.TempDir()
		t.Chdir(wd)
		slot = filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		v1Path := filepath.Join(slot, id+"-1.0.0.aiiospkg")
		v2Path := filepath.Join(slot, id+"-1.1.0.aiiospkg")
		if err := os.WriteFile(v1Path, rawV1, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(v2Path, rawV2, 0o640); err != nil {
			t.Fatal(err)
		}
		var err error
		if shaV1, err = archiveSHA256(v1Path); err != nil {
			t.Fatal(err)
		}
		if shaV2, err = archiveSHA256(v2Path); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{
			Version: "1.1.0", SHA256: shaV2, RequireBound: true,
			Prior: &heldMarkTarget{Version: "1.0.0", SHA256: shaV1},
		}); err != nil {
			t.Fatal(err)
		}
		catDir, _, catRoot = signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.2.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlV3, SHA256: shaV3, Size: int64(len(rawV3)),
				}},
			}},
		})
		return
	}

	verifyReopenedOnlyStartable := func(t *testing.T, roots packagefmt.TrustRoots, id, slot, wantVer, wantSHA string, staleVers, staleSHAs []string) {
		t.Helper()
		rec, exists, rerr := readHeldMark(slot)
		if rerr != nil || !exists || !rec.RequireBound || rec.Version != wantVer || rec.SHA256 != wantSHA || rec.Prior != nil {
			t.Fatalf("reopen hold mark mismatch: rec=%+v exists=%v err=%v, want ver=%s sha=%s Prior=nil", rec, exists, rerr, wantVer, wantSHA)
		}
		pkgs, perr := slotPackageFiles(slot)
		if perr != nil || len(pkgs) != 1 {
			t.Fatalf("reopen slot packages = %v (err=%v), want 1 archive", pkgs, perr)
		}
		diskSHA, derr := archiveSHA256(pkgs[0])
		if derr != nil || diskSHA != wantSHA {
			t.Fatalf("reopen archive sha = %s (err=%v), want %s", diskSHA, derr, wantSHA)
		}

		cfg2 := defaultConfig()
		cfg2.Plugins.Autoload = "T1"
		a2 := New(cfg2)
		a2.sweepPoke = make(chan struct{}, 4)
		a2.pluginOpts = &pluginhost.Options{Roots: roots}
		rt := &auditDiscoveryRuntime{a: a2}
		f2 := pluginfacility.New(pluginfacility.Config{
			Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a2)},
			Discover: a2.discoverPlugins,
		})
		a2.facilityOnce.Do(func() { a2.facility = f2 })
		ctx, cancel := context.WithCancel(context.Background())
		f2.Attach(ctx)
		t.Cleanup(func() { cancel(); f2.Close() })
		scan := func() { f2.Rescan(a2.pluginPolicy(*a2.cfg, packagefmt.TierT1, false)) }

		scan()
		pending := a2.pluginPendingViews()
		if len(pending) != 1 || pending[0].Phase != lifeUnstarted || pending[0].Version != wantVer || pending[0].StartSHA256 != wantSHA {
			t.Fatalf("reopen pending card unexpected: %+v (want %s / %s)", pending, wantVer, wantSHA)
		}
		for i := range staleVers {
			if err := a2.StartPluginBound(id, staleVers[i], staleSHAs[i]); err == nil {
				t.Fatalf("stale Start(%s) unexpectedly succeeded", staleVers[i])
			}
		}
		if err := a2.StartPlugin(id); err == nil {
			t.Fatal("legacy ID-only Start unexpectedly succeeded")
		}
		if rt.starts.Load() != 0 || !heldMark(slot) {
			t.Fatalf("refused Starts altered hold or started plugin: starts=%d held=%v", rt.starts.Load(), heldMark(slot))
		}
		if err := a2.StartPluginBound(id, pending[0].Version, pending[0].StartSHA256); err != nil {
			t.Fatalf("bound Start(%s) failed: %v", wantVer, err)
		}
		scan()
		auditDiscoveryWait(t, "displayed release to activate after bound Start", func() bool {
			return rt.starts.Load() == 1 && a2.activePlugin(id) != nil
		})
	}

	t.Run("discovery_cleanup_serialized_before_next_install", func(t *testing.T) {
		const id = "org.example.raceclean"
		roots, _, _, _, shaV1, shaV2, shaV3, slot, catDir, catRoot := setupInterrupted(t, id)

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()

		atCleanup := make(chan struct{})
		releaseCleanup := make(chan struct{})
		var pausedOnce atomic.Bool
		a.removePkgFile = func(path string) error {
			if strings.HasSuffix(path, id+"-1.0.0.aiiospkg") && pausedOnce.CompareAndSwap(false, true) {
				close(atCleanup)
				<-releaseCleanup
			}
			return os.Remove(path)
		}

		discDone := make(chan pluginfacility.Discovery, 1)
		go func() {
			discDone <- a.discoverPlugins()
		}()
		<-atCleanup

		var installDone atomic.Bool
		installErr := make(chan error, 1)
		go func() {
			err := a.InstallFromCatalog(context.Background(), id)
			installDone.Store(true)
			installErr <- err
		}()

		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			if rec, exists, rerr := readHeldMark(slot); rerr == nil && exists && rec.SHA256 == shaV3 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if installDone.Load() {
			close(releaseCleanup)
			<-discDone
			t.Fatal("next install finished while discovery held slotsMu before clearPriorHeldMark")
		}
		preReleaseRec, preExists, preErr := readHeldMark(slot)
		close(releaseCleanup)
		disc := <-discDone
		ierr := <-installErr
		if preErr != nil || !preExists || preReleaseRec.SHA256 != shaV2 {
			t.Fatalf("install overwrote hold mark while discovery held slotsMu (pre-release=%+v, installErr=%v)", preReleaseRec, ierr)
		}
		if len(disc.Ambiguous) != 0 || len(disc.Found) != 1 {
			t.Fatalf("discovery failed to converge interrupted pair: %+v", disc)
		}
		if ierr != nil {
			t.Fatalf("next install failed after discovery released slotsMu: %v", ierr)
		}
		verifyReopenedOnlyStartable(t, roots, id, slot, "1.2.0", shaV3, []string{"1.0.0", "1.1.0"}, []string{shaV1, shaV2})
	})

	t.Run("next_install_serialized_before_discovery_on_success_and_rollback", func(t *testing.T) {
		for _, forceRollback := range []bool{false, true} {
			name := "success"
			if forceRollback {
				name = "rollback"
			}
			t.Run(name, func(t *testing.T) {
				const id = "org.example.raceplace"
				roots, _, _, _, shaV1, shaV2, shaV3, slot, catDir, catRoot := setupInterrupted(t, id)

				a := New(defaultConfig())
				a.sweepPoke = make(chan struct{}, 4)
				a.pluginOpts = &pluginhost.Options{Roots: roots}
				a.catalog.Open(catDir, "", catRoot, nil)
				a.pkgFetch = loopbackFetcher()

				atMark := make(chan struct{})
				releaseMark := make(chan struct{})
				a.placeAfterMark = func() {
					if forceRollback {

						matches, _ := filepath.Glob(filepath.Join("plugins", ".fetch-*"))
						for _, m := range matches {
							if !strings.HasSuffix(m, ".lock") {
								_ = os.Remove(m)
							}
						}
					}
					close(atMark)
					<-releaseMark
				}

				installErr := make(chan error, 1)
				go func() {
					installErr <- a.InstallFromCatalog(context.Background(), id)
				}()
				<-atMark

				var discDone atomic.Bool
				discCh := make(chan pluginfacility.Discovery, 1)
				go func() {
					d := a.discoverPlugins()
					discDone.Store(true)
					discCh <- d
				}()

				time.Sleep(50 * time.Millisecond)
				if discDone.Load() {
					t.Fatal("discoverPlugins bypassed slotsMu while placement held the slot")
				}

				close(releaseMark)
				err := <-installErr
				disc := <-discCh
				if len(disc.Ambiguous) != 0 || len(disc.Found) != 1 {
					t.Fatalf("discovery after %s unexpected: %+v", name, disc)
				}
				if forceRollback {
					var ref *CatalogInstallRefusal
					if !errors.As(err, &ref) || ref.Reason != "place" {
						t.Fatalf("forced rollback install: got %v, want place refusal", err)
					}
					verifyReopenedOnlyStartable(t, roots, id, slot, "1.1.0", shaV2, []string{"1.0.0", "1.2.0"}, []string{shaV1, shaV3})
				} else {
					if err != nil {
						t.Fatalf("install failed: %v", err)
					}
					verifyReopenedOnlyStartable(t, roots, id, slot, "1.2.0", shaV3, []string{"1.0.0", "1.1.0"}, []string{shaV1, shaV2})
				}
			})
		}
	})
}

func TestD6207SiblingCacheInvalidatesPreservedMetadataReplacement(t *testing.T) {
	role, roots := newD6207TestRole(t)
	wd := t.TempDir()
	t.Chdir(wd)

	const (
		fixedID   = "org.example.fixedsib"
		warm1ID   = "org.example.warm1"
		warm2ID   = "org.example.warm2"
		target1ID = "org.example.swaptarget1"
		target2ID = "org.example.swaptarget2"
	)
	rawFixed := signD6207NativePkg(t, role, fixedID, "1.0.0", []string{"fs.private"}, "fixed")
	rawWarm1 := signD6207NativePkg(t, role, warm1ID, "1.0.0", []string{"fs.private"}, "w1")
	rawWarm2 := signD6207NativePkg(t, role, warm2ID, "1.0.0", []string{"fs.private"}, "w2")
	rawT1 := signD6207NativePkg(t, role, target1ID, "1.0.0", []string{"fs.private"}, "t1")
	rawT2 := signD6207NativePkg(t, role, target2ID, "1.0.0", []string{"fs.private"}, "t2")
	corruptT1 := bytes.Repeat([]byte("X"), len(rawT1))
	corruptT1Alt := bytes.Repeat([]byte("Y"), len(rawT1))
	corruptT2 := bytes.Repeat([]byte("Z"), len(rawT2))

	urlW1, shaW1 := servePackage(t, rawWarm1)
	urlW2, shaW2 := servePackage(t, rawWarm2)
	urlT1, shaT1 := servePackage(t, rawT1)
	urlT2, shaT2 := servePackage(t, rawT2)

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{
			{ID: warm1ID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: urlW1, SHA256: shaW1, Size: int64(len(rawWarm1))}}},
			{ID: warm2ID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: urlW2, SHA256: shaW2, Size: int64(len(rawWarm2))}}},
			{ID: target1ID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: urlT1, SHA256: shaT1, Size: int64(len(rawT1))}}},
			{ID: target2ID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: urlT2, SHA256: shaT2, Size: int64(len(rawT2))}}},
		},
	})

	fixedTime := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	fixedDir := filepath.Join("plugins", "sib-unchanged")
	swap1Dir := filepath.Join("plugins", "sib-swap1")
	swap2Dir := filepath.Join("plugins", "sib-swap2")
	for _, d := range []string{fixedDir, swap1Dir, swap2Dir} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	fixedPath := filepath.Join(fixedDir, "fixed.aiiospkg")
	swap1Path := filepath.Join(swap1Dir, "bundle.aiiospkg")
	swap2Path := filepath.Join(swap2Dir, "bundle.aiiospkg")
	for _, item := range []struct {
		p string
		b []byte
	}{
		{fixedPath, rawFixed},
		{swap1Path, corruptT1},
		{swap2Path, corruptT2},
	} {
		if err := os.WriteFile(item.p, item.b, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(item.p, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}
	}

	time.Sleep(70 * time.Millisecond)

	a := New(defaultConfig())
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()

	var mu sync.Mutex
	calls := map[string]int{}
	a.verifySiblingFile = func(path string, r packagefmt.TrustRoots) (*packagefmt.Result, error) {
		if !a.installMu.TryLock() {
			t.Errorf("verifySiblingFile(%s) ran with installMu held", path)
		} else {
			a.installMu.Unlock()
		}
		mu.Lock()
		calls[filepath.Clean(path)]++
		mu.Unlock()
		return packagefmt.VerifyFile(path, r)
	}

	if err := a.InstallFromCatalog(context.Background(), warm1ID); err != nil {
		t.Fatalf("warm1 install failed: %v", err)
	}
	if err := a.InstallFromCatalog(context.Background(), warm2ID); err != nil {
		t.Fatalf("warm2 install failed: %v", err)
	}
	for _, p := range []string{fixedPath, swap1Path, swap2Path} {
		if got := calls[filepath.Clean(p)]; got != 1 {
			t.Fatalf("after warm2: calls[%s] = %d, want 1", p, got)
		}
	}

	tmpStage := filepath.Join(swap1Dir, ".tmp-replace")
	if err := os.WriteFile(tmpStage, rawT1, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmpStage, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpStage, swap1Path); err != nil {
		t.Fatal(err)
	}
	st1, _ := os.Stat(swap1Path)
	if st1.Size() != int64(len(corruptT1)) || !st1.ModTime().Equal(fixedTime) {
		t.Fatalf("rename did not preserve size/mtime: size=%d mtime=%v", st1.Size(), st1.ModTime())
	}
	err := a.InstallFromCatalog(context.Background(), target1ID)
	var ref *CatalogInstallRefusal
	if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/sib-swap1") {
		t.Fatalf("stale-negative rename replacement: got %v, want custom_slot naming plugins/sib-swap1", err)
	}
	if _, serr := os.Stat(filepath.Join("plugins", target1ID)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("stale-negative rename replacement created duplicate canonical slot plugins/%s", target1ID)
	}
	if got := calls[filepath.Clean(swap1Path)]; got != 2 {
		t.Fatalf("swap1 calls after rename = %d, want 2", got)
	}

	overwriteInPlace := func(path string, data []byte) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o640)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}
	}
	overwriteInPlace(swap1Path, corruptT1Alt)
	if err := a.InstallFromCatalog(context.Background(), target1ID); err != nil {
		t.Fatalf("stale-positive in-place overwrite blocked legitimate install of %s: %v", target1ID, err)
	}
	if got := calls[filepath.Clean(swap1Path)]; got != 3 {
		t.Fatalf("swap1 calls after in-place overwrite = %d, want 3", got)
	}

	overwriteInPlace(swap2Path, rawT2)
	err = a.InstallFromCatalog(context.Background(), target2ID)
	if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/sib-swap2") {
		t.Fatalf("stale-negative in-place overwrite: got %v, want custom_slot naming plugins/sib-swap2", err)
	}
	if _, serr := os.Stat(filepath.Join("plugins", target2ID)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("stale-negative in-place overwrite created duplicate canonical slot plugins/%s", target2ID)
	}
	if got := calls[filepath.Clean(swap2Path)]; got != 2 {
		t.Fatalf("swap2 calls after in-place overwrite = %d, want 2", got)
	}

	if got := calls[filepath.Clean(fixedPath)]; got != 1 {
		t.Fatalf("unchanged fixedPath verify calls = %d, want 1", got)
	}
}

func TestD6207ReopenPostPublishHeldPairControl(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const id = "org.example.reopenpair"
	rawV1 := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
	rawV2 := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private", "memory.read"}, "v2")

	wd := t.TempDir()
	t.Chdir(wd)
	slot := filepath.Join("plugins", id)
	if err := os.MkdirAll(slot, 0o750); err != nil {
		t.Fatal(err)
	}
	v1Path := filepath.Join(slot, id+"-1.0.0.aiiospkg")
	v2Path := filepath.Join(slot, id+"-1.1.0.aiiospkg")
	if err := os.WriteFile(v1Path, rawV1, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Path, rawV2, 0o640); err != nil {
		t.Fatal(err)
	}
	shaV1, err := archiveSHA256(v1Path)
	if err != nil {
		t.Fatal(err)
	}
	shaV2, err := archiveSHA256(v2Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{
		Version: "1.1.0", SHA256: shaV2, RequireBound: true,
		Prior: &heldMarkTarget{Version: "1.0.0", SHA256: shaV1},
	}); err != nil {
		t.Fatal(err)
	}

	cfg := defaultConfig()
	cfg.Plugins.Autoload = "T1"
	a := New(cfg)
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	rt := &auditDiscoveryRuntime{a: a}
	f := pluginfacility.New(pluginfacility.Config{
		Runtime:  realVerifyFakeStartRuntime{auditDiscoveryRuntime: rt, real: newPluginRuntime(a)},
		Discover: a.discoverPlugins,
	})
	a.facilityOnce.Do(func() { a.facility = f })
	ctx, cancel := context.WithCancel(context.Background())
	f.Attach(ctx)
	t.Cleanup(func() { cancel(); f.Close() })
	scan := func() { f.Rescan(a.pluginPolicy(*a.cfg, packagefmt.TierT1, false)) }

	scan()
	for _, sk := range f.Snapshot().Skips {
		if sk.Kind == pluginfacility.SkipAmbiguous {
			t.Fatalf("post-publish two-file held slot reported SkipAmbiguous: %+v", sk)
		}
	}
	pending := a.pluginPendingViews()
	if len(pending) != 1 || pending[0].Phase != lifeUnstarted || pending[0].Version != "1.1.0" || pending[0].StartSHA256 != shaV2 {
		t.Fatalf("reopened post-publish Start card unexpected: %+v", pending)
	}
	if err := a.StartPluginBound(id, "1.0.0", shaV1); err == nil {
		t.Fatal("stale 1.0.0 Start unexpectedly succeeded")
	}
	if err := a.StartPlugin(id); err == nil {
		t.Fatal("legacy ID-only Start unexpectedly succeeded")
	}
	if !heldMark(slot) || rt.starts.Load() != 0 {
		t.Fatalf("refused Starts altered hold or started plugin: held=%v starts=%d", heldMark(slot), rt.starts.Load())
	}
	if err := a.StartPluginBound(id, pending[0].Version, pending[0].StartSHA256); err != nil {
		t.Fatalf("bound Start for intended 1.1.0 failed: %v", err)
	}
	entries, rerr := os.ReadDir(slot)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var remaining []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".aiiospkg") {
			remaining = append(remaining, e.Name())
		}
	}
	if len(remaining) != 1 || remaining[0] != id+"-1.1.0.aiiospkg" {
		t.Fatalf("remaining archives after convergence = %v, want [%s]", remaining, id+"-1.1.0.aiiospkg")
	}
	scan()
	auditDiscoveryWait(t, "intended 1.1.0 to activate after bound Start", func() bool {
		return rt.starts.Load() == 1 && a.activePlugin(id) != nil
	})
}

func TestD6207InstallRefusesAmbiguousSlotPreservingEveryFileAndHold(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const id = "org.example.ambiginst"
	rawV1 := signD6207NativePkg(t, role, id, "1.0.0", []string{"fs.private"}, "v1")
	rawV2 := signD6207NativePkg(t, role, id, "1.1.0", []string{"fs.private"}, "v2")
	rawV3 := signD6207NativePkg(t, role, id, "1.2.0", []string{"fs.private"}, "v3")
	rawV4 := signD6207NativePkg(t, role, id, "1.3.0", []string{"fs.private"}, "v4")

	shaOf := func(b []byte) string {
		sum := sha256.Sum256(b)
		return "sha256:" + hex.EncodeToString(sum[:])
	}
	shaV1, shaV2, shaV4 := shaOf(rawV1), shaOf(rawV2), shaOf(rawV4)

	ambigCases := []struct {
		name  string
		files map[string][]byte
	}{
		{
			name: "v1_v2_plus_unrelated_v3",
			files: map[string][]byte{
				id + "-1.0.0.aiiospkg": rawV1,
				id + "-1.1.0.aiiospkg": rawV2,
				id + "-1.2.0.aiiospkg": rawV3,
			},
		},
		{
			name: "v1_v2_plus_extra_same_content_predecessor_copy",
			files: map[string][]byte{
				id + "-1.0.0.aiiospkg":        rawV1,
				id + "-1.0.0-backup.aiiospkg": rawV1,
				id + "-1.1.0.aiiospkg":        rawV2,
			},
		},
		{
			name: "v1_v2_plus_extra_same_content_intended_copy",
			files: map[string][]byte{
				id + "-1.0.0.aiiospkg":      rawV1,
				id + "-1.1.0.aiiospkg":      rawV2,
				id + "-1.1.0-copy.aiiospkg": rawV2,
			},
		},
		{
			name: "two_entry_unproved_corrupt_pair",
			files: map[string][]byte{
				id + "-1.0.0.aiiospkg": rawV1,
				id + "-1.1.0.aiiospkg": []byte("not-v2-corrupt-archive"),
			},
		},
	}

	for _, tc := range ambigCases {
		t.Run(tc.name, func(t *testing.T) {
			wd := t.TempDir()
			t.Chdir(wd)
			slot := filepath.Join("plugins", id)
			if err := os.MkdirAll(slot, 0o750); err != nil {
				t.Fatal(err)
			}
			wantSHA := make(map[string]string, len(tc.files))
			for name, raw := range tc.files {
				p := filepath.Join(slot, name)
				if err := os.WriteFile(p, raw, 0o640); err != nil {
					t.Fatal(err)
				}
				wantSHA[name] = shaOf(raw)
			}
			if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{
				Version: "1.1.0", SHA256: shaV2, RequireBound: true,
				Prior: &heldMarkTarget{Version: "1.0.0", SHA256: shaV1},
			}); err != nil {
				t.Fatal(err)
			}
			wantHoldBytes, err := os.ReadFile(filepath.Join(slot, heldFile))
			if err != nil {
				t.Fatal(err)
			}

			urlV4, _ := servePackage(t, rawV4)
			catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
				Version: 1,
				Plugins: []plugincatalog.CatalogEntry{{
					ID: id, Version: "1.3.0", Tier: "T3",
					Packages: []plugincatalog.CatalogPackage{{
						Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
						URL: urlV4, SHA256: shaV4, Size: int64(len(rawV4)),
					}},
				}},
			})

			a := New(defaultConfig())
			a.sweepPoke = make(chan struct{}, 4)
			a.pluginOpts = &pluginhost.Options{Roots: roots}
			a.catalog.Open(catDir, "", catRoot, nil)
			a.pkgFetch = loopbackFetcher()

			err = a.InstallFromCatalog(context.Background(), id)
			var ref *CatalogInstallRefusal
			if !errors.As(err, &ref) || ref.Reason != "place" {
				t.Fatalf("%s: expected place refusal on ambiguous slot before scan, got %v", tc.name, err)
			}

			entries, rerr := os.ReadDir(slot)
			if rerr != nil {
				t.Fatal(rerr)
			}
			gotFiles := map[string]bool{}
			for _, e := range entries {
				if e.Name() == heldFile {
					continue
				}
				gotFiles[e.Name()] = true
			}
			if len(gotFiles) != len(wantSHA) {
				t.Fatalf("%s: slot filenames changed: got=%v want=%v", tc.name, gotFiles, wantSHA)
			}
			for name, wsha := range wantSHA {
				if !gotFiles[name] {
					t.Fatalf("%s: expected filename %s missing after refused Install", tc.name, name)
				}
				gotBytes, berr := os.ReadFile(filepath.Join(slot, name))
				if berr != nil || shaOf(gotBytes) != wsha {
					t.Fatalf("%s: archive %s digest changed (err=%v got=%s want=%s)", tc.name, name, berr, shaOf(gotBytes), wsha)
				}
			}
			gotHoldBytes, herr := os.ReadFile(filepath.Join(slot, heldFile))
			if herr != nil || !bytes.Equal(gotHoldBytes, wantHoldBytes) {
				t.Fatalf("%s: hold mark bytes altered (err=%v got=%q want=%q)", tc.name, herr, gotHoldBytes, wantHoldBytes)
			}
		})
	}

	t.Run("proved_two_entry_interrupted_pair_still_updates_before_scan", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		slot := filepath.Join("plugins", id)
		if err := os.MkdirAll(slot, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(slot, id+"-1.0.0.aiiospkg"), rawV1, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(slot, id+"-1.1.0.aiiospkg"), rawV2, 0o640); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := writeHeldMarkFor(slot, heldMarkRecord{
			Version: "1.1.0", SHA256: shaV2, RequireBound: true,
			Prior: &heldMarkTarget{Version: "1.0.0", SHA256: shaV1},
		}); err != nil {
			t.Fatal(err)
		}

		urlV4, _ := servePackage(t, rawV4)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id, Version: "1.3.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: urlV4, SHA256: shaV4, Size: int64(len(rawV4)),
				}},
			}},
		})

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()

		if err := a.InstallFromCatalog(context.Background(), id); err != nil {
			t.Fatalf("proved two-entry interrupted pair should still update: %v", err)
		}
		gotSHA, serr := singleSlotArchiveSHA256(slot)
		if serr != nil || gotSHA != shaV4 {
			t.Fatalf("updated slot archive sha = %s (err=%v), want %s", gotSHA, serr, shaV4)
		}
		rec, exists, rerr := readHeldMark(slot)
		if rerr != nil || !exists || rec.Version != "1.3.0" || rec.SHA256 != shaV4 || !rec.RequireBound || rec.Prior != nil {
			t.Fatalf("updated hold mark unexpected: rec=%+v exists=%v err=%v", rec, exists, rerr)
		}
	})
}

func TestD6207SiblingDigestDisagreementNeverUsesCachedVerdict(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const (
		warmID    = "org.example.diswarm"
		targetNeg = "org.example.disneg"
		targetPos = "org.example.dispos"
	)
	rawWarm := signD6207NativePkg(t, role, warmID, "1.0.0", []string{"fs.private"}, "warm")
	rawNeg := signD6207NativePkg(t, role, targetNeg, "1.0.0", []string{"fs.private"}, "neg-valid")
	rawPos := signD6207NativePkg(t, role, targetPos, "1.0.0", []string{"fs.private"}, "pos-valid")
	corruptNeg := bytes.Repeat([]byte("N"), len(rawNeg))
	corruptPos := bytes.Repeat([]byte("P"), len(rawPos))

	fixedTime := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	replaceAtomic := func(t *testing.T, dir, dst string, data []byte) {
		t.Helper()

		before, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("read pre-swap sibling: %v", err)
		}
		if bytes.Equal(before, data) {
			t.Fatalf("swap control: new bytes equal the bytes already at %s, no disagreement to test", dst)
		}
		aside := filepath.Join(filepath.Dir(filepath.Dir(dir)), ".swap-aside")
		if rerr := os.Remove(aside); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			t.Fatalf("clear swap aside: %v", rerr)
		}
		if rerr := os.Rename(dst, aside); rerr != nil {
			t.Fatalf("move sibling aside: %v", rerr)
		}
		tmp := filepath.Join(dir, ".swap-tmp")
		if werr := os.WriteFile(tmp, data, 0o640); werr != nil {
			t.Fatal(werr)
		}
		if werr := os.Chtimes(tmp, fixedTime, fixedTime); werr != nil {
			t.Fatal(werr)
		}
		if rerr := os.Rename(tmp, dst); rerr != nil {
			t.Fatalf("place swapped sibling: %v", rerr)
		}
		if got, gerr := os.ReadFile(dst); gerr != nil || !bytes.Equal(got, data) {
			t.Fatalf("swap control: pathname bytes not replaced: %v", gerr)
		}
		if old, oerr := os.ReadFile(aside); oerr != nil || !bytes.Equal(old, before) {
			t.Fatalf("swap control: aside does not hold the pre-swap inode: %v", oerr)
		}
	}

	makeApp := func(t *testing.T, wd string) *App {
		t.Helper()
		uW, sW := servePackage(t, rawWarm)
		uN, sN := servePackage(t, rawNeg)
		uP, sP := servePackage(t, rawPos)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{ID: warmID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uW, SHA256: sW, Size: int64(len(rawWarm))}}},
				{ID: targetNeg, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uN, SHA256: sN, Size: int64(len(rawNeg))}}},
				{ID: targetPos, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uP, SHA256: sP, Size: int64(len(rawPos))}}},
			},
		})
		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()
		return a
	}

	forceRacyMemo := func(t *testing.T, a *App, path string) {
		t.Helper()
		memo, ok := a.getSiblingMemo(path)
		if !ok || memo.rawSHA256 == "" {
			t.Fatalf("expected warmed memo with digest for %s, got ok=%v memo=%+v", path, ok, memo)
		}

		memo.verifiedAt = time.Unix(0, memo.stamp.ctimeNano)
		a.storeSiblingMemo(path, memo)
	}

	t.Run("stale_negative_descriptor_path_disagreement_refuses_duplicate_slot", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		sibDir := filepath.Join("plugins", "custom-disneg")
		sibPath := filepath.Join(sibDir, "pkg.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, corruptNeg, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(sibPath, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}

		a := makeApp(t, wd)
		if err := a.InstallFromCatalog(context.Background(), warmID); err != nil {
			t.Fatalf("warm install failed: %v", err)
		}
		forceRacyMemo(t, a, sibPath)

		var swapped atomic.Bool
		a.afterSiblingHashOpen = func(p string) {
			if filepath.Clean(p) == filepath.Clean(sibPath) && swapped.CompareAndSwap(false, true) {

				replaceAtomic(t, sibDir, sibPath, rawNeg)
			}
		}

		err := a.InstallFromCatalog(context.Background(), targetNeg)
		if !swapped.Load() {
			t.Fatal("afterSiblingHashOpen did not trigger on stale-negative digest check")
		}
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-disneg") {
			t.Fatalf("expected custom_slot refusal after descriptor/path swap, got %v", err)
		}
		if _, serr := os.Stat(filepath.Join("plugins", targetNeg)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("stale negative reused after disagreement: canonical slot plugins/%s exists", targetNeg)
		}
	})

	t.Run("stale_positive_descriptor_path_disagreement_admits_legitimate_install", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		sibDir := filepath.Join("plugins", "custom-dispos")
		sibPath := filepath.Join(sibDir, "pkg.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, rawPos, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(sibPath, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}

		a := makeApp(t, wd)
		if err := a.InstallFromCatalog(context.Background(), warmID); err != nil {
			t.Fatalf("warm install failed: %v", err)
		}
		forceRacyMemo(t, a, sibPath)

		var swapped atomic.Bool
		a.afterSiblingHashOpen = func(p string) {
			if filepath.Clean(p) == filepath.Clean(sibPath) && swapped.CompareAndSwap(false, true) {

				replaceAtomic(t, sibDir, sibPath, corruptPos)
			}
		}

		if err := a.InstallFromCatalog(context.Background(), targetPos); err != nil {
			t.Fatalf("stale positive reused after disagreement, wrongly refusing install: %v", err)
		}
		if !swapped.Load() {
			t.Fatal("afterSiblingHashOpen did not trigger on stale-positive digest check")
		}
	})

	t.Run("stale_negative_disagreement_at_placement_after_fetch_refuses_duplicate_slot", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		sibDir := filepath.Join("plugins", "custom-disneg-place")
		sibPath := filepath.Join(sibDir, "pkg.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, corruptNeg, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(sibPath, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}

		a := makeApp(t, wd)
		if err := a.InstallFromCatalog(context.Background(), warmID); err != nil {
			t.Fatalf("warm install failed: %v", err)
		}

		var fetched, swapped atomic.Bool
		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" {

				forceRacyMemo(t, a, sibPath)
				fetched.Store(true)
			}
		}
		t.Cleanup(func() { installStep = wasStep })

		a.afterSiblingHashOpen = func(p string) {
			if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) && swapped.CompareAndSwap(false, true) {
				replaceAtomic(t, sibDir, sibPath, rawNeg)
			}
		}

		err := a.InstallFromCatalog(context.Background(), targetNeg)
		installStep = wasStep
		if !fetched.Load() || !swapped.Load() {
			t.Fatalf("placement-boundary swap did not fire (fetched=%v swapped=%v)", fetched.Load(), swapped.Load())
		}
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-disneg-place") {
			t.Fatalf("expected custom_slot refusal at placement after swap, got %v", err)
		}
		if _, serr := os.Stat(filepath.Join("plugins", targetNeg)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("stale negative reused at placement: canonical slot plugins/%s exists", targetNeg)
		}
	})

	t.Run("open_descriptor_instability_during_digest_check_forces_retry", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		sibDir := filepath.Join("plugins", "custom-unstable")
		sibPath := filepath.Join(sibDir, "pkg.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, corruptNeg, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(sibPath, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}

		a := makeApp(t, wd)
		if err := a.InstallFromCatalog(context.Background(), warmID); err != nil {
			t.Fatalf("warm install failed: %v", err)
		}
		forceRacyMemo(t, a, sibPath)

		var mutated atomic.Bool
		a.afterSiblingHashOpen = func(p string) {
			if filepath.Clean(p) == filepath.Clean(sibPath) && mutated.CompareAndSwap(false, true) {

				_ = os.Chtimes(sibPath, fixedTime.Add(time.Hour), fixedTime.Add(time.Hour))
				replaceAtomic(t, sibDir, sibPath, rawNeg)
			}
		}

		err := a.InstallFromCatalog(context.Background(), targetNeg)
		if !mutated.Load() {
			t.Fatal("afterSiblingHashOpen did not trigger")
		}
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" {
			t.Fatalf("expected custom_slot refusal after unstable digest read, got %v", err)
		}
	})
}

func TestD6207PausedSiblingDigestReadNeverBlocksUnrelatedInstallLockOp(t *testing.T) {
	role, roots := newD6207TestRole(t)
	wd := t.TempDir()
	t.Chdir(wd)

	const (
		sibID    = "org.example.pausesib"
		warmID   = "org.example.pausewarm"
		instID   = "org.example.pauseinst"
		heldID   = "org.example.pauseheld"
		uninstID = "org.example.pauseuninst"
	)
	rawSib := signD6207NativePkg(t, role, sibID, "1.0.0", []string{"fs.private"}, "sib")
	rawWarm := signD6207NativePkg(t, role, warmID, "1.0.0", []string{"fs.private"}, "warm")
	rawInst := signD6207NativePkg(t, role, instID, "1.0.0", []string{"fs.private"}, "inst")
	rawHeld := signD6207NativePkg(t, role, heldID, "1.0.0", []string{"fs.private"}, "held")
	rawUninst := signD6207NativePkg(t, role, uninstID, "1.0.0", []string{"fs.private"}, "uninst")

	sibDir := filepath.Join("plugins", "custom-pause")
	sibPath := filepath.Join(sibDir, "sib.aiiospkg")
	if err := os.MkdirAll(sibDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibPath, rawSib, 0o640); err != nil {
		t.Fatal(err)
	}

	heldSlot := filepath.Join("plugins", heldID)
	if err := os.MkdirAll(heldSlot, 0o750); err != nil {
		t.Fatal(err)
	}
	heldPkg := filepath.Join(heldSlot, heldID+"-1.0.0.aiiospkg")
	if err := os.WriteFile(heldPkg, rawHeld, 0o640); err != nil {
		t.Fatal(err)
	}
	heldSHA, err := archiveSHA256(heldPkg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := writeHeldMarkFor(heldSlot, heldMarkRecord{Version: "1.0.0", SHA256: heldSHA, RequireBound: true}); err != nil {
		t.Fatal(err)
	}
	uninstSlot := filepath.Join("plugins", uninstID)
	if err := os.MkdirAll(uninstSlot, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uninstSlot, uninstID+"-1.0.0.aiiospkg"), rawUninst, 0o640); err != nil {
		t.Fatal(err)
	}

	uW, sW := servePackage(t, rawWarm)
	uI, sI := servePackage(t, rawInst)
	catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{
			{ID: warmID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uW, SHA256: sW, Size: int64(len(rawWarm))}}},
			{ID: instID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uI, SHA256: sI, Size: int64(len(rawInst))}}},
		},
	})

	a := New(defaultConfig())
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", catRoot, nil)
	a.pkgFetch = loopbackFetcher()
	if err := a.InstallFromCatalog(context.Background(), warmID); err != nil {
		t.Fatalf("warm install failed: %v", err)
	}

	var fetched atomic.Bool
	var pausedOnce atomic.Bool
	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	wasStep := installStep
	installStep = func(step string) {
		if step == "fetched" {
			a.siblingVerifyMu.Lock()
			if m, ok := a.siblingVerifyCache[sibPath]; ok {
				m.verifiedAt = time.Unix(0, m.stamp.ctimeNano)
				a.siblingVerifyCache[sibPath] = m
			}
			a.siblingVerifyMu.Unlock()
			fetched.Store(true)
		}
	}
	t.Cleanup(func() { installStep = wasStep })

	a.afterSiblingHashOpen = func(p string) {
		if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) && pausedOnce.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	}

	instDone := make(chan error, 1)
	go func() {
		instDone <- a.InstallFromCatalog(context.Background(), instID)
	}()

	select {
	case <-entered:
	case err := <-instDone:
		t.Fatalf("install finished before pausing on digest check (err=%v)", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for paused digest read")
	}

	opsDone := make(chan error, 1)
	go func() {
		if err := a.StartPluginBound(heldID, "1.0.0", heldSHA); err != nil {
			opsDone <- fmt.Errorf("StartPluginBound blocked/failed: %w", err)
			return
		}
		if err := a.UninstallPlugin(uninstID); err != nil {
			opsDone <- fmt.Errorf("UninstallPlugin blocked/failed: %w", err)
			return
		}
		opsDone <- nil
	}()

	select {
	case err := <-opsDone:
		if err != nil {
			t.Fatalf("unrelated installMu operations failed while digest read was paused: %v", err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		<-instDone
		t.Fatal("unrelated installMu operations stalled behind paused sibling digest read")
	}

	close(release)
	if err := <-instDone; err != nil {
		t.Fatalf("install failed after releasing paused digest read: %v", err)
	}
	if heldMark(heldSlot) {
		t.Fatal("heldSlot mark was not removed by concurrent StartPluginBound")
	}
	if _, serr := os.Stat(uninstSlot); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("uninstSlot still exists after concurrent UninstallPlugin: %v", serr)
	}
}

func TestD6207StationaryOversizedInvalidSiblingCompletesBoundedly(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const id1 = "org.example.oversize1"
	raw1 := signD6207NativePkg(t, role, id1, "1.0.0", []string{"fs.private"}, "o1")

	createSparseOversizedInvalid := func(t *testing.T, dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("not-a-valid-aiiospkg-header")); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Truncate(maxCatalogPackageBytes + 1); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("fresh_stationary_oversized_invalid_sibling", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		u1, s1 := servePackage(t, raw1)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{{
				ID: id1, Version: "1.0.0", Tier: "T3",
				Packages: []plugincatalog.CatalogPackage{{
					Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					URL: u1, SHA256: s1, Size: int64(len(raw1)),
				}},
			}},
		})
		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()

		createSparseOversizedInvalid(t, filepath.Join("plugins", "custom-oversized"), "huge-junk.aiiospkg")

		start := time.Now()
		if err := a.InstallFromCatalog(context.Background(), id1); err != nil {
			t.Fatalf("stationary oversized invalid sibling broke unrelated install: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Fatalf("oversized invalid sibling check took %v, expected bounded fast completion", elapsed)
		}
		if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", id1)); err != nil || gotSHA != s1 {
			t.Fatalf("installed archive sha = %s (err=%v), want %s", gotSHA, err, s1)
		}
	})

	t.Run("non_identity_platform_refuses_explicitly_beside_oversized_invalid_sibling", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		u1, s1 := servePackage(t, raw1)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{ID: id1, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: u1, SHA256: s1, Size: int64(len(raw1))}}},
			},
		})
		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()
		a.siblingStampFn = func(info fs.FileInfo, _ fileStamp) fileStamp {
			return fileStamp{size: info.Size(), mode: info.Mode(), mtimeNano: info.ModTime().UnixNano()}
		}

		createSparseOversizedInvalid(t, filepath.Join("plugins", "custom-oversized-noid"), "huge-junk.aiiospkg")

		err := a.InstallFromCatalog(context.Background(), id1)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "place" || !strings.Contains(err.Error(), "platform-supported file identity") {
			t.Fatalf("non-identity oversized sibling: got %v, want explicit place refusal naming platform-supported file identity", err)
		}
		if _, serr := os.Stat(filepath.Join("plugins", id1)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("non-identity oversized sibling created canonical slot plugins/%s", id1)
		}
	})
}

func TestD6207NoIdentityPlacementHandoffBothVerdicts(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const (
		targetID = "org.example.handofftarget"
		otherID  = "org.example.handoffother"
		indepID  = "org.example.handoffindep"
	)
	rawTarget := signD6207NativePkg(t, role, targetID, "1.0.0", []string{"fs.private"}, "htarget")
	rawOther := signD6207NativePkg(t, role, otherID, "1.0.0", []string{"fs.private"}, "hother")
	rawIndep := signD6207NativePkg(t, role, indepID, "1.0.0", []string{"fs.private"}, "hindep")
	corruptSameSize := bytes.Repeat([]byte("X"), len(rawTarget))
	fixedMod := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	writePreserved := func(t *testing.T, path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, fixedMod, fixedMod); err != nil {
			t.Fatal(err)
		}
	}
	writeOversizedInvalid := func(t *testing.T, path string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("not-a-valid-aiiospkg-header")); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Truncate(maxCatalogPackageBytes + 1); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	newApp := func(t *testing.T, wd string) (*App, string, string, string) {
		t.Helper()
		uT, shaT := servePackage(t, rawTarget)
		uI, shaI := servePackage(t, rawIndep)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{
					ID: targetID, Version: "1.0.0", Tier: "T3",
					Packages: []plugincatalog.CatalogPackage{{
						Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
						URL: uT, SHA256: shaT, Size: int64(len(rawTarget)),
					}},
				},
				{
					ID: indepID, Version: "1.0.0", Tier: "T3",
					Packages: []plugincatalog.CatalogPackage{{
						Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
						URL: uI, SHA256: shaI, Size: int64(len(rawIndep)),
					}},
				},
			},
		})
		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()
		sibDir := filepath.Join("plugins", "custom-handoff")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		return a, filepath.Join(sibDir, "bundle.aiiospkg"), shaT, shaI
	}

	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, sibPath string)
	}{
		{"no_identity_refuses_cached_verified_other", func(t *testing.T, sibPath string) { writePreserved(t, sibPath, rawOther) }},
		{"no_identity_refuses_cached_invalid_under_limit", func(t *testing.T, sibPath string) { writePreserved(t, sibPath, corruptSameSize) }},
		{"no_identity_refuses_cached_oversized_invalid", func(t *testing.T, sibPath string) { writeOversizedInvalid(t, sibPath) }},
		{"no_identity_refuses_cached_verified_target", func(t *testing.T, sibPath string) { writePreserved(t, sibPath, rawTarget) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wd := t.TempDir()
			t.Chdir(wd)
			a, sibPath, _, _ := newApp(t, wd)
			tc.setup(t, sibPath)

			var noID atomic.Bool
			if tc.name == "no_identity_refuses_cached_verified_target" {
				noID.Store(true)
			}
			a.siblingStampFn = func(info fs.FileInfo, base fileStamp) fileStamp {
				if noID.Load() {
					return fileStamp{size: info.Size(), mode: info.Mode(), mtimeNano: info.ModTime().UnixNano()}
				}
				return base
			}
			wasStep := installStep
			installStep = func(step string) {
				if step == "fetched" {
					noID.Store(true)
				}
			}
			t.Cleanup(func() { installStep = wasStep })

			err := a.InstallFromCatalog(context.Background(), targetID)
			var ref *CatalogInstallRefusal
			if !errors.As(err, &ref) || ref.Reason != "place" || !strings.Contains(err.Error(), "platform-supported file identity") {
				t.Fatalf("%s: got %v, want explicit place refusal naming platform-supported file identity", tc.name, err)
			}
			if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
				t.Fatalf("%s created canonical slot plugins/%s", tc.name, targetID)
			}
		})
	}

	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, sibPath string)
	}{
		{"verified_other_swapped_to_target_at_handoff", func(t *testing.T, sibPath string) { writePreserved(t, sibPath, rawOther) }},
		{"invalid_under_limit_swapped_to_target_at_handoff", func(t *testing.T, sibPath string) { writePreserved(t, sibPath, corruptSameSize) }},
		{"oversized_invalid_swapped_to_target_at_handoff", func(t *testing.T, sibPath string) { writeOversizedInvalid(t, sibPath) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wd := t.TempDir()
			t.Chdir(wd)
			a, sibPath, _, _ := newApp(t, wd)
			tc.setup(t, sibPath)

			var fetched, swapped atomic.Bool
			wasStep := installStep
			installStep = func(step string) {
				if step == "fetched" {
					a.deleteSiblingMemo(sibPath)
					fetched.Store(true)
				}
			}
			t.Cleanup(func() { installStep = wasStep })

			a.afterSiblingResolve = func(p string) {
				if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) && swapped.CompareAndSwap(false, true) {
					writePreserved(t, sibPath, rawTarget)
				}
			}

			err := a.InstallFromCatalog(context.Background(), targetID)
			if !swapped.Load() {
				t.Fatalf("%s: expected handoff swap hook to fire after fetch", tc.name)
			}
			var ref *CatalogInstallRefusal
			if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-handoff") {
				t.Fatalf("%s: got %v, want custom_slot naming plugins/custom-handoff", tc.name, err)
			}
			if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
				t.Fatalf("%s created duplicate canonical slot plugins/%s", tc.name, targetID)
			}
		})
	}

	t.Run("target_swapped_to_other_at_handoff_admits_install", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		a, sibPath, shaT, _ := newApp(t, wd)
		writePreserved(t, sibPath, rawOther)

		var fetched, swappedBack atomic.Bool
		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" {
				writePreserved(t, sibPath, rawTarget)
				fetched.Store(true)
			}
		}
		t.Cleanup(func() { installStep = wasStep })

		a.afterSiblingResolve = func(p string) {
			if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) && swappedBack.CompareAndSwap(false, true) {
				writePreserved(t, sibPath, rawOther)
			}
		}

		if err := a.InstallFromCatalog(context.Background(), targetID); err != nil {
			t.Fatalf("target->other handoff swap falsely refused legitimate install: %v", err)
		}
		if !swappedBack.Load() {
			t.Fatal("expected target->other handoff swap hook to fire")
		}
		if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", targetID)); err != nil || gotSHA != shaT {
			t.Fatalf("installed archive sha = %s (err=%v), want %s", gotSHA, err, shaT)
		}
	})

	t.Run("final_confirmation_never_blocks_synchronized_independent_install", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		a, sibPath, shaT, shaI := newApp(t, wd)
		writePreserved(t, sibPath, rawOther)

		var fetched, paused atomic.Bool
		entered := make(chan struct{})
		release := make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" && fetched.CompareAndSwap(false, true) {
				writePreserved(t, sibPath, corruptSameSize)
			}
		}
		t.Cleanup(func() { installStep = wasStep })

		a.beforeSiblingCtimeWait = func(p string) {
			if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) && paused.CompareAndSwap(false, true) {
				close(entered)
				<-release
			}
		}

		doneA := make(chan error, 1)
		go func() {
			doneA <- a.InstallFromCatalog(context.Background(), targetID)
		}()

		select {
		case <-entered:
		case err := <-doneA:
			t.Fatalf("install A finished before pausing in final confirmation (err=%v)", err)
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for install A to enter final confirmation")
		}

		doneB := make(chan error, 1)
		go func() {
			doneB <- a.InstallFromCatalog(context.Background(), indepID)
		}()

		select {
		case err := <-doneB:
			if err != nil {
				close(release)
				<-doneA
				t.Fatalf("independent install B failed while install A paused in final confirmation: %v", err)
			}
		case <-time.After(5 * time.Second):
			close(release)
			<-doneA
			t.Fatal("independent install B blocked behind install A's final confirmation")
		}

		if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", indepID)); err != nil || gotSHA != shaI {
			close(release)
			<-doneA
			t.Fatalf("independent install B archive sha = %s (err=%v), want %s", gotSHA, err, shaI)
		}

		close(release)
		if err := <-doneA; err != nil {
			t.Fatalf("install A failed after releasing final confirmation: %v", err)
		}
		if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", targetID)); err != nil || gotSHA != shaT {
			t.Fatalf("install A archive sha = %s (err=%v), want %s", gotSHA, err, shaT)
		}
	})

	t.Run("perpetually_mutating_sibling_at_placement_fails_closed", func(t *testing.T) {
		wd := t.TempDir()
		t.Chdir(wd)
		a, sibPath, _, _ := newApp(t, wd)
		writePreserved(t, sibPath, rawOther)

		var fetched atomic.Bool
		var flips atomic.Int32
		wasStep := installStep
		installStep = func(step string) {
			if step == "fetched" {
				a.deleteSiblingMemo(sibPath)
				fetched.Store(true)
			}
		}
		t.Cleanup(func() { installStep = wasStep })

		a.afterSiblingResolve = func(p string) {
			if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) {
				if flips.Add(1)%2 == 1 {
					writePreserved(t, sibPath, rawTarget)
				} else {
					writePreserved(t, sibPath, rawOther)
				}
			}
		}

		err := a.InstallFromCatalog(context.Background(), targetID)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "place" || !strings.Contains(err.Error(), "kept changing") {
			t.Fatalf("perpetually mutating sibling: got %v, want place refusal naming kept changing", err)
		}
		if flips.Load() < 2 {
			t.Fatalf("expected repeated handoff flips, got %d", flips.Load())
		}
		if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("perpetually mutating sibling created canonical slot plugins/%s", targetID)
		}
	})
}

func TestD6207CoarseClockSameQuantumSwapObservedByDecisiveReadWhileUnrelatedInstallCompletes(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const (
		targetID = "org.example.coarsetarget"
		otherID  = "org.example.coarseother"
		indepID  = "org.example.coarseindep"
	)
	rawTarget := signD6207NativePkg(t, role, targetID, "1.0.0", []string{"fs.private"}, "ctarget")
	rawOther := signD6207NativePkg(t, role, otherID, "1.0.0", []string{"fs.private"}, "cother")
	rawIndep := signD6207NativePkg(t, role, indepID, "1.0.0", []string{"fs.private"}, "cindep")
	corruptSameSize := bytes.Repeat([]byte("Z"), len(rawTarget))
	fixedMod := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name         string
		swapToTarget bool
	}{
		{"same_quantum_swap_refused_after_real_pause_past_margin", true},
		{"no_conflicting_swap_admitted_after_real_pause_past_margin", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wd := t.TempDir()
			t.Chdir(wd)
			uT, shaT := servePackage(t, rawTarget)
			uI, shaI := servePackage(t, rawIndep)
			catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
				Version: 1,
				Plugins: []plugincatalog.CatalogEntry{
					{ID: targetID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uT, SHA256: shaT, Size: int64(len(rawTarget))}}},
					{ID: indepID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uI, SHA256: shaI, Size: int64(len(rawIndep))}}},
				},
			})
			sibDir := filepath.Join("plugins", "custom-coarse")
			sibPath := filepath.Join(sibDir, "bundle.aiiospkg")
			if err := os.MkdirAll(sibDir, 0o750); err != nil {
				t.Fatal(err)
			}
			writeInPlacePreserved := func(data []byte) {
				f, err := os.OpenFile(sibPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Write(data); err != nil {
					f.Close()
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(sibPath, 0o640); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(sibPath, fixedMod, fixedMod); err != nil {
					t.Fatal(err)
				}
			}
			writeInPlacePreserved(rawOther)

			const synthGran = 100 * time.Millisecond
			tBase := time.Date(2026, 6, 1, 12, 0, 10, int(100*time.Millisecond), time.UTC)
			var simNow, coarseCtime, pinnedCtime atomic.Int64
			simNow.Store(tBase.UnixNano())
			coarseCtime.Store(tBase.Add(-5 * time.Second).UnixNano())

			a := New(defaultConfig())
			a.sweepPoke = make(chan struct{}, 4)
			a.pluginOpts = &pluginhost.Options{Roots: roots}
			a.catalog.Open(catDir, "", catRoot, nil)
			a.pkgFetch = loopbackFetcher()
			a.siblingNowFn = func() time.Time { return time.Unix(0, simNow.Load()) }
			a.siblingSleepFn = func(d time.Duration) { simNow.Add(int64(d)) }
			a.siblingStampFn = func(info fs.FileInfo, base fileStamp) fileStamp {
				s := base
				s.dev = 42
				s.ino = 4242
				s.nlink = 1
				s.ctimeNano = coarseCtime.Load()
				s.ctimeGran = synthGran
				s.hasIdentity = true
				return s
			}

			var setupOnce, fetched, settledHook atomic.Bool
			entered := make(chan struct{})
			release := make(chan struct{})
			t.Cleanup(func() {
				select {
				case <-release:
				default:
					close(release)
				}
			})
			wasStep := installStep
			installStep = func(step string) {
				if step == "fetched" && setupOnce.CompareAndSwap(false, true) {
					writeInPlacePreserved(corruptSameSize)
					a.deleteSiblingMemo(sibPath)

					ct := tBase.UnixNano()
					coarseCtime.Store(ct)
					pinnedCtime.Store(ct)
					simNow.Store(tBase.Add(60 * time.Millisecond).UnixNano())
					fetched.Store(true)

					time.Sleep(120 * time.Millisecond)
				}
			}
			t.Cleanup(func() { installStep = wasStep })

			a.beforeSiblingCtimeWait = func(p string) {
				if fetched.Load() && filepath.Clean(p) == filepath.Clean(sibPath) && settledHook.CompareAndSwap(false, true) {
					if tc.swapToTarget {
						writeInPlacePreserved(rawTarget)
					}
					close(entered)
					<-release
				}
			}

			doneA := make(chan error, 1)
			go func() {
				doneA <- a.InstallFromCatalog(context.Background(), targetID)
			}()

			select {
			case <-entered:
			case err := <-doneA:
				t.Fatalf("install A finished before entering coarse-clock settle (err=%v)", err)
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for coarse-clock settle")
			}

			doneB := make(chan error, 1)
			go func() {
				doneB <- a.InstallFromCatalog(context.Background(), indepID)
			}()
			select {
			case err := <-doneB:
				if err != nil {
					close(release)
					<-doneA
					t.Fatalf("independent install B failed while install A paused in coarse-clock settle: %v", err)
				}
			case <-time.After(5 * time.Second):
				close(release)
				<-doneA
				t.Fatal("independent install B blocked behind coarse-clock settle")
			}
			if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", indepID)); err != nil || gotSHA != shaI {
				close(release)
				<-doneA
				t.Fatalf("independent install B archive sha = %s (err=%v), want %s", gotSHA, err, shaI)
			}

			wantBytes := corruptSameSize
			if tc.swapToTarget {
				wantBytes = rawTarget
			}
			curBytes, rerr := os.ReadFile(sibPath)
			if rerr != nil || !bytes.Equal(curBytes, wantBytes) {
				close(release)
				<-doneA
				t.Fatalf("sibling bytes changed before A resumed (err=%v, len=%d, want len=%d)", rerr, len(curBytes), len(wantBytes))
			}
			if gotCT := coarseCtime.Load(); gotCT != pinnedCtime.Load() {
				close(release)
				<-doneA
				t.Fatalf("pinned coarse ctime drifted from %d to %d before A resumed", pinnedCtime.Load(), gotCT)
			}

			close(release)
			errA := <-doneA
			if tc.swapToTarget {
				var ref *CatalogInstallRefusal
				if !errors.As(errA, &ref) || ref.Reason != "custom_slot" || !strings.Contains(errA.Error(), "plugins/custom-coarse") {
					t.Fatalf("coarse-clock same-quantum swap: got %v, want custom_slot naming plugins/custom-coarse", errA)
				}
				if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("coarse-clock same-quantum swap created duplicate canonical slot plugins/%s", targetID)
				}
			} else {
				if errA != nil {
					t.Fatalf("coarse-clock non-conflicting settle: got %v, want nil", errA)
				}
				if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", targetID)); err != nil || gotSHA != shaT {
					t.Fatalf("installed archive sha = %s (err=%v), want %s", gotSHA, err, shaT)
				}
			}
		})
	}
}

func TestD6207TimestampResolutionBoundAndSynthetic100msClock(t *testing.T) {
	tFrac := time.Date(2026, 6, 1, 12, 0, 10, int(100*time.Millisecond), time.UTC)

	t.Run("fractional_100ms_clock_never_reuses_stale_memo_within_interval", func(t *testing.T) {
		s := fileStamp{
			dev:         7,
			ino:         77,
			nlink:       1,
			size:        100,
			mode:        0o640,
			mtimeNano:   tFrac.UnixNano(),
			ctimeNano:   tFrac.UnixNano(),
			ctimeGran:   100 * time.Millisecond,
			hasIdentity: true,
		}
		for _, elapsed := range []time.Duration{0, 50 * time.Millisecond, 60 * time.Millisecond, 99 * time.Millisecond, 100 * time.Millisecond} {
			if s.ctimeSafeAt(tFrac.Add(elapsed)) {
				t.Fatalf("100ms fractional stamp falsely treated as safe at elapsed=%v", elapsed)
			}
		}
		if !s.ctimeSafeAt(tFrac.Add(101 * time.Millisecond)) {
			t.Fatal("100ms fractional stamp should be safe strictly past 100ms (101ms)")
		}

		role, roots := newD6207TestRole(t)
		const (
			targetID = "org.example.gran100target"
			otherID  = "org.example.gran100other"
		)
		rawTarget := signD6207NativePkg(t, role, targetID, "1.0.0", []string{"fs.private"}, "gtarget")
		wd := t.TempDir()
		t.Chdir(wd)
		uT, shaT := servePackage(t, rawTarget)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{ID: targetID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uT, SHA256: shaT, Size: int64(len(rawTarget))}}},
			},
		})
		sibDir := filepath.Join("plugins", "custom-gran100")
		sibPath := filepath.Join(sibDir, "bundle.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, rawTarget, 0o640); err != nil {
			t.Fatal(err)
		}
		fixedMod := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		if err := os.Chtimes(sibPath, fixedMod, fixedMod); err != nil {
			t.Fatal(err)
		}

		var simNow atomic.Int64
		simNow.Store(tFrac.Add(70 * time.Millisecond).UnixNano())
		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()
		a.siblingNowFn = func() time.Time { return time.Unix(0, simNow.Load()) }
		a.siblingSleepFn = func(d time.Duration) { simNow.Add(int64(d)) }
		a.siblingStampFn = func(info fs.FileInfo, base fileStamp) fileStamp {
			st := base
			st.dev = 91
			st.ino = 9191
			st.nlink = 1
			st.ctimeNano = tFrac.UnixNano()
			st.ctimeGran = 100 * time.Millisecond
			st.hasIdentity = true
			return st
		}

		curStamp, regular, err := a.statSiblingFile(sibPath)
		if err != nil || !regular {
			t.Fatalf("statSiblingFile: regular=%v err=%v", regular, err)
		}

		a.storeSiblingMemo(sibPath, siblingStatMemo{
			stamp:      curStamp,
			roots:      roots,
			verifiedAt: tFrac.Add(60 * time.Millisecond),
			rawSHA256:  "sha256:stale-other-digest",
			verifiedID: otherID,
		})

		err = a.InstallFromCatalog(context.Background(), targetID)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-gran100") {
			t.Fatalf("100ms clock stale memo inside interval: got %v, want custom_slot naming plugins/custom-gran100", err)
		}
		if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("100ms clock stale memo created duplicate canonical slot plugins/%s", targetID)
		}
	})

	t.Run("unknown_resolution_unrelated_stationary_sibling_admits_install_via_content_check", func(t *testing.T) {
		s := fileStamp{
			dev:         8,
			ino:         88,
			nlink:       1,
			size:        100,
			mode:        0o640,
			mtimeNano:   tFrac.UnixNano(),
			ctimeNano:   tFrac.UnixNano(),
			ctimeGran:   0,
			hasIdentity: true,
		}
		if s.ctimeSafeAt(tFrac.Add(10 * time.Second)) {
			t.Fatal("unknown-resolution stamp must never report ctimeSafeAt=true")
		}
		if _, ok := s.ctimeSafeWait(tFrac.Add(10 * time.Second)); ok {
			t.Fatal("unknown-resolution stamp must never report ctimeSafeWait ok=true")
		}

		role, roots := newD6207TestRole(t)
		const (
			targetID = "org.example.unkoktarget"
			indepID  = "org.example.unkokindep"
			otherID  = "org.example.unkokother"
		)
		rawTarget := signD6207NativePkg(t, role, targetID, "1.0.0", []string{"fs.private"}, "utarget1")
		rawIndep := signD6207NativePkg(t, role, indepID, "1.0.0", []string{"fs.private"}, "uindep1")
		rawOther := signD6207NativePkg(t, role, otherID, "1.0.0", []string{"fs.private"}, "uother1")
		wd := t.TempDir()
		t.Chdir(wd)
		uT, shaT := servePackage(t, rawTarget)
		uI, shaI := servePackage(t, rawIndep)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{ID: targetID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uT, SHA256: shaT, Size: int64(len(rawTarget))}}},
				{ID: indepID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uI, SHA256: shaI, Size: int64(len(rawIndep))}}},
			},
		})
		sibDir := filepath.Join("plugins", "custom-overlay-other")
		sibPath := filepath.Join(sibDir, "bundle.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, rawOther, 0o640); err != nil {
			t.Fatal(err)
		}

		var hashRechecks atomic.Int32
		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()
		a.siblingStampFn = func(info fs.FileInfo, base fileStamp) fileStamp {
			st := base
			st.dev = 92
			st.ino = 9292
			st.nlink = 1
			st.ctimeNano = tFrac.UnixNano()
			st.ctimeGran = 0
			st.hasIdentity = true
			return st
		}
		a.afterSiblingHashOpen = func(p string) {
			if filepath.Clean(p) == filepath.Clean(sibPath) {
				hashRechecks.Add(1)
			}
		}

		if err := a.InstallFromCatalog(context.Background(), targetID); err != nil {
			t.Fatalf("unrelated stationary sibling on unknown-bound storage blocked first install: %v", err)
		}
		if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", targetID)); err != nil || gotSHA != shaT {
			t.Fatalf("first installed archive sha = %s (err=%v), want %s", gotSHA, err, shaT)
		}

		hashRechecks.Store(0)
		if err := a.InstallFromCatalog(context.Background(), indepID); err != nil {
			t.Fatalf("unrelated stationary sibling on unknown-bound storage blocked second install: %v", err)
		}
		if hashRechecks.Load() < 1 {
			t.Fatalf("second install on unknown-bound storage skipped out-of-lock byte verification (hashRechecks=%d)", hashRechecks.Load())
		}
		if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", indepID)); err != nil || gotSHA != shaI {
			t.Fatalf("second installed archive sha = %s (err=%v), want %s", gotSHA, err, shaI)
		}
	})

	t.Run("unknown_resolution_stale_memo_conflicting_sibling_refuses_custom_slot", func(t *testing.T) {
		role, roots := newD6207TestRole(t)
		const (
			targetID = "org.example.unknowngrantarget"
			otherID  = "org.example.unknowngranother"
		)
		rawTarget := signD6207NativePkg(t, role, targetID, "1.0.0", []string{"fs.private"}, "utarget")
		wd := t.TempDir()
		t.Chdir(wd)
		uT, shaT := servePackage(t, rawTarget)
		catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
			Version: 1,
			Plugins: []plugincatalog.CatalogEntry{
				{ID: targetID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uT, SHA256: shaT, Size: int64(len(rawTarget))}}},
			},
		})
		sibDir := filepath.Join("plugins", "custom-unknowngran")
		sibPath := filepath.Join(sibDir, "bundle.aiiospkg")
		if err := os.MkdirAll(sibDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sibPath, rawTarget, 0o640); err != nil {
			t.Fatal(err)
		}

		a := New(defaultConfig())
		a.sweepPoke = make(chan struct{}, 4)
		a.pluginOpts = &pluginhost.Options{Roots: roots}
		a.catalog.Open(catDir, "", catRoot, nil)
		a.pkgFetch = loopbackFetcher()
		a.siblingStampFn = func(info fs.FileInfo, base fileStamp) fileStamp {
			st := base
			st.dev = 93
			st.ino = 9393
			st.nlink = 1
			st.ctimeNano = tFrac.UnixNano()
			st.ctimeGran = 0
			st.hasIdentity = true
			return st
		}
		curStamp, regular, err := a.statSiblingFile(sibPath)
		if err != nil || !regular {
			t.Fatalf("statSiblingFile: regular=%v err=%v", regular, err)
		}

		a.storeSiblingMemo(sibPath, siblingStatMemo{
			stamp:      curStamp,
			roots:      roots,
			verifiedAt: tFrac.Add(10 * time.Second),
			rawSHA256:  "sha256:stale-other-digest",
			verifiedID: otherID,
		})

		err = a.InstallFromCatalog(context.Background(), targetID)
		var ref *CatalogInstallRefusal
		if !errors.As(err, &ref) || ref.Reason != "custom_slot" || !strings.Contains(err.Error(), "plugins/custom-unknowngran") {
			t.Fatalf("unknown-resolution conflicting sibling: got %v, want custom_slot naming plugins/custom-unknowngran", err)
		}
		if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("unknown-resolution conflicting sibling created duplicate canonical slot plugins/%s", targetID)
		}
	})

	t.Run("os_filesystem_resolution_tables_scope_known_vs_unknown", func(t *testing.T) {
		if got := linuxFSCTimeGran(0x01021994); got != fsGranFineLocal {
			t.Fatalf("linux tmpfs gran = %v, want %v", got, fsGranFineLocal)
		}
		if got := linuxFSCTimeGran(0xef53); got != fsGranTwoSecond {
			t.Fatalf("linux ext4 gran = %v, want %v", got, fsGranTwoSecond)
		}
		for _, unk := range []uint64{0x65735546, 0x6969, 0x794c7630, 0xdeadbeef} {
			if got := linuxFSCTimeGran(unk); got != 0 {
				t.Fatalf("linux unknown/FUSE/NFS/overlay magic 0x%x gran = %v, want 0", unk, got)
			}
		}
		if got := darwinFSCTimeGran("apfs"); got != fsGranFineLocal {
			t.Fatalf("darwin apfs gran = %v, want %v", got, fsGranFineLocal)
		}
		if got := darwinFSCTimeGran("hfs"); got != fsGranOneSecond {
			t.Fatalf("darwin hfs gran = %v, want %v", got, fsGranOneSecond)
		}
		if got := darwinFSCTimeGran("msdos"); got != fsGranTwoSecond {
			t.Fatalf("darwin msdos gran = %v, want %v", got, fsGranTwoSecond)
		}
		for _, unk := range []string{"smbfs", "nfs", "osxfuse", ""} {
			if got := darwinFSCTimeGran(unk); got != 0 {
				t.Fatalf("darwin unknown fs %q gran = %v, want 0", unk, got)
			}
		}

		if got := windowsFSCTimeGran("NTFS", true); got != fsGranFineLocal {
			t.Fatalf("windows local NTFS gran = %v, want %v", got, fsGranFineLocal)
		}
		if got := windowsFSCTimeGran("NTFS", false); got != 0 {
			t.Fatalf("windows remote NTFS gran = %v, want 0", got)
		}
		if got := windowsFSCTimeGran("FAT32", true); got != fsGranTwoSecond {
			t.Fatalf("windows local FAT32 gran = %v, want %v", got, fsGranTwoSecond)
		}
		if got := windowsFSCTimeGran("FAT32", false); got != 0 {
			t.Fatalf("windows remote FAT32 gran = %v, want 0", got)
		}
		for _, unk := range []string{"WebDAV", "WinFsp", ""} {
			if got := windowsFSCTimeGran(unk, true); got != 0 {
				t.Fatalf("windows unknown fs %q gran = %v, want 0", unk, got)
			}
		}
	})
}

func TestD6207WindowsFileIdentityMetadataParsing(t *testing.T) {
	const (
		localNTFSPath = `\\?\C:\Users\op\plugins\other\bundle.aiiospkg`
		mappedSMBPath = `\\?\Z:\plugins\other\bundle.aiiospkg`
		uncSMBPath    = `\\?\UNC\fileserver\share\plugins\other\bundle.aiiospkg`
		volGUIDPath   = `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\plugins\other\bundle.aiiospkg`
	)

	t.Run("by_handle_error_preserved_not_silently_skipped", func(t *testing.T) {
		wantErr := errors.New("access denied reading handle info")
		_, regular, err := windowsFileStampFromMetadata(0, 0, 0, 0, 0, 0o640, 0, 0, 0, wantErr, nil, "", nil, "", nil, 0)
		if !errors.Is(err, wantErr) || regular {
			t.Fatalf("got regular=%v err=%v, want regular=false err=%v", regular, err, wantErr)
		}
	})

	t.Run("zero_file_index_on_nonzero_volume_serial_has_no_identity", func(t *testing.T) {
		s, regular, err := windowsFileStampFromMetadata(0x12345678, 0, 0, 1, 1024, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", nil, localNTFSPath, nil, winDriveFixed)
		if err != nil || !regular || s.hasIdentity {
			t.Fatalf("zero file index: got regular=%v hasIdentity=%v err=%v, want regular=true hasIdentity=false err=nil", regular, s.hasIdentity, err)
		}
	})

	t.Run("same_name_local_vs_remote_volume_classification", func(t *testing.T) {

		sLocalNTFS, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 2, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", nil, localNTFSPath, nil, winDriveFixed)
		if err != nil || !regular || !sLocalNTFS.hasIdentity {
			t.Fatalf("local NTFS: got regular=%v hasIdentity=%v err=%v, want regular=true hasIdentity=true err=nil", regular, sLocalNTFS.hasIdentity, err)
		}
		if sLocalNTFS.dev != 0x12345678 || sLocalNTFS.ino != ((uint64(1)<<32)|0x2a) || sLocalNTFS.nlink != 2 || sLocalNTFS.ctimeNano != 2000 || sLocalNTFS.size != 4096 || sLocalNTFS.ctimeGran != fsGranFineLocal {
			t.Fatalf("local NTFS fields mismatch: %+v", sLocalNTFS)
		}

		sRemoteMapped, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", nil, mappedSMBPath, nil, winDriveRemote)
		if err != nil || !regular || !sRemoteMapped.hasIdentity || sRemoteMapped.ctimeGran != 0 {
			t.Fatalf("remote mapped NTFS must leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sRemoteMapped)
		}

		sRemoteUNC, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", nil, uncSMBPath, nil, winDriveFixed)
		if err != nil || !regular || !sRemoteUNC.hasIdentity || sRemoteUNC.ctimeGran != 0 {
			t.Fatalf("UNC NTFS must leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sRemoteUNC)
		}

		sVolGUID, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", nil, volGUIDPath, nil, winDriveFixed)
		if err != nil || !regular || !sVolGUID.hasIdentity || sVolGUID.ctimeGran != 0 {
			t.Fatalf("volume GUID path must leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sVolGUID)
		}

		sFinalErr, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", nil, localNTFSPath, errors.New("final path denied"), winDriveFixed)
		if err != nil || !regular || !sFinalErr.hasIdentity || sFinalErr.ctimeGran != 0 {
			t.Fatalf("finalPath error must leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sFinalErr)
		}

		sLocalFat, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "FAT32", nil, localNTFSPath, nil, winDriveFixed)
		if err != nil || !regular || !sLocalFat.hasIdentity || sLocalFat.ctimeGran != fsGranTwoSecond {
			t.Fatalf("local FAT32 mismatch: regular=%v err=%v stamp=%+v", regular, err, sLocalFat)
		}
		sRemoteFat, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "FAT32", nil, mappedSMBPath, nil, winDriveRemote)
		if err != nil || !regular || !sRemoteFat.hasIdentity || sRemoteFat.ctimeGran != 0 {
			t.Fatalf("remote FAT32 must leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sRemoteFat)
		}

		sUnk, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "WebDAV", nil, localNTFSPath, nil, winDriveFixed)
		if err != nil || !regular || !sUnk.hasIdentity || sUnk.ctimeGran != 0 {
			t.Fatalf("unknown Windows FS should leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sUnk)
		}
		sVolErr, regular, err := windowsFileStampFromMetadata(0x12345678, 0x00000001, 0x0000002a, 1, 4096, 0o640, 1000, 2000, 0x20, nil, nil, "NTFS", errors.New("vol info denied"), localNTFSPath, nil, winDriveFixed)
		if err != nil || !regular || !sVolErr.hasIdentity || sVolErr.ctimeGran != 0 {
			t.Fatalf("volume info error should leave ctimeGran=0: regular=%v err=%v stamp=%+v", regular, err, sVolErr)
		}
	})
}

func TestD620_7_UnknownGranularityFutureClockSkewFailsClosed(t *testing.T) {
	baseNow := time.Date(2026, 11, 24, 13, 0, 0, 0, time.UTC)

	t.Run("helpers_enforce_future_skew_and_nonpositive_ctime", func(t *testing.T) {
		past := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(-time.Second).UnixNano(), ctimeGran: 0}
		if w, ok := past.unknownGranSettleWait(baseNow); !ok || w != 0 {
			t.Fatalf("past ctime: got (%v, %v), want (0, true)", w, ok)
		}
		if !past.settledForReadAt(baseNow) {
			t.Fatal("past ctime must satisfy settledForReadAt on unknown-resolution storage")
		}

		zeroCtime := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: 0, ctimeGran: 0}
		if _, ok := zeroCtime.unknownGranSettleWait(baseNow); ok {
			t.Fatal("zero ctime must fail closed on unknown-resolution storage")
		}
		if zeroCtime.settledForReadAt(baseNow) {
			t.Fatal("zero ctime must fail settledForReadAt on unknown-resolution storage")
		}

		smallFuture := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(50 * time.Millisecond).UnixNano(), ctimeGran: 0}
		if w, ok := smallFuture.unknownGranSettleWait(baseNow); !ok || w != 55*time.Millisecond {
			t.Fatalf("small future skew: got (%v, %v), want (55ms, true)", w, ok)
		}
		if smallFuture.settledForReadAt(baseNow) {
			t.Fatal("future ctime must not satisfy settledForReadAt before clock catches up")
		}
		if !smallFuture.settledForReadAt(baseNow.Add(55 * time.Millisecond)) {
			t.Fatal("ctime must satisfy settledForReadAt once clock passes ctime")
		}

		exactSkew := maxSiblingSettleWait - siblingSettleMargin
		atCap := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(exactSkew).UnixNano(), ctimeGran: 0}
		if w, ok := atCap.unknownGranSettleWait(baseNow); !ok || w != maxSiblingSettleWait {
			t.Fatalf("exact cap skew (%v): got (%v, %v), want (%v, true)", exactSkew, w, ok, maxSiblingSettleWait)
		}
		overCap := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(exactSkew + time.Nanosecond).UnixNano(), ctimeGran: 0}
		if _, ok := overCap.unknownGranSettleWait(baseNow); ok {
			t.Fatalf("1ns over total-wait cap (%v) must fail closed on unknown-resolution storage", exactSkew+time.Nanosecond)
		}

		knownGran := time.Second
		knownExactSkew := maxSiblingSettleWait - knownGran - siblingSettleMargin
		knownAtCap := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(knownExactSkew).UnixNano(), ctimeGran: knownGran}
		if w, ok := knownAtCap.ctimeSafeWait(baseNow); !ok || w != maxSiblingSettleWait {
			t.Fatalf("known-gran exact cap (%v): got (%v, %v), want (%v, true)", knownExactSkew, w, ok, maxSiblingSettleWait)
		}
		knownOverCap := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(knownExactSkew + time.Nanosecond).UnixNano(), ctimeGran: knownGran}
		if _, ok := knownOverCap.ctimeSafeWait(baseNow); ok {
			t.Fatalf("known-gran 1ns over total-wait cap (%v) must fail closed", knownExactSkew+time.Nanosecond)
		}

		farFuture := fileStamp{hasIdentity: true, dev: 1, ino: 2, nlink: 1, ctimeNano: baseNow.Add(10 * time.Second).UnixNano(), ctimeGran: 0}
		if _, ok := farFuture.unknownGranSettleWait(baseNow); ok {
			t.Fatal("far future skew (> maxSiblingSettleWait) must fail closed on unknown-resolution storage")
		}
		if farFuture.settledForReadAt(baseNow) {
			t.Fatal("far future skew must fail settledForReadAt on unknown-resolution storage")
		}
	})

	t.Run("settleSiblingBeforeRead_rejects_far_future_and_waits_bounded_skew", func(t *testing.T) {
		dir := t.TempDir()
		pkgPath := filepath.Join(dir, "sibling.aiiospkg")
		if err := os.WriteFile(pkgPath, []byte("pkg"), 0o600); err != nil {
			t.Fatalf("write sibling: %v", err)
		}

		var slept []time.Duration
		a := &App{
			siblingNowFn:   func() time.Time { return baseNow },
			siblingSleepFn: func(d time.Duration) { slept = append(slept, d) },
			siblingStampFn: func(_ fs.FileInfo, base fileStamp) fileStamp {
				base.hasIdentity = true
				base.ctimeGran = 0
				base.ctimeNano = baseNow.Add(10 * time.Second).UnixNano()
				return base
			},
		}
		if _, settled, err := a.settleSiblingBeforeRead(pkgPath); err == nil || settled {
			t.Fatalf("far future skew: got settled=%v err=%v, want settled=false err!=nil", settled, err)
		}
		if len(slept) != 0 {
			t.Fatalf("far future skew must fail closed without sleeping, slept=%v", slept)
		}

		a.siblingStampFn = func(_ fs.FileInfo, base fileStamp) fileStamp {
			base.hasIdentity = true
			base.ctimeGran = 0
			base.ctimeNano = 0
			return base
		}
		if _, settled, err := a.settleSiblingBeforeRead(pkgPath); err == nil || settled {
			t.Fatalf("zero ctime: got settled=%v err=%v, want settled=false err!=nil", settled, err)
		}

		curNow := baseNow
		slept = nil
		a.siblingNowFn = func() time.Time { return curNow }
		a.siblingSleepFn = func(d time.Duration) {
			slept = append(slept, d)
			curNow = curNow.Add(d)
		}
		a.siblingStampFn = func(_ fs.FileInfo, base fileStamp) fileStamp {
			base.hasIdentity = true
			base.ctimeGran = 0
			base.ctimeNano = baseNow.Add(50 * time.Millisecond).UnixNano()
			return base
		}
		gotNow, settled, err := a.settleSiblingBeforeRead(pkgPath)
		if err != nil || !settled || !gotNow.Equal(baseNow.Add(55*time.Millisecond)) {
			t.Fatalf("bounded skew: got now=%v settled=%v err=%v", gotNow, settled, err)
		}
		if len(slept) != 1 || slept[0] != 55*time.Millisecond {
			t.Fatalf("bounded skew sleeps: got %v, want [55ms]", slept)
		}

		a.siblingNowFn = func() time.Time { return baseNow }
		a.siblingSleepFn = func(time.Duration) {}
		if _, settled, err := a.settleSiblingBeforeRead(pkgPath); err == nil || settled {
			t.Fatalf("stuck clock: got settled=%v err=%v, want settled=false err!=nil", settled, err)
		}
	})
}
