package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/pluginworker/wasmgen"
)

func TestClearPluginSecretRecognizesSymlinkedAncestorAndRefusesFinalSymlink(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real-home")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "link-home")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	t.Run("samePath_resolves_ancestor_only", func(t *testing.T) {
		profReal := filepath.Join(realDir, "credentials", "profiles")
		profLink := filepath.Join(linkDir, "credentials", "profiles")
		if err := os.MkdirAll(profReal, 0o700); err != nil {
			t.Fatal(err)
		}
		keyReal := filepath.Join(profReal, "p.key")
		keyLink := filepath.Join(profLink, "p.key")

		if !samePath(keyLink, keyReal) {
			t.Fatalf("samePath(%q, %q) = false, want true", keyLink, keyReal)
		}

		outside := filepath.Join(root, "outside.key")
		if err := os.WriteFile(outside, []byte("secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, keyReal); err != nil {
			t.Fatal(err)
		}
		if samePath(outside, keyReal) || samePath(outside, keyLink) {
			t.Fatal("samePath followed final-component symlink to outside target")
		}

		otherName := filepath.Join(profLink, "other.key")
		if err := os.Symlink(keyReal, filepath.Join(profReal, "other.key")); err != nil {
			t.Fatal(err)
		}
		if samePath(otherName, keyReal) {
			t.Fatal("samePath matched different-basename symlink")
		}
	})

	t.Run("active_clear_deletes_alias_key_and_profile", func(t *testing.T) {
		dir := filepath.Join(linkDir, "active-id")
		if err := os.MkdirAll(filepath.Join(dir, "credentials", "profiles"), 0o700); err != nil {
			t.Fatal(err)
		}
		res := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
			Name:       "AliasSecretActive",
			KeyPath:    filepath.Join(dir, "identity.sec"),
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		})
		res.Ledger.Close()

		const id = "org.example.active.alias"
		envelope := []string{"net.outbound:api.example.test:443"}
		files := map[string][]byte{
			"interfaces/key.probe.v1.schema.json":    []byte(`[{"id":"probe.settings","summary":"Read my settings","effects":"read.internal","capabilities":[]}]`),
			"variants/linux-x86_64-wasm/plugin.wasm": wasmgen.CannedCaller([]byte(`{"operation":"settings.get"}`)),
			"settings.json":                          []byte(`[{"key":"api_key","type":"secret","title":"API key"}]`),
		}
		manifest := packagetest.BuildManifestJSON(id, "0.1.0",
			[]packagetest.InterfaceSpec{{ID: "key.probe", Version: 1, SchemaFile: "interfaces/key.probe.v1.schema.json", Methods: []string{"probe.settings"}}},
			[]packagetest.VariantSpec{{
				ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox",
				Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm", Capabilities: envelope,
			}},
			files, map[string]any{"capability_envelope": envelope})
		pkg := filepath.Join(dir, id+"-0.1.0.aiiospkg")
		if err := os.WriteFile(pkg, packagetest.Build(packagetest.PackageSpec{Root: id + "-0.1.0", Manifest: manifest, InstallFiles: files}), 0o644); err != nil {
			t.Fatal(err)
		}
		installPluginDir(t, dir, id, pkg)
		t.Chdir(dir)

		profName := keyProfileName(id, "api_key")
		aliasKeyPath := filepath.Join(dir, "credentials", "profiles", profName+".key")
		if err := os.WriteFile(aliasKeyPath, []byte("sk-active-alias\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg := &Config{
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
				Autoload: "T0",
				AuthProfiles: map[string]broker.AuthProfile{
					profName: {Scheme: "bearer", SecretFile: aliasKeyPath, Host: "api.example.test", Port: 443},
				},
				Grants: map[string]broker.Grant{
					id: {CredentialHandles: []string{profName}, Hosts: []string{"api.example.test:443"}},
				},
				Settings: map[string]map[string]any{
					id: {"api_key": profName},
				},
			},
			Agency: defaultConfig().Agency,
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a)
		bindTestActiveGrants(t, a)
		if a.activePlugin(id) == nil {
			t.Fatalf("rig: plugin %s did not activate", id)
		}
		if v := secretView(t, a, id); !v.KeyKept {
			t.Fatalf("active plugin card did not recognize alias-spelled key: %+v", v)
		}
		if err := a.ClearPluginSecret(id, "api_key"); err != nil {
			t.Fatalf("active ClearPluginSecret through alias dir: %v", err)
		}
		if _, err := os.Stat(aliasKeyPath); !os.IsNotExist(err) {
			t.Fatalf("active alias key file still present on disk after ClearPluginSecret: err=%v", err)
		}
		if _, exists := a.configSnapshot().Plugins.AuthProfiles[profName]; exists {
			t.Fatalf("active auth profile %s still present after ClearPluginSecret", profName)
		}
	})

	t.Run("inactive_clear_deletes_alias_key_and_profile", func(t *testing.T) {
		dir := filepath.Join(linkDir, "inactive-id")
		if err := os.MkdirAll(filepath.Join(dir, "credentials", "profiles"), 0o700); err != nil {
			t.Fatal(err)
		}
		res := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
			Name:       "AliasSecretInactive",
			KeyPath:    filepath.Join(dir, "identity.sec"),
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		})
		res.Ledger.Close()

		const id = "org.example.inactive.alias"
		profName := keyProfileName(id, "api_key")
		aliasKeyPath := filepath.Join(dir, "credentials", "profiles", profName+".key")
		if err := os.WriteFile(aliasKeyPath, []byte("sk-alias-secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg := &Config{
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
				AuthProfiles: map[string]broker.AuthProfile{
					profName: {Scheme: "bearer", SecretFile: aliasKeyPath, Host: "api.example.test", Port: 443},
				},
				Grants: map[string]broker.Grant{
					id: {CredentialHandles: []string{profName}, Hosts: []string{"api.example.test:443"}},
				},
				Settings: map[string]map[string]any{
					id: {"api_key": profName},
				},
			},
			Agency: defaultConfig().Agency,
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a)

		if err := a.ClearPluginSecret(id, "api_key"); err != nil {
			t.Fatalf("ClearPluginSecret through alias dir: %v", err)
		}
		if _, err := os.Stat(aliasKeyPath); !os.IsNotExist(err) {
			t.Fatalf("alias key file still present on disk after ClearPluginSecret: err=%v", err)
		}
		if _, exists := a.configSnapshot().Plugins.AuthProfiles[profName]; exists {
			t.Fatalf("auth profile %s still present after ClearPluginSecret", profName)
		}
	})

	t.Run("final_component_symlink_target_is_never_deleted", func(t *testing.T) {
		dir := filepath.Join(linkDir, "symlink-guard-id")
		profDir := filepath.Join(dir, "credentials", "profiles")
		if err := os.MkdirAll(profDir, 0o700); err != nil {
			t.Fatal(err)
		}
		res := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
			Name:       "AliasSecretGuard",
			KeyPath:    filepath.Join(dir, "identity.sec"),
			LedgerPath: filepath.Join(dir, "ledger.jsonl"),
			DBPath:     filepath.Join(dir, "aii.db"),
		})
		res.Ledger.Close()

		const id = "org.example.guard.alias"
		profName := keyProfileName(id, "api_key")
		outside := filepath.Join(root, "operator-secret.key")
		if err := os.WriteFile(outside, []byte("sk-operator-keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		aliasSlot := filepath.Join(profDir, profName+".key")
		if err := os.Symlink(outside, aliasSlot); err != nil {
			t.Fatal(err)
		}

		cfg := &Config{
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
				AuthProfiles: map[string]broker.AuthProfile{
					profName: {Scheme: "bearer", SecretFile: aliasSlot, Host: "api.example.test", Port: 443},
				},
				Grants: map[string]broker.Grant{
					id: {CredentialHandles: []string{profName}, Hosts: []string{"api.example.test:443"}},
				},
				Settings: map[string]map[string]any{
					id: {"api_key": profName},
				},
			},
			Agency: defaultConfig().Agency,
		}
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a)

		if err := a.ClearPluginSecret(id, "api_key"); err != nil {
			t.Fatalf("ClearPluginSecret on symlinked key slot: %v", err)
		}
		if raw, err := os.ReadFile(outside); err != nil || string(raw) != "sk-operator-keep\n" {
			t.Fatalf("ClearPluginSecret damaged outside symlink target: raw=%q err=%v", string(raw), err)
		}
		if _, err := os.Lstat(aliasSlot); err != nil {
			t.Fatalf("ClearPluginSecret unlinked final-component symlink: %v", err)
		}
		if _, exists := a.configSnapshot().Plugins.AuthProfiles[profName]; !exists {
			t.Fatal("ClearPluginSecret dropped profile backed by final-component symlink")
		}
	})
}
