package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheDebianPackageDeclaresTheBubblewrapItsWallNeeds(t *testing.T) {
	if _, err := exec.LookPath("dpkg-deb"); err != nil {
		t.Skip("requires dpkg-deb")
	}
	root := t.TempDir()
	deb := filepath.Join(root, "packaging", "deb")
	if err := os.MkdirAll(deb, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(deb, os.DirFS(filepath.Join(repoRoot(t), "packaging", "deb"))); err != nil {
		t.Fatal(err)
	}
	for _, helper := range []string{"third-party-licenses.sh", "vcs-mode.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot(t), "packaging", helper))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "packaging", helper), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	for file, content := range map[string]string{"LICENSE": "license", "THIRD_PARTY_LICENSES": "fixture licenses", "VERSION": "1.2.3\n"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	builder := filepath.Join(root, "fixture-go")
	if err := os.WriteFile(builder, []byte("#!/bin/sh\nwhile [ \"$#\" -gt 1 ]; do\n if [ \"$1\" = -o ]; then echo program > \"$2\"; chmod +x \"$2\"; exit; fi\n shift\ndone\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	cmd := exec.Command("sh", filepath.Join(deb, "build-deb.sh"))
	cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir(), "OUT="+out, "ARCH=amd64", "GO="+builder, "VERSION=1.2.3")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("package: %v: %s", err, b)
	}
	raw, err := exec.Command("dpkg-deb", "--field", filepath.Join(out, "aii-os_1.2.3_amd64.deb"), "Depends").Output()
	if err != nil {
		t.Fatal(err)
	}
	depends := strings.TrimSpace(string(raw))
	found := false
	for _, d := range strings.Split(depends, ",") {
		if strings.TrimSpace(d) == "bubblewrap (>= 0.5.0)" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the built package's Depends is %q; it must name bubblewrap (>= 0.5.0)", depends)
	}
}
