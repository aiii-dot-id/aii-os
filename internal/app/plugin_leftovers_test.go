package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestH10S21PostUninstallPluginCleanupOwnershipReceiptsAndModels(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	pluginsDir := filepath.Join(dir, "plugins")
	credsDir := profilesDir(filepath.Join(dataDir, "ledger.jsonl"))
	pluginsDataDir := filepath.Join(dataDir, "plugins-data")
	legacyModelsDir := filepath.Join(dataDir, "plugins-models")
	legacyRuntimeDir := filepath.Join(dataDir, "plugins-runtime")
	sharedModelsDir := filepath.Join(dir, "machine-shared-models")
	for _, d := range []string{dataDir, pluginsDir, credsDir, pluginsDataDir, legacyModelsDir, legacyRuntimeDir, sharedModelsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	dbPath := filepath.Join(dataDir, "aii.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	defer st.Close()

	const pluginID = "org.example.cleanup"
	idSum := sha256.Sum256([]byte(pluginID))
	idHex := hex.EncodeToString(idSum[:])

	scope := store.PluginScope{PluginID: pluginID}
	if err := st.PluginMemoryAdd(scope, store.PluginMemory{
		ID: "pmem-1", PluginID: pluginID, Text: "remembered note", Attribution: "plugin",
	}, 100, ""); err != nil {
		t.Fatalf("PluginMemoryAdd: %v", err)
	}
	if err := st.PluginKVPut(scope, "cursor", "42", false, 100, 64<<10); err != nil {
		t.Fatalf("PluginKVPut: %v", err)
	}
	if err := st.AppendPluginReceipt("rcpt-keep-1", pluginID, "op.test", "x", true, []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("AppendPluginReceipt: %v", err)
	}

	pData := filepath.Join(pluginsDataDir, ".by-id", idHex)
	if err := os.MkdirAll(pData, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pData, "state.dat"), []byte("private-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.LinkDir(pData, filepath.Join(pluginsDataDir, pluginID)); err != nil {
		t.Fatal(err)
	}

	legacyModel := filepath.Join(legacyModelsDir, ".by-id", idHex)
	if err := os.MkdirAll(legacyModel, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyModel, "weights.bin"), []byte("legacy-model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(legacyModel, "voices"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyModel, "voices", "en.onnx"), []byte("a person's voice model"), 0o600); err != nil {
		t.Fatal(err)
	}

	legacyRuntime := filepath.Join(legacyRuntimeDir, ".by-id", idHex)
	if err := os.MkdirAll(legacyRuntime, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyRuntime, "runtime.tar"), []byte("legacy-runtime"), 0o600); err != nil {
		t.Fatal(err)
	}
	sharedModelFile := filepath.Join(sharedModelsDir, "sha256-shared.bin")
	if err := os.WriteFile(sharedModelFile, []byte("shared-across-identities"), 0o600); err != nil {
		t.Fatal(err)
	}

	ownedName := keyProfileName(pluginID, "api_key")
	ownedKeyPath := filepath.Join(credsDir, ownedName+".key")
	if err := oauth.WritePrivateFile(ownedKeyPath, []byte("secret-owned\n")); err != nil {
		t.Fatal(err)
	}
	manualKeyPath := filepath.Join(credsDir, "manual-shared.key")
	if err := oauth.WritePrivateFile(manualKeyPath, []byte("secret-manual\n")); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, "config.json")
	cfg := &Config{
		SourcePath: cfgPath,
		Identity: IdentityConfig{
			LedgerPath: filepath.Join(dataDir, "ledger.jsonl"),
			DBPath:     dbPath,
		},
		Plugins: PluginsConfig{
			AuthProfiles: map[string]broker.AuthProfile{
				ownedName:       {Scheme: "bearer", SecretFile: ownedKeyPath, Host: "api.example.test", Port: 443},
				"manual-shared": {Scheme: "bearer", SecretFile: manualKeyPath, Host: "api.example.test", Port: 443},
				"studio":        {Scheme: "bearer", SecretFile: manualKeyPath, Host: "api.example.test", Port: 443},
			},
			Grants: map[string]broker.Grant{
				pluginID: {
					CredentialHandles: []string{ownedName, "manual-shared", "studio"},
					Hosts:             []string{"api.example.test:443"},
				},
			},
			Settings: map[string]map[string]any{
				pluginID: {
					"api_key":       ownedName,
					"secondary_key": "manual-shared",
					"voice":         "studio",
					"model":         "fast",
				},
			},
		},
	}
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(dir)
	a := New(cfg)
	a.store = st
	a.pluginOpts = &pluginhost.Options{
		PluginDataDir:   pluginsDataDir,
		AdoptModelsDir:  legacyModelsDir,
		AdoptRuntimeDir: legacyRuntimeDir,
	}

	installedSlot := filepath.Join(pluginsDir, pluginID)
	if err := os.MkdirAll(installedSlot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.RemovePluginData(pluginID); err == nil || !strings.Contains(err.Error(), "uninstall") {
		t.Fatalf("RemovePluginData while installed: got err=%v, want uninstall refusal", err)
	}

	snap := a.configSnapshot()
	ps := a.pluginsState(&snap)
	if len(ps.Stored) != 1 || ps.Stored[0].ID != pluginID {
		t.Fatalf("expected 1 stored entry for %s, got %+v", pluginID, ps.Stored)
	}
	v := ps.Stored[0]
	if v.Memories != 1 || v.Keys != 1 || v.DataFiles != 1 || v.DataBytes != int64(len("private-bytes")) || v.PastedKeys != 1 || v.Receipts != 1 {
		t.Fatalf("unexpected PluginStoredView: %+v", v)
	}

	if err := os.RemoveAll(installedSlot); err != nil {
		t.Fatal(err)
	}
	a.retireUnreferencedRuntimes(map[string]bool{})
	for name, want := range map[string]string{"weights.bin": "legacy-model", filepath.Join("voices", "en.onnx"): "a person's voice model"} {
		if raw, err := os.ReadFile(filepath.Join(legacyModel, name)); err != nil || string(raw) != want {
			t.Fatalf("THE SWEEP TOOK A MODEL FILE: legacy plugins-models %s after uninstall and sweep: got=%q err=%v, want it kept byte for byte", name, string(raw), err)
		}
	}
	if _, err := os.Stat(legacyRuntime); !os.IsNotExist(err) {
		t.Fatalf("expected legacy per-identity plugins-runtime copy retired on uninstall, err=%v", err)
	}
	if raw, err := os.ReadFile(sharedModelFile); err != nil || string(raw) != "shared-across-identities" {
		t.Fatalf("machine-shared model file was affected by uninstall: got=%q err=%v", string(raw), err)
	}

	if err := a.RemovePluginData(pluginID); err != nil {
		t.Fatalf("RemovePluginData after uninstall: %v", err)
	}
	if _, err := os.Lstat(pData); !os.IsNotExist(err) {
		t.Fatalf("expected plugins-data removed, err=%v", err)
	}

	if err := a.RemovePluginPastedKeys(pluginID); err != nil {
		t.Fatalf("RemovePluginPastedKeys after uninstall: %v", err)
	}
	if _, err := os.Stat(ownedKeyPath); !os.IsNotExist(err) {
		t.Fatalf("expected card-owned .key file removed, err=%v", err)
	}
	if raw, err := os.ReadFile(manualKeyPath); err != nil || string(raw) != "secret-manual\n" {
		t.Fatalf("manually configured secret file inside credentials/ MUST survive: raw=%q err=%v", string(raw), err)
	}
	afterCfg := a.configSnapshot()
	if _, stillOwned := afterCfg.Plugins.AuthProfiles[ownedName]; stillOwned {
		t.Fatalf("expected card-owned auth profile %s deleted", ownedName)
	}
	if _, stillManual := afterCfg.Plugins.AuthProfiles["manual-shared"]; !stillManual {
		t.Fatal("expected manually configured auth profile manual-shared preserved")
	}
	if _, stillStudio := afterCfg.Plugins.AuthProfiles["studio"]; !stillStudio {
		t.Fatal("expected unrelated auth profile studio preserved")
	}
	if got := afterCfg.Plugins.Settings[pluginID]["voice"]; got != "studio" {
		t.Fatalf("ordinary setting voice='studio' matching a profile name MUST be preserved, got %v", got)
	}
	if got := afterCfg.Plugins.Settings[pluginID]["secondary_key"]; got != "manual-shared" {
		t.Fatalf("uninstalled setting without established secret type MUST be preserved, got %v", got)
	}
	if got := afterCfg.Plugins.Settings[pluginID]["model"]; got != "fast" {
		t.Fatalf("expected unrelated non-secret setting model='fast' preserved, got %v", got)
	}

	if err := a.RemovePluginStored(pluginID); err != nil {
		t.Fatalf("RemovePluginStored: %v", err)
	}
	rc, err := st.PluginReceiptCounts()
	if err != nil || rc[pluginID] != 1 {
		t.Fatalf("expected plugin_receipts retained (count=1), got rc=%v err=%v", rc, err)
	}
}

func TestH10S21PastedKeyCustodyAndPluginDataDisclosure(t *testing.T) {
	t.Run("pasted_key_failure_preserves_ownership_across_restart_and_blocks_grant_only_claim", func(t *testing.T) {
		dir := t.TempDir()
		dataDir := filepath.Join(dir, "data")
		ledgerPath := filepath.Join(dataDir, "ledger.jsonl")
		credsDir := profilesDir(ledgerPath)
		if err := os.MkdirAll(credsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		ownerID := "org.example.foo"
		bystanderID := "org.example"
		ownedName := keyProfileName(ownerID, "api_key")
		ownedKeyPath := filepath.Join(credsDir, ownedName+".key")
		writeOwnedKey := func(secret []byte) {
			t.Helper()
			if err := oauth.WritePrivateFile(ownedKeyPath, secret); err != nil {
				t.Fatal(err)
			}
			marker, err := formatKeyOwnerMarker(ownerID, secret)
			if err != nil {
				t.Fatal(err)
			}
			if err := oauth.WritePrivateFile(keyOwnerPath(credsDir, ownedName), marker); err != nil {
				t.Fatal(err)
			}
		}
		writeOwnedKey([]byte("secret-initial\n"))

		makeCfg := func(includeBystanderGrant bool) *Config {
			grants := map[string]broker.Grant{
				ownerID: {CredentialHandles: []string{ownedName}, Hosts: []string{"api.example.test:443"}},
			}
			if includeBystanderGrant {
				grants[bystanderID] = broker.Grant{CredentialHandles: []string{ownedName}, Hosts: []string{"api.example.test:443"}}
			}
			cfg := defaultConfig()
			cfg.SourcePath = cfgPath
			cfg.Identity.LedgerPath = ledgerPath
			cfg.Plugins = PluginsConfig{
				AuthProfiles: map[string]broker.AuthProfile{
					ownedName: {Scheme: "bearer", SecretFile: ownedKeyPath, Host: "api.example.test", Port: 443},
				},
				Grants: grants,
				Settings: map[string]map[string]any{
					ownerID: {"api_key": ownedName},
				},
			}
			return cfg
		}

		aShared := New(makeCfg(true))
		if owned, _, err := aShared.ownedPastedKeysFor(aShared.configSnapshot(), bystanderID); err != nil || len(owned) != 0 {
			t.Fatalf("grant-only bystander claimed ownership: owned=%+v err=%v", owned, err)
		}
		if owned, _, err := aShared.ownedPastedKeysFor(aShared.configSnapshot(), ownerID); err != nil || len(owned) != 0 {
			t.Fatalf("shared handle was treated as exclusively owned: owned=%+v err=%v", owned, err)
		}

		cfg1 := makeCfg(false)
		if _, err := saveConfig(cfg1); err != nil {
			t.Fatalf("saveConfig initial: %v", err)
		}
		a1 := New(cfg1)
		a1.removeKeyOwnerMarker = func(string) error {
			return errors.New("injected custody removal failure")
		}
		if err := a1.RemovePluginPastedKeys(ownerID); err == nil {
			t.Fatal("expected RemovePluginPastedKeys to fail while key custody removal fails")
		}

		afterFail := a1.configSnapshot()
		if _, stillProfile := afterFail.Plugins.AuthProfiles[ownedName]; !stillProfile {
			t.Fatal("config ownership profile dropped before file removal succeeded")
		}
		reloadedAfterFail, err := ReadConfig(cfgPath)
		if err != nil {
			t.Fatalf("ReadConfig after marker-unlink failure: %v", err)
		}
		if _, stillOnDisk := reloadedAfterFail.Plugins.AuthProfiles[ownedName]; !stillOnDisk {
			t.Fatal("persisted config on disk dropped ownership profile before marker removal succeeded")
		}
		reloadedAfterFail.SourcePath = cfgPath
		reloadedAfterFail.Identity.LedgerPath = ledgerPath
		aRestart := New(reloadedAfterFail)
		views, _ := aRestart.pluginStoredViews()
		if len(views) != 1 || views[0].ID != ownerID || views[0].PastedKeys != 1 {
			t.Fatalf("after disk-reloaded restart, unremoved pasted key disappeared from STORED BY PLUGINS: %+v", views)
		}

		writeOwnedKey([]byte("secret-retry\n"))

		aRace := New(makeCfg(false))
		aRace.beforePastedKeyStep = func(step string) {
			if step != "owned" {
				return
			}
			aRace.cfgMu.Lock()
			grants := copyGrants(aRace.cfg.Plugins.Grants)
			grants[bystanderID] = broker.Grant{CredentialHandles: []string{ownedName}, Hosts: []string{"api.example.test:443"}}
			aRace.cfg.Plugins.Grants = grants
			aRace.cfgMu.Unlock()
		}
		if err := aRace.RemovePluginPastedKeys(ownerID); !errors.Is(err, errConfigMoved) {
			t.Fatalf("RemovePluginPastedKeys under concurrent config edit: got err=%v, want errConfigMoved", err)
		}
		if raw, err := os.ReadFile(ownedKeyPath); err != nil || string(raw) != "secret-retry\n" {
			t.Fatalf("key file was deleted despite concurrent config edit refusal: raw=%q err=%v", string(raw), err)
		}
		if _, stillProfile := aRace.configSnapshot().Plugins.AuthProfiles[ownedName]; !stillProfile {
			t.Fatal("profile missing after concurrent config edit refusal")
		}

		if err := aRestart.RemovePluginPastedKeys(ownerID); err != nil {
			t.Fatalf("retry RemovePluginPastedKeys after unblock failed: %v", err)
		}
		if _, err := os.Stat(ownedKeyPath); !os.IsNotExist(err) {
			t.Fatalf("key file remained after successful retry: err=%v", err)
		}
		if _, err := os.Stat(keyOwnerPath(credsDir, ownedName)); !os.IsNotExist(err) {
			t.Fatalf("owner marker remained after successful retry: err=%v", err)
		}
		afterRetry := aRestart.configSnapshot()
		if _, stillProfile := afterRetry.Plugins.AuthProfiles[ownedName]; stillProfile {
			t.Fatal("profile remained after successful retry")
		}
		reloadedAfterRetry, err := ReadConfig(cfgPath)
		if err != nil {
			t.Fatalf("ReadConfig after successful retry: %v", err)
		}
		if _, stillOnDisk := reloadedAfterRetry.Plugins.AuthProfiles[ownedName]; stillOnDisk {
			t.Fatal("persisted config on disk retained profile after successful retry")
		}
		for _, h := range reloadedAfterRetry.Plugins.Grants[ownerID].CredentialHandles {
			if h == ownedName {
				t.Fatalf("persisted config on disk retained grant handle %q after successful retry", ownedName)
			}
		}
	})

	t.Run("different_profile_name_referencing_same_secret_file_preserved", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			useClientSecret bool
			useClearDoor    bool
		}{
			{name: "bulk_other_profile_SecretFile", useClientSecret: false, useClearDoor: false},
			{name: "bulk_other_profile_ClientSecretFile", useClientSecret: true, useClearDoor: false},
			{name: "clear_other_profile_SecretFile", useClientSecret: false, useClearDoor: true},
			{name: "clear_other_profile_ClientSecretFile", useClientSecret: true, useClearDoor: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
				credsDir := profilesDir(ledgerPath)
				if err := os.MkdirAll(credsDir, 0o700); err != nil {
					t.Fatal(err)
				}
				cfgPath := filepath.Join(dir, "config.json")
				if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				pluginID := "org.example.sharedfile"
				ownedName := keyProfileName(pluginID, "api_key")
				sharedPath := filepath.Join(credsDir, ownedName+".key")
				if err := oauth.WritePrivateFile(sharedPath, []byte("shared-secret-value\n")); err != nil {
					t.Fatal(err)
				}
				otherProf := broker.AuthProfile{Scheme: "bearer", Host: "other.example.test", Port: 443}
				if tc.useClientSecret {
					otherProf.ClientSecretFile = sharedPath
				} else {
					otherProf.SecretFile = sharedPath
				}
				cfg := &Config{
					SourcePath: cfgPath,
					Identity:   IdentityConfig{LedgerPath: ledgerPath},
					Plugins: PluginsConfig{
						AuthProfiles: map[string]broker.AuthProfile{
							ownedName:           {Scheme: "bearer", SecretFile: sharedPath, Host: "api.example.test", Port: 443},
							"independent-other": otherProf,
						},
						Grants: map[string]broker.Grant{
							pluginID: {CredentialHandles: []string{ownedName}, Hosts: []string{"api.example.test:443"}},
						},
						Settings: map[string]map[string]any{
							pluginID: {"api_key": ownedName},
						},
					},
				}
				a := New(cfg)
				if tc.useClearDoor {
					setPlugins(a, []*pluginhost.ActivePlugin{{
						ID:       pluginID,
						Settings: []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
					}})
				}
				owned, _, err := a.ownedPastedKeysFor(a.configSnapshot(), pluginID)
				if err != nil {
					t.Fatalf("ownedPastedKeysFor: %v", err)
				}
				if len(owned) != 0 {
					t.Fatalf("profile sharing %s with another profile name must not be treated as exclusively owned: %+v", tc.name, owned)
				}
				if tc.useClearDoor {
					if err := a.ClearPluginSecret(pluginID, "api_key"); err != nil {
						t.Fatalf("ClearPluginSecret: %v", err)
					}
				} else {
					if err := a.RemovePluginPastedKeys(pluginID); err != nil {
						t.Fatalf("RemovePluginPastedKeys: %v", err)
					}
				}
				raw, err := os.ReadFile(sharedPath)
				if err != nil || string(raw) != "shared-secret-value\n" {
					t.Fatalf("shared credential file was removed or modified: raw=%q err=%v", string(raw), err)
				}
				snap := a.configSnapshot()
				if _, ok := snap.Plugins.AuthProfiles["independent-other"]; !ok {
					t.Fatal("other auth profile disappeared during cleanup")
				}
				if _, ok := snap.Plugins.AuthProfiles[ownedName]; !ok {
					t.Fatal("shared-file profile entry was deleted instead of only unselected")
				}
				if got, ok := snap.Plugins.Settings[pluginID]["api_key"]; ok && got != "" {
					t.Fatalf("expected api_key setting unselected, got %v", got)
				}
			})
		}
	})

	t.Run("concurrent_manual_profile_replacement_and_ordinary_settings_preserved", func(t *testing.T) {
		dir := t.TempDir()
		ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
		credsDir := profilesDir(ledgerPath)
		if err := os.MkdirAll(credsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(dir, "config.json")
		if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pluginID := "org.example.manualrace"
		ownedName := keyProfileName(pluginID, "api_key")
		ownedPath := filepath.Join(credsDir, ownedName+".key")
		if err := oauth.WritePrivateFile(ownedPath, []byte("owned-secret\n")); err != nil {
			t.Fatal(err)
		}
		manualOldPath := filepath.Join(credsDir, "manual-old.key")
		manualNewPath := filepath.Join(credsDir, "manual-new.key")
		studioPath := filepath.Join(credsDir, "studio.key")
		for p, v := range map[string]string{manualOldPath: "old\n", manualNewPath: "new\n", studioPath: "studio\n"} {
			if err := oauth.WritePrivateFile(p, []byte(v)); err != nil {
				t.Fatal(err)
			}
		}
		cfg := &Config{
			SourcePath: cfgPath,
			Identity:   IdentityConfig{LedgerPath: ledgerPath},
			Plugins: PluginsConfig{
				AuthProfiles: map[string]broker.AuthProfile{
					ownedName:    {Scheme: "bearer", SecretFile: ownedPath, Host: "api.example.test", Port: 443},
					"manual-old": {Scheme: "bearer", SecretFile: manualOldPath, Host: "api.example.test", Port: 443},
					"manual-new": {Scheme: "bearer", SecretFile: manualNewPath, Host: "api.example.test", Port: 443},
					"studio":     {Scheme: "bearer", SecretFile: studioPath, Host: "api.example.test", Port: 443},
				},
				Grants: map[string]broker.Grant{
					pluginID: {CredentialHandles: []string{ownedName, "manual-old", "manual-new", "studio"}, Hosts: []string{"api.example.test:443"}},
				},
				Settings: map[string]map[string]any{
					pluginID: {
						"api_key":       ownedName,
						"secondary_key": "manual-old",
						"third_key":     "manual-old",
						"voice":         "studio",
					},
				},
			},
		}
		a := New(cfg)

		setPlugins(a, []*pluginhost.ActivePlugin{{
			ID: pluginID,
			Settings: []pluginhost.SettingDecl{
				{Key: "api_key", Type: pluginhost.SettingSecret},
				{Key: "secondary_key", Type: pluginhost.SettingSecret},
				{Key: "third_key", Type: pluginhost.SettingSecret},
				{Key: "voice", Type: pluginhost.SettingString},
			},
		}})

		a.beforePastedKeyStep = func(step string) {
			if step != "after_owned" {
				return
			}
			a.cfgMu.Lock()
			a.cfg.Plugins.Settings = withSetting(a.cfg.Plugins.Settings, pluginID, "secondary_key", "manual-new")
			a.cfgMu.Unlock()
		}
		if err := a.RemovePluginPastedKeys(pluginID); err != nil {
			t.Fatalf("RemovePluginPastedKeys: %v", err)
		}
		if _, err := os.Stat(ownedPath); !os.IsNotExist(err) {
			t.Fatalf("owned pasted key file should have been removed: err=%v", err)
		}
		snap := a.configSnapshot()
		if got, _ := snap.Plugins.Settings[pluginID]["secondary_key"].(string); got != "manual-new" {
			t.Fatalf("concurrent manual profile replacement was cleared: got %q, want %q", got, "manual-new")
		}
		if got, ok := snap.Plugins.Settings[pluginID]["third_key"]; ok && got != "" {
			t.Fatalf("unchanged declared secret manual profile selection should have been unselected: got %v", got)
		}
		if got, _ := snap.Plugins.Settings[pluginID]["voice"].(string); got != "studio" {
			t.Fatalf("ordinary non-secret setting voice='studio' matching a profile name was erased: got %q", got)
		}
		if _, ok := snap.Plugins.AuthProfiles["manual-old"]; !ok {
			t.Fatal("manual-old profile was removed instead of only unselected")
		}
		if _, ok := snap.Plugins.AuthProfiles["studio"]; !ok {
			t.Fatal("studio profile was removed")
		}
	})

	t.Run("unreadable_unidentified_and_inventory_read_errors_disclosed_honestly", func(t *testing.T) {
		dir := t.TempDir()
		notADir := filepath.Join(dir, "plugins-data-file")
		if err := os.WriteFile(notADir, []byte("not-a-dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		a := New(&Config{SourcePath: filepath.Join(dir, "config.json"), Identity: IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")}})
		a.pluginOpts = &pluginhost.Options{PluginDataDir: notADir}
		_, storedErr := a.pluginStoredViews()
		if storedErr == "" {
			t.Fatal("expected non-empty StoredError when PluginDataDir is not a directory")
		}

		orphanBase := filepath.Join(dir, "plugins-data-orphan")
		orphanLeaf := pluginhost.PluginStorageLeaf("org.example.preexisting.gone")
		orphanDir := filepath.Join(orphanBase, ".by-id", orphanLeaf)
		if err := os.MkdirAll(orphanDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(orphanDir, "state.bin"), []byte("kept-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		aOrphan := New(&Config{SourcePath: filepath.Join(dir, "config.json"), Identity: IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")}})
		aOrphan.pluginOpts = &pluginhost.Options{PluginDataDir: orphanBase}
		views, orphanErr := aOrphan.pluginStoredViews()
		if len(views) != 0 {
			t.Fatalf("unidentified leaf must not guess a plugin ID: views=%+v", views)
		}
		if !strings.Contains(orphanErr, "unidentified retained plugin data") || !strings.Contains(orphanErr, "1 directory") || !strings.Contains(orphanErr, "1 file") {
			t.Fatalf("expected honest unidentified retained-storage disclosure in StoredError, got %q", orphanErr)
		}

		closedDB := filepath.Join(dir, "closed.db")
		st, err := store.New(closedDB)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		aInvErr := New(&Config{
			SourcePath: filepath.Join(dir, "config.json"),
			Plugins: PluginsConfig{
				AuthProfiles: map[string]broker.AuthProfile{
					"org.example.x.api_key": {Scheme: "bearer", SecretFile: filepath.Join(dir, "absent-key")},
				},
				Settings: map[string]map[string]any{
					"org.example.x": {"api_key": "org.example.x.api_key"},
				},
			},
		})
		aInvErr.store = st
		_, invErr := aInvErr.pluginStoredViews()
		if !strings.Contains(invErr, "plugin host receipts could not be read") {
			t.Fatalf("expected receipt-count read error in StoredError, got %q", invErr)
		}
		if !strings.Contains(invErr, "pasted plugin keys could not be inspected") {
			t.Fatalf("expected pasted-key enumeration error in StoredError, got %q", invErr)
		}
	})

	t.Run("same_plugin_two_secret_settings_sharing_one_handle", func(t *testing.T) {
		setup := func(t *testing.T) (*App, string, string, string) {
			t.Helper()
			dir := t.TempDir()
			ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
			credsDir := profilesDir(ledgerPath)
			if err := os.MkdirAll(credsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfgPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			pluginID := "org.example.sameplugin"
			ownedName := keyProfileName(pluginID, "api_key")
			keyPath := filepath.Join(credsDir, ownedName+".key")
			if err := oauth.WritePrivateFile(keyPath, []byte("same-plugin-shared\n")); err != nil {
				t.Fatal(err)
			}
			cfg := &Config{
				SourcePath: cfgPath,
				Identity:   IdentityConfig{LedgerPath: ledgerPath},
				Plugins: PluginsConfig{
					AuthProfiles: map[string]broker.AuthProfile{
						ownedName: {Scheme: "bearer", SecretFile: keyPath, Host: "api.example.test", Port: 443},
					},
					Grants: map[string]broker.Grant{
						pluginID: {CredentialHandles: []string{ownedName}, Hosts: []string{"api.example.test:443"}},
					},
					Settings: map[string]map[string]any{
						pluginID: {
							"api_key":    ownedName,
							"backup_key": ownedName,
						},
					},
				},
			}
			a := New(cfg)
			setPlugins(a, []*pluginhost.ActivePlugin{{
				ID: pluginID,
				Settings: []pluginhost.SettingDecl{
					{Key: "api_key", Type: pluginhost.SettingSecret},
					{Key: "backup_key", Type: pluginhost.SettingSecret},
				},
			}})
			return a, pluginID, ownedName, keyPath
		}

		t.Run("single_clear_preserves_second_setting_profile_grant_and_file", func(t *testing.T) {
			a, pluginID, ownedName, keyPath := setup(t)
			if err := a.ClearPluginSecret(pluginID, "api_key"); err != nil {
				t.Fatalf("ClearPluginSecret(api_key): %v", err)
			}
			raw, err := os.ReadFile(keyPath)
			if err != nil || string(raw) != "same-plugin-shared\n" {
				t.Fatalf("key file lost while backup_key still selects handle: raw=%q err=%v", string(raw), err)
			}
			snap := a.configSnapshot()
			if got, ok := snap.Plugins.Settings[pluginID]["api_key"]; ok && got != "" {
				t.Fatalf("expected api_key cleared, got %v", got)
			}
			if got, _ := snap.Plugins.Settings[pluginID]["backup_key"].(string); got != ownedName {
				t.Fatalf("expected backup_key preserved as %q, got %q", ownedName, got)
			}
			if _, ok := snap.Plugins.AuthProfiles[ownedName]; !ok {
				t.Fatal("auth profile dropped while backup_key still selects it")
			}
			foundGrant := false
			for _, h := range snap.Plugins.Grants[pluginID].CredentialHandles {
				if h == ownedName {
					foundGrant = true
				}
			}
			if !foundGrant {
				t.Fatalf("credential handle grant dropped while backup_key still selects it: %+v", snap.Plugins.Grants[pluginID].CredentialHandles)
			}

			if err := a.RemovePluginPastedKeys(pluginID); err != nil {
				t.Fatalf("subsequent RemovePluginPastedKeys: %v", err)
			}
			if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
				t.Fatalf("key file remained after bulk removal: err=%v", err)
			}
			after := a.configSnapshot()
			if _, ok := after.Plugins.AuthProfiles[ownedName]; ok {
				t.Fatal("auth profile remained after bulk removal")
			}
			if got, ok := after.Plugins.Settings[pluginID]["backup_key"]; ok && got != "" {
				t.Fatalf("dangling backup_key remained after bulk removal: %v", got)
			}
		})

		t.Run("bulk_remove_clears_all_same_plugin_selections_without_dangling_ref", func(t *testing.T) {
			a, pluginID, ownedName, keyPath := setup(t)
			if err := a.RemovePluginPastedKeys(pluginID); err != nil {
				t.Fatalf("RemovePluginPastedKeys: %v", err)
			}
			if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
				t.Fatalf("key file remained after bulk removal: err=%v", err)
			}
			after := a.configSnapshot()
			if _, ok := after.Plugins.AuthProfiles[ownedName]; ok {
				t.Fatal("auth profile remained after bulk removal")
			}
			for _, k := range []string{"api_key", "backup_key"} {
				if got, ok := after.Plugins.Settings[pluginID][k]; ok && got != "" {
					t.Fatalf("dangling setting %s remained after bulk removal: %v", k, got)
				}
			}
			if len(after.Plugins.Grants[pluginID].CredentialHandles) != 0 {
				t.Fatalf("handle grant remained after bulk removal: %+v", after.Plugins.Grants[pluginID].CredentialHandles)
			}
		})

		t.Run("post_uninstall_ordinary_and_active_undeclared_setting_colliding_with_owned_profile_preserved", func(t *testing.T) {

			a, pluginID, ownedName, keyPath := setup(t)
			setPlugins(a, nil)
			a.cfgMu.Lock()
			a.cfg.Plugins.Settings[pluginID] = map[string]any{
				"api_key": ownedName,
				"note":    ownedName,
			}
			a.cfgMu.Unlock()
			snap := a.configSnapshot()
			ps := a.pluginsState(&snap)
			if len(ps.Stored) != 1 || ps.Stored[0].ID != pluginID || ps.Stored[0].PastedKeys != 1 {
				t.Fatalf("expected post-uninstall Stored view to count 1 pasted key, got %+v", ps.Stored)
			}
			if err := a.RemovePluginPastedKeys(pluginID); err != nil {
				t.Fatalf("RemovePluginPastedKeys (post-uninstall): %v", err)
			}
			if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
				t.Fatalf("owned key file remained after post-uninstall bulk removal: err=%v", err)
			}
			after := a.configSnapshot()
			if got, ok := after.Plugins.Settings[pluginID]["api_key"]; ok && got != "" {
				t.Fatalf("canonical api_key should be cleared, got %v", got)
			}
			if got, _ := after.Plugins.Settings[pluginID]["note"].(string); got != ownedName {
				t.Fatalf("ordinary post-uninstall setting colliding with owned profile name was erased: got %q, want %q", got, ownedName)
			}

			a2, pluginID2, ownedName2, keyPath2 := setup(t)
			setPlugins(a2, []*pluginhost.ActivePlugin{{
				ID:       pluginID2,
				Settings: []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			}})
			a2.cfgMu.Lock()
			a2.cfg.Plugins.Settings[pluginID2] = map[string]any{
				"api_key":    ownedName2,
				"extra_note": ownedName2,
			}
			a2.cfgMu.Unlock()
			if err := a2.RemovePluginPastedKeys(pluginID2); err != nil {
				t.Fatalf("RemovePluginPastedKeys (active undeclared): %v", err)
			}
			if _, err := os.Stat(keyPath2); !os.IsNotExist(err) {
				t.Fatalf("owned key file remained: err=%v", err)
			}
			after2 := a2.configSnapshot()
			if got, _ := after2.Plugins.Settings[pluginID2]["extra_note"].(string); got != ownedName2 {
				t.Fatalf("undeclared active setting colliding with owned profile name was erased: got %q, want %q", got, ownedName2)
			}
		})

		t.Run("d485_7_d486_4_both_uninstall_orders_end_in_same_state_with_owner_marker", func(t *testing.T) {
			runOrder := func(t *testing.T, clearPrimaryBeforeUninstall bool) (keyGone, ownerGone, profileGone, grantGone, apiCleared bool, backupVal, noteVal string) {
				t.Helper()
				dir := t.TempDir()
				ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
				credsDir := profilesDir(ledgerPath)
				if err := os.MkdirAll(credsDir, 0o700); err != nil {
					t.Fatal(err)
				}
				cfgPath := filepath.Join(dir, "config.json")
				if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				pluginID := "org.example.orderparity"
				a := New(&Config{
					SourcePath: cfgPath,
					Identity:   IdentityConfig{LedgerPath: ledgerPath},
				})
				setPlugins(a, []*pluginhost.ActivePlugin{{
					ID:           pluginID,
					Capabilities: []string{"net.outbound:api.example.test:443"},
					Settings: []pluginhost.SettingDecl{
						{Key: "api_key", Type: pluginhost.SettingSecret},
						{Key: "backup_key", Type: pluginhost.SettingSecret},
						{Key: "note", Type: pluginhost.SettingString},
					},
				}})
				if err := a.SetPluginSecret(pluginID, "api_key", "sk-parity-secret"); err != nil {
					t.Fatalf("SetPluginSecret: %v", err)
				}
				ownedName := keyProfileName(pluginID, "api_key")
				keyPath := filepath.Join(credsDir, ownedName+".key")
				ownerPath := keyOwnerPath(credsDir, ownedName)
				if _, err := os.Stat(ownerPath); err != nil {
					t.Fatalf("expected sibling .owner marker written by SetPluginSecret: %v", err)
				}

				a.cfgMu.Lock()
				a.cfg.Plugins.Settings = withSetting(a.cfg.Plugins.Settings, pluginID, "backup_key", ownedName)
				a.cfg.Plugins.Settings = withSetting(a.cfg.Plugins.Settings, pluginID, "note", ownedName)
				a.cfgMu.Unlock()

				if clearPrimaryBeforeUninstall {
					if err := a.ClearPluginSecret(pluginID, "api_key"); err != nil {
						t.Fatalf("ClearPluginSecret(api_key): %v", err)
					}
				}

				setPlugins(a, nil)

				snap := a.configSnapshot()
				ps := a.pluginsState(&snap)
				if ps.StoredError != "" {
					t.Fatalf("unexpected StoredError before removal: %q", ps.StoredError)
				}
				if len(ps.Stored) != 1 || ps.Stored[0].ID != pluginID || ps.Stored[0].PastedKeys != 1 ||
					len(ps.Stored[0].PastedKeyNames) != 1 || ps.Stored[0].PastedKeyNames[0] != ownedName {
					t.Fatalf("expected Stored card to list and name %q, got %+v", ownedName, ps.Stored)
				}
				if err := a.RemovePluginPastedKeys(pluginID); err != nil {
					t.Fatalf("RemovePluginPastedKeys: %v", err)
				}
				_, kerr := os.Stat(keyPath)
				_, oerr := os.Stat(ownerPath)
				after := a.configSnapshot()
				_, hasProf := after.Plugins.AuthProfiles[ownedName]
				hasGrant := false
				for _, h := range after.Plugins.Grants[pluginID].CredentialHandles {
					if h == ownedName {
						hasGrant = true
					}
				}
				apiVal, hasAPI := after.Plugins.Settings[pluginID]["api_key"]
				bVal, _ := after.Plugins.Settings[pluginID]["backup_key"].(string)
				nVal, _ := after.Plugins.Settings[pluginID]["note"].(string)
				return os.IsNotExist(kerr), os.IsNotExist(oerr), !hasProf, !hasGrant, (!hasAPI || apiVal == ""), bVal, nVal
			}

			k1, o1, p1, g1, a1, b1, n1 := runOrder(t, true)
			k2, o2, p2, g2, a2, b2, n2 := runOrder(t, false)
			if !(k1 && o1 && p1 && g1 && a1) || !(k2 && o2 && p2 && g2 && a2) {
				t.Fatalf("expected full removal in both orders: order1=(%v,%v,%v,%v,%v) order2=(%v,%v,%v,%v,%v)",
					k1, o1, p1, g1, a1, k2, o2, p2, g2, a2)
			}
			if b1 != b2 || n1 != n2 || n1 == "" {
				t.Fatalf("both orders must end in identical state with untyped settings preserved: order1=(backup=%q,note=%q) order2=(backup=%q,note=%q)",
					b1, n1, b2, n2)
			}
		})

		t.Run("legacy_022_clear_primary_then_uninstall_discloses_unattributed_key", func(t *testing.T) {
			a, pluginID, ownedName, keyPath := setup(t)
			if err := a.ClearPluginSecret(pluginID, "api_key"); err != nil {
				t.Fatalf("ClearPluginSecret(api_key): %v", err)
			}

			setPlugins(a, nil)
			snap := a.configSnapshot()
			ps := a.pluginsState(&snap)
			if !strings.Contains(ps.StoredError, ownedName) || !strings.Contains(ps.StoredError, "unattributed retained key profile") {
				t.Fatalf("expected post-uninstall Stored view to disclose unattributed legacy key %q in StoredError, got %q", ownedName, ps.StoredError)
			}
			err := a.RemovePluginPastedKeys(pluginID)
			if err == nil || !strings.Contains(err.Error(), ownedName) {
				t.Fatalf("expected direct RemovePluginPastedKeys to refuse/disclose unattributed key %q, got err=%v", ownedName, err)
			}
			if raw, rerr := os.ReadFile(keyPath); rerr != nil || string(raw) != "same-plugin-shared\n" {
				t.Fatalf("unattributed legacy key file changed unexpectedly: raw=%q err=%v", string(raw), rerr)
			}
		})

		t.Run("manual_profile_silent_failed_stat_and_corrupt_owner_marker_reported_as_errors", func(t *testing.T) {
			dir := t.TempDir()
			ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
			credsDir := profilesDir(ledgerPath)
			if err := os.MkdirAll(credsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			manualPath := filepath.Join(credsDir, "operator-manual.key")
			if err := oauth.WritePrivateFile(manualPath, []byte("manual-secret\n")); err != nil {
				t.Fatal(err)
			}
			aManual := New(&Config{
				SourcePath: filepath.Join(dir, "manual-config.json"),
				Identity:   IdentityConfig{LedgerPath: ledgerPath},
				Plugins: PluginsConfig{
					AuthProfiles: map[string]broker.AuthProfile{
						"operator-manual": {Scheme: "bearer", SecretFile: manualPath, Host: "api.example.test", Port: 443},
					},
				},
			})
			snap := aManual.configSnapshot()
			ps := aManual.pluginsState(&snap)
			if len(ps.Stored) != 0 || ps.StoredError != "" {
				t.Fatalf("manual profile with no plugin history must produce no Stored row or warning: stored=%+v err=%q", ps.Stored, ps.StoredError)
			}

			badLedger := filepath.Join(dir, "badstat", "data", "ledger.jsonl")
			badCredsParent := filepath.Dir(profilesDir(badLedger))
			if err := os.MkdirAll(badCredsParent, 0o700); err != nil {
				t.Fatal(err)
			}
			badProfName := keyProfileName("org.example.badstat", "api_key")
			badKeyPath := keyStatRefused(t, profilesDir(badLedger), badProfName+".key")
			aBadStat := New(&Config{
				SourcePath: filepath.Join(dir, "badstat-config.json"),
				Identity:   IdentityConfig{LedgerPath: badLedger},
				Plugins: PluginsConfig{
					AuthProfiles: map[string]broker.AuthProfile{
						badProfName: {Scheme: "bearer", SecretFile: badKeyPath, Host: "api.example.test", Port: 443},
					},
					Settings: map[string]map[string]any{
						"org.example.badstat": {"api_key": badProfName},
					},
				},
			})
			badSnap := aBadStat.configSnapshot()
			badPS := aBadStat.pluginsState(&badSnap)
			if len(badPS.Stored) != 0 {
				t.Fatalf("failed stat must not report a key on disk: stored=%+v", badPS.Stored)
			}
			if !strings.Contains(badPS.StoredError, "could not be") {
				t.Fatalf("expected inspection error in StoredError on failed stat, got %q", badPS.StoredError)
			}

			corruptName := keyProfileName("org.example.corrupt", "api_key")
			corruptKey := filepath.Join(credsDir, corruptName+".key")
			if err := oauth.WritePrivateFile(corruptKey, []byte("secret\n")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(keyOwnerPath(credsDir, corruptName), []byte("garbage-not-valid\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			aCorrupt := New(&Config{
				SourcePath: filepath.Join(dir, "corrupt-config.json"),
				Identity:   IdentityConfig{LedgerPath: ledgerPath},
				Plugins: PluginsConfig{
					AuthProfiles: map[string]broker.AuthProfile{
						corruptName: {Scheme: "bearer", SecretFile: corruptKey, Host: "api.example.test", Port: 443},
					},
					Settings: map[string]map[string]any{
						"org.example.corrupt": {"api_key": corruptName},
					},
				},
			})
			cSnap := aCorrupt.configSnapshot()
			cPS := aCorrupt.pluginsState(&cSnap)
			if len(cPS.Stored) != 0 {
				t.Fatalf("corrupt .owner marker must not silently fall back to removable key: stored=%+v", cPS.Stored)
			}
			if !strings.Contains(cPS.StoredError, "pasted key owner marker") {
				t.Fatalf("expected corrupt .owner marker error on Stored card, got %q", cPS.StoredError)
			}
			if err := aCorrupt.RemovePluginPastedKeys("org.example.corrupt"); err == nil {
				t.Fatal("expected RemovePluginPastedKeys to refuse when .owner marker is unreadable/malformed")
			}
			if _, err := os.Stat(corruptKey); err != nil {
				t.Fatalf("key file should remain untouched on corrupt marker refusal: %v", err)
			}
		})

		t.Run("v022_downgrade_clear_reuse_preserves_replacement_while_owned_key_remains_removable", func(t *testing.T) {
			dir := t.TempDir()
			ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
			credsDir := profilesDir(ledgerPath)
			if err := os.MkdirAll(credsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfgPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			pluginA := "org.example.downgraded"
			pluginB := "org.example.untouched"
			a := New(&Config{
				SourcePath: cfgPath,
				Identity:   IdentityConfig{LedgerPath: ledgerPath},
			})
			setPlugins(a, []*pluginhost.ActivePlugin{
				{
					ID:           pluginA,
					Capabilities: []string{"net.outbound:a.example.test:443"},
					Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
				},
				{
					ID:           pluginB,
					Capabilities: []string{"net.outbound:b.example.test:443"},
					Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
				},
			})
			if err := a.SetPluginSecret(pluginA, "api_key", "sk-old-pluginA"); err != nil {
				t.Fatalf("SetPluginSecret A: %v", err)
			}
			if err := a.SetPluginSecret(pluginB, "api_key", "sk-real-pluginB"); err != nil {
				t.Fatalf("SetPluginSecret B: %v", err)
			}
			nameA := keyProfileName(pluginA, "api_key")
			nameB := keyProfileName(pluginB, "api_key")
			pathA := filepath.Join(credsDir, nameA+".key")
			pathB := filepath.Join(credsDir, nameB+".key")
			ownerA := keyOwnerPath(credsDir, nameA)
			ownerB := keyOwnerPath(credsDir, nameB)

			if err := os.Remove(pathA); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(ownerA); err != nil {
				t.Fatalf("expected stale ownerA to survive simulated v0.2.2 clear: %v", err)
			}

			if err := oauth.WritePrivateFile(pathA, []byte("sk-unrelated-replacement\n")); err != nil {
				t.Fatal(err)
			}
			a.cfgMu.Lock()
			a.cfg.Plugins.AuthProfiles[nameA] = broker.AuthProfile{
				Scheme: "bearer", SecretFile: pathA, Host: "replacement.example.test", Port: 443,
			}
			gA := a.cfg.Plugins.Grants[pluginA]
			gA.CredentialHandles = removeAll(gA.CredentialHandles, nameA)
			a.cfg.Plugins.Grants[pluginA] = gA
			a.cfg.Plugins.Settings = withSetting(a.cfg.Plugins.Settings, pluginA, "api_key", "")
			a.cfgMu.Unlock()

			setPlugins(a, nil)
			snap := a.configSnapshot()
			ps := a.pluginsState(&snap)
			if ps.StoredError != "" {
				t.Fatalf("unexpected StoredError after v0.2.2 clear+reuse round-trip: %q", ps.StoredError)
			}
			if len(ps.Stored) != 1 || ps.Stored[0].ID != pluginB || ps.Stored[0].PastedKeys != 1 ||
				len(ps.Stored[0].PastedKeyNames) != 1 || ps.Stored[0].PastedKeyNames[0] != nameB {
				t.Fatalf("expected ONLY untouched pluginB listed with key %q, got %+v", nameB, ps.Stored)
			}

			if err := a.RemovePluginPastedKeys(pluginA); err != nil {
				t.Fatalf("RemovePluginPastedKeys(pluginA): %v", err)
			}
			if raw, err := os.ReadFile(pathA); err != nil || string(raw) != "sk-unrelated-replacement\n" {
				t.Fatalf("unrelated replacement file at pathA was modified or deleted: raw=%q err=%v", string(raw), err)
			}
			if prof, ok := a.configSnapshot().Plugins.AuthProfiles[nameA]; !ok || prof.Host != "replacement.example.test" {
				t.Fatalf("unrelated replacement profile disappeared: %+v", a.configSnapshot().Plugins.AuthProfiles)
			}

			if err := a.RemovePluginPastedKeys(pluginB); err != nil {
				t.Fatalf("RemovePluginPastedKeys(pluginB): %v", err)
			}
			if _, err := os.Stat(pathB); !os.IsNotExist(err) {
				t.Fatalf("pluginB key file remained: err=%v", err)
			}
			if _, err := os.Stat(ownerB); !os.IsNotExist(err) {
				t.Fatalf("pluginB owner marker remained: err=%v", err)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameB]; ok {
				t.Fatal("pluginB auth profile remained after removal")
			}
		})

		newIsolatedKeyApp := func(t *testing.T, active ...*pluginhost.ActivePlugin) (*App, string, string, string) {
			t.Helper()
			dir := t.TempDir()
			ledgerPath := filepath.Join(dir, "data", "ledger.jsonl")
			credsDir := profilesDir(ledgerPath)
			if err := os.MkdirAll(credsDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cfgPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := defaultConfig()
			cfg.SourcePath = cfgPath
			cfg.Identity.LedgerPath = ledgerPath
			app := New(cfg)
			setPlugins(app, active)
			return app, dir, credsDir, cfgPath
		}

		t.Run("mismatched_marker_still_selected_survives_clear_and_bulk_removal", func(t *testing.T) {

			pluginSel := "sel-mismatch"
			activeSel := &pluginhost.ActivePlugin{
				ID:           pluginSel,
				Capabilities: []string{"net.outbound:sel.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			}
			a, _, credsDir, _ := newIsolatedKeyApp(t, activeSel)
			if err := a.SetPluginSecret(pluginSel, "api_key", "sk-original-sel"); err != nil {
				t.Fatalf("SetPluginSecret: %v", err)
			}
			nameSel := keyProfileName(pluginSel, "api_key")
			pathSel := filepath.Join(credsDir, nameSel+".key")
			ownerSel := keyOwnerPath(credsDir, nameSel)
			replacement := "sk-unrelated-replacement-still-selected\n"
			if err := oauth.WritePrivateFile(pathSel, []byte(replacement)); err != nil {
				t.Fatal(err)
			}
			snap := a.configSnapshot()
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameSel, snap); verr != nil || state != keyOwnerMismatch || ownerID != pluginSel {
				t.Fatalf("verifyKeyOwnerMarker = (%q, %v, %v), want (%q, keyOwnerMismatch, nil)", ownerID, state, verr, pluginSel)
			}

			if err := a.SetPluginSecret(pluginSel, "api_key", "sk-should-not-overwrite"); err == nil {
				t.Fatal("SetPluginSecret overwrote a mismatched replacement profile instead of refusing")
			}
			if raw, err := os.ReadFile(pathSel); err != nil || string(raw) != replacement {
				t.Fatalf("replacement file changed after refused SetPluginSecret: raw=%q err=%v", string(raw), err)
			}

			if err := a.ClearPluginSecret(pluginSel, "api_key"); err != nil {
				t.Fatalf("ClearPluginSecret: %v", err)
			}
			if got, _ := a.configSnapshot().Plugins.Settings[pluginSel]["api_key"].(string); got != "" {
				t.Fatalf("setting was not cleared by ClearPluginSecret: %q", got)
			}
			if raw, err := os.ReadFile(pathSel); err != nil || string(raw) != replacement {
				t.Fatalf("ClearPluginSecret deleted or modified mismatched replacement file: raw=%q err=%v", string(raw), err)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameSel]; !ok {
				t.Fatal("ClearPluginSecret deleted mismatched replacement AuthProfile")
			}
			if _, err := os.Stat(ownerSel); err != nil {
				t.Fatalf("ClearPluginSecret deleted owner marker beside preserved replacement: %v", err)
			}

			a.cfgMu.Lock()
			a.cfg.Plugins.Settings = withSetting(a.cfg.Plugins.Settings, pluginSel, "api_key", nameSel)
			a.cfgMu.Unlock()
			setPlugins(a, nil)

			snap = a.configSnapshot()
			if owned, _, oerr := a.ownedPastedKeysFor(snap, pluginSel); oerr != nil || len(owned) != 0 {
				t.Fatalf("ownedPastedKeysFor claimed mismatched replacement as legacy owned: owned=%+v err=%v", owned, oerr)
			}

			if err := a.RemovePluginPastedKeys(pluginSel); err != nil {
				t.Fatalf("RemovePluginPastedKeys: %v", err)
			}
			if got, _ := a.configSnapshot().Plugins.Settings[pluginSel]["api_key"].(string); got != "" {
				t.Fatalf("setting was not unselected by RemovePluginPastedKeys: %q", got)
			}
			if raw, err := os.ReadFile(pathSel); err != nil || string(raw) != replacement {
				t.Fatalf("RemovePluginPastedKeys deleted or modified mismatched replacement file: raw=%q err=%v", string(raw), err)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameSel]; !ok {
				t.Fatal("RemovePluginPastedKeys deleted mismatched replacement AuthProfile")
			}
		})

		t.Run("mixed_valid_key_and_unreadable_marker_reports_outcome_and_recheck_errors", func(t *testing.T) {

			pluginMix := "mix-corrupt"
			a, _, credsDir, _ := newIsolatedKeyApp(t, &pluginhost.ActivePlugin{
				ID:           pluginMix,
				Capabilities: []string{"net.outbound:mix.example.test:443"},
				Settings: []pluginhost.SettingDecl{
					{Key: "api_key", Type: pluginhost.SettingSecret},
					{Key: "backup_key", Type: pluginhost.SettingSecret},
				},
			})
			if err := a.SetPluginSecret(pluginMix, "api_key", "sk-mix-valid"); err != nil {
				t.Fatalf("SetPluginSecret api_key: %v", err)
			}
			if err := a.SetPluginSecret(pluginMix, "backup_key", "sk-mix-corrupt"); err != nil {
				t.Fatalf("SetPluginSecret backup_key: %v", err)
			}
			nameValid := keyProfileName(pluginMix, "api_key")
			nameBad := keyProfileName(pluginMix, "backup_key")
			pathValid := filepath.Join(credsDir, nameValid+".key")
			pathBad := filepath.Join(credsDir, nameBad+".key")
			ownerBad := keyOwnerPath(credsDir, nameBad)
			if err := os.WriteFile(ownerBad, []byte("not-a-valid-owner-marker\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			setPlugins(a, nil)

			err := a.RemovePluginPastedKeys(pluginMix)
			if err == nil {
				t.Fatal("RemovePluginPastedKeys returned nil despite unreadable marker beside valid key")
			}
			if !strings.Contains(err.Error(), "Removed 1 pasted key") || !strings.Contains(err.Error(), nameBad) {
				t.Fatalf("RemovePluginPastedKeys error must report both removal outcome and unreadable marker %q, got: %v", nameBad, err)
			}
			if _, serr := os.Stat(pathValid); !os.IsNotExist(serr) {
				t.Fatalf("valid key file %s was not removed in mixed profile cleanup: %v", pathValid, serr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameValid]; ok {
				t.Fatalf("valid profile %s remained after mixed profile cleanup", nameValid)
			}
			if raw, rerr := os.ReadFile(pathBad); rerr != nil || string(raw) != "sk-mix-corrupt\n" {
				t.Fatalf("unreadable-marker key file %s was touched: raw=%q err=%v", pathBad, string(raw), rerr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameBad]; !ok {
				t.Fatalf("unreadable-marker profile %s disappeared", nameBad)
			}

			pluginRec := "recheck-corrupt"
			aRec, _, credsRec, _ := newIsolatedKeyApp(t, &pluginhost.ActivePlugin{
				ID:           pluginRec,
				Capabilities: []string{"net.outbound:rec.example.test:443"},
				Settings: []pluginhost.SettingDecl{
					{Key: "alpha_key", Type: pluginhost.SettingSecret},
					{Key: "beta_key", Type: pluginhost.SettingSecret},
				},
			})
			if err := aRec.SetPluginSecret(pluginRec, "alpha_key", "sk-rec-alpha"); err != nil {
				t.Fatalf("SetPluginSecret alpha_key: %v", err)
			}
			if err := aRec.SetPluginSecret(pluginRec, "beta_key", "sk-rec-beta"); err != nil {
				t.Fatalf("SetPluginSecret beta_key: %v", err)
			}
			nameAlpha := keyProfileName(pluginRec, "alpha_key")
			nameBeta := keyProfileName(pluginRec, "beta_key")
			pathAlpha := filepath.Join(credsRec, nameAlpha+".key")
			pathBeta := filepath.Join(credsRec, nameBeta+".key")
			ownerBeta := keyOwnerPath(credsRec, nameBeta)
			setPlugins(aRec, nil)

			corrupted := false
			aRec.beforePastedKeyStep = func(step string) {
				if step == "owned" && !corrupted {
					corrupted = true
					_ = os.WriteFile(ownerBeta, []byte("corrupted-mid-loop\n"), 0o600)
				}
			}
			err = aRec.RemovePluginPastedKeys(pluginRec)
			aRec.beforePastedKeyStep = nil
			if err == nil {
				t.Fatal("RemovePluginPastedKeys dropped i > 0 recheck inspection error")
			}
			if !strings.Contains(err.Error(), "Removed 1 pasted key") || !strings.Contains(err.Error(), nameBeta) {
				t.Fatalf("recheck error must name both removal outcome and %q, got: %v", nameBeta, err)
			}
			if _, serr := os.Stat(pathAlpha); !os.IsNotExist(serr) {
				t.Fatalf("alpha key file %s was not removed: %v", pathAlpha, serr)
			}
			if raw, rerr := os.ReadFile(pathBeta); rerr != nil || string(raw) != "sk-rec-beta\n" {
				t.Fatalf("beta key file %s was touched despite mid-loop marker corruption: raw=%q err=%v", pathBeta, string(raw), rerr)
			}
			if _, ok := aRec.configSnapshot().Plugins.AuthProfiles[nameBeta]; !ok {
				t.Fatalf("beta profile %s disappeared despite mid-loop marker corruption", nameBeta)
			}
		})

		t.Run("set_plugin_secret_rotation_conflict_marker_failure_and_persist_rollback", func(t *testing.T) {

			pluginRot := "rot-retry"
			a, dir, credsDir, _ := newIsolatedKeyApp(t, &pluginhost.ActivePlugin{
				ID:           pluginRot,
				Capabilities: []string{"net.outbound:rot.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			})
			if err := a.SetPluginSecret(pluginRot, "api_key", "sk-v1"); err != nil {
				t.Fatalf("initial SetPluginSecret: %v", err)
			}
			nameRot := keyProfileName(pluginRot, "api_key")
			pathRot := filepath.Join(credsDir, nameRot+".key")
			ownerRot := keyOwnerPath(credsDir, nameRot)
			ownerV1, err := os.ReadFile(ownerRot)
			if err != nil {
				t.Fatal(err)
			}

			if err := a.SetPluginSecret(pluginRot, "api_key", "sk-v2"); err != nil {
				t.Fatalf("normal rotation SetPluginSecret: %v", err)
			}
			keyV2, err := os.ReadFile(pathRot)
			if err != nil || string(keyV2) != "sk-v2\n" {
				t.Fatalf("rotated key bytes = %q err=%v, want sk-v2", string(keyV2), err)
			}
			ownerV2, err := os.ReadFile(ownerRot)
			if err != nil {
				t.Fatal(err)
			}
			if string(ownerV2) == string(ownerV1) {
				t.Fatal("normal key rotation did not update the .owner marker digest/salt")
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameRot, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginRot {
				t.Fatalf("after normal rotation verifyKeyOwnerMarker = (%q, %v, %v), want verified for %q", ownerID, state, verr, pluginRot)
			}

			a.beforePastedKeyStep = func(step string) {
				if step == "set_secret" {
					a.cfgMu.Lock()
					a.cfg.Dashboard.Expert = !a.cfg.Dashboard.Expert
					a.cfgMu.Unlock()
				}
			}
			err = a.SetPluginSecret(pluginRot, "api_key", "sk-conflict")
			a.beforePastedKeyStep = nil
			if !errors.Is(err, errConfigMoved) {
				t.Fatalf("expected errConfigMoved on concurrent config edit, got: %v", err)
			}
			if got, rerr := os.ReadFile(pathRot); rerr != nil || string(got) != string(keyV2) {
				t.Fatalf("errConfigMoved modified .key: got=%q want=%q err=%v", string(got), string(keyV2), rerr)
			}
			if got, rerr := os.ReadFile(ownerRot); rerr != nil || string(got) != string(ownerV2) {
				t.Fatalf("errConfigMoved modified .owner: got=%q want=%q err=%v", string(got), string(ownerV2), rerr)
			}

			injected := errors.New("injected marker write error")
			a.writeKeyFile = func(kind, target string, data []byte) error {
				if kind == "owner" {
					return injected
				}
				return oauth.WritePrivateFile(target, data)
			}
			err = a.SetPluginSecret(pluginRot, "api_key", "sk-v3")
			a.writeKeyFile = nil
			if !errors.Is(err, injected) {
				t.Fatalf("expected injected marker-write error, got: %v", err)
			}
			if got, rerr := os.ReadFile(pathRot); rerr != nil || string(got) != string(keyV2) {
				t.Fatalf("marker-write failure did not roll .key back to v2: got=%q want=%q err=%v", string(got), string(keyV2), rerr)
			}
			if got, rerr := os.ReadFile(ownerRot); rerr != nil || string(got) != string(ownerV2) {
				t.Fatalf("marker-write failure modified .owner: got=%q want=%q err=%v", string(got), string(ownerV2), rerr)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameRot, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginRot {
				t.Fatalf("existing key broken after marker-write rollback: (%q, %v, %v)", ownerID, state, verr)
			}

			postPubKeyErr := errors.New("credential published but not durable: key dir sync")
			a.writeKeyFile = func(kind, target string, data []byte) error {
				if werr := oauth.WritePrivateFile(target, data); werr != nil {
					return werr
				}
				if kind == "key" {
					return postPubKeyErr
				}
				return nil
			}
			err = a.SetPluginSecret(pluginRot, "api_key", "sk-v3-postkey")
			a.writeKeyFile = nil
			if !errors.Is(err, postPubKeyErr) {
				t.Fatalf("expected post-publish key error, got: %v", err)
			}
			if got, rerr := os.ReadFile(pathRot); rerr != nil || string(got) != string(keyV2) {
				t.Fatalf("post-publish key error left mismatched .key: got=%q want=%q err=%v", string(got), string(keyV2), rerr)
			}
			if got, rerr := os.ReadFile(ownerRot); rerr != nil || string(got) != string(ownerV2) {
				t.Fatalf("post-publish key error modified .owner: got=%q want=%q err=%v", string(got), string(ownerV2), rerr)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameRot, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginRot {
				t.Fatalf("existing key broken after post-publish key error: (%q, %v, %v)", ownerID, state, verr)
			}

			postPubOwnerErr := errors.New("credential published but not durable: owner dir sync")
			a.writeKeyFile = func(kind, target string, data []byte) error {
				if werr := oauth.WritePrivateFile(target, data); werr != nil {
					return werr
				}
				if kind == "owner" {
					return postPubOwnerErr
				}
				return nil
			}
			err = a.SetPluginSecret(pluginRot, "api_key", "sk-v3-postowner")
			a.writeKeyFile = nil
			if !errors.Is(err, postPubOwnerErr) {
				t.Fatalf("expected post-publish owner error, got: %v", err)
			}
			if got, rerr := os.ReadFile(pathRot); rerr != nil || string(got) != string(keyV2) {
				t.Fatalf("post-publish owner error did not roll .key back to v2: got=%q want=%q err=%v", string(got), string(keyV2), rerr)
			}
			if got, rerr := os.ReadFile(ownerRot); rerr != nil || string(got) != string(ownerV2) {
				t.Fatalf("post-publish owner error left newly published .owner beside rolled-back .key: got=%q want=%q err=%v", string(got), string(ownerV2), rerr)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameRot, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginRot {
				t.Fatalf("existing key broken after post-publish owner error: (%q, %v, %v)", ownerID, state, verr)
			}

			if err := a.SetPluginSecret(pluginRot, "api_key", "sk-v3"); err != nil {
				t.Fatalf("retry SetPluginSecret after marker-write rollback failed: %v", err)
			}
			keyV3, err := os.ReadFile(pathRot)
			if err != nil || string(keyV3) != "sk-v3\n" {
				t.Fatalf("retry key bytes = %q err=%v, want sk-v3", string(keyV3), err)
			}
			ownerV3, err := os.ReadFile(ownerRot)
			if err != nil {
				t.Fatal(err)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameRot, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginRot {
				t.Fatalf("after retry verifyKeyOwnerMarker = (%q, %v, %v), want verified", ownerID, state, verr)
			}

			blocker := filepath.Join(dir, "not-a-dir")
			if err := os.WriteFile(blocker, []byte("file"), 0o600); err != nil {
				t.Fatal(err)
			}
			a.cfgMu.Lock()
			savedSource := a.cfg.SourcePath
			a.cfg.SourcePath = filepath.Join(blocker, "config.json")
			a.cfgMu.Unlock()
			err = a.SetPluginSecret(pluginRot, "api_key", "sk-v4")
			a.cfgMu.Lock()
			a.cfg.SourcePath = savedSource
			a.cfgMu.Unlock()
			if err == nil {
				t.Fatal("expected persist failure with non-directory config parent, got nil")
			}
			if got, rerr := os.ReadFile(pathRot); rerr != nil || string(got) != string(keyV3) {
				t.Fatalf("persist failure did not roll .key back to v3: got=%q want=%q err=%v", string(got), string(keyV3), rerr)
			}
			if got, rerr := os.ReadFile(ownerRot); rerr != nil || string(got) != string(ownerV3) {
				t.Fatalf("persist failure did not roll .owner back to v3: got=%q want=%q err=%v", string(got), string(ownerV3), rerr)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameRot, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginRot {
				t.Fatalf("existing key broken after persist rollback: (%q, %v, %v)", ownerID, state, verr)
			}
			if err := a.SetPluginSecret(pluginRot, "api_key", "sk-v4"); err != nil {
				t.Fatalf("retry SetPluginSecret after persist rollback failed: %v", err)
			}
			if got, rerr := os.ReadFile(pathRot); rerr != nil || string(got) != "sk-v4\n" {
				t.Fatalf("post-persist retry key bytes = %q err=%v, want sk-v4", string(got), rerr)
			}
		})

		t.Run("incomplete_removal_marker_unlink_failure_retries_cleanly_and_protects_replacements", func(t *testing.T) {

			pluginInc := "inc-retry"
			activeInc := &pluginhost.ActivePlugin{
				ID:           pluginInc,
				Capabilities: []string{"net.outbound:inc.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			}
			a, _, credsDir, _ := newIsolatedKeyApp(t, activeInc)
			if err := a.SetPluginSecret(pluginInc, "api_key", "sk-inc-1"); err != nil {
				t.Fatalf("SetPluginSecret: %v", err)
			}
			nameInc := keyProfileName(pluginInc, "api_key")
			pathInc := filepath.Join(credsDir, nameInc+".key")
			ownerInc := keyOwnerPath(credsDir, nameInc)

			unlinkErr := errors.New("injected owner marker unlink error")
			a.removeKeyOwnerMarker = func(string) error { return unlinkErr }
			err := a.ClearPluginSecret(pluginInc, "api_key")
			a.removeKeyOwnerMarker = nil
			if !errors.Is(err, unlinkErr) {
				t.Fatalf("expected injected unlink error from ClearPluginSecret, got: %v", err)
			}
			if _, serr := os.Stat(pathInc); !os.IsNotExist(serr) {
				t.Fatalf("expected .key to be unlinked before .owner failed, stat=%v", serr)
			}
			if _, serr := os.Stat(ownerInc); serr != nil {
				t.Fatalf("expected .owner to remain after failed unlink: %v", serr)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameInc, a.configSnapshot()); verr != nil || state != keyOwnerMissingKey || ownerID != pluginInc {
				t.Fatalf("after failed clear verifyKeyOwnerMarker = (%q, %v, %v), want (%q, keyOwnerMissingKey, nil)", ownerID, state, verr, pluginInc)
			}

			if err := a.SetPluginSecret(pluginInc, "api_key", "sk-inc-2"); err != nil {
				t.Fatalf("SetPluginSecret after incomplete clear failed: %v", err)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameInc, a.configSnapshot()); verr != nil || state != keyOwnerVerified || ownerID != pluginInc {
				t.Fatalf("after re-set verifyKeyOwnerMarker = (%q, %v, %v), want verified", ownerID, state, verr)
			}

			a.removeKeyOwnerMarker = func(string) error { return unlinkErr }
			err = a.ClearPluginSecret(pluginInc, "api_key")
			a.removeKeyOwnerMarker = nil
			if !errors.Is(err, unlinkErr) {
				t.Fatalf("expected injected unlink error on second ClearPluginSecret, got: %v", err)
			}
			if err := a.ClearPluginSecret(pluginInc, "api_key"); err != nil {
				t.Fatalf("retry ClearPluginSecret failed: %v", err)
			}
			if _, serr := os.Stat(ownerInc); !os.IsNotExist(serr) {
				t.Fatalf("dangling .owner marker remained after ClearPluginSecret retry: %v", serr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameInc]; ok {
				t.Fatal("dangling AuthProfile remained after ClearPluginSecret retry")
			}
			if got, _ := a.configSnapshot().Plugins.Settings[pluginInc]["api_key"].(string); got != "" {
				t.Fatalf("setting remained after ClearPluginSecret retry: %q", got)
			}

			if err := a.SetPluginSecret(pluginInc, "api_key", "sk-inc-3"); err != nil {
				t.Fatalf("SetPluginSecret 3: %v", err)
			}
			setPlugins(a, nil)
			a.removeKeyOwnerMarker = func(string) error { return unlinkErr }
			err = a.RemovePluginPastedKeys(pluginInc)
			a.removeKeyOwnerMarker = nil
			if !errors.Is(err, unlinkErr) {
				t.Fatalf("expected injected unlink error from RemovePluginPastedKeys, got: %v", err)
			}
			snap := a.configSnapshot()
			ps := a.pluginsState(&snap)
			foundInc := false
			for _, sv := range ps.Stored {
				if sv.ID == pluginInc && sv.PastedKeys == 1 && len(sv.PastedKeyNames) == 1 && sv.PastedKeyNames[0] == nameInc {
					foundInc = true
				}
			}
			if !foundInc {
				t.Fatalf("incomplete removal for %s vanished from Stored card before retry: %+v", pluginInc, ps.Stored)
			}
			if err := a.RemovePluginPastedKeys(pluginInc); err != nil {
				t.Fatalf("retry RemovePluginPastedKeys failed: %v", err)
			}
			if _, serr := os.Stat(ownerInc); !os.IsNotExist(serr) {
				t.Fatalf("dangling .owner marker remained after RemovePluginPastedKeys retry: %v", serr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameInc]; ok {
				t.Fatal("dangling AuthProfile remained after RemovePluginPastedKeys retry")
			}

			setPlugins(a, []*pluginhost.ActivePlugin{activeInc})
			if err := a.SetPluginSecret(pluginInc, "api_key", "sk-inc-4"); err != nil {
				t.Fatalf("SetPluginSecret 4: %v", err)
			}
			setPlugins(a, nil)
			a.removeKeyOwnerMarker = func(string) error { return unlinkErr }
			err = a.RemovePluginPastedKeys(pluginInc)
			a.removeKeyOwnerMarker = nil
			if !errors.Is(err, unlinkErr) {
				t.Fatalf("expected injected unlink error before replacement check, got: %v", err)
			}
			otherFile := "sk-someone-elses-replacement-file\n"
			if err := oauth.WritePrivateFile(pathInc, []byte(otherFile)); err != nil {
				t.Fatal(err)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameInc, a.configSnapshot()); verr != nil || state != keyOwnerMismatch || ownerID != pluginInc {
				t.Fatalf("after replacement file placed verifyKeyOwnerMarker = (%q, %v, %v), want keyOwnerMismatch", ownerID, state, verr)
			}
			if err := a.RemovePluginPastedKeys(pluginInc); err != nil {
				t.Fatalf("RemovePluginPastedKeys after replacement file placed: %v", err)
			}
			if got, rerr := os.ReadFile(pathInc); rerr != nil || string(got) != otherFile {
				t.Fatalf("retry deleted or modified replacement file placed during incomplete-removal window: got=%q err=%v", string(got), rerr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameInc]; !ok {
				t.Fatal("retry deleted AuthProfile beside replacement file")
			}
		})

		t.Run("removal_config_save_failure_preserves_ownership_for_retry_and_restart", func(t *testing.T) {

			pluginSave := "save-fail-retry"
			activeSave := &pluginhost.ActivePlugin{
				ID:           pluginSave,
				Capabilities: []string{"net.outbound:savefail.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			}
			a, dir, credsDir, realSource := newIsolatedKeyApp(t, activeSave)
			if err := a.SetPluginSecret(pluginSave, "api_key", "sk-save-fail-1"); err != nil {
				t.Fatalf("SetPluginSecret: %v", err)
			}
			nameSave := keyProfileName(pluginSave, "api_key")
			pathSave := filepath.Join(credsDir, nameSave+".key")
			ownerSave := keyOwnerPath(credsDir, nameSave)

			origSnap := a.configSnapshot()
			if err := a.commitConfig(origSnap, func(c *Config) {
				c.Plugins.Settings = withSetting(c.Plugins.Settings, pluginSave, "api_key", "")
			}, nil, nil); err != nil {
				t.Fatalf("clear primary setting: %v", err)
			}
			setPlugins(a, nil)

			saveBlocker := filepath.Join(dir, "save-fail-blocker")
			if err := os.WriteFile(saveBlocker, []byte("not-a-dir"), 0o600); err != nil {
				t.Fatal(err)
			}
			a.cfgMu.Lock()
			a.cfg.SourcePath = filepath.Join(saveBlocker, "config.json")
			a.cfgMu.Unlock()
			err := a.RemovePluginPastedKeys(pluginSave)
			a.cfgMu.Lock()
			a.cfg.SourcePath = realSource
			a.cfgMu.Unlock()
			if err == nil {
				t.Fatal("expected config-save error from RemovePluginPastedKeys, got nil")
			}
			if _, serr := os.Stat(pathSave); !os.IsNotExist(serr) {
				t.Fatalf("wiped secret .key must not be rewritten on save failure: stat=%v", serr)
			}
			if _, serr := os.Stat(ownerSave); serr != nil {
				t.Fatalf("rollback failed to preserve .owner marker across config-save failure: %v", serr)
			}
			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameSave, a.configSnapshot()); verr != nil || state != keyOwnerMissingKey || ownerID != pluginSave {
				t.Fatalf("after save-failure rollback verifyKeyOwnerMarker = (%q, %v, %v), want (%q, keyOwnerMissingKey, nil)", ownerID, state, verr, pluginSave)
			}

			reloaded, rerr := ReadConfig(realSource)
			if rerr != nil {
				t.Fatalf("ReadConfig after save failure: %v", rerr)
			}
			reloaded.SourcePath = realSource
			reloaded.Identity.LedgerPath = a.configSnapshot().Identity.LedgerPath
			aRestart := New(reloaded)

			rSnap := aRestart.configSnapshot()
			if _, ok := rSnap.Plugins.AuthProfiles[nameSave]; !ok {
				t.Fatal("persisted config lost AuthProfile before retry")
			}
			rPS := aRestart.pluginsState(&rSnap)
			foundAfterRestart := false
			for _, sv := range rPS.Stored {
				if sv.ID == pluginSave && sv.PastedKeys == 1 && len(sv.PastedKeyNames) == 1 && sv.PastedKeyNames[0] == nameSave {
					foundAfterRestart = true
				}
			}
			if !foundAfterRestart {
				t.Fatalf("after restart Stored view missed grant-only key %q for %s: %+v", nameSave, pluginSave, rPS.Stored)
			}
			if err := aRestart.RemovePluginPastedKeys(pluginSave); err != nil {
				t.Fatalf("retry RemovePluginPastedKeys after restart failed: %v", err)
			}
			if _, serr := os.Stat(ownerSave); !os.IsNotExist(serr) {
				t.Fatalf(".owner marker remained after post-restart retry: %v", serr)
			}

			persistedAfter, rerr := ReadConfig(realSource)
			if rerr != nil {
				t.Fatalf("ReadConfig after retry: %v", rerr)
			}
			if _, ok := persistedAfter.Plugins.AuthProfiles[nameSave]; ok {
				t.Fatalf("persisted AuthProfile %q remained after retry", nameSave)
			}
			for _, h := range persistedAfter.Plugins.Grants[pluginSave].CredentialHandles {
				if h == nameSave {
					t.Fatalf("persisted grant handle %q remained after retry", nameSave)
				}
			}

			pluginLegSave := "legacy-save-fail"
			aLeg, dirLeg, credsLeg, legSource := newIsolatedKeyApp(t, &pluginhost.ActivePlugin{
				ID:           pluginLegSave,
				Capabilities: []string{"net.outbound:legsave.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			})
			if err := aLeg.SetPluginSecret(pluginLegSave, "api_key", "sk-leg-save-1"); err != nil {
				t.Fatalf("SetPluginSecret legacy: %v", err)
			}
			nameLeg := keyProfileName(pluginLegSave, "api_key")
			ownerLeg := keyOwnerPath(credsLeg, nameLeg)
			if err := os.Remove(ownerLeg); err != nil {
				t.Fatal(err)
			}
			setPlugins(aLeg, nil)
			legBlocker := filepath.Join(dirLeg, "leg-blocker")
			if err := os.WriteFile(legBlocker, []byte("not-a-dir"), 0o600); err != nil {
				t.Fatal(err)
			}
			aLeg.cfgMu.Lock()
			aLeg.cfg.SourcePath = filepath.Join(legBlocker, "config.json")
			aLeg.cfgMu.Unlock()
			err = aLeg.RemovePluginPastedKeys(pluginLegSave)
			aLeg.cfgMu.Lock()
			aLeg.cfg.SourcePath = legSource
			aLeg.cfgMu.Unlock()
			if err == nil {
				t.Fatal("expected config-save error for legacy key removal, got nil")
			}
			if err := aLeg.RemovePluginPastedKeys(pluginLegSave); err != nil {
				t.Fatalf("retry RemovePluginPastedKeys for legacy key failed: %v", err)
			}
			if _, serr := os.Stat(ownerLeg); !os.IsNotExist(serr) {
				t.Fatalf("legacy rollback .owner remained after retry: %v", serr)
			}
			if _, ok := aLeg.configSnapshot().Plugins.AuthProfiles[nameLeg]; ok {
				t.Fatalf("legacy AuthProfile %q remained after retry", nameLeg)
			}
		})

		t.Run("dangling_symlink_replacement_survives_set_clear_and_bulk_removal", func(t *testing.T) {

			pluginSym := "sym-mismatch"
			activeSym := &pluginhost.ActivePlugin{
				ID:           pluginSym,
				Capabilities: []string{"net.outbound:sym.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			}
			a, dir, credsDir, _ := newIsolatedKeyApp(t, activeSym)
			if err := a.SetPluginSecret(pluginSym, "api_key", "sk-sym-orig"); err != nil {
				t.Fatalf("SetPluginSecret: %v", err)
			}
			nameSym := keyProfileName(pluginSym, "api_key")
			pathSym := filepath.Join(credsDir, nameSym+".key")
			if err := os.Remove(pathSym); err != nil {
				t.Fatal(err)
			}
			danglingTarget := filepath.Join(dir, "dangling-target-does-not-exist.key")
			if err := os.Symlink(danglingTarget, pathSym); err != nil {
				t.Skipf("symlink creation unsupported: %v", err)
			}

			if ownerID, state, verr := verifyKeyOwnerMarker(credsDir, nameSym, a.configSnapshot()); verr != nil || state != keyOwnerMismatch || ownerID != pluginSym {
				t.Fatalf("dangling symlink verifyKeyOwnerMarker = (%q, %v, %v), want (%q, keyOwnerMismatch, nil)", ownerID, state, verr, pluginSym)
			}
			if err := a.SetPluginSecret(pluginSym, "api_key", "sk-clobber-sym"); err == nil {
				t.Fatal("SetPluginSecret overwrote a dangling symlink replacement")
			}
			if gotTarget, rerr := os.Readlink(pathSym); rerr != nil || gotTarget != danglingTarget {
				t.Fatalf("dangling symlink altered after refused SetPluginSecret: target=%q err=%v", gotTarget, rerr)
			}
			if err := a.ClearPluginSecret(pluginSym, "api_key"); err != nil {
				t.Fatalf("ClearPluginSecret on dangling symlink: %v", err)
			}
			if gotTarget, rerr := os.Readlink(pathSym); rerr != nil || gotTarget != danglingTarget {
				t.Fatalf("ClearPluginSecret unlinked or altered dangling symlink: target=%q err=%v", gotTarget, rerr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameSym]; !ok {
				t.Fatal("ClearPluginSecret deleted AuthProfile beside dangling symlink")
			}

			a.cfgMu.Lock()
			a.cfg.Plugins.Settings = withSetting(a.cfg.Plugins.Settings, pluginSym, "api_key", nameSym)
			a.cfgMu.Unlock()
			setPlugins(a, nil)
			if err := a.RemovePluginPastedKeys(pluginSym); err != nil {
				t.Fatalf("RemovePluginPastedKeys on dangling symlink: %v", err)
			}
			if gotTarget, rerr := os.Readlink(pathSym); rerr != nil || gotTarget != danglingTarget {
				t.Fatalf("RemovePluginPastedKeys unlinked or altered dangling symlink: target=%q err=%v", gotTarget, rerr)
			}
			if _, ok := a.configSnapshot().Plugins.AuthProfiles[nameSym]; !ok {
				t.Fatal("RemovePluginPastedKeys deleted AuthProfile beside dangling symlink")
			}

			pluginLegSym := "leg-sym-mismatch"
			activeLegSym := &pluginhost.ActivePlugin{
				ID:           pluginLegSym,
				Capabilities: []string{"net.outbound:legsym.example.test:443"},
				Settings:     []pluginhost.SettingDecl{{Key: "api_key", Type: pluginhost.SettingSecret}},
			}
			aLeg, dirLeg, credsLeg, _ := newIsolatedKeyApp(t, activeLegSym)
			if err := aLeg.SetPluginSecret(pluginLegSym, "api_key", "sk-leg-sym-orig"); err != nil {
				t.Fatalf("SetPluginSecret legacy symlink: %v", err)
			}
			nameLegSym := keyProfileName(pluginLegSym, "api_key")
			pathLegSym := filepath.Join(credsLeg, nameLegSym+".key")
			ownerLegSym := keyOwnerPath(credsLeg, nameLegSym)
			if err := os.Remove(ownerLegSym); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(pathLegSym); err != nil {
				t.Fatal(err)
			}
			legTarget := filepath.Join(dirLeg, "legacy-dangling-target.key")
			if err := os.Symlink(legTarget, pathLegSym); err != nil {
				t.Skipf("symlink creation unsupported: %v", err)
			}
			if _, state, verr := verifyKeyOwnerMarker(credsLeg, nameLegSym, aLeg.configSnapshot()); verr != nil || state != keyOwnerAbsent {
				t.Fatalf("legacy markerless verifyKeyOwnerMarker = (%v, %v), want keyOwnerAbsent", state, verr)
			}
			if err := aLeg.SetPluginSecret(pluginLegSym, "api_key", "sk-clobber-leg-sym"); err == nil {
				t.Fatal("SetPluginSecret overwrote a markerless legacy dangling symlink")
			}
			if gotTarget, rerr := os.Readlink(pathLegSym); rerr != nil || gotTarget != legTarget {
				t.Fatalf("legacy dangling symlink altered after refused SetPluginSecret: target=%q err=%v", gotTarget, rerr)
			}
			if err := aLeg.ClearPluginSecret(pluginLegSym, "api_key"); err != nil {
				t.Fatalf("ClearPluginSecret on legacy dangling symlink: %v", err)
			}
			if gotTarget, rerr := os.Readlink(pathLegSym); rerr != nil || gotTarget != legTarget {
				t.Fatalf("ClearPluginSecret unlinked or altered legacy dangling symlink: target=%q err=%v", gotTarget, rerr)
			}
			if _, ok := aLeg.configSnapshot().Plugins.AuthProfiles[nameLegSym]; !ok {
				t.Fatal("ClearPluginSecret deleted AuthProfile beside legacy dangling symlink")
			}
			aLeg.cfgMu.Lock()
			aLeg.cfg.Plugins.Settings = withSetting(aLeg.cfg.Plugins.Settings, pluginLegSym, "api_key", nameLegSym)
			aLeg.cfgMu.Unlock()
			setPlugins(aLeg, nil)
			if err := aLeg.RemovePluginPastedKeys(pluginLegSym); err != nil {
				t.Fatalf("RemovePluginPastedKeys on legacy dangling symlink: %v", err)
			}
			if gotTarget, rerr := os.Readlink(pathLegSym); rerr != nil || gotTarget != legTarget {
				t.Fatalf("RemovePluginPastedKeys unlinked or altered legacy dangling symlink: target=%q err=%v", gotTarget, rerr)
			}
			if _, ok := aLeg.configSnapshot().Plugins.AuthProfiles[nameLegSym]; !ok {
				t.Fatal("RemovePluginPastedKeys deleted AuthProfile beside legacy dangling symlink")
			}
		})
	})
}

func TestH10S21PluginDataPartialMarkerFailureReportsActualRemovalAndRetry(t *testing.T) {
	dir := t.TempDir()
	a := New(&Config{
		Identity: IdentityConfig{
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		},
		Tools: ToolsConfig{CWD: dir},
	})
	changedCalls := 0
	a.onPluginsChanged = func() { changedCalls++ }
	t.Chdir(dir)

	const pluginID = "org.example.partial.marker"
	dataBase := filepath.Join(dir, "plugins-data")
	leaf := pluginhost.PluginStorageLeaf(pluginID)
	leafDir := filepath.Join(dataBase, ".by-id", leaf)
	markerPath := leafDir + ".id"
	if err := os.MkdirAll(filepath.Join(leafDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leafDir, "state.json"), []byte("1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leafDir, "sub", "cache.bin"), []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(markerPath, 0o700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(markerPath, "hold")
	if err := os.WriteFile(blocker, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := a.RemovePluginData(pluginID)
	if err == nil {
		t.Fatal("RemovePluginData returned nil despite owner marker unlink failure")
	}
	if _, serr := os.Lstat(leafDir); !os.IsNotExist(serr) {
		t.Fatalf("expected nonempty data dir removed on disk before marker failure, err=%v", serr)
	}
	if _, serr := os.Lstat(markerPath); serr != nil {
		t.Fatalf("expected blocked owner marker to remain pending on disk, err=%v", serr)
	}
	if strings.Contains(err.Error(), "were not removed") {
		t.Fatalf("RemovePluginData falsely told operator data files were not removed after deleting them: %v", err)
	}
	if !strings.Contains(err.Error(), "2 files, 14 bytes") {
		t.Fatalf("RemovePluginData error omitted actual removed counts (2 files, 14 bytes): %v", err)
	}
	said1 := a.storedRemoved.Load()
	if said1 == nil || !strings.Contains(*said1, "2 files, 14 bytes") {
		t.Fatalf("storedRemoved not updated with confirmed partial removal: %v", said1)
	}
	if changedCalls != 1 {
		t.Fatalf("expected pluginsChanged called after partial data removal, got %d", changedCalls)
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(markerPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte(pluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.RemovePluginData(pluginID); err != nil {
		t.Fatalf("retry RemovePluginData after unblocking owner marker failed: %v", err)
	}
	if _, serr := os.Lstat(markerPath); !os.IsNotExist(serr) {
		t.Fatalf("expected remaining owner marker removed on retry, err=%v", serr)
	}
	said2 := a.storedRemoved.Load()
	if said2 == nil || strings.Contains(*said2, "nothing was removed") {
		t.Fatalf("retry falsely reported nothing was removed after deleting remaining owner marker: %v", said2)
	}
	if !strings.Contains(*said2, "owner marker") {
		t.Fatalf("retry response did not report remaining owner marker cleanup: %q", *said2)
	}
	if changedCalls != 2 {
		t.Fatalf("expected pluginsChanged called after retry marker cleanup, got %d", changedCalls)
	}
}

func TestH10S21PluginDataRecoveryPathsOrphanMarkerRetryPartialRemoveAllAndSyncRetry(t *testing.T) {
	t.Run("orphan_marker_retry_preserved_across_reopen_for_data_only_plugin", func(t *testing.T) {
		staticDir, err := filepath.Abs(filepath.Join("..", "dashboard", "static"))
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		cfg := &Config{
			Identity: IdentityConfig{
				LedgerPath: filepath.Join(dir, "ledger.jsonl"),
				DBPath:     filepath.Join(dir, "aii.db"),
			},
			Tools: ToolsConfig{CWD: dir},
		}
		a := New(cfg)
		t.Chdir(dir)

		const pluginID = "org.example.dataonly.marker"
		dataBase := filepath.Join(dir, "plugins-data")
		leaf := pluginhost.PluginStorageLeaf(pluginID)
		leafDir := filepath.Join(dataBase, ".by-id", leaf)
		markerPath := leafDir + ".id"
		if err := os.MkdirAll(leafDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(leafDir, "only.dat"), []byte("12345"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(markerPath, []byte(pluginID+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		changed := 0
		a.onPluginsChanged = func() { changed++ }
		a.removePluginData = func(ctx context.Context, base, id string) (pluginhost.PluginDataRemoval, error) {
			if err := os.RemoveAll(leafDir); err != nil {
				t.Fatal(err)
			}
			return pluginhost.PluginDataRemoval{Files: 1, Bytes: 5, DataRemoved: true, MarkerRemoved: false},
				errors.New("remove plugin data owner marker: injected EIO")
		}

		err = a.RemovePluginData(pluginID)
		if err == nil || strings.Contains(err.Error(), "were not removed") || !strings.Contains(err.Error(), "1 file, 5 bytes") {
			t.Fatalf("first RemovePluginData: got err=%v", err)
		}
		if changed != 1 {
			t.Fatalf("expected pluginsChanged after partial removal, got %d", changed)
		}

		var reopenedPS dashboard.PluginsState
		for label, host := range map[string]*App{"same_app": a, "reopened_app": New(cfg)} {
			snap := host.configSnapshot()
			ps := host.pluginsState(&snap)
			if len(ps.Stored) != 1 {
				t.Fatalf("%s: expected 1 Stored row for data-only plugin with pending marker, got %+v (err=%q)", label, ps.Stored, ps.StoredError)
			}
			v := ps.Stored[0]
			if v.ID != pluginID || v.DataFiles != 0 || v.DataBytes != 0 || !v.DataMarkerPending {
				t.Fatalf("%s: unexpected Stored view for pending marker: %+v", label, v)
			}
			if label == "reopened_app" {
				reopenedPS = ps
			}
		}

		_, confirms, actions := runRenderedStoredAction(t, staticDir, reopenedPS, "data")
		if len(confirms) != 1 || !strings.Contains(confirms[0], "owner marker") {
			t.Fatalf("reopened marker-only confirmation mismatch: %v", confirms)
		}
		if len(actions) != 1 || actions[0].Action != "remove_data_marker" || actions[0].ID != pluginID {
			t.Fatalf("reopened marker-only rendered action mismatch: %+v", actions)
		}

		a.removePluginData = nil
		h := &dashboard.WSHandler{}
		a.wirePluginHooks(h)
		if err := h.PluginAct(actions[0]); err != nil {
			t.Fatalf("retry via rendered remove_data_marker failed: %v", err)
		}
		if _, serr := os.Lstat(markerPath); !os.IsNotExist(serr) {
			t.Fatalf("expected remaining marker removed on retry, err=%v", serr)
		}
		if said := a.storedRemoved.Load(); said == nil || strings.Contains(*said, "nothing was removed") || !strings.Contains(*said, "owner marker") {
			t.Fatalf("retry storedRemoved = %v, want owner marker cleanup message", said)
		}
		snapAfter := a.configSnapshot()
		if ps := a.pluginsState(&snapAfter); len(ps.Stored) != 0 {
			t.Fatalf("expected Stored empty after marker retry completed, got %+v", ps.Stored)
		}
	})

	t.Run("partial_removeall_one_child_removed_one_retained", func(t *testing.T) {
		dir := t.TempDir()
		a := New(&Config{
			Identity: IdentityConfig{
				LedgerPath: filepath.Join(dir, "ledger.jsonl"),
				DBPath:     filepath.Join(dir, "aii.db"),
			},
			Tools: ToolsConfig{CWD: dir},
		})
		t.Chdir(dir)

		const pluginID = "org.example.partial.children"
		dataBase := filepath.Join(dir, "plugins-data")
		leaf := pluginhost.PluginStorageLeaf(pluginID)
		leafDir := filepath.Join(dataBase, ".by-id", leaf)
		if err := os.MkdirAll(leafDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(leafDir+".id", []byte(pluginID+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gonePath := filepath.Join(leafDir, "gone.txt")
		keptPath := filepath.Join(leafDir, "kept.txt")
		if err := os.WriteFile(gonePath, []byte("delete"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keptPath, []byte("keep-data"), 0o600); err != nil {
			t.Fatal(err)
		}

		changed := 0
		a.onPluginsChanged = func() { changed++ }
		a.removePluginData = func(ctx context.Context, base, id string) (pluginhost.PluginDataRemoval, error) {
			if err := os.Remove(gonePath); err != nil {
				t.Fatal(err)
			}
			remFiles, remBytes, err := pluginhost.PluginDataUsage(base, id)
			if err != nil {
				t.Fatal(err)
			}
			return pluginhost.PluginDataRemoval{
				Files:              1,
				Bytes:              6,
				RemainingFiles:     remFiles,
				RemainingBytes:     remBytes,
				PartialDataRemoval: true,
			}, errors.New("remove plugin data directory (incomplete): injected EPERM on kept.txt")
		}

		err := a.RemovePluginData(pluginID)
		if err == nil {
			t.Fatal("expected incomplete removal error")
		}
		if strings.Contains(err.Error(), "were not removed") {
			t.Fatalf("partial RemoveAll falsely claimed data files were not removed: %v", err)
		}
		if !strings.Contains(err.Error(), "incomplete") || !strings.Contains(err.Error(), "1 file, 6 bytes") || !strings.Contains(err.Error(), "1 file, 9 bytes remain") {
			t.Fatalf("partial RemoveAll error did not match removed/retained counts: %v", err)
		}
		if _, serr := os.Lstat(gonePath); !os.IsNotExist(serr) {
			t.Fatalf("expected gone.txt removed on disk, err=%v", serr)
		}
		if raw, rerr := os.ReadFile(keptPath); rerr != nil || string(raw) != "keep-data" {
			t.Fatalf("expected kept.txt retained on disk, got raw=%q err=%v", string(raw), rerr)
		}
		if changed != 1 {
			t.Fatalf("expected pluginsChanged called on partial RemoveAll, got %d", changed)
		}
		snapPartial := a.configSnapshot()
		ps := a.pluginsState(&snapPartial)
		if len(ps.Stored) != 1 || ps.Stored[0].DataFiles != 1 || ps.Stored[0].DataBytes != 9 {
			t.Fatalf("refreshed view does not match retained directory contents: %+v", ps.Stored)
		}
	})

	t.Run("persistent_sync_failure_reports_on_retry", func(t *testing.T) {
		staticDir, err := filepath.Abs(filepath.Join("..", "dashboard", "static"))
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		a := New(&Config{
			Identity: IdentityConfig{
				LedgerPath: filepath.Join(dir, "ledger.jsonl"),
				DBPath:     filepath.Join(dir, "aii.db"),
			},
			Tools: ToolsConfig{CWD: dir},
		})
		t.Chdir(dir)

		const pluginID = "org.example.sync.retry"
		a.removePluginData = func(ctx context.Context, base, id string) (pluginhost.PluginDataRemoval, error) {
			return pluginhost.PluginDataRemoval{Files: 1, Bytes: 3, DataRemoved: true, MarkerRemoved: true, SyncFailed: true},
				errors.New("sync plugin data directory .by-id: injected sync EIO")
		}
		syncCalls := 0
		a.syncPluginDataDir = func(base string) error {
			syncCalls++
			if syncCalls == 1 {
				return errors.New("sync plugin data directory .by-id: persistent sync EIO")
			}
			return nil
		}

		err1 := a.RemovePluginData(pluginID)
		if err1 == nil || strings.Contains(err1.Error(), "were not removed") || !strings.Contains(err1.Error(), "1 file, 3 bytes") {
			t.Fatalf("attempt 1 sync failure: %v", err1)
		}
		snap1 := a.configSnapshot()
		ps1 := a.pluginsState(&snap1)
		if len(ps1.Stored) != 0 || !ps1.StoredDataSyncPending {
			t.Fatalf("after post-unlink sync failure expected empty Stored + StoredDataSyncPending=true, got %+v", ps1)
		}
		_, _, syncActs1 := runRenderedStoredAction(t, staticDir, ps1, "sync")
		if len(syncActs1) != 1 || syncActs1[0].Action != "sync_data_dir" {
			t.Fatalf("rendered sync retry action mismatch: %+v", syncActs1)
		}

		h := &dashboard.WSHandler{}
		a.wirePluginHooks(h)
		if err2 := h.PluginAct(syncActs1[0]); err2 == nil || !strings.Contains(err2.Error(), "persistent sync EIO") {
			t.Fatalf("attempt 2 persistent sync failure: got %v", err2)
		}
		snap2 := a.configSnapshot()
		ps2 := a.pluginsState(&snap2)
		if !ps2.StoredDataSyncPending {
			t.Fatal("StoredDataSyncPending cleared despite persistent sync failure")
		}
		_, _, syncActs2 := runRenderedStoredAction(t, staticDir, ps2, "sync")
		if len(syncActs2) != 1 || syncActs2[0].Action != "sync_data_dir" {
			t.Fatalf("rendered sync retry button disappeared after persistent failure: %+v", syncActs2)
		}

		if err3 := h.PluginAct(syncActs2[0]); err3 != nil {
			t.Fatalf("attempt 3 sync retry after recovery failed: %v", err3)
		}
		snap3 := a.configSnapshot()
		ps3 := a.pluginsState(&snap3)
		if ps3.StoredDataSyncPending {
			t.Fatal("StoredDataSyncPending remained true after successful sync")
		}
		html3, _, _ := runRenderedStoredAction(t, staticDir, ps3, "none")
		if strings.Contains(html3, "data-stored-sync-data") {
			t.Fatalf("sync retry button remained rendered after successful sync: %s", html3)
		}

		completedStatus := ps3.StoredRemoved
		callsBefore := syncCalls
		if err4 := h.PluginAct(syncActs2[0]); err4 != nil {
			t.Fatalf("stale duplicate sync_data_dir after completion returned error: %v", err4)
		}
		if syncCalls != callsBefore {
			t.Fatalf("stale duplicate sync_data_dir issued a new sync (calls %d -> %d)", callsBefore, syncCalls)
		}
		snap4 := a.configSnapshot()
		ps4 := a.pluginsState(&snap4)
		if ps4.StoredDataSyncPending || ps4.StoredRemoved != completedStatus {
			t.Fatalf("stale duplicate sync_data_dir mutated completed state: pending=%v status=%q (want false, %q)", ps4.StoredDataSyncPending, ps4.StoredRemoved, completedStatus)
		}
	})
}

func TestH10S21SyncRetryRefusesMovedOrMissingRoot(t *testing.T) {
	staticDir, err := filepath.Abs(filepath.Join("..", "dashboard", "static"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	dataBase := filepath.Join(dataDir, "plugins-data")
	const pluginID = "org.example.sync.moved"
	leaf := pluginhost.PluginStorageLeaf(pluginID)
	leafDir := filepath.Join(dataBase, ".by-id", leaf)
	markerPath := filepath.Join(dataBase, ".by-id", leaf+".id")
	if err := os.MkdirAll(leafDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leafDir, "state.bin"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte(pluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New(&Config{
		Identity: IdentityConfig{
			LedgerPath: filepath.Join(dataDir, "ledger.jsonl"),
			DBPath:     filepath.Join(dataDir, "aii.db"),
		},
		Tools: ToolsConfig{CWD: dir},
	})
	t.Chdir(dir)

	a.removePluginData = func(ctx context.Context, base, id string) (pluginhost.PluginDataRemoval, error) {
		if err := os.RemoveAll(leafDir); err != nil {
			return pluginhost.PluginDataRemoval{}, err
		}
		if err := os.Remove(markerPath); err != nil {
			return pluginhost.PluginDataRemoval{}, err
		}
		return pluginhost.PluginDataRemoval{Files: 1, Bytes: 4, DataRemoved: true, MarkerRemoved: true, SyncFailed: true},
			errors.New("sync plugin data directory .by-id: injected sync EIO")
	}
	if err := a.RemovePluginData(pluginID); err == nil {
		t.Fatal("expected initial post-unlink sync failure")
	}
	a.removePluginData = nil
	snap1 := a.configSnapshot()
	ps1 := a.pluginsState(&snap1)
	if len(ps1.Stored) != 0 || !ps1.StoredDataSyncPending {
		t.Fatalf("after post-unlink sync failure want empty Stored + StoredDataSyncPending=true, got %+v", ps1)
	}
	_, _, syncActs := runRenderedStoredAction(t, staticDir, ps1, "sync")
	if len(syncActs) != 1 || syncActs[0].Action != "sync_data_dir" {
		t.Fatalf("rendered sync action mismatch: %+v", syncActs)
	}

	h := &dashboard.WSHandler{}
	a.wirePluginHooks(h)

	movedBase := filepath.Join(dataDir, "plugins-data.moved")
	if err := os.Rename(dataBase, movedBase); err != nil {
		t.Fatal(err)
	}
	errMoved := h.PluginAct(syncActs[0])
	if errMoved == nil || !strings.Contains(errMoved.Error(), "unavailable") {
		t.Fatalf("sync retry with moved plugins-data root: got err=%v, want unavailable error", errMoved)
	}
	snapMoved := a.configSnapshot()
	psMoved := a.pluginsState(&snapMoved)
	if !psMoved.StoredDataSyncPending {
		t.Fatal("StoredDataSyncPending cleared despite missing plugins-data root")
	}
	if strings.Contains(psMoved.StoredRemoved, "Synced the plugins-data directory to disk") {
		t.Fatalf("false durability receipt emitted for missing plugins-data root: %q", psMoved.StoredRemoved)
	}

	if err := a.RemovePluginData("org.example.other.noop"); err != nil {
		t.Fatalf("no-op RemovePluginData on absent root: %v", err)
	}
	snapNoop := a.configSnapshot()
	if psNoop := a.pluginsState(&snapNoop); !psNoop.StoredDataSyncPending {
		t.Fatal("no-op RemovePluginData on absent plugins-data root cleared StoredDataSyncPending")
	}

	if err := os.MkdirAll(dataBase, 0o700); err != nil {
		t.Fatal(err)
	}
	errNoNS := h.PluginAct(syncActs[0])
	if errNoNS == nil || !strings.Contains(errNoNS.Error(), "unavailable") {
		t.Fatalf("sync retry with missing .by-id namespace: got err=%v, want unavailable error", errNoNS)
	}
	snapNoNS := a.configSnapshot()
	psNoNS := a.pluginsState(&snapNoNS)
	if !psNoNS.StoredDataSyncPending {
		t.Fatal("StoredDataSyncPending cleared despite missing .by-id namespace")
	}
	if strings.Contains(psNoNS.StoredRemoved, "Synced the plugins-data directory to disk") {
		t.Fatalf("false durability receipt emitted for missing .by-id namespace: %q", psNoNS.StoredRemoved)
	}

	const otherPluginID = "org.example.replacement.other"
	otherLeaf := pluginhost.PluginStorageLeaf(otherPluginID)
	otherLeafDir := filepath.Join(dataBase, ".by-id", otherLeaf)
	otherMarkerPath := filepath.Join(dataBase, ".by-id", otherLeaf+".id")
	if err := os.MkdirAll(otherLeafDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherLeafDir, "other.bin"), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherMarkerPath, []byte(otherPluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	errReplaced := h.PluginAct(syncActs[0])
	if errReplaced == nil || !strings.Contains(errReplaced.Error(), "replaced") {
		t.Fatalf("sync retry against complete replacement directory: got err=%v, want replaced-directory refusal", errReplaced)
	}
	snapRep := a.configSnapshot()
	psRep := a.pluginsState(&snapRep)
	if !psRep.StoredDataSyncPending {
		t.Fatal("StoredDataSyncPending cleared against complete replacement plugins-data directory")
	}
	if strings.Contains(psRep.StoredRemoved, "Synced the plugins-data directory to disk") {
		t.Fatalf("false durability receipt emitted against complete replacement directory: %q", psRep.StoredRemoved)
	}
	if err := a.RemovePluginData(otherPluginID); err != nil {
		t.Fatalf("unrelated RemovePluginData on replacement directory failed: %v", err)
	}
	snapAfterOther := a.configSnapshot()
	if psAfterOther := a.pluginsState(&snapAfterOther); !psAfterOther.StoredDataSyncPending {
		t.Fatal("unrelated successful removal on replacement directory cleared pending sync for the original directory")
	}

	if err := os.RemoveAll(dataBase); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(movedBase, dataBase); err != nil {
		t.Fatal(err)
	}
	if err := h.PluginAct(syncActs[0]); err != nil {
		t.Fatalf("sync retry after restoring plugins-data root failed: %v", err)
	}
	snapOK := a.configSnapshot()
	psOK := a.pluginsState(&snapOK)
	if psOK.StoredDataSyncPending {
		t.Fatal("StoredDataSyncPending stayed true after valid sync succeeded")
	}
	if !strings.Contains(psOK.StoredRemoved, "Synced the plugins-data directory to disk") {
		t.Fatalf("missing honest synced receipt after restore: %q", psOK.StoredRemoved)
	}

	completedStatus := psOK.StoredRemoved
	if err := os.Rename(dataBase, movedBase); err != nil {
		t.Fatal(err)
	}
	if err := h.PluginAct(syncActs[0]); err != nil {
		t.Fatalf("stale second-tab sync_data_dir after completion returned error: %v", err)
	}
	snapStale := a.configSnapshot()
	psStale := a.pluginsState(&snapStale)
	if psStale.StoredDataSyncPending {
		t.Fatal("stale second-tab sync_data_dir after completion reintroduced StoredDataSyncPending")
	}
	if psStale.StoredRemoved != completedStatus {
		t.Fatalf("stale second-tab sync_data_dir altered completed status: got %q want %q", psStale.StoredRemoved, completedStatus)
	}
}

func runRenderedStoredAction(t *testing.T, staticDir string, ps dashboard.PluginsState, mode string) (html string, confirms []string, actions []dashboard.PluginAction) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node required for stored.js action verification: %v", err)
	}
	payloadJSON, err := json.Marshal(ps)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	writeTmp := func(rel string, body []byte) {
		t.Helper()
		p := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copyStatic := func(rel string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(staticDir, rel))
		if err != nil {
			t.Fatalf("read static %s: %v", rel, err)
		}
		writeTmp(rel, raw)
	}
	writeTmp("package.json", []byte("{\"type\":\"module\"}\n"))
	copyStatic("util.js")
	copyStatic("views/plugins/stored.js")
	writeTmp("state.js", []byte("export const S = { config: {} };\n"))
	writeTmp("ws.js", []byte("export const sent = []; export function send(m) { sent.push(m); }\n"))
	writeTmp("views/plugins.js", []byte("export function renderPlugins() {}\n"))
	writeTmp("payload.json", payloadJSON)

	driver := `
import fs from 'node:fs';
import { S } from './state.js';
import { sent } from './ws.js';
import { storedHTML, wireStored } from './views/plugins/stored.js';

const mode = process.argv[2];
const pl = JSON.parse(fs.readFileSync('./payload.json', 'utf8'));
S.config = { plugins: pl };
const confirms = [];
globalThis.window = { confirm: msg => { confirms.push(msg); return true; } };

const html = storedHTML(pl);
const buttons = [];
const btnRe = /<button\b([^>]*)>([\s\S]*?)<\/button>/g;
let m;
while ((m = btnRe.exec(html)) !== null) {
  const attrsRaw = m[1];
  const attrs = {};
  const dataset = {};
  const attrRe = /([a-zA-Z0-9_-]+)(?:="([^"]*)")?/g;
  let am;
  while ((am = attrRe.exec(attrsRaw)) !== null) {
    const k = am[1];
    const v = am[2] !== undefined ? am[2] : '';
    attrs[k] = v;
    if (k.startsWith('data-')) {
      const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      dataset[camel] = v;
    }
  }
  buttons.push({ attrs, dataset, disabled: 'disabled' in attrs, textContent: m[2], onclick: null });
}

const container = {
  querySelectorAll(sel) {
    const am = sel.match(/^\[([a-zA-Z0-9_-]+)\]$/);
    if (!am) return [];
    const name = am[1];
    return buttons.filter(b => Object.prototype.hasOwnProperty.call(b.attrs, name));
  },
  querySelector(sel) {
    return this.querySelectorAll(sel)[0] || null;
  },
};

wireStored(container);
if (mode !== 'none') {
  let target = null;
  if (mode === 'data') {
    target = buttons.find(b => b.dataset.storedRemoveData || b.dataset.storedRemoveDataMarker);
  } else if (mode === 'sync') {
    target = buttons.find(b => Object.prototype.hasOwnProperty.call(b.attrs, 'data-stored-sync-data'));
  }
  if (!target) {
    throw new Error('no ' + mode + ' button rendered in html: ' + html);
  }
  if (!target.onclick) {
    throw new Error('rendered ' + mode + ' button was not wired by wireStored');
  }
  target.onclick();
}
process.stdout.write(JSON.stringify({ html, confirms, sent }));
`
	writeTmp("driver.mjs", []byte(driver))
	cmd := exec.Command(node, filepath.Join(tmp, "driver.mjs"), mode)
	cmd.Dir = tmp
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("stored.js driver (%s) failed: %v\nstdout=%s\nstderr=%s", mode, err, stdout.String(), stderr.String())
	}
	var res struct {
		HTML     string   `json:"html"`
		Confirms []string `json:"confirms"`
		Sent     []struct {
			Type   string                 `json:"type"`
			Plugin dashboard.PluginAction `json:"plugin"`
		} `json:"sent"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("decode stored.js stdout: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	for _, s := range res.Sent {
		if s.Type != "plugin" {
			t.Fatalf("unexpected WS message type %q", s.Type)
		}
		actions = append(actions, s.Plugin)
	}
	return res.HTML, res.Confirms, actions
}

func TestH10S21RenderedMarkerOnlyActionRefusesRestoredDataLeaf(t *testing.T) {
	staticDir, err := filepath.Abs(filepath.Join("..", "dashboard", "static"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a := New(&Config{
		Identity: IdentityConfig{
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		},
		Tools: ToolsConfig{CWD: dir},
	})
	changed := 0
	a.onPluginsChanged = func() { changed++ }
	t.Chdir(dir)

	const pluginID = "org.example.stale.marker"
	dataBase := filepath.Join(dir, "plugins-data")
	leaf := pluginhost.PluginStorageLeaf(pluginID)
	leafDir := filepath.Join(dataBase, ".by-id", leaf)
	markerPath := leafDir + ".id"
	if err := os.MkdirAll(filepath.Dir(markerPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte(pluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	snap1 := a.configSnapshot()
	ps1 := a.pluginsState(&snap1)
	if len(ps1.Stored) != 1 || ps1.Stored[0].DataFiles != 0 || !ps1.Stored[0].DataMarkerPending {
		t.Fatalf("expected marker-only Stored view, got %+v", ps1.Stored)
	}
	_, confirms1, actions1 := runRenderedStoredAction(t, staticDir, ps1, "data")
	if len(confirms1) != 1 || !strings.Contains(confirms1[0], "owner marker") || strings.Contains(confirms1[0], "private data files under plugins-data") {
		t.Fatalf("marker-only confirmation prompt mismatch: %v", confirms1)
	}
	if len(actions1) != 1 || actions1[0].Action != "remove_data_marker" || actions1[0].ID != pluginID {
		t.Fatalf("unexpected rendered marker-only action: %+v", actions1)
	}

	if err := os.MkdirAll(leafDir, 0o700); err != nil {
		t.Fatal(err)
	}
	restoredFile := filepath.Join(leafDir, "restored.txt")
	const restoredBody = "precious-restored-bytes"
	if err := os.WriteFile(restoredFile, []byte(restoredBody), 0o600); err != nil {
		t.Fatal(err)
	}

	h := &dashboard.WSHandler{}
	a.wirePluginHooks(h)
	err = h.PluginAct(actions1[0])
	if err == nil || !strings.Contains(err.Error(), "has returned on disk") {
		t.Fatalf("stale marker-only action %+v: got err=%v, want state-change refusal ('has returned on disk')", actions1[0], err)
	}
	if raw, rerr := os.ReadFile(restoredFile); rerr != nil || string(raw) != restoredBody {
		t.Fatalf("restored data file damaged by stale marker-only action: raw=%q err=%v", string(raw), rerr)
	}
	if _, serr := os.Lstat(markerPath); serr != nil {
		t.Fatalf("owner marker damaged by refused stale marker-only action: err=%v", serr)
	}

	if err := os.RemoveAll(leafDir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		body        string
		wantValidID bool
	}{
		{name: "malformed_bytes", body: "../bad marker!\n", wantValidID: false},
		{name: "wrong_plugin_id", body: "org.example.other.plugin\n", wantValidID: true},
	} {
		if gotValid := packagefmt.ValidManifestID(strings.TrimSpace(tc.body)); gotValid != tc.wantValidID {
			t.Fatalf("%s test input ValidManifestID=%v, want %v", tc.name, gotValid, tc.wantValidID)
		}
		if err := os.WriteFile(markerPath, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		err := h.PluginAct(actions1[0])
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("stale marker-only action against %s replacement: got err=%v, want mismatch refusal", tc.name, err)
		}
		if raw, rerr := os.ReadFile(markerPath); rerr != nil || string(raw) != tc.body {
			t.Fatalf("%s replacement marker was altered or deleted: raw=%q err=%v", tc.name, string(raw), rerr)
		}
	}

	if err := os.Remove(markerPath); err != nil {
		t.Fatal(err)
	}
	symTarget := filepath.Join(dir, "outside-target.txt")
	if err := os.WriteFile(symTarget, []byte(pluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(symTarget, markerPath); err != nil {
		t.Fatal(err)
	}
	if err := h.PluginAct(actions1[0]); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("stale marker-only action against symlink replacement: got err=%v, want non-regular refusal", err)
	}
	if gotTarget, rerr := os.Readlink(markerPath); rerr != nil || gotTarget != symTarget {
		t.Fatalf("symlink replacement marker was altered or deleted: target=%q err=%v", gotTarget, rerr)
	}
	if err := os.Remove(markerPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte(pluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := h.PluginAct(actions1[0]); err != nil {
		t.Fatalf("exact rendered marker-only action %+v failed on intact orphan marker: %v", actions1[0], err)
	}
	if _, serr := os.Lstat(markerPath); !os.IsNotExist(serr) {
		t.Fatalf("expected intact orphan marker removed by rendered marker-only action, err=%v", serr)
	}

	if err := os.MkdirAll(leafDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(restoredFile, []byte(restoredBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath, []byte(pluginID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap2 := a.configSnapshot()
	ps2 := a.pluginsState(&snap2)
	if len(ps2.Stored) != 1 || ps2.Stored[0].DataFiles != 1 || ps2.Stored[0].DataBytes != int64(len(restoredBody)) || ps2.Stored[0].DataMarkerPending {
		t.Fatalf("expected refreshed full-data Stored view, got %+v", ps2.Stored)
	}
	_, confirms2, actions2 := runRenderedStoredAction(t, staticDir, ps2, "data")
	if len(confirms2) != 1 || !strings.Contains(confirms2[0], "private data files under plugins-data") {
		t.Fatalf("full-data confirmation prompt mismatch: %v", confirms2)
	}
	if len(actions2) != 1 || actions2[0].Action != "remove_data" || actions2[0].ID != pluginID {
		t.Fatalf("unexpected rendered full-data action: %+v", actions2)
	}
	if err := h.PluginAct(actions2[0]); err != nil {
		t.Fatalf("ordinary full-data removal after its own confirmation failed: %v", err)
	}
	if _, serr := os.Lstat(leafDir); !os.IsNotExist(serr) {
		t.Fatalf("expected restored data dir removed after full-data confirmation, err=%v", serr)
	}
	if _, serr := os.Lstat(markerPath); !os.IsNotExist(serr) {
		t.Fatalf("expected owner marker removed after full-data confirmation, err=%v", serr)
	}
}
