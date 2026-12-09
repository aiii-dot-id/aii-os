package test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const modulePrefix = "github.com/aiii-dot-id/aii-os/"

var levelNames = []string{"primitive", "record", "values", "projection", "semantics", "runtime", "feature", "composition", "surface"}

var layers = map[string]int{

	"internal/atomicfile": 0, "internal/canonicaljson": 0, "internal/crypto": 0, "internal/sigenvelope": 0,
	"internal/rootlist": 0,
	"internal/fileperm": 0, "internal/filelock": 0, "internal/logsink": 0, "internal/hostcap": 0, "internal/untrusted": 0,
	"internal/vulkancap": 0, "internal/vulkancap/driver": 0,
	"internal/quiesce": 0, "internal/tokenestimate": 0, "internal/version": 0, "internal/jsonschema": 0, "internal/browsertest": 0, "internal/testnet": 0, "internal/helpertest": 0,
	"internal/bbb": 0, "internal/consolewin": 0, "internal/fsdir": 0, "internal/foreground": 0, "internal/retryafter": 0,
	"internal/store/compressvfs": 0, "internal/memory/actr": 0, "internal/memory/carrd": 0,
	"internal/memory/fuse": 0, "internal/memory/trigram": 0, "internal/memory/vec": 0,
	"internal/pluginworker/wasmgen": 0, "internal/genesis/genesislive": 0, "config": 0, "packaging/icon": 0,
	"internal/tlsfault": 0, "internal/tlsfault/tlsfaulttest": 0, "internal/crypto/devicekeytest": 0, "internal/genesis/sourceaddr": 0,
	"internal/limits":    0,
	"internal/hold":      0,
	"internal/privterms": 0,

	"internal/ledger": 1,

	"internal/interaction": 2, "internal/store/cursor": 2, "internal/store/rows": 2, "internal/llm/wire": 2,
	"internal/memory/salience": 2, "internal/memory/attention": 2,
	"internal/secretscreen": 2,

	"internal/store": 3,

	"internal/ring": 4, "internal/prompt": 4, "internal/cognitive": 4, "internal/cognitive/landing": 4,
	"internal/genesis": 4,

	"internal/identity": 5, "internal/conversation": 5, "internal/memory": 5, "internal/llm": 5,
	"internal/tools": 5, "internal/firewall": 5, "internal/broker": 5, "internal/pluginhost": 5,
	"internal/pluginworker": 5, "internal/workercmd": 5, "internal/supervisor": 5, "internal/witness": 5,
	"internal/witness/witnesstest": 5, "internal/pluginhost/pluginhosttest": 5, "internal/certs": 5, "internal/relay": 5, "internal/relay/relaytest": 5,
	"internal/updates": 5, "internal/audio": 5, "internal/speech": 5, "internal/speecheval": 5, "internal/memory/memoryeval": 5, "internal/acceptance": 5, "internal/promptsuite": 5,
	"internal/oauth": 5, "internal/escrow": 5, "internal/project": 5, "internal/sections": 5,
	"internal/packagefmt": 5, "internal/packagefmt/packagetest": 5,
	"internal/pluginfacility": 5, "internal/googleoidc": 5, "internal/install": 5, "internal/genesis/genesistest": 5,
	"internal/machine":    5,
	"internal/plugstore":  5,
	"internal/oswall":     5,
	"internal/workrecord": 5,

	"internal/agentmemory": 5,

	"internal/dashboard": 6, "internal/plugincatalog": 6,
	"internal/publicname": 6, "internal/publicname/publicnametest": 6,
	"internal/continuity": 6, "internal/continuity/continuitytest": 6,

	"internal/uninstall": 6,

	"internal/app": 7,

	"cmd/aii": 8, "cmd/aii-app": 8, "cmd/aii-devsign": 8, "cmd/aii-plugin-worker": 8, "cmd/aii-release": 8,
	"cmd/aii-setup": 8, "cmd/aii-speech-eval": 8, "cmd/aii-vulkan-probe": 8, "cmd/rewrap": 8, "cmd/verify": 8, "export": 8, "mobile": 8, "test": 8,

	"test/scopedecide": 8, "test/scopedecide/endline": 8, "test/scopedecide/plan": 8, "test/scopedecide/execution": 8, "test/scopedecide/weights": 8, "test/scopedecide/engines": 8, "test/scopedecide/opener": 8, "test/scopedecide/opener/openertest": 8, "test/scopedecide/shardlist": 8,
	"test/mobilehandoffprobe": 8,
	"test/promptsuite":        8,
	"test/decls":              8,
	"test/fnsize":             8,
	"test/skipreport":         8,
	"test/browserscope":       8,
	"test/testselect":         8,
	"test/nativeprebuilt":     8,
	"test/genesiscache":       8,
	"test/gatetmp":            8,
	"test/handover":           8,
	"test/privterms":          8,
}

