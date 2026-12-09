package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestASnapshotsSettingsCarryOnlyThePortableKeys(t *testing.T) {
	file := []byte(`{
	  "identity": {"key_path": "/old/identity.sec", "ledger_path": "/old/ledger.jsonl"},
	  "llm": {"provider": "openai", "model": "m-1", "api_key_env": "OPENAI_KEY", "timeout_seconds": 90},
	  "dashboard": {"access_token": "secret-token-value", "port": 8180},
	  "prompt": {"recent_turns": 7},
	  "cognition": {"facility_max_output_tokens": 4096},
	  "agency": {"roles": {"coder": {"provider": "openai", "model": "m-2"}}},
	  "plugins": {"grants": {"org.example.cat": ["fs"]}, "settings": {"org.example.cat": {"token": "x"}}, "auth_profiles": {"cat-oauth": {"token_file": "/old/cat.tok"}}, "resources": {"org.example.cat": {"memory_max_bytes": 67108864}}},
	  "projects": {"root": "/old/projects"},
	  "updates": {"automatic": true, "repo": "someone/fork", "api_url": "https://feed.example"},
	  "timezone": "Europe/Lisbon"
	}`)
	carried, notCarried, err := splitPortable(file)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for k := range carried {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{"agency.roles", "cognition.facility_max_output_tokens", "llm.model", "llm.provider", "llm.timeout_seconds", "prompt.recent_turns", "timezone", "updates.automatic"}
	if !slices.Equal(got, want) {
		t.Fatalf("carried %v; want %v", got, want)
	}
	wantNot := []string{"dashboard.access_token", "dashboard.port", "identity.key_path", "identity.ledger_path", "llm.api_key_env",
		"plugins.auth_profiles", "plugins.grants", "plugins.resources", "plugins.settings", "projects.root", "updates.api_url", "updates.repo"}
	for _, k := range wantNot {
		if !slices.Contains(notCarried, k) {
			t.Errorf("%s was set and is not named as not carried: %v", k, notCarried)
		}
	}
	raw, _ := json.Marshal(portableSettingsDoc{Carried: carried, NotCarried: notCarried})
	for _, secret := range []string{"secret-token-value", "OPENAI_KEY", "/old/", "someone/fork", "feed.example", "org.example.cat", "cat-oauth", ".token", `"token"`} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("THE SNAPSHOT'S SETTINGS CARRY %q", secret)
		}
	}
}

func TestEveryPortableBlockKeyIsClassified(t *testing.T) {
	blocks := map[string]bool{}
	for k := range portableSettingKeys {
		blocks[strings.SplitN(k, ".", 2)[0]] = true
	}
	var walk func(prefix string, typ reflect.Type)
	walk = func(prefix string, typ reflect.Type) {
		if portableSettingKeys[prefix] || unportableKeys[prefix] {
			return
		}
		for typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || prefix == "" {
			if prefix != "" {
				t.Errorf("CONFIGURATION KEY %s IS NOT CLASSIFIED for a snapshot: put it on portableSettingKeys or unportableKeys", prefix)
			}
			return
		}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" || !f.IsExported() {
				continue
			}
			walk(prefix+"."+name, f.Type)
		}
	}
	cfg := reflect.TypeOf(Config{})
	for i := 0; i < cfg.NumField(); i++ {
		f := cfg.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !blocks[name] {
			continue
		}
		if portableSettingKeys[name] || unportableKeys[name] {
			continue
		}
		typ := f.Type
		for j := 0; j < typ.NumField(); j++ {
			ff := typ.Field(j)
			n, _, _ := strings.Cut(ff.Tag.Get("json"), ",")
			if n == "" || n == "-" || !ff.IsExported() {
				continue
			}
			walk(name+"."+n, ff.Type)
		}
	}
}

func TestARecordedPluginComesBackOnlyAsTheBytesItHad(t *testing.T) {
	dir := catalogInstallDir(t)
	pkgBytes, err := os.ReadFile(buildResponderVer(t, dir, "org.example.cat", "1.0.0", ""))
	if err != nil {
		t.Fatal(err)
	}
	url, sha := servePackage(t, pkgBytes)
	t.Chdir(dir)
	app := startCatalogApp(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: "org.example.cat", Version: "1.0.0", Tier: "T1", Summary: "a cat",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: url, SHA256: sha, Size: int64(len(pkgBytes))}}}}})
	app.pkgFetch = loopbackFetcher()
	hex := strings.TrimPrefix(sha, "sha256:")
	slot := filepath.Join(dir, "plugins", "org.example.cat")

	for _, c := range []struct {
		name    string
		rec     portablePlugin
		outcome string
		same    bool
	}{
		{"another version recorded", portablePlugin{ID: "org.example.cat", Version: "0.9.0", SHA256: hex}, "differs", false},
		{"the same version, other bytes", portablePlugin{ID: "org.example.cat", Version: "1.0.0", SHA256: strings.Repeat("0", 64)}, "differs", true},
		{"gone from the catalog", portablePlugin{ID: "org.example.gone", Version: "1.0.0", SHA256: hex}, "not_restored", false},
	} {
		row := app.restorePlugin(t.Context(), c.rec)
		if row.Outcome != c.outcome || row.SameVersionDiff != c.same {
			t.Fatalf("%s: %+v; want %s (same version %t)", c.name, row, c.outcome, c.same)
		}
		if c.outcome == "differs" && row.OfferedVersion != "1.0.0" {
			t.Fatalf("%s: the offered version is not said: %+v", c.name, row)
		}
		if slotHoldsPackage(slot) {
			t.Fatalf("%s: SOMETHING WAS INSTALLED WITHOUT THE PERSON'S PRESS", c.name)
		}
	}

	h := &dashboard.WSHandler{}
	app.wirePluginHooks(h)

	var refusal *CatalogInstallRefusal
	if err := h.PluginAct(dashboard.PluginAction{Action: "install", ID: "org.example.cat", TargetVersion: "1.0.0", TargetSHA256: strings.Repeat("0", 64)}); !errors.As(err, &refusal) || refusal.Reason != "stale_selection" || refusal.ID != "org.example.cat" || slotHoldsPackage(slot) {
		t.Fatalf("a press held to another release installed, or was not refused as a stale selection for its plugin: %v", err)
	}

	var half *CatalogInstallRefusal
	if err := h.PluginAct(dashboard.PluginAction{Action: "install", ID: "org.example.cat", TargetVersion: "1.0.0"}); !errors.As(err, &half) || half.Reason != "not_plain" || slotHoldsPackage(slot) {
		t.Fatalf("a press naming a version without its hash was taken, or was not refused as not_plain: %v", err)
	}
	if err := h.PluginAct(dashboard.PluginAction{Action: "install", ID: "org.example.cat", TargetVersion: "1.0.0", TargetSHA256: hex}); err != nil {
		t.Fatalf("THE ONE PRESS DID NOT INSTALL THE OFFERED RELEASE: %v", err)
	}
	pkg := filepath.Join(slot, "org.example.cat-1.0.0.aiiospkg")
	if got, err := fileSHA256(pkg); err != nil || got != hex {
		t.Fatalf("the installed package is not the offered one: %s, %v; want %s", got, err, hex)
	}
	row := app.restorePlugin(t.Context(), portablePlugin{ID: "org.example.cat", Version: "1.0.0", SHA256: hex})
	if row.Outcome != "installed" || !fileExists(pkg) {
		t.Fatalf("the very bytes it had did not come back by themselves: %+v", row)
	}
}

func TestARestoreOnANewMachineBringsBackTheOperatorsSettings(t *testing.T) {
	left := oldMachineLiving(t, func(a *App) {
		if _, err := a.applyConfigChange(map[string]any{"prompt.recent_turns": 7, "timezone": "Europe/Lisbon"}); err != nil {
			t.Fatalf("rig: the old machine's settings: %v", err)
		}
	}, nil)
	a, _ := blankMachine(t)
	defer stopApp(t, a)
	startFirstbootDashboardForTest(t, a)
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
	if err != nil {
		t.Fatalf("THE RESTORE: %v", err)
	}
	p := done.Portable
	if p == nil {
		t.Fatal("THE RESTORE SAYS NOTHING OF THE OPERATOR'S SETTINGS: the snapshot carried none, or nothing put them back")
	}
	for _, k := range []string{"prompt.recent_turns", "timezone"} {
		if !slices.Contains(p.SettingsApplied, k) {
			t.Errorf("%s did not come back: applied %v, refused %v", k, p.SettingsApplied, p.SettingsRefused)
		}
	}
	cfg := a.configSnapshot()
	if cfg.Prompt.RecentTurns != 7 || cfg.Timezone != "Europe/Lisbon" {
		t.Errorf("the settings are not in force on the new machine: recent_turns %d, timezone %q", cfg.Prompt.RecentTurns, cfg.Timezone)
	}
	if !slices.Contains(p.NotCarried, "identity.key_path") {
		t.Errorf("the old machine's paths are not named as not carried: %v", p.NotCarried)
	}
	for _, k := range p.SettingsApplied {
		if strings.HasPrefix(k, "identity.") || strings.HasSuffix(k, "api_key_env") {
			t.Errorf("A PATH OR A CREDENTIAL'S NAME CAME BACK: %s", k)
		}
	}
}

func TestARestoreARestartFinishedStillPutsBackTheOperatorsSettings(t *testing.T) {
	left := oldMachineLiving(t, func(a *App) {
		if _, err := a.applyConfigChange(map[string]any{"prompt.recent_turns": 7}); err != nil {
			t.Fatalf("rig: the old machine's setting: %v", err)
		}
	}, nil)
	a, dir := blankMachine(t)
	if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
		t.Fatal(err)
	}
	a.continuity.RestoreStep = func(s string) {
		if s == "moved" {
			panic(errRestoreKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != errRestoreKilled {
				panic(v)
			}
		}()
		a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
		t.Fatal("rig: the restore was not interrupted after its moves")
	}()
	stopApp(t, a)
	carried := filepath.Join(dir, "restore-carried", "settings.json")
	if fileExists(carried) {
		t.Fatal("WHAT AN UNCOMMITTED RESTORE CARRIED IS VISIBLE TO A START")
	}
	staged, _ := filepath.Glob(filepath.Join(dir, continuity.RestoreStagePrefix+"*", "carried", "settings.json"))
	if len(staged) != 1 {
		t.Fatalf("WHAT THE SNAPSHOT CARRIED DID NOT OUTLIVE THE INTERRUPTED RESTORE in its staging: %v", staged)
	}

	notices := func(b *App) int {
		page, err := b.store.Notices(t.Context(), 200)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") {
				n++
			}
		}
		return n
	}
	b := New(a.cfg)
	if choice, err := b.chooseBoot(); err != nil || choice != bootLive {
		t.Fatalf("the start after a journalled restore: %v %v", choice, err)
	}
	if err := b.StartEmbedded(); err != nil {
		t.Fatalf("the start that rolls the restore forward: %v", err)
	}

	waitUntil(t, func() bool { return notices(b) == 1 }, "the start to put back what the restore carried and say so")
	if fileExists(carried) {
		t.Fatal("what was put back was not cleared")
	}
	if got := b.configSnapshot().Prompt.RecentTurns; got != 7 {
		t.Fatalf("the carried setting is not in force after the restart: recent_turns %d", got)
	}
	if n := notices(b); n != 1 {
		t.Fatalf("the operator was told %d times what came back; want once", n)
	}
	stopApp(t, b)

	c := New(a.cfg)
	defer stopApp(t, c)
	if err := c.StartEmbedded(); err != nil {
		t.Fatalf("a further start: %v", err)
	}
	if n := notices(c); n != 1 {
		t.Fatalf("A FURTHER START PUT BACK AGAIN: %d notices", n)
	}
}

func TestARestoreARestartFinishedBringsBackTheVeryPackage(t *testing.T) {
	const id = "org.example.cat"

	r := newRestoreRig(t)
	pkgPath := buildResponderVer(t, r.dir, id, "1.0.0", "")
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	installPluginDir(t, r.dir, id, pkgPath)
	r.cfg.Plugins.Autoload = "T0"
	t.Chdir(r.dir)
	old := r.boot(t)
	waitUntil(t, func() bool { _, ok := old.installedReleases()[id]; return ok }, "the old machine's plugin to be active")

	if _, err := old.applyConfigChange(map[string]any{"prompt.recent_turns": 7}); err != nil {
		t.Fatalf("rig: the old machine's configuration: %v", err)
	}
	file, _, err := continuityDoor(old).EscrowCreate([]byte(newMachinePass))
	if err != nil {
		t.Fatalf("the old machine's escrow: %v", err)
	}
	if _, err := continuityDoor(old).EscrowCheck(file, []byte(newMachinePass)); err != nil {
		t.Fatalf("the old machine's escrow check: %v", err)
	}
	made, err := askedSnapshot(t, old)
	if err != nil || !made.Encrypted {
		t.Fatalf("the old machine's snapshot must be encrypted: %+v %v", made, err)
	}
	snapBytes, err := os.ReadFile(filepath.Join(old.backupsDir(old.configSnapshot()), made.Name))
	if err != nil {
		t.Fatal(err)
	}
	stopApp(t, old)

	dir := t.TempDir()
	url, sha := servePackage(t, pkgBytes)
	catDir, rootPath, _ := signedCatalogDir(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: id, Version: "1.0.0", Tier: "T1", Summary: "a cat",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: url, SHA256: sha, Size: int64(len(pkgBytes))}}}}})
	cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
	cfg.Plugins.PlatformRoot, cfg.Plugins.CatalogDir, cfg.Plugins.Autoload = rootPath, catDir, "T0"
	t.Chdir(dir)
	a := New(cfg)
	a.pkgFetch = loopbackFetcher()
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("rig: a blank machine must be a first boot: %v %v", choice, err)
	}
	if _, err := a.continuity.NewMachineKeys(file, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(made.Name, "", bytes.NewReader(snapBytes)); err != nil {
		t.Fatal(err)
	}
	a.continuity.RestoreStep = func(s string) {
		if s == "moved" {
			panic(errRestoreKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != errRestoreKilled {
				panic(v)
			}
		}()
		a.continuity.NewMachineRestore(t.Context(), made.Name, nil)
		t.Fatal("rig: the restore was not interrupted after its moves")
	}()
	stopApp(t, a)

	notices := func(b *App) int {
		page, err := b.store.Notices(t.Context(), 200)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") {
				n++
			}
		}
		return n
	}
	pkg := filepath.Join(dir, "plugins", id, id+"-1.0.0.aiiospkg")
	want := strings.TrimPrefix(sha, "sha256:")
	b := New(cfg)
	b.pkgFetch = loopbackFetcher()
	if err := b.StartEmbedded(); err != nil {
		t.Fatalf("the start that rolls the restore forward: %v", err)
	}
	waitUntil(t, func() bool { return notices(b) == 1 }, "the start to put back what the restore carried and say so")
	if got, err := fileSHA256(pkg); err != nil || got != want {
		t.Fatalf("THE PACKAGE THE RESTART PUT BACK IS NOT THE ONE THE OLD MACHINE HAD: %s, %v; want %s", got, err, want)
	}
	before, err := os.Stat(pkg)
	if err != nil {
		t.Fatal(err)
	}
	stopApp(t, b)

	c := New(cfg)
	c.pkgFetch = loopbackFetcher()
	defer stopApp(t, c)
	if err := c.StartEmbedded(); err != nil {
		t.Fatalf("a further start: %v", err)
	}
	if n := notices(c); n != 1 {
		t.Fatalf("A FURTHER START PUT BACK AGAIN: %d notices", n)
	}
	if after, err := os.Stat(pkg); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("a further start touched the package it had already put back: %v", err)
	}
}

func TestARestoredNativePluginIsShownStoppedAtRecoveryAndTheNextStart(t *testing.T) {
	_, nativePkg := componentSetsPackage(t, "1.0.0", fullSet, smallSet)
	raw, err := os.ReadFile(nativePkg)
	if err != nil {
		t.Fatal(err)
	}
	cs := &signedComponentSets
	cs.Lock()
	role, status := cs.role, cs.status
	cs.Unlock()

	trustBeside := func(t *testing.T, dir string) string {
		t.Helper()
		rootBytes, err := json.Marshal(role.Env)
		if err != nil {
			t.Fatal(err)
		}
		rootPath := filepath.Join(dir, "native-platform-root.json")
		if err := os.WriteFile(rootPath, rootBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "trust"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "trust", packagetest.StatusFilePlatform), status, 0o600); err != nil {
			t.Fatal(err)
		}
		return rootPath
	}

	counted := func(cfg *Config) (*App, *auditDiscoveryRuntime) {
		a := New(cfg)
		a.pkgFetch = loopbackFetcher()
		rt := &auditDiscoveryRuntime{a: a, realVerify: true}
		f := pluginfacility.New(pluginfacility.Config{Runtime: rt, Capacity: hostCapacity{}, Discover: a.discoverPlugins, Spawn: a.runBackground})
		a.facilityOnce.Do(func() { a.facility = f })
		return a, rt
	}

	r := newRestoreRig(t)
	installPluginDir(t, r.dir, componentSetsID, nativePkg)
	r.cfg.Plugins.PlatformRoot, r.cfg.Plugins.Autoload = trustBeside(t, r.dir), "T0"
	t.Chdir(r.dir)
	old, oldRT := counted(r.cfg)
	if err := startLiveForTest(old); err != nil {
		t.Fatalf("the old machine's start: %v", err)
	}
	waitUntil(t, func() bool { _, ok := old.installedReleases()[componentSetsID]; return ok }, "the old machine's native plugin to be active")

	if _, err := old.applyConfigChange(map[string]any{"prompt.recent_turns": 7}); err != nil {
		t.Fatalf("rig: the old machine's configuration: %v", err)
	}
	if oldRT.starts.Load() == 0 {
		t.Fatal("rig: the old machine's native plugin is active and was never started")
	}
	file, _, err := continuityDoor(old).EscrowCreate([]byte(newMachinePass))
	if err != nil {
		t.Fatalf("the old machine's escrow: %v", err)
	}
	if _, err := continuityDoor(old).EscrowCheck(file, []byte(newMachinePass)); err != nil {
		t.Fatalf("the old machine's escrow check: %v", err)
	}
	made, err := askedSnapshot(t, old)
	if err != nil || !made.Encrypted {
		t.Fatalf("the old machine's snapshot must be encrypted: %+v %v", made, err)
	}
	snapBytes, err := os.ReadFile(filepath.Join(old.backupsDir(old.configSnapshot()), made.Name))
	if err != nil {
		t.Fatal(err)
	}
	stopApp(t, old)

	dir := t.TempDir()
	url, sha := servePackage(t, raw)
	catDir, _, _ := signedCatalogDirBy(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: componentSetsID, Version: "1.0.0", Tier: "T3", Summary: "component sets",
			Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: url, SHA256: sha, Size: int64(len(raw))}}}}}, role)
	cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
	cfg.Plugins.PlatformRoot, cfg.Plugins.CatalogDir, cfg.Plugins.Autoload = trustBeside(t, dir), catDir, "T0"
	t.Chdir(dir)
	a, _ := counted(cfg)
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("rig: a blank machine must be a first boot: %v %v", choice, err)
	}
	if _, err := a.continuity.NewMachineKeys(file, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(made.Name, "", bytes.NewReader(snapBytes)); err != nil {
		t.Fatal(err)
	}
	a.continuity.RestoreStep = func(s string) {
		if s == "moved" {
			panic(errRestoreKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != errRestoreKilled {
				panic(v)
			}
		}()
		a.continuity.NewMachineRestore(t.Context(), made.Name, nil)
		t.Fatal("rig: the restore was not interrupted after its moves")
	}()
	stopApp(t, a)

	pkg := filepath.Join(dir, "plugins", componentSetsID, componentSetsID+"-1.0.0.aiiospkg")
	mark := filepath.Join(dir, "plugins", componentSetsID, heldFile)
	want := strings.TrimPrefix(sha, "sha256:")
	notices := func(b *App) int {
		page, err := b.store.Notices(t.Context(), 200)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") {
				n++
			}
		}
		return n
	}
	heldAndStopped := func(t *testing.T, b *App, rt *auditDiscoveryRuntime, when string) {
		t.Helper()
		if got, err := fileSHA256(pkg); err != nil || got != want {
			t.Fatalf("%s: THE PACKAGE IS NOT THE ONE THE OLD MACHINE HAD: %s, %v; want %s", when, got, err, want)
		}
		if _, err := os.Lstat(mark); err != nil {
			t.Fatalf("%s: THE RESTORED NATIVE PLUGIN IS NOT HELD: %v", when, err)
		}
		b.pokePluginSweep()
		time.Sleep(500 * time.Millisecond)
		if n := rt.starts.Load(); n != 0 || b.activePlugin(componentSetsID) != nil {
			t.Fatalf("%s: THE RESTORED NATIVE PLUGIN WAS STARTED UNASKED: %d starts", when, n)
		}
	}

	b, bRT := counted(cfg)
	if err := b.StartEmbedded(); err != nil {
		t.Fatalf("the start that rolls the restore forward: %v", err)
	}
	waitUntil(t, func() bool { return notices(b) == 1 }, "the start to put back what the restore carried and say so")

	page, err := b.store.Notices(t.Context(), 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range page.Rows {
		if strings.HasPrefix(row.ID, "restore_carried_") &&
			!strings.Contains(row.Content, componentSetsID+" 1.0.0 was installed again and waits for you to press Start") {
			t.Fatalf("THE NOTICE DOES NOT SAY THE RESTORED NATIVE PLUGIN WAITS FOR START: %q", row.Content)
		}
	}
	heldAndStopped(t, b, bRT, "the start that rolled the restore forward")
	stopApp(t, b)

	c, cRT := counted(cfg)
	defer stopApp(t, c)
	if err := c.StartEmbedded(); err != nil {
		t.Fatalf("the next start: %v", err)
	}
	if n := notices(c); n != 1 {
		t.Fatalf("THE NEXT START PUT BACK AGAIN: %d notices", n)
	}
	heldAndStopped(t, c, cRT, "the next start")
	if err := c.StartPlugin(componentSetsID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return cRT.starts.Load() == 1 && c.activePlugin(componentSetsID) != nil }, "the operator's Start to start it")
}

