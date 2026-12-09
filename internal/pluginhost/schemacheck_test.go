package pluginhost

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
)

func TestCheckPackageSchemasWalksTwiceHoweverManyOperationsShareASchema(t *testing.T) {
	const id = "org.example.sharedschema"
	for _, n := range []int{1, 4, 16} {
		t.Run(fmt.Sprintf("%d operations", n), func(t *testing.T) {
			var ops, methods []string
			for i := 0; i < n; i++ {
				method := fmt.Sprintf("op%d", i)
				ops = append(ops, fmt.Sprintf(`{"id":%q,"effects":"read.internal","input":"schemas/in.json","output":"schemas/out.json"}`, method))
				methods = append(methods, method)
			}
			files := map[string][]byte{
				"variants/linux-x86_64-wasm/plugin.wasm": fixtureWasm(t, "responder.wasm"),
				contractDescriptor:                       []byte("[" + strings.Join(ops, ",") + "]"),
				"schemas/in.json":                        strictInput,
				"schemas/out.json":                       []byte(`{"type":"object"}`),
			}
			manifest := packagetest.BuildManifestJSON(id, "1.0.0",
				[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1, SchemaFile: contractDescriptor, Methods: methods}},
				[]packagetest.VariantSpec{{ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
					Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox", Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm"}},
				files, nil)
			pkg := writePkg(t, packagetest.PackageSpec{Root: id + "-1.0.0", Manifest: manifest, InstallFiles: files})
			res, err := packagefmt.VerifyFile(pkg, packagefmt.TrustRoots{})
			if err != nil {
				t.Fatalf("VerifyFile: %v", err)
			}
			walks := countWalks(t)
			if err := CheckPackageSchemas(pkg, res, 0); err != nil {
				t.Fatalf("CheckPackageSchemas: %v", err)
			}
			if got := walks.Load(); got != 2 {
				t.Fatalf("the check walks a package twice for %d operations sharing two schemas, not %d times", n, got)
			}
		})
	}
}

func TestCheckPackageSchemasRefusesWhatStartRefusesInStartsWords(t *testing.T) {
	desc := []byte(`[{"id":"ping","input":"schemas/in.json"}]`)
	for _, n := range []int{1024, 1025} {
		t.Run(fmt.Sprintf("%d-byte pattern", n), func(t *testing.T) {
			pattern := "^[" + strings.Repeat("a", n-4) + "]$"
			if len(pattern) != n {
				t.Fatalf("the pattern is %d bytes, not %d", len(pattern), n)
			}
			input := []byte(fmt.Sprintf(`{"type":"object","properties":{"name":{"type":"string","pattern":%q}}}`, pattern))
			pkg := contractPkg(t, "org.example.patternbudget", desc, input, nil)
			res, err := packagefmt.VerifyFile(pkg, packagefmt.TrustRoots{})
			if err != nil {
				t.Fatalf("VerifyFile: %v", err)
			}
			checkErr := CheckPackageSchemas(pkg, res, 0)
			_, startErr := startStaged(t, pkg, func() {})
			if n == 1024 {
				if checkErr != nil || startErr != nil {
					t.Fatalf("a pattern at the budget is taken by both: check %v, start %v", checkErr, startErr)
				}
				return
			}
			var se *SchemaError
			if !errors.As(checkErr, &se) || se.Operation != "ping" || se.File != "schemas/in.json" || se.Unread {
				t.Fatalf("want a SchemaError for ping's schemas/in.json from the check, got %v", checkErr)
			}
			if startErr == nil || checkErr.Error() != startErr.Error() {
				t.Fatalf("the check and Start refuse in one message:\ncheck: %v\nstart: %v", checkErr, startErr)
			}
			if want := "pattern length 1025 exceeds limit of 1024 bytes"; !strings.Contains(checkErr.Error(), want) {
				t.Fatalf("the refusal names the byte budget (%q): %v", want, checkErr)
			}
		})
	}
}
