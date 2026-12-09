package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/pluginworker/wasmgen"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestUninstallRevokesAuthorityAndBindsStandingConfirmation(t *testing.T) {
	r := newUninstallRig(t)
	const id = "org.example.auth"
	caps := []string{"ring4.kv", "ring4.memory", "voice.observe", "fs.sandbox", "net.outbound:api.example.test:443"}
	pkgA := r.buildPackage(t, pkgBuildOpts{id: id, version: "1.0.0", publisher: "A", capabilities: caps, confirmOp: true})
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)

	cfg := r.newConfig(t, "T0")
	cfg.Plugins.Grants = map[string]broker.Grant{
		id: {
			KV: true, Memory: true, Voice: true, Files: true,
			Hosts:             []string{"api.example.test:443"},
			CredentialHandles: []string{"h1"},
		},
	}
	app := r.startApp(t, cfg)
	stopped := false
	defer func() {
		if !stopped {
			stopApp(t, app)
		}
	}()
	apA := waitPluginActive(t, app, id, "1.0.0", "org.example")
	enrollTool := ""
	for _, name := range apA.ToolNames {
		if strings.HasSuffix(name, "enroll") {
			enrollTool = name
		}
	}
	if enrollTool == "" {
		t.Fatalf("enroll tool missing: %v", apA.ToolNames)
	}

	res, err := app.toolReg.Execute(context.Background(), enrollTool, map[string]any{"x": "1"})
	if err != nil || !strings.Contains(res.Output, `"proposed":true`) {
		t.Fatalf("first call must propose: %v %+v", err, res)
	}
	acts := app.pendingActViews(id)
	if len(acts) != 1 {
		t.Fatalf("want 1 pending act, got %v", acts)
	}
	if err := app.alwaysAct(context.Background(), id, acts[0].ID); err != nil {
		t.Fatalf("alwaysAct: %v", err)
	}

	if _, ok := app.standingConfirmation(id, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT1, PublisherID: "org.example", PackageHash: "v1.1-hash"}); !ok {
		t.Fatal("same tier + certified publisher must honour standing confirmation")
	}

	if _, ok := app.standingConfirmation(id, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT1, PublisherID: "org.other", PackageHash: apA.PackageHash}); ok {
		t.Fatal("different certified publisher must not inherit standing confirmation")
	}

	if _, ok := app.standingConfirmation(id, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT2, PublisherID: "org.example", PackageHash: apA.PackageHash}); ok {
		t.Fatal("tier change must not inherit standing confirmation")
	}

	if _, ok := app.standingConfirmation(id, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT0, PackageHash: apA.PackageHash}); ok {
		t.Fatal("T0 package must not reuse T1 standing confirmation")
	}

	stopApp(t, app)
	stopped = true
	app = r.startApp(t, r.loadConfigFromDisk(t))
	stopped = false
	apA = waitPluginActive(t, app, id, "1.0.0", "org.example")
	if _, ok := app.standingConfirmation(id, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT1, PublisherID: "org.example", PackageHash: "v2-hash"}); !ok {
		t.Fatal("standing confirmation for same certified publisher must survive restart")
	}

	origCfg := app.configSnapshot()
	if err := app.commitConfig(origCfg, func(c *Config) {
		grants := copyGrants(c.Plugins.Grants)
		g := grants[id]
		g.AutoConfirm = append(g.AutoConfirm, "unowned_op")
		grants[id] = g
		c.Plugins.Grants = grants
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.standingConfirmation(id, "unowned_op", pluginhost.StandingSubject{Tier: packagefmt.TierT1, PublisherID: "org.example", PackageHash: apA.PackageHash}); ok {
		t.Fatal("unowned auto_confirm must fail closed")
	}

	staleID, err := app.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: enrollTool, Operation: "enroll", Summary: "pending before uninstall", Effects: "write.local", Args: map[string]any{"x": "stale"},
		Owner: apA, Subject: pluginhost.StandingSubject{Tier: apA.Tier, PublisherID: apA.PublisherID, PackageHash: apA.PackageHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(app.pendingActViews(id)) != 1 {
		t.Fatalf("expected 1 pending act before uninstall")
	}

	if err := app.UninstallPlugin(id); err != nil {
		t.Fatalf("UninstallPlugin: %v", err)
	}
	waitPluginInactive(t, app, id)
	if _, listed := app.configSnapshot().Plugins.Grants[id]; listed {
		t.Fatalf("UninstallPlugin left Plugins.Grants[%s] in memory: %+v", id, app.configSnapshot().Plugins.Grants[id])
	}
	if _, listed := r.loadConfigFromDisk(t).Plugins.Grants[id]; listed {
		t.Fatalf("UninstallPlugin left Plugins.Grants[%s] on disk", id)
	}
	if len(app.pendingActViews(id)) != 0 {
		t.Fatalf("UninstallPlugin left pending acts: %+v", app.pendingActViews(id))
	}
	if err := app.alwaysAct(context.Background(), id, staleID); err == nil {
		t.Fatal("stale alwaysAct after UninstallPlugin must fail")
	}
	if _, listed := app.configSnapshot().Plugins.Grants[id]; listed {
		t.Fatal("failed stale alwaysAct persisted grants")
	}

	const t0ID = "org.example.t0act"
	pkgT0 := r.buildPackage(t, pkgBuildOpts{id: t0ID, version: "1.0.0", publisher: "T0", confirmOp: true})
	r.writeSlotPkg(t, t0ID, t0ID+"-1.0.0.aiiospkg", pkgT0)
	app.rescanPlugins(context.Background())
	apT0 := waitPluginActive(t, app, t0ID, "1.0.0", "")
	t0Enroll := ""
	for _, name := range apT0.ToolNames {
		if strings.HasSuffix(name, "enroll") {
			t0Enroll = name
		}
	}
	if _, err := app.toolReg.Execute(context.Background(), t0Enroll, map[string]any{"k": "v"}); err != nil {
		t.Fatal(err)
	}
	t0Acts := app.pendingActViews(t0ID)
	if len(t0Acts) != 1 {
		t.Fatalf("expected 1 pending act for T0, got %v", t0Acts)
	}
	if err := app.alwaysAct(context.Background(), t0ID, t0Acts[0].ID); err != nil {
		t.Fatalf("T0 alwaysAct: %v", err)
	}
	if _, ok := app.standingConfirmation(t0ID, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT0, PackageHash: apT0.PackageHash}); !ok {
		t.Fatal("T0 standing confirmation must honour exact same package hash")
	}
	if _, ok := app.standingConfirmation(t0ID, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT0, PackageHash: "different-t0-hash"}); ok {
		t.Fatal("T0 standing confirmation must prompt for a different T0 package hash")
	}
	if _, ok := app.standingConfirmation(t0ID, "enroll", pluginhost.StandingSubject{Tier: packagefmt.TierT1, PublisherID: "org.example", PackageHash: apT0.PackageHash}); ok {
		t.Fatal("T1 package must not reuse a T0 standing confirmation")
	}

	if _, err := app.proposeAct(pluginhost.ActProposal{
		Plugin: t0ID, Tool: t0Enroll, Operation: "enroll", Summary: "dropin", Effects: "write.local", Args: map[string]any{"k": "dropin"},
		Owner: apT0, Subject: pluginhost.StandingSubject{Tier: apT0.Tier, PublisherID: apT0.PublisherID, PackageHash: apT0.PackageHash},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.dir, "plugins", t0ID)); err != nil {
		t.Fatal(err)
	}
	app.rescanPlugins(context.Background())
	waitPluginInactive(t, app, t0ID)
	if len(app.pendingActViews(t0ID)) != 0 {
		t.Fatalf("releaseActivation left pending acts after drop-in removal: %+v", app.pendingActViews(t0ID))
	}
}