func TestARestoreWithdrawnAfterItsProofLeavesTheIdentityAsItWas(t *testing.T) {
	const id = "org.example.cat"
	r := newRestoreRig(t)
	installPluginDir(t, r.dir, id, buildResponderVer(t, r.dir, id, "1.0.0", ""))
	t.Chdir(r.dir)
	pkg := filepath.Join(r.dir, "plugins", id, id+"-1.0.0.aiiospkg")
	digest, err := fileSHA256(pkg)
	if err != nil {
		t.Fatal(err)
	}
	a := r.boot(t)
	if _, err := a.applyConfigChange(map[string]any{"prompt.recent_turns": 7}); err != nil {
		t.Fatal(err)
	}
	escrowFile, _, err := continuityDoor(a).EscrowCreate([]byte(newMachinePass))
	if err != nil {
		t.Fatalf("rig: escrow: %v", err)
	}
	if _, err := continuityDoor(a).EscrowCheck(escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatalf("rig: escrow check: %v", err)
	}
	maintenancePass(t, a)
	kept := continuityDoor(a).View().Snapshots
	if len(kept) == 0 {
		t.Fatal("rig: no snapshot")
	}
	if _, err := a.applyConfigChange(map[string]any{"prompt.recent_turns": 9, "plugins.grants." + id + ".kv": true}); err != nil {
		t.Fatal(err)
	}
	appendFixtureEvent(t, a, r.keyPath, "exp_after_the_snapshot")
	later := a.ledger.LastSeq()
	if err := askRestore(t, a, continuity.SourceSnapshot, kept[0].Name); err != nil {
		t.Fatal(err)
	}
	cfg := a.configSnapshot()
	r.cfg = &cfg
	stopApp(t, a)

	journal := filepath.Join(r.dir, continuity.RestoreJournalName)
	asItWas := func(t *testing.T, b *App, when string) {
		t.Helper()
		if got := b.ledger.LastSeq(); got != later {
			t.Errorf("%s: THE RECORD MOVED: it ends at %d, want %d", when, got, later)
		}
		c := b.configSnapshot()
		if c.Prompt.RecentTurns != 9 {
			t.Errorf("%s: THE SETTING WAS PUT BACK FROM THE SNAPSHOT: recent_turns %d, want 9", when, c.Prompt.RecentTurns)
		}
		if !c.Plugins.Grants[id].KV {
			t.Errorf("%s: THE GRANT WAS LOST: %+v", when, c.Plugins.Grants[id])
		}
		if got, err := fileSHA256(pkg); err != nil || got != digest {
			t.Errorf("%s: THE PACKAGE CHANGED: %s, %v; want %s", when, got, err, digest)
		}
		v := continuityDoor(b).View()
		if v.Restored != "" || len(v.SetAside) != 0 {
			t.Errorf("%s: A RESTORE IS SAID TO HAVE COME THROUGH: %q, %d set aside", when, v.Restored, len(v.SetAside))
		}
		if v.RestoreFailed == "" {
			t.Errorf("%s: the page does not say the restore was not performed", when)
		}
		page, err := b.store.Notices(t.Context(), 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") {
				t.Errorf("%s: WHAT THE SNAPSHOT CARRIED WAS PUT BACK: %s", when, row.ID)
			}
		}
	}

	failed := 0
	b, err := r.bootThroughChoice(t, func(b *App) {
		b.continuity.SyncDir = func(p string) error {
			if failed == 0 && filepath.Clean(p) == filepath.Clean(r.dir) && fileExists(journal) {
				failed++
				return errors.New("the journal's directory did not sync")
			}
			return nil
		}
	})
	if err != nil {
		t.Fatalf("the start whose restore was withdrawn: %v", err)
	}
	if failed != 1 || !fileExists(journal) {
		stopApp(t, b)
		t.Fatalf("rig: the journal's sync was not failed once after it was written (%d), or the journal is gone", failed)
	}
	asItWas(t, b, "the start whose restore was withdrawn")
	stopApp(t, b)

	c, err := r.bootThroughChoice(t)
	if err != nil {
		t.Fatalf("the next start: %v", err)
	}
	defer stopApp(t, c)
	asItWas(t, c, "the next start")
	if fileExists(journal) {
		t.Error("the next start left the unperformable journal in place")
	}
}

func TestPortableRestorePreservesDestinationContactsLiveAndReopened(t *testing.T) {
	t.Run("seeded_contacts_with_operator", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		seed := `{
			"contacts": [
				{"name": "Pat", "channel": "telegram", "address": "100", "wake": true, "operator": true},
				{"name": "Casey", "channel": "telegram", "address": "200", "wake": false, "operator": false}
			]
		}`
		if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		wantContacts := []Contact{
			{Name: "Pat", Channel: "telegram", Address: "100", Wake: true, Operator: true},
			{Name: "Casey", Channel: "telegram", Address: "200", Wake: false, Operator: false},
		}
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"cognition.facility_max_output_tokens"}) || len(out.SettingsRefused) != 0 || out.SettingsDurabilityWarning != "" {
			t.Fatalf("unexpected restore report: applied=%v refused=%v warn=%q", out.SettingsApplied, out.SettingsRefused, out.SettingsDurabilityWarning)
		}
		if got := a.currentFacilityMaxOutputTokens(); got != 4096 {
			t.Fatalf("live effective facility ceiling = %d; want 4096", got)
		}
		live := a.configSnapshot()
		if !live.contactsPresent || !reflect.DeepEqual(live.Contacts, wantContacts) {
			t.Fatalf("live contacts altered: present=%v contacts=%+v; want present=true contacts=%+v", live.contactsPresent, live.Contacts, wantContacts)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Cognition.FacilityMaxOutputTokens != 4096 {
			t.Fatalf("reopened facility ceiling = %d; want 4096", reopened.Cognition.FacilityMaxOutputTokens)
		}
		if !reopened.contactsPresent || !reflect.DeepEqual(reopened.Contacts, wantContacts) {
			t.Fatalf("reopened contacts altered: present=%v contacts=%+v; want present=true contacts=%+v", reopened.contactsPresent, reopened.Contacts, wantContacts)
		}
	})

	t.Run("absent_contacts_stays_absent", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"cognition.facility_max_output_tokens"}) {
			t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.contactsPresent || live.Contacts != nil {
			t.Fatalf("live absent contacts fabricated: present=%v contacts=%+v", live.contactsPresent, live.Contacts)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.contactsPresent || reopened.Contacts != nil {
			t.Fatalf("reopened absent contacts fabricated: present=%v contacts=%+v", reopened.contactsPresent, reopened.Contacts)
		}
	})
}

func TestPortableRestoreDetachesRolesAndDetectsInterveningEdit(t *testing.T) {
	t.Run("refused_save_leaves_existing_roles_unchanged", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		seed := `{"agency": {"roles": {"writer": {"provider": "openai", "model": "m-writer"}}}}`
		if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		wantRoles := map[string]RoleRoute{"writer": {Provider: "openai", Model: "m-writer"}}
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"agency.roles": json.RawMessage(`{"coder": {"provider": "openai", "model": "m-coder"}}`),
		}, out, func(*Config) (bool, error) {
			return false, errors.New("disk full")
		}, nil)
		if len(out.SettingsApplied) != 0 {
			t.Fatalf("refused save reported applied: %v", out.SettingsApplied)
		}
		if why := out.SettingsRefused["agency.roles"]; !strings.Contains(why, "did not change") || !strings.Contains(why, "disk full") {
			t.Fatalf("unexpected refusal for agency.roles: %q", why)
		}
		if got := a.configSnapshot().Agency.Roles; !reflect.DeepEqual(got, wantRoles) {
			t.Fatalf("LIVE AGENCY.ROLES MUTATED ON REFUSED SAVE: got=%+v want=%+v", got, wantRoles)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reopened.Agency.Roles, wantRoles) {
			t.Fatalf("reopened agency.roles altered: got=%+v want=%+v", reopened.Agency.Roles, wantRoles)
		}
	})

	t.Run("intervening_edit_survives_and_restore_reports_conflict", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 12}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out, saveConfig, func() {
			if _, err := a.applyConfigChange(map[string]any{"prompt.recent_turns": float64(15)}); err != nil {
				t.Fatalf("rig: intervening edit: %v", err)
			}
		})
		if len(out.SettingsApplied) != 0 || out.SettingsDurabilityWarning != "" {
			t.Fatalf("conflicted restore reported applied=%v warn=%q", out.SettingsApplied, out.SettingsDurabilityWarning)
		}
		if why := out.SettingsRefused["prompt.recent_turns"]; !strings.Contains(why, "changed while this restore was checked") || !strings.Contains(why, "did not change") {
			t.Fatalf("conflicted restore did not report conflict: %q", why)
		}
		if got := a.configSnapshot().Prompt.RecentTurns; got != 15 {
			t.Fatalf("live intervening edit overwritten: recent_turns=%d; want 15", got)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 15 {
			t.Fatalf("reopened intervening edit overwritten: recent_turns=%d; want 15", reopened.Prompt.RecentTurns)
		}
	})
}

func TestPortableRestoreDistinguishesPreReplaceFailureFromDurabilityFault(t *testing.T) {
	t.Run("pre_replace_failure_reports_no_change", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 12}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out, func(*Config) (bool, error) {
			return false, errors.New("write refused")
		}, nil)
		if len(out.SettingsApplied) != 0 || out.SettingsDurabilityWarning != "" {
			t.Fatalf("pre-replace failure reported applied=%v warn=%q", out.SettingsApplied, out.SettingsDurabilityWarning)
		}
		if why := out.SettingsRefused["prompt.recent_turns"]; !strings.Contains(why, "did not change") || !strings.Contains(why, "write refused") {
			t.Fatalf("pre-replace refusal = %q", why)
		}
		if got := a.configSnapshot().Prompt.RecentTurns; got != 12 {
			t.Fatalf("live config changed on pre-replace failure: %d", got)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 12 {
			t.Fatalf("disk config changed on pre-replace failure: %d", reopened.Prompt.RecentTurns)
		}
	})

	t.Run("post_replace_durability_fault_reports_live_effect_and_uncertain_durability", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 12}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out, func(c *Config) (bool, error) {
			pub, err := saveConfig(c)
			if err != nil {
				return pub, err
			}
			return true, errors.New("sync dir: EIO")
		}, nil)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) {
			t.Fatalf("post-replace fault cleared SettingsApplied: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if len(out.SettingsRefused) != 0 {
			t.Fatalf("post-replace fault falsely marked live settings refused: %v", out.SettingsRefused)
		}
		if !strings.Contains(out.SettingsDurabilityWarning, "took effect") || !strings.Contains(out.SettingsDurabilityWarning, "sync dir: EIO") {
			t.Fatalf("missing durability warning: %q", out.SettingsDurabilityWarning)
		}
		notice := portableNotice(out)
		if !strings.Contains(notice, "took effect") || !strings.Contains(notice, "sync dir: EIO") || strings.Contains(notice, "did not come back") {
			t.Fatalf("notice misreports post-replace fault: %q", notice)
		}
		if got := a.configSnapshot().Prompt.RecentTurns; got != 7 {
			t.Fatalf("live config did not publish replacement: %d", got)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 7 {
			t.Fatalf("reopened config did not hold replacement: %d", reopened.Prompt.RecentTurns)
		}
	})
}

func TestPortableRestoreHoldsFacilityOutputCeilingToRegisteredMaximum(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"cognition": {"facility_max_output_tokens": 4096}, "prompt": {"recent_turns": 12}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)

	t.Run("above_maximum_refused_and_destination_preserved", func(t *testing.T) {
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`1000001`),
			"prompt.recent_turns":                  json.RawMessage(`9`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) {
			t.Fatalf("applied=%v; want [prompt.recent_turns]", out.SettingsApplied)
		}
		if why := out.SettingsRefused["cognition.facility_max_output_tokens"]; !strings.Contains(why, "1000000") {
			t.Fatalf("out-of-range facility ceiling was not refused with its maximum: %q", why)
		}
		if got := a.currentFacilityMaxOutputTokens(); got != 4096 {
			t.Fatalf("LIVE EFFECTIVE CEILING EXCEEDED OR LOST DESTINATION: got=%d want=4096", got)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Cognition.FacilityMaxOutputTokens != 4096 || reopened.Prompt.RecentTurns != 9 {
			t.Fatalf("reopened ceiling=%d recent_turns=%d; want 4096, 9", reopened.Cognition.FacilityMaxOutputTokens, reopened.Prompt.RecentTurns)
		}
	})

	t.Run("at_maximum_applied_live_and_reopened", func(t *testing.T) {
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`1000000`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"cognition.facility_max_output_tokens"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("maximum value refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got := a.currentFacilityMaxOutputTokens(); got != 1_000_000 {
			t.Fatalf("live effective ceiling at max = %d; want 1000000", got)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Cognition.FacilityMaxOutputTokens != 1_000_000 || len(reopened.cognitionHeld) != 0 {
			t.Fatalf("reopened at max: ceiling=%d held=%v; want 1000000, empty", reopened.Cognition.FacilityMaxOutputTokens, reopened.cognitionHeld)
		}
	})
}

func TestPortableRestorePublishesAndFencesVoiceMode(t *testing.T) {
	setup := func(t *testing.T) (*App, string, *voiceHandle, *fakeEngineSession) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.json")
		seed := `{"speech": {"mode": {"listen": "interactive", "speak": "on", "revision": 4}}}`
		if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		h, f := newTrackedSession(a, "vs-portable-voice", true)
		f.mu.Lock()
		f.producing = "syn-1"
		f.mu.Unlock()
		h.setInflight("syn-1", 4, nil)
		return a, path, h, f
	}

	t.Run("clean_publish_advances_revision_and_fences_speak_off", func(t *testing.T) {
		a, path, h, f := setup(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"speech.mode.speak": json.RawMessage(`"off"`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"speech.mode.speak"}) || len(out.SettingsRefused) != 0 || out.SettingsDurabilityWarning != "" {
			t.Fatalf("unexpected report: applied=%v refused=%v warn=%q", out.SettingsApplied, out.SettingsRefused, out.SettingsDurabilityWarning)
		}
		if listen, speak, rev := a.VoiceMode(); listen != listenInteractive || speak != speakOff || rev != 5 {
			t.Fatalf("live VoiceMode() = (%q, %q, %d); want (interactive, off, 5)", listen, speak, rev)
		}
		if got := a.voiceSpeakOffRev.Load(); got != 5 {
			t.Fatalf("voiceSpeakOffRev = %d; want 5", got)
		}
		if h.loadInflight().id != "" || f.producingNow() != "" {
			t.Fatalf("speak-off did not fence inflight synthesis: inflight=%q producing=%q ops=%v", h.loadInflight().id, f.producingNow(), f.opsSeen())
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := (VoiceModeConfig{Listen: listenInteractive, Speak: speakOff, Revision: 5}); reopened.Speech.Mode != want {
			t.Fatalf("reopened Speech.Mode = %+v; want %+v", reopened.Speech.Mode, want)
		}
	})

	t.Run("durability_warning_still_publishes_and_fences", func(t *testing.T) {
		a, path, h, f := setup(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"speech.mode.speak": json.RawMessage(`"off"`),
		}, out, func(c *Config) (bool, error) {
			pub, err := saveConfig(c)
			if err != nil {
				return pub, err
			}
			return true, errors.New("sync dir: EIO")
		}, nil)
		if !slices.Equal(out.SettingsApplied, []string{"speech.mode.speak"}) || len(out.SettingsRefused) != 0 || out.SettingsDurabilityWarning == "" {
			t.Fatalf("unexpected report on durability fault: applied=%v refused=%v warn=%q", out.SettingsApplied, out.SettingsRefused, out.SettingsDurabilityWarning)
		}
		if listen, speak, rev := a.VoiceMode(); listen != listenInteractive || speak != speakOff || rev != 5 {
			t.Fatalf("live VoiceMode() = (%q, %q, %d); want (interactive, off, 5)", listen, speak, rev)
		}
		if got := a.voiceSpeakOffRev.Load(); got != 5 {
			t.Fatalf("voiceSpeakOffRev = %d; want 5", got)
		}
		if h.loadInflight().id != "" || f.producingNow() != "" {
			t.Fatalf("durability-warning publish did not fence inflight synthesis: inflight=%q producing=%q", h.loadInflight().id, f.producingNow())
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := (VoiceModeConfig{Listen: listenInteractive, Speak: speakOff, Revision: 5}); reopened.Speech.Mode != want {
			t.Fatalf("reopened Speech.Mode = %+v; want %+v", reopened.Speech.Mode, want)
		}
	})

	t.Run("pre_replace_failure_preserves_old_mode_and_no_fence", func(t *testing.T) {
		a, path, h, f := setup(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"speech.mode.speak": json.RawMessage(`"off"`),
		}, out, func(*Config) (bool, error) {
			return false, errors.New("disk full")
		}, nil)
		if len(out.SettingsApplied) != 0 || out.SettingsRefused["speech.mode.speak"] == "" {
			t.Fatalf("pre-replace failure report: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if listen, speak, rev := a.VoiceMode(); listen != listenInteractive || speak != speakOn || rev != 4 {
			t.Fatalf("live VoiceMode() changed on pre-replace failure: (%q, %q, %d)", listen, speak, rev)
		}
		if got := a.voiceSpeakOffRev.Load(); got != 0 {
			t.Fatalf("voiceSpeakOffRev advanced on pre-replace failure: %d", got)
		}
		if h.loadInflight().id != "syn-1" || f.producingNow() != "syn-1" {
			t.Fatalf("pre-replace failure fenced inflight synthesis: inflight=%q producing=%q", h.loadInflight().id, f.producingNow())
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := (VoiceModeConfig{Listen: listenInteractive, Speak: speakOn, Revision: 4}); reopened.Speech.Mode != want {
			t.Fatalf("reopened Speech.Mode changed on pre-replace failure: %+v", reopened.Speech.Mode)
		}
	})
}

func TestPortableRestorePreservesStatedVsDerivedQueueWorkers(t *testing.T) {
	t.Run("omitted_queue_workers_derives_live_and_reopened", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.max_parallel_subagents": json.RawMessage(`5`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.Agency.MaxParallelSubagents != 5 || live.Agency.QueueWorkers != 6 {
			t.Fatalf("live config: parallel=%d workers=%d; want 5, 6", live.Agency.MaxParallelSubagents, live.Agency.QueueWorkers)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(`"queue_workers"`)) {
			t.Fatalf("sparse save materialized unstated queue_workers:\n%s", raw)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Agency.MaxParallelSubagents != 5 || reopened.Agency.QueueWorkers != 6 {
			t.Fatalf("reopened config: parallel=%d workers=%d; want 5, 6", reopened.Agency.MaxParallelSubagents, reopened.Agency.QueueWorkers)
		}
	})

	t.Run("explicit_queue_workers_kept_live_and_reopened", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"agency": {"queue_workers": 2}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.max_parallel_subagents": json.RawMessage(`5`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.Agency.MaxParallelSubagents != 5 || live.Agency.QueueWorkers != 2 {
			t.Fatalf("live config: parallel=%d workers=%d; want 5, 2", live.Agency.MaxParallelSubagents, live.Agency.QueueWorkers)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Agency.MaxParallelSubagents != 5 || reopened.Agency.QueueWorkers != 2 {
			t.Fatalf("reopened config: parallel=%d workers=%d; want 5, 2", reopened.Agency.MaxParallelSubagents, reopened.Agency.QueueWorkers)
		}
	})
}

