//go:build windows

package pluginhost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginworker/wasmgen"
)

// A PACKAGE HELD OPEN ON WINDOWS IS UNREADABLE, NOT INVALID. The fault A5 repaired was seen on Windows: a package's open met a sharing violation and the
// verifier called it ENVELOPE_MALFORMED, a verdict the facility kept. A5's
// own tests stand that refusal in with a made-up error; this is the real
// one. A real signed package is held open with no sharing by this process,
// the way a scanner or a backup tool holds it, and the real verifier is
// asked about it:
// - held, it answers with the operating system's own refusal, an
// *fs.PathError carrying ERROR_SHARING_VIOLATION, which is what the
// facility reads as "could not be read" (pluginfacility.unreadable), and
// never a packagefmt verdict;
// - let go, with nothing about the file changed, it verifies, and is the
// same package (A5's control 1);
// - the same package with one byte changed is a typed verdict, never the
// unreadable kind (control 3).
// Control 2, a serving release standing through the failure, is the
// facility's logic, held by its own test on the error this one shows real.
func TestAPackageHeldOpenOnWindowsIsUnreadableNotInvalid(t *testing.T) {
	s := signer(t)
	spec := brokerPkgSpec("id.example.held", "1.0.0", []string{"plain"}, wasmgen.Responder(), []string{"ring4.kv"})
	if err := s.SignT1(&spec); err != nil {
		t.Fatal(err)
	}
	path := writePkg(t, spec)
	roots := signerRoots(t)
	h := NewRuntime(RuntimeWires{Options: func() *Options { return &Options{Roots: roots} }})
	ctx := context.Background()
	first, err := h.Verify(ctx, path)
	if err != nil {
		t.Fatalf("the package as written: %v", err)
	}

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ, 0 /* no sharing */, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("hold the package: %v", err)
	}
	_, heldErr := h.Verify(ctx, path)
	if err := windows.CloseHandle(held); err != nil {
		t.Fatal(err)
	}
	var pathErr *fs.PathError
	var verdict *packagefmt.Error
	switch {
	case heldErr == nil:
		t.Fatal("a package held open with no sharing verified: the hold did not reach the verifier, and the case shows nothing")
	case errors.As(heldErr, &verdict):
		t.Fatalf("A PACKAGE THAT COULD NOT BE OPENED WAS GIVEN A VERDICT: %v", heldErr)
	case !errors.As(heldErr, &pathErr) || !errors.Is(heldErr, windows.ERROR_SHARING_VIOLATION):
		t.Fatalf("held open, the verifier's answer is not the system's sharing violation as an *fs.PathError: %T %v", heldErr, heldErr)
	}
	t.Logf("held open: %v", heldErr)

	again, err := h.Verify(ctx, path)
	if err != nil {
		t.Fatalf("let go, with nothing changed, the package does not verify: %v", err)
	}
	if again.PackageHash != first.PackageHash || again.ManifestHash != first.ManifestHash {
		t.Fatalf("let go, it is not the same package: %s/%s, was %s/%s", again.PackageHash, again.ManifestHash, first.PackageHash, first.ManifestHash)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)/2] ^= 0xff
	bad := filepath.Join(t.TempDir(), "changed.aiiospkg")
	if err := os.WriteFile(bad, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	_, badErr := h.Verify(ctx, bad)
	if badErr == nil || errors.As(badErr, &pathErr) || !errors.As(badErr, &verdict) {
		t.Fatalf("a package with one byte changed is not a typed verdict: %T %v", badErr, badErr)
	}
	t.Logf("one byte changed: %v", badErr)
}
