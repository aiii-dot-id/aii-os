package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/jsonschema"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestTheRefusalCardCarriesWhatTheHostWaitsOn(t *testing.T) {
	ref := pluginfacility.NewRefusal("org.example.big", "0.1.0", 3, pluginfacility.StageRegister, errors.New("too big"))
	ref.Class, ref.WakeOn = pluginfacility.ClassPermanent, []pluginfacility.Input{pluginfacility.InputPackage, pluginfacility.InputConfig, pluginfacility.InputNetwork}
	rv := refusalView(ref)
	if rv == nil || strings.Join(rv.WakesOn, ",") != "package,config,network" || rv.HostLimit {
		t.Fatalf("the host's inputs, in its order, reach the card: %+v", rv)
	}
	raw, err := json.Marshal(rv)
	if err != nil || !strings.Contains(string(raw), `"wakes_on":["package","config","network"]`) || strings.Contains(string(raw), "host_limit") {
		t.Fatalf("the card reads wakes_on, and no host_limit where none refused: %s %v", raw, err)
	}
	transient := pluginfacility.NewRefusal("org.example.big", "0.1.0", 3, pluginfacility.StageHealth, errors.New("no answer"))
	if raw, _ := json.Marshal(refusalView(transient)); strings.Contains(string(raw), "wakes_on") {
		t.Fatalf("a refusal that waits on nothing names nothing: %s", raw)
	}

	compiled := func(pattern string) error {
		_, err := jsonschema.Compile(map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string", "pattern": pattern}}})
		if err == nil {
			t.Fatalf("the compiler took %q", pattern)
		}
		return err
	}
	budget := pluginfacility.NewRefusal("org.example.pat", "0.1.0", 3, pluginfacility.StageRegister,
		fmt.Errorf("operation %q: %w", "ping", compiled("^a{257}$")))
	if rv := refusalView(budget); !rv.HostLimit {
		t.Fatalf("a refusal by the host's own pattern budget is marked host_limit: %+v", rv)
	}
	if raw, _ := json.Marshal(refusalView(budget)); !strings.Contains(string(raw), `"host_limit":true`) {
		t.Fatalf("the card reads host_limit: %s", raw)
	}
	syntax := pluginfacility.NewRefusal("org.example.pat", "0.1.0", 3, pluginfacility.StageRegister,
		fmt.Errorf("operation %q: %w", "ping", compiled("^(a$")))
	if rv := refusalView(syntax); rv.HostLimit || !rv.PackageFault {
		t.Fatalf("a pattern that is not RE2 is the package's fault and not the host's limit: %+v", rv)
	}
	if rv := refusalView(budget); rv.PackageFault {
		t.Fatalf("a budget refusal is not the package's fault: %+v", rv)
	}

	for name, tc := range map[string]struct {
		cause error
		fault bool
	}{
		"two methods making one tool name":      {&pluginhost.ToolNameError{PluginID: "p", Name: "pl_p_x", Reason: "dup", Duplicate: true}, true},
		"a schedule the host cannot call alone": {&pluginhost.ScheduleError{PluginID: "p", Detail: "no descriptor", Unattended: true}, true},
		"a name another owner holds":            {&pluginhost.ToolNameError{PluginID: "p", Name: "pl_p_x", Reason: "taken", Taken: true}, false},
		"a schedule interval under the floor":   {&pluginhost.ScheduleError{PluginID: "p", Detail: "too often"}, false},
	} {
		r := pluginfacility.NewRefusal("org.example.f", "0.1.0", 3, pluginfacility.StageRegister, fmt.Errorf("activate: %w", tc.cause))
		if rv := refusalView(r); rv.PackageFault != tc.fault || rv.HostLimit {
			t.Errorf("%s: package_fault %v, want %v: %+v", name, rv.PackageFault, tc.fault, rv)
		}
	}
	if raw, _ := json.Marshal(refusalView(syntax)); !strings.Contains(string(raw), `"package_fault":true`) {
		t.Fatalf("the card reads package_fault: %s", raw)
	}
}

