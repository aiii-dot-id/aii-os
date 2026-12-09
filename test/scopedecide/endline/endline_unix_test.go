//go:build unix

package endline

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadRefHoldsAListToItsRef(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a@b list")
	sum, err := WriteFile(p, run, pkgA, "stay", []string{"TestX", "TestY"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != sum {
		t.Fatalf("WriteFile gave %s, not the digest of the bytes it wrote (%v)", sum, err)
	}
	ref := Ref(p, sum)
	if got, f, err := ReadRef(ref, run, pkgA, "stay"); err != nil || !slices.Equal(got, []string{"TestX", "TestY"}) || string(f.Bytes()) != string(raw) {
		t.Fatalf("ReadRef of %s: %v %v", ref, got, err)
	}
	for _, c := range []struct{ ref, pkg, role, says string }{
		{"", pkgA, "stay", "the ref is empty"},
		{filepath.Join(dir, "no at"), pkgA, "stay", "is not a ref"},
		{p, pkgA, "stay", "64 lowercase hex"},
		{"@" + sum, pkgA, "stay", "names no path"},
		{p + "@" + strings.ToUpper(sum), pkgA, "stay", "64 lowercase hex"},
		{p + "@" + sum[:63], pkgA, "stay", "64 lowercase hex"},
		{"a\nb@" + sum, pkgA, "stay", "line break"},
		{ref, pkgB, "stay", "names package ./internal/app"},
		{ref, pkgA, "browser", "names role stay"},
	} {
		if _, _, err := ReadRef(c.ref, run, c.pkg, c.role); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("ReadRef(%q, %s, %s): %v, want a refusal saying %q", c.ref, c.pkg, c.role, err, c.says)
		}
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFile(p, run, pkgA, "stay", []string{"TestX", "TestZ"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadRef(ref, run, pkgA, "stay"); err == nil || !strings.Contains(err.Error(), "its digest is") {
		t.Fatalf("a list resealed after its ref was made: %v", err)
	}
}

func TestAManifestHoldsItsListsByEntry(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "0.tests"), filepath.Join(dir, "0.regex")
	sa, err := WriteFile(a, run, pkgA, "shard-0.tests", []string{"TestX"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("^(TestX)$\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refs := []string{Ref(a, sa), Ref(b, fmt.Sprintf("%x", sha256.Sum256([]byte("^(TestX)$\n"))))}
	m, err := WriteManifest(filepath.Join(dir, "manifest"), run, pkgA, "plan", refs)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ReadManifest(m, run, pkgA, "plan"); err != nil || !slices.Equal(got, refs) {
		t.Fatalf("ReadManifest: %v %v, want %v", got, err, refs)
	}
	if _, err := WriteManifest(filepath.Join(dir, "bad"), run, pkgA, "plan", []string{a}); err == nil {
		t.Fatal("a manifest was written naming a path with no digest")
	}
	bad, err := WriteFile(filepath.Join(dir, "plain"), run, pkgA, "plan", []string{"not-an-entry"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifest(Ref(filepath.Join(dir, "plain"), bad), run, pkgA, "plan"); err == nil || !strings.Contains(err.Error(), "is not a digest and a path") {
		t.Fatalf("a manifest whose entry is no digest: %v", err)
	}
}