func TestUninstallRemovesCardSecretsAndInactiveClearsWork(t *testing.T) {
	r := newUninstallRig(t)
	const id = "org.example"
	const siblingID = "org.example.sub"
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"},{"key":"account","type":"secret","title":"OAuth account"},{"key":"model","type":"string","title":"Model"}]`
	caps := []string{"net.outbound:api.example.test:443"}
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", capabilities: caps, settingsJSON: settingsDecl}))
	r.writeSlotPkg(t, siblingID, siblingID+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{id: siblingID, publisher: "A", capabilities: caps, settingsJSON: settingsDecl}))

	cfg := r.newConfig(t, "T1")
	oauthTok := filepath.Join(r.dir, "credentials", "profiles", "shared-oauth.json")
	if err := os.MkdirAll(filepath.Dir(oauthTok), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oauthTok, []byte(`{"refresh_token":"tok"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
		"operator-env": {SecretEnv: "OP_SECRET", Host: "api.example.test", Port: 443},
		"shared-oauth": {Scheme: broker.SchemeOAuth2, Provider: "google", ClientID: "cid", TokenFile: "shared-oauth.json", Hosts: []string{"api.example.test:443"}},
	}
	app := r.startApp(t, cfg)
	defer stopApp(t, app)
	waitPluginActive(t, app, id, "1.0.0", "org.example")
	waitPluginActive(t, app, siblingID, "1.0.0", "org.example")

	if err := app.SetPluginSecret(id, "api_key", "sk-parent-secret-12345"); err != nil {
		t.Fatal(err)
	}
	if err := app.SetPluginSecret(siblingID, "api_key", "sk-sibling-secret-99999"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.applyConfigChange(map[string]any{
		"plugins.settings." + id + ".model":   "custom-model",
		"plugins.settings." + id + ".account": "shared-oauth",
	}); err != nil {
		t.Fatal(err)
	}

	parentProf := keyProfileName(id, "api_key")
	siblingProf := keyProfileName(siblingID, "api_key")
	parentKeyPath := filepath.Join(r.dir, "credentials", "profiles", parentProf+".key")
	siblingKeyPath := filepath.Join(r.dir, "credentials", "profiles", siblingProf+".key")

	hardLink := filepath.Join(r.dir, "credentials", "profiles", "hardlink-check")
	linked := os.Link(parentKeyPath, hardLink) == nil

	if err := app.UninstallPlugin(id); err != nil {
		t.Fatalf("UninstallPlugin(%s): %v", id, err)
	}
	waitPluginInactive(t, app, id)

	if _, err := os.Stat(parentKeyPath); !os.IsNotExist(err) {
		t.Fatalf("card key file %s survived uninstall: %v", parentKeyPath, err)
	}
	if linked {
		if b, err := os.ReadFile(hardLink); err != nil || len(b) != 0 {
			t.Fatalf("hard-linked card key retained bytes after uninstall: %q %v", b, err)
		}
		_ = os.Remove(hardLink)
	}
	c := app.configSnapshot()
	if _, ok := c.Plugins.AuthProfiles[parentProf]; ok {
		t.Fatalf("card profile %s survived uninstall", parentProf)
	}
	if _, ok := c.Plugins.Grants[id]; ok {
		t.Fatalf("grants for %s survived uninstall: %+v", id, c.Plugins.Grants[id])
	}
	if _, ok := c.Plugins.Settings[id]["api_key"]; ok {
		t.Fatalf("dead card-key handle survived in Settings[%s]: %+v", id, c.Plugins.Settings[id])
	}
	if c.Plugins.Settings[id]["model"] != "custom-model" {
		t.Fatalf("non-secret setting lost on uninstall: %+v", c.Plugins.Settings[id])
	}

	if _, ok := c.Plugins.AuthProfiles["shared-oauth"]; !ok {
		t.Fatal("shared OAuth2 profile was deleted")
	}
	if _, err := os.Stat(oauthTok); err != nil {
		t.Fatalf("shared OAuth2 token file was deleted: %v", err)
	}
	if _, ok := c.Plugins.AuthProfiles["operator-env"]; !ok {
		t.Fatal("operator SecretEnv profile was deleted")
	}
	if _, ok := c.Plugins.AuthProfiles[siblingProf]; !ok {
		t.Fatalf("sibling plugin profile %s was deleted", siblingProf)
	}
	if _, err := os.Stat(siblingKeyPath); err != nil {
		t.Fatalf("sibling plugin key file %s was deleted: %v", siblingKeyPath, err)
	}

	residualPath := filepath.Join(r.dir, "credentials", "profiles", parentProf+".key")
	if err := os.WriteFile(residualPath, []byte("sk-residual\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := app.configSnapshot()
	if err := app.commitConfig(orig, func(c *Config) {
		profs := make(map[string]broker.AuthProfile, len(c.Plugins.AuthProfiles)+1)
		for k, v := range c.Plugins.AuthProfiles {
			profs[k] = v
		}
		profs[parentProf] = broker.AuthProfile{Scheme: "bearer", SecretFile: residualPath, Host: "api.example.test", Port: 443}
		c.Plugins.AuthProfiles = profs
		grants := copyGrants(c.Plugins.Grants)
		grants[id] = broker.Grant{CredentialHandles: []string{parentProf, "shared-oauth"}, Hosts: []string{"api.example.test:443"}}
		c.Plugins.Grants = grants
		c.Plugins.Settings = withSetting(c.Plugins.Settings, id, "api_key", parentProf)
		c.Plugins.Settings = withSetting(c.Plugins.Settings, id, "account", "shared-oauth")
	}, nil, nil); err != nil {
		t.Fatal(err)
	}

	if err := app.ClearPluginSecret(id, "api_key"); err != nil {
		t.Fatalf("ClearPluginSecret on inactive plugin failed: %v", err)
	}
	if _, err := os.Stat(residualPath); !os.IsNotExist(err) {
		t.Fatalf("inactive ClearPluginSecret left key file: %v", err)
	}
	if _, ok := app.configSnapshot().Plugins.AuthProfiles[parentProf]; ok {
		t.Fatal("inactive ClearPluginSecret left card profile")
	}
	if err := app.ClearPluginSecret(id, "account"); err != nil {
		t.Fatalf("ClearPluginSecret(oauth) on inactive plugin failed: %v", err)
	}
	if g := app.configSnapshot().Plugins.Grants[id]; len(g.CredentialHandles) != 0 {
		t.Fatalf("inactive ClearPluginSecret did not release handles: %+v", g)
	}

	if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": "new-val"}); err == nil || !strings.Contains(err.Error(), "no active plugin") {
		t.Fatalf("setting non-empty value on inactive plugin must fail closed: %v", err)
	}
	if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": nil}); err != nil {
		t.Fatalf("clearing setting (nil) on inactive plugin failed: %v", err)
	}
	if _, ok := app.configSnapshot().Plugins.Settings[id]["model"]; ok {
		t.Fatal("inactive setting clear did not remove value")
	}

	orig = app.configSnapshot()
	if err := app.commitConfig(orig, func(c *Config) {
		c.Plugins.Settings = withSetting(c.Plugins.Settings, id, "model", "leftover")
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": ""}); err != nil {
		t.Fatalf("clearing setting (empty string) on inactive plugin failed: %v", err)
	}
	if len(app.configSnapshot().Plugins.Settings[id]) != 0 {
		t.Fatalf("inactive empty-string clear left settings: %+v", app.configSnapshot().Plugins.Settings[id])
	}
}

func TestUninstallRetryAfterPartialFailureAndKeptOnly(t *testing.T) {
	t.Run("hashed_key_removal_failure_then_restart_retry", func(t *testing.T) {
		r := newUninstallRig(t)

		const longID = "org.example.hashed.profile.name.test.forty.six.chars"
		const longKey = "api_key_for_hashed_profile_test"
		hashedProf := keyProfileName(longID, longKey)
		if !strings.HasPrefix(hashedProf, "plugin-") {
			t.Fatalf("fixture did not hit hashed profile name branch: %q", hashedProf)
		}
		settingsDecl := `[{"key":"` + longKey + `","type":"secret","title":"API key"}]`
		caps := []string{"net.outbound:api.example.test:443"}
		r.writeSlotPkg(t, longID, longID+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{id: longID, publisher: "A", capabilities: caps, settingsJSON: settingsDecl}))

		cfg := r.newConfig(t, "T1")
		cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
			"unrelated-env": {SecretEnv: "UNRELATED", Host: "api.example.test", Port: 443},
		}
		app := r.startApp(t, cfg)
		stopped := false
		defer func() {
			if !stopped {
				stopApp(t, app)
			}
		}()
		waitPluginActive(t, app, longID, "1.0.0", "org.example")
		if err := app.SetPluginSecret(longID, longKey, "sk-hashed-secret"); err != nil {
			t.Fatal(err)
		}
		keyPath := filepath.Join(r.dir, "credentials", "profiles", hashedProf+".key")

		app.testUninstallRemoveKey = func(p string) error {
			return errors.New("injected key unlink failure")
		}
		if err := app.UninstallPlugin(longID); err == nil || !strings.Contains(err.Error(), "injected key unlink failure") {
			t.Fatalf("expected key removal failure, got: %v", err)
		}
		if _, ok := r.loadConfigFromDisk(t).Plugins.AuthProfiles[hashedProf]; !ok {
			t.Fatal("failed key deletion dropped identifying hashed profile from config before file was deleted")
		}
		if _, err := os.Stat(keyPath); err != nil {
			t.Fatalf("key file unexpectedly missing before retry: %v", err)
		}

		stopApp(t, app)
		stopped = true
		app = r.startApp(t, r.loadConfigFromDisk(t))
		stopped = false
		if err := app.UninstallPlugin(longID); err != nil {
			t.Fatalf("second UninstallPlugin after restart failed: %v", err)
		}
		if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
			t.Fatalf("retry left hashed key file %s behind: %v", keyPath, err)
		}
		diskCfg := r.loadConfigFromDisk(t)
		if _, ok := diskCfg.Plugins.AuthProfiles[hashedProf]; ok {
			t.Fatal("retry left hashed profile in config")
		}
		if _, ok := diskCfg.Plugins.Grants[longID]; ok {
			t.Fatal("retry left grants in config")
		}
		if _, ok := diskCfg.Plugins.AuthProfiles["unrelated-env"]; !ok {
			t.Fatal("retry removed unrelated operator profile")
		}
	})

	t.Run("pre_publication_config_failure_and_absent_slot_retry", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.prepub"
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", capabilities: []string{"ring4.kv"}}))
		cfg := r.newConfig(t, "T1")
		cfg.Plugins.Grants = map[string]broker.Grant{id: {KV: true}}
		app := r.startApp(t, cfg)
		stopped := false
		defer func() {
			if !stopped {
				stopApp(t, app)
			}
		}()
		waitPluginActive(t, app, id, "1.0.0", "org.example")

		app.testUninstallPersist = func(*Config) (bool, error) {
			return false, errors.New("injected pre-publication write failure")
		}
		if err := app.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "injected pre-publication write failure") {
			t.Fatalf("expected pre-publication error, got: %v", err)
		}
		if _, ok := r.loadConfigFromDisk(t).Plugins.Grants[id]; !ok {
			t.Fatal("pre-publication failure unexpectedly altered config on disk")
		}

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		stopApp(t, app)
		stopped = true
		app = r.startApp(t, r.loadConfigFromDisk(t))
		stopped = false
		if err := app.UninstallPlugin(id); err != nil {
			t.Fatalf("retry UninstallPlugin with absent slot failed: %v", err)
		}
		if _, ok := r.loadConfigFromDisk(t).Plugins.Grants[id]; ok {
			t.Fatal("retry with absent slot did not revoke grants")
		}
	})

	t.Run("post_publication_dirsync_error_finishes_slot_and_standing_cleanup", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.dirsync"
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", confirmOp: true}))
		cfg := r.newConfig(t, "T1")
		app := r.startApp(t, cfg)
		defer stopApp(t, app)
		ap := waitPluginActive(t, app, id, "1.0.0", "org.example")
		enroll := ""
		for _, name := range ap.ToolNames {
			if strings.HasSuffix(name, "enroll") {
				enroll = name
			}
		}
		if _, err := app.toolReg.Execute(context.Background(), enroll, map[string]any{"x": "1"}); err != nil {
			t.Fatal(err)
		}
		acts := app.pendingActViews(id)
		if err := app.alwaysAct(context.Background(), id, acts[0].ID); err != nil {
			t.Fatal(err)
		}

		app.testUninstallPersist = func(c *Config) (bool, error) {
			pub, err := saveConfig(c)
			if err != nil {
				return pub, err
			}
			return true, errors.New("injected post-publication dir-sync error")
		}
		err := app.UninstallPlugin(id)
		if err == nil || !strings.Contains(err.Error(), "injected post-publication dir-sync error") {
			t.Fatalf("expected post-publication dir-sync error surfaced, got: %v", err)
		}

		if _, statErr := os.Stat(filepath.Join(r.dir, "plugins", id)); !os.IsNotExist(statErr) {
			t.Fatalf("post-publication dir-sync error left slot behind: %v", statErr)
		}
		if app.hasStandingOwners(id) {
			t.Fatal("post-publication dir-sync error left standing owners behind")
		}
		if _, listed := r.loadConfigFromDisk(t).Plugins.Grants[id]; listed {
			t.Fatal("published revocation missing on disk")
		}
	})

	t.Run("kept_only_retry_uses_parseKept_plus_separator", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.keptonly"
		cfg := r.newConfig(t, "T1")
		app := r.startApp(t, cfg)
		defer stopApp(t, app)

		kept := keptPath(id, id+"-1.0.0.aiiospkg")
		if err := os.MkdirAll(filepath.Dir(kept), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kept, []byte("kept-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := app.UninstallPlugin(id); err != nil {
			t.Fatalf("kept-only UninstallPlugin failed: %v", err)
		}
		if _, err := os.Stat(kept); !os.IsNotExist(err) {
			t.Fatalf("kept file survived UninstallPlugin: %v", err)
		}

		if err := app.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "is not installed") {
			t.Fatalf("second UninstallPlugin with nothing left must refuse: %v", err)
		}
	})
}

func TestUserDataPublisherContinuitySetAsideAndExplicitRemoval(t *testing.T) {
	t.Run("same_publisher_reinstall_keeps_data_and_resets_grants_and_Q2a_catalog", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.samepub"
		settingsDecl := `[{"key":"api_key","type":"secret","title":"Key"},{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "ring4.memory", "fs.private", "net.outbound:api.example.test:443"}
		pkgA := r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps,
			settingsJSON: settingsDecl,
			wasm:         wasmgen.CannedCaller([]byte(`{"operation":"settings.get"}`)),
		})
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)

		url, sha := servePackage(t, pkgA)
		catIdx := plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
			{ID: id, Version: "1.0.0", Tier: "T1", Summary: "samepub",
				Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: url, SHA256: sha, Size: int64(len(pkgA))}}},
		}}
		cfg := r.newConfig(t, "T1")
		cfg.Plugins.CatalogDir = r.signedCatalogDir(t, catIdx)
		cfg.Plugins.Grants = map[string]broker.Grant{id: {KV: true, Memory: true, Voice: true, Files: true}}
		app := r.startApp(t, cfg)
		defer stopApp(t, app)
		app.pkgFetch = loopbackFetcher()
		waitPluginActive(t, app, id, "1.0.0", "org.example")

		if err := app.store.PluginKVPut(store.PluginScope{PluginID: id}, "cursor", "alice-42", false, 16, 1<<16); err != nil {
			t.Fatal(err)
		}
		if err := app.store.PluginMemoryAdd(store.PluginScope{PluginID: id}, store.PluginMemory{ID: "m-alice", Text: "alice memory"}, 0, ""); err != nil {
			t.Fatal(err)
		}
		privDir := pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id)
		if err := os.MkdirAll(privDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(privDir, "note.txt"), []byte("alice-note"), 0o600); err != nil {
			t.Fatal(err)
		}
		modelDir := pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-models"), id)
		if err := os.MkdirAll(modelDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modelDir, "model.bin"), []byte("alice-model"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": "alice-v1"}); err != nil {
			t.Fatal(err)
		}
		if err := app.SetPluginSecret(id, "api_key", "sk-alice-key"); err != nil {
			t.Fatal(err)
		}

		if err := app.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		waitPluginInactive(t, app, id)
		views, verr := app.pluginStoredViews()
		if verr != "" || len(views) != 1 {
			t.Fatalf("expected 1 stored view after uninstall, got %+v (%q)", views, verr)
		}
		v := views[0]
		if v.ID != id || v.Memories != 1 || v.Keys != 1 || v.Files != 1 || v.Models != 1 || v.Settings != 1 || v.SetAside {
			t.Fatalf("unexpected stored view after uninstall: %+v", v)
		}

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)
		app.rescanPlugins(context.Background())
		ap := waitPluginActive(t, app, id, "1.0.0", "org.example")
		if _, granted := app.configSnapshot().Plugins.Grants[id]; granted {
			t.Fatalf("drop-in reinstall inherited grants: %+v", app.configSnapshot().Plugins.Grants[id])
		}
		if val, ok, err := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "cursor"); err != nil || !ok || val != "alice-42" {
			t.Fatalf("same publisher lost KV: %q %v %v", val, ok, err)
		}
		if b, err := os.ReadFile(filepath.Join(privDir, "note.txt")); err != nil || string(b) != "alice-note" {
			t.Fatalf("same publisher lost private file: %q %v", b, err)
		}
		if b, err := os.ReadFile(filepath.Join(modelDir, "model.bin")); err != nil || string(b) != "alice-model" {
			t.Fatalf("same publisher lost legacy model: %q %v", b, err)
		}

		res, err := app.toolReg.Execute(context.Background(), ap.ToolNames[0], map[string]any{})
		if err != nil || !strings.Contains(res.Output, "alice-v1") || strings.Contains(res.Output, "api_key") {
			t.Fatalf("same publisher settings.get unexpected: %v %+v", err, res)
		}

		if err := app.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		waitPluginInactive(t, app, id)
		if err := app.InstallFromCatalog(context.Background(), id); err != nil {
			t.Fatalf("InstallFromCatalog after uninstall: %v", err)
		}
		g := app.configSnapshot().Plugins.Grants[id]
		if !g.KV || !g.Memory || g.Voice || g.Files || len(g.Hosts) != 0 || len(g.CredentialHandles) != 0 || len(g.AutoConfirm) != 0 {
			t.Fatalf("Q2(a) catalog reinstall must grant only declared InstallGrant fields: %+v", g)
		}
	})

	t.Run("different_publisher_and_T0_set_aside_and_independent_removal", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.crosspub"
		settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "ring4.memory", "fs.private"}
		pkgA := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", capabilities: caps, settingsJSON: settingsDecl, wasm: wasmgen.CannedCaller([]byte(`{"operation":"settings.get"}`))})
		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "B", capabilities: caps, settingsJSON: settingsDecl, wasm: wasmgen.CannedCaller([]byte(`{"operation":"settings.get"}`))})
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)

		app := r.startApp(t, r.newConfig(t, "T0"))
		defer stopApp(t, app)
		waitPluginActive(t, app, id, "1.0.0", "org.example")

		if err := app.store.PluginKVPut(store.PluginScope{PluginID: id}, "k", "alice-secret-data", false, 16, 1<<16); err != nil {
			t.Fatal(err)
		}
		if err := app.store.PluginMemoryAdd(store.PluginScope{PluginID: id}, store.PluginMemory{ID: "m1", Text: "alice private note"}, 0, ""); err != nil {
			t.Fatal(err)
		}
		privDir := pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id)
		if err := os.MkdirAll(privDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(privDir, "secret.txt"), []byte("alice-file"), 0o600); err != nil {
			t.Fatal(err)
		}
		modelDir := pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-models"), id)
		if err := os.MkdirAll(modelDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modelDir, "weights.bin"), []byte("alice-weights"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": "alice-model"}); err != nil {
			t.Fatal(err)
		}

		if err := app.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:other"); err == nil || !strings.Contains(err.Error(), "refusing side-by-side publisher change") {
			t.Fatalf("side-by-side publisher change must refuse while serving: %v", err)
		}
		if val, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "k"); !ok || val != "alice-secret-data" {
			t.Fatal("refused side-by-side publisher change mutated live storage")
		}

		if err := app.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		waitPluginInactive(t, app, id)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		app.rescanPlugins(context.Background())
		apB := waitPluginActive(t, app, id, "1.0.0", "org.other")

		if _, ok, err := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "k"); err != nil || ok {
			t.Fatalf("Publisher B saw Publisher A's KV: ok=%v err=%v", ok, err)
		}
		if cnt, err := app.store.PluginMemoryCount(store.PluginScope{PluginID: id}); err != nil || cnt != 0 {
			t.Fatalf("Publisher B saw Publisher A's memories: %d %v", cnt, err)
		}
		if _, err := os.Stat(filepath.Join(privDir, "secret.txt")); !os.IsNotExist(err) {
			t.Fatalf("Publisher B saw Publisher A's private file: %v", err)
		}
		if _, err := os.Stat(filepath.Join(modelDir, "weights.bin")); !os.IsNotExist(err) {
			t.Fatalf("Publisher B saw Publisher A's legacy model: %v", err)
		}
		res, err := app.toolReg.Execute(context.Background(), apB.ToolNames[0], map[string]any{})
		if err != nil || strings.Contains(res.Output, "alice-model") {
			t.Fatalf("Publisher B saw Publisher A's settings via settings.get: %v %+v", err, res)
		}

		views, verr := app.pluginStoredViews()
		if verr != "" {
			t.Fatal(verr)
		}
		var saView *dashboard.PluginStoredView
		for i := range views {
			if views[i].SetAside && views[i].ForPlugin == id {
				saView = &views[i]
			}
		}
		if saView == nil || saView.PriorPublisher != "org.example" || !strings.Contains(saView.Reason, "publisher changed (org.example -> org.other)") || saView.Memories != 1 || saView.Keys != 1 || saView.Files != 1 || saView.Models != 1 || saView.Settings != 1 {
			t.Fatalf("unexpected set-aside view: %+v (all=%+v)", saView, views)
		}
		memPage, err := app.PluginStoredPage(dashboard.PluginStoredRequest{Plugin: saView.ID, Kind: "memories"})
		if err != nil || len(memPage.Memories) != 1 || memPage.Memories[0].Text != "alice private note" {
			t.Fatalf("operator could not read set-aside memories: %+v %v", memPage, err)
		}
		saSecretPath := filepath.Join(pluginhost.PluginSetAsideDir(filepath.Join(r.dir, "plugins-data"), saView.ID), "secret.txt")
		if got, err := os.ReadFile(saSecretPath); err != nil || string(got) != "alice-file" {
			t.Fatalf("set-aside private file missing or altered (%s): got=%q err=%v", saSecretPath, string(got), err)
		}
		saWeightsPath := filepath.Join(pluginhost.PluginSetAsideDir(filepath.Join(r.dir, "plugins-models"), saView.ID), "weights.bin")
		if got, err := os.ReadFile(saWeightsPath); err != nil || string(got) != "alice-weights" {
			t.Fatalf("set-aside legacy model missing or altered (%s): got=%q err=%v", saWeightsPath, string(got), err)
		}

		if err := app.store.PluginKVPut(store.PluginScope{PluginID: id}, "bob_k", "bob-val", false, 16, 1<<16); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(privDir, "bob.txt"), []byte("bob-file"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": "bob-model"}); err != nil {
			t.Fatal(err)
		}
		if err := app.RemovePluginStored(saView.ID); err != nil {
			t.Fatalf("RemovePluginStored(set-aside): %v", err)
		}
		if _, err := os.Stat(pluginhost.PluginSetAsideDir(filepath.Join(r.dir, "plugins-data"), saView.ID)); !os.IsNotExist(err) {
			t.Fatalf("set-aside private dir survived removal: %v", err)
		}
		if _, err := os.Stat(pluginhost.PluginSetAsideDir(filepath.Join(r.dir, "plugins-models"), saView.ID)); !os.IsNotExist(err) {
			t.Fatalf("set-aside models dir survived removal: %v", err)
		}

		if val, ok, err := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "bob_k"); err != nil || !ok || val != "bob-val" {
			t.Fatalf("removing set-aside touched Publisher B's KV: %q %v %v", val, ok, err)
		}
		if b, err := os.ReadFile(filepath.Join(privDir, "bob.txt")); err != nil || string(b) != "bob-file" {
			t.Fatalf("removing set-aside touched Publisher B's private file: %q %v", b, err)
		}
		if app.configSnapshot().Plugins.Settings[id]["model"] != "bob-model" {
			t.Fatal("removing set-aside touched Publisher B's settings")
		}

		if err := app.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		waitPluginInactive(t, app, id)
		pkgT0 := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "T0", capabilities: caps, settingsJSON: settingsDecl, wasm: wasmgen.CannedCaller([]byte(`{"operation":"settings.get"}`))})
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgT0)
		app.rescanPlugins(context.Background())
		apT0 := waitPluginActive(t, app, id, "1.0.0", "")
		if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "bob_k"); ok {
			t.Fatal("T0 reinstall saw Publisher B's persistent KV")
		}
		res, err = app.toolReg.Execute(context.Background(), apT0.ToolNames[0], map[string]any{})
		if err != nil || strings.Contains(res.Output, "bob-model") {
			t.Fatalf("T0 reinstall saw Publisher B's settings: %v %+v", err, res)
		}
	})

	t.Run("direct_RemovePluginStored_removes_private_dir_legacy_models_and_keeps_foreign_symlink", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.directrm"
		app := r.startApp(t, r.newConfig(t, "T1"))
		defer stopApp(t, app)

		if err := app.store.PluginKVPut(store.PluginScope{PluginID: id}, "k", "v", false, 16, 1<<16); err != nil {
			t.Fatal(err)
		}
		dataBase := filepath.Join(r.dir, "plugins-data")
		modelsBase := filepath.Join(r.dir, "plugins-models")
		privDir := pluginhost.PluginStorageDir(dataBase, id)
		modelDir := pluginhost.PluginStorageDir(modelsBase, id)
		if err := os.MkdirAll(privDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(privDir, "f.txt"), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		ownLink := pluginhost.PluginLegacyDir(dataBase, id)
		if err := os.Symlink(privDir, ownLink); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(modelDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modelDir, "m.bin"), []byte("model"), 0o600); err != nil {
			t.Fatal(err)
		}

		extTarget := t.TempDir()
		extFile := filepath.Join(extTarget, "keep.txt")
		if err := os.WriteFile(extFile, []byte("precious"), 0o600); err != nil {
			t.Fatal(err)
		}
		foreignLink := pluginhost.PluginLegacyDir(dataBase, "org.example.foreign")
		if err := os.Symlink(extTarget, foreignLink); err != nil {
			t.Fatal(err)
		}
		orig := app.configSnapshot()
		if err := app.commitConfig(orig, func(c *Config) {
			c.Plugins.Settings = withSetting(c.Plugins.Settings, id, "model", "kept")
		}, nil, nil); err != nil {
			t.Fatal(err)
		}

		if err := app.RemovePluginStored(id); err != nil {
			t.Fatalf("RemovePluginStored: %v", err)
		}
		if _, err := os.Stat(privDir); !os.IsNotExist(err) {
			t.Fatalf("private dir survived RemovePluginStored (gap 4): %v", err)
		}
		if _, err := os.Lstat(ownLink); !os.IsNotExist(err) {
			t.Fatalf("own compat symlink survived RemovePluginStored: %v", err)
		}
		if _, err := os.Stat(modelDir); !os.IsNotExist(err) {
			t.Fatalf("legacy model dir survived RemovePluginStored (gap 5): %v", err)
		}
		if len(app.configSnapshot().Plugins.Settings[id]) != 0 {
			t.Fatal("retained settings survived RemovePluginStored on uninstalled plugin")
		}
		if b, err := os.ReadFile(extFile); err != nil || string(b) != "precious" {
			t.Fatalf("foreign symlink target was damaged: %q %v", b, err)
		}
		if views, _ := app.pluginStoredViews(); len(views) != 0 {
			t.Fatalf("expected 0 stored views after removal, got %+v", views)
		}
	})
}