func TestPortableRestorePreservesLargeDestinationIntegersLosslessly(t *testing.T) {
	const exact uint64 = 9007199254740993
	path := filepath.Join(t.TempDir(), "config.json")
	seed := `{"plugins": {"resources": {"org.example.cat": {"memory_max_bytes": 9007199254740993}}}}`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	out := &dashboard.PortableRestored{}
	a.putBackSettings(map[string]json.RawMessage{
		"prompt.recent_turns": json.RawMessage(`7`),
	}, out)
	if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) || len(out.SettingsRefused) != 0 {
		t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
	}
	if got := a.configSnapshot().Plugins.Resources["org.example.cat"].MemoryMaxBytes; got != exact {
		t.Fatalf("live memory_max_bytes = %d; want exact %d", got, exact)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("9007199254740993")) {
		t.Fatalf("on-disk config.json rounded exact uint64:\n%s", raw)
	}
	reopened, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Plugins.Resources["org.example.cat"].MemoryMaxBytes; got != exact || reopened.Prompt.RecentTurns != 7 {
		t.Fatalf("reopened memory_max_bytes=%d recent_turns=%d; want %d, 7", got, reopened.Prompt.RecentTurns, exact)
	}
}

func TestPortableRestoreHandlesBOMAndRefusesNullDocument(t *testing.T) {
	t.Run("bom_prefixed_export_and_import", func(t *testing.T) {
		bomSrc := append([]byte("\xef\xbb\xbf"), []byte(`{"prompt": {"recent_turns": 7}, "identity": {"key_path": "/old/key"}}`)...)
		carried, notCarried, err := splitPortable(bomSrc)
		if err != nil {
			t.Fatalf("splitPortable refused BOM-prefixed config: %v", err)
		}
		if string(carried["prompt.recent_turns"]) != "7" || !slices.Equal(notCarried, []string{"identity.key_path"}) {
			t.Fatalf("splitPortable BOM result: carried=%v notCarried=%v", carried, notCarried)
		}
		path := filepath.Join(t.TempDir(), "config.json")
		bomDst := append([]byte("\xef\xbb\xbf"), []byte(`{"prompt": {"recent_turns": 12}}`)...)
		if err := os.WriteFile(path, bomDst, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(carried, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("import over BOM-prefixed config failed: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got := a.configSnapshot().Prompt.RecentTurns; got != 7 {
			t.Fatalf("live recent_turns = %d; want 7", got)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 7 {
			t.Fatalf("reopened recent_turns = %d; want 7", reopened.Prompt.RecentTurns)
		}
	})

	t.Run("null_destination_document_refused_without_panic_and_file_preserved", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		nullBytes := []byte("null\n")
		if err := os.WriteFile(path, nullBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := defaultConfig()
		cfg.SourcePath = path
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if len(out.SettingsApplied) != 0 {
			t.Fatalf("null destination reported applied: %v", out.SettingsApplied)
		}
		if why := out.SettingsRefused[continuity.SnapshotSettings]; !strings.Contains(why, "JSON object") {
			t.Fatalf("null destination refusal = %q; want JSON object refusal", why)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, nullBytes) {
			t.Fatalf("null destination file modified: got %q want %q", after, nullBytes)
		}
	})
}

func TestPortableRestoreHandlesMissingDestinationFile(t *testing.T) {
	t.Run("loaded_config_missing_refuses_and_preserves_live_state", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 17}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out)
		if len(out.SettingsApplied) != 0 || out.SettingsRefused[continuity.SnapshotSettings] == "" {
			t.Fatalf("missing loaded config was not refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.Prompt.RecentTurns != 17 {
			t.Fatalf("unrelated live setting reset: recent_turns=%d; want 17", live.Prompt.RecentTurns)
		}
		if got := a.currentFacilityMaxOutputTokens(); got != llm.DefaultMaxOutputTokens {
			t.Fatalf("live facility ceiling changed on refused missing file: %d", got)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused missing config recreated file: err=%v", err)
		}
	})

	t.Run("genuinely_new_destination_without_file_succeeds", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		cfg := defaultConfig()
		cfg.SourcePath = path
		cfg.Prompt.RecentTurns = 17
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"cognition.facility_max_output_tokens"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("new destination failed: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.Prompt.RecentTurns != 17 || a.currentFacilityMaxOutputTokens() != 4096 {
			t.Fatalf("live state: recent_turns=%d ceiling=%d; want 17, 4096", live.Prompt.RecentTurns, a.currentFacilityMaxOutputTokens())
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 17 || reopened.Cognition.FacilityMaxOutputTokens != 4096 {
			t.Fatalf("reopened state: recent_turns=%d ceiling=%d; want 17, 4096", reopened.Prompt.RecentTurns, reopened.Cognition.FacilityMaxOutputTokens)
		}
	})

	t.Run("loaded_config_deleted_before_commit_refuses_and_preserves_live", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 17}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out, saveConfig, func() {
			if err := os.Remove(path); err != nil {
				t.Fatalf("rig: remove config before commit: %v", err)
			}
		})
		if len(out.SettingsApplied) != 0 || out.SettingsRefused["cognition.facility_max_output_tokens"] == "" {
			t.Fatalf("deleted-before-commit config was not refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused commit recreated partial replacement file: err=%v", err)
		}
		live := a.configSnapshot()
		if live.Prompt.RecentTurns != 17 {
			t.Fatalf("live recent_turns lost: %d; want 17", live.Prompt.RecentTurns)
		}
		if got := a.currentFacilityMaxOutputTokens(); got != llm.DefaultMaxOutputTokens {
			t.Fatalf("live facility ceiling changed on refused commit: %d", got)
		}
	})

	t.Run("loaded_config_deleted_inside_persist_refuses_without_recreating", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 17}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out, func(c *Config) (bool, error) {
			if err := os.Remove(path); err != nil {
				t.Fatalf("rig: remove config right before saveConfig: %v", err)
			}
			return saveConfig(c)
		}, nil)
		if len(out.SettingsApplied) != 0 || out.SettingsRefused["cognition.facility_max_output_tokens"] == "" {
			t.Fatalf("deleted-inside-persist config was not refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused persist recreated partial replacement file: err=%v", err)
		}
		live := a.configSnapshot()
		if live.Prompt.RecentTurns != 17 {
			t.Fatalf("live recent_turns lost: %d; want 17", live.Prompt.RecentTurns)
		}
		if got := a.currentFacilityMaxOutputTokens(); got != llm.DefaultMaxOutputTokens {
			t.Fatalf("live facility ceiling changed on refused persist: %d", got)
		}
	})

	t.Run("loaded_config_modified_inside_persist_refuses_and_preserves_disk_edit", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 17}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		externalEdit := []byte(`{"prompt": {"recent_turns": 99}}`)
		a.putBackSettingsWith(map[string]json.RawMessage{
			"cognition.facility_max_output_tokens": json.RawMessage(`4096`),
		}, out, func(c *Config) (bool, error) {
			if err := os.WriteFile(path, externalEdit, 0o600); err != nil {
				t.Fatalf("rig: rewrite config right before saveConfig: %v", err)
			}
			return saveConfig(c)
		}, nil)
		if len(out.SettingsApplied) != 0 || !strings.Contains(out.SettingsRefused["cognition.facility_max_output_tokens"], "changed while this restore was checked") {
			t.Fatalf("modified-inside-persist config was not refused with moved reason: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, externalEdit) {
			t.Fatalf("external edit clobbered: got=%q err=%v want=%q", got, err, externalEdit)
		}
		if live := a.configSnapshot(); live.Prompt.RecentTurns != 17 || a.currentFacilityMaxOutputTokens() != llm.DefaultMaxOutputTokens {
			t.Fatalf("live config mutated on moved refusal: recent_turns=%d ceiling=%d", live.Prompt.RecentTurns, a.currentFacilityMaxOutputTokens())
		}
	})
}

