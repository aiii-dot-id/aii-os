package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/pluginworker/wasmgen"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type uninstallRig struct {
	dir           string
	signer        *packagetest.Signer
	platformRole  *packagetest.Role
	pubB          *packagetest.Role
	pubBCert      []byte
	certifierRoot string
	reviewerRoot  string
	platformRoot  string
	configPath    string
}

type sharedUninstallKeys struct {
	signer       *packagetest.Signer
	platformRole *packagetest.Role
	pubB         *packagetest.Role
	pubBCert     []byte
	trustStatus  map[string][]byte
}

var (
	uninstallKeysOnce sync.Once
	uninstallKeys     sharedUninstallKeys
	uninstallKeysErr  error
)

func testUninstallKeys(t *testing.T) sharedUninstallKeys {
	t.Helper()
	uninstallKeysOnce.Do(func() {
		signer, err := packagetest.NewSigner()
		if err != nil {
			uninstallKeysErr = err
			return
		}
		pubB, err := packagetest.NewRole("org.other.publisher_pkgtest", packagetest.KeyTypePublisher)
		if err != nil {
			uninstallKeysErr = err
			return
		}
		pubBCert, err := signer.Certifier.Sign(packagetest.ArtifactKindPublisherCert, map[string]any{
			"publisher_id": "org.other", "publisher_key": pubB.Env,
		})
		if err != nil {
			uninstallKeysErr = err
			return
		}
		platformRole, platformStatus, err := packagetest.NewPlatformRelease("aiii_test_platform_release")
		if err != nil {
			uninstallKeysErr = err
			return
		}
		tmpTrust, err := os.MkdirTemp("", "uninstall-rig-trust-*")
		if err != nil {
			uninstallKeysErr = err
			return
		}
		defer os.RemoveAll(tmpTrust)
		if err := signer.MintEmptyStatus(tmpTrust); err != nil {
			uninstallKeysErr = err
			return
		}
		entries, err := os.ReadDir(tmpTrust)
		if err != nil {
			uninstallKeysErr = err
			return
		}
		statusFiles := make(map[string][]byte, len(entries)+1)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			b, rerr := os.ReadFile(filepath.Join(tmpTrust, e.Name()))
			if rerr != nil {
				uninstallKeysErr = rerr
				return
			}
			statusFiles[e.Name()] = b
		}
		statusFiles[packagetest.StatusFilePlatform] = platformStatus
		uninstallKeys = sharedUninstallKeys{signer: signer, platformRole: platformRole, pubB: pubB, pubBCert: pubBCert, trustStatus: statusFiles}
	})
	if uninstallKeysErr != nil {
		t.Fatal(uninstallKeysErr)
	}
	return uninstallKeys
}

func newUninstallRig(t *testing.T) *uninstallRig {
	t.Helper()
	dir := t.TempDir()
	res := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "UninstallRig",
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     filepath.Join(dir, "aii.db"),
	})
	res.Ledger.Close()

	keys := testUninstallKeys(t)
	signer, pubB, pubBCert := keys.signer, keys.pubB, keys.pubBCert
	pin := func(name string, env any) string {
		raw, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	certRoot := pin("certifier-root.json", signer.Certifier.Env)
	revRoot := pin("reviewer-root.json", signer.Reviewer.Env)
	platRoot := pin("platform-root.json", keys.platformRole.Env)
	trustDir := filepath.Join(dir, "trust")
	if err := os.MkdirAll(trustDir, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, b := range keys.trustStatus {
		if err := os.WriteFile(filepath.Join(trustDir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	return &uninstallRig{
		dir:           dir,
		signer:        signer,
		platformRole:  keys.platformRole,
		pubB:          pubB,
		pubBCert:      pubBCert,
		certifierRoot: certRoot,
		reviewerRoot:  revRoot,
		platformRoot:  platRoot,
		configPath:    filepath.Join(dir, "config.json"),
	}
}

func (r *uninstallRig) newConfig(t *testing.T, autoload string) *Config {
	t.Helper()
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{
		KeyPath:    filepath.Join(r.dir, "identity.sec"),
		LedgerPath: filepath.Join(r.dir, "ledger.jsonl"),
		DBPath:     filepath.Join(r.dir, "aii.db"),
	}
	cfg.LLM = withTestProvider(t, r.dir, "test", "https://127.0.0.1:1", "m", "sk-x")
	cfg.SourcePath = r.configPath
	cfg.Dashboard = DashboardConfig{Port: 0}
	cfg.Tools = ToolsConfig{CWD: r.dir}
	cfg.Plugins = PluginsConfig{
		Autoload:      autoload,
		CertifierRoot: r.certifierRoot,
		ReviewerRoot:  r.reviewerRoot,
		PlatformRoot:  r.platformRoot,
	}
	return cfg
}

func (r *uninstallRig) loadConfigFromDisk(t *testing.T) *Config {
	t.Helper()
	cfg, err := LoadConfig(r.configPath)
	if err != nil {
		t.Fatalf("LoadConfig(%s): %v", r.configPath, err)
	}
	return cfg
}

func (r *uninstallRig) startApp(t *testing.T, cfg *Config) *App {
	t.Helper()
	if _, err := os.Stat(cfg.SourcePath); errors.Is(err, os.ErrNotExist) {
		if _, err := saveConfig(cfg); err != nil {
			t.Fatalf("saveConfig: %v", err)
		}
	}
	a := New(cfg)
	a.gate.Pause()
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLiveForTest: %v", err)
	}
	return a
}

func (r *uninstallRig) signedCatalogDir(t *testing.T, cat plugincatalog.Index) string {
	t.Helper()
	catDir := filepath.Join(r.dir, "catalog")
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}
	block, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	md := []byte("# Catalog\n\n```json\n" + string(block) + "\n```\n")
	if err := os.WriteFile(filepath.Join(catDir, plugincatalog.CatalogFileFor(plugincatalog.OwnLine())), md, 0o644); err != nil {
		t.Fatal(err)
	}
	sig, err := r.platformRole.Sign(plugincatalog.ArtifactKindPluginCatalog, map[string]any{
		"catalog_version": cat.Version,
		"generated":       cat.Generated,
		"catalog_sha256":  sigenvelope.SHA256Prefixed(md),
		"host_line":       plugincatalog.OwnLine(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(catDir, plugincatalog.CatalogFileFor(plugincatalog.OwnLine())+".sig"), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	return catDir
}

type pkgBuildOpts struct {
	id           string
	version      string
	publisher    string
	capabilities []string
	wasm         []byte
	settingsJSON string
	confirmOp    bool
	kvOp         bool
	extraFiles   map[string][]byte
}

func (r *uninstallRig) buildPackage(t *testing.T, o pkgBuildOpts) []byte {
	t.Helper()
	if o.version == "" {
		o.version = "1.0.0"
	}
	wasm := o.wasm
	if wasm == nil {
		wasm = wasmgen.Responder()
	}
	schema := `[{"id":"probe","summary":"Probe operation","effects":"read.internal","capabilities":[]}]`
	methods := []string{"probe"}
	switch {
	case o.kvOp:
		schema = `[{"id":"probe","summary":"Write KV entry","effects":"write.local","capabilities":["ring4.kv"]}]`
	case o.confirmOp:
		schema = `[{"id":"enroll","summary":"Enroll item","effects":"write.local","capabilities":[],"operator_confirms":true},{"id":"probe","summary":"Probe operation","effects":"read.internal","capabilities":[]}]`
		methods = []string{"enroll", "probe"}
	}
	files := map[string][]byte{
		"interfaces/quarantine.probe.v1.schema.json": []byte(schema),
		"variants/linux-x86_64-wasm/plugin.wasm":     wasm,
	}
	if o.settingsJSON != "" {
		files["settings.json"] = []byte(o.settingsJSON)
	}
	for k, v := range o.extraFiles {
		files[k] = v
	}
	extra := map[string]any{}
	if len(o.capabilities) > 0 {
		extra["capability_envelope"] = o.capabilities
	}
	manifest := packagetest.BuildManifestJSON(o.id, o.version,
		[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1, SchemaFile: "interfaces/quarantine.probe.v1.schema.json", Methods: methods}},
		[]packagetest.VariantSpec{{
			ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
			Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox",
			Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm", Capabilities: o.capabilities,
		}},
		files, extra)
	spec := packagetest.PackageSpec{Root: o.id + "-" + o.version, Manifest: manifest, InstallFiles: files}
	switch o.publisher {
	case "A":
		if err := r.signer.SignT1(&spec); err != nil {
			t.Fatal(err)
		}
	case "A-T2":
		if err := r.signer.SignT2(&spec, o.id, o.version, o.capabilities); err != nil {
			t.Fatal(err)
		}
	case "B":
		pubSig, err := r.pubB.Sign(packagetest.ArtifactKindManifestSig, map[string]string{
			"package_hash":  packagetest.ReferencePackageHash(spec.InstallFiles),
			"manifest_hash": packagetest.ReferenceManifestHash(spec.Manifest),
		})
		if err != nil {
			t.Fatal(err)
		}
		spec.Signatures = map[string][]byte{
			packagetest.SigFilePublisherCrt: r.pubBCert,
			packagetest.SigFilePublisherSig: pubSig,
		}
	case "T3":
		if err := r.platformRole.SignT3(&spec); err != nil {
			t.Fatal(err)
		}
	case "T0", "":
	default:
		t.Fatalf("unknown publisher mode %q", o.publisher)
	}
	return packagetest.Build(spec)
}

func (r *uninstallRig) writeSlotPkg(t *testing.T, slotName, pkgName string, raw []byte) string {
	t.Helper()
	slot := filepath.Join(r.dir, "plugins", slotName)
	if err := os.MkdirAll(slot, 0o750); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(slot, pkgName)
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (r *uninstallRig) replaceSlotPkg(t *testing.T, slotName, pkgName string, raw []byte) string {
	t.Helper()
	slot := filepath.Join(r.dir, "plugins", slotName)
	if err := os.RemoveAll(slot); err != nil {
		t.Fatal(err)
	}
	return r.writeSlotPkg(t, slotName, pkgName, raw)
}

func waitPluginActive(t *testing.T, a *App, id, wantVersion, wantPub string) *pluginhost.ActivePlugin {
	t.Helper()
	var got *pluginhost.ActivePlugin
	waitUntil(t, func() bool {
		ap := a.activePlugin(id)
		if ap == nil {
			return false
		}
		if wantVersion != "" && ap.Version != wantVersion {
			return false
		}
		if wantPub != "" && ap.PublisherID != wantPub {
			return false
		}
		got = ap
		return true
	}, "plugin "+id+" to activate")
	return got
}

func waitPluginInactive(t *testing.T, a *App, id string) {
	t.Helper()
	waitUntil(t, func() bool { return a.activePlugin(id) == nil }, "plugin "+id+" to deactivate")
}

func kvProbeWASM(val string) []byte {
	return wasmgen.CannedCaller(
		[]byte(`{"operation":"kv.put","target":{"key":"k"},"arguments":{"value":"`+val+`"}}`),
		[]byte(`{"operation":"kv.get","target":{"key":"k"},"arguments":{}}`),
	)
}

func kvReadWASM() []byte {
	return wasmgen.CannedCaller(
		[]byte(`{"operation":"kv.get","target":{"key":"k"},"arguments":{}}`),
	)
}

func callPluginTool(t *testing.T, a *App, ap *pluginhost.ActivePlugin) string {
	t.Helper()
	if len(ap.ToolNames) == 0 {
		t.Fatalf("plugin %s registered no tools", ap.ID)
	}
	res, err := a.toolReg.Execute(context.Background(), ap.ToolNames[0], nil)
	out := res.Output + " " + res.Error
	if err != nil {
		out += " " + err.Error()
	}
	return out
}

func findPluginView(t *testing.T, a *App, id string) dashboard.PluginView {
	t.Helper()
	cfg := a.configSnapshot()
	for _, v := range a.pluginViews(&cfg) {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("plugin view %q not found", id)
	return dashboard.PluginView{}
}

func TestGrantPublisherMismatchWithholdsAcrossCrossPublisherAndUnsigned(t *testing.T) {
	const id = "org.example.sub"
	t.Run("certified_A_to_certified_B", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A"), kvOp: true,
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		apA := waitPluginActive(t, a, id, "1.0.0", "org.example")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		if out := callPluginTool(t, a, apA); !strings.Contains(out, "from-A") {
			stopApp(t, a)
			t.Fatalf("publisher A should use its own KV grant: %s", out)
		}
		stopApp(t, a)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-B"), kvOp: true,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		apB := waitPluginActive(t, a2, id, "2.0.0", "org.other")
		if out := callPluginTool(t, a2, apB); !strings.Contains(out, "POLICY_DENY") {
			t.Fatalf("publisher B inherited publisher A's KV grant: %s", out)
		}
		view := findPluginView(t, a2, id)
		if view.Grants.KV || view.Grants.Listed {
			t.Fatalf("publisher B card still displays publisher A's grant: %+v", view.Grants)
		}
	})

	t.Run("certified_A_to_unsigned_T0", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A"), kvOp: true,
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		stopApp(t, a)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "T0",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-T0"), kvOp: true,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		apT0 := waitPluginActive(t, a2, id, "2.0.0", "")
		if out := callPluginTool(t, a2, apT0); !strings.Contains(out, "POLICY_DENY") {
			t.Fatalf("unsigned T0 inherited publisher A's KV grant: %s", out)
		}
		view := findPluginView(t, a2, id)
		if view.Grants.KV || view.Grants.Listed {
			t.Fatalf("unsigned T0 card still displays publisher A's grant: %+v", view.Grants)
		}
	})

	t.Run("unsigned_T0_hash1_to_hash2", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "T0",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-T0-1"), kvOp: true,
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		ap1 := waitPluginActive(t, a, id, "1.0.0", "")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		if out := callPluginTool(t, a, ap1); !strings.Contains(out, "from-T0-1") {
			stopApp(t, a)
			t.Fatalf("T0 build 1 should use its own KV grant: %s", out)
		}
		hash1 := ap1.PackageHash
		stopApp(t, a)

		r.replaceSlotPkg(t, id, id+"-1.0.1.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.1", publisher: "T0",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-T0-2"), kvOp: true,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		ap2 := waitPluginActive(t, a2, id, "1.0.1", "")
		if ap2.PackageHash == hash1 {
			t.Fatalf("expected distinct package hash for T0 build 2")
		}
		if out := callPluginTool(t, a2, ap2); !strings.Contains(out, "POLICY_DENY") {
			t.Fatalf("unsigned T0 build 2 inherited build 1's KV grant: %s", out)
		}
		view := findPluginView(t, a2, id)
		if view.Grants.KV || view.Grants.Listed {
			t.Fatalf("unsigned T0 build 2 card still displays build 1's grant: %+v", view.Grants)
		}
	})
}

func TestConnectAskSubjectBindingRefusesStaleReplacementAndFirstInstall(t *testing.T) {
	const id = "org.example.conn"
	t.Run("offered_for_A_answered_after_B_replaces", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A",
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		defer stopApp(t, a)
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.proposeAsk("sess-1", "Connect org.example.conn?", nil, id); err != nil {
			t.Fatal(err)
		}
		views := a.askViews()
		if len(views) != 1 {
			t.Fatalf("expected 1 open ask, got %d", len(views))
		}
		askID := views[0].ID

		if err := a.UninstallPlugin(id); err != nil {
			t.Fatal(err)
		}
		a.rescanPlugins(context.Background())
		waitPluginInactive(t, a, id)
		if rem := a.askViews(); len(rem) != 0 {
			t.Fatalf("uninstall should drop Connect asks for %s, still open: %+v", id, rem)
		}
		r.writeSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B",
		}))
		a.rescanPlugins(context.Background())
		waitPluginActive(t, a, id, "2.0.0", "org.other")

		text, settle, err := a.answerAsk(dashboard.AskAnswer{ID: askID, Answer: "connect", Scope: "read"})
		if err == nil || text != "" || settle != nil {
			t.Fatalf("stale Connect ask after uninstall+replace must fail with empty reply: text=%q settle=%v err=%v", text, settle != nil, err)
		}
		if g, ok := a.configSnapshot().Plugins.Grants[id]; ok && g.ReadOnly {
			t.Fatalf("stale Connect ask offered for publisher A granted ReadOnly to publisher B: %+v", g)
		}
	})

	t.Run("offered_while_absent_answered_after_first_install", func(t *testing.T) {
		r := newUninstallRig(t)
		a := r.startApp(t, r.newConfig(t, "T0"))
		defer stopApp(t, a)
		if err := a.proposeAsk("sess-2", "Connect org.example.conn?", nil, id); err != nil {
			t.Fatal(err)
		}
		views := a.askViews()
		if len(views) != 1 {
			t.Fatalf("expected 1 open ask, got %d", len(views))
		}
		askID := views[0].ID

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A",
		}))
		a.rescanPlugins(context.Background())
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if rem := a.askViews(); len(rem) != 0 {
			t.Fatalf("first install should invalidate absent-connector ask, still open: %+v", rem)
		}

		text, settle, err := a.answerAsk(dashboard.AskAnswer{ID: askID, Answer: "connect", Scope: "read"})
		if err == nil || text != "" || settle != nil {
			t.Fatalf("stale Connect ask after first install must fail with empty reply: text=%q settle=%v err=%v", text, settle != nil, err)
		}
		if g, ok := a.configSnapshot().Plugins.Grants[id]; ok && g.ReadOnly {
			t.Fatalf("stale Connect ask offered before installation granted ReadOnly to newly installed package: %+v", g)
		}
	})

	t.Run("race_window_stale_ask_still_queued_refuses_explicitly", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B",
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		defer stopApp(t, a)
		waitPluginActive(t, a, id, "2.0.0", "org.other")

		a.asks.mu.Lock()
		if a.asks.asks == nil {
			a.asks.asks = map[string]*pendingAsk{}
		}
		a.asks.asks["ask-race-stale"] = &pendingAsk{
			ID:               "ask-race-stale",
			Kind:             askKindConnect,
			Session:          "sess-race",
			Text:             "Connect org.example.conn?",
			Connector:        id,
			ConnectorSubject: "pub:org.example",
			Proposed:         time.Now(),
		}
		a.asks.mu.Unlock()

		text, settle, err := a.answerAsk(dashboard.AskAnswer{ID: "ask-race-stale", Answer: "connect", Scope: "read"})
		if err == nil || !strings.Contains(err.Error(), "changed since this question was offered") {
			t.Fatalf("race-window stale Connect ask must name changed package: text=%q err=%v", text, err)
		}
		if text != "" || settle != nil {
			t.Fatalf("race-window stale Connect ask must return empty text and nil settle: text=%q settle=%v", text, settle != nil)
		}
		if rem := a.askViews(); len(rem) != 0 {
			t.Fatalf("race-window refusal must drop the stale ask from open views: %+v", rem)
		}
		if g, ok := a.configSnapshot().Plugins.Grants[id]; ok && g.ReadOnly {
			t.Fatalf("race-window stale Connect ask granted ReadOnly to publisher B: %+v", g)
		}
	})

	t.Run("positive_same_subject_connect_ask_grants_and_binds", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A",
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		defer stopApp(t, a)
		waitPluginActive(t, a, id, "1.0.0", "org.example")

		if err := a.proposeAsk("sess-ok", "Connect org.example.conn?", nil, id); err != nil {
			t.Fatal(err)
		}
		views := a.askViews()
		if len(views) != 1 {
			t.Fatalf("expected 1 open ask, got %d", len(views))
		}
		text, settle, err := a.answerAsk(dashboard.AskAnswer{ID: views[0].ID, Answer: "connect", Scope: "read"})
		if err != nil || text == "" || settle == nil {
			t.Fatalf("matching same-subject Connect ask must succeed: text=%q settle=%v err=%v", text, settle != nil, err)
		}
		g := a.configSnapshot().Plugins.Grants[id]
		if !g.ReadOnly {
			t.Fatalf("matching Connect ask did not grant ReadOnly: %+v", g)
		}
		book, berr := a.store.PluginOwners()
		if berr != nil {
			t.Fatal(berr)
		}
		rec := book.Plugins[id]
		if rec == nil || rec.GrantOwner == nil || rec.GrantOwner.PublisherID != "org.example" || rec.GrantOwner.GrantDigest != g.Digest() {
			t.Fatalf("matching Connect ask did not bind GrantOwner to org.example: %+v", rec)
		}
	})
}

