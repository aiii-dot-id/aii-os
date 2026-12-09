package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_REPLACE_REF_BASE":
			continue
		}
		filtered = append(filtered, kv)
	}
	cmd.Env = filtered
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func makeCLIRepoAt(t *testing.T, dir string, files map[string][]byte) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-b", "main")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.invalid")
	gitIn(t, dir, "config", "commit.gpgsign", "false")
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-m", "init")
	return dir, gitIn(t, dir, "rev-parse", "HEAD")
}

func makeCLIRepo(t *testing.T, files map[string][]byte) (string, string) {
	t.Helper()
	return makeCLIRepoAt(t, t.TempDir(), files)
}

func TestCLIContractAndFailClosedFlags(t *testing.T) {
	hostPriv, hostPrivSHA := makeCLIRepo(t, map[string][]byte{
		"README.md":   []byte("clean\n"),
		"docs/pub.md": []byte("Zorvath\n"),
	})
	hostPub, hostPubSHA := makeCLIRepo(t, map[string][]byte{
		"README.md":   []byte("clean\n"),
		"docs/pub.md": []byte("Zorvath\n"),
	})
	sdkPriv, sdkPrivSHA := makeCLIRepo(t, map[string][]byte{
		"README.md":   []byte("clean\n"),
		"docs/pub.md": []byte("Zorvath\n"),
	})
	binDir, binSHA := makeCLIRepo(t, map[string][]byte{
		"blob.bin": {0x00, 0x01, 0x02},
	})

	termsFile := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(termsFile, []byte("word:Zorvath\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestData, err := json.MarshalIndent(map[string]map[string]string{
		"host": {"kind": "host", "repo": hostPriv, "public_repo": hostPub},
		"sdk":  {"kind": "sdk", "repo": sdkPriv, "public_repo": binDir},
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	manifestData = append(manifestData, '\n')

	toolsRepo, toolsSHA := makeCLIRepoAt(t, filepath.Join(t.TempDir(), "aii-release-tools"), map[string][]byte{
		"sources.json":  manifestData,
		"cut/script.sh": []byte("#!/bin/sh\necho ok\n"),
	})
	impostorTools, impostorToolsSHA := makeCLIRepoAt(t, filepath.Join(t.TempDir(), "aii-release-tools"), map[string][]byte{
		"sources.json":  []byte(`{"host":{"kind":"host","repo":"` + hostPriv + `"}}` + "\n"),
		"cut/script.sh": []byte("#!/bin/sh\necho ok\n"),
	})
	manifestFile := filepath.Join(toolsRepo, "sources.json")

	var out, errBuf bytes.Buffer
	rc := run([]string{"-repo", sdkPriv, "-commit", sdkPrivSHA, "-role", "sdk", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}, &out, &errBuf)
	if rc == 0 {
		t.Fatalf("expected non-zero exit on docs/pub.md finding, got 0:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "docs/pub.md:1 contains private term #1 (word)") {
		t.Fatalf("missing sanitized finding:\n%s", out.String())
	}
	if strings.Contains(out.String()+errBuf.String(), "Zorvath") {
		t.Fatalf("CLI output leaked private term:\nstdout=%s\nstderr=%s", out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	rc = run([]string{"-repo", hostPriv, "-commit", hostPrivSHA, "-role", "host", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "host", "-min-files", "1"}, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "verdict=PASS") || !strings.Contains(out.String(), "repo_id=host:private") {
		t.Fatalf("expected host:private PASS, rc=%d\nstdout=%s\nstderr=%s", rc, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	rc = run([]string{"-repo", toolsRepo, "-commit", toolsSHA, "-role", "tools", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "verdict=PASS") || !strings.Contains(out.String(), "repo_id=tools:private") {
		t.Fatalf("expected tools:private PASS, rc=%d\nstdout=%s\nstderr=%s", rc, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	rc = run([]string{"-repo", impostorTools, "-commit", impostorToolsSHA, "-role", "tools", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}, &out, &errBuf)
	if rc == 0 {
		t.Fatal("impostor tools repo with mismatched sources.json succeeded, want fail-closed exit")
	}

	out.Reset()
	errBuf.Reset()
	rc = run([]string{"-repo", hostPub, "-commit", hostPubSHA, "-role", "host", "-side", "public", "-manifest", manifestFile, "-terms", termsFile, "-profile", "host", "-min-files", "1"}, &out, &errBuf)
	if rc == 0 {
		t.Fatal("host:public accepted -profile host, want fail-closed exit")
	}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"swapped_role", []string{"-repo", sdkPriv, "-commit", sdkPrivSHA, "-role", "host", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "host", "-min-files", "1"}},
		{"swapped_side", []string{"-repo", hostPub, "-commit", hostPubSHA, "-role", "host", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}},
		{"tools_public_side", []string{"-repo", toolsRepo, "-commit", toolsSHA, "-role", "tools", "-side", "public", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}},
		{"unregistered_role", []string{"-repo", sdkPriv, "-commit", sdkPrivSHA, "-role", "unknown-role", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}},
		{"missing_side", []string{"-repo", sdkPriv, "-commit", sdkPrivSHA, "-role", "sdk", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}},
	} {
		out.Reset()
		errBuf.Reset()
		if rc := run(tc.args, &out, &errBuf); rc == 0 {
			t.Fatalf("%s succeeded, want fail-closed exit", tc.name)
		}
	}

	for _, badMin := range []string{"0", "-1"} {
		out.Reset()
		errBuf.Reset()
		rc = run([]string{"-repo", sdkPriv, "-commit", sdkPrivSHA, "-role", "sdk", "-side", "private", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public", "-min-files", badMin}, &out, &errBuf)
		if rc == 0 {
			t.Fatalf("-min-files=%s succeeded, want fail-closed exit", badMin)
		}
	}

	out.Reset()
	errBuf.Reset()
	rc = run([]string{"-repo", sdkPriv, "-commit", sdkPrivSHA, "-role", "sdk", "-side", "private", "-manifest", manifestFile, "-terms", filepath.Join(t.TempDir(), "nope.txt"), "-profile", "public"}, &out, &errBuf)
	if rc == 0 {
		t.Fatal("missing terms file succeeded, want fail-closed exit")
	}

	for _, extra := range [][]string{nil, {"-min-files", "0"}} {
		args := append([]string{"-repo", binDir, "-commit", binSHA, "-role", "sdk", "-side", "public", "-manifest", manifestFile, "-terms", termsFile, "-profile", "public"}, extra...)
		out.Reset()
		errBuf.Reset()
		if rc := run(args, &out, &errBuf); rc == 0 {
			t.Fatalf("binary-only CLI (%v) succeeded, want non-zero", extra)
		}
	}
}
