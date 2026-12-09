package test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEvidenceSeal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the POSIX evidence gate runs on its Unix host")
	}
	script, err := filepath.Abs("evidence-seal.sh")
	if err != nil {
		t.Fatal(err)
	}
	checker, err := exec.LookPath("sha256sum")
	checkArgs := []string{"-c", "SHA256SUMS"}
	if runtime.GOOS == "darwin" || err != nil {
		checker, err = exec.LookPath("shasum")
		if err != nil {
			t.Fatal(err)
		}
		checkArgs = append([]string{"-a", "256"}, checkArgs...)
	}
	write := func(t *testing.T, name, data string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run := func(dir string) ([]byte, error) {
		return exec.Command("sh", script, dir).CombinedOutput()
	}
	t.Run("complete_names_retry_and_digests", func(t *testing.T) {
		d := t.TempDir()
		if err := os.Mkdir(filepath.Join(d, "nested"), 0755); err != nil {
			t.Fatal(err)
		}

		names := []string{"-", "-leading", "SHA256SUMS.tmp", "nested/SHA256SUMS", "space here"}
		var want bytes.Buffer
		for i, name := range names {
			data := fmt.Sprintf("sample %d\n", i)
			write(t, filepath.Join(d, name), data, 0644)
			if name == "-" {
				name = "./-"
			}
			fmt.Fprintf(&want, "%x  %s\n", sha256.Sum256([]byte(data)), name)
		}
		for i := 0; i < 2; i++ {
			out, err := run(d)
			if err != nil || !strings.Contains(string(out), "sealed 5 files") {
				t.Fatalf("seal %d: %v %s", i, err, out)
			}
			if got := read(t, filepath.Join(d, "SHA256SUMS")); !bytes.Equal(got, want.Bytes()) {
				t.Fatalf("wrong file set or digest:\n%s\nwant:\n%s", got, want.Bytes())
			}
			cmd := exec.Command(checker, checkArgs...)
			cmd.Dir = d
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("external verifier: %v: %s", err, b)
			}
		}
	})
	t.Run("native_filename_escaping", func(t *testing.T) {
		d := t.TempDir()
		write(t, filepath.Join(d, "normal"), "control", 0644)
		if b, err := run(d); err != nil {
			t.Fatalf("baseline seal: %v: %s", err, b)
		}
		prior := read(t, filepath.Join(d, "SHA256SUMS"))
		var reference bytes.Buffer
		for _, name := range []string{"back\\slash", "line\nbreak"} {
			write(t, filepath.Join(d, name), name, 0644)
			escaped := strings.NewReplacer("\\", "\\\\", "\n", "\\n").Replace(name)
			fmt.Fprintf(&reference, "\\%x  %s\n", sha256.Sum256([]byte(name)), escaped)
		}
		args := append([]string{}, checkArgs[:len(checkArgs)-2]...)
		probe := exec.Command(checker, append(args, "--strict", "-c", "-")...)
		probe.Dir = d
		probe.Stdin = bytes.NewReader(reference.Bytes())
		working := probe.Run() == nil
		out, err := run(d)
		if !working {
			if err == nil || !bytes.Contains(out, []byte("cannot verify the escaped file names")) || !bytes.Equal(prior, read(t, filepath.Join(d, "SHA256SUMS"))) {
				t.Fatalf("unreadable records require explicit failure and intact prior seal: %v: %s", err, out)
			}
			return
		}
		if err != nil || !bytes.Contains(out, []byte("sealed 3 files")) {
			t.Fatalf("seal: %v: %s", err, out)
		}
		fmt.Fprintf(&reference, "%x  normal\n", sha256.Sum256([]byte("control")))
		if got := read(t, filepath.Join(d, "SHA256SUMS")); !bytes.Equal(got, reference.Bytes()) {
			t.Fatalf("wrong escaped record set: %q", got)
		}
	})
	for _, kind := range []string{"partial_scan", "hash_nonfinal", "publish_error"} {
		t.Run(kind, func(t *testing.T) {
			d, shim := t.TempDir(), t.TempDir()
			for _, name := range []string{"a", "b", "c"} {
				write(t, filepath.Join(d, name), name, 0644)
			}
			prior := filepath.Join(d, "SHA256SUMS")

			if b, err := run(d); err != nil {
				t.Fatalf("initial seal: %v: %s", err, b)
			}
			before := read(t, prior)
			write(t, filepath.Join(d, "d"), "new", 0644)
			diag := "QR13_FIXTURE_" + kind
			switch kind {
			case "partial_scan":
				write(t, filepath.Join(shim, "find"), "#!/bin/sh\nprintf './a\\000'\necho "+diag+" >&2\nexit 7\n", 0755)
			case "hash_nonfinal":
				t.Setenv("QR13_REAL_SUM", checker)
				write(t, filepath.Join(shim, filepath.Base(checker)), "#!/bin/sh\nfor arg do [ \"$arg\" != b ] || { echo "+diag+" >&2; exit 8; }; done\nexec \"$QR13_REAL_SUM\" \"$@\"\n", 0755)
			case "publish_error":

				py, err := exec.LookPath("python3")
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("QR13_PYTHON", py)
				hook := filepath.Join(shim, "inject.py")
				write(t, hook, "import os, sys\ndef deny(event,args):\n    if event == 'os.rename' and os.fsdecode(args[1]) == 'SHA256SUMS':\n        raise PermissionError('"+diag+"')\nsys.addaudithook(deny)\nsys.argv = sys.argv[sys.argv.index('-'):]\nexec(compile(sys.stdin.buffer.read(), '<sealer>', 'exec'))\n", 0644)
				t.Setenv("QR13_HOOK", hook)
				write(t, filepath.Join(shim, "python3"), "#!/bin/sh\nexec \"$QR13_PYTHON\" -I -B \"$QR13_HOOK\" \"$@\"\n", 0755)
				write(t, filepath.Join(shim, "mv"), "#!/bin/sh\necho "+diag+" >&2\nexit 9\n", 0755)
			}
			t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := run(d)
			if err == nil || !bytes.Contains(out, []byte(diag)) || bytes.HasPrefix(out, []byte("sealed ")) || bytes.Contains(out, []byte("\nsealed ")) {
				t.Fatalf("wanted named setup failure without success, got %v: %s", err, out)
			}
			if !bytes.Equal(before, read(t, prior)) {
				t.Fatal("failed replacement changed prior manifest")
			}
			files, err := os.ReadDir(d)
			if err != nil || len(files) != 5 {
				t.Fatalf("unexpected files after refusal: %v, %v", files, err)
			}
		})
	}
	t.Run("directory_cannot_be_manifest", func(t *testing.T) {
		d := t.TempDir()
		p := filepath.Join(d, "SHA256SUMS")
		if err := os.Mkdir(p, 0755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(p, "keep"), "old", 0644)
		write(t, filepath.Join(d, "a"), "a", 0644)
		out, err := run(d)
		if err == nil || !bytes.Contains(out, []byte("SHA256SUMS")) {
			t.Fatalf("wanted publication error, got %v: %s", err, out)
		}
		if files, err := os.ReadDir(p); err != nil || len(files) != 1 || files[0].Name() != "keep" {
			t.Fatalf("prior directory changed: %v %v", files, err)
		}
	})
}

