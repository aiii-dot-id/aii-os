package test

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Use the real packager and archive writer, substituting small program files
// for the three build outputs. Each mask applies only to its own child process.
func TestDebianArchiveModesAreIndependentOfTheCallersUmask(t *testing.T) {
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
	for _, mask := range []string{"0077", "0022"} {
		t.Run(mask, func(t *testing.T) {
			private := t.TempDir()
			if err := os.Chmod(private, 0700); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(private, "out")
			cmd := exec.Command("sh", "-c", "umask \"$1\" && exec sh \"$2\"", "fixture", mask, filepath.Join(deb, "build-deb.sh"))
			cmd.Env = append(os.Environ(), "TMPDIR="+private, "OUT="+out, "ARCH=amd64", "GO="+builder, "VERSION=1.2.3")
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("package: %v: %s", err, b)
			}
			for name, want := range map[string]os.FileMode{private: 0700, out: map[string]os.FileMode{"0077": 0700, "0022": 0755}[mask]} {
				st, err := os.Stat(name)
				if err != nil {
					t.Fatal(err)
				}
				if st.Mode().Perm() != want {
					t.Errorf("%s has mode %o, want %o", name, st.Mode().Perm(), want)
				}
			}
			archive := filepath.Join(out, "aii-os_1.2.3_amd64.deb")
			for _, control := range []bool{false, true} {
				flag := "--fsys-tarfile"
				required := []string{".", "usr", "usr/bin", "usr/bin/aii", "usr/bin/aii-app", "usr/bin/aii-vulkan-probe", "usr/share/icons/hicolor", "usr/share/man/man1/aii.1.gz", "usr/share/doc/aii-os/THIRD_PARTY_LICENSES", "usr/share/doc/aii-os/changelog.gz", "etc/apparmor.d/aii-os"}
				if control {
					flag = "--ctrl-tarfile"
					required = []string{".", "control", "conffiles", "postinst", "prerm", "postrm"}
				}
				raw, err := exec.Command("dpkg-deb", flag, archive).Output()
				if err != nil {
					t.Fatal(err)
				}
				tr := tar.NewReader(bytes.NewReader(raw))
				seen := map[string]bool{}
				for {
					h, err := tr.Next()
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					name := path.Clean(h.Name)
					seen[name] = true
					if control && name == "conffiles" {
						if h.Typeflag != tar.TypeReg {
							t.Fatalf("conffiles has archive type %d, want regular file", h.Typeflag)
						}
						body, err := io.ReadAll(tr)
						if err != nil {
							t.Fatal(err)
						}
						if !slices.Contains(strings.Split(string(body), "\n"), "/etc/apparmor.d/aii-os") {
							t.Fatalf("conffiles lacks the exact /etc/apparmor.d/aii-os declaration: %q", body)
						}
					}
					want := int64(0644)
					switch {
					case h.Typeflag == tar.TypeDir, strings.HasPrefix(name, "usr/bin/"), control && (name == "postinst" || name == "prerm" || name == "postrm"):
						want = 0755
					case h.Typeflag != tar.TypeReg:
						t.Fatalf("unexpected tar member type %d: %s", h.Typeflag, name)
					}
					if h.Mode&07777 != want {
						t.Errorf("%s %s mode %04o, want %04o", flag, name, h.Mode, want)
					}
					t.Logf("%s %04o %s", flag, h.Mode, name)
				}
				for _, name := range required {
					if !seen[name] {
						t.Errorf("%s lacks %s", flag, name)
					}
				}
			}
		})
	}
}
