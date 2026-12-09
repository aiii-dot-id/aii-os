package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
)

func patternInput(t *testing.T, n int) []byte {
	t.Helper()
	pattern := "^[" + strings.Repeat("a", n-4) + "]$"
	if len(pattern) != n {
		t.Fatalf("the pattern is %d bytes, not %d", len(pattern), n)
	}
	return []byte(fmt.Sprintf(`{"type":"object","properties":{"name":{"type":"string","pattern":%q}}}`, pattern))
}

func t3SchemaPackage(t *testing.T, input []byte) (pkg, rootFile string, status []byte) {
	t.Helper()
	return t3PackageWith(t, t3SchemaDescriptor, t3SchemaFiles(input))
}

var t3SchemaDescriptor = []byte(`[{"id":"speech.session.open","effects":"read.internal","input":"schemas/open_in.json"}]`)

func t3SchemaFiles(input []byte) map[string][]byte {
	return map[string][]byte{"schemas/open_in.json": input}
}

func trustDirWith(t *testing.T, name string, status []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), status, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func schemaLine() string {
	return fmt.Sprintf("schemas: checked against AII OS v%s (build %s). Limits: pattern 1024 bytes, repeat expansion 256, 1024 instructions, input schema 16384 bytes (the default).\n",
		app.VersionString(), app.BuildIdentity())
}

func TestPluginVerifyRefusesAPatternOverStartsByteBudget(t *testing.T) {
	for _, n := range []int{1024, 1025} {
		t.Run(fmt.Sprintf("%d-byte pattern", n), func(t *testing.T) {
			pkg, rootFile, status := t3SchemaPackage(t, patternInput(t, n))
			trust := trustDirWith(t, packagetest.StatusFilePlatform, status)
			var stdout, stderr bytes.Buffer
			code := runPluginVerify([]string{"-platform-key", rootFile, "-trust-dir", trust, pkg}, &stdout, &stderr)
			if n == 1024 {
				if code != 0 || !strings.HasPrefix(stdout.String(), "VERIFIED T3 org.example.t3 0.1.0\n") {
					t.Fatalf("a pattern at the budget verifies (exit %d):\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
				}
				return
			}
			says := stderr.String()
			if code == 0 || stdout.Len() != 0 {
				t.Fatalf("a pattern over the byte budget verified (exit %d):\nstdout: %s\nstderr: %s", code, stdout.String(), says)
			}
			for _, want := range []string{
				`NOT VERIFIED: pluginhost: operation "speech.session.open": schema schemas/open_in.json: `,
				"pattern length 1025 exceeds limit of 1024 bytes",
			} {
				if !strings.Contains(says, want) {
					t.Errorf("the refusal is start's own (%q):\n%s", want, says)
				}
			}
			if strings.Contains(says, "schemas: checked") {
				t.Errorf("a refused package has no line saying what it was held to:\n%s", says)
			}
		})
	}
}

func wasmSchemaSpec(input []byte) packagetest.PackageSpec {
	vid := packagefmt.HostPlatform() + "-" + packagefmt.HostArch() + "-wasm"
	files := map[string][]byte{
		"interfaces/quarantine.probe.v1.schema.json": []byte(`[{"id":"ping","effects":"read.internal","input":"schemas/in.json"}]`),
		"schemas/in.json":                  input,
		"variants/" + vid + "/plugin.wasm": []byte("\x00asm\x01\x00\x00\x00probe"),
	}
	manifest := packagetest.BuildManifestJSON("org.example.tiers", "0.1.0",
		[]packagetest.InterfaceSpec{{ID: "quarantine.probe", Version: 1, SchemaFile: "interfaces/quarantine.probe.v1.schema.json", Methods: []string{"ping"}}},
		[]packagetest.VariantSpec{{ID: vid, Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), Topology: packagefmt.HostTopology(),
			Runtime: "wasm_component", Profile: "wasm_sandbox", Entrypoint: "variants/" + vid + "/plugin.wasm"}},
		files, nil)
	return packagetest.PackageSpec{Root: "org.example.tiers-0.1.0", Manifest: manifest, InstallFiles: files}
}