func TestSetAsideCrashRecoveryAcrossRestart(t *testing.T) {
	t.Run("interrupt_between_data_and_models_move_then_restart", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.crashdir"
		settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "ring4.memory", "fs.private"}
		pkgA := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", capabilities: caps, settingsJSON: settingsDecl})
		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "B", capabilities: caps, settingsJSON: settingsDecl})
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)

		app := r.startApp(t, r.newConfig(t, "T1"))
		stopped := false
		defer func() {
			if !stopped {
				stopApp(t, app)
			}
		}()
		waitPluginActive(t, app, id, "1.0.0", "org.example")

		if err := app.store.PluginKVPut(store.PluginScope{PluginID: id}, "k", "v", false, 16, 1<<16); err != nil {
			t.Fatal(err)
		}
		privDir := pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id)
		modelDir := pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-models"), id)
		if err := os.MkdirAll(privDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(privDir, "p.txt"), []byte("priv"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(modelDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modelDir, "m.bin"), []byte("mod"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": "alice"}); err != nil {
			t.Fatal(err)
		}
		if err := app.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		waitPluginInactive(t, app, id)

		var firstBucket string
		app.testAfterSetAsideDataMove = func(pid, bucketID string) error {
			firstBucket = bucketID
			return errors.New("simulated exit between plugins-data and plugins-models move")
		}
		err := app.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:other")
		if err == nil || firstBucket == "" {
			t.Fatalf("expected injected crash with bucketID, got err=%v bucket=%q", err, firstBucket)
		}

		if _, err := os.Stat(filepath.Join(pluginhost.PluginSetAsideDir(filepath.Join(r.dir, "plugins-data"), firstBucket), "p.txt")); err != nil {
			t.Fatalf("plugins-data was not at firstBucket: %v", err)
		}
		if _, err := os.Stat(filepath.Join(modelDir, "m.bin")); err != nil {
			t.Fatalf("plugins-models should still be at source mid-crash: %v", err)
		}

		stopApp(t, app)
		stopped = true
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		app = r.startApp(t, r.loadConfigFromDisk(t))
		stopped = false
		waitPluginActive(t, app, id, "1.0.0", "org.other")

		views, verr := app.pluginStoredViews()
		if verr != "" {
			t.Fatal(verr)
		}
		var saRows []dashboard.PluginStoredView
		for _, v := range views {
			if v.SetAside {
				saRows = append(saRows, v)
			}
		}
		if len(saRows) != 1 || saRows[0].ID != firstBucket || saRows[0].Keys != 1 || saRows[0].Files != 1 || saRows[0].Models != 1 || saRows[0].Settings != 1 {
			t.Fatalf("restart must finish with ONE copy at firstBucket %s, got: %+v", firstBucket, saRows)
		}
		for _, base := range []string{filepath.Join(r.dir, "plugins-data"), filepath.Join(r.dir, "plugins-models")} {
			entries, err := os.ReadDir(filepath.Join(base, ".setaside"))
			if err != nil || len(entries) != 1 {
				t.Fatalf("expected exactly 1 .setaside dir under %s, got %v (err=%v)", base, entries, err)
			}
		}
	})

	t.Run("unwritable_config_refuses_activation_and_recovers_without_duplicate_bucket", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.cfgfail"
		settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "fs.private"}
		pkgA := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", capabilities: caps, settingsJSON: settingsDecl})
		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "B", capabilities: caps, settingsJSON: settingsDecl})
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)

		app := r.startApp(t, r.newConfig(t, "T1"))
		stopped := false
		defer func() {
			if !stopped {
				stopApp(t, app)
			}
		}()
		waitPluginActive(t, app, id, "1.0.0", "org.example")
		if _, err := app.applyConfigChange(map[string]any{"plugins.settings." + id + ".model": "alice-secret"}); err != nil {
			t.Fatal(err)
		}
		if err := app.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		waitPluginInactive(t, app, id)

		var bucket1 atomic.Pointer[string]
		app.ownersMu.Lock()
		app.testBeforeSetAsideFinalize = func(pid, bucketID string) error {
			b := bucketID
			bucket1.CompareAndSwap(nil, &b)
			return errors.New("injected config.json write refusal")
		}
		app.ownersMu.Unlock()
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		app.rescanPlugins(context.Background())
		waitUntil(t, func() bool { return bucket1.Load() != nil }, "set-aside hook to fire")
		gotBucket1 := *bucket1.Load()

		time.Sleep(150 * time.Millisecond)
		if ap := app.activePlugin(id); ap != nil {
			t.Fatalf("Publisher B activated despite config-clear failure: %+v", ap)
		}

		stopApp(t, app)
		stopped = true
		app = r.startApp(t, r.loadConfigFromDisk(t))
		stopped = false
		waitPluginActive(t, app, id, "1.0.0", "org.other")
		if len(app.configSnapshot().Plugins.Settings[id]) != 0 {
			t.Fatalf("old settings survived after retry: %+v", app.configSnapshot().Plugins.Settings[id])
		}
		views, _ := app.pluginStoredViews()
		saCount := 0
		for _, v := range views {
			if v.SetAside {
				saCount++
				if v.ID != gotBucket1 || v.Settings != 1 {
					t.Fatalf("expected single set-aside bucket %s with 1 setting, got %+v", gotBucket1, v)
				}
			}
		}
		if saCount != 1 {
			t.Fatalf("expected 1 set-aside row after retry, got %d (%+v)", saCount, views)
		}
	})
}