func TestPortableRestoreAppliesLiveAgencyRhythmAndPreservesSafe(t *testing.T) {
	bootLive := func(t *testing.T) *App {
		t.Helper()
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "PortableLive")
		cfg := safebootConfig(t, dir, "PortableLive", keyPath, ledgerPath, dbPath)
		cfg.Agency.MaxParallelSubagents = 3
		cfg.Agency.RhythmSeconds = 600
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("live boot: %v", err)
		}
		t.Cleanup(func() { stopApp(t, a) })
		if _, safe := a.SafeMode(); safe {
			t.Fatal("rig: expected normal live boot")
		}
		a.executor.Stop()
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("rig: booted engine parallel=%d; want 3", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("rig: booted rhythm every=%dms; want 600000", every)
		}
		return a
	}

	carried := map[string]json.RawMessage{
		"agency.max_parallel_subagents": json.RawMessage(`1`),
		"agency.rhythm_seconds":         json.RawMessage(`120`),
	}

	t.Run("clean_publish_updates_engine_and_rhythm_timer", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(carried, out)
		if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents", "agency.rhythm_seconds"}) || len(out.SettingsRefused) != 0 || out.SettingsDurabilityWarning != "" {
			t.Fatalf("report: applied=%v refused=%v warn=%q", out.SettingsApplied, out.SettingsRefused, out.SettingsDurabilityWarning)
		}
		if got := agencyHeld(a).Parallel; got != 1 {
			t.Fatalf("engine parallel limit did not tighten: %d; want 1", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 120_000 {
			t.Fatalf("rhythm timer did not re-arm: %dms; want 120000", every)
		}
	})

	t.Run("durability_warning_still_updates_engine_and_rhythm_timer", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(carried, out, func(c *Config) (bool, error) {
			pub, err := saveConfig(c)
			if err != nil {
				return pub, err
			}
			return true, errors.New("sync dir: EIO")
		}, nil)
		if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents", "agency.rhythm_seconds"}) || out.SettingsDurabilityWarning == "" {
			t.Fatalf("durability report: applied=%v refused=%v warn=%q", out.SettingsApplied, out.SettingsRefused, out.SettingsDurabilityWarning)
		}
		if got := agencyHeld(a).Parallel; got != 1 {
			t.Fatalf("durability warning left stale engine limit: %d; want 1", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 120_000 {
			t.Fatalf("durability warning left stale rhythm timer: %dms; want 120000", every)
		}
	})

	t.Run("pre_replace_failure_leaves_engine_and_rhythm_unchanged", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(carried, out, func(*Config) (bool, error) {
			return false, errors.New("disk full")
		}, nil)
		if len(out.SettingsApplied) != 0 || len(out.SettingsRefused) != 2 {
			t.Fatalf("pre-replace failure report: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("pre-replace failure mutated engine limit: %d; want 3", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("pre-replace failure mutated rhythm timer: %dms; want 600000", every)
		}
	})

	t.Run("safe_mode_does_not_lift_agency_ceilings_or_arm_rhythm", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "PortableSafe")
		buildPriorProjection(t, ledgerPath, dbPath)
		tamperChain(t, keyPath, ledgerPath)
		cfg := safebootConfig(t, dir, "PortableSafe", keyPath, ledgerPath, dbPath)
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("SAFE boot: %v", err)
		}
		defer stopApp(t, a)
		if _, safe := a.SafeMode(); !safe || a.live.Load() {
			t.Fatalf("rig: expected SAFE boot (safe=%v live=%v)", safe, a.live.Load())
		}
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.max_parallel_subagents": json.RawMessage(`5`),
			"agency.rhythm_seconds":         json.RawMessage(`120`),
		}, out)
		if got := agencyHeld(a).Parallel; got != 0 {
			t.Fatalf("SAFE boot lifted engine parallel limit to %d; want 0", got)
		}
		if a.timeFac != nil {
			t.Fatal("SAFE boot unexpectedly armed timeFac")
		}
	})

	t.Run("safe_transition_during_save_skips_normal_settlement", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(carried, out, func(c *Config) (bool, error) {
			pub, err := saveConfig(c)

			a.enterSafe("mid-save integrity fault")
			return pub, err
		}, nil)
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("rig: expected SAFE after enterSafe during persist")
		}
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("SAFE transition during save still applied normal agency ceiling: parallel=%d; want 3", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("SAFE transition during save still re-armed normal rhythm timer: %dms; want 600000", every)
		}
	})

	t.Run("safe_transition_before_commit_skips_normal_effects", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWithHooks(carried, out, saveConfig, portableHooks{
			beforeCommit: func() {
				a.enterSafe("pre-commit integrity fault")
			},
		})
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("rig: expected SAFE after enterSafe in beforeCommit")
		}
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("SAFE transition before commit still applied normal agency ceiling: parallel=%d; want 3", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("SAFE transition before commit still re-armed normal rhythm timer: %dms; want 600000", every)
		}
	})

	t.Run("older_restore_does_not_overwrite_newer_agency_and_rhythm_commit", func(t *testing.T) {
		a := bootLive(t)
		baseCfg := a.configSnapshot()
		cfgPath := baseCfg.SourcePath
		var secondErr error
		reloadEntered := make(chan struct{})
		reloadDone := make(chan struct{})
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWithHooks(carried, out, saveConfig, portableHooks{
			beforeNormalEffects: func() {

				newer := baseCfg
				newer.Agency.MaxParallelSubagents = 2
				newer.Agency.RhythmSeconds = 240
				if _, err := saveConfig(&newer); err != nil {
					secondErr = err
					close(reloadEntered)
					close(reloadDone)
					return
				}
				if a.cfgMu.TryLock() {
					a.cfgMu.Unlock()
					close(reloadEntered)
					a.reloadConfig()
					close(reloadDone)
					return
				}
				go func() {
					close(reloadEntered)
					a.reloadConfig()
					close(reloadDone)
				}()
				<-reloadEntered
			},
		})
		select {
		case <-reloadDone:
		case <-time.After(5 * time.Second):
			t.Fatal("competing reloadConfig did not complete within 5s")
		}
		if secondErr != nil {
			t.Fatalf("newer reload commit failed: %v", secondErr)
		}
		live := a.configSnapshot()
		if live.Agency.MaxParallelSubagents != 2 || live.Agency.RhythmSeconds != 240 {
			t.Fatalf("live config: parallel=%d rhythm=%d; want 2, 240", live.Agency.MaxParallelSubagents, live.Agency.RhythmSeconds)
		}
		if got := agencyHeld(a).Parallel; got != 2 {
			t.Fatalf("older restore overwrote newer engine parallel limit: got=%d; want 2", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 240_000 {
			t.Fatalf("older restore overwrote newer rhythm timer: got=%dms; want 240000", every)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Agency.MaxParallelSubagents != 2 || reopened.Agency.RhythmSeconds != 240 {
			t.Fatalf("reopened config: parallel=%d rhythm=%d; want 2, 240", reopened.Agency.MaxParallelSubagents, reopened.Agency.RhythmSeconds)
		}
	})

	t.Run("safe_entry_after_final_check_before_rhythm_leaves_rhythm_unchanged", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWithHooks(carried, out, saveConfig, portableHooks{
			beforeRhythm: func() {

				a.enterSafe("post-check pre-rhythm SAFE")
			},
		})
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("expected SAFE active after enterSafe in beforeRhythm")
		}
		if _, frozen := a.store.Frozen(); !frozen {
			t.Fatal("expected store frozen after enterSafe in beforeRhythm")
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("armRhythm mutated rhythm timer after SAFE: got=%dms; want 600000", every)
		}
	})

	t.Run("concurrent_restore_reload_and_safe_entry_ordered_without_deadlock", func(t *testing.T) {
		a := bootLive(t)
		out := &dashboard.PortableRestored{}
		reloadWaiting := make(chan struct{})
		reloadDone := make(chan struct{})
		safeStarted := make(chan struct{})
		safeDone := make(chan struct{})
		secondSafeDone := make(chan struct{})
		restoreDone := make(chan struct{})
		observerDone := make(chan error, 1)
		var afterEffectsRan atomic.Bool

		go func() {
			<-safeStarted
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if reason, safe := a.SafeMode(); safe {
					_, lerr := a.ledger.AppendPrepared(ledger.EventExperienceCreate, 3, ledger.PreparedPayload{}, a.keyPair)
					sreason, frozen := a.store.Frozen()
					_, eerr := a.engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{"content": "safe-probe"})
					if !errors.Is(lerr, ledger.ErrFrozen) || !frozen || sreason != reason || eerr == nil || !strings.Contains(eerr.Error(), reason) {
						observerDone <- fmt.Errorf("first SafeMode()==true (%q) observed before all three holds were active: ledger=%v store=(%q,%v) engine=%v", reason, lerr, sreason, frozen, eerr)
						return
					}
					observerDone <- nil
					return
				}
			}
			observerDone <- errors.New("observer never saw SafeMode()==true within 5s")
		}()

		go func() {
			defer close(reloadDone)
			<-safeStarted
			close(reloadWaiting)
			a.cfgMu.Lock()
			_, _ = a.SafeMode()
			a.cfgMu.Unlock()
		}()

		go func() {
			defer close(restoreDone)
			a.putBackSettingsWithHooks(carried, out, saveConfig, portableHooks{
				beforeNormalEffects: func() {

					go func() {
						close(safeStarted)
						a.enterSafe("three-way concurrent SAFE")
						close(safeDone)
					}()
					go func() {
						<-safeStarted
						a.enterSafe("second concurrent SAFE")
						close(secondSafeDone)
					}()
					<-reloadWaiting
					<-safeDone
					<-secondSafeDone
				},
				afterNormalEffects: func() {
					afterEffectsRan.Store(true)
				},
			})
		}()

		deadline := time.After(5 * time.Second)
		for _, ch := range []struct {
			name string
			c    <-chan struct{}
		}{
			{"restore", restoreDone},
			{"enterSafe", safeDone},
			{"secondEnterSafe", secondSafeDone},
			{"reload", reloadDone},
		} {
			select {
			case <-ch.c:
			case <-deadline:
				t.Fatalf("three-way deadlock: %s did not complete within 5s", ch.name)
			}
		}
		if err := <-observerDone; err != nil {
			t.Fatal(err)
		}
		if afterEffectsRan.Load() {
			t.Fatal("normal effects continued after SAFE was already active")
		}
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("expected SAFE active once all participants completed")
		}
		if _, frozen := a.store.Frozen(); !frozen {
			t.Fatal("expected store frozen once SAFE completed")
		}
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("engine parallel=%d; want 3 (no post-SAFE agency mutation)", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("rhythm=%dms; want 600000 (no post-SAFE rhythm mutation)", every)
		}
	})

	t.Run("concurrent_restore_heard_history_and_safe_entry_without_deadlock", func(t *testing.T) {
		a := bootLive(t)
		a.retainHeard("s1", 1, "prior heard phrase", dashboard.VoiceEvent{TrackID: "t1"}, "delivered", "ok", nil)

		out := &dashboard.PortableRestored{}
		heardStarted := make(chan struct{})
		stopHeard := make(chan struct{})
		safeTrigger := make(chan struct{})
		restoreDone := make(chan struct{})
		safeDone := make(chan struct{})
		heardDone := make(chan struct{})
		var stopOnce sync.Once
		stopWorkers := func() { stopOnce.Do(func() { close(stopHeard) }) }
		defer stopWorkers()

		go func() {
			defer close(heardDone)
			var wg sync.WaitGroup
			var started sync.Once
			for w := 0; w < 4; w++ {
				wg.Add(1)
				go func(worker int64) {
					defer wg.Done()
					started.Do(func() { close(heardStarted) })
					for i := int64(2); ; i++ {
						select {
						case <-stopHeard:
							return
						default:
						}
						a.retainHeard("s1", worker*10000+i, "concurrent heard phrase", dashboard.VoiceEvent{TrackID: "t1"}, "delivered", "ok", nil)
						a.amendHeard(voiceFrame{SessionID: "s1"})
						_, err := a.recallHeard("", 0, 10)
						if err != nil && strings.Contains(err.Error(), "withheld under SAFE") {
							return
						}
					}
				}(int64(w + 1))
			}
			wg.Wait()
		}()

		go func() {
			defer close(restoreDone)
			<-heardStarted
			a.putBackSettingsWithHooks(carried, out, saveConfig, portableHooks{
				beforeNormalEffects: func() {
					close(safeTrigger)
					<-safeDone
				},
			})
		}()

		go func() {
			defer close(safeDone)
			<-safeTrigger
			a.enterSafe("three-way heard-history SAFE")
		}()

		deadline := time.After(5 * time.Second)
		for _, ch := range []struct {
			name string
			c    <-chan struct{}
		}{
			{"restore", restoreDone},
			{"enterSafe", safeDone},
			{"heardHistory", heardDone},
		} {
			select {
			case <-ch.c:
			case <-deadline:
				t.Fatalf("deadlock across restore, heard-history, and enterSafe: %s did not finish within 5s", ch.name)
			}
		}
		if _, err := a.recallHeard("", 0, 10); err == nil || !strings.Contains(err.Error(), "withheld under SAFE") {
			t.Fatalf("SAFE read boundary broken on recallHeard: got err=%v", err)
		}
	})

	t.Run("agency_restore_and_safe_freeze_do_not_stall_behind_paused_store_write", func(t *testing.T) {
		a := bootLive(t)
		dbPath := a.configSnapshot().Identity.DBPath

		blocker, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Close()
		conn, err := blocker.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
			t.Fatalf("BEGIN IMMEDIATE: %v", err)
		}
		rolledBack := false
		rollback := func() {
			if !rolledBack {
				rolledBack = true
				_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
			}
		}
		defer rollback()

		alarmDone := make(chan error, 1)
		go func() {
			alarmDone <- a.store.SetAlarm("paused-store-write", "timers", "wall", time.Now().Add(time.Hour).UnixMilli(), nil, `{}`)
		}()

		var probeDone chan struct{}
		deadlineWait := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadlineWait) {
			ch := make(chan struct{})
			go func() {
				defer close(ch)
				_, _ = a.store.PendingWorkCount()
			}()
			select {
			case <-ch:
				select {
				case err := <-alarmDone:
					t.Fatalf("rig: SetAlarm exited early while write lock was held: %v", err)
				default:
				}
				time.Sleep(5 * time.Millisecond)
			case <-time.After(80 * time.Millisecond):
				probeDone = ch
			}
			if probeDone != nil {
				break
			}
		}
		if probeDone == nil {
			t.Fatal("rig: PendingWorkCount was not blocked by paused SetAlarm holding s.mu.Lock()")
		}
		defer func() {
			rollback()
			<-probeDone
		}()

		agencyOnly := map[string]json.RawMessage{
			"agency.max_parallel_subagents": json.RawMessage(`1`),
		}
		out := &dashboard.PortableRestored{}
		agencyApplied := make(chan struct{})
		restoreDone := make(chan struct{})
		safeDone := make(chan struct{})
		go func() {
			defer close(restoreDone)
			a.putBackSettingsWithHooks(agencyOnly, out, saveConfig, portableHooks{
				afterNormalEffects: func() {
					close(agencyApplied)
					go func() {
						defer close(safeDone)
						a.enterSafe("prompt freeze during paused store write")
					}()
				},
			})
		}()

		select {
		case <-agencyApplied:
		case <-time.After(2 * time.Second):
			rollback()
			t.Fatal("applyAgency (SetClaimLimit under mode.mu.RLock) stalled behind paused store write holding s.mu.Lock()")
		}
		select {
		case <-safeDone:
		case <-time.After(2 * time.Second):
			rollback()
			t.Fatal("enterSafe stalled behind paused store write")
		}

		if _, safe := a.SafeMode(); !safe {
			rollback()
			t.Fatal("expected SafeMode active while store write was still paused")
		}
		if _, lerr := a.ledger.AppendPrepared(ledger.EventExperienceCreate, 3, ledger.PreparedPayload{}, a.keyPair); !errors.Is(lerr, ledger.ErrFrozen) {
			rollback()
			t.Fatalf("expected ledger ErrFrozen while store write was still paused, got %v", lerr)
		}
		if _, frozen := a.store.Frozen(); !frozen {
			rollback()
			t.Fatal("expected store frozen while store write was still paused")
		}

		rollback()
		select {
		case <-alarmDone:
		case <-time.After(5 * time.Second):
			t.Fatal("paused SetAlarm did not exit after ROLLBACK")
		}
		select {
		case <-restoreDone:
		case <-time.After(5 * time.Second):
			t.Fatal("restore did not finish post-commit broadcast after ROLLBACK")
		}
		if got := agencyHeld(a).Parallel; got != 1 {
			t.Fatalf("final engine parallel=%d; want 1 (applied before SAFE)", got)
		}
	})

	t.Run("safe_freeze_and_mode_readers_do_not_stall_behind_paused_ledger_append", func(t *testing.T) {
		a := bootLive(t)
		baseSeq := a.ledger.LastSeq()
		firstPayload := map[string]any{
			"id":         "exp-admitted-before-safe",
			"content":    "admitted-before-safe",
			"category":   "observation",
			"provenance": "self",
		}
		secondPayload := map[string]any{
			"id":         "exp-refused-after-safe",
			"content":    "refused-after-safe",
			"category":   "observation",
			"provenance": "self",
		}

		appendPaused := make(chan struct{})
		releaseAppend := make(chan struct{})
		var pauseOnce sync.Once
		var released atomic.Bool
		release := func() {
			if released.CompareAndSwap(false, true) {
				close(releaseAppend)
			}
		}
		defer release()
		a.ledger.SetBeforeSyncForTest(func() {
			pauseOnce.Do(func() {
				close(appendPaused)
				<-releaseAppend
			})
		})

		type appendResult struct {
			evt *ledger.Event
			err error
		}
		admittedDone := make(chan appendResult, 1)
		go func() {
			evt, aerr := a.door.Append(ledger.EventExperienceCreate, 3, firstPayload, "")
			admittedDone <- appendResult{evt: evt, err: aerr}
		}()

		select {
		case <-appendPaused:
		case <-time.After(5 * time.Second):
			t.Fatal("rig: previously admitted door.Append did not pause before file.Sync")
		}

		const firstReason = "first safe cause while ledger sync paused"
		safeStarted := make(chan struct{})
		safeDone := make(chan struct{})
		cancelObserver := make(chan struct{})
		var cancelObsOnce sync.Once
		stopObserver := func() { cancelObsOnce.Do(func() { close(cancelObserver) }) }
		observerDone := make(chan error, 1)

		go func() {
			<-safeStarted
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				select {
				case <-cancelObserver:
					observerDone <- nil
					return
				default:
				}
				if reason, safe := a.SafeMode(); safe {
					if reason != firstReason {
						observerDone <- fmt.Errorf("first SafeMode reason=%q; want %q", reason, firstReason)
						return
					}
					if m := a.currentMode(); m != ModeSafe {
						observerDone <- fmt.Errorf("currentMode=%v after SafeMode()==true; want ModeSafe", m)
						return
					}
					serr := a.store.SetAlarm("post-safe-while-ledger-paused", "timers", "wall", time.Now().Add(time.Hour).UnixMilli(), nil, `{}`)
					var ferr *store.FrozenError
					if !errors.As(serr, &ferr) || ferr.Reason != firstReason {
						observerDone <- fmt.Errorf("projection write while ledger paused: err=%v; want *store.FrozenError(%q)", serr, firstReason)
						return
					}
					if _, perr := a.ledger.PreparePayloadScreened(ledger.EventExperienceCreate, secondPayload, "", func(_ ledger.EventType, canonical []byte) ([]byte, error) {
						return canonical, nil
					}); perr != nil {
						observerDone <- fmt.Errorf("PreparePayloadScreened with empty modelID failed while ledger paused: %v", perr)
						return
					}
					_, lerr := a.door.Append(ledger.EventExperienceCreate, 3, secondPayload, "")
					if !errors.Is(lerr, ledger.ErrFrozen) || !strings.Contains(lerr.Error(), firstReason) {
						observerDone <- fmt.Errorf("second door.Append while first paused: err=%v; want ErrFrozen(%q)", lerr, firstReason)
						return
					}
					_, eerr := a.engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{"content": "safe-probe"})
					if eerr == nil || !strings.Contains(eerr.Error(), firstReason) {
						observerDone <- fmt.Errorf("engine verb while ledger paused: err=%v; want SAFE refusal naming %q", eerr, firstReason)
						return
					}
					observerDone <- nil
					return
				}
			}
			observerDone <- errors.New("observer did not see SafeMode()==true while ledger append was paused")
		}()

		go func() {
			defer close(safeDone)
			close(safeStarted)
			a.enterSafe(firstReason)
		}()

		var obsCollected bool
		var admittedCollected bool
		defer func() {

			stopObserver()
			release()
			<-safeDone
			if !obsCollected {
				<-observerDone
			}
			if !admittedCollected {
				<-admittedDone
			}
		}()

		select {
		case <-safeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("enterSafe stalled behind paused door.Append holding door.mu / l.mu")
		}
		select {
		case err := <-observerDone:
			obsCollected = true
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("post-SAFE observer probe blocked behind paused door.Append holding door.mu / l.mu")
		}

		secondSafeDone := make(chan struct{})
		go func() {
			defer close(secondSafeDone)
			a.enterSafe("second later reason must not win")
		}()
		select {
		case <-secondSafeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("second enterSafe stalled behind paused door.Append")
		}

		for i := 0; i < 10; i++ {
			if m := a.currentMode(); m != ModeSafe {
				t.Fatalf("currentMode=%v; want ModeSafe", m)
			}
			if r, safe := a.SafeMode(); !safe || r != firstReason {
				t.Fatalf("SafeMode=(%q,%v); want (%q,true)", r, safe, firstReason)
			}
		}
		serr := a.store.SetAlarm("second-post-safe-alarm", "timers", "wall", time.Now().Add(time.Hour).UnixMilli(), nil, `{}`)
		var ferr *store.FrozenError
		if !errors.As(serr, &ferr) || ferr.Reason != firstReason {
			t.Fatalf("second projection write while ledger paused: err=%v; want *store.FrozenError(%q)", serr, firstReason)
		}
		secondDoorDone := make(chan error, 1)
		go func() {
			_, derr := a.door.Append(ledger.EventExperienceCreate, 3, secondPayload, "")
			secondDoorDone <- derr
		}()
		select {
		case derr := <-secondDoorDone:
			if !errors.Is(derr, ledger.ErrFrozen) || !strings.Contains(derr.Error(), firstReason) {
				t.Fatalf("second door.Append refusal = %v; want ErrFrozen(%q)", derr, firstReason)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("second door.Append blocked behind paused first door.Append after SAFE")
		}

		release()
		var firstRes appendResult
		select {
		case firstRes = <-admittedDone:
			admittedCollected = true
		case <-time.After(5 * time.Second):
			t.Fatal("previously admitted door.Append did not finish after release")
		}
		a.ledger.SetBeforeSyncForTest(nil)

		if firstRes.evt == nil || firstRes.evt.Seq != baseSeq+1 {
			t.Fatalf("previously admitted event=%v (err=%v); want durable seq %d", firstRes.evt, firstRes.err, baseSeq+1)
		}
		var matFrozen *store.FrozenError
		if !errors.As(firstRes.err, &matFrozen) || matFrozen.Reason != firstReason {
			t.Fatalf("admitted door.Append after SAFE freeze: err=%v; want *store.FrozenError(%q)", firstRes.err, firstReason)
		}
		if gotSeq := a.ledger.LastSeq(); gotSeq != baseSeq+1 {
			t.Fatalf("ledger LastSeq=%d; want %d (only first admitted event)", gotSeq, baseSeq+1)
		}
		evts, err := ledger.ReadAll(a.ledger.Path())
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		var sawFirst, sawSecond bool
		for _, e := range evts {
			if strings.Contains(string(e.Payload), "exp-admitted-before-safe") {
				sawFirst = true
			}
			if strings.Contains(string(e.Payload), "exp-refused-after-safe") {
				sawSecond = true
			}
		}
		if !sawFirst || sawSecond {
			t.Fatalf("ledger events after release: sawFirst=%v sawSecond=%v; want (true, false)", sawFirst, sawSecond)
		}

		if id1, err := a.store.FindExperienceByContent("admitted-before-safe"); err != nil || id1 != "" {
			t.Fatalf("live frozen projection materialized post-SAFE first event: id=%q err=%v", id1, err)
		}
		if id2, err := a.store.FindExperienceByContent("refused-after-safe"); err != nil || id2 != "" {
			t.Fatalf("live projection holds refused second event: id=%q err=%v", id2, err)
		}

		replayed, err := store.OpenForStartup(t.Context(), filepath.Join(t.TempDir(), "replayed.db"),
			store.MirrorHead{Seq: a.ledger.LastSeq(), Hash: a.ledger.LastHash()},
			func(yield func(*ledger.Event) error) error { return recordStream(a.ledger.Path(), yield) })
		if err != nil {
			t.Fatalf("replay projection: %v", err)
		}
		defer replayed.Close()
		if id1, err := replayed.FindExperienceByContent("admitted-before-safe"); err != nil || id1 != "exp-admitted-before-safe" {
			t.Fatalf("replayed projection missing first event: id=%q err=%v", id1, err)
		}
		if id2, err := replayed.FindExperienceByContent("refused-after-safe"); err != nil || id2 != "" {
			t.Fatalf("replayed projection unexpectedly holds second event: id=%q err=%v", id2, err)
		}

		if r, safe := a.SafeMode(); !safe || r != firstReason {
			t.Fatalf("post-release SafeMode=(%q,%v); want (%q,true)", r, safe, firstReason)
		}
		if r, frozen := a.store.Frozen(); !frozen || r != firstReason {
			t.Fatalf("post-release store.Frozen=(%q,%v); want (%q,true)", r, frozen, firstReason)
		}
		if _, lerr := a.door.Append(ledger.EventExperienceCreate, 3, secondPayload, ""); !errors.Is(lerr, ledger.ErrFrozen) || !strings.Contains(lerr.Error(), firstReason) {
			t.Fatalf("post-release door.Append err=%v; want ErrFrozen(%q)", lerr, firstReason)
		}
		if _, eerr := a.engine.ExecuteAction(context.Background(), "verb", "note", map[string]any{"content": "after-release"}); eerr == nil || !strings.Contains(eerr.Error(), firstReason) {
			t.Fatalf("post-release engine verb err=%v; want SAFE refusal naming %q", eerr, firstReason)
		}
	})
}