type tierCase struct {
	tier                      string
	lines                     int
	args                      []string
	id, version               string
	packageHash, manifestHash string
}

func stdoutAt85687f48(tc tierCase) string {
	s := fmt.Sprintf("VERIFIED %s %s %s\n  package_hash  %s\n  manifest_hash %s\n", tc.tier, tc.id, tc.version, tc.packageHash, tc.manifestHash)
	switch tc.tier {
	case "T1":
		s += "  publisher     org.example\n"
	case "T2":
		s += "  publisher     org.example\n  reviewed_capabilities []\n"
	}
	return s
}

func tierCases(t *testing.T) []tierCase {
	t.Helper()
	input := patternInput(t, 1024)
	s, err := packagetest.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pin := func(name string, env any) string {
		raw, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	certifier, reviewer := pin("certifier-root.json", s.Certifier.Env), pin("reviewer-root.json", s.Reviewer.Env)
	trust := filepath.Join(dir, "trust")
	if err := os.MkdirAll(trust, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := s.MintEmptyStatus(trust); err != nil {
		t.Fatal(err)
	}
	build := func(tier string) string {
		spec := wasmSchemaSpec(input)
		var err error
		switch tier {
		case "T1":
			err = s.SignT1(&spec)
		case "T2":
			err = s.SignT2(&spec, "org.example.tiers", "0.1.0", []string{})
		}
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, tier+".aiiospkg")
		if err := os.WriteFile(path, packagetest.Build(spec), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t3, t3Root, t3Status := t3SchemaPackage(t, input)
	ws, ts := wasmSchemaSpec(input), t3Spec(t3SchemaDescriptor, t3SchemaFiles(input))
	wph, wmh := packagetest.ReferencePackageHash(ws.InstallFiles), packagetest.ReferenceManifestHash(ws.Manifest)
	tph, tmh := packagetest.ReferencePackageHash(ts.InstallFiles), packagetest.ReferenceManifestHash(ts.Manifest)
	return []tierCase{
		{"T0", 3, []string{build("T0")}, "org.example.tiers", "0.1.0", wph, wmh},
		{"T1", 4, []string{"-certifier-key", certifier, "-trust-dir", trust, build("T1")}, "org.example.tiers", "0.1.0", wph, wmh},
		{"T2", 5, []string{"-certifier-key", certifier, "-reviewer-key", reviewer, "-trust-dir", trust, build("T2")}, "org.example.tiers", "0.1.0", wph, wmh},
		{"T3", 3, []string{"-platform-key", t3Root, "-trust-dir", trustDirWith(t, packagetest.StatusFilePlatform, t3Status), t3}, "org.example.t3", "0.1.0", tph, tmh},
	}
}

func TestPluginVerifyStdoutIsByteIdenticalAtEveryTier(t *testing.T) {
	cases := tierCases(t)
	if len(cases) != 4 {
		t.Fatalf("want a package at each of the four tiers, got %d", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.tier, func(t *testing.T) {
			var oldOut, oldErr, newOut, newErr bytes.Buffer
			if code := verifyAt85687f48(tc.args, &oldOut, &oldErr); code != 0 {
				t.Fatalf("the old verb refused the %s package (exit %d): %s", tc.tier, code, oldErr.String())
			}
			if code := runPluginVerify(tc.args, &newOut, &newErr); code != 0 {
				t.Fatalf("the verb refused the %s package (exit %d): %s", tc.tier, code, newErr.String())
			}
			if !bytes.Equal(newOut.Bytes(), oldOut.Bytes()) {
				t.Fatalf("stdout changed at %s:\nold: %q\nnew: %q", tc.tier, oldOut.String(), newOut.String())
			}
			if want := stdoutAt85687f48(tc); newOut.String() != want {
				t.Fatalf("stdout is not the format the kit reads at %s:\nwant: %q\ngot:  %q", tc.tier, want, newOut.String())
			}
			lines := strings.Split(strings.TrimSuffix(newOut.String(), "\n"), "\n")
			if len(lines) != tc.lines || !strings.HasPrefix(lines[0], "VERIFIED "+tc.tier+" org.example.") {
				t.Fatalf("the kit reads %d stdout lines at %s, starting VERIFIED %s; got %q", tc.lines, tc.tier, tc.tier, newOut.String())
			}
			if got, want := newErr.String(), oldErr.String()+schemaLine(); got != want {
				t.Fatalf("stderr is the old verb's and one line more at %s:\nold: %q\nnew: %q\nwant: %q", tc.tier, oldErr.String(), got, want)
			}
			if dir := os.Getenv("AII_VERIFY_TIER_EXPORT"); dir != "" {
				exportTier(t, dir, tc, newOut.Bytes())
			}
		})
	}
}

func exportTier(t *testing.T, dir string, tc tierCase, stdout []byte) {
	t.Helper()
	out := filepath.Join(dir, tc.tier)
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	copyFile := func(src, dst string) {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var args []string
	for _, a := range tc.args {
		fi, err := os.Stat(a)
		if err != nil || !filepath.IsAbs(a) {
			args = append(args, a)
			continue
		}
		dst := filepath.Join(out, filepath.Base(a))
		if fi.IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(a)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				copyFile(filepath.Join(a, e.Name()), filepath.Join(dst, e.Name()))
			}
		} else {
			copyFile(a, dst)
		}
		args = append(args, dst)
	}
	meta, err := json.Marshal(map[string]any{"tier": tc.tier, "lines": tc.lines, "id": tc.id, "version": tc.version,
		"package_hash": tc.packageHash, "manifest_hash": tc.manifestHash})
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"args": []byte(strings.Join(args, "\n") + "\n"), "meta.json": meta, "test.stdout": stdout} {
		if err := os.WriteFile(filepath.Join(out, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func verifyAt85687f48(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("aii plugin verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	certifierPath := fs.String("certifier-key", "", "pinned aiii plugin_publisher_certifier public key envelope (required to prove T1/T2)")
	reviewerPath := fs.String("reviewer-key", "", "pinned aiii plugin_reviewer public key envelope (required to prove T2)")
	platformPath := fs.String("platform-key", "", "pinned aiii platform_release public key envelope (required to prove T3)")
	trustDir := fs.String("trust-dir", "", "trust directory holding the signed revocation-status files (default: the status this program ships, for the roots it ships; a root named by path needs its own)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: aii plugin verify [flags] <bundle.aiiospkg>")
		return 2
	}

	var roots packagefmt.TrustRoots
	var err error
	if roots.PublisherCertifier, err = loadPinnedRoot(*certifierPath, packagefmt.KeyTypePublisherCertifier); err != nil {
		fmt.Fprintf(stderr, "certifier-key: %v\n", err)
		return 1
	}
	if roots.Reviewer, err = loadPinnedRoot(*reviewerPath, packagefmt.KeyTypeReviewer); err != nil {
		fmt.Fprintf(stderr, "reviewer-key: %v\n", err)
		return 1
	}
	if roots.PlatformReleaseList, roots.PlatformRelease, err = packagefmt.LoadPlatformReleaseTrust(*platformPath); err != nil {
		fmt.Fprintf(stderr, "platform-key: %v\n", err)
		return 1
	}
	if roots.PlatformRelease == nil && roots.PlatformReleaseList != nil {
		roots.PlatformRelease = roots.PlatformReleaseList.Current()
	}

	if *trustDir != "" {
		roots.Revocation = packagefmt.LoadRevocationStatus(*trustDir, roots, nil)
	} else {
		roots.Revocation = packagefmt.ShippedRevocationStatus(roots)
	}
	for _, line := range roots.Revocation.Describe() {
		fmt.Fprintln(stderr, line)
	}

	result, err := packagefmt.VerifyFile(fs.Arg(0), roots)
	if err != nil {
		fmt.Fprintf(stderr, "NOT VERIFIED: %v\n", err)
		var perr *packagefmt.Error
		if *trustDir == "" && errors.As(err, &perr) && perr.Reason == packagefmt.ReasonRevocationStatusUnavailable {
			fmt.Fprintln(stderr, "no -trust-dir was named: only the roots this program ships have their status with it; name the directory holding the status file of a root given by path")
		}
		return 1
	}
	fmt.Fprintf(stdout, "VERIFIED %s\n", result)
	return 0
}