var upwardToday = map[[2]string]string{}

var engines = []string{"database/sql", "modernc.org/sqlite", "net/http", "os/exec"}

var excludesEngines = []string{"internal/ring", "internal/prompt", "internal/cognitive", "internal/cognitive/landing"}

type platformRow struct {
	goos, goarch string
	patterns     []string
}

var platformRows = []platformRow{
	{"linux", "amd64", []string{"./..."}},
	{"linux", "arm64", []string{"./..."}},
	{"darwin", "arm64", []string{"./..."}},
	{"windows", "amd64", []string{"./..."}},
	{"android", "arm64", []string{"./..."}},
	{"ios", "arm64", []string{"./internal/...", "./mobile/..."}},
}

func (r platformRow) String() string { return r.goos + "/" + r.goarch }

func TestTheScriptsReadTheTreeAsTheTestsRows(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "toolchain.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var scripts string
	for _, line := range strings.Split(string(src), "\n") {
		if v, ok := strings.CutPrefix(line, "ROWS="); ok {
			scripts = strings.Trim(v, `"`)
		}
	}
	var tests []string
	for _, r := range platformRows {
		if r.goos != "ios" {
			tests = append(tests, r.String())
		}
	}
	if scripts != strings.Join(tests, " ") {
		t.Errorf("test/toolchain.sh reads the tree as %q; platformRows less ios is %q", scripts, strings.Join(tests, " "))
	}
}

type importGraph map[string][]string

func listImportGraph(t *testing.T, root string, row platformRow, overlay string, patterns []string) importGraph {
	t.Helper()
	args := []string{"list", "-e", "-deps", "-f", "{{.ImportPath}}\t{{join .Imports \" \"}}\t{{if .Error}}{{.Error}}{{end}}"}
	if overlay != "" {
		args = append(args, "-overlay="+overlay)
	}
	cmd := exec.Command(goToolPath(), append(args, patterns...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOOS="+row.goos, "GOARCH="+row.goarch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: go list failed (a listing failure is a guard failure): %v\n%s", row, err, stderr.String())
	}
	g := importGraph{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		f := strings.SplitN(line, "\t", 3)
		if len(f) < 2 {
			t.Fatalf("%s: unreadable go list line %q", row, line)
		}
		if len(f) == 3 && f[2] != "" {
			t.Fatalf("%s: go list reports %s: %s", row, f[0], f[2])
		}
		g[f[0]] = strings.Fields(f[1])
	}
	return g
}

type findingKind int

const (
	undeclaredPackage findingKind = iota
	upwardEdge
	staleUpwardEntry
	staleLayer
)

type finding struct {
	kind     findingKind
	from, to string
}

func (f finding) String() string {
	switch f.kind {
	case undeclaredPackage:
		return fmt.Sprintf("%s has no level: declare it in layers (test/layering_test.go) the day it lands", f.from)
	case upwardEdge:
		return fmt.Sprintf("%s (%s) imports %s (%s): a package imports only packages at its own level or below",
			f.from, levelNames[layers[f.from]], f.to, levelNames[layers[f.to]])
	case staleUpwardEntry:
		return fmt.Sprintf("upwardToday still lists %s -> %s, which no platform row has any more: remove the entry, so the edge cannot quietly re-open", f.from, f.to)
	case staleLayer:
		return fmt.Sprintf("layers declares %s, which no platform row lists: remove it", f.from)
	}
	return "unknown finding"
}

func observe(g importGraph, packages map[string]bool, up map[[2]string]bool, undeclared map[string]bool) {
	for p, imports := range g {
		from, ok := strings.CutPrefix(p, modulePrefix)
		if !ok {
			continue
		}
		packages[from] = true
		lf, declared := layers[from]
		if !declared {
			undeclared[from] = true
			continue
		}
		for _, imp := range imports {
			to, ok := strings.CutPrefix(imp, modulePrefix)
			if !ok {
				continue
			}
			if lt, declared := layers[to]; declared && lt > lf {
				up[[2]string{from, to}] = true
			}
		}
	}
}