func TestUninstallRevokesGrantAndCardSecretSynchronously(t *testing.T) {
	const id = "org.example.uninst"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: []string{"ring4.kv", "net.outbound:api.example.test:443"},
		settingsJSON: `[{"key":"api_key","type":"secret","title":"API key"}]`,
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	defer stopApp(t, a)
	waitPluginActive(t, a, id, "1.0.0", "org.example")
	if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetPluginSecret(id, "api_key", "sk-uninstall-secret-123"); err != nil {
		t.Fatal(err)
	}
	credDir, err := a.credentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(credDir, keyProfileName(id, "api_key")+".key")
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("expected pasted key file before uninstall: %v", err)
	}

	if err := a.UninstallPlugin(id); err != nil {
		t.Fatalf("UninstallPlugin: %v", err)
	}
	if g, ok := a.configSnapshot().Plugins.Grants[id]; ok {
		t.Fatalf("UninstallPlugin left Plugins.Grants[%q] in config: %+v", id, g)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("UninstallPlugin left card-pasted key file on disk: %v", err)
	}
}

func TestGrantSamePublisherUpgradeWithDistinctPackageHashRetainsGrants(t *testing.T) {
	const id = "org.example.sameup"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A-v1"), kvOp: true,
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	ap1 := waitPluginActive(t, a, id, "1.0.0", "org.example")
	if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	if out := callPluginTool(t, a, ap1); !strings.Contains(out, "from-A-v1") {
		stopApp(t, a)
		t.Fatalf("v1 should use its own KV grant: %s", out)
	}
	hash1 := ap1.PackageHash
	stopApp(t, a)

	r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "2.0.0", publisher: "A",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A-v2"), kvOp: true,
	}))
	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a2)
	ap2 := waitPluginActive(t, a2, id, "2.0.0", "org.example")
	if ap2.PackageHash == hash1 {
		t.Fatalf("expected distinct package hash for v2, got same %q", hash1)
	}
	if out := callPluginTool(t, a2, ap2); !strings.Contains(out, "from-A-v2") {
		t.Fatalf("same-publisher v2 lost KV grant: %s", out)
	}
	view := findPluginView(t, a2, id)
	if !view.Grants.KV || view.Grants.WithheldReason != "" {
		t.Fatalf("same-publisher v2 card should retain KV with empty WithheldReason: %+v", view.Grants)
	}
}