func TestARaisedSchemaBoundActivatesTheRefusedPackageWithNoPress(t *testing.T) {
	dir := t.TempDir()
	result := genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "RefusalWakesTest",
		KeyPath:    filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"),
		DBPath:     filepath.Join(dir, "aii.db"),
	})
	result.Ledger.Close()
	const id = "org.example.wide"
	installPluginDir(t, dir, id, buildWideSchemaPkg(t, dir, id))
	t.Chdir(dir)

	cfgPath := filepath.Join(dir, "config.json")
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(dir, "identity.sec"),
		LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db")}
	cfg.LLM = withTestProvider(t, dir, "test", "https://127.0.0.1:1", "m", "sk-x")
	cfg.Dashboard.Port = 0
	cfg.Tools.CWD = dir
	cfg.Plugins.Autoload = "T0"
	cfg.Plugins.Runtime.MaxInputSchemaBytes = 512
	cfg.SourcePath = cfgPath
	write := func(bound int) {
		t.Helper()
		next := *cfg
		next.Plugins.Runtime.MaxInputSchemaBytes = bound
		b, err := json.Marshal(&next)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(512)
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	const tool = "pl_org_example_wide_ping"
	refusal := func() (cause string, wakes []string, ok bool) {
		for _, v := range a.pluginPendingViews() {
			if v.ID == id && v.Phase == "refused" && v.Refusal != nil {
				return v.Refusal.Cause, v.Refusal.WakesOn, true
			}
		}
		return "", nil, false
	}
	active := func() bool { _, ok := a.toolReg.Get(tool); return ok }
	eventually(t, "the wide schema refused under the 512-byte bound", func() bool { c, _, ok := refusal(); return ok && strings.Contains(c, "is 512 (") })
	if _, wakes, _ := refusal(); strings.Join(wakes, ",") != "package,config" {
		t.Fatalf("the size refusal waits on the package and the config, and the card is told so: %q", strings.Join(wakes, ","))
	}

	write(768)
	a.reloadConfig()
	eventually(t, "the same package judged again under the 768-byte bound", func() bool { c, _, ok := refusal(); return ok && strings.Contains(c, "is 768 (") })
	if active() {
		t.Fatal("under a bound still too small the package must stay refused")
	}

	write(0)
	a.reloadConfig()
	eventually(t, "the same package active under the raised bound, with no Try again", active)
	if _, _, still := refusal(); still {
		t.Fatalf("the refusal must be gone once the package is active: %+v", a.pluginPendingViews())
	}
}

func buildWideSchemaPkg(t *testing.T, dir, id string) string {
	t.Helper()
	wasm, err := os.ReadFile(filepath.Join("..", "pluginworker", "testdata", "responder.wasm"))
	if err != nil {
		t.Fatalf("read responder fixture: %v (run `go generate ./internal/pluginworker`)", err)
	}
	in, err := json.Marshal(map[string]any{"type": "object",
		"properties": map[string]any{"id": map[string]any{"type": "string", "enum": []any{strings.Repeat("x", 1000)}}}})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"interfaces/quarantine.probe.v1.schema.json": []byte(`[{"id":"ping","input":"schemas/in.json"}]`),
		"schemas/in.json":                        in,
		"variants/linux-x86_64-wasm/plugin.wasm": wasm,
	}
	manifest := packagetest.BuildManifestJSON(id, "0.1.0",
		[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1,
			SchemaFile: "interfaces/quarantine.probe.v1.schema.json", Methods: []string{"ping"}}},
		[]packagetest.VariantSpec{{ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
			Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox",
			Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm"}},
		files, nil)
	path := filepath.Join(dir, id+"-0.1.0.aiiospkg")
	if err := os.WriteFile(path, packagetest.Build(packagetest.PackageSpec{Root: id + "-0.1.0", Manifest: manifest, InstallFiles: files}), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