func judge(packages map[string]bool, up map[[2]string]bool, undeclared map[string]bool, known map[[2]string]string) []finding {
	var out []finding
	for p := range undeclared {
		out = append(out, finding{kind: undeclaredPackage, from: p})
	}
	for e := range up {
		if _, listed := known[e]; !listed {
			out = append(out, finding{kind: upwardEdge, from: e[0], to: e[1]})
		}
	}
	for e := range known {
		if !up[e] {
			out = append(out, finding{kind: staleUpwardEntry, from: e[0], to: e[1]})
		}
	}
	for p := range layers {
		if !packages[p] {
			out = append(out, finding{kind: staleLayer, from: p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func engineChains(g importGraph, pkg string) map[string][]string {
	parent := map[string]string{pkg: ""}
	queue := []string{pkg}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, imp := range g[p] {
			if _, seen := parent[imp]; !seen {
				parent[imp] = p
				queue = append(queue, imp)
			}
		}
	}
	found := map[string][]string{}
	for _, e := range engines {
		if _, reached := parent[e]; !reached {
			continue
		}
		var chain []string
		for n := e; n != ""; n = parent[n] {
			chain = append([]string{strings.TrimPrefix(n, modulePrefix)}, chain...)
		}
		found[e] = chain
	}
	return found
}

func TestTheLayersPointDown(t *testing.T) {
	root := repoRoot(t)
	packages, up, undeclared := map[string]bool{}, map[[2]string]bool{}, map[string]bool{}
	for _, row := range platformRows {
		observe(listImportGraph(t, root, row, "", row.patterns), packages, up, undeclared)
	}
	for _, f := range judge(packages, up, undeclared, upwardToday) {
		t.Error(f)
	}
}

func TestTheSemanticCoreExcludesTheEngines(t *testing.T) {
	root := repoRoot(t)
	for _, row := range platformRows {
		g := listImportGraph(t, root, row, "", row.patterns)
		for _, pkg := range excludesEngines {
			if _, listed := g[modulePrefix+pkg]; !listed {
				t.Errorf("%s: %s is held to the exclusion but the row does not list it", row, pkg)
				continue
			}
			for engine, chain := range engineChains(g, modulePrefix+pkg) {
				t.Errorf("%s: %s reaches %s: %s", row, pkg, engine, strings.Join(chain, " -> "))
			}
		}
	}
}

func TestTheLayeringGuardRefusesWhatItIsFor(t *testing.T) {
	root := repoRoot(t)
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	replace := map[string]string{
		filepath.Join(root, "internal", "interaction", "zz_layering_probe.go"): write("up.go",
			"package interaction\n\nimport _ \""+modulePrefix+"internal/ring\"\n"),
	}
	probes := map[string][]string{}
	for i, e := range engines {
		name := fmt.Sprintf("zzlayeringprobe%d", i)
		replace[filepath.Join(root, "internal", "ring", name, "p.go")] = write(name+".go", "package "+name+"\n\nimport _ \""+e+"\"\n")
		probes["internal/ring/"+name] = []string{e}
	}
	replace[filepath.Join(root, "internal", "ring", "zzlayeringprobestore", "p.go")] = write("store.go",
		"package zzlayeringprobestore\n\nimport _ \""+modulePrefix+"internal/store\"\n")
	probes["internal/ring/zzlayeringprobestore"] = []string{"database/sql", "modernc.org/sqlite"}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := write("overlay.json", string(overlay))
	patterns := []string{"./internal/interaction"}
	for p := range probes {
		patterns = append(patterns, "./"+p)
	}

	for _, row := range platformRows {
		g := listImportGraph(t, root, row, overlayPath, patterns)

		packages, up, undeclared := map[string]bool{}, map[[2]string]bool{}, map[string]bool{}
		observe(g, packages, up, undeclared)
		got := map[findingKind]map[string]bool{}
		for _, f := range judge(packages, up, undeclared, map[[2]string]string{}) {
			if got[f.kind] == nil {
				got[f.kind] = map[string]bool{}
			}
			got[f.kind][f.from+" -> "+f.to] = true
		}
		if !got[upwardEdge]["internal/interaction -> internal/ring"] {
			t.Errorf("%s: a synthetic values -> semantics import was not refused as an upward edge", row)
		}
		for p := range probes {
			if !got[undeclaredPackage][p+" -> "] {
				t.Errorf("%s: synthetic package %s has no level and was not refused", row, p)
			}
			reached := engineChains(g, modulePrefix+p)
			for _, e := range probes[p] {
				if _, ok := reached[e]; !ok {
					t.Errorf("%s: %s imports %s (directly or through store) and the exclusion did not see it", row, p, e)
				}
			}
		}
	}

	gone := [2]string{"internal/cognitive", "internal/llm"}
	stale := judge(map[string]bool{}, map[[2]string]bool{}, map[string]bool{}, map[[2]string]string{gone: "closed"})
	found := false
	for _, f := range stale {
		if f.kind == staleUpwardEntry && f.from == gone[0] && f.to == gone[1] {
			found = true
		}
	}
	if !found {
		t.Error("an upwardToday entry that no row shows was not refused as stale")
	}
}

var appMustNotImport = []string{"internal/certs", "internal/relay", "internal/relay/relaytest", "internal/escrow", "internal/supervisor"}

var appMustNotImportOwner = map[string]string{
	"internal/certs":           "internal/publicname",
	"internal/relay":           "internal/publicname",
	"internal/relay/relaytest": "internal/publicname",
	"internal/escrow":          "internal/continuity",
	"internal/supervisor":      "internal/pluginhost",
}

func listAppImports(t *testing.T, root string, row platformRow, overlay string) []string {
	t.Helper()
	args := []string{"list", "-e", "-f", "{{if .Error}}ERROR {{.Error}}{{else}}{{join .Imports \" \"}} {{join .TestImports \" \"}} {{join .XTestImports \" \"}}{{end}}"}
	if overlay != "" {
		args = append(args, "-overlay="+overlay)
	}
	cmd := exec.Command(goToolPath(), append(args, "./internal/app")...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOOS="+row.goos, "GOARCH="+row.goarch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: go list failed (a listing failure is a guard failure): %v\n%s", row, err, stderr.String())
	}
	line := strings.TrimSpace(string(out))
	if strings.HasPrefix(line, "ERROR ") {
		t.Fatalf("%s: go list reports internal/app: %s", row, strings.TrimPrefix(line, "ERROR "))
	}
	return strings.Fields(line)
}

func forbiddenAppImports(imports []string) []string {
	have := map[string]bool{}
	for _, imp := range imports {
		have[strings.TrimPrefix(imp, modulePrefix)] = true
	}
	var out []string
	for _, p := range appMustNotImport {
		if have[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func TestTheAppImportsNoFeatureInternals(t *testing.T) {
	root := repoRoot(t)
	for _, row := range platformRows {
		imports := listAppImports(t, root, row, "")
		if len(imports) < 50 {
			t.Fatalf("%s: read %d imports of internal/app — the guard is not reading the package", row, len(imports))
		}
		for _, p := range forbiddenAppImports(imports) {
			owner := appMustNotImportOwner[p]
			t.Errorf("%s: internal/app imports %s in its own files: it is %s's — reach it through that package (or, in a test, its kit %s/%stest)", row, p, owner, owner, filepath.Base(owner))
		}
	}
}

func TestTheAppImportGuardRefusesWhatItIsFor(t *testing.T) {
	root := repoRoot(t)
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	app := filepath.Join(root, "internal", "app")
	replace := map[string]string{
		filepath.Join(app, "zz_import_probe.go"): write("probe.go",
			"package app\n\nimport (\n\t_ \""+modulePrefix+"internal/certs\"\n\t_ \""+modulePrefix+"internal/escrow\"\n)\n"),
		filepath.Join(app, "zz_import_probe_test.go"): write("probe_test.go",
			"package app\n\nimport (\n\t_ \""+modulePrefix+"internal/relay\"\n\t_ \""+modulePrefix+"internal/supervisor\"\n)\n"),
		filepath.Join(app, "zz_import_probe_x_test.go"): write("probe_x_test.go",
			"package app_test\n\nimport _ \""+modulePrefix+"internal/relay/relaytest\"\n"),
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := write("overlay.json", string(overlay))
	want := append([]string(nil), appMustNotImport...)
	sort.Strings(want)
	for _, row := range platformRows {
		got := forbiddenAppImports(listAppImports(t, root, row, overlayPath))
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%s: synthetic imports of %v in internal/app's code, test and external test were refused as %v", row, want, got)
		}
	}
}