func TestGrantWithheldReasonExactFourSentences(t *testing.T) {
	const id = "org.example.sentences"

	t.Run("certified_A_to_certified_B", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv"}, kvOp: true,
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		stopApp(t, a)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B", capabilities: []string{"ring4.kv"}, kvOp: true,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "2.0.0", "org.other")
		want := "Earlier permissions belonged to publisher org.example and were not given to this package from org.other. Choose below what to allow."
		if got := findPluginView(t, a2, id).Grants.WithheldReason; got != want {
			t.Fatalf("WithheldReason:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("certified_A_to_unsigned_T0", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv"}, kvOp: true,
		}))
		a := r.startApp(t, r.newConfig(t, "T0"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		stopApp(t, a)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "T0", capabilities: []string{"ring4.kv"}, kvOp: true,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "2.0.0", "")
		want := "Earlier permissions belonged to publisher org.example and were not given to this unsigned package. Choose below what to allow."
		if got := findPluginView(t, a2, id).Grants.WithheldReason; got != want {
			t.Fatalf("WithheldReason:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("unsigned_T0_to_other_unsigned_or_certified", func(t *testing.T) {
		want := "Earlier permissions belonged to a different unsigned package and were not given to this one. Choose below what to allow."
		for _, nextPub := range []string{"T0", "B"} {
			t.Run("next_"+nextPub, func(t *testing.T) {
				r := newUninstallRig(t)
				r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
					id: id, version: "1.0.0", publisher: "T0", capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("t0-1"), kvOp: true,
				}))
				a := r.startApp(t, r.newConfig(t, "T0"))
				waitPluginActive(t, a, id, "1.0.0", "")
				if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
					stopApp(t, a)
					t.Fatal(err)
				}
				stopApp(t, a)

				r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
					id: id, version: "2.0.0", publisher: nextPub, capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("next"), kvOp: true,
				}))
				a2 := r.startApp(t, r.loadConfigFromDisk(t))
				defer stopApp(t, a2)
				wantPub := ""
				if nextPub == "B" {
					wantPub = "org.other"
				}
				waitPluginActive(t, a2, id, "2.0.0", wantPub)
				if got := findPluginView(t, a2, id).Grants.WithheldReason; got != want {
					t.Fatalf("WithheldReason:\ngot:  %q\nwant: %q", got, want)
				}
			})
		}
	})

	t.Run("unattributed_prior_grant_to_certified_B", func(t *testing.T) {
		r := newUninstallRig(t)

		cfg := r.newConfig(t, "T0")
		cfg.Plugins.Grants = map[string]broker.Grant{id: {KV: true}}
		a := r.startApp(t, cfg)
		stopApp(t, a)

		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "B", capabilities: []string{"ring4.kv"}, kvOp: true,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "1.0.0", "org.other")
		want := "Earlier permissions had no proven publisher and were not given to this package. Choose below what to allow."
		if got := findPluginView(t, a2, id).Grants.WithheldReason; got != want {
			t.Fatalf("WithheldReason:\ngot:  %q\nwant: %q", got, want)
		}
	})
}

func TestStaleCardRefusalsAndRefreshedSaveGrantsOnlyChosenFields(t *testing.T) {
	const id = "org.example.stale"
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"},{"key":"account","type":"secret","title":"OAuth account"}]`
	caps := []string{"ring4.kv", "net.outbound:api.example.test:443"}

	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: caps, settingsJSON: settingsDecl, wasm: kvProbeWASM("from-A"), kvOp: true,
	}))
	cfg := r.newConfig(t, "T0")
	cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
		"shared-oauth": {Scheme: broker.SchemeOAuth2, Provider: "google", ClientID: "cid", TokenFile: "tok.json", Hosts: []string{"api.example.test:443"}},
	}
	a := r.startApp(t, cfg)
	waitPluginActive(t, a, id, "1.0.0", "org.example")
	if _, err := a.applyConfigChange(map[string]any{
		"plugins.grants." + id + ".kv":        true,
		"plugins.grants." + id + ".read_only": true,
		"plugins.settings." + id + ".account": "shared-oauth",
	}); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)

	r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "2.0.0", publisher: "B",
		capabilities: caps, settingsJSON: settingsDecl, wasm: kvProbeWASM("from-B"), kvOp: true,
	}))
	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a2)
	apB := waitPluginActive(t, a2, id, "2.0.0", "org.other")

	if _, err := a2.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.example",
		"plugins.grants." + id + ".kv": true,
	}); err == nil || !strings.Contains(err.Error(), "changed since this card was rendered") {
		t.Fatalf("stale WS grant save must refuse: %v", err)
	}

	if _, err := a2.applyWSConfigChange(map[string]any{
		"plugins.grants." + id + ".kv": true,
	}); err == nil || !strings.Contains(err.Error(), "refresh the Plugins page") {
		t.Fatalf("WS grant save missing expect_subject must refuse: %v", err)
	}

	if _, err := a2.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id:        "pub:org.example",
		"plugins.settings." + id + ".account": "shared-oauth",
	}); err == nil || !strings.Contains(err.Error(), "changed since this card was rendered") {
		t.Fatalf("stale WS account choice must refuse: %v", err)
	}

	credDir, err := a2.credentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(credDir, keyProfileName(id, "api_key")+".key")
	if err := a2.SetPluginSecretForSubject(id, "api_key", "sk-stale-card", "pub:org.example"); err == nil || !strings.Contains(err.Error(), "changed since this card was rendered") {
		t.Fatalf("stale SetPluginSecretForSubject must refuse: %v", err)
	}
	if _, statErr := os.Stat(keyPath); !os.IsNotExist(statErr) {
		t.Fatalf("stale SetPluginSecretForSubject wrote key file: %v", statErr)
	}

	a2.cfgMu.Lock()
	origSourcePath := a2.cfg.SourcePath
	a2.cfg.SourcePath = filepath.Join(r.configPath, "impossible.json")
	a2.cfgMu.Unlock()
	if _, err := a2.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.other",
		"plugins.grants." + id + ".kv": true,
	}); err == nil {
		t.Fatal("expected pre-publication config save failure, got nil")
	}
	a2.cfgMu.Lock()
	a2.cfg.SourcePath = origSourcePath
	a2.cfgMu.Unlock()
	if out := callPluginTool(t, a2, apB); !strings.Contains(out, "POLICY_DENY") {
		t.Fatalf("failed save admitted B's KV grant: %s", out)
	}
	if fv := findPluginView(t, a2, id); fv.Grants.KV || fv.Grants.WithheldReason == "" {
		t.Fatalf("failed save altered withheld grant state: %+v", fv.Grants)
	}

	if _, err := a2.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.other",
		"plugins.grants." + id + ".kv": true,
	}); err != nil {
		t.Fatalf("refreshed WS save for B failed: %v", err)
	}
	gB := a2.configSnapshot().Plugins.Grants[id]
	if !gB.KV || gB.ReadOnly || len(gB.CredentialHandles) != 0 || len(gB.Hosts) != 0 {
		t.Fatalf("refreshed save carried over prior publisher A fields: %+v", gB)
	}
	if out := callPluginTool(t, a2, apB); !strings.Contains(out, "from-B") {
		t.Fatalf("refreshed save did not admit B's KV grant: %s", out)
	}
	view := findPluginView(t, a2, id)
	if !view.Grants.KV || view.Grants.ReadOnly || view.Grants.WithheldReason != "" {
		t.Fatalf("refreshed save card view mismatch: %+v", view.Grants)
	}

	if err := a2.SetPluginSecretForSubject(id, "api_key", "sk-fresh-for-B", "pub:org.other"); err != nil {
		t.Fatalf("fresh SetPluginSecretForSubject for B failed: %v", err)
	}
	if _, statErr := os.Stat(keyPath); statErr != nil {
		t.Fatalf("expected B's key file on disk: %v", statErr)
	}
	if err := a2.ClearPluginSecretForSubject(id, "api_key", "pub:org.example"); err == nil || !strings.Contains(err.Error(), "changed since this card was rendered") {
		t.Fatalf("stale ClearPluginSecretForSubject must refuse: %v", err)
	}
	if raw, rerr := os.ReadFile(keyPath); rerr != nil || strings.TrimSpace(string(raw)) != "sk-fresh-for-B" {
		t.Fatalf("stale ClearPluginSecretForSubject damaged B's key file: raw=%q err=%v", string(raw), rerr)
	}
	if got := a2.configSnapshot().Plugins.Settings[id]["api_key"]; got != keyProfileName(id, "api_key") {
		t.Fatalf("stale ClearPluginSecretForSubject cleared B's setting: got=%v", got)
	}

	if err := a2.ClearPluginSecretForSubject(id, "api_key", "pub:org.other"); err != nil {
		t.Fatalf("fresh ClearPluginSecretForSubject for B failed: %v", err)
	}
	if _, statErr := os.Stat(keyPath); !os.IsNotExist(statErr) {
		t.Fatalf("fresh ClearPluginSecretForSubject left key file: %v", statErr)
	}
	if !a2.configSnapshot().Plugins.Grants[id].KV {
		t.Fatal("clearing B's key unexpectedly dropped B's KV grant")
	}
	if out := callPluginTool(t, a2, apB); !strings.Contains(out, "from-B") {
		t.Fatalf("clearing B's key broke B's bound KV grant digest: %s", out)
	}
}

func TestInterruptedOwnerStoreWriteFailsClosedLiveAndAfterRestart(t *testing.T) {
	const id = "org.example.interrupted"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A"), kvOp: true,
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	waitPluginActive(t, a, id, "1.0.0", "org.example")
	if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)

	r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "2.0.0", publisher: "B",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-B"), kvOp: true,
	}))
	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	apB := waitPluginActive(t, a2, id, "2.0.0", "org.other")

	a2.ownersMu.Lock()
	a2.testSaveOwnersBook = func(*store.PluginOwnersBook) error {
		return errors.New("injected runtime_meta write failure")
	}
	a2.ownersMu.Unlock()

	_, err := a2.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.other",
		"plugins.grants." + id + ".kv": true,
	})
	if err == nil || !strings.Contains(err.Error(), "injected runtime_meta write failure") {
		stopApp(t, a2)
		t.Fatalf("expected owner-store write failure, got: %v", err)
	}

	if out := callPluginTool(t, a2, apB); !strings.Contains(out, "POLICY_DENY") {
		stopApp(t, a2)
		t.Fatalf("live broker admitted B despite failed runtime_meta save: %s", out)
	}
	liveView := findPluginView(t, a2, id)
	if liveView.Grants.KV || liveView.Grants.WithheldReason == "" {
		stopApp(t, a2)
		t.Fatalf("live card failed to withhold after runtime_meta save failure: %+v", liveView.Grants)
	}
	stopApp(t, a2)

	a3 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a3)
	apB3 := waitPluginActive(t, a3, id, "2.0.0", "org.other")
	if out := callPluginTool(t, a3, apB3); !strings.Contains(out, "POLICY_DENY") {
		t.Fatalf("restarted broker admitted B after interrupted runtime_meta write: %s", out)
	}
	afterView := findPluginView(t, a3, id)
	if afterView.Grants.KV || afterView.Grants.WithheldReason == "" {
		t.Fatalf("restarted card failed to withhold: %+v", afterView.Grants)
	}

	if _, err := a3.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.other",
		"plugins.grants." + id + ".kv": true,
	}); err != nil {
		t.Fatalf("clean recovery save failed: %v", err)
	}
	if out := callPluginTool(t, a3, apB3); !strings.Contains(out, "from-B") {
		t.Fatalf("broker did not admit B after clean recovery save: %s", out)
	}
	okView := findPluginView(t, a3, id)
	if !okView.Grants.KV || okView.Grants.WithheldReason != "" {
		t.Fatalf("clean recovery save did not clear WithheldReason: %+v", okView.Grants)
	}
}