func TestPortableRestoreMaterializesExplicitIncomingQueueWorkers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agency.MaxParallelSubagents != 3 || cfg.Agency.QueueWorkers != 4 {
		t.Fatalf("rig: expected default parallel=3 derived workers=4; got %d, %d", cfg.Agency.MaxParallelSubagents, cfg.Agency.QueueWorkers)
	}
	a := New(cfg)
	out := &dashboard.PortableRestored{}
	a.putBackSettings(map[string]json.RawMessage{
		"agency.max_parallel_subagents": json.RawMessage(`5`),
		"agency.queue_workers":          json.RawMessage(`4`),
	}, out)
	if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents", "agency.queue_workers"}) || len(out.SettingsRefused) != 0 {
		t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"queue_workers": 4`)) {
		t.Fatalf("explicit incoming queue_workers=4 was dropped from config.json:\n%s", raw)
	}
	live := a.configSnapshot()
	if live.Agency.MaxParallelSubagents != 5 || live.Agency.QueueWorkers != 4 {
		t.Fatalf("live: parallel=%d workers=%d; want 5, 4", live.Agency.MaxParallelSubagents, live.Agency.QueueWorkers)
	}
	reopened, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Agency.MaxParallelSubagents != 5 || reopened.Agency.QueueWorkers != 4 {
		t.Fatalf("reopened: parallel=%d workers=%d; want 5, 4", reopened.Agency.MaxParallelSubagents, reopened.Agency.QueueWorkers)
	}
}

func TestPortableRestoreValidatesDependentSettingsJointly(t *testing.T) {
	t.Run("jointly_valid_rhythm_and_spacing_accepted", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		seed := `{"agency": {"rhythm_seconds": 60}, "cognition": {"consolidate_spacing_seconds": 120}}`
		if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.rhythm_seconds":                 json.RawMessage(`180`),
			"cognition.consolidate_spacing_seconds": json.RawMessage(`300`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"agency.rhythm_seconds", "cognition.consolidate_spacing_seconds"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("jointly valid pair refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.Agency.RhythmSeconds != 180 || live.Cognition.ConsolidateSpacingSeconds != 300 {
			t.Fatalf("live: rhythm=%d spacing=%d; want 180, 300", live.Agency.RhythmSeconds, live.Cognition.ConsolidateSpacingSeconds)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Agency.RhythmSeconds != 180 || reopened.Cognition.ConsolidateSpacingSeconds != 300 {
			t.Fatalf("reopened: rhythm=%d spacing=%d; want 180, 300", reopened.Agency.RhythmSeconds, reopened.Cognition.ConsolidateSpacingSeconds)
		}
	})

	t.Run("genuinely_invalid_final_spacing_refused", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		seed := `{"agency": {"rhythm_seconds": 60}, "cognition": {"consolidate_spacing_seconds": 120}}`
		if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.rhythm_seconds":                 json.RawMessage(`180`),
			"cognition.consolidate_spacing_seconds": json.RawMessage(`120`),
		}, out)
		if len(out.SettingsApplied) != 0 || out.SettingsRefused["cognition.consolidate_spacing_seconds"] == "" {
			t.Fatalf("invalid final spacing not refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		if live.Agency.RhythmSeconds != 60 || live.Cognition.ConsolidateSpacingSeconds != 120 {
			t.Fatalf("live mutated on invalid pair: rhythm=%d spacing=%d; want 60, 120", live.Agency.RhythmSeconds, live.Cognition.ConsolidateSpacingSeconds)
		}
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Agency.RhythmSeconds != 60 || reopened.Cognition.ConsolidateSpacingSeconds != 120 {
			t.Fatalf("reopened mutated on invalid pair: rhythm=%d spacing=%d; want 60, 120", reopened.Agency.RhythmSeconds, reopened.Cognition.ConsolidateSpacingSeconds)
		}
	})
}

func TestPortableRestoreValidatesAndRefreshesFailover(t *testing.T) {
	setup := func(t *testing.T) (*App, string) {
		t.Helper()
		dir := t.TempDir()
		writeTestProviders(t, dir,
			providerEntry{Name: "primary", Default: true, APIType: "openai", URL: "https://127.0.0.1:1/v1", APIKey: "sk-p", DefaultModel: "m-1", Models: []string{"m-1"}},
			providerEntry{Name: "backup", APIType: "openai", URL: "https://127.0.0.1:2/v1", APIKey: "sk-b", DefaultModel: "m-b", Models: []string{"m-b"}},
			providerEntry{Name: "backup2", APIType: "openai", URL: "https://127.0.0.1:3/v1", APIKey: "sk-b2", DefaultModel: "m-b2", Models: []string{"m-b2"}},
		)
		cfgPath := filepath.Join(dir, "config.json")
		seed := `{
			"llm": {
				"provider": "primary",
				"model": "m-1",
				"failover": [{"provider": "backup", "model": "m-b"}]
			}
		}`
		if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		a.failoverMoved(*cfg, true)
		return a, cfgPath
	}

	t.Run("missing_provider_refused_and_working_failover_preserved", func(t *testing.T) {
		a, cfgPath := setup(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.failover":        json.RawMessage(`[{"provider": "missing-vendor", "model": "m-x"}]`),
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) {
			t.Fatalf("applied=%v; want [prompt.recent_turns]", out.SettingsApplied)
		}
		if why := out.SettingsRefused["llm.failover"]; why == "" {
			t.Fatalf("unresolvable failover was not refused: %v", out.SettingsRefused)
		}
		want := []FailoverChoice{{Provider: "backup", Model: "m-b"}}
		if got := a.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, want) {
			t.Fatalf("live failover altered: %+v; want %+v", got, want)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("live failoverListed = %+v; want [backup]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reopened.LLM.Failover, want) || reopened.Prompt.RecentTurns != 7 {
			t.Fatalf("reopened failover=%+v recent_turns=%d; want %+v, 7", reopened.LLM.Failover, reopened.Prompt.RecentTurns, want)
		}
	})

	t.Run("valid_destination_route_applied_and_refreshed_live", func(t *testing.T) {
		a, cfgPath := setup(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.failover": json.RawMessage(`[{"provider": "backup2", "model": "m-b2"}]`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"llm.failover"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("valid failover refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		want := []FailoverChoice{{Provider: "backup2", Model: "m-b2"}}
		if got := a.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, want) {
			t.Fatalf("live failover = %+v; want %+v", got, want)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup2" {
			t.Fatalf("live failoverListed = %+v; want [backup2]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reopened.LLM.Failover, want) {
			t.Fatalf("reopened failover = %+v; want %+v", reopened.LLM.Failover, want)
		}
		if relisted, _, _, rerr := a.readFailoverList(*reopened); rerr != nil || len(relisted) != 1 || relisted[0].Name != "backup2" {
			t.Fatalf("reopened failover entries = %+v (err=%v); want [backup2]", relisted, rerr)
		}
	})

	t.Run("backup_removed_after_validation_refused_at_custody", func(t *testing.T) {
		a, cfgPath := setup(t)
		dir := filepath.Dir(cfgPath)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"llm.failover": json.RawMessage(`[{"provider": "backup2", "model": "m-b2"}]`),
		}, out, saveConfig, func() {

			writeTestProviders(t, dir,
				providerEntry{Name: "primary", Default: true, APIType: "openai", URL: "https://127.0.0.1:1/v1", APIKey: "sk-p", DefaultModel: "m-1", Models: []string{"m-1"}},
				providerEntry{Name: "backup", APIType: "openai", URL: "https://127.0.0.1:2/v1", APIKey: "sk-b", DefaultModel: "m-b", Models: []string{"m-b"}},
			)
		})
		if len(out.SettingsApplied) != 0 || !strings.Contains(out.SettingsRefused["llm.failover"], "providers changed") {
			t.Fatalf("stale registry removal was not refused at custody: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		want := []FailoverChoice{{Provider: "backup", Model: "m-b"}}
		if got := a.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, want) {
			t.Fatalf("live failover altered after custody refusal: %+v; want %+v", got, want)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("live failoverListed altered: %+v; want [backup]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reopened.LLM.Failover, want) {
			t.Fatalf("reopened failover altered after custody refusal: %+v; want %+v", reopened.LLM.Failover, want)
		}
	})

	t.Run("providers_file_removed_after_selection_not_recreated_by_custody", func(t *testing.T) {
		a, cfgPath := setup(t)
		provPath := filepath.Join(filepath.Dir(cfgPath), ProvidersFileName)
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWith(map[string]json.RawMessage{
			"llm.failover": json.RawMessage(`[{"provider": "backup2", "model": "m-b2"}]`),
		}, out, saveConfig, func() {
			if err := os.Remove(provPath); err != nil {
				t.Fatalf("rig: remove providers.json before custody: %v", err)
			}
		})
		if len(out.SettingsApplied) != 0 || !strings.Contains(out.SettingsRefused["llm.failover"], "recheck providers") {
			t.Fatalf("removed providers.json was not refused at custody: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if _, err := os.Stat(provPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("custody revalidation scaffolded missing providers.json: err=%v", err)
		}
		want := []FailoverChoice{{Provider: "backup", Model: "m-b"}}
		if got := a.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, want) {
			t.Fatalf("live failover altered after missing-providers custody refusal: %+v; want %+v", got, want)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("live failoverListed altered: %+v; want [backup]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reopened.LLM.Failover, want) {
			t.Fatalf("reopened failover altered after missing-providers custody refusal: %+v; want %+v", reopened.LLM.Failover, want)
		}
	})

	t.Run("older_restore_does_not_overwrite_newer_failover_commit", func(t *testing.T) {
		dir := t.TempDir()
		writeTestProviders(t, dir,
			providerEntry{Name: "primary", Default: true, APIType: "openai", URL: "https://127.0.0.1:1/v1", APIKey: "sk-p", DefaultModel: "m-1", Models: []string{"m-1"}},
			providerEntry{Name: "backup", APIType: "openai", URL: "https://127.0.0.1:2/v1", APIKey: "sk-b", DefaultModel: "m-b", Models: []string{"m-b"}},
			providerEntry{Name: "backup2", APIType: "openai", URL: "https://127.0.0.1:3/v1", APIKey: "sk-b2", DefaultModel: "m-b2", Models: []string{"m-b2"}},
			providerEntry{Name: "backup3", APIType: "openai", URL: "https://127.0.0.1:4/v1", APIKey: "sk-b3", DefaultModel: "m-b3", Models: []string{"m-b3"}},
		)
		cfgPath := filepath.Join(dir, "config.json")
		seed := `{"llm": {"provider": "primary", "model": "m-1", "failover": [{"provider": "backup", "model": "m-b"}]}}`
		if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		a.failoverMoved(*cfg, true)

		var secondErr error
		out := &dashboard.PortableRestored{}
		a.putBackSettingsWithHooks(map[string]json.RawMessage{
			"llm.failover": json.RawMessage(`[{"provider": "backup2", "model": "m-b2"}]`),
		}, out, saveConfig, portableHooks{
			afterCommit: func() {

				_, secondErr = a.applyConfigChange(map[string]any{
					"llm.failover": []any{map[string]any{"provider": "backup3", "model": "m-b3"}},
				})
			},
		})
		if secondErr != nil {
			t.Fatalf("second failover commit failed: %v", secondErr)
		}
		if !slices.Equal(out.SettingsApplied, []string{"llm.failover"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("first restore unexpected report: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		want := []FailoverChoice{{Provider: "backup3", Model: "m-b3"}}
		if got := a.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, want) {
			t.Fatalf("live failover = %+v; want %+v", got, want)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup3" {
			t.Fatalf("older restore overwrote newer failoverListed: got %+v; want [backup3]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reopened.LLM.Failover, want) {
			t.Fatalf("reopened failover = %+v; want %+v", reopened.LLM.Failover, want)
		}
	})

	t.Run("unrelated_llm_cache_setting_preserves_failover_list_with_unreadable_providers", func(t *testing.T) {
		a, cfgPath := setup(t)
		provPath := filepath.Join(filepath.Dir(cfgPath), ProvidersFileName)
		if err := os.WriteFile(provPath, []byte(`{not-json`), 0o600); err != nil {
			t.Fatal(err)
		}
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.model_list_cache_seconds": json.RawMessage(`600`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"llm.model_list_cache_seconds"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("cache-seconds restore unexpected outcome: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got := a.configSnapshot().LLM.ModelListCacheSeconds; got != 600 {
			t.Fatalf("live model_list_cache_seconds = %d; want 600", got)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("unrelated llm.model_list_cache_seconds restore wiped failoverListed: %+v; want [backup]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.LLM.ModelListCacheSeconds != 600 {
			t.Fatalf("reopened model_list_cache_seconds = %d; want 600", reopened.LLM.ModelListCacheSeconds)
		}
		want := []FailoverChoice{{Provider: "backup", Model: "m-b"}}
		if !reflect.DeepEqual(reopened.LLM.Failover, want) {
			t.Fatalf("reopened failover altered: %+v; want %+v", reopened.LLM.Failover, want)
		}
	})

	t.Run("reschedule_refused_retry_max_preserves_failover_list_and_active_fallback", func(t *testing.T) {
		a, cfgPath := setup(t)
		ctx, cancel := context.WithCancel(context.Background())
		a.bgCtx = ctx
		t.Cleanup(cancel)

		cur := a.configSnapshot()
		cur.LLM.RefusedRetryMaxSeconds = 3600
		if _, err := saveConfig(&cur); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a.cfgMu.Lock()
		*a.cfg = *loaded
		a.cfgMu.Unlock()

		listed := a.failoverListed()
		if len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("rig: expected [backup] listed, got %+v", listed)
		}
		provPath := filepath.Join(filepath.Dir(cfgPath), ProvidersFileName)
		if err := os.WriteFile(provPath, []byte(`{not-json`), 0o600); err != nil {
			t.Fatal(err)
		}

		waits := make(chan time.Duration, 4)
		a.failover.mu.Lock()
		a.failover.inUse = &failoverRuntime{
			pos:    1,
			choice: FailoverChoice{Provider: "backup", Model: "m-b"},
			entry:  listed[0],
			model:  "m-b",
		}
		a.failover.beat = 30 * time.Second
		a.failover.tries = 10
		a.failover.watching = true
		a.failover.onRetryWait = func(d time.Duration) { waits <- d }
		a.failover.mu.Unlock()

		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			a.watchFirstChoice()
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-watchDone:
			case <-time.After(2 * time.Second):
				t.Error("watchFirstChoice did not exit on context cancel")
			}
		})

		select {
		case first := <-waits:
			if first != 3600*time.Second {
				t.Fatalf("initial retry wait = %s; want 1h0m0s", first)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("watchFirstChoice did not arm initial wait")
		}

		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.refused_retry_max_seconds": json.RawMessage(`45`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"llm.refused_retry_max_seconds"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("refused_retry_max_seconds restore unexpected outcome: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}

		select {
		case next := <-waits:
			if next != 45*time.Second {
				t.Fatalf("rescheduled retry wait = %s; want 45s", next)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("parked watchFirstChoice stayed asleep on old 1h deadline after restoring llm.refused_retry_max_seconds=45")
		}

		if got := a.configSnapshot().LLM.RefusedRetryMaxSeconds; got != 45 {
			t.Fatalf("live refused_retry_max_seconds = %d; want 45", got)
		}
		if gotListed := a.failoverListed(); len(gotListed) != 1 || gotListed[0].Name != "backup" {
			t.Fatalf("refused_retry_max_seconds restore altered failoverListed: %+v; want [backup]", gotListed)
		}
		a.failover.mu.Lock()
		stillInUse := a.failover.inUse != nil && a.failover.inUse.entry.Name == "backup"
		a.failover.mu.Unlock()
		if !stillInUse {
			t.Fatal("refused_retry_max_seconds restore dropped active fallback f.inUse")
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.LLM.RefusedRetryMaxSeconds != 45 {
			t.Fatalf("reopened refused_retry_max_seconds = %d; want 45", reopened.LLM.RefusedRetryMaxSeconds)
		}
	})
}

func TestPortableRestoreActivatesLLMTransportSettingsLive(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n <= 2 {
			http.Error(w, "transient", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	writeTestProviders(t, dir, providerEntry{
		Name: "local", Default: true, APIType: "openai", URL: srv.URL, APIKey: "sk-test", DefaultModel: "m-1", Models: []string{"m-1"},
	})
	provPath := filepath.Join(dir, ProvidersFileName)
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"llm": {"provider": "local", "model": "m-1", "retries": -1, "retry_backoff_ms": 5, "stream": false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	reg, err := loadProvidersFile(provPath)
	if err != nil {
		t.Fatal(err)
	}
	cc, entry, err := a.resolveLLMConfig(*cfg, reg)
	if err != nil {
		t.Fatal(err)
	}
	a.llmSwap = newSwappableLLM(a.newLLMClient(cc, 32000))
	a.activateLLMRuntime(a.llmSwap.Current(), entry, *cfg)

	msgs := []llm.Message{{Role: "user", Content: "hi"}}

	if _, err := a.llmSwap.Chat(t.Context(), msgs, llm.ChatOptions{}); err == nil || attempts.Load() != 1 {
		t.Fatalf("rig: expected 1 failing attempt with retries=-1; got attempts=%d err=%v", attempts.Load(), err)
	}

	out := &dashboard.PortableRestored{}
	a.putBackSettings(map[string]json.RawMessage{
		"llm.retries":          json.RawMessage(`2`),
		"llm.retry_backoff_ms": json.RawMessage(`5`),
		"llm.timeout_seconds":  json.RawMessage(`30`),
	}, out)
	if !slices.Equal(out.SettingsApplied, []string{"llm.retries", "llm.retry_backoff_ms", "llm.timeout_seconds"}) || len(out.SettingsRefused) != 0 {
		t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
	}

	attempts.Store(0)
	resp, err := a.llmSwap.Chat(t.Context(), msgs, llm.ChatOptions{})
	if err != nil || attempts.Load() != 3 || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "ok" {
		t.Fatalf("restored live client did not retry 3 attempts: attempts=%d resp=%+v err=%v", attempts.Load(), resp, err)
	}
}

func TestPortableRestoreProbesCarriedPrimarySubstrate(t *testing.T) {
	setup := func(t *testing.T, configJSON string) (*App, string, *atomic.Int32) {
		t.Helper()
		workingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-w","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"working-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		t.Cleanup(workingSrv.Close)

		working2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-w2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"working2-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		t.Cleanup(working2Srv.Close)

		var backupHits atomic.Int32
		backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			backupHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-b","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"backup-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		t.Cleanup(backupSrv.Close)

		brokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "model refuses inference", http.StatusForbidden)
		}))
		t.Cleanup(brokenSrv.Close)

		dir := t.TempDir()
		writeTestProviders(t, dir,
			providerEntry{Name: "working", Default: true, APIType: "openai", URL: workingSrv.URL, APIKey: "sk-w", DefaultModel: "m-ok", Models: []string{"m-ok"}, ContextLength: 64000},
			providerEntry{Name: "backup", APIType: "openai", URL: backupSrv.URL, APIKey: "sk-b", DefaultModel: "m-b", Models: []string{"m-b"}, ContextLength: 64000},
			providerEntry{Name: "working2", APIType: "openai", URL: working2Srv.URL, APIKey: "sk-w2", DefaultModel: "m-w2", Models: []string{"m-w2"}, ContextLength: 64000},
			providerEntry{Name: "broken", APIType: "openai", URL: brokenSrv.URL, APIKey: "sk-bad", DefaultModel: "m-bad", Models: []string{"m-bad"}, ContextLength: 64000},
		)
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(configJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		reg, err := loadProvidersFile(filepath.Join(dir, ProvidersFileName))
		if err != nil {
			t.Fatal(err)
		}
		cc, entry, err := a.resolveLLMConfig(*cfg, reg)
		if err != nil {
			t.Fatal(err)
		}
		a.llmSwap = newSwappableLLM(a.newLLMClient(cc, 32000))
		a.activateLLMRuntime(a.llmSwap.Current(), entry, *cfg)
		a.failoverMoved(*cfg, true)
		return a, cfgPath, &backupHits
	}

	t.Run("unanswering_carried_primary_refused_and_old_primary_answers", func(t *testing.T) {
		a, cfgPath, _ := setup(t, `{"llm": {"stream": false, "retries": -1}}`)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.provider":        json.RawMessage(`"broken"`),
			"llm.model":           json.RawMessage(`"m-bad"`),
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) {
			t.Fatalf("applied=%v refused=%v; want only [prompt.recent_turns]", out.SettingsApplied, out.SettingsRefused)
		}
		if out.SettingsRefused["llm.provider"] == "" || out.SettingsRefused["llm.model"] == "" {
			t.Fatalf("unanswering primary was not refused: %v", out.SettingsRefused)
		}
		resp, err := a.llmSwap.Chat(t.Context(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{})
		if err != nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "working-ok" {
			t.Fatalf("old working primary stopped answering: resp=%+v err=%v", resp, err)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.LLM.Provider != "" || reopened.LLM.Model != "" || reopened.Prompt.RecentTurns != 7 {
			t.Fatalf("reopened provider=%q model=%q recent_turns=%d; want empty, empty, 7", reopened.LLM.Provider, reopened.LLM.Model, reopened.Prompt.RecentTurns)
		}
	})

	t.Run("carried_primary_duplicating_existing_fallback_refused", func(t *testing.T) {
		a, cfgPath, backupHits := setup(t, `{"llm": {"stream": false, "retries": -1, "failover": [{"provider": "backup"}]}}`)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.provider":        json.RawMessage(`"backup"`),
			"llm.model":           json.RawMessage(`"m-b"`),
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) {
			t.Fatalf("applied=%v refused=%v; want only [prompt.recent_turns]", out.SettingsApplied, out.SettingsRefused)
		}
		if out.SettingsRefused["llm.provider"] == "" || out.SettingsRefused["llm.model"] == "" {
			t.Fatalf("primary duplicating fallback was not refused: %v", out.SettingsRefused)
		}
		if got := backupHits.Load(); got != 0 {
			t.Fatalf("conflicting primary should have been refused before probing backup, got %d requests", got)
		}
		resp, err := a.llmSwap.Chat(t.Context(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{})
		if err != nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "working-ok" {
			t.Fatalf("old working primary stopped answering: resp=%+v err=%v", resp, err)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("live failoverListed altered: %+v; want [backup]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		wantFailover := []FailoverChoice{{Provider: "backup"}}
		if reopened.LLM.Provider != "" || reopened.LLM.Model != "" || !reflect.DeepEqual(reopened.LLM.Failover, wantFailover) || reopened.Prompt.RecentTurns != 7 {
			t.Fatalf("reopened provider=%q model=%q failover=%+v recent_turns=%d; want empty, empty, %+v, 7",
				reopened.LLM.Provider, reopened.LLM.Model, reopened.LLM.Failover, reopened.Prompt.RecentTurns, wantFailover)
		}
	})

	t.Run("distinct_working_carried_primary_succeeds_and_answers", func(t *testing.T) {
		a, cfgPath, _ := setup(t, `{"llm": {"stream": false, "retries": -1, "failover": [{"provider": "backup"}]}}`)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.provider": json.RawMessage(`"working2"`),
			"llm.model":    json.RawMessage(`"m-w2"`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"llm.model", "llm.provider"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("distinct working primary refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		resp, err := a.llmSwap.Chat(t.Context(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{})
		if err != nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "working2-ok" {
			t.Fatalf("new working primary did not answer: resp=%+v err=%v", resp, err)
		}
		if listed := a.failoverListed(); len(listed) != 1 || listed[0].Name != "backup" {
			t.Fatalf("live failoverListed lost fallback after primary switch: %+v; want [backup]", listed)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		wantFailover := []FailoverChoice{{Provider: "backup"}}
		if reopened.LLM.Provider != "working2" || reopened.LLM.Model != "m-w2" || !reflect.DeepEqual(reopened.LLM.Failover, wantFailover) {
			t.Fatalf("reopened provider=%q model=%q failover=%+v; want working2, m-w2, %+v",
				reopened.LLM.Provider, reopened.LLM.Model, reopened.LLM.Failover, wantFailover)
		}
	})
}

func TestPortableRestoreIgnoresPendingOnDiskLLMEdit(t *testing.T) {
	setup := func(t *testing.T) (*App, string, string, *atomic.Int32) {
		t.Helper()
		workingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-w","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"working-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		t.Cleanup(workingSrv.Close)

		var brokenHits atomic.Int32
		brokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			brokenHits.Add(1)
			http.Error(w, "model refuses inference", http.StatusForbidden)
		}))
		t.Cleanup(brokenSrv.Close)

		dir := t.TempDir()
		writeTestProviders(t, dir,
			providerEntry{Name: "working", Default: true, APIType: "openai", URL: workingSrv.URL, APIKey: "sk-w", DefaultModel: "m-ok", Models: []string{"m-ok"}, ContextLength: 64000},
			providerEntry{Name: "broken", APIType: "openai", URL: brokenSrv.URL, APIKey: "sk-bad", DefaultModel: "m-bad", Models: []string{"m-bad"}, ContextLength: 64000},
		)
		provPath := filepath.Join(dir, ProvidersFileName)
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"llm": {"provider": "working", "model": "m-ok", "stream": false, "retries": -1}, "prompt": {"recent_turns": 12}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		reg, err := loadProvidersFile(provPath)
		if err != nil {
			t.Fatal(err)
		}
		cc, entry, err := a.resolveLLMConfig(*cfg, reg)
		if err != nil {
			t.Fatal(err)
		}
		a.llmSwap = newSwappableLLM(a.newLLMClient(cc, 32000))
		a.activateLLMRuntime(a.llmSwap.Current(), entry, *cfg)

		pending := `{"llm": {"provider": "broken", "model": "m-bad", "stream": false, "retries": -1}, "prompt": {"recent_turns": 12}}`
		if err := os.WriteFile(cfgPath, []byte(pending), 0o600); err != nil {
			t.Fatal(err)
		}
		return a, cfgPath, provPath, &brokenHits
	}

	t.Run("pending_broken_primary_not_probed_and_not_published", func(t *testing.T) {
		a, cfgPath, _, brokenHits := setup(t)
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("prompt-only restore unexpected outcome: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got := brokenHits.Load(); got != 0 {
			t.Fatalf("uncarried pending provider received %d requests; want 0", got)
		}
		live := a.configSnapshot()
		if live.LLM.Provider != "working" || live.LLM.Model != "m-ok" || live.Prompt.RecentTurns != 7 {
			t.Fatalf("live config drifted from active client: provider=%q model=%q recent_turns=%d", live.LLM.Provider, live.LLM.Model, live.Prompt.RecentTurns)
		}
		resp, err := a.llmSwap.Chat(t.Context(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{})
		if err != nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "working-ok" {
			t.Fatalf("active working client stopped answering: resp=%+v err=%v", resp, err)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 7 || reopened.LLM.Provider != "broken" || reopened.LLM.Model != "m-bad" {
			t.Fatalf("on-disk config did not apply prompt while keeping pending reload edit: recent_turns=%d provider=%q model=%q",
				reopened.Prompt.RecentTurns, reopened.LLM.Provider, reopened.LLM.Model)
		}
	})

	t.Run("pending_llm_edit_with_unreadable_providers_still_applies_prompt", func(t *testing.T) {
		a, cfgPath, provPath, brokenHits := setup(t)
		if err := os.WriteFile(provPath, []byte(`{not-json`), 0o600); err != nil {
			t.Fatal(err)
		}
		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("prompt-only restore with unreadable providers had unexpected outcome: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if got := brokenHits.Load(); got != 0 {
			t.Fatalf("uncarried pending provider received %d requests; want 0", got)
		}
		live := a.configSnapshot()
		if live.LLM.Provider != "working" || live.LLM.Model != "m-ok" || live.Prompt.RecentTurns != 7 {
			t.Fatalf("live config drifted: provider=%q model=%q recent_turns=%d", live.LLM.Provider, live.LLM.Model, live.Prompt.RecentTurns)
		}
		resp, err := a.llmSwap.Chat(t.Context(), []llm.Message{{Role: "user", Content: "hi"}}, llm.ChatOptions{})
		if err != nil || len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "working-ok" {
			t.Fatalf("active working client stopped answering: resp=%+v err=%v", resp, err)
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 7 || reopened.LLM.Provider != "broken" || reopened.LLM.Model != "m-bad" {
			t.Fatalf("on-disk config did not apply prompt while keeping pending reload edit: recent_turns=%d provider=%q model=%q",
				reopened.Prompt.RecentTurns, reopened.LLM.Provider, reopened.LLM.Model)
		}
	})
}

func TestPortableRestoreComparesLLMStreamByValue(t *testing.T) {
	f1, f2, tr := false, false, true
	if llmRuntimeChanged(LLMConfig{Stream: &f1}, LLMConfig{Stream: &f2}) {
		t.Fatal("distinct *bool pointers with equal value false triggered llmRuntimeChanged")
	}
	if !llmRuntimeChanged(LLMConfig{Stream: nil}, LLMConfig{Stream: &f1}) {
		t.Fatal("omitted nil vs explicit false did not trigger llmRuntimeChanged")
	}
	if !llmRuntimeChanged(LLMConfig{Stream: &f1}, LLMConfig{Stream: &tr}) {
		t.Fatal("explicit false vs explicit true did not trigger llmRuntimeChanged")
	}

	t.Run("unchanged_explicit_false_stream_prompt_only_ignores_unreadable_providers", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"llm": {"provider": "local", "model": "m-1", "stream": false}, "prompt": {"recent_turns": 12}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ProvidersFileName), []byte(`{not-json`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		origClient := llm.New(&llm.ClientConfig{Endpoint: "http://127.0.0.1:1/v1", Model: "m-1"})
		a.llmSwap = newSwappableLLM(origClient)

		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(`7`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("prompt-only restore failed with explicit stream=false: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if a.llmSwap.Current() != origClient {
			t.Fatal("prompt-only restore spuriously rebuilt active llm client")
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.Prompt.RecentTurns != 7 || reopened.LLM.Stream == nil || *reopened.LLM.Stream {
			t.Fatalf("reopened recent_turns=%d stream=%v; want 7, *false", reopened.Prompt.RecentTurns, reopened.LLM.Stream)
		}
	})

	t.Run("genuine_stream_toggle_rebuilds_live_client", func(t *testing.T) {
		dir := t.TempDir()
		writeTestProviders(t, dir, providerEntry{
			Name: "local", Default: true, APIType: "openai", URL: "http://127.0.0.1:1/v1", APIKey: "sk-test", DefaultModel: "m-1", Models: []string{"m-1"},
		})
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"llm": {"provider": "local", "model": "m-1", "stream": false}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		origClient := llm.New(&llm.ClientConfig{Endpoint: "http://127.0.0.1:1/v1", Model: "m-1"})
		a.llmSwap = newSwappableLLM(origClient)

		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"llm.stream": json.RawMessage(`true`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"llm.stream"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("stream toggle refused: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		if a.llmSwap.Current() == origClient {
			t.Fatal("genuine llm.stream toggle did not rebuild active llm client")
		}
		reopened, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.LLM.Stream == nil || !*reopened.LLM.Stream {
			t.Fatalf("reopened stream=%v; want *true", reopened.LLM.Stream)
		}
	})
}

func TestPortableRestoreOverwritesPendingDiskEditForAcceptedEqualKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"prompt": {"recent_turns": 17}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)

	pending := `{"prompt": {"recent_turns": 9, "max_tool_result_chars": 16384}, "cognition": {"facility_max_output_tokens": 2048, "consolidate_batch": 45}}`
	if err := os.WriteFile(path, []byte(pending), 0o600); err != nil {
		t.Fatal(err)
	}

	out := &dashboard.PortableRestored{}
	a.putBackSettings(map[string]json.RawMessage{
		"prompt.recent_turns":                  json.RawMessage(`17`),
		"cognition.facility_max_output_tokens": json.RawMessage(`0`),
	}, out)
	if !slices.Equal(out.SettingsApplied, []string{"cognition.facility_max_output_tokens", "prompt.recent_turns"}) || len(out.SettingsRefused) != 0 {
		t.Fatalf("unexpected restore outcome: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
	}

	reopened, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Prompt.RecentTurns != 17 {
		t.Fatalf("reopened recent_turns=%d; want 17 (carried accepted key must overwrite pending 9)", reopened.Prompt.RecentTurns)
	}
	if reopened.Cognition.FacilityMaxOutputTokens != 0 {
		t.Fatalf("reopened facility_max_output_tokens=%d; want 0 (carried omitzero key must clear pending 2048)", reopened.Cognition.FacilityMaxOutputTokens)
	}
	if reopened.Prompt.MaxToolResultChars != 16384 {
		t.Fatalf("unrelated pending prompt.max_tool_result_chars lost: got=%d want=16384", reopened.Prompt.MaxToolResultChars)
	}
	if reopened.Cognition.ConsolidateBatch != 45 {
		t.Fatalf("unrelated pending cognition.consolidate_batch lost: got=%d want=45", reopened.Cognition.ConsolidateBatch)
	}
}

func TestPortableRestoreFollowsReloadStatedDerivedPresence(t *testing.T) {
	t.Run("reload_adding_equal_queue_workers_pins_it_without_restart_notice", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		a.live.Store(true)
		if a.configSnapshot().agencyQueueWorkersStated {
			t.Fatal("rig: expected agencyQueueWorkersStated=false for empty config")
		}

		if err := os.WriteFile(path, []byte(`{"agency": {"queue_workers": 4}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		buf := logsink.CaptureForTest(t)
		a.reloadConfig()

		if strings.Contains(buf.String(), "SAVED FOR NEXT BOOT") {
			t.Fatalf("presence-only reload tripped savedForNextBoot:\n%s", buf.String())
		}
		if !a.configSnapshot().agencyQueueWorkersStated {
			t.Fatal("reload dropped explicit agency.queue_workers presence when equal to derived value")
		}

		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.max_parallel_subagents": json.RawMessage(`5`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if live.Agency.QueueWorkers != 4 || reopened.Agency.QueueWorkers != 4 {
			t.Fatalf("pinned queue_workers disagreed after reload+restore: live=%d reopened=%d; want 4, 4", live.Agency.QueueWorkers, reopened.Agency.QueueWorkers)
		}
	})

	t.Run("reload_removing_equal_queue_workers_rederives_without_restart_notice", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"agency": {"queue_workers": 4}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		a.live.Store(true)
		if !a.configSnapshot().agencyQueueWorkersStated {
			t.Fatal("rig: expected agencyQueueWorkersStated=true for explicit queue_workers")
		}

		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		buf := logsink.CaptureForTest(t)
		a.reloadConfig()

		if strings.Contains(buf.String(), "SAVED FOR NEXT BOOT") {
			t.Fatalf("presence-only removal tripped savedForNextBoot:\n%s", buf.String())
		}
		if a.configSnapshot().agencyQueueWorkersStated {
			t.Fatal("reload retained stale agency.queue_workers presence after removal")
		}

		out := &dashboard.PortableRestored{}
		a.putBackSettings(map[string]json.RawMessage{
			"agency.max_parallel_subagents": json.RawMessage(`5`),
		}, out)
		if !slices.Equal(out.SettingsApplied, []string{"agency.max_parallel_subagents"}) || len(out.SettingsRefused) != 0 {
			t.Fatalf("applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
		}
		live := a.configSnapshot()
		reopened, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if live.Agency.QueueWorkers != 6 || reopened.Agency.QueueWorkers != 6 {
			t.Fatalf("removed queue_workers did not rederive consistently: live=%d reopened=%d; want 6, 6", live.Agency.QueueWorkers, reopened.Agency.QueueWorkers)
		}
	})
}

func TestPortableRestoreTransientReadErrorPreservesPendingOnInteractiveAndRestartCallers(t *testing.T) {
	const id = "org.example.cat"
	ioErr := errors.New("input/output error")

	t.Run("interactive_new_machine_restore", func(t *testing.T) {
		for _, failMember := range []string{continuity.SnapshotPlugins, continuity.SnapshotSettings} {
			t.Run("fail_"+failMember, func(t *testing.T) {
				r := newRestoreRig(t)
				pkgPath := buildResponderVer(t, r.dir, id, "1.0.0", "")
				pkgBytes, err := os.ReadFile(pkgPath)
				if err != nil {
					t.Fatal(err)
				}
				installPluginDir(t, r.dir, id, pkgPath)
				r.cfg.Plugins.Autoload = "T0"
				t.Chdir(r.dir)
				old := r.boot(t)
				waitUntil(t, func() bool { _, ok := old.installedReleases()[id]; return ok }, "old machine plugin active")
				if _, err := old.applyConfigChange(map[string]any{"prompt.recent_turns": 9, "timezone": "Europe/Lisbon"}); err != nil {
					t.Fatalf("rig settings: %v", err)
				}
				escrowFile, _, err := continuityDoor(old).EscrowCreate([]byte(newMachinePass))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := continuityDoor(old).EscrowCheck(escrowFile, []byte(newMachinePass)); err != nil {
					t.Fatal(err)
				}
				made, err := askedSnapshot(t, old)
				if err != nil || !made.Encrypted {
					t.Fatalf("expected encrypted snapshot: %+v %v", made, err)
				}
				snapBytes, err := os.ReadFile(filepath.Join(old.backupsDir(old.configSnapshot()), made.Name))
				if err != nil {
					t.Fatal(err)
				}
				stopApp(t, old)

				dir := t.TempDir()
				url, sha := servePackage(t, pkgBytes)
				catDir, rootPath, _ := signedCatalogDir(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
					{ID: id, Version: "1.0.0", Tier: "T1", Summary: "cat",
						Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: url, SHA256: sha, Size: int64(len(pkgBytes))}}}}})
				cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
				cfg.Plugins.PlatformRoot, cfg.Plugins.CatalogDir, cfg.Plugins.Autoload = rootPath, catDir, "T0"
				t.Chdir(dir)
				a := New(cfg)
				a.pkgFetch = loopbackFetcher()
				if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
					t.Fatalf("rig: a blank machine must be a first boot: %v %v", choice, err)
				}
				startFirstbootDashboardForTest(t, a)
				if _, err := a.continuity.NewMachineKeys(escrowFile, []byte(newMachinePass)); err != nil {
					t.Fatal(err)
				}
				if err := a.continuity.NewMachineUpload(made.Name, "", bytes.NewReader(snapBytes)); err != nil {
					t.Fatal(err)
				}

				a.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
					if filepath.Base(p) == failMember {
						return nil, &os.PathError{Op: "read", Path: p, Err: ioErr}
					}
					return os.ReadFile(p)
				})
				done, err := a.continuity.NewMachineRestore(t.Context(), made.Name, nil)
				if err != nil {
					t.Fatalf("NewMachineRestore: %v", err)
				}
				if done.Portable == nil || done.Portable.ReadErrors[failMember] == "" {
					t.Fatalf("interactive restore did not surface unreadable %s: %+v", failMember, done.Portable)
				}
				if len(done.Portable.SettingsApplied) != 0 || len(done.Portable.Plugins) != 0 {
					t.Fatalf("partial restore applied carried members on read error: %+v", done.Portable)
				}
				if a.configSnapshot().Prompt.RecentTurns == 9 || a.configSnapshot().Timezone == "Europe/Lisbon" {
					t.Fatalf("settings took effect despite %s read error", failMember)
				}
				slot := filepath.Join(dir, "plugins", id)
				if slotHoldsPackage(slot) {
					t.Fatalf("plugin installed despite %s read error", failMember)
				}
				for _, n := range []string{continuity.SnapshotSettings, continuity.SnapshotPlugins} {
					if !fileExists(filepath.Join(dir, "restore-carried", n)) {
						t.Fatalf("pending %s was cleared despite %s read error", n, failMember)
					}
				}
				stopApp(t, a)

				b := New(cfg)
				b.pkgFetch = loopbackFetcher()
				defer stopApp(t, b)
				if err := b.StartEmbedded(); err != nil {
					t.Fatalf("recovery restart: %v", err)
				}
				waitUntil(t, func() bool {
					page, perr := b.store.Notices(t.Context(), 50)
					if perr != nil {
						return false
					}
					for _, row := range page.Rows {
						if strings.HasPrefix(row.ID, "restore_carried_") && !strings.HasPrefix(row.ID, "restore_carried_read_err_") {
							return true
						}
					}
					return false
				}, "recovery start to apply carried members")
				if b.configSnapshot().Prompt.RecentTurns != 9 || b.configSnapshot().Timezone != "Europe/Lisbon" {
					t.Fatalf("recovered settings not applied: recent_turns=%d tz=%q", b.configSnapshot().Prompt.RecentTurns, b.configSnapshot().Timezone)
				}
				if !slotHoldsPackage(slot) {
					t.Fatal("recovered plugin was not installed")
				}
				if rem, rerr := b.continuity.PendingCarried(continuitySettingsOf(b.configSnapshot())); rerr != nil || rem != nil {
					t.Fatalf("pending carried not cleared after recovery: rem=%q err=%v", rem, rerr)
				}
			})
		}
	})

	t.Run("restart_put_back_carried_at_start", func(t *testing.T) {
		for _, failMember := range []string{continuity.SnapshotPlugins, continuity.SnapshotSettings} {
			t.Run("fail_"+failMember, func(t *testing.T) {
				dir := catalogInstallDir(t)
				pkgBytes, err := os.ReadFile(buildResponderVer(t, dir, id, "1.0.0", ""))
				if err != nil {
					t.Fatal(err)
				}
				var fetches atomic.Int64
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fetches.Add(1)
					_, _ = w.Write(pkgBytes)
				}))
				defer srv.Close()
				_, sha := servePackage(t, pkgBytes)
				hexSum := strings.TrimPrefix(sha, "sha256:")
				t.Chdir(dir)
				app := startCatalogApp(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
					{ID: id, Version: "1.0.0", Tier: "T1", Summary: "cat",
						Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: srv.URL + "/pkg.aiiospkg", SHA256: sha, Size: int64(len(pkgBytes))}}}}})
				app.pkgFetch = loopbackFetcher()

				cdir := filepath.Join(filepath.Dir(app.configSnapshot().Identity.LedgerPath), "restore-carried")
				if err := os.MkdirAll(cdir, 0o700); err != nil {
					t.Fatal(err)
				}
				sRaw, _ := json.Marshal(portableSettingsDoc{Carried: map[string]json.RawMessage{"prompt.recent_turns": json.RawMessage(`9`)}})
				pRaw, _ := json.Marshal(portablePluginsDoc{Plugins: []portablePlugin{{ID: id, Version: "1.0.0", Tier: "T1", SHA256: hexSum}}})
				if err := os.WriteFile(filepath.Join(cdir, continuity.SnapshotSettings), sRaw, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(cdir, continuity.SnapshotPlugins), pRaw, 0o600); err != nil {
					t.Fatal(err)
				}

				app.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
					if filepath.Base(p) == failMember {
						return nil, &os.PathError{Op: "read", Path: p, Err: ioErr}
					}
					return os.ReadFile(p)
				})
				app.putBackCarriedAtStart(t.Context())
				if app.configSnapshot().Prompt.RecentTurns == 9 {
					t.Fatalf("restart path applied settings despite %s read error", failMember)
				}
				if fetches.Load() != 0 || slotHoldsPackage(filepath.Join(dir, "plugins", id)) {
					t.Fatalf("restart path attempted plugin install despite %s read error (fetches=%d)", failMember, fetches.Load())
				}
				for _, n := range []string{continuity.SnapshotSettings, continuity.SnapshotPlugins} {
					if !fileExists(filepath.Join(cdir, n)) {
						t.Fatalf("restart path cleared %s despite %s read error", n, failMember)
					}
				}
				page, err := app.store.Notices(t.Context(), 50)
				if err != nil {
					t.Fatal(err)
				}
				foundErrNotice := false
				for _, row := range page.Rows {
					if strings.HasPrefix(row.ID, "restore_carried_read_err_") && strings.Contains(row.Content, failMember) {
						foundErrNotice = true
					}
				}
				if !foundErrNotice {
					t.Fatalf("restart path did not notify operator naming %s; notices=%+v", failMember, page.Rows)
				}

				app.continuity.SetReadCarriedFileForTest(nil)
				app.putBackCarriedAtStart(t.Context())
				if app.configSnapshot().Prompt.RecentTurns != 9 {
					t.Fatalf("recovered settings not applied: got %d, want 9", app.configSnapshot().Prompt.RecentTurns)
				}
				if fetches.Load() != 1 || !slotHoldsPackage(filepath.Join(dir, "plugins", id)) {
					t.Fatalf("recovered plugin not installed once: fetches=%d", fetches.Load())
				}
				if rem, rerr := app.continuity.PendingCarried(continuitySettingsOf(app.configSnapshot())); rerr != nil || rem != nil {
					t.Fatalf("pending carried not cleared: rem=%q err=%v", rem, rerr)
				}
				app.putBackCarriedAtStart(t.Context())
				if fetches.Load() != 1 {
					t.Fatalf("second recovery run re-fetched plugin: fetches=%d", fetches.Load())
				}
			})
		}
	})
}

