package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestPluginSecretCallersNotifyOnceAfterOwnersUnlock(t *testing.T) {
	const (
		pluginID  = "org.example.secretnotify"
		secretKey = "api_key"
		outHost   = "api.notify.test:443"
		pubID     = "pub-secret-notify"
	)
	pkgHash := strings.Repeat("a", 64)
	profName := keyProfileName(pluginID, secretKey)

	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.LedgerPath = filepath.Join(dir, "identity.ledger")
	cfg.Tools.CWD = dir
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	a := New(cfg)
	st := newAdmissionStore(t, t.TempDir())
	a.store = st
	opts, err := a.buildPluginOptions(st, tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Broker == nil {
		t.Fatal("buildPluginOptions returned nil Broker; expected wired broker host")
	}
	a.pluginOpts = opts

	ap := &pluginhost.ActivePlugin{
		ID:           pluginID,
		Tier:         packagefmt.TierT1,
		PublisherID:  pubID,
		PackageHash:  pkgHash,
		Capabilities: []string{"net.outbound:" + outHost},
		Settings: []pluginhost.SettingDecl{{
			Key:   secretKey,
			Type:  pluginhost.SettingSecret,
			Title: "Notify API key",
		}},
	}
	a.pluginMu.Lock()
	a.plugins = []*pluginhost.ActivePlugin{ap}
	a.pluginMu.Unlock()

	var (
		broadcasts                atomic.Int64
		broadcastsWhileOwnersHeld atomic.Int64
		broadcastsWhilePolicyHeld atomic.Int64
		firstBroadcastSawProfile  atomic.Bool
		lastBroadcastSawProfile   atomic.Bool
	)
	a.dashboard = dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{
		GetConfig: func() *dashboard.ConfigState {
			if a.ownersMu.TryLock() {
				a.ownersMu.Unlock()
			} else {
				broadcastsWhileOwnersHeld.Add(1)
			}
			if a.policyMu.TryLock() {
				a.policyMu.Unlock()
			} else {
				broadcastsWhilePolicyHeld.Add(1)
			}
			_, hasProf := a.configSnapshot().Plugins.AuthProfiles[profName]
			if broadcasts.Add(1) == 1 {
				firstBroadcastSawProfile.Store(hasProf)
			}
			lastBroadcastSawProfile.Store(hasProf)
			return &dashboard.ConfigState{}
		},
	})

	resetCounts := func() {
		broadcasts.Store(0)
		broadcastsWhileOwnersHeld.Store(0)
		broadcastsWhilePolicyHeld.Store(0)
		firstBroadcastSawProfile.Store(false)
		lastBroadcastSawProfile.Store(false)
	}

	credDir, err := a.credentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(credDir, profName+".key")
	ownerPath := keyOwnerPath(credDir, profName)

	t.Run("SetPluginSecret_refused_does_not_notify", func(t *testing.T) {
		resetCounts()
		if err := a.SetPluginSecret(pluginID, secretKey, "   "); err == nil {
			t.Fatal("expected empty secret to be refused")
		}
		if got := broadcasts.Load(); got != 0 {
			t.Fatalf("broadcasts after refused SetPluginSecret = %d; want 0", got)
		}
	})

	t.Run("SetPluginSecret_notifies_once_after_unlock", func(t *testing.T) {
		resetCounts()
		if err := a.SetPluginSecret(pluginID, secretKey, "sk-notify-set-001"); err != nil {
			t.Fatalf("SetPluginSecret: %v", err)
		}
		if got := broadcasts.Load(); got != 1 {
			t.Fatalf("broadcasts after SetPluginSecret = %d; want 1", got)
		}
		if got := broadcastsWhileOwnersHeld.Load(); got != 0 {
			t.Fatalf("BroadcastConfig ran %d time(s) while ownersMu was held; want 0", got)
		}
		if got := broadcastsWhilePolicyHeld.Load(); got != 0 {
			t.Fatalf("BroadcastConfig ran %d time(s) while policyMu was held; want 0", got)
		}
		if !firstBroadcastSawProfile.Load() {
			t.Fatal("post-unlock BroadcastConfig did not observe committed auth profile")
		}
		if _, err := os.Stat(keyPath); err != nil {
			t.Fatalf("expected kept key file %s: %v", keyPath, err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			t.Fatalf("expected key owner marker %s: %v", ownerPath, err)
		}
	})

	t.Run("ClearPluginSecret_notifies_once_after_unlock", func(t *testing.T) {
		if err := a.SetPluginSecret(pluginID, secretKey, "sk-notify-clear-seed"); err != nil {
			t.Fatalf("seed SetPluginSecret: %v", err)
		}
		if _, ok := a.configSnapshot().Plugins.AuthProfiles[profName]; !ok {
			t.Fatalf("seeded auth profile %s missing before ClearPluginSecret", profName)
		}
		resetCounts()

		if err := a.ClearPluginSecret(pluginID, secretKey); err != nil {
			t.Fatalf("ClearPluginSecret: %v", err)
		}
		if got := broadcasts.Load(); got != 1 {
			t.Fatalf("broadcasts after ClearPluginSecret = %d; want 1", got)
		}
		if got := broadcastsWhileOwnersHeld.Load(); got != 0 {
			t.Fatalf("BroadcastConfig ran %d time(s) while ownersMu was held; want 0", got)
		}
		if got := broadcastsWhilePolicyHeld.Load(); got != 0 {
			t.Fatalf("BroadcastConfig ran %d time(s) while policyMu was held; want 0", got)
		}
		if firstBroadcastSawProfile.Load() {
			t.Fatal("post-unlock BroadcastConfig still saw cleared auth profile")
		}
		if _, ok := a.configSnapshot().Plugins.AuthProfiles[profName]; ok {
			t.Fatalf("auth profile %s still present after ClearPluginSecret", profName)
		}
	})

	t.Run("RemovePluginPastedKeys_commitOwnedPastedKeyDrop_notifies_once_after_unlock", func(t *testing.T) {
		if err := a.SetPluginSecret(pluginID, secretKey, "sk-notify-drop-002"); err != nil {
			t.Fatalf("setup SetPluginSecret: %v", err)
		}
		if _, ok := a.configSnapshot().Plugins.AuthProfiles[profName]; !ok {
			t.Fatalf("seeded auth profile %s missing before RemovePluginPastedKeys", profName)
		}
		resetCounts()

		var (
			pluginsChangedCalls          atomic.Int64
			broadcastsBeforePluginsChged atomic.Int64
			sawProfileBeforePluginsChged atomic.Bool
		)
		broadcastsBeforePluginsChged.Store(-1)
		a.onPluginsChanged = func() {
			broadcastsBeforePluginsChged.Store(broadcasts.Load())
			sawProfileBeforePluginsChged.Store(lastBroadcastSawProfile.Load())
			pluginsChangedCalls.Add(1)
		}
		defer func() { a.onPluginsChanged = nil }()

		if err := a.RemovePluginPastedKeys(pluginID); err != nil {
			t.Fatalf("RemovePluginPastedKeys: %v", err)
		}
		if got := pluginsChangedCalls.Load(); got != 1 {
			t.Fatalf("onPluginsChanged calls = %d; want 1", got)
		}
		if got := broadcastsBeforePluginsChged.Load(); got != 1 {
			t.Fatalf("broadcasts from commitOwnedPastedKeyDrop before pluginsChanged = %d; want 1", got)
		}
		if firstBroadcastSawProfile.Load() {
			t.Fatal("first BroadcastConfig (from commitOwnedPastedKeyDrop) still saw dropped auth profile")
		}
		if sawProfileBeforePluginsChged.Load() {
			t.Fatal("BroadcastConfig observed before pluginsChanged still saw dropped auth profile")
		}
		if got := broadcasts.Load(); got != 2 {
			t.Fatalf("total broadcasts across RemovePluginPastedKeys = %d; want 2 (1 profileChanged + 1 pluginsChanged)", got)
		}
		if got := broadcastsWhileOwnersHeld.Load(); got != 0 {
			t.Fatalf("BroadcastConfig ran %d time(s) while ownersMu was held; want 0", got)
		}
		if got := broadcastsWhilePolicyHeld.Load(); got != 0 {
			t.Fatalf("BroadcastConfig ran %d time(s) while policyMu was held; want 0", got)
		}
		if lastBroadcastSawProfile.Load() {
			t.Fatal("final BroadcastConfig still saw dropped auth profile")
		}
		if _, ok := a.configSnapshot().Plugins.AuthProfiles[profName]; ok {
			t.Fatalf("auth profile %s still present after RemovePluginPastedKeys", profName)
		}
	})
}