func TestGrantEditedExternallyOrUnderV022WithholdsAndNeverSmugglesFields(t *testing.T) {
	const id = "org.example.v022"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A"), kvOp: true,
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	waitPluginActive(t, a, id, "1.0.0", "org.example")
	if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)

	diskCfg := r.loadConfigFromDisk(t)
	g := diskCfg.Plugins.Grants[id]
	g.ReadOnly = true
	g.Hosts = []string{"smuggled.example.test:443"}
	diskCfg.Plugins.Grants[id] = g
	if _, err := saveConfig(diskCfg); err != nil {
		t.Fatal(err)
	}

	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a2)
	ap := waitPluginActive(t, a2, id, "1.0.0", "org.example")
	if out := callPluginTool(t, a2, ap); !strings.Contains(out, "POLICY_DENY") {
		t.Fatalf("externally edited grant was admitted by broker: %s", out)
	}
	view := findPluginView(t, a2, id)
	wantNotice := "Earlier permissions had no proven publisher and were not given to this package. Choose below what to allow."
	if view.Grants.KV || view.Grants.ReadOnly || len(view.Grants.Hosts) != 0 || view.Grants.WithheldReason != wantNotice {
		t.Fatalf("externally edited grant card mismatch: %+v", view.Grants)
	}

	if _, err := a2.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.example",
		"plugins.grants." + id + ".kv": true,
	}); err != nil {
		t.Fatalf("fresh save after v0.2.2 edit failed: %v", err)
	}
	saved := a2.configSnapshot().Plugins.Grants[id]
	if !saved.KV || saved.ReadOnly || len(saved.Hosts) != 0 {
		t.Fatalf("fresh save smuggled unapproved v0.2.2 fields: %+v", saved)
	}
	if out := callPluginTool(t, a2, ap); !strings.Contains(out, "from-A") {
		t.Fatalf("broker did not admit cleanly re-saved KV grant: %s", out)
	}
	if got := findPluginView(t, a2, id).Grants.WithheldReason; got != "" {
		t.Fatalf("WithheldReason not cleared after clean save: %q", got)
	}

	raw, err := os.ReadFile(r.configPath)
	if err != nil {
		t.Fatal(err)
	}
	type v022Grant struct {
		Voice                bool     `json:"voice,omitempty"`
		KV                   bool     `json:"kv,omitempty"`
		Hosts                []string `json:"hosts,omitempty"`
		Local                []string `json:"local,omitempty"`
		PlaintextCredentials bool     `json:"plaintext_credentials,omitempty"`
		AutoConfirm          []string `json:"auto_confirm,omitempty"`
		ReadOnly             bool     `json:"read_only,omitempty"`
		CredentialHandles    []string `json:"credential_handles,omitempty"`
		Embeddings           bool     `json:"embeddings,omitempty"`
		Memory               bool     `json:"memory,omitempty"`
		Interactions         bool     `json:"interactions,omitempty"`
		Files                bool     `json:"files,omitempty"`
		Tools                bool     `json:"tools,omitempty"`
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("unmarshal config.json: %v", err)
	}
	var pluginsObj map[string]json.RawMessage
	if err := json.Unmarshal(root["plugins"], &pluginsObj); err != nil {
		t.Fatalf("unmarshal plugins block: %v", err)
	}
	if _, bad := pluginsObj["expect_subject"]; bad {
		t.Fatal("expect_subject leaked into config.json")
	}
	dec := json.NewDecoder(bytes.NewReader(pluginsObj["grants"]))
	dec.DisallowUnknownFields()
	var decodedGrants map[string]v022Grant
	if err := dec.Decode(&decodedGrants); err != nil {
		t.Fatalf("v0.2.2 strict decode of plugins.grants failed: %v", err)
	}
	if !decodedGrants[id].KV || decodedGrants[id].ReadOnly || len(decodedGrants[id].Hosts) != 0 {
		t.Fatalf("v0.2.2 decoded grant mismatch: %+v", decodedGrants[id])
	}
}

func TestHotReloadExternalGrantEditWithholdsImmediately(t *testing.T) {
	const id = "org.example.reload"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A"), kvOp: true,
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	defer stopApp(t, a)
	ap := waitPluginActive(t, a, id, "1.0.0", "org.example")
	if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
		t.Fatal(err)
	}
	if out := callPluginTool(t, a, ap); !strings.Contains(out, "from-A") {
		t.Fatalf("initial bound KV grant should work: %s", out)
	}

	fresh := r.loadConfigFromDisk(t)
	g := fresh.Plugins.Grants[id]
	g.Hosts = []string{"edited-live.test:443"}
	fresh.Plugins.Grants[id] = g
	a.cfgMu.Lock()
	*a.cfg = *fresh
	a.cfgMu.Unlock()
	a.reconcileReloadedPolicy()

	if out := callPluginTool(t, a, ap); !strings.Contains(out, "POLICY_DENY") {
		t.Fatalf("hot-reloaded external grant edit was still admitted by broker: %s", out)
	}
	view := findPluginView(t, a, id)
	if view.Grants.KV || view.Grants.WithheldReason == "" {
		t.Fatalf("hot-reloaded external grant edit not withheld on card: %+v", view.Grants)
	}
}

func TestHotReloadOverlapWithDashboardSavePreservesNewerGrantAndBinding(t *testing.T) {
	const id = "org.example.reloadrace"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-A"), kvOp: true,
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	stopped := false
	defer func() {
		if !stopped {
			stopApp(t, a)
		}
	}()
	ap := waitPluginActive(t, a, id, "1.0.0", "org.example")

	held, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	prev := reloadStep
	t.Cleanup(func() { reloadStep = prev })
	var holdOnce sync.Once
	reloadStep = func(step string) {
		if step == "published" {
			holdOnce.Do(func() {
				close(held)
				<-release
			})
		}
	}
	go func() {
		defer close(done)
		a.reloadConfig()
	}()
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }); <-done }
	t.Cleanup(letGo)

	select {
	case <-held:
	case <-done:
		t.Fatal("reload finished without hitting published step")
	case <-time.After(15 * time.Second):
		t.Fatal("reload timed out waiting for published step")
	}

	if _, err := a.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "pub:org.example",
		"plugins.grants." + id + ".kv": true,
	}); err != nil {
		t.Fatalf("dashboard save during parked reload failed: %v", err)
	}

	letGo()
	reloadStep = prev

	g := a.configSnapshot().Plugins.Grants[id]
	if !g.KV {
		t.Fatalf("older reload dropped newer KV grant: %+v", g)
	}
	book, berr := a.store.PluginOwners()
	if berr != nil {
		t.Fatal(berr)
	}
	rec := book.Plugins[id]
	if rec == nil || rec.GrantOwner == nil || rec.GrantOwner.PublisherID != "org.example" || rec.GrantOwner.GrantDigest != g.Digest() || rec.GrantsWithheld != nil {
		t.Fatalf("older reload clobbered newer GrantOwner binding: %+v", rec)
	}
	if out := callPluginTool(t, a, ap); !strings.Contains(out, "from-A") {
		t.Fatalf("broker denied newer grant after overlapped reload: %s", out)
	}
	if view := findPluginView(t, a, id); !view.Grants.KV || view.Grants.WithheldReason != "" {
		t.Fatalf("card withheld newer grant after overlapped reload: %+v", view.Grants)
	}

	stopApp(t, a)
	stopped = true
	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a2)
	ap2 := waitPluginActive(t, a2, id, "1.0.0", "org.example")
	if out := callPluginTool(t, a2, ap2); !strings.Contains(out, "from-A") {
		t.Fatalf("broker denied newer grant after restart: %s", out)
	}
	if view := findPluginView(t, a2, id); !view.Grants.KV || view.Grants.WithheldReason != "" {
		t.Fatalf("card withheld newer grant after restart: %+v", view.Grants)
	}

	extCfg := r.loadConfigFromDisk(t)
	eg := extCfg.Plugins.Grants[id]
	eg.Hosts = []string{"lone-external-edit.test:443"}
	extCfg.Plugins.Grants[id] = eg
	if _, err := saveConfig(extCfg); err != nil {
		t.Fatal(err)
	}
	a2.reloadConfig()
	if out := callPluginTool(t, a2, ap2); !strings.Contains(out, "POLICY_DENY") {
		t.Fatalf("lone external reload edit was still admitted by broker: %s", out)
	}
	if view := findPluginView(t, a2, id); view.Grants.KV || view.Grants.WithheldReason == "" {
		t.Fatalf("lone external reload edit not withheld on card: %+v", view.Grants)
	}
}

func TestUninstallAndPublisherChangeCompleteWithOtherAuthProfileNoDeadlock(t *testing.T) {
	const id = "org.example.nodeadlock"
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"}]`
	caps := []string{"ring4.kv", "net.outbound:api.example.test:443"}

	runBounded := func(t *testing.T, label string, fn func() error) {
		t.Helper()
		ch := make(chan error, 1)
		go func() { ch <- fn() }()
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s failed: %v", label, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s deadlocked (exceeded 10s)", label)
		}
	}

	t.Run("uninstall_with_other_profile", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		cfg := r.newConfig(t, "T1")
		cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
			"other-operator": {SecretEnv: "OTHER_OP_TOKEN", Host: "other.example.test", Port: 443},
		}
		a := r.startApp(t, cfg)
		defer stopApp(t, a)
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			t.Fatal(err)
		}
		if err := a.SetPluginSecret(id, "api_key", "sk-owned-A"); err != nil {
			t.Fatal(err)
		}
		runBounded(t, "UninstallPlugin", func() error { return a.UninstallPlugin(id) })
		after := a.configSnapshot()
		if _, ok := after.Plugins.AuthProfiles["other-operator"]; !ok {
			t.Fatal("uninstall removed unrelated auth profile")
		}
		if _, ok := after.Plugins.AuthProfiles[keyProfileName(id, "api_key")]; ok {
			t.Fatal("uninstall left owned auth profile behind")
		}
		if _, ok := after.Plugins.Grants[id]; ok {
			t.Fatal("uninstall left grant behind")
		}
	})

	t.Run("publisher_change_with_other_profile", func(t *testing.T) {
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		cfg := r.newConfig(t, "T1")
		cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
			"other-operator": {SecretEnv: "OTHER_OP_TOKEN", Host: "other.example.test", Port: 443},
		}
		a := r.startApp(t, cfg)
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if _, err := a.applyConfigChange(map[string]any{"plugins.grants." + id + ".kv": true}); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		if err := a.SetPluginSecret(id, "api_key", "sk-owned-A-pubchange"); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		stopApp(t, a)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B", capabilities: caps, settingsJSON: settingsDecl,
		}))
		var a2 *App
		runBounded(t, "startApp(publisher B)", func() error {
			a2 = r.startApp(t, r.loadConfigFromDisk(t))
			return nil
		})
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "2.0.0", "org.other")
		after := a2.configSnapshot()
		if _, ok := after.Plugins.AuthProfiles["other-operator"]; !ok {
			t.Fatal("publisher change removed unrelated auth profile")
		}
		if _, ok := after.Plugins.AuthProfiles[keyProfileName(id, "api_key")]; ok {
			t.Fatal("publisher change left prior publisher's owned auth profile behind")
		}
		if _, ok := after.Plugins.Grants[id]; ok {
			t.Fatal("publisher change left prior publisher's grant behind")
		}
	})
}