func TestUpgradeBoundaryAdoptionVsAbsentSlotAndLegacyDir(t *testing.T) {
	seedPre023Data := func(t *testing.T, r *uninstallRig, id, kvVal, legacyText, settingVal string) {
		t.Helper()
		st, err := store.New(filepath.Join(r.dir, "aii.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.PluginKVPut(store.PluginScope{PluginID: id}, "pre", kvVal, false, 16, 1<<16); err != nil {
			st.Close()
			t.Fatal(err)
		}
		st.Close()

		legacyDir := pluginhost.PluginLegacyDir(filepath.Join(r.dir, "plugins-data"), id)
		if err := os.MkdirAll(legacyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(legacyDir, "legacy.txt"), []byte(legacyText), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("surviving_upgrade_slot_and_directory_alias_separation", func(t *testing.T) {
		r := newUninstallRig(t)
		const verifiedID = "org.example.notes"
		const aliasDir = "notes-dev"
		settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "fs.private"}

		seedPre023Data(t, r, verifiedID, "notes-pre", "notes-legacy-file", "notes-m")
		seedPre023Data(t, r, aliasDir, "alias-pre", "alias-legacy-file", "alias-m")

		pkgNotes := r.buildPackage(t, pkgBuildOpts{id: verifiedID, publisher: "A", capabilities: caps, settingsJSON: settingsDecl})
		r.writeSlotPkg(t, aliasDir, verifiedID+"-1.0.0.aiiospkg", pkgNotes)

		cfg := r.newConfig(t, "T1")
		cfg.Plugins.Settings = map[string]map[string]any{
			verifiedID: {"model": "notes-m"},
			aliasDir:   {"model": "alias-m"},
		}
		app := r.startApp(t, cfg)
		defer stopApp(t, app)
		waitPluginActive(t, app, verifiedID, "1.0.0", "org.example")

		if val, ok, err := app.store.PluginKVGet(store.PluginScope{PluginID: verifiedID}, "pre"); err != nil || !ok || val != "notes-pre" {
			t.Fatalf("surviving upgrade slot lost pre-0.2.3 KV: %q %v %v", val, ok, err)
		}
		if app.configSnapshot().Plugins.Settings[verifiedID]["model"] != "notes-m" {
			t.Fatal("surviving upgrade slot lost pre-0.2.3 settings")
		}
		migrated := filepath.Join(pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), verifiedID), "legacy.txt")
		if b, err := os.ReadFile(migrated); err != nil || string(b) != "notes-legacy-file" {
			t.Fatalf("surviving upgrade slot lost real legacy file: %q %v", b, err)
		}

		pkgAlias := r.buildPackage(t, pkgBuildOpts{id: aliasDir, publisher: "A", capabilities: caps, settingsJSON: settingsDecl})
		r.writeSlotPkg(t, "alias-slot", aliasDir+"-1.0.0.aiiospkg", pkgAlias)
		app.rescanPlugins(context.Background())
		waitPluginActive(t, app, aliasDir, "1.0.0", "org.example")

		if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: aliasDir}, "pre"); ok {
			t.Fatal("directory alias wrongly adopted unrelated unattributed KV")
		}
		if len(app.configSnapshot().Plugins.Settings[aliasDir]) != 0 {
			t.Fatal("directory alias wrongly adopted unrelated unattributed settings")
		}
		aliasPriv := filepath.Join(pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), aliasDir), "legacy.txt")
		if _, err := os.Stat(aliasPriv); !os.IsNotExist(err) {
			t.Fatalf("directory alias wrongly adopted unrelated real legacy dir: %v", err)
		}
	})

	t.Run("absent_slot_at_upgrade_boundary_fresh_install_and_restart_sets_aside_real_legacy_dir", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.uninstalled022"
		settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "fs.private"}

		seedPre023Data(t, r, id, "old-022-val", "old-022-file", "old-022-model")
		cfg := r.newConfig(t, "T1")
		cfg.Plugins.Settings = map[string]map[string]any{id: {"model": "old-022-model"}}

		app := r.startApp(t, cfg)
		stopApp(t, app)

		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "B", capabilities: caps, settingsJSON: settingsDecl})
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		app = r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, app)
		waitPluginActive(t, app, id, "1.0.0", "org.other")

		if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "pre"); ok {
			t.Fatal("absent-at-upgrade-boundary data was wrongly adopted after fresh install and restart")
		}
		if len(app.configSnapshot().Plugins.Settings[id]) != 0 {
			t.Fatal("absent-at-upgrade-boundary settings were wrongly adopted")
		}
		privFile := filepath.Join(pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id), "legacy.txt")
		if _, err := os.Stat(privFile); !os.IsNotExist(err) {
			t.Fatalf("upgradeStorageDir wrongly adopted real legacy dir for absent-at-upgrade-boundary plugin: %v", err)
		}
		views, _ := app.pluginStoredViews()
		foundSA := false
		for _, v := range views {
			if v.SetAside && v.ForPlugin == id && v.PriorPublisher == "" && v.Keys == 1 && v.Files == 1 && v.Settings == 1 {
				foundSA = true
			}
		}
		if !foundSA {
			t.Fatalf("expected unattributed set-aside row for %s, got %+v", id, views)
		}
	})

	t.Run("publisher_changed_between_upgrade_snapshot_and_first_activation_sets_aside", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.swapped"
		settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
		caps := []string{"ring4.kv", "fs.private"}

		seedPre023Data(t, r, id, "snap-alice-val", "snap-alice-file", "snap-alice-model")
		pkgA := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "A", capabilities: caps, settingsJSON: settingsDecl})
		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, publisher: "B", capabilities: caps, settingsJSON: settingsDecl})

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)
		cfg := r.newConfig(t, "none")
		cfg.Plugins.Settings = map[string]map[string]any{id: {"model": "snap-alice-model"}}
		app := r.startApp(t, cfg)
		stopApp(t, app)

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		cfg2 := r.loadConfigFromDisk(t)
		cfg2.Plugins.Autoload = "T1"
		if _, err := saveConfig(cfg2); err != nil {
			t.Fatal(err)
		}
		app = r.startApp(t, cfg2)
		defer stopApp(t, app)
		waitPluginActive(t, app, id, "1.0.0", "org.other")

		if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "pre"); ok {
			t.Fatal("publisher changed after upgrade snapshot wrongly adopted prior unattributed KV")
		}
		if len(app.configSnapshot().Plugins.Settings[id]) != 0 {
			t.Fatal("publisher changed after upgrade snapshot wrongly adopted prior settings")
		}
		privFile := filepath.Join(pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id), "legacy.txt")
		if _, err := os.Stat(privFile); !os.IsNotExist(err) {
			t.Fatalf("publisher changed after upgrade snapshot wrongly adopted real legacy dir: %v", err)
		}
	})
}