func TestEvidenceSealExactCoverage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX evidence gate")
	}
	script, err := filepath.Abs("evidence-seal.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, name string }{
		{"nested_manifest", "sub/SHA256SUMS"}, {"legacy_temp_retry", "SHA256SUMS.tmp"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, tc.name)), 0755); err != nil {
				t.Fatal(err)
			}
			for _, n := range []string{"first", tc.name} {
				if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0644); err != nil {
					t.Fatal(err)
				}
			}
			out, err := exec.Command("sh", script, dir).CombinedOutput()
			if err != nil {
				t.Fatalf("seal failed: %v: %s", err, out)
			}
			manifest := filepath.Join(dir, "SHA256SUMS")
			st, err := os.Lstat(manifest)
			if err != nil || !st.Mode().IsRegular() {
				t.Fatalf("published manifest must be a regular file: %v %v", st, err)
			}
			b, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			member := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(tc.name)), tc.name)
			if !bytes.Contains(b, []byte(member)) || bytes.Count(b, []byte("\n")) != 2 {
				t.Fatalf("member %q or exact count missing: %q", tc.name, b)
			}
			if got, err := os.ReadFile(filepath.Join(dir, tc.name)); err != nil || string(got) != tc.name {
				t.Fatalf("member %q changed: %q, %v", tc.name, got, err)
			}
		})
	}
}
