package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

func makeAppRolloverPlatformList(t *testing.T, tStart, tAct, tEnd time.Time) (*packagetest.Role, *packagetest.Role, *rootlist.List) {
	t.Helper()
	prev, err := packagetest.NewRole("aiii_platform_release_app_prev_k1", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	prev.Env.CreatedAt = tStart.UTC().Format(time.RFC3339)
	prev.Env.NotBefore = tStart.UTC().Format(time.RFC3339)
	prev.Env.ExpiresAt = tEnd.UTC().Format(time.RFC3339)

	next, err := packagetest.NewRole("aiii_platform_release_app_next_k2", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	next.Env.CreatedAt = tStart.UTC().Format(time.RFC3339)
	next.Env.NotBefore = tAct.UTC().Format(time.RFC3339)
	next.Env.ExpiresAt = tEnd.Add(365 * 24 * time.Hour).UTC().Format(time.RFC3339)

	prevRaw, err := json.Marshal(prev.Env)
	if err != nil {
		t.Fatal(err)
	}
	nextRaw, err := json.Marshal(next.Env)
	if err != nil {
		t.Fatal(err)
	}
	endorsement, err := prev.Sign(rootlist.ArtifactKindEndorsement, next.Env)
	if err != nil {
		t.Fatalf("endorse next: %v", err)
	}
	list, err := rootlist.Parse(packagetest.KeyTypePlatformRelease, []rootlist.Entry{
		{Envelope: prevRaw},
		{Envelope: nextRaw, Endorsement: endorsement},
	})
	if err != nil {
		t.Fatalf("rootlist.Parse: %v", err)
	}
	return prev, next, list
}

func makeAppDelegatedReleaseSig(t *testing.T, root *packagetest.Role, notBefore, notAfter time.Time, payload updates.ReleasePayload) []byte {
	t.Helper()
	delegate, err := packagetest.NewRole("aiii_release_delegate_app_k1", updates.KeyTypeReleaseSigner)
	if err != nil {
		t.Fatal(err)
	}
	delegate.Env.Profile = crypto.ProfileRoot
	delegate.Env.CreatedAt = notBefore.UTC().Format(time.RFC3339)
	delegate.Env.NotBefore = notBefore.UTC().Format(time.RFC3339)
	delegate.Env.ExpiresAt = notAfter.UTC().Format(time.RFC3339)
	delegateRaw, err := json.Marshal(delegate.Env)
	if err != nil {
		t.Fatal(err)
	}
	certPayloadRaw, err := updates.MarshalSignerCertPayload(
		delegateRaw,
		notBefore.UTC().Format(time.RFC3339),
		notAfter.UTC().Format(time.RFC3339),
		[]string{updates.PurposeRelease},
	)
	if err != nil {
		t.Fatalf("MarshalSignerCertPayload: %v", err)
	}
	var certObj any
	if err := json.Unmarshal(certPayloadRaw, &certObj); err != nil {
		t.Fatal(err)
	}
	certEnv, err := root.Sign(packagefmt.ArtifactKindReleaseSignerCert, certObj)
	if err != nil {
		t.Fatalf("sign cert: %v", err)
	}
	sigEnv, err := delegate.Sign(updates.ArtifactKindRelease, payload)
	if err != nil {
		t.Fatalf("sign release: %v", err)
	}
	bundle, err := updates.MarshalReleaseSigBundle(certEnv, sigEnv)
	if err != nil {
		t.Fatalf("MarshalReleaseSigBundle: %v", err)
	}
	return bundle
}

func TestH61FreshHostPrepublishedSuccessorReadsPredecessorAnnouncementBeforeActivation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	prev, next, list := makeAppRolloverPlatformList(t, now.Add(-2*time.Hour), now.Add(2*time.Hour), now.Add(24*time.Hour))

	orig := loadPlatformReleaseTrust
	loadPlatformReleaseTrust = func(path string) (*rootlist.List, *sigenvelope.PublicKeyEnvelope, error) {
		if path == "" {
			return list, nil, nil
		}
		env, err := packagefmt.LoadPinnedRoot(path)
		return nil, env, err
	}
	t.Cleanup(func() { loadPlatformReleaseTrust = orig })

	dir := t.TempDir()
	res := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "H61FreshHost",
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     filepath.Join(dir, "aii.db"),
	})
	res.Ledger.Close()

	trustDir := filepath.Join(dir, "trust")
	if err := os.MkdirAll(trustDir, 0o700); err != nil {
		t.Fatal(err)
	}
	prevEp1, err := prev.SignRevocationStatus(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	prevEp2, err := prev.SignRevocationStatus(2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trustDir, packagetest.StatusFilePlatform), prevEp1, 0o600); err != nil {
		t.Fatal(err)
	}

	catDir := filepath.Join(dir, "catalog-prev")
	announcingCatalog(t, catDir, prev, map[string]int64{"platform_release": 2})

	t.Chdir(dir)
	a := New(&Config{
		Identity: IdentityConfig{
			KeyPath:    filepath.Join(dir, "identity.sec"),
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		},
		LLM:        withTestProvider(t, dir, "test", "https://127.0.0.1:1", "m", "sk-x"),
		SourcePath: filepath.Join(dir, "config.json"),
		Dashboard:  DashboardConfig{Port: 0},
		Tools:      ToolsConfig{CWD: dir},
		Plugins: PluginsConfig{
			Autoload:   "T0",
			CatalogDir: catDir,
		},
		Agency: defaultConfig().Agency,
	})
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLiveForTest: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })

	opts := a.pluginOptions()
	if opts == nil || opts.Roots.PlatformReleaseList != list {
		t.Fatal("default empty plugins.platform_root did not preserve PlatformReleaseList")
	}
	if a.catalog.Current() == nil {
		_, refusal := a.catalog.State()
		t.Fatalf("fresh host refused valid predecessor-signed catalog before activation: %s", refusal)
	}
	if ep := a.catalog.Current().Announced.StatusEpochs["platform_release"]; ep != 2 {
		t.Fatalf("catalog announcement epoch=%d want 2", ep)
	}
	if held, ok := opts.Roots.Revocation.Epoch(packagefmt.KeyTypePlatformRelease); !ok || held != 1 {
		t.Fatalf("initial guarded load of predecessor ep1 failed: ok=%v held=%d desc=%v", ok, held, opts.Roots.Revocation.Describe())
	}

	a.listFetch = func(ctx context.Context, name string, max int64) ([]byte, error) {
		if name == packagetest.StatusFilePlatform {
			return prevEp2, nil
		}
		return nil, os.ErrNotExist
	}
	if err := a.updateChecker.BringTrustLists(context.Background()); err != nil {
		t.Fatalf("BringTrustLists failed to fetch/place predecessor ep2 before activation: %v", err)
	}
	gotDisk, err := os.ReadFile(filepath.Join(trustDir, packagetest.StatusFilePlatform))
	if err != nil || !bytes.Equal(gotDisk, prevEp2) {
		t.Fatalf("BringTrustLists did not place predecessor ep2 on disk: err=%v", err)
	}
	reloaded := packagefmt.LoadRevocationStatus(trustDir, opts.Roots, a.trustGuard)
	if held, ok := reloaded.Epoch(packagefmt.KeyTypePlatformRelease); !ok || held != 2 {
		t.Fatalf("guarded reload of predecessor ep2 failed: ok=%v held=%d desc=%v", ok, held, reloaded.Describe())
	}

	prematureDir := filepath.Join(dir, "catalog-next")
	announcingCatalog(t, prematureDir, next, map[string]int64{"platform_release": 2})
	var prematureCat plugincatalog.Catalog
	prematureCat.OpenWithRootList(prematureDir, "", list, nil)
	if prematureCat.Current() != nil {
		t.Fatal("fresh host accepted premature successor-signed catalog before activation")
	}
}