func TestPortableMembersBindsActivePluginAndAssetArchiveDigestsIgnoringGuessedPath(t *testing.T) {
	const (
		pluginID = "org.example.customplug"
		assetID  = "org.example.customasset"
	)
	r := newRestoreRig(t)
	builtPlugin := buildResponderVer(t, r.dir, pluginID, "1.2.0", "")
	builtAsset := writeAssetPkg(t, r.dir, assetID, map[string][]byte{"prompts/hi.md": []byte("# hi\n")})

	pluginSlot := filepath.Join(r.dir, "plugins", "arbitrary-plug-slot", "one.aiiospkg")
	assetSlot := filepath.Join(r.dir, "plugins", "arbitrary-asset-slot", "two.aiiospkg")
	for _, cp := range [][2]string{{builtPlugin, pluginSlot}, {builtAsset, assetSlot}} {
		if err := os.MkdirAll(filepath.Dir(cp[1]), 0o755); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(cp[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cp[1], raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wantPluginSHA, err := fileSHA256(pluginSlot)
	if err != nil {
		t.Fatal(err)
	}
	wantAssetSHA, err := fileSHA256(assetSlot)
	if err != nil {
		t.Fatal(err)
	}

	r.cfg.Plugins.Autoload = "T0"
	t.Chdir(r.dir)
	a := r.boot(t)
	defer stopApp(t, a)
	waitUntil(t, func() bool {
		rel := a.installedReleases()
		_, okP := rel[pluginID]
		_, okA := rel[assetID]
		return okP && okA
	}, "arbitrary-slot plugin and asset to be active")
	if _, err := a.applyConfigChange(map[string]any{"prompt.recent_turns": 8}); err != nil {
		t.Fatalf("rig settings: %v", err)
	}

	checkMembers := func(label string) {
		t.Helper()
		members, err := a.portableMembers()
		if err != nil {
			t.Fatalf("%s: portableMembers failed: %v", label, err)
		}
		if len(members[continuity.SnapshotSettings]) == 0 {
			t.Fatalf("%s: settings.json omitted", label)
		}
		var sDoc portableSettingsDoc
		if err := json.Unmarshal(members[continuity.SnapshotSettings], &sDoc); err != nil {
			t.Fatalf("%s: bad settings.json: %v", label, err)
		}
		if string(sDoc.Carried["prompt.recent_turns"]) != "8" {
			t.Fatalf("%s: settings.json lost prompt.recent_turns: %s", label, string(members[continuity.SnapshotSettings]))
		}
		var pDoc portablePluginsDoc
		if err := json.Unmarshal(members[continuity.SnapshotPlugins], &pDoc); err != nil {
			t.Fatalf("%s: bad plugins.json: %v", label, err)
		}
		got := map[string]portablePlugin{}
		for _, p := range pDoc.Plugins {
			got[p.ID] = p
		}
		if got[pluginID].SHA256 != wantPluginSHA {
			t.Fatalf("%s: plugin %s sha=%q, want %q", label, pluginID, got[pluginID].SHA256, wantPluginSHA)
		}
		if got[assetID].SHA256 != wantAssetSHA {
			t.Fatalf("%s: asset %s sha=%q, want %q", label, assetID, got[assetID].SHA256, wantAssetSHA)
		}
	}

	checkMembers("guessed_paths_absent")

	for _, decoy := range []string{
		filepath.Join(r.dir, "plugins", pluginID, pluginID+"-1.2.0.aiiospkg"),
		filepath.Join(r.dir, "plugins", assetID, assetID+"-0.1.0.aiiospkg"),
	} {
		if err := os.MkdirAll(filepath.Dir(decoy), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(decoy, []byte("DECOY-BYTES-NOT-THE-ACTIVE-RELEASE"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	checkMembers("decoy_bytes_at_guessed_paths")
}

func TestApplyPortableStopsOnPluginsDecodeErrorWithZeroInstallAttempts(t *testing.T) {
	const id = "org.example.cat"
	dir := catalogInstallDir(t)
	pkgBytes, err := os.ReadFile(buildResponderVer(t, dir, id, "1.0.0", ""))
	if err != nil {
		t.Fatal(err)
	}
	var fetches atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		_, _ = w.Write(pkgBytes)
	}))
	defer srv.Close()
	_, sha := servePackage(t, pkgBytes)
	hexSum := strings.TrimPrefix(sha, "sha256:")
	t.Chdir(dir)
	app := startCatalogApp(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: id, Version: "1.0.0", Tier: "T1", Summary: "cat",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: srv.URL + "/pkg.aiiospkg", SHA256: sha, Size: int64(len(pkgBytes))}}}}})
	app.pkgFetch = loopbackFetcher()
	slot := filepath.Join(dir, "plugins", id)

	malformed := fmt.Sprintf(`{"plugins":[{"id":%q,"version":"1.0.0","sha256":%q,"tier":123}]}`, id, hexSum)
	out := app.applyPortable(t.Context(), map[string][]byte{continuity.SnapshotPlugins: []byte(malformed)})
	if len(out.Plugins) != 1 || out.Plugins[0].ID != continuity.SnapshotPlugins || out.Plugins[0].Outcome != "not_restored" {
		t.Fatalf("expected sole decode refusal, got %+v", out.Plugins)
	}
	if fetches.Load() != 0 || slotHoldsPackage(slot) {
		t.Fatalf("decode error still attempted catalog install: fetches=%d slot=%v", fetches.Load(), slotHoldsPackage(slot))
	}

	valid := fmt.Sprintf(`{"plugins":[{"id":%q,"version":"1.0.0","tier":"T1","sha256":%q}]}`, id, hexSum)
	outOK := app.applyPortable(t.Context(), map[string][]byte{continuity.SnapshotPlugins: []byte(valid)})
	if len(outOK.Plugins) != 1 || outOK.Plugins[0].ID != id || outOK.Plugins[0].Outcome != "installed" || !slotHoldsPackage(slot) {
		t.Fatalf("valid manifest did not restore recorded release: %+v", outOK.Plugins)
	}
}

