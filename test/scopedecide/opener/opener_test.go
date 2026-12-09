//go:build unix

package opener

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func digestOf(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadGivesTheBytesOnlyAsWanted(t *testing.T) {
	dir := t.TempDir()
	body := "=== RUN   TestA\nok  \tfixture/a\t0.1s\n"
	p := write(t, dir, "a b.log", body)
	f, err := Read(p, Digest(digestOf([]byte(body))))
	if err != nil || string(f.Bytes()) != body {
		t.Fatalf("Read by its digest: %q, %v", f.Bytes(), err)
	}
	other := digestOf([]byte("other"))
	if _, err := Read(p, Digest(other)); err == nil || !strings.Contains(err.Error(), p) ||
		!strings.Contains(err.Error(), digestOf([]byte(body))) || !strings.Contains(err.Error(), other) {
		t.Fatalf("a digest mismatch: %v, want both digests and the path named", err)
	}
	if _, err := Read(filepath.Join(dir, "gone"), Digest(other)); err == nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file that is gone: %v, want fs.ErrNotExist", err)
	}
	if _, err := Read(dir, Tree()); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("a folder: %v", err)
	}
	if f, err := Read(p, Tree()); err != nil || string(f.Bytes()) != body {
		t.Fatalf("a limit want: %q, %v", f.Bytes(), err)
	}
	if _, err := Read(p, nil); err == nil || !strings.Contains(err.Error(), "no want") {
		t.Fatalf("a nil want: %v", err)
	}
	if _, err := Read(p, Digest("ABC")); err == nil || !strings.Contains(err.Error(), "64 lowercase hex") {
		t.Fatalf("a malformed digest: %v", err)
	}
}

func TestReadRefusesALinkInTheLastName(t *testing.T) {
	dir := t.TempDir()
	body := "x\n"
	p := write(t, dir, "real", body)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(p, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, err := Read(link, Digest(digestOf([]byte(body)))); err == nil {
		t.Fatal("a link to a good file was read")
	}
}

func TestRecordHoldsAJobRecordToItsGrammar(t *testing.T) {
	dir := t.TempDir()
	sum := digestOf([]byte("log"))
	for _, good := range []string{"0 " + sum + "\n", "255 " + sum + "\n", "1 " + sum + "\n"} {
		p := write(t, dir, "good", good)
		if f, err := Read(p, Record(JobRecord)); err != nil || string(f.Bytes()) != good {
			t.Fatalf("the record %q: %v", good, err)
		}
	}
	for name, bad := range map[string]string{
		"an exit that is not a number": "x " + sum + "\n",
		"an exit past 255":             "256 " + sum + "\n",
		"a leading zero":               "01 " + sum + "\n",
		"a sign":                       "-1 " + sum + "\n",
		"a short digest":               "0 abc\n",
		"no newline":                   "0 " + sum,
		"a second line":                "0 " + sum + "\nmore\n",
		"a third field":                "0 " + sum + " x\n",
		"an empty file":                "",
		"too long":                     strings.Repeat("0", 70) + "\n",
	} {
		p := write(t, dir, "bad", bad)
		_, err := Read(p, Record(JobRecord))
		if err == nil {
			t.Errorf("a record with %s was read", name)
			continue
		}
		if bad != "" && len(bad) > 3 && strings.Contains(err.Error(), strings.TrimSuffix(bad, "\n")) {
			t.Errorf("the refusal of a record with %s echoes its bytes: %v", name, err)
		}
	}
	if _, err := Read(write(t, dir, "long", strings.Repeat("9", 4096)), Record(JobRecord)); err == nil || !strings.Contains(err.Error(), "4096 bytes, longer than the 69") {
		t.Fatalf("a long record: %v, want it refused by its length", err)
	}
}

func TestReadRefusesAFileThatChangedWhileItWasRead(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "log", "first\n")
	testHookAfterRead = func(path string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err == nil {
			f.WriteString("more\n")
			f.Close()
		}
	}
	defer func() { testHookAfterRead = nil }()
	if _, err := Read(p, Tree()); err == nil || !strings.Contains(err.Error(), "size changed") {
		t.Fatalf("a file that grew after its bytes were read: %v", err)
	}
}