func TestH61AppConfigExplicitSameEnvelopePinVsDefaultListAcrossActivation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	tStart := now.Add(-4 * time.Hour)
	tAct := now.Add(-1 * time.Hour)
	tEnd := now.Add(24 * time.Hour)
	prev, next, list := makeAppRolloverPlatformList(t, tStart, tAct, tEnd)

	orig := loadPlatformReleaseTrust
	loadPlatformReleaseTrust = func(path string) (*rootlist.List, *sigenvelope.PublicKeyEnvelope, error) {
		if path == "" {
			return list, nil, nil
		}
		env, err := packagefmt.LoadPinnedRoot(path)
		return nil, env, err
	}
	t.Cleanup(func() { loadPlatformReleaseTrust = orig })

	dir := t.TempDir()
	prevRootRaw, _ := json.Marshal(prev.Env)
	prevRootPath := filepath.Join(dir, "shipped-prev.json")
	if err := os.WriteFile(prevRootPath, prevRootRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	prevEp1, _ := prev.SignRevocationStatus(1, nil)
	nextEp1, _ := next.SignRevocationStatus(1, nil)
	archive := []byte("release archive bytes")
	want := updates.ReleasePayload{
		ArchiveHash: updates.ArchiveHash(archive),
		Version:     "0.2.3",
		Platform:    packagefmt.HostPlatform(),
		Arch:        packagefmt.HostArch(),
		SourceRev:   "abc123",
	}
	sigPrev := makeAppDelegatedReleaseSig(t, prev, tStart, tEnd, want)
	sigNext := makeAppDelegatedReleaseSig(t, next, tAct, tEnd, want)

	pinDir := filepath.Join(dir, "pin-host")
	pinTrust := filepath.Join(pinDir, "trust")
	_ = os.MkdirAll(pinTrust, 0o700)
	_ = os.WriteFile(filepath.Join(pinTrust, packagetest.StatusFilePlatform), prevEp1, 0o600)
	pinApp := New(&Config{
		Identity: IdentityConfig{LedgerPath: filepath.Join(pinDir, "ledger.jsonl")},
		Tools:    ToolsConfig{CWD: pinDir},
		Plugins:  PluginsConfig{Autoload: "T0", PlatformRoot: prevRootPath},
	})
	var pinRoots packagefmt.TrustRoots
	if err := loadPlatformReleaseRoot(&pinRoots, pinApp.configSnapshot().Plugins.PlatformRoot); err != nil {
		t.Fatalf("loadPlatformReleaseRoot(explicit): %v", err)
	}
	if pinRoots.PlatformReleaseList != nil || pinRoots.PlatformRelease.KeyID != prev.Env.KeyID {
		t.Fatalf("explicit pin lost single-key scope: list=%v key=%v", pinRoots.PlatformReleaseList != nil, pinRoots.PlatformRelease)
	}
	if _, placed, err := packagefmt.PlaceStatusAt(pinTrust, pinRoots, packagetest.StatusFilePlatform, nextEp1, now); err == nil || placed {
		t.Fatalf("explicit predecessor pin placed successor status at activation: placed=%v err=%v", placed, err)
	}
	prevCatDir := filepath.Join(dir, "cat-prev")
	nextCatDir := filepath.Join(dir, "cat-next")
	announcingCatalog(t, prevCatDir, prev, map[string]int64{"platform_release": 1})
	announcingCatalog(t, nextCatDir, next, map[string]int64{"platform_release": 1})
	pinApp.openPluginCatalog(prevCatDir, "", pinRoots)
	if pinApp.catalog.Current() == nil {
		_, refusal := pinApp.catalog.State()
		t.Fatalf("explicit predecessor pin refused prev-signed catalog at activation: %s", refusal)
	}
	var pinNextCat plugincatalog.Catalog
	pinNextCat.Open(nextCatDir, "", pinRoots.PlatformRelease, nil)
	if pinNextCat.Current() != nil {
		t.Fatal("explicit predecessor pin accepted successor-signed catalog at activation")
	}
	pinList, pinEnv, ok := pinApp.platformReleaseTrust()
	if !ok || pinList != nil || pinEnv == nil || pinEnv.KeyID != prev.Env.KeyID {
		t.Fatalf("platformReleaseTrust(explicit) lost single-key scope: ok=%v list=%v env=%v", ok, pinList != nil, pinEnv)
	}
	if _, err := updates.VerifyRelease(sigPrev, archive, pinList, pinEnv, pinTrust, want, now, now); err != nil {
		t.Fatalf("explicit predecessor pin refused prev-delegated release while valid: %v", err)
	}
	if _, err := updates.VerifyRelease(sigNext, archive, pinList, pinEnv, pinTrust, want, now, now); err == nil {
		t.Fatal("explicit predecessor pin accepted successor-delegated release at activation")
	}

	defDir := filepath.Join(dir, "def-host")
	defTrust := filepath.Join(defDir, "trust")
	_ = os.MkdirAll(defTrust, 0o700)
	_ = os.WriteFile(filepath.Join(defTrust, packagetest.StatusFilePlatform), nextEp1, 0o600)
	defApp := New(&Config{
		Identity: IdentityConfig{LedgerPath: filepath.Join(defDir, "ledger.jsonl")},
		Tools:    ToolsConfig{CWD: defDir},
		Plugins:  PluginsConfig{Autoload: "T0", PlatformRoot: ""},
	})
	var defRoots packagefmt.TrustRoots
	if err := loadPlatformReleaseRoot(&defRoots, defApp.configSnapshot().Plugins.PlatformRoot); err != nil {
		t.Fatalf("loadPlatformReleaseRoot(default): %v", err)
	}
	defApp.openPluginCatalog(nextCatDir, "", defRoots)
	if defApp.catalog.Current() == nil {
		_, refusal := defApp.catalog.State()
		t.Fatalf("default root list refused active successor catalog at activation: %s", refusal)
	}
	var defPrevCat plugincatalog.Catalog
	defPrevCat.OpenWithRootList(prevCatDir, "", defRoots.PlatformReleaseList, nil)
	if defPrevCat.Current() != nil {
		t.Fatal("default root list accepted retired predecessor catalog at activation")
	}
	defList, defPin, ok := defApp.platformReleaseTrust()
	if !ok || defList != list || defPin != nil {
		t.Fatalf("platformReleaseTrust(default) did not return root list: ok=%v list=%v pin=%v", ok, defList != nil, defPin)
	}
	if _, err := updates.VerifyRelease(sigNext, archive, defList, defPin, defTrust, want, now, now); err != nil {
		t.Fatalf("default list refused active successor-delegated release: %v", err)
	}
	if _, err := updates.VerifyRelease(sigPrev, archive, defList, defPin, defTrust, want, now, now); err == nil {
		t.Fatal("default list accepted retired predecessor-delegated release after activation")
	}
}