func (r *uninstallRig) seedPreUpgradeKV(t *testing.T, id, key, val string) {
	t.Helper()
	st, err := store.New(filepath.Join(r.dir, "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PluginKVPut(store.PluginScope{PluginID: id}, key, val, false, 16, 1<<16); err != nil {
		st.Close()
		t.Fatal(err)
	}
	st.Close()
}

func TestUninstallBeforeFirstStartUsesUpgradeBoundaryNotWaitingSlot(t *testing.T) {
	settingsDecl := `[{"key":"model","type":"string","title":"Model"}]`
	t.Run("held_package_over_absent_boundary_marks_unowned_not_waiting_publisher", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.held"
		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, version: "1.0.0", publisher: "B", capabilities: []string{"ring4.kv"}, settingsJSON: settingsDecl})

		r.seedPreUpgradeKV(t, id, "pre", "prior-secret")
		cfg := r.newConfig(t, "none")
		cfg.Plugins.Settings = map[string]map[string]any{id: {"model": "prior-model"}}
		app := r.startApp(t, cfg)
		defer stopApp(t, app)

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		if app.activePlugin(id) != nil {
			t.Fatal("expected package to remain inactive before first Start")
		}
		if err := app.UninstallPlugin(id); err != nil {
			t.Fatalf("UninstallPlugin(held): %v", err)
		}

		book, err := app.store.PluginOwners()
		if err != nil {
			t.Fatal(err)
		}
		rec := book.Plugins[id]
		if rec == nil || rec.DataPublisher != "" || !rec.Unowned {
			t.Fatalf("held uninstall over absent boundary assigned wrong owner: %+v", rec)
		}

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		app.cfgMu.Lock()
		app.cfg.Plugins.Autoload = "T1"
		app.cfgMu.Unlock()
		rescanUntilActive(t, app, id, "1.0.0", "org.other")
		if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "pre"); ok {
			t.Fatal("Publisher B wrongly adopted unattributed KV after held-package uninstall")
		}
		if len(app.configSnapshot().Plugins.Settings[id]) != 0 {
			t.Fatal("Publisher B wrongly adopted unattributed settings after held-package uninstall")
		}
	})

	t.Run("held_swap_over_incumbent_boundary_preserves_incumbent_owner", func(t *testing.T) {
		r := newUninstallRig(t)
		const id = "org.example.heldswap"
		pkgA := r.buildPackage(t, pkgBuildOpts{id: id, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv"}})
		pkgB := r.buildPackage(t, pkgBuildOpts{id: id, version: "1.0.0", publisher: "B", capabilities: []string{"ring4.kv"}})

		r.seedPreUpgradeKV(t, id, "pre", "alice-secret")
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)
		cfg := r.newConfig(t, "none")
		app := r.startApp(t, cfg)
		defer stopApp(t, app)

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		if err := app.UninstallPlugin(id); err != nil {
			t.Fatalf("UninstallPlugin(swapped waiting): %v", err)
		}

		book, err := app.store.PluginOwners()
		if err != nil {
			t.Fatal(err)
		}
		rec := book.Plugins[id]
		if rec == nil || rec.DataPublisher != "org.example" || rec.Unowned {
			t.Fatalf("expected incumbent owner org.example, got %+v", rec)
		}
		if _, listed := book.UpgradeSlots[id]; listed {
			t.Fatalf("UpgradeSlots[%s] survived uninstall", id)
		}

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgB)
		app.cfgMu.Lock()
		app.cfg.Plugins.Autoload = "T1"
		app.cfgMu.Unlock()
		rescanUntilActive(t, app, id, "1.0.0", "org.other")
		if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "pre"); ok {
			t.Fatal("Publisher B wrongly adopted incumbent Publisher A's data after pre-Start uninstall")
		}
	})
}