func TestSameTellsOneFileFromTwoOfTheSameBytes(t *testing.T) {
	dir := t.TempDir()
	a, b := write(t, dir, "a", "same\n"), write(t, dir, "b", "same\n")
	fa1, err1 := Read(a, Tree())
	fa2, err2 := Read(a, Tree())
	fb, err3 := Read(b, Tree())
	if err1 != nil || err2 != nil || err3 != nil {
		t.Fatal(err1, err2, err3)
	}
	if !Same(fa1, fa2) || Same(fa1, fb) || Same(File{}, File{}) {
		t.Fatalf("Same: one file twice %v, two files %v, nothing %v", Same(fa1, fa2), Same(fa1, fb), Same(File{}, File{}))
	}
}

func TestAWantFromOutsideThePackageDoesNotCompile(t *testing.T) {
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		var err error
		if goBin, err = exec.LookPath("go"); err != nil {
			t.Skip("no go")
		}
	}
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	build := func(t *testing.T, src string) (string, error) {
		dir := t.TempDir()
		planted := filepath.Join(dir, "planted.go")
		if err := os.WriteFile(planted, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		overlay := filepath.Join(dir, "overlay.json")
		target := filepath.Join(here, "plantedwant", "planted.go")
		raw := fmt.Sprintf(`{"Replace":{%q:%q}}`, target, planted)
		if err := os.WriteFile(overlay, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(goBin, "build", "-overlay", overlay, "./plantedwant")
		cmd.Dir = here
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	const head = "package plantedwant\n\nimport \"github.com/aiii-dot-id/aii-os/test/scopedecide/opener\"\n\n"
	if out, err := build(t, head+"var _ = func() { _, _ = opener.Read(\"x\", opener.Tree()) }\n"); err != nil {
		t.Fatalf("the overlay of a package using this package's Want does not build: %v\n%s", err, out)
	}

	notAWant := func(out string) bool { return strings.Contains(out, "mine does not implement opener.Want") }
	out, err := build(t, head+"type mine struct{}\n\nfunc (mine) want() {}\n\nvar _ = func() { _, _ = opener.Read(\"x\", mine{}) }\n")
	if err == nil || !notAWant(out) {
		t.Fatalf("a Want written outside the package built, or failed for another reason (%v):\n%s", err, out)
	}
	out, err = build(t, head+"type mine struct{}\n\nvar _ = undefinedInThePlantedPackage\n\nvar _ = func() { _, _ = opener.Read(\"x\", opener.Tree()) }\n")
	if err == nil || notAWant(out) {
		t.Fatalf("an unrelated build error in the planted package: %v, and the check took it for the refusal:\n%s", err, out)
	}
}

func TestReadRefusesAFileOverItsSizeBoundBeforeAllocating(t *testing.T) {
	if err := sizeAllowed(MaxBytes, -1); err != nil {
		t.Fatalf("a file of exactly MaxBytes: %v", err)
	}
	if err := sizeAllowed(MaxBytes+1, -1); err == nil {
		t.Fatal("a file of MaxBytes+1 was allowed")
	}
	if err := sizeAllowed(69, 69); err != nil || sizeAllowed(70, 69) == nil {
		t.Fatal("a record's bound is not its grammar's length")
	}
	p := filepath.Join(t.TempDir(), "big.log")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxBytes + 1); err != nil {
		f.Close()
		t.Skipf("no sparse file here: %v", err)
	}
	f.Close()
	if _, err := Read(p, Tree()); err == nil || !strings.Contains(err.Error(), "more than the") {
		t.Fatalf("a file over the bound: %v", err)
	}
}