func TestPortableRestoreReportsUnknownCarriedSettingWithoutValue(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"prompt":{"recent_turns":4}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	const secretVal = "FUTURE-NEWER-WRITER-VALUE-991"
	raw, _ := json.Marshal(portableSettingsDoc{
		Carried: map[string]json.RawMessage{
			"prompt.recent_turns":   json.RawMessage(`9`),
			"cognition.future_knob": json.RawMessage(`"` + secretVal + `"`),
		},
	})
	out := a.applyPortable(t.Context(), map[string][]byte{continuity.SnapshotSettings: raw})
	if !slices.Equal(out.SettingsApplied, []string{"prompt.recent_turns"}) {
		t.Fatalf("recognized setting not applied: applied=%v refused=%v", out.SettingsApplied, out.SettingsRefused)
	}
	if a.configSnapshot().Prompt.RecentTurns != 9 {
		t.Fatalf("recognized setting not in live config: %d", a.configSnapshot().Prompt.RecentTurns)
	}
	if len(out.SettingsRefused) != 1 || out.SettingsRefused["cognition.future_knob"] == "" {
		t.Fatalf("unknown key not listed once in SettingsRefused: %+v", out.SettingsRefused)
	}
	if strings.Contains(out.SettingsRefused["cognition.future_knob"], secretVal) {
		t.Fatalf("unknown key reason leaked its value: %q", out.SettingsRefused["cognition.future_knob"])
	}
	disk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), "future_knob") || strings.Contains(string(disk), secretVal) {
		t.Fatalf("unknown key or value leaked into destination config: %s", string(disk))
	}
}

func TestExistingMachineBackupsRestorePreservesSettingsAcrossPutBack(t *testing.T) {
	const (
		origID  = "org.example.kept"
		staleID = "org.example.stale"
	)
	ioErr := errors.New("input/output error")

	r := newRestoreRig(t)
	origPkgPath := buildResponderVer(t, r.dir, origID, "1.0.0", "")
	installPluginDir(t, r.dir, origID, origPkgPath)

	staleBuildDir := t.TempDir()
	stalePkgBytes, err := os.ReadFile(buildResponderVer(t, staleBuildDir, staleID, "1.0.0", ""))
	if err != nil {
		t.Fatal(err)
	}
	var staleFetches atomic.Int64
	staleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		staleFetches.Add(1)
		_, _ = w.Write(stalePkgBytes)
	}))
	defer staleSrv.Close()
	_, staleSHA := servePackage(t, stalePkgBytes)
	staleHexSHA := strings.TrimPrefix(staleSHA, "sha256:")
	catDir, rootPath, _ := signedCatalogDir(t, t.TempDir(), plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: staleID, Version: "1.0.0", Tier: "T1", Summary: "stale",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: staleSrv.URL + "/stale.aiiospkg", SHA256: staleSHA, Size: int64(len(stalePkgBytes))}}}}})
	r.cfg.Plugins.PlatformRoot, r.cfg.Plugins.CatalogDir, r.cfg.Plugins.Autoload = rootPath, catDir, "T0"
	t.Chdir(r.dir)

	a := r.boot(t)
	waitUntil(t, func() bool { _, ok := a.installedReleases()[origID]; return ok }, "original plugin active")
	if _, err := a.applyConfigChange(map[string]any{"timezone": "Europe/Lisbon", "prompt.recent_turns": 6}); err != nil {
		t.Fatalf("set snapshot-time settings: %v", err)
	}
	escrowFile, _, err := continuityDoor(a).EscrowCreate([]byte(newMachinePass))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := continuityDoor(a).EscrowCheck(escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	made, err := askedSnapshot(t, a)
	if err != nil || !made.Encrypted {
		t.Fatalf("expected encrypted snapshot: %+v %v", made, err)
	}
	snapMembers, err := a.portableMembers()
	if err != nil || !strings.Contains(string(snapMembers[continuity.SnapshotSettings]), "Europe/Lisbon") {
		t.Fatalf("rig: snapshot did not carry snapshot-time settings: err=%v raw=%s", err, string(snapMembers[continuity.SnapshotSettings]))
	}
	if _, err := a.applyConfigChange(map[string]any{"timezone": "Asia/Tokyo", "prompt.recent_turns": 4}); err != nil {
		t.Fatalf("set current settings: %v", err)
	}
	snapPath := filepath.Join(a.backupsDir(a.configSnapshot()), made.Name)
	origSnapBytes, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	savedCfg := a.configSnapshot()
	savedCfg.Plugins.PlatformRoot, savedCfg.Plugins.CatalogDir, savedCfg.Plugins.Autoload = rootPath, catDir, "T0"
	r.cfg = &savedCfg
	stopApp(t, a)

	cdir := filepath.Join(filepath.Dir(r.ledgerPath), "restore-carried")
	if err := os.MkdirAll(cdir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleSettingsRaw, _ := json.Marshal(portableSettingsDoc{Carried: map[string]json.RawMessage{
		"timezone":            json.RawMessage(`"Pacific/Auckland"`),
		"prompt.recent_turns": json.RawMessage(`11`),
	}})
	stalePluginsRaw, _ := json.Marshal(portablePluginsDoc{Plugins: []portablePlugin{
		{ID: staleID, Version: "1.0.0", Tier: "T1", SHA256: staleHexSHA},
	}})
	if err := os.WriteFile(filepath.Join(cdir, continuity.SnapshotSettings), staleSettingsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cdir, continuity.SnapshotPlugins), stalePluginsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	staleSlot := filepath.Join(r.dir, "plugins", staleID)

	countNotices := func(app *App, wantErr bool) int {
		page, perr := app.store.Notices(t.Context(), 200)
		if perr != nil {
			t.Fatal(perr)
		}
		n := 0
		for _, row := range page.Rows {
			isErr := strings.HasPrefix(row.ID, "restore_carried_read_err_")
			isOK := strings.HasPrefix(row.ID, "restore_carried_") && !isErr
			if (wantErr && isErr) || (!wantErr && isOK) {
				n++
			}
		}
		return n
	}
	transientFault := func(p string) ([]byte, error) {
		if filepath.Base(p) == continuity.SnapshotSettings {
			return nil, &os.PathError{Op: "read", Path: p, Err: ioErr}
		}
		return os.ReadFile(p)
	}

	w0 := New(r.cfg)
	w0.pkgFetch = loopbackFetcher()
	w0.continuity.SetReadCarriedFileForTest(transientFault)
	if err := w0.StartEmbedded(); err != nil {
		t.Fatalf("boot w0: %v", err)
	}
	waitUntil(t, func() bool { return countNotices(w0, true) == 1 }, "w0 transient read error notice")
	if err := askRestore(t, w0, continuity.SourceSnapshot, made.Name); err != nil {
		t.Fatalf("request ordinary restore (to be withdrawn): %v", err)
	}
	stopApp(t, w0)

	if err := os.WriteFile(snapPath, []byte("corrupted-snapshot-bytes-for-withdraw"), 0o600); err != nil {
		t.Fatal(err)
	}
	w1 := New(r.cfg)
	w1.pkgFetch = loopbackFetcher()
	w1.continuity.SetReadCarriedFileForTest(transientFault)
	if err := w1.StartEmbedded(); err != nil {
		t.Fatalf("boot w1 (withdrawn restore): %v", err)
	}
	waitUntil(t, func() bool { return countNotices(w1, true) == 2 }, "w1 transient read error notice")
	v1 := continuityDoor(w1).View()
	if v1.RestoreFailed == "" || v1.Restored != "" {
		t.Fatalf("expected withdrawn ordinary restore, got view=%+v", v1)
	}
	w1.continuity.SetReadCarriedFileForTest(nil)
	keptPending, kerr := w1.continuity.PendingCarried(continuitySettingsOf(w1.configSnapshot()))
	if kerr != nil || !bytes.Equal(keptPending[continuity.SnapshotSettings], staleSettingsRaw) || !bytes.Equal(keptPending[continuity.SnapshotPlugins], stalePluginsRaw) {
		t.Fatalf("withdrawn ordinary restore did not preserve pending carried members: err=%v got=%q", kerr, keptPending)
	}
	if w1.configSnapshot().Timezone != "Asia/Tokyo" || w1.configSnapshot().Prompt.RecentTurns != 4 || staleFetches.Load() != 0 || slotHoldsPackage(staleSlot) || countNotices(w1, false) != 0 {
		t.Fatalf("withdrawn restore changed settings or installed stale plugin: tz=%q turns=%d fetches=%d", w1.configSnapshot().Timezone, w1.configSnapshot().Prompt.RecentTurns, staleFetches.Load())
	}

	if err := os.WriteFile(snapPath, origSnapBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := askRestore(t, w1, continuity.SourceSnapshot, made.Name); err != nil {
		t.Fatalf("request real existing-machine restore: %v", err)
	}
	stopApp(t, w1)
	for _, n := range []string{continuity.SnapshotSettings, continuity.SnapshotPlugins} {
		if !fileExists(filepath.Join(cdir, n)) {
			t.Fatalf("rig: stale pending %s missing before committed ordinary restore", n)
		}
	}

	assertUnchanged := func(label string, app *App) {
		t.Helper()
		waitUntil(t, func() bool { _, ok := app.installedReleases()[origID]; return ok }, label+" original plugin active")
		if pending, perr := app.continuity.PendingCarried(continuitySettingsOf(app.configSnapshot())); perr != nil || pending != nil {
			t.Fatalf("%s: restore-carried still pending: pending=%q err=%v", label, pending, perr)
		}
		for _, n := range []string{continuity.SnapshotSettings, continuity.SnapshotPlugins} {
			if fileExists(filepath.Join(cdir, n)) {
				t.Fatalf("%s: stale pending file %s survived on disk", label, n)
			}
		}
		app.putBackCarriedAtStart(t.Context())
		cfg := app.configSnapshot()
		if cfg.Timezone != "Asia/Tokyo" || cfg.Prompt.RecentTurns != 4 {
			t.Fatalf("%s: settings changed to tz=%q recent_turns=%d; want Asia/Tokyo and 4", label, cfg.Timezone, cfg.Prompt.RecentTurns)
		}
		if staleFetches.Load() != 0 || slotHoldsPackage(staleSlot) {
			t.Fatalf("%s: stale pending plugin fetched or installed: fetches=%d slot=%v", label, staleFetches.Load(), slotHoldsPackage(staleSlot))
		}
		if _, staleActive := app.installedReleases()[staleID]; staleActive {
			t.Fatalf("%s: stale plugin became active", label)
		}
		if n := countNotices(app, false); n != 0 {
			t.Fatalf("%s: unexpected restore_carried success notice count=%d", label, n)
		}
	}

	restored := New(r.cfg)
	restored.pkgFetch = loopbackFetcher()
	if err := restored.StartEmbedded(); err != nil {
		t.Fatalf("boot restored: %v", err)
	}
	vRestored := continuityDoor(restored).View()
	if vRestored.Restored == "" || vRestored.RestoreFailed != "" {
		t.Fatalf("expected committed ordinary restore, got view=%+v", vRestored)
	}
	assertUnchanged("committed_ordinary_restore", restored)
	stopApp(t, restored)

	nextBoot := New(r.cfg)
	nextBoot.pkgFetch = loopbackFetcher()
	if err := nextBoot.StartEmbedded(); err != nil {
		t.Fatalf("boot nextBoot: %v", err)
	}
	assertUnchanged("next_boot_after_ordinary_restore", nextBoot)
	sets := continuityDoor(nextBoot).View().SetAside
	if len(sets) == 0 {
		t.Fatal("rig: no set-aside directory created")
	}
	chosenSet := sets[0].Name
	if err := askRestore(t, nextBoot, continuity.SourceSetAside, chosenSet); err != nil {
		t.Fatalf("request Put back: %v", err)
	}
	stopApp(t, nextBoot)

	if err := os.MkdirAll(cdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cdir, continuity.SnapshotSettings), staleSettingsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cdir, continuity.SnapshotPlugins), stalePluginsRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{continuity.SnapshotSettings, continuity.SnapshotPlugins} {
		if !fileExists(filepath.Join(cdir, n)) {
			t.Fatalf("rig: stale pending %s missing before Put back", n)
		}
	}

	func() {
		back := New(r.cfg)
		back.pkgFetch = loopbackFetcher()
		defer stopApp(t, back)
		if err := back.StartEmbedded(); err != nil {
			t.Fatalf("boot after Put back: %v", err)
		}
		vBack := continuityDoor(back).View()
		if vBack.RestoreFailed != "" || vBack.Restored == "" {
			t.Fatalf("expected committed Put back, got view=%+v", vBack)
		}
		lastRestore, ok, lerr := back.store.LastRestore()
		if lerr != nil || !ok || lastRestore.Source != continuity.SourceSetAside {
			t.Fatalf("Put back did not record set-aside restore in store: ok=%v err=%v last=%+v", ok, lerr, lastRestore)
		}
		foundPutBack := false
		for _, s := range vBack.SetAside {
			if s.Name == chosenSet && s.PutBackAt != "" {
				foundPutBack = true
				break
			}
		}
		if !foundPutBack {
			t.Fatalf("selected set-aside %q did not acquire PutBackAt after Put back: %+v", chosenSet, vBack.SetAside)
		}
		assertUnchanged("after_put_back", back)
	}()

	afterBack := New(r.cfg)
	afterBack.pkgFetch = loopbackFetcher()
	defer stopApp(t, afterBack)
	if err := afterBack.StartEmbedded(); err != nil {
		t.Fatalf("boot subsequent restart after Put back: %v", err)
	}
	vAfter := continuityDoor(afterBack).View()
	foundAfter := false
	for _, s := range vAfter.SetAside {
		if s.Name == chosenSet && s.PutBackAt != "" {
			foundAfter = true
			break
		}
	}
	if !foundAfter {
		t.Fatalf("selected set-aside %q lost PutBackAt across subsequent restart: %+v", chosenSet, vAfter.SetAside)
	}
	assertUnchanged("subsequent_restart_after_put_back", afterBack)
}

func TestInterruptedFreshMachineRestoreRetriesOwnCarriedSetAfterTransientReadError(t *testing.T) {
	const id = "org.example.cat"
	ioErr := errors.New("input/output error")

	r := newRestoreRig(t)
	pkgPath := buildResponderVer(t, r.dir, id, "1.0.0", "")
	pkgBytes, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	installPluginDir(t, r.dir, id, pkgPath)
	r.cfg.Plugins.Autoload = "T0"
	t.Chdir(r.dir)
	old := r.boot(t)
	waitUntil(t, func() bool { _, ok := old.installedReleases()[id]; return ok }, "old machine plugin active")
	if _, err := old.applyConfigChange(map[string]any{"prompt.recent_turns": 9, "timezone": "Europe/Lisbon"}); err != nil {
		t.Fatalf("rig settings: %v", err)
	}
	escrowFile, _, err := continuityDoor(old).EscrowCreate([]byte(newMachinePass))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := continuityDoor(old).EscrowCheck(escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	made, err := askedSnapshot(t, old)
	if err != nil || !made.Encrypted {
		t.Fatalf("expected encrypted snapshot: %+v %v", made, err)
	}
	snapBytes, err := os.ReadFile(filepath.Join(old.backupsDir(old.configSnapshot()), made.Name))
	if err != nil {
		t.Fatal(err)
	}
	stopApp(t, old)

	dir := t.TempDir()
	var fetches atomic.Int64
	pkgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fetches.Add(1)
		_, _ = w.Write(pkgBytes)
	}))
	defer pkgSrv.Close()
	_, sha := servePackage(t, pkgBytes)
	wantHex := strings.TrimPrefix(sha, "sha256:")
	catDir, rootPath, _ := signedCatalogDir(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: id, Version: "1.0.0", Tier: "T1", Summary: "cat",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: pkgSrv.URL + "/cat.aiiospkg", SHA256: sha, Size: int64(len(pkgBytes))}}}}})
	cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
	cfg.Plugins.PlatformRoot, cfg.Plugins.CatalogDir, cfg.Plugins.Autoload = rootPath, catDir, "T0"
	t.Chdir(dir)

	a := New(cfg)
	a.pkgFetch = loopbackFetcher()
	if choice, err := a.chooseBoot(); err != nil || choice != bootFirstboot {
		t.Fatalf("rig: blank machine must be first boot: %v %v", choice, err)
	}
	if _, err := a.continuity.NewMachineKeys(escrowFile, []byte(newMachinePass)); err != nil {
		t.Fatal(err)
	}
	if err := a.continuity.NewMachineUpload(made.Name, "", bytes.NewReader(snapBytes)); err != nil {
		t.Fatal(err)
	}
	a.continuity.RestoreStep = func(s string) {
		if s == "moved" {
			panic(errRestoreKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != errRestoreKilled {
				panic(v)
			}
		}()
		_, _ = a.continuity.NewMachineRestore(t.Context(), made.Name, nil)
		t.Fatal("rig: restore was not interrupted after its moves")
	}()
	stopApp(t, a)

	if !fileExists(filepath.Join(dir, continuity.RestoreJournalName)) {
		t.Fatal("rig: interrupted fresh-machine restore did not leave journal")
	}
	if fileExists(filepath.Join(dir, "restore-carried", continuity.SnapshotSettings)) {
		t.Fatal("uncommitted restore published carried set before finishRestore")
	}

	b := New(cfg)
	b.pkgFetch = loopbackFetcher()
	b.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
		if filepath.Base(p) == continuity.SnapshotSettings {
			return nil, &os.PathError{Op: "read", Path: p, Err: ioErr}
		}
		return os.ReadFile(p)
	})
	if err := b.StartEmbedded(); err != nil {
		t.Fatalf("first restart rolling forward interrupted fresh-machine restore: %v", err)
	}
	waitUntil(t, func() bool {
		page, perr := b.store.Notices(t.Context(), 50)
		if perr != nil {
			return false
		}
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_read_err_") && strings.Contains(row.Content, continuity.SnapshotSettings) {
				return true
			}
		}
		return false
	}, "transient read error notice on rolled-forward fresh-machine restore")
	if fileExists(filepath.Join(dir, continuity.RestoreJournalName)) {
		t.Fatal("interrupted fresh-machine journal was not finished")
	}
	slot := filepath.Join(dir, "plugins", id)
	if b.configSnapshot().Prompt.RecentTurns == 9 || b.configSnapshot().Timezone == "Europe/Lisbon" {
		t.Fatalf("settings applied despite transient read error: %+v", b.configSnapshot())
	}
	if fetches.Load() != 0 || slotHoldsPackage(slot) {
		t.Fatalf("plugin installed despite transient read error: fetches=%d", fetches.Load())
	}
	for _, n := range []string{continuity.SnapshotSettings, continuity.SnapshotPlugins} {
		if !fileExists(filepath.Join(dir, "restore-carried", n)) {
			t.Fatalf("pending %s was cleared despite transient read error", n)
		}
	}
	stopApp(t, b)

	c := New(cfg)
	c.pkgFetch = loopbackFetcher()
	defer stopApp(t, c)
	if err := c.StartEmbedded(); err != nil {
		t.Fatalf("second restart retrying carried set: %v", err)
	}
	waitUntil(t, func() bool {
		page, perr := c.store.Notices(t.Context(), 50)
		if perr != nil {
			return false
		}
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") && !strings.HasPrefix(row.ID, "restore_carried_read_err_") {
				return true
			}
		}
		return false
	}, "second restart to apply retried carried set")
	if c.configSnapshot().Prompt.RecentTurns != 9 || c.configSnapshot().Timezone != "Europe/Lisbon" {
		t.Fatalf("retried settings not applied: turns=%d tz=%q", c.configSnapshot().Prompt.RecentTurns, c.configSnapshot().Timezone)
	}
	pkg := filepath.Join(slot, id+"-1.0.0.aiiospkg")
	if got, gerr := fileSHA256(pkg); gerr != nil || got != wantHex || fetches.Load() != 1 {
		t.Fatalf("retried plugin not installed with recorded digest: got=%q err=%v want=%q fetches=%d", got, gerr, wantHex, fetches.Load())
	}
	if rem, rerr := c.continuity.PendingCarried(continuitySettingsOf(c.configSnapshot())); rerr != nil || rem != nil {
		t.Fatalf("pending carried not cleared after retry: rem=%q err=%v", rem, rerr)
	}
}