func TestPrePublicationFailureAfterKeyUnlinkConvergesOnRetryAndRestart(t *testing.T) {
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"}]`
	caps := []string{"ring4.kv", "net.outbound:api.example.test:443"}

	for _, legacyNoMarker := range []bool{false, true} {
		label := "with_owner_marker"
		if legacyNoMarker {
			label = "legacy_markerless_key"
		}
		t.Run("uninstall_"+label, func(t *testing.T) {
			const id = "org.example.prepubkey"
			r := newUninstallRig(t)
			r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
				id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
			}))
			cfg := r.newConfig(t, "T1")
			cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
				"other-operator": {SecretEnv: "OTHER_OP_TOKEN", Host: "other.example.test", Port: 443},
			}
			a := r.startApp(t, cfg)
			waitPluginActive(t, a, id, "1.0.0", "org.example")
			if err := a.SetPluginSecret(id, "api_key", "sk-prepub-secret"); err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			prof := keyProfileName(id, "api_key")
			credDir, err := a.credentialsDir()
			if err != nil {
				stopApp(t, a)
				t.Fatal(err)
			}
			keyPath := filepath.Join(credDir, prof+".key")
			ownerPath := keyOwnerPath(credDir, prof)
			if legacyNoMarker {
				if err := os.Remove(ownerPath); err != nil {
					stopApp(t, a)
					t.Fatal(err)
				}
			}

			a.testUninstallPersist = func(*Config) (bool, error) {
				return false, errors.New("injected pre-pub persist error after key unlink")
			}
			if err := a.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "injected pre-pub persist error") {
				stopApp(t, a)
				t.Fatalf("expected pre-pub persist error, got: %v", err)
			}
			if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
				stopApp(t, a)
				t.Fatalf("expected .key already unlinked before persist failure: %v", err)
			}
			if _, err := os.Stat(ownerPath); err != nil {
				stopApp(t, a)
				t.Fatalf("expected .owner preserved across pre-pub persist failure: %v", err)
			}
			if _, ok := r.loadConfigFromDisk(t).Plugins.AuthProfiles[prof]; !ok {
				stopApp(t, a)
				t.Fatal("pre-pub failure unexpectedly removed profile from disk config")
			}
			stopApp(t, a)

			a2 := r.startApp(t, r.loadConfigFromDisk(t))
			if err := a2.UninstallPlugin(id); err != nil {
				stopApp(t, a2)
				t.Fatalf("retry UninstallPlugin after restart failed: %v", err)
			}
			if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
				stopApp(t, a2)
				t.Fatalf("retry left .owner marker behind: %v", err)
			}
			stopApp(t, a2)

			diskCfg := r.loadConfigFromDisk(t)
			if _, ok := diskCfg.Plugins.AuthProfiles[prof]; ok {
				t.Fatal("dangling owned AuthProfile remained after retry")
			}
			if _, ok := diskCfg.Plugins.AuthProfiles["other-operator"]; !ok {
				t.Fatal("unrelated operator profile was lost")
			}
			if _, ok := diskCfg.Plugins.Settings[id]["api_key"]; ok {
				t.Fatalf("dangling api_key setting remained after retry: %+v", diskCfg.Plugins.Settings[id])
			}
			if _, ok := diskCfg.Plugins.Grants[id]; ok {
				t.Fatalf("dangling grant remained after retry: %+v", diskCfg.Plugins.Grants[id])
			}
		})
	}

	t.Run("publisher_change_prepub_failure_converges_after_restart", func(t *testing.T) {
		const id = "org.example.prepubswap"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		cfg := r.newConfig(t, "T1")
		cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
			"other-operator": {SecretEnv: "OTHER_OP_TOKEN", Host: "other.example.test", Port: 443},
		}
		a := r.startApp(t, cfg)
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-swap-secret"); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		ownerPath := keyOwnerPath(credDir, prof)
		stopApp(t, a)

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		aFail := r.startApp(t, r.loadConfigFromDisk(t))
		aFail.testUninstallPersist = func(*Config) (bool, error) {
			return false, errors.New("injected publisher-change pre-pub failure")
		}
		if err := aFail.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:newB"); err == nil || !strings.Contains(err.Error(), "injected publisher-change pre-pub failure") {
			stopApp(t, aFail)
			t.Fatalf("expected publisher-change pre-pub failure, got: %v", err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			stopApp(t, aFail)
			t.Fatalf("expected .owner preserved after publisher-change pre-pub failure: %v", err)
		}
		stopApp(t, aFail)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "2.0.0", "org.other")
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("publisher B convergence left .owner behind: %v", err)
		}
		diskCfg := r.loadConfigFromDisk(t)
		if _, ok := diskCfg.Plugins.AuthProfiles[prof]; ok {
			t.Fatal("dangling owned AuthProfile remained after publisher-change recovery")
		}
		if _, ok := diskCfg.Plugins.AuthProfiles["other-operator"]; !ok {
			t.Fatal("unrelated operator profile was lost during publisher-change recovery")
		}
		if _, ok := diskCfg.Plugins.Grants[id]; ok {
			t.Fatalf("dangling grant remained after publisher-change recovery: %+v", diskCfg.Plugins.Grants[id])
		}
	})
}

func TestLegacyInventoryErrorPreservesUpgradeEligibilityAndSurfacesOnStoredView(t *testing.T) {
	const id = "org.example.legerr"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A", capabilities: []string{"fs.private"},
	}))

	legacyDir := pluginhost.PluginLegacyDir(filepath.Join(r.dir, "plugins-data"), id)
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "legacy.txt"), []byte("pre-023-legacy"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := r.newConfig(t, "T3")
	a := r.startApp(t, cfg)
	defer stopApp(t, a)
	bookBefore, err := a.store.PluginOwners()
	if err != nil {
		t.Fatal(err)
	}
	if got := bookBefore.UpgradeSlots[id]; got != "org.example" {
		t.Fatalf("expected UpgradeSlots[%q] = org.example before failure, got %q", id, got)
	}

	origOwnerFn := a.pluginOpts.LegacyStorageOwners
	a.pluginOpts.LegacyStorageOwners = func(context.Context) ([]string, error) {
		return nil, errors.New("injected legacy inventory failure")
	}

	_, storedErr := a.pluginStoredViews()
	if !strings.Contains(storedErr, "legacy plugin storage inventory could not be read") || !strings.Contains(storedErr, "injected legacy inventory failure") {
		t.Fatalf("pluginStoredViews swallowed legacy inventory error: storedErr=%q", storedErr)
	}

	if err := a.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "injected legacy inventory failure") {
		t.Fatalf("UninstallPlugin must fail when legacy inventory fails: %v", err)
	}
	bookAfter, err := a.store.PluginOwners()
	if err != nil {
		t.Fatal(err)
	}
	if got := bookAfter.UpgradeSlots[id]; got != "org.example" {
		t.Fatalf("failed recordUninstallOwner dropped UpgradeSlots[%q]: got %q, want org.example", id, got)
	}

	a.pluginOpts.LegacyStorageOwners = origOwnerFn
	views, storedErr := a.pluginStoredViews()
	if storedErr != "" {
		t.Fatalf("pluginStoredViews after restoring inventory had unexpected error: %q", storedErr)
	}
	found := false
	for _, v := range views {
		if v.ID == filepath.Base(legacyDir) {
			t.Fatalf("pluginStoredViews synthesized phantom candidate for legacy dir name %q: views=%+v", v.ID, views)
		}
		if v.ID == id && v.Files == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected legacy file counted after restoring inventory, got views=%+v", views)
	}
}