// rescanUntilActive waits for a plugin raised to autoload after an uninstall. A background sweep woken just before the
// raise, by the uninstall's poke or by the package written beside it, can read the config before autoload was raised;
// its policy is numbered when it applies, not when it read, so it can carry a later revision than the test's own
// rescan and win. In the product a settings change pokes the sweep and rescans have one entry point; this test raises
// autoload directly and rescans itself, so it scans again, about once a second, until the plugin is active
// (2026-12-07, a full-race gate's scope stage).
func rescanUntilActive(t *testing.T, app *App, id, wantVersion, wantPub string) {
	t.Helper()
	polls := 0
	waitUntil(t, func() bool {
		if ap := app.activePlugin(id); ap != nil && ap.Version == wantVersion && ap.PublisherID == wantPub {
			return true
		}
		if polls%10 == 0 {
			app.rescanPlugins(context.Background())
		}
		polls++
		return false
	}, "plugin "+id+" to activate")
}

func TestAmbiguousLegacyDirSurvivesRemovalAndSetAside(t *testing.T) {
	r := newUninstallRig(t)
	const idDot = "org.example.a"
	const idUnder = "org.example_a"
	if pluginhost.PluginLegacyDir(filepath.Join(r.dir, "plugins-data"), idDot) != pluginhost.PluginLegacyDir(filepath.Join(r.dir, "plugins-data"), idUnder) {
		t.Fatal("test fixture IDs must share the same legacy directory name")
	}

	pkgDot := r.buildPackage(t, pkgBuildOpts{id: idDot, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv", "fs.private"}})
	pkgUnder := r.buildPackage(t, pkgBuildOpts{id: idUnder, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv", "fs.private"}})
	r.writeSlotPkg(t, idDot, idDot+"-1.0.0.aiiospkg", pkgDot)
	r.writeSlotPkg(t, idUnder, idUnder+"-1.0.0.aiiospkg", pkgUnder)

	legacyDir := pluginhost.PluginLegacyDir(filepath.Join(r.dir, "plugins-data"), idDot)
	sentinel := filepath.Join(legacyDir, "sentinel.txt")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("shared-legacy-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.seedPreUpgradeKV(t, idDot, "k", "db-survives")

	app := r.startApp(t, r.newConfig(t, "none"))
	defer stopApp(t, app)

	views, verr := app.pluginStoredViews()
	if !strings.Contains(verr, "legacy plugin data ownership") || !strings.Contains(verr, "is also claimed by") {
		t.Fatalf("pluginStoredViews hid ambiguous legacy dir ownership: verr=%q", verr)
	}
	for _, v := range views {
		if v.ID == idDot && v.Files != 0 {
			t.Fatalf("ambiguous legacy dir files were attributed to %s: %+v", idDot, v)
		}
	}

	if err := app.RemovePluginStored(idDot); err == nil {
		t.Fatal("RemovePluginStored succeeded despite colliding verified legacy owner")
	}
	gotBytes, err := os.ReadFile(sentinel)
	if err != nil || string(gotBytes) != "shared-legacy-bytes" {
		t.Fatalf("ambiguous legacy sentinel was modified or removed: %q (%v)", string(gotBytes), err)
	}
	if v, ok, err := app.store.PluginKVGet(store.PluginScope{PluginID: idDot}, "k"); err != nil || !ok || v != "db-survives" {
		t.Fatalf("SQLite KV was deleted despite legacy ownership refusal: ok=%v val=%q err=%v", ok, v, err)
	}

	if err := app.reconcilePluginPublisher(context.Background(), idDot, packagefmt.TierT1, "org.other", "hash-other"); err == nil {
		t.Fatal("reconcilePluginPublisher succeeded despite colliding verified legacy owner")
	}
	gotBytes, err = os.ReadFile(sentinel)
	if err != nil || string(gotBytes) != "shared-legacy-bytes" {
		t.Fatalf("ambiguous legacy sentinel did not survive set-aside refusal: %q (%v)", string(gotBytes), err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "plugins-data", ".setaside")); !os.IsNotExist(err) {
		t.Fatalf("set-aside directory was created despite legacy collision refusal: %v", err)
	}
}

func TestActiveLinkedExternalStorageDirPreservedOnRemoveStored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory symlink fixture")
	}
	r := newUninstallRig(t)
	const id = "org.example.extlink"
	pkgA := r.buildPackage(t, pkgBuildOpts{id: id, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv", "fs.private"}})
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgA)

	extDir := t.TempDir()
	extFile := filepath.Join(extDir, "keep.txt")
	if err := os.WriteFile(extFile, []byte("operator external sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "keep2.txt"), []byte("second external file"), 0o600); err != nil {
		t.Fatal(err)
	}

	app := r.startApp(t, r.newConfig(t, "T1"))
	waitPluginActive(t, app, id, "1.0.0", "org.example")
	if err := app.store.PluginKVPut(store.PluginScope{PluginID: id}, "k", "active-db-row", false, 16, 1<<16); err != nil {
		t.Fatal(err)
	}
	stopApp(t, app)

	dataBase := filepath.Join(r.dir, "plugins-data")
	byID := pluginhost.PluginStorageDir(dataBase, id)
	if err := os.RemoveAll(byID); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extDir, byID); err != nil {
		t.Fatal(err)
	}

	app = r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, app)
	waitPluginActive(t, app, id, "1.0.0", "org.example")

	views, verr := app.pluginStoredViews()
	if verr != "" {
		t.Fatalf("pluginStoredViews: %s", verr)
	}
	matched := 0
	for _, v := range views {
		if v.ID != id {
			continue
		}
		matched++
		if v.DataFiles != 1 || v.Files != 1 || v.DataBytes != 0 {
			t.Fatalf("linked external dir traversed external target instead of reporting link-only (1 entry, 0 bytes): %+v", v)
		}
	}
	if matched != 1 {
		t.Fatalf("expected exactly 1 stored view for %q, got %d (views=%+v)", id, matched, views)
	}

	if err := clearDirEntries(dataBase, byID); err == nil {
		t.Fatal("clearDirEntries followed operator-linked external directory")
	}
	if got, err := os.ReadFile(extFile); err != nil || string(got) != "operator external sentinel" {
		t.Fatalf("external target file damaged by clearDirEntries: %q (%v)", string(got), err)
	}

	if err := app.RemovePluginStored(id); err == nil {
		t.Fatal("active RemovePluginStored succeeded on operator-linked external directory")
	}
	if got, err := os.ReadFile(extFile); err != nil || string(got) != "operator external sentinel" {
		t.Fatalf("external target file damaged by active RemovePluginStored: %q (%v)", string(got), err)
	}
	if v, ok, err := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "k"); err != nil || !ok || v != "active-db-row" {
		t.Fatalf("SQLite KV was deleted despite external-link containment refusal: ok=%v val=%q err=%v", ok, v, err)
	}

	if err := app.UninstallPlugin(id); err != nil {
		t.Fatalf("UninstallPlugin: %v", err)
	}
	waitPluginInactive(t, app, id)
	if err := app.RemovePluginStored(id); err != nil {
		t.Fatalf("inactive RemovePluginStored: %v", err)
	}
	if _, err := os.Lstat(byID); !os.IsNotExist(err) {
		t.Fatalf("inactive RemovePluginStored did not unlink .by-id symlink: %v", err)
	}
	if got, err := os.ReadFile(extFile); err != nil || string(got) != "operator external sentinel" {
		t.Fatalf("inactive RemovePluginStored damaged external target file: %q (%v)", string(got), err)
	}
	if _, ok, _ := app.store.PluginKVGet(store.PluginScope{PluginID: id}, "k"); ok {
		t.Fatal("inactive RemovePluginStored left DB KV row behind")
	}
}

type ownedDispatchProbeTool struct {
	name  string
	owner any
	calls atomic.Int32
}

func (p *ownedDispatchProbeTool) Name() string               { return p.name }
func (p *ownedDispatchProbeTool) Description() string        { return "dispatch owner probe" }
func (p *ownedDispatchProbeTool) Parameters() map[string]any { return map[string]any{"type": "object"} }
func (p *ownedDispatchProbeTool) DispatchOwner() any         { return p.owner }
func (p *ownedDispatchProbeTool) Execute(context.Context, map[string]any) (tools.Result, error) {
	p.calls.Add(1)
	return tools.Result{Output: `{"ok":true}`}, nil
}

func TestOperatorActDispatchOwnerBlocksSwappedImplementation(t *testing.T) {
	a := standingApp(t)
	defer a.bgCancel()
	const id = "org.example.actswap"
	const toolName = "pl_org_example_actswap_enroll"

	ap1 := &pluginhost.ActivePlugin{ID: id, Version: "1.0.0", Tier: packagefmt.TierT1, PublisherID: "org.example", PackageHash: "sha256:rel1"}
	ap2 := &pluginhost.ActivePlugin{ID: id, Version: "2.0.0", Tier: packagefmt.TierT1, PublisherID: "org.example", PackageHash: "sha256:rel2"}
	origTool := &ownedDispatchProbeTool{name: toolName, owner: ap1}
	replTool := &ownedDispatchProbeTool{name: toolName, owner: ap2}

	if _, err := a.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: toolName, Operation: "enroll", Summary: "unbound", Effects: "write.local", Args: map[string]any{"k": "1"},
	}); err == nil {
		t.Fatal("proposeAct accepted an unbound proposal with nil Owner")
	}
	if _, err := a.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: toolName, Operation: "enroll", Summary: "missing subject", Effects: "write.local", Args: map[string]any{"k": "2"},
		Owner: ap1, Subject: pluginhost.StandingSubject{Tier: packagefmt.TierT1},
	}); err == nil {
		t.Fatal("proposeAct accepted a T1 proposal with empty PublisherID")
	}

	addPlugin(a, ap1)
	if err := a.toolReg.RegisterDynamic(origTool, id); err != nil {
		t.Fatal(err)
	}
	validID, err := a.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: toolName, Operation: "enroll", Summary: "valid", Effects: "write.local", Args: map[string]any{"k": "valid"},
		Owner: ap1, Subject: pluginhost.StandingSubject{Tier: ap1.Tier, PublisherID: ap1.PublisherID, PackageHash: ap1.PackageHash},
	})
	if err != nil {
		t.Fatalf("proposeAct(valid): %v", err)
	}
	if err := a.decideAct(t.Context(), id, validID, true); err != nil {
		t.Fatalf("decideAct(valid): %v", err)
	}
	if origTool.calls.Load() != 1 || replTool.calls.Load() != 0 {
		t.Fatalf("valid confirmation wrong dispatch counts: orig=%d repl=%d", origTool.calls.Load(), replTool.calls.Load())
	}

	raceID, err := a.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: toolName, Operation: "enroll", Summary: "race", Effects: "write.local", Args: map[string]any{"k": "race"},
		Owner: ap1, Subject: pluginhost.StandingSubject{Tier: ap1.Tier, PublisherID: ap1.PublisherID, PackageHash: ap1.PackageHash},
	})
	if err != nil {
		t.Fatalf("proposeAct(race): %v", err)
	}
	a.testBeforeActExecute = func() {
		a.toolReg.Deregister(toolName)
		_ = a.toolReg.RegisterDynamic(replTool, id)
	}
	err = a.decideAct(t.Context(), id, raceID, true)
	a.testBeforeActExecute = nil
	if err == nil {
		t.Fatal("decideAct dispatched to replacement implementation swapped before Execute")
	}
	if origTool.calls.Load() != 1 || replTool.calls.Load() != 0 {
		t.Fatalf("swapped replacement executed under stale confirmation: orig=%d repl=%d", origTool.calls.Load(), replTool.calls.Load())
	}

	a.toolReg.Deregister(toolName)
	_ = a.toolReg.RegisterDynamic(origTool, id)
	staleConfirmID, err := a.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: toolName, Operation: "enroll", Summary: "stale-confirm", Effects: "write.local", Args: map[string]any{"k": "sc"},
		Owner: ap1, Subject: pluginhost.StandingSubject{Tier: ap1.Tier, PublisherID: ap1.PublisherID, PackageHash: ap1.PackageHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	staleAlwaysID, err := a.proposeAct(pluginhost.ActProposal{
		Plugin: id, Tool: toolName, Operation: "enroll", Summary: "stale-always", Effects: "write.local", Args: map[string]any{"k": "sa"},
		Owner: ap1, Subject: pluginhost.StandingSubject{Tier: ap1.Tier, PublisherID: ap1.PublisherID, PackageHash: ap1.PackageHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.pluginMu.Lock()
	a.plugins = []*pluginhost.ActivePlugin{ap2}
	a.pluginMu.Unlock()
	a.toolReg.Deregister(toolName)
	_ = a.toolReg.RegisterDynamic(replTool, id)

	if err := a.decideAct(t.Context(), id, staleConfirmID, true); err == nil {
		t.Fatal("stale confirm succeeded after activation swap")
	}
	if err := a.alwaysAct(t.Context(), id, staleAlwaysID); err == nil {
		t.Fatal("stale alwaysAct succeeded after activation swap")
	}
	if origTool.calls.Load() != 1 || replTool.calls.Load() != 0 {
		t.Fatalf("replacement received stale confirm/always: orig=%d repl=%d", origTool.calls.Load(), replTool.calls.Load())
	}
	if g := a.configSnapshot().Plugins.Grants[id]; len(g.AutoConfirm) != 0 {
		t.Fatalf("stale alwaysAct wrote auto_confirm grant: %+v", g.AutoConfirm)
	}
}

func TestFreshT0SameHashRestartKeepsDataAndSettings(t *testing.T) {
	r := newUninstallRig(t)
	const id = "org.example.t0same"
	settingsDecl := `[{"key":"voice","type":"string","title":"Voice","default":"alba"}]`
	pkgV1 := r.buildPackage(t, pkgBuildOpts{id: id, version: "1.0.0", publisher: "T0", capabilities: []string{"ring4.kv", "fs.private"}, settingsJSON: settingsDecl})

	cfg1 := r.newConfig(t, "T0")
	app1 := r.startApp(t, cfg1)
	book, err := app1.store.PluginOwners()
	if err != nil {
		t.Fatal(err)
	}
	if !book.Initialized || len(book.UpgradeT0Hashes) != 0 {
		t.Fatalf("expected clean initialized upgrade boundary with no UpgradeT0Hashes, got %+v", book)
	}

	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgV1)
	app1.rescanPlugins(context.Background())
	waitPluginActive(t, app1, id, "1.0.0", "")
	ap1 := app1.activePlugin(id)
	if ap1 == nil || ap1.PackageHash == "" {
		t.Fatalf("expected active T0 plugin with non-empty PackageHash, got %+v", ap1)
	}

	book, err = app1.store.PluginOwners()
	if err != nil {
		t.Fatal(err)
	}
	if rec := book.Plugins[id]; rec == nil || rec.DataPackageHash != ap1.PackageHash || rec.DataPublisher != "" || rec.Unowned {
		t.Fatalf("fresh T0 activation did not record DataPackageHash %q: %+v", ap1.PackageHash, rec)
	}

	if err := app1.store.PluginKVPut(store.PluginScope{PluginID: id}, "note", "same-hash-kv", false, 16, 1<<20); err != nil {
		t.Fatal(err)
	}
	privFile := filepath.Join(pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id), "memo.txt")
	if err := os.MkdirAll(filepath.Dir(privFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privFile, []byte("same-hash-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app1.applyConfigChange(map[string]any{"plugins.settings." + id + ".voice": "ryan"}); err != nil {
		t.Fatalf("save T0 setting: %v", err)
	}
	stopApp(t, app1)

	cfg2 := r.loadConfigFromDisk(t)
	app2 := r.startApp(t, cfg2)
	defer stopApp(t, app2)
	waitPluginActive(t, app2, id, "1.0.0", "")

	val, ok, err := app2.store.PluginKVGet(store.PluginScope{PluginID: id}, "note")
	if err != nil || !ok || val != "same-hash-kv" {
		t.Fatalf("same-hash T0 restart lost KV: ok=%v val=%q err=%v", ok, val, err)
	}
	raw, err := os.ReadFile(privFile)
	if err != nil || string(raw) != "same-hash-file" {
		t.Fatalf("same-hash T0 restart lost private file: err=%v body=%q", err, string(raw))
	}
	if got := app2.configSnapshot().Plugins.Settings[id]["voice"]; got != "ryan" {
		t.Fatalf("same-hash T0 restart lost saved setting: got=%v", got)
	}
	views, verr := app2.pluginStoredViews()
	if verr != "" {
		t.Fatalf("pluginStoredViews: %s", verr)
	}
	for _, v := range views {
		if v.SetAside {
			t.Fatalf("same-hash T0 restart created unexpected set-aside view: %+v", v)
		}
	}
}

func TestT0ChangedHashSetsAsideDataOnDiskAndNamesReasonInPluginViews(t *testing.T) {
	r := newUninstallRig(t)
	const id = "org.example.t0swap"
	settingsDecl := `[{"key":"voice","type":"string","title":"Voice","default":"alba"}]`
	pkgV1 := r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "T0",
		capabilities: []string{"ring4.kv", "fs.private"}, settingsJSON: settingsDecl,
		extraFiles: map[string][]byte{"build.txt": []byte("v1.0.0-build")},
	})
	pkgV2 := r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.1.0", publisher: "T0",
		capabilities: []string{"ring4.kv", "fs.private"}, settingsJSON: settingsDecl,
		extraFiles: map[string][]byte{"build.txt": []byte("v1.1.0-build")},
	})

	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", pkgV1)
	cfg1 := r.newConfig(t, "T0")
	app1 := r.startApp(t, cfg1)
	ap1 := waitPluginActive(t, app1, id, "1.0.0", "")
	hash1 := ap1.PackageHash
	if hash1 == "" {
		stopApp(t, app1)
		t.Fatalf("expected non-empty v1.0.0 T0 PackageHash, got %+v", ap1)
	}
	if err := app1.store.PluginKVPut(store.PluginScope{PluginID: id}, "secret_note", "v1-only", false, 16, 1<<20); err != nil {
		t.Fatal(err)
	}
	privFile := filepath.Join(pluginhost.PluginStorageDir(filepath.Join(r.dir, "plugins-data"), id), "v1.txt")
	if err := os.MkdirAll(filepath.Dir(privFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privFile, []byte("v1-private-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app1.applyConfigChange(map[string]any{"plugins.settings." + id + ".voice": "ryan"}); err != nil {
		t.Fatalf("save v1 setting: %v", err)
	}
	stopApp(t, app1)

	if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
		t.Fatal(err)
	}
	r.writeSlotPkg(t, id, id+"-1.1.0.aiiospkg", pkgV2)
	cfg2 := r.loadConfigFromDisk(t)
	app2 := r.startApp(t, cfg2)
	stopped2 := false
	defer func() {
		if !stopped2 {
			stopApp(t, app2)
		}
	}()
	waitPluginActive(t, app2, id, "1.1.0", "")
	ap2 := app2.activePlugin(id)
	if ap2 == nil || ap2.PackageHash == "" || ap2.PackageHash == hash1 {
		t.Fatalf("expected active v1.1.0 T0 plugin with distinct PackageHash (v1=%q), got %+v", hash1, ap2)
	}

	if val, ok, err := app2.store.PluginKVGet(store.PluginScope{PluginID: id}, "secret_note"); err != nil || ok {
		t.Fatalf("changed-hash T0 inherited prior KV: ok=%v val=%q err=%v", ok, val, err)
	}
	if _, err := os.Stat(privFile); !os.IsNotExist(err) {
		t.Fatalf("changed-hash T0 still has prior private file in active dir: err=%v", err)
	}
	if len(app2.configSnapshot().Plugins.Settings[id]) != 0 {
		t.Fatalf("changed-hash T0 inherited prior settings: %+v", app2.configSnapshot().Plugins.Settings[id])
	}

	state, err := app2.applyConfigChange(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var saView *dashboard.PluginStoredView
	for i := range state.Plugins.Stored {
		if state.Plugins.Stored[i].SetAside && state.Plugins.Stored[i].ForPlugin == id {
			saView = &state.Plugins.Stored[i]
			break
		}
	}
	if saView == nil {
		t.Fatalf("expected set-aside view for %s in dashboard state, got %+v", id, state.Plugins.Stored)
	}
	if saView.PriorPublisher != "" || !strings.Contains(saView.Reason, "unsigned package changed") ||
		saView.Keys != 1 || saView.Files != 1 || saView.Settings != 1 {
		t.Fatalf("set-aside view missing reason or counts: %+v", saView)
	}
	setAsideFile := filepath.Join(pluginhost.PluginSetAsideDir(filepath.Join(r.dir, "plugins-data"), saView.ID), "v1.txt")
	if gotBytes, err := os.ReadFile(setAsideFile); err != nil || string(gotBytes) != "v1-private-bytes" {
		t.Fatalf("set-aside file missing or altered on disk (%s): err=%v body=%q", setAsideFile, err, string(gotBytes))
	}
	if gotKV, ok, err := app2.store.PluginKVGet(store.PluginScope{PluginID: saView.ID}, "secret_note"); err != nil || !ok || gotKV != "v1-only" {
		t.Fatalf("set-aside KV missing from SQLite under bucket %s: ok=%v val=%q err=%v", saView.ID, ok, gotKV, err)
	}

	if _, err := app2.applyConfigChange(map[string]any{"plugins.settings." + id + ".voice": "nova"}); err != nil {
		t.Fatalf("save v1.1.0 setting: %v", err)
	}
	stopApp(t, app2)
	stopped2 = true

	cfg3 := r.loadConfigFromDisk(t)
	app3 := r.startApp(t, cfg3)
	defer stopApp(t, app3)
	waitPluginActive(t, app3, id, "1.1.0", "")
	if got := app3.configSnapshot().Plugins.Settings[id]["voice"]; got != "nova" {
		t.Fatalf("same-hash restart of v1.1.0 lost its own setting: got=%v", got)
	}
}

func TestLegacyInventoryPathsBindAppLifetimeCancellation(t *testing.T) {
	const id = "org.example.legacycancel"
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aii.db")
	st, err := store.NewForTest(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.PluginKVPut(store.PluginScope{PluginID: id}, "k", "v", false, 16, 1<<20); err != nil {
		t.Fatal(err)
	}

	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     dbPath,
	}
	cfg.SourcePath = filepath.Join(dir, "config.json")
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	dataBase := filepath.Join(dir, "plugins-data")
	legacyDir := pluginhost.PluginLegacyDir(dataBase, id)
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "note.txt"), []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New(cfg)
	t.Cleanup(func() { stopAppBackground(t, a) })
	a.store = st
	if err := a.initPluginOwnersBoundary(); err != nil {
		t.Fatal(err)
	}

	var calls int
	var lastCtxErr error
	a.pluginOpts = &pluginhost.Options{
		LegacyStorageOwners: func(ctx context.Context) ([]string, error) {
			calls++
			lastCtxErr = ctx.Err()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return []string{id}, nil
		},
	}

	if _, storedErr := a.pluginStoredViews(); storedErr != "" {
		t.Fatalf("live lifetime pluginStoredViews error: %q", storedErr)
	}
	if calls != 1 || lastCtxErr != nil {
		t.Fatalf("live lifetime control: calls=%d lastCtxErr=%v, want 1 / nil", calls, lastCtxErr)
	}

	a.bgStop(errStopping)

	_, storedErr := a.pluginStoredViews()
	if calls != 2 || !errors.Is(lastCtxErr, context.Canceled) {
		t.Fatalf("pluginStoredViews did not propagate lifetime cancellation: calls=%d lastCtxErr=%v", calls, lastCtxErr)
	}
	if !strings.Contains(storedErr, "legacy plugin storage inventory") {
		t.Fatalf("pluginStoredViews must report cancelled inventory read, got %q", storedErr)
	}

	if err := a.RemovePluginStored(id); !errors.Is(err, context.Canceled) {
		t.Fatalf("RemovePluginStored after lifetime cancel: err=%v, want context.Canceled", err)
	}
	if calls != 3 || !errors.Is(lastCtxErr, context.Canceled) {
		t.Fatalf("RemovePluginStored did not propagate lifetime cancellation: calls=%d lastCtxErr=%v", calls, lastCtxErr)
	}

	if err := a.recordUninstallOwner(id); !errors.Is(err, context.Canceled) {
		t.Fatalf("recordUninstallOwner after lifetime cancel: err=%v, want context.Canceled", err)
	}
	if calls != 4 || !errors.Is(lastCtxErr, context.Canceled) {
		t.Fatalf("recordUninstallOwner did not propagate lifetime cancellation: calls=%d lastCtxErr=%v", calls, lastCtxErr)
	}
}