func TestPutBackCarriedAtStartStaysWithRunningIdentityAcrossStagedReload(t *testing.T) {
	countCarriedNotices := func(t *testing.T, a *App) int {
		t.Helper()
		page, err := a.store.Notices(t.Context(), 50)
		if err != nil {
			t.Fatalf("read notices: %v", err)
		}
		n := 0
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") && !strings.HasPrefix(row.ID, "restore_carried_read_err_") {
				n++
			}
		}
		return n
	}

	seedCarried := func(t *testing.T, ledgerPath string, turns int, tz string) (string, []byte) {
		t.Helper()
		cdir := filepath.Join(filepath.Dir(ledgerPath), "restore-carried")
		if err := os.MkdirAll(cdir, 0o700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(portableSettingsDoc{Carried: map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(fmt.Sprintf("%d", turns)),
			"timezone":            json.RawMessage(fmt.Sprintf("%q", tz)),
		}})
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(cdir, continuity.SnapshotSettings)
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return dst, raw
	}

	bootAndSyncInitialPutBack := func(t *testing.T, a *App) {
		t.Helper()
		done := make(chan struct{})
		var once sync.Once
		a.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
			data, err := os.ReadFile(p)
			if filepath.Base(p) == continuity.SnapshotPlugins {
				once.Do(func() { close(done) })
			}
			return data, err
		})
		if err := startLiveForTest(a); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("initial boot putBackCarriedAtStart did not complete within 10s")
		}
		a.continuity.SetReadCarriedFileForTest(nil)
		if n := countCarriedNotices(t, a); n != 0 {
			t.Fatalf("unexpected carried notices after empty boot: got %d, want 0", n)
		}
	}

	t.Run("reload_before_read", func(t *testing.T) {
		dirA, dirB := t.TempDir(), t.TempDir()
		keyA, ledgerA, dbA := birthFixture(t, dirA, "Aster")
		keyB, ledgerB, dbB := birthFixture(t, dirB, "Bryn")
		a := newBareApp(t, safebootConfig(t, dirA, "Aster", keyA, ledgerA, dbA))
		defer stopApp(t, a)
		bootAndSyncInitialPutBack(t, a)

		pathA, _ := seedCarried(t, ledgerA, 9, "Europe/Lisbon")
		pathB, rawB := seedCarried(t, ledgerB, 11, "America/Denver")

		staged := a.configSnapshot()
		staged.Identity = IdentityConfig{KeyPath: keyB, LedgerPath: ledgerB, DBPath: dbB}
		if _, err := saveConfig(&staged); err != nil {
			t.Fatal(err)
		}
		a.reloadConfig()
		if got := a.configSnapshot().Identity.LedgerPath; got != ledgerB {
			t.Fatalf("fixture did not publish next-boot ledger B: got %q, want %q", got, ledgerB)
		}

		a.putBackCarriedAtStart(t.Context())

		got := a.configSnapshot()
		if got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("running identity settings mismatch: got recent_turns=%d tz=%q, want 9 Europe/Lisbon", got.Prompt.RecentTurns, got.Timezone)
		}
		cfgA := continuitySettingsOf(a.activeConfig(a.configSnapshot()))
		if fileExists(pathA) {
			t.Fatalf("running identity carried file %s was not cleared", pathA)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("running identity carried set still pending: rem=%q err=%v", remA, err)
		}
		cfgB := continuity.Settings{Identity: continuity.Identity{KeyPath: keyB, LedgerPath: ledgerB, DBPath: dbB}}
		if !fileExists(pathB) {
			t.Fatalf("next-boot directory carried file %s was cleared", pathB)
		}
		remB, err := a.continuity.PendingCarried(cfgB)
		if err != nil || !bytes.Equal(remB[continuity.SnapshotSettings], rawB) {
			t.Fatalf("next-boot directory carried set altered: rem=%q err=%v want=%q", remB, err, rawB)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("restore_carried notice count = %d, want 1", n)
		}

		a.putBackCarriedAtStart(t.Context())
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("second put-back emitted another notice: count = %d, want 1", n)
		}
		if remB2, err := a.continuity.PendingCarried(cfgB); err != nil || !bytes.Equal(remB2[continuity.SnapshotSettings], rawB) {
			t.Fatalf("second put-back altered next-boot carried set: rem=%q err=%v", remB2, err)
		}
	})

	t.Run("reload_between_read_and_clear", func(t *testing.T) {
		dirA, dirB := t.TempDir(), t.TempDir()
		keyA, ledgerA, dbA := birthFixture(t, dirA, "Aster")
		keyB, ledgerB, dbB := birthFixture(t, dirB, "Bryn")
		a := newBareApp(t, safebootConfig(t, dirA, "Aster", keyA, ledgerA, dbA))
		defer stopApp(t, a)
		bootAndSyncInitialPutBack(t, a)

		pathA, _ := seedCarried(t, ledgerA, 9, "Europe/Lisbon")
		pathB, rawB := seedCarried(t, ledgerB, 11, "America/Denver")

		var reloadOnce sync.Once
		var reloadErr error
		var reloadedPath string
		a.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
			data, err := os.ReadFile(p)
			if err == nil && filepath.Base(p) == continuity.SnapshotSettings {
				reloadOnce.Do(func() {
					staged := a.configSnapshot()
					staged.Identity = IdentityConfig{KeyPath: keyB, LedgerPath: ledgerB, DBPath: dbB}
					if _, serr := saveConfig(&staged); serr != nil {
						reloadErr = serr
						return
					}
					a.reloadConfig()
					reloadedPath = a.configSnapshot().Identity.LedgerPath
				})
			}
			return data, err
		})
		defer a.continuity.SetReadCarriedFileForTest(nil)

		a.putBackCarriedAtStart(t.Context())

		if reloadErr != nil {
			t.Fatalf("in-flight reload failed: %v", reloadErr)
		}
		if reloadedPath != ledgerB {
			t.Fatalf("in-flight reload did not publish next-boot ledger B: got %q, want %q", reloadedPath, ledgerB)
		}
		got := a.configSnapshot()
		if got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("running identity settings mismatch: got recent_turns=%d tz=%q, want 9 Europe/Lisbon", got.Prompt.RecentTurns, got.Timezone)
		}
		cfgA := continuitySettingsOf(a.activeConfig(a.configSnapshot()))
		if fileExists(pathA) {
			t.Fatalf("running identity carried file %s was not cleared", pathA)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("running identity carried set still pending: rem=%q err=%v", remA, err)
		}
		cfgB := continuity.Settings{Identity: continuity.Identity{KeyPath: keyB, LedgerPath: ledgerB, DBPath: dbB}}
		if !fileExists(pathB) {
			t.Fatalf("next-boot directory carried file %s was cleared after mid-call reload", pathB)
		}
		remB, err := a.continuity.PendingCarried(cfgB)
		if err != nil || !bytes.Equal(remB[continuity.SnapshotSettings], rawB) {
			t.Fatalf("next-boot directory carried set altered after mid-call reload: rem=%q err=%v", remB, err)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("restore_carried notice count = %d, want 1", n)
		}
	})

	t.Run("fixed_directory_applies_once", func(t *testing.T) {
		dirA := t.TempDir()
		keyA, ledgerA, dbA := birthFixture(t, dirA, "Aster")
		a := newBareApp(t, safebootConfig(t, dirA, "Aster", keyA, ledgerA, dbA))
		defer stopApp(t, a)
		bootAndSyncInitialPutBack(t, a)

		pathA, _ := seedCarried(t, ledgerA, 9, "Europe/Lisbon")

		a.putBackCarriedAtStart(t.Context())
		got := a.configSnapshot()
		if got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("first put-back did not apply settings: recent_turns=%d tz=%q", got.Prompt.RecentTurns, got.Timezone)
		}
		cfgA := continuitySettingsOf(a.activeConfig(a.configSnapshot()))
		if fileExists(pathA) {
			t.Fatalf("carried file %s not cleared after first put-back", pathA)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("carried set still pending after first put-back: rem=%q err=%v", remA, err)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("first put-back notice count = %d, want 1", n)
		}

		changed := a.configSnapshot()
		changed.Prompt.RecentTurns = 6
		changed.Timezone = "UTC"
		if _, err := saveConfig(&changed); err != nil {
			t.Fatal(err)
		}
		a.reloadConfig()
		if got2 := a.configSnapshot(); got2.Prompt.RecentTurns != 6 || got2.Timezone != "UTC" {
			t.Fatalf("failed to update settings before second call: recent_turns=%d tz=%q", got2.Prompt.RecentTurns, got2.Timezone)
		}

		a.putBackCarriedAtStart(t.Context())
		if got3 := a.configSnapshot(); got3.Prompt.RecentTurns != 6 || got3.Timezone != "UTC" {
			t.Fatalf("second put-back overwrote settings: recent_turns=%d tz=%q, want 6 UTC", got3.Prompt.RecentTurns, got3.Timezone)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("second put-back emitted extra notice: count = %d, want 1", n)
		}
	})
}

func TestWatcherReloadAfterRuntimeSafePreservesAgencyAndRhythm(t *testing.T) {
	bootLiveWithAgency := func(t *testing.T) *App {
		t.Helper()
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "SafeReload")
		cfg := safebootConfig(t, dir, "SafeReload", keyPath, ledgerPath, dbPath)
		cfg.Agency.MaxParallelSubagents = 3
		cfg.Agency.RhythmSeconds = 600
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("live boot: %v", err)
		}
		t.Cleanup(func() { stopApp(t, a) })
		if _, safe := a.SafeMode(); safe {
			t.Fatal("rig: expected normal live boot")
		}
		a.executor.Stop()
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("rig: booted engine parallel=%d; want 3", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("rig: booted rhythm every=%dms; want 600000", every)
		}
		return a
	}

	t.Run("runtime_safe_skips_watcher_agency_and_rhythm", func(t *testing.T) {
		a := bootLiveWithAgency(t)
		a.enterSafe("runtime integrity fault")
		if _, safe := a.SafeMode(); !safe || !a.live.Load() {
			t.Fatalf("rig: expected runtime SAFE with live=true (safe=%v live=%v)", safe, a.live.Load())
		}
		next := a.configSnapshot()
		next.Agency.MaxParallelSubagents = 1
		next.Agency.RhythmSeconds = 120
		if _, err := saveConfig(&next); err != nil {
			t.Fatal(err)
		}

		a.reloadIfChanged()

		published := a.configSnapshot()
		if published.Agency.MaxParallelSubagents != 1 || published.Agency.RhythmSeconds != 120 {
			t.Fatalf("runtime SAFE watcher reload did not publish persisted config: parallel=%d rhythm=%d; want 1, 120", published.Agency.MaxParallelSubagents, published.Agency.RhythmSeconds)
		}
		if got := agencyHeld(a).Parallel; got != 3 {
			t.Fatalf("runtime SAFE watcher reload mutated engine parallel ceiling: got %d, want 3", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("runtime SAFE watcher reload mutated rhythm timer: got %dms, want 600000", every)
		}
	})

	t.Run("normal_mode_watcher_reload_applies_agency_and_rhythm", func(t *testing.T) {
		a := bootLiveWithAgency(t)
		next := a.configSnapshot()
		next.Agency.MaxParallelSubagents = 1
		next.Agency.RhythmSeconds = 120
		if _, err := saveConfig(&next); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()

		if got := agencyHeld(a).Parallel; got != 1 {
			t.Fatalf("normal watcher reload did not apply engine parallel ceiling: got %d, want 1", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 120_000 {
			t.Fatalf("normal watcher reload did not re-arm rhythm timer: got %dms, want 120000", every)
		}
	})
}

func TestSettingsDoorAfterRuntimeSafePreservesAgencyAndRhythm(t *testing.T) {
	bootLiveWithSettingsAgency := func(t *testing.T) *App {
		t.Helper()
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "SafeSettings")
		cfg := safebootConfig(t, dir, "SafeSettings", keyPath, ledgerPath, dbPath)
		cfg.Agency.SubagentWallSeconds = 900
		cfg.Agency.RhythmSeconds = 600
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("live boot: %v", err)
		}
		t.Cleanup(func() { stopApp(t, a) })
		if _, safe := a.SafeMode(); safe {
			t.Fatal("rig: expected normal live boot")
		}
		a.executor.Stop()
		if got := agencyHeld(a).Wall; got != 900 {
			t.Fatalf("rig: booted engine subagent wall=%d; want 900", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("rig: booted rhythm every=%dms; want 600000", every)
		}
		return a
	}

	t.Run("runtime_safe_skips_settings_door_agency_and_rhythm", func(t *testing.T) {
		a := bootLiveWithSettingsAgency(t)
		a.enterSafe("runtime integrity fault")
		if _, safe := a.SafeMode(); !safe || !a.live.Load() {
			t.Fatalf("rig: expected runtime SAFE with live=true (safe=%v live=%v)", safe, a.live.Load())
		}
		st, err := a.applyConfigChange(map[string]any{
			"agency.subagent_wall_seconds": 180,
			"agency.rhythm_seconds":        120,
		})
		if err != nil || st == nil {
			t.Fatalf("applyConfigChange under runtime SAFE failed: st=%v err=%v", st, err)
		}

		published := a.configSnapshot()
		if published.Agency.SubagentWallSeconds != 180 || published.Agency.RhythmSeconds != 120 {
			t.Fatalf("runtime SAFE settings door did not publish persisted config: wall=%d rhythm=%d; want 180, 120", published.Agency.SubagentWallSeconds, published.Agency.RhythmSeconds)
		}
		if got := agencyHeld(a).Wall; got != 900 {
			t.Fatalf("runtime SAFE settings door mutated engine subagent wall ceiling: got %d, want 900", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 600_000 {
			t.Fatalf("runtime SAFE settings door mutated rhythm timer: got %dms, want 600000", every)
		}
	})

	t.Run("normal_mode_settings_door_applies_agency_and_rhythm", func(t *testing.T) {
		a := bootLiveWithSettingsAgency(t)
		st, err := a.applyConfigChange(map[string]any{
			"agency.subagent_wall_seconds": 180,
			"agency.rhythm_seconds":        120,
		})
		if err != nil || st == nil {
			t.Fatalf("applyConfigChange in normal mode failed: st=%v err=%v", st, err)
		}

		if got := agencyHeld(a).Wall; got != 180 {
			t.Fatalf("normal settings door did not apply engine subagent wall ceiling: got %d, want 180", got)
		}
		if every, _ := rhythmEvery(t, a.store); every != 120_000 {
			t.Fatalf("normal settings door did not re-arm rhythm timer: got %dms, want 120000", every)
		}
	})
}
