package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
)

func TestACatalogInstallGrantsWhatThePackageAsksOfTheIdentitysRecords(t *testing.T) {
	dir := catalogInstallDir(t)
	const id = "org.example.notes"
	app, _ := notesCatalogApp(t, dir, id)

	if err := app.InstallFromCatalog(context.Background(), id); err != nil {
		t.Fatalf("install: %v", err)
	}
	g, ok := app.configSnapshot().Plugins.Grants[id]
	if !ok || !g.KV || !g.Memory {
		t.Fatalf("the install must grant kv and memory: %+v (listed %v)", g, ok)
	}
	if len(g.Hosts) != 0 || g.Interactions || g.Embeddings || g.Voice || g.Tools || g.Files {
		t.Fatalf("the install granted more than the identity's own storage it asked for: %+v", g)
	}

	if _, err := app.applyConfigChange(map[string]any{"plugins.grants." + id + ".memory": false}); err != nil {
		t.Fatal(err)
	}
	if err := app.InstallFromCatalog(context.Background(), id); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if g := app.configSnapshot().Plugins.Grants[id]; g.Memory {
		t.Fatal("an install over an installed plugin regranted what the operator revoked")
	}
}

func notesCatalogApp(t *testing.T, dir, id string) (*App, string) {
	t.Helper()
	wasm, err := os.ReadFile(filepath.Join("..", "pluginworker", "testdata", "responder.wasm"))
	if err != nil {
		t.Fatal(err)
	}
	asked := []string{"ring4.kv", "ring4.memory", "net.outbound"}
	files := map[string][]byte{
		"interfaces/quarantine.probe.v1.schema.json": []byte(`{"interface":"quarantine.probe","v":1}`),
		"variants/linux-x86_64-wasm/plugin.wasm":     wasm,
	}
	manifest := packagetest.BuildManifestJSON(id, "1.0.0",
		[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1, SchemaFile: "interfaces/quarantine.probe.v1.schema.json", Methods: []string{"ping"}}},
		[]packagetest.VariantSpec{{ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
			Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox",
			Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm", Capabilities: asked}},
		files, map[string]any{"capability_envelope": asked})
	pkg := packagetest.Build(packagetest.PackageSpec{Root: id + "-1.0.0", Manifest: manifest, InstallFiles: files})
	url, sha := servePackage(t, pkg)
	t.Chdir(dir)
	app := startCatalogApp(t, dir, plugincatalog.Index{Version: 1, Plugins: []plugincatalog.CatalogEntry{
		{ID: id, Version: "1.0.0", Tier: "T1", Summary: "notes",
			Packages: []plugincatalog.CatalogPackage{{Platform: "*", Arch: "*", URL: url, SHA256: sha, Size: int64(len(pkg))}}}}})
	app.pkgFetch = loopbackFetcher()
	return app, strings.TrimPrefix(sha, "sha256:")
}

func TestARestoreGrantsNothingAndARetriedPressRegrantsNothing(t *testing.T) {
	const id = "org.example.notes"
	t.Run("a restore no one pressed", func(t *testing.T) {
		app, hex := notesCatalogApp(t, catalogInstallDir(t), id)
		row := app.restorePlugin(t.Context(), portablePlugin{ID: id, Version: "1.0.0", SHA256: hex})
		if row.Outcome != "installed" {
			t.Fatalf("the very release recorded did not come back: %+v", row)
		}
		if g := app.configSnapshot().Plugins.Grants[id]; g.KV || g.Memory || len(g.Hosts) != 0 {
			t.Fatalf("A RESTORE NO ONE PRESSED GRANTED %+v", g)
		}
	})
	t.Run("a press held to one release, retried", func(t *testing.T) {
		app, hex := notesCatalogApp(t, catalogInstallDir(t), id)
		h := &dashboard.WSHandler{}
		app.wirePluginHooks(h)
		press := dashboard.PluginAction{Action: "install", ID: id, TargetVersion: "1.0.0", TargetSHA256: hex}
		if err := h.PluginAct(press); err != nil {
			t.Fatalf("the press: %v", err)
		}
		if g := app.configSnapshot().Plugins.Grants[id]; !g.KV || !g.Memory {
			t.Fatalf("the press held to one release must grant as Install does: %+v", g)
		}
		if _, err := app.applyConfigChange(map[string]any{"plugins.grants." + id + ".memory": false}); err != nil {
			t.Fatal(err)
		}
		app.pkgFetch = func(context.Context, string, io.Writer) (int64, error) {
			t.Error("THE RETRY FETCHED THE RELEASE AGAIN")
			return 0, errors.New("no second fetch")
		}
		if err := h.PluginAct(press); err != nil {
			t.Fatalf("the retried press did not answer as installed: %v", err)
		}
		if g := app.configSnapshot().Plugins.Grants[id]; g.Memory || !g.KV {
			t.Fatalf("the retried press changed the grants: %+v", g)
		}
		if got, err := fileSHA256(filepath.Join("plugins", id, id+"-1.0.0.aiiospkg")); err != nil || got != hex {
			t.Fatalf("the slot does not hold the release pressed: %s, %v", got, err)
		}
	})
}