func TestPostPublicationMarkerUnlinkFailureConvergesAfterRestartAndPreservesReplacedFiles(t *testing.T) {
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"}]`
	caps := []string{"ring4.kv", "net.outbound:api.example.test:443"}

	t.Run("uninstall_marker_unlink_failure_then_restart_retry", func(t *testing.T) {
		const id = "org.example.markeruninst"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a := r.startApp(t, r.newConfig(t, "T1"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-marker-uninst"); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		ownerPath := keyOwnerPath(credDir, prof)
		unrelatedMarker := keyOwnerPath(credDir, "unrelated-other")
		if err := os.WriteFile(unrelatedMarker, []byte("owner=org.other.unrelated\n"), 0o600); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}

		a.removeKeyOwnerMarker = func(string) error {
			return errors.New("injected marker unlink failure")
		}
		if err := a.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "injected marker unlink failure") {
			stopApp(t, a)
			t.Fatalf("expected injected marker unlink failure, got: %v", err)
		}

		if _, ok := r.loadConfigFromDisk(t).Plugins.AuthProfiles[prof]; ok {
			stopApp(t, a)
			t.Fatal("expected profile already removed from config on post-pub marker failure")
		}
		if _, err := os.Stat(ownerPath); err != nil {
			stopApp(t, a)
			t.Fatalf("expected orphan .owner marker still on disk before retry: %v", err)
		}
		stopApp(t, a)

		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if err := a2.UninstallPlugin(id); err != nil {
			t.Fatalf("retry UninstallPlugin after restart failed: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("retry left orphan .owner marker on disk: %v", err)
		}
		if got, err := os.ReadFile(unrelatedMarker); err != nil || string(got) != "owner=org.other.unrelated\n" {
			t.Fatalf("retry damaged unrelated marker file: %q (%v)", string(got), err)
		}
		if err := a2.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "is not installed") {
			t.Fatalf("subsequent UninstallPlugin after marker cleanup should report not installed, got: %v", err)
		}
	})

	t.Run("uninstall_pending_marker_preserves_replaced_key_file", func(t *testing.T) {
		const id = "org.example.markerrepl"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a := r.startApp(t, r.newConfig(t, "T1"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-marker-orig"); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		keyPath := filepath.Join(credDir, prof+".key")
		ownerPath := keyOwnerPath(credDir, prof)
		a.removeKeyOwnerMarker = func(string) error {
			return errors.New("injected marker unlink failure")
		}
		if err := a.UninstallPlugin(id); err == nil {
			stopApp(t, a)
			t.Fatal("expected marker unlink failure")
		}
		stopApp(t, a)

		if err := os.WriteFile(keyPath, []byte("sk-operator-replacement\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if err := a2.UninstallPlugin(id); err != nil {
			t.Fatalf("retry UninstallPlugin with replacement key failed: %v", err)
		}
		if got, err := os.ReadFile(keyPath); err != nil || string(got) != "sk-operator-replacement\n" {
			t.Fatalf("retry touched replacement key file: %q (%v)", string(got), err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			t.Fatalf("retry removed marker beside replacement key file: %v", err)
		}
	})

	t.Run("publisher_change_marker_unlink_failure_then_restart_retry", func(t *testing.T) {
		const id = "org.example.markerswap"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a := r.startApp(t, r.newConfig(t, "T1"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-swap-marker"); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		ownerPath := keyOwnerPath(credDir, prof)
		unrelatedMarker := keyOwnerPath(credDir, "unrelated-swap")
		if err := os.WriteFile(unrelatedMarker, []byte("owner=org.other.unrelated\n"), 0o600); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		stopApp(t, a)

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		aFail := r.startApp(t, r.loadConfigFromDisk(t))
		aFail.removeKeyOwnerMarker = func(string) error {
			return errors.New("injected publisher-change marker unlink failure")
		}
		if err := aFail.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:newB"); err == nil || !strings.Contains(err.Error(), "injected publisher-change marker unlink failure") {
			stopApp(t, aFail)
			t.Fatalf("expected publisher-change marker unlink failure, got: %v", err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			stopApp(t, aFail)
			t.Fatalf("expected orphan .owner still on disk after publisher-change failure: %v", err)
		}
		stopApp(t, aFail)

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "2.0.0", "org.other")
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("publisher B restart left orphan .owner marker behind: %v", err)
		}
		if got, err := os.ReadFile(unrelatedMarker); err != nil || string(got) != "owner=org.other.unrelated\n" {
			t.Fatalf("publisher B restart damaged unrelated marker: %q (%v)", string(got), err)
		}
		if v := findPluginView(t, a2, id); v.Grants.WithheldReason == "" {
			t.Fatalf("expected withheld notice on publisher B after marker recovery: %+v", v.Grants)
		}
	})
}

func TestPendingKeyMarkersWriteAheadInterruptionFailedSaveAndUnreadableRecord(t *testing.T) {
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"}]`
	caps := []string{"ring4.kv", "net.outbound:api.example.test:443"}

	t.Run("uninstall_interrupted_at_publication_removes_original_on_restart_retry", func(t *testing.T) {
		const id = "org.example.pubintrm"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		prof := keyProfileName(id, "api_key")
		var ownerPath, unrelatedMarker string
		func() {
			a := r.startApp(t, r.newConfig(t, "T1"))
			defer stopApp(t, a)
			waitPluginActive(t, a, id, "1.0.0", "org.example")
			if err := a.SetPluginSecret(id, "api_key", "sk-pubint-rm"); err != nil {
				t.Fatal(err)
			}
			credDir, err := a.credentialsDir()
			if err != nil {
				t.Fatal(err)
			}
			ownerPath = keyOwnerPath(credDir, prof)
			unrelatedMarker = keyOwnerPath(credDir, "unrelated-pubint")
			if err := os.WriteFile(unrelatedMarker, []byte("owner=org.other.unrelated\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			removeOwnerCalls := 0
			a.removeKeyOwnerMarker = func(p string) error {
				removeOwnerCalls++
				return os.Remove(p)
			}
			a.testAfterRevokeConfigPublish = func(gotID string) error {
				if gotID != id {
					return fmt.Errorf("unexpected id %q", gotID)
				}

				if _, ok := r.loadConfigFromDisk(t).Plugins.AuthProfiles[prof]; ok {
					return errors.New("profile still present on disk after publish")
				}
				book, berr := a.store.PluginOwners()
				if berr != nil {
					return berr
				}
				rec := book.Plugins[id]
				if rec == nil || len(rec.PendingKeyMarkers) != 1 || rec.PendingKeyMarkers[0] != prof {
					return fmt.Errorf("PendingKeyMarkers not persisted before publication: %+v", rec)
				}
				return errors.New("simulated crash immediately after config publication")
			}
			err = a.UninstallPlugin(id)
			if err == nil || !strings.Contains(err.Error(), "simulated crash immediately after config publication") {
				t.Fatalf("expected simulated publication interruption, got: %v", err)
			}
			if removeOwnerCalls != 0 {
				t.Fatalf("removeKeyOwnerMarker ran %d time(s) despite interruption at publication", removeOwnerCalls)
			}
			if _, err := os.Stat(ownerPath); err != nil {
				t.Fatalf("expected original .owner marker still on disk after publication interruption: %v", err)
			}
		}()

		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if err := a2.UninstallPlugin(id); err != nil {
			t.Fatalf("ordinary retry UninstallPlugin after publication interruption failed: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("retry left original .owner marker behind: %v", err)
		}
		if got, err := os.ReadFile(unrelatedMarker); err != nil || string(got) != "owner=org.other.unrelated\n" {
			t.Fatalf("retry damaged unrelated marker: %q (%v)", string(got), err)
		}
		if err := a2.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "is not installed") {
			t.Fatalf("subsequent UninstallPlugin should report not installed, got: %v", err)
		}
	})

	t.Run("uninstall_interrupted_at_publication_preserves_replacement_on_retry", func(t *testing.T) {
		const id = "org.example.pubintrep"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		prof := keyProfileName(id, "api_key")
		var keyPath, ownerPath string
		func() {
			a := r.startApp(t, r.newConfig(t, "T1"))
			defer stopApp(t, a)
			waitPluginActive(t, a, id, "1.0.0", "org.example")
			if err := a.SetPluginSecret(id, "api_key", "sk-pubint-orig"); err != nil {
				t.Fatal(err)
			}
			credDir, err := a.credentialsDir()
			if err != nil {
				t.Fatal(err)
			}
			keyPath = filepath.Join(credDir, prof+".key")
			ownerPath = keyOwnerPath(credDir, prof)
			a.testAfterRevokeConfigPublish = func(string) error {
				return errors.New("simulated crash at publication")
			}
			if err := a.UninstallPlugin(id); err == nil {
				t.Fatal("expected simulated crash at publication")
			}
		}()

		if err := os.WriteFile(keyPath, []byte("sk-replacement-after-crash\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if err := a2.UninstallPlugin(id); err != nil {
			t.Fatalf("retry UninstallPlugin with replacement key failed: %v", err)
		}
		if got, err := os.ReadFile(keyPath); err != nil || string(got) != "sk-replacement-after-crash\n" {
			t.Fatalf("retry touched replacement key file: %q (%v)", string(got), err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			t.Fatalf("retry removed marker beside replacement key file: %v", err)
		}
	})

	t.Run("failed_write_ahead_pending_record_save_aborts_before_mutation_and_retries", func(t *testing.T) {
		const id = "org.example.walsavefail"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a := r.startApp(t, r.newConfig(t, "T1"))
		defer stopApp(t, a)
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-walsave-fail"); err != nil {
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			t.Fatal(err)
		}
		keyPath := filepath.Join(credDir, prof+".key")
		ownerPath := keyOwnerPath(credDir, prof)
		slotDir := filepath.Join(r.dir, "plugins", id)

		a.testSaveOwnersBook = func(b *store.PluginOwnersBook) error {
			if b != nil && b.Plugins[id] != nil && len(b.Plugins[id].PendingKeyMarkers) > 0 {
				return errors.New("injected pending-record save failure")
			}
			return nil
		}
		err = a.UninstallPlugin(id)
		if err == nil || !strings.Contains(err.Error(), "injected pending-record save failure") {
			t.Fatalf("expected injected pending-record save failure, got: %v", err)
		}

		if _, err := os.Stat(keyPath); err != nil {
			t.Fatalf("failed pending-record save unlinked .key: %v", err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			t.Fatalf("failed pending-record save unlinked .owner: %v", err)
		}
		diskCfg := r.loadConfigFromDisk(t)
		if _, ok := diskCfg.Plugins.AuthProfiles[prof]; !ok {
			t.Fatal("failed pending-record save removed AuthProfile from config.json")
		}
		if _, ok := diskCfg.Plugins.Grants[id]; !ok {
			t.Fatal("failed pending-record save removed Grants from config.json")
		}
		if _, err := os.Stat(slotDir); err != nil {
			t.Fatalf("failed pending-record save removed plugin slot: %v", err)
		}

		a.testSaveOwnersBook = nil
		if err := a.UninstallPlugin(id); err != nil {
			t.Fatalf("ordinary retry UninstallPlugin after clearing save failure failed: %v", err)
		}
		if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
			t.Fatalf(".key survived retry: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf(".owner survived retry: %v", err)
		}
		if _, ok := r.loadConfigFromDisk(t).Plugins.AuthProfiles[prof]; ok {
			t.Fatal("AuthProfile survived retry")
		}
		if _, err := os.Stat(slotDir); !os.IsNotExist(err) {
			t.Fatalf("slot survived retry: %v", err)
		}
	})

	t.Run("unreadable_cleanup_record_reports_read_error_not_not_installed", func(t *testing.T) {
		const id = "org.example.corruptrec"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		prof := keyProfileName(id, "api_key")
		var ownerPath, savedJSON string
		func() {
			a := r.startApp(t, r.newConfig(t, "T1"))
			defer stopApp(t, a)
			waitPluginActive(t, a, id, "1.0.0", "org.example")
			if err := a.SetPluginSecret(id, "api_key", "sk-corrupt-rec"); err != nil {
				t.Fatal(err)
			}
			credDir, err := a.credentialsDir()
			if err != nil {
				t.Fatal(err)
			}
			ownerPath = keyOwnerPath(credDir, prof)
			a.testAfterRevokeConfigPublish = func(string) error {
				return errors.New("simulated crash at publication")
			}
			if err := a.UninstallPlugin(id); err == nil {
				t.Fatal("expected simulated crash at publication")
			}
			if err := a.store.DB().QueryRow(`SELECT value FROM runtime_meta WHERE key = 'plugin_owners'`).Scan(&savedJSON); err != nil {
				t.Fatalf("read saved plugin_owners JSON: %v", err)
			}
		}()

		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if _, err := a2.store.DB().Exec(`UPDATE runtime_meta SET value = '{corrupt-json' WHERE key = 'plugin_owners'`); err != nil {
			t.Fatalf("corrupt plugin_owners row: %v", err)
		}
		err := a2.UninstallPlugin(id)
		if err == nil {
			t.Fatal("UninstallPlugin succeeded despite unreadable plugin_owners cleanup record")
		}
		if strings.Contains(err.Error(), "is not installed") {
			t.Fatalf("UninstallPlugin misreported unreadable cleanup record as not installed: %v", err)
		}
		if !strings.Contains(err.Error(), "plugin owners metadata") {
			t.Fatalf("expected plugin owners metadata read error, got: %v", err)
		}
		if _, err := os.Stat(ownerPath); err != nil {
			t.Fatalf("unreadable cleanup record retry touched .owner: %v", err)
		}

		if _, err := a2.store.DB().Exec(`UPDATE runtime_meta SET value = ? WHERE key = 'plugin_owners'`, savedJSON); err != nil {
			t.Fatalf("restore plugin_owners row: %v", err)
		}
		if err := a2.UninstallPlugin(id); err != nil {
			t.Fatalf("ordinary retry after restoring plugin_owners failed: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("retry after restoring cleanup record left .owner behind: %v", err)
		}
	})

	t.Run("publisher_change_interrupted_at_publication_removes_original_on_restart_retry", func(t *testing.T) {
		const id = "org.example.pubintswap"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		prof := keyProfileName(id, "api_key")
		var ownerPath string
		func() {
			a := r.startApp(t, r.newConfig(t, "T1"))
			defer stopApp(t, a)
			waitPluginActive(t, a, id, "1.0.0", "org.example")
			if err := a.SetPluginSecret(id, "api_key", "sk-pubint-swap"); err != nil {
				t.Fatal(err)
			}
			credDir, err := a.credentialsDir()
			if err != nil {
				t.Fatal(err)
			}
			ownerPath = keyOwnerPath(credDir, prof)
		}()

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		func() {
			aFail := r.startApp(t, r.loadConfigFromDisk(t))
			defer stopApp(t, aFail)
			removeOwnerCalls := 0
			aFail.removeKeyOwnerMarker = func(p string) error {
				removeOwnerCalls++
				return os.Remove(p)
			}
			aFail.testAfterRevokeConfigPublish = func(string) error {
				return errors.New("simulated publisher-change crash at publication")
			}
			if err := aFail.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:newB"); err == nil || !strings.Contains(err.Error(), "simulated publisher-change crash at publication") {
				t.Fatalf("expected publisher-change crash at publication, got: %v", err)
			}
			if removeOwnerCalls != 0 {
				t.Fatalf("removeKeyOwnerMarker ran %d time(s) despite crash at publication", removeOwnerCalls)
			}
			if _, err := os.Stat(ownerPath); err != nil {
				t.Fatalf("expected original .owner marker still on disk after crash at publication: %v", err)
			}
		}()

		r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "2.0.0", publisher: "B", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		waitPluginActive(t, a2, id, "2.0.0", "org.other")
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("publisher B restart left original .owner marker behind: %v", err)
		}
	})

	t.Run("sole_marker_only_record_final_save_failure_returns_error_and_retains_retry", func(t *testing.T) {
		const id = "org.example.solefail"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		prof := keyProfileName(id, "api_key")
		var ownerPath string
		func() {
			a := r.startApp(t, r.newConfig(t, "T1"))
			defer stopApp(t, a)
			waitPluginActive(t, a, id, "1.0.0", "org.example")
			if err := a.SetPluginSecret(id, "api_key", "sk-sole-fail"); err != nil {
				t.Fatal(err)
			}
			credDir, err := a.credentialsDir()
			if err != nil {
				t.Fatal(err)
			}
			ownerPath = keyOwnerPath(credDir, prof)
		}()

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if ap := a2.activePlugin(id); ap != nil {
			t.Fatalf("expected no active plugin after slot removal + restart, got: %+v", ap)
		}
		if err := a2.store.SetPluginOwners(&store.PluginOwnersBook{Initialized: true}); err != nil {
			t.Fatal(err)
		}
		isMarkerOnly := func(rec *store.PluginOwnerRecord) bool {
			return rec != nil &&
				len(rec.PendingKeyMarkers) == 1 && rec.PendingKeyMarkers[0] == prof &&
				!rec.Unowned && rec.DataPublisher == "" && rec.DataPackageHash == "" &&
				rec.GrantOwner == nil && len(rec.Standing) == 0 &&
				len(rec.SetAside) == 0 && rec.PendingSetAside == nil && rec.GrantsWithheld == nil
		}
		writeAheadMarkerOnlySaves := 0
		emptyBookSaveAttempts := 0
		a2.testSaveOwnersBook = func(b *store.PluginOwnersBook) error {
			if b != nil && len(b.Plugins) == 1 && isMarkerOnly(b.Plugins[id]) {
				writeAheadMarkerOnlySaves++
				return nil
			}
			if b != nil && len(b.Plugins) == 0 {
				emptyBookSaveAttempts++
				return errors.New("injected final empty-book save failure")
			}
			return fmt.Errorf("unexpected owners-book shape during sole-marker control: %+v", b)
		}
		err := a2.UninstallPlugin(id)
		if writeAheadMarkerOnlySaves != 1 {
			t.Fatalf("expected exactly 1 marker-only write-ahead save before final clear, got %d; err=%v", writeAheadMarkerOnlySaves, err)
		}
		if emptyBookSaveAttempts != 1 {
			t.Fatalf("expected final empty-book save hook to fire once, fired %d time(s); err=%v", emptyBookSaveAttempts, err)
		}
		if err == nil || !strings.Contains(err.Error(), "injected final empty-book save failure") {
			t.Fatalf("expected final empty-book save failure without panic, got: %v", err)
		}

		bookAfter, berr := a2.store.PluginOwners()
		if berr != nil {
			t.Fatal(berr)
		}
		rec := bookAfter.Plugins[id]
		if !isMarkerOnly(rec) {
			t.Fatalf("expected strictly marker-only pending record preserved in store after failed final save, got: %+v", rec)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("expected .owner already unlinked before final clear save failed: %v", err)
		}

		a2.testSaveOwnersBook = nil
		if err := a2.UninstallPlugin(id); err != nil {
			t.Fatalf("ordinary retry after final save failure failed: %v", err)
		}
		bookClean, berr := a2.store.PluginOwners()
		if berr != nil {
			t.Fatal(berr)
		}
		if len(bookClean.Plugins) != 0 {
			t.Fatalf("expected empty Plugins map after retry drain, got: %+v", bookClean.Plugins)
		}
	})

	t.Run("sole_marker_only_record_drained_before_publisher_reconciliation_records_new_owner", func(t *testing.T) {
		const id = "org.example.soledrain"
		r := newUninstallRig(t)
		a := r.startApp(t, r.newConfig(t, "T1"))
		defer stopApp(t, a)
		credDir, err := a.credentialsDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(credDir, 0o700); err != nil {
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		ownerPath := keyOwnerPath(credDir, prof)
		ownerBytes, err := formatKeyOwnerMarker(id, []byte("sk-sole-drain"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ownerPath, ownerBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		if err := a.store.SetPluginOwners(&store.PluginOwnersBook{
			Initialized: true,
			Plugins: map[string]*store.PluginOwnerRecord{
				id: {PendingKeyMarkers: []string{prof}},
			},
		}); err != nil {
			t.Fatal(err)
		}

		if err := a.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.fresh", "sha256:fresh1"); err != nil {
			t.Fatalf("reconcilePluginPublisher after draining sole marker-only record failed: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("expected orphan .owner marker removed during reconciliation: %v", err)
		}
		book, err := a.store.PluginOwners()
		if err != nil {
			t.Fatal(err)
		}
		rec := book.Plugins[id]
		if rec == nil || rec.DataPublisher != "org.fresh" || len(rec.PendingKeyMarkers) != 0 {
			t.Fatalf("expected incoming publisher org.fresh recorded cleanly with no pending markers, got: %+v", rec)
		}
	})
}

func TestMalformedKeyOwnerMarkerRefusesRevocationAndAllowsRetryAfterRestore(t *testing.T) {
	settingsDecl := `[{"key":"api_key","type":"secret","title":"API key"}]`
	caps := []string{"ring4.kv", "net.outbound:api.example.test:443"}

	t.Run("uninstall_refuses_malformed_marker_and_cleans_after_restore", func(t *testing.T) {
		const id = "org.example.badmarkeru"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a := r.startApp(t, r.newConfig(t, "T1"))
		defer stopApp(t, a)
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-bad-marker"); err != nil {
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			t.Fatal(err)
		}
		keyPath := filepath.Join(credDir, prof+".key")
		ownerPath := keyOwnerPath(credDir, prof)
		validMarker, err := os.ReadFile(ownerPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ownerPath, []byte("not-a-valid-owner-marker\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := a.UninstallPlugin(id); err == nil || !strings.Contains(err.Error(), "could not be verified") {
			t.Fatalf("UninstallPlugin with malformed .owner marker must refuse: %v", err)
		}
		if _, err := os.Stat(keyPath); err != nil {
			t.Fatalf("refused uninstall deleted key file: %v", err)
		}
		if _, ok := a.configSnapshot().Plugins.AuthProfiles[prof]; !ok {
			t.Fatal("refused uninstall removed AuthProfile")
		}
		if _, ok := a.configSnapshot().Plugins.Grants[id]; !ok {
			t.Fatal("refused uninstall removed Grants")
		}
		if _, err := os.Stat(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatalf("refused uninstall deleted slot: %v", err)
		}

		if err := os.WriteFile(ownerPath, validMarker, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a.UninstallPlugin(id); err != nil {
			t.Fatalf("UninstallPlugin after restoring valid .owner marker failed: %v", err)
		}
		if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
			t.Fatalf("key file survived restored uninstall: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("owner marker survived restored uninstall: %v", err)
		}
		if _, ok := a.configSnapshot().Plugins.AuthProfiles[prof]; ok {
			t.Fatal("AuthProfile survived restored uninstall")
		}
	})

	t.Run("publisher_change_refuses_malformed_marker_and_cleans_after_restore", func(t *testing.T) {
		const id = "org.example.badmarkers"
		r := newUninstallRig(t)
		r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: id, version: "1.0.0", publisher: "A", capabilities: caps, settingsJSON: settingsDecl,
		}))
		a := r.startApp(t, r.newConfig(t, "T1"))
		waitPluginActive(t, a, id, "1.0.0", "org.example")
		if err := a.SetPluginSecret(id, "api_key", "sk-bad-marker-swap"); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		prof := keyProfileName(id, "api_key")
		credDir, err := a.credentialsDir()
		if err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		keyPath := filepath.Join(credDir, prof+".key")
		ownerPath := keyOwnerPath(credDir, prof)
		validMarker, err := os.ReadFile(ownerPath)
		if err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		stopApp(t, a)

		if err := os.RemoveAll(filepath.Join(r.dir, "plugins", id)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ownerPath, []byte("not-a-valid-owner-marker\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		a2 := r.startApp(t, r.loadConfigFromDisk(t))
		defer stopApp(t, a2)
		if err := a2.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:newB"); err == nil || !strings.Contains(err.Error(), "could not be verified") {
			t.Fatalf("publisher change with malformed .owner marker must refuse: %v", err)
		}
		if _, err := os.Stat(keyPath); err != nil {
			t.Fatalf("refused publisher change deleted key file: %v", err)
		}
		if _, ok := a2.configSnapshot().Plugins.AuthProfiles[prof]; !ok {
			t.Fatal("refused publisher change removed AuthProfile")
		}

		if err := os.WriteFile(ownerPath, validMarker, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a2.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:newB"); err != nil {
			t.Fatalf("publisher change after restoring valid .owner marker failed: %v", err)
		}
		if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
			t.Fatalf("key file survived restored publisher change: %v", err)
		}
		if _, err := os.Stat(ownerPath); !os.IsNotExist(err) {
			t.Fatalf("owner marker survived restored publisher change: %v", err)
		}
		if _, ok := a2.configSnapshot().Plugins.AuthProfiles[prof]; ok {
			t.Fatal("AuthProfile survived restored publisher change")
		}
	})
}

func TestLinkedStorageRootRefusedDuringSetAsideAndRemoveStored(t *testing.T) {
	const id = "org.example.linkroot"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "A", capabilities: []string{"ring4.kv", "fs.private"},
	}))
	a := r.startApp(t, r.newConfig(t, "T0"))
	waitPluginActive(t, a, id, "1.0.0", "org.example")
	if err := a.store.PluginKVPut(store.PluginScope{PluginID: id}, "k", "val-A", false, 16, 1<<20); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)

	extDir := t.TempDir()
	extLeaf := filepath.Join(extDir, pluginhost.PluginStorageLeaf(id))
	if err := os.MkdirAll(extLeaf, 0o700); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(extLeaf, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("operator-external-keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataBase := filepath.Join(r.dir, "plugins-data")
	byIDRoot := filepath.Join(dataBase, ".by-id")
	if err := os.RemoveAll(byIDRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataBase, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extDir, byIDRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a2)
	if err := a2.reconcilePluginPublisher(context.Background(), id, packagefmt.TierT1, "org.other", "sha256:new"); err == nil {
		t.Fatal("reconcilePluginPublisher accepted symlinked .by-id root")
	}
	if got, err := os.ReadFile(keepFile); err != nil || string(got) != "operator-external-keep" {
		t.Fatalf("external file under symlinked .by-id root was touched during set-aside: %q (%v)", string(got), err)
	}

	if err := a2.RemovePluginStored(id); err == nil {
		t.Fatal("RemovePluginStored accepted symlinked .by-id root")
	}
	if got, err := os.ReadFile(keepFile); err != nil || string(got) != "operator-external-keep" {
		t.Fatalf("external file under symlinked .by-id root was touched during RemovePluginStored: %q (%v)", string(got), err)
	}
}

func TestUnreadableModelsDirReportsIncompleteInventoryWhilePreservingReadableSources(t *testing.T) {
	const readableID = "org.example.readable"
	seedReadableData := func(t *testing.T, dir string) string {
		t.Helper()
		dataBase := filepath.Join(dir, "plugins-data")
		leaf := pluginhost.PluginStorageLeaf(readableID)
		leafDir := filepath.Join(dataBase, ".by-id", leaf)
		if err := os.MkdirAll(leafDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(leafDir+".id", []byte(readableID+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(leafDir, "kept.txt"), []byte("readable-data"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dataBase
	}
	assertReadablePreserved := func(t *testing.T, views []dashboard.PluginStoredView) {
		t.Helper()
		for _, v := range views {
			if v.ID == readableID && v.Files == 1 {
				return
			}
		}
		t.Fatalf("readable plugin data source was lost: views=%+v", views)
	}

	t.Run("absent_optional_models_root_stays_quiet", func(t *testing.T) {
		dir := t.TempDir()
		dataBase := seedReadableData(t, dir)
		a := New(&Config{
			SourcePath: filepath.Join(dir, "config.json"),
			Identity:   IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")},
		})
		a.pluginOpts = &pluginhost.Options{
			PluginDataDir:  dataBase,
			AdoptModelsDir: filepath.Join(dir, "plugins-models-absent"),
		}
		views, storedErr := a.pluginStoredViews()
		if storedErr != "" {
			t.Fatalf("absent optional models root produced unexpected StoredError: %q", storedErr)
		}
		assertReadablePreserved(t, views)
	})

	t.Run("unreadable_models_root_disclosed_while_preserving_readable_sources", func(t *testing.T) {
		dir := t.TempDir()
		dataBase := seedReadableData(t, dir)
		notADir := filepath.Join(dir, "plugins-models-notadir")
		if err := os.WriteFile(notADir, []byte("not-a-dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		a := New(&Config{
			SourcePath: filepath.Join(dir, "config.json"),
			Identity:   IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")},
		})
		a.pluginOpts = &pluginhost.Options{
			PluginDataDir:  dataBase,
			AdoptModelsDir: notADir,
		}
		views, storedErr := a.pluginStoredViews()
		if !strings.Contains(storedErr, "plugin models directory could not be listed") {
			t.Fatalf("unreadable models root (ENOTDIR) did not surface in StoredError: %q", storedErr)
		}
		assertReadablePreserved(t, views)

		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			searchOnly := filepath.Join(dir, "plugins-models-searchonly")
			hidden := filepath.Join(searchOnly, "legacy_unknown_model")
			if err := os.MkdirAll(hidden, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(hidden, "weights.bin"), []byte("hidden-model"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(searchOnly, 0o111); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(searchOnly, 0o700) })

			aSearch := New(&Config{
				SourcePath: filepath.Join(dir, "config.json"),
				Identity:   IdentityConfig{LedgerPath: filepath.Join(dir, "ledger.jsonl")},
			})
			aSearch.pluginOpts = &pluginhost.Options{
				PluginDataDir:  dataBase,
				AdoptModelsDir: searchOnly,
			}
			sViews, sErr := aSearch.pluginStoredViews()
			if !strings.Contains(sErr, "plugin models directory could not be listed") {
				t.Fatalf("search-only (0111) models root did not surface in StoredError: %q", sErr)
			}
			assertReadablePreserved(t, sViews)
		}
	})
}

func bindTestAppGrant(t *testing.T, a *App, id string, tier packagefmt.Tier, pub, pkgHash string) {
	t.Helper()
	g := a.configSnapshot().Plugins.Grants[id]
	if g.IsAllEmpty() {
		return
	}
	var target pluginSubjectTarget
	if ap := a.activePlugin(id); ap != nil {
		if got, ok := pluginTargetOf(ap); ok {
			target = got
		}
	}
	if target.Subject == "" {
		sub := pluginSubject(tier, pub, pkgHash)
		if sub == "" {
			t.Fatalf("bindTestAppGrant(%s): missing subject (tier=%s pub=%q hash=%q)", id, tier, pub, pkgHash)
		}
		target = pluginSubjectTarget{Tier: tier, PublisherID: pub, PackageHash: pkgHash, Subject: sub}
	}
	if err := a.initPluginOwnersBoundary(); err != nil {
		t.Fatalf("bindTestAppGrant(%s) init boundary: %v", id, err)
	}
	a.ownersMu.Lock()
	err := a.commitGrantOwnerLocked(id, target, g)
	a.ownersMu.Unlock()
	if err != nil {
		t.Fatalf("bindTestAppGrant(%s) commit owner: %v", id, err)
	}
	a.replacePolicy()
}

func bindTestActiveGrants(t *testing.T, a *App) {
	t.Helper()
	a.pluginMu.RLock()
	active := append([]*pluginhost.ActivePlugin(nil), a.plugins...)
	a.pluginMu.RUnlock()
	for _, ap := range active {
		bindTestAppGrant(t, a, ap.ID, ap.Tier, ap.PublisherID, ap.PackageHash)
	}
}

func TestPlatformSignedT3GrantContinuityAndCrossPublisherIsolation(t *testing.T) {
	const id = "id.aiii.platform-probe"
	r := newUninstallRig(t)
	r.writeSlotPkg(t, id, id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "1.0.0", publisher: "T3",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-T3-v1"), kvOp: true,
	}))

	a1 := r.startApp(t, r.newConfig(t, "T0"))
	ap1 := waitPluginActive(t, a1, id, "1.0.0", "")
	if ap1.Tier != packagefmt.TierT3 || ap1.PublisherID != "" {
		stopApp(t, a1)
		t.Fatalf("expected T3 platform release with empty PublisherID, got tier=%s pub=%q", ap1.Tier, ap1.PublisherID)
	}
	if _, err := a1.applyWSConfigChange(map[string]any{
		"plugins.expect_subject." + id: "plat:t3",
		"plugins.grants." + id + ".kv": true,
	}); err != nil {
		stopApp(t, a1)
		t.Fatalf("grant KV to T3 v1: %v", err)
	}
	if out := callPluginTool(t, a1, ap1); !strings.Contains(out, "from-T3-v1") {
		stopApp(t, a1)
		t.Fatalf("T3 v1 KV grant denied: %s", out)
	}
	stopApp(t, a1)

	r.replaceSlotPkg(t, id, id+"-2.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "2.0.0", publisher: "T3",
		capabilities: []string{"ring4.kv"}, wasm: kvReadWASM(), kvOp: true,
	}))
	a2 := r.startApp(t, r.loadConfigFromDisk(t))
	ap2 := waitPluginActive(t, a2, id, "2.0.0", "")
	if out := callPluginTool(t, a2, ap2); !strings.Contains(out, "from-T3-v1") {
		stopApp(t, a2)
		t.Fatalf("T3 v2 upgrade did not read v1's persisted KV value: %s", out)
	}
	if got := findPluginView(t, a2, id).Grants.WithheldReason; got != "" {
		stopApp(t, a2)
		t.Fatalf("T3 v2 upgrade unexpectedly withheld grants: %q", got)
	}
	stopApp(t, a2)

	r.replaceSlotPkg(t, id, id+"-3.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
		id: id, version: "3.0.0", publisher: "B",
		capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("from-B"), kvOp: true,
	}))
	a3 := r.startApp(t, r.loadConfigFromDisk(t))
	defer stopApp(t, a3)
	ap3 := waitPluginActive(t, a3, id, "3.0.0", "org.other")
	if out := callPluginTool(t, a3, ap3); !strings.Contains(out, "POLICY_DENY") {
		t.Fatalf("community publisher B inherited T3 platform KV grant: %s", out)
	}
	view := findPluginView(t, a3, id)
	if view.Grants.KV || !strings.Contains(view.Grants.WithheldReason, "AII OS") || !strings.Contains(view.Grants.WithheldReason, "org.other") {
		t.Fatalf("T3 -> B withheld notice mismatch: %+v", view.Grants)
	}
	book, err := a3.store.PluginOwners()
	if err != nil {
		t.Fatal(err)
	}
	rec := book.Plugins[id]
	if rec == nil || len(rec.SetAside) == 0 || !rec.SetAside[0].PlatformRelease {
		t.Fatalf("expected T3 data set aside with PlatformRelease=true, got %+v", rec)
	}
	if val, ok, err := a3.store.PluginKVGet(store.PluginScope{PluginID: id}, "k"); err != nil || ok {
		t.Fatalf("active bucket must not retain prior T3 KV after replacement: val=%q ok=%v err=%v", val, ok, err)
	}
	bucketID := rec.SetAside[0].BucketID
	if val, ok, err := a3.store.PluginKVGet(store.PluginScope{PluginID: bucketID}, "k"); err != nil || !ok || val != "from-T3-v1" {
		t.Fatalf("set-aside bucket %s must preserve prior T3 KV value: val=%q ok=%v err=%v", bucketID, val, ok, err)
	}
}

func TestPreUpgradeGrantAdoptionPublishesLiveBrokerPolicyWithoutRestart(t *testing.T) {
	const wantNotice = "Earlier permissions had no proven publisher and were not given to this package. Choose below what to allow."

	cases := []struct {
		name      string
		id        string
		publisher string
		wantPub   string
		wantVal   string
	}{
		{name: "T3_platform_incumbent", id: "id.aiii.upgrade-live-t3", publisher: "T3", wantPub: "", wantVal: "t3-adopted"},
		{name: "T1_certified_incumbent", id: "org.example.upgrade-live-t1", publisher: "A", wantPub: "org.example", wantVal: "t1-adopted"},
		{name: "T0_unsigned_incumbent", id: "local.upgrade-live-t0", publisher: "T0", wantPub: "", wantVal: "t0-adopted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newUninstallRig(t)

			r.writeSlotPkg(t, tc.id, tc.id+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
				id: tc.id, version: "1.0.0", publisher: tc.publisher,
				capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM(tc.wantVal), kvOp: true,
			}))
			cfg := r.newConfig(t, "T0")
			cfg.Plugins.Grants = map[string]broker.Grant{
				tc.id: {KV: true},
			}

			a := r.startApp(t, cfg)
			defer stopApp(t, a)

			ap := waitPluginActive(t, a, tc.id, "1.0.0", tc.wantPub)
			view := findPluginView(t, a, tc.id)
			if !view.Grants.KV || view.Grants.WithheldReason != "" {
				t.Fatalf("Plugins card disagrees with eligible adoption: %+v", view.Grants)
			}
			if out := callPluginTool(t, a, ap); !strings.Contains(out, tc.wantVal) || strings.Contains(out, "POLICY_DENY") {
				t.Fatalf("first live broker dispatch before save/reload/restart was denied despite card showing KV=true: %s", out)
			}
		})
	}

	t.Run("nonincumbent_different_publisher_and_unverified_denied", func(t *testing.T) {
		const (
			idForeign  = "org.other.upgrade-nonincumbent"
			idUnsigned = "local.upgrade-unverified"
		)
		r := newUninstallRig(t)
		cfg := r.newConfig(t, "T0")
		cfg.Plugins.Grants = map[string]broker.Grant{
			idForeign:  {KV: true},
			idUnsigned: {KV: true},
		}
		a := r.startApp(t, cfg)
		defer stopApp(t, a)

		r.writeSlotPkg(t, idForeign, idForeign+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: idForeign, version: "1.0.0", publisher: "B",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("foreign-denied"), kvOp: true,
		}))
		r.writeSlotPkg(t, idUnsigned, idUnsigned+"-1.0.0.aiiospkg", r.buildPackage(t, pkgBuildOpts{
			id: idUnsigned, version: "1.0.0", publisher: "T0",
			capabilities: []string{"ring4.kv"}, wasm: kvProbeWASM("unsigned-denied"), kvOp: true,
		}))
		a.rescanPlugins(a.bgCtx)

		deniedCases := []struct {
			name    string
			id      string
			wantPub string
		}{
			{name: "different_publisher_nonincumbent", id: idForeign, wantPub: "org.other"},
			{name: "unverified_unsigned_nonincumbent", id: idUnsigned, wantPub: ""},
		}
		for _, tc := range deniedCases {
			ap := waitPluginActive(t, a, tc.id, "1.0.0", tc.wantPub)
			if out := callPluginTool(t, a, ap); !strings.Contains(out, "POLICY_DENY") {
				t.Fatalf("%s: broker admitted unattributed pre-upgrade grant: %s", tc.name, out)
			}
			view := findPluginView(t, a, tc.id)
			if view.Grants.KV || view.Grants.WithheldReason != wantNotice {
				t.Fatalf("%s: card must show KV=false with exact withheld reason:\ngot:  %+v\nwant: %q", tc.name, view.Grants, wantNotice)
			}
		}
	})
}
