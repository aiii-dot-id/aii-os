package pluginhost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
)

func TestAFaultOfThePackageItselfIsTyped(t *testing.T) {
	fault := func(err error) bool {
		var f interface{ PackageFault() bool }
		return errors.As(err, &f) && f.PackageFault()
	}
	reg := newRegistry(t)
	activate(t, buildPkg(t, "org.example.held", "0.1.0", []string{"ping"}, "responder.wasm"), reg)
	_, err := Activate(context.Background(), buildPkg(t, "org.example.held", "0.2.0", []string{"ping"}, "responder.wasm"), reg, nil)
	var terr *ToolNameError
	if !errors.As(err, &terr) || !terr.Taken || fault(err) {
		t.Errorf("a name another owner holds is not the package's fault: %v", err)
	}
	_, err = Activate(context.Background(), buildPkg(t, "org.example.twice", "0.1.0", []string{"pi.ng", "pi_ng"}, "responder.wasm"), newRegistry(t), nil)
	if !errors.As(err, &terr) || !fault(err) {
		t.Errorf("two declared methods that make one tool name are the package's fault: %v", err)
	}
	if _, err := toolName("org.example.long", strings.Repeat("m", 80)); !errors.As(err, &terr) || fault(err) {
		t.Errorf("a name over the provider ceiling is not answered as the package's fault: %v", err)
	}

	build := func(id, schedule string) string {
		files := map[string][]byte{
			"variants/linux-x86_64-wasm/plugin.wasm": fixtureWasm(t, "responder.wasm"),
			contractDescriptor:                       []byte(`[{"id":"ping","effects":"write.external","operator_confirms":true},{"id":"pong","effects":"read.internal"}]`),
			ScheduleFile:                             []byte(schedule),
		}
		manifest := packagetest.BuildManifestJSON(id, "1.0.0",
			[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1, SchemaFile: contractDescriptor, Methods: []string{"ping", "pong", "undescribed"}}},
			[]packagetest.VariantSpec{{ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox", Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm"}},
			files, nil)
		return writePkg(t, packagetest.PackageSpec{Root: id + "-1.0.0", Manifest: manifest, InstallFiles: files})
	}
	for name, tc := range map[string]struct {
		schedule string
		fault    bool
	}{
		"an operation that waits for the operator": {`[{"operation":"ping","every_seconds":600}]`, true},
		"an operation with no descriptor":          {`[{"operation":"undescribed","every_seconds":600}]`, true},
		"an interval under the floor":              {`[{"operation":"pong","every_seconds":60}]`, false},
	} {
		_, err := Activate(context.Background(), build("org.example.sched", tc.schedule), newRegistry(t), &Options{})
		var se *ScheduleError
		if !errors.As(err, &se) || fault(err) != tc.fault {
			t.Errorf("a schedule naming %s: want a ScheduleError with PackageFault %v, got %v", name, tc.fault, err)
		}
	}
}
