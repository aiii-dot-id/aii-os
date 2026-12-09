package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

// A REFUSED FULL SYNC IS SAID, ONCE FOR EACH OPEN. SQLite
// falls back to a plain fsync when F_FULLFSYNC is refused and returns success,
// so the store asks the drive itself at each writable open. A probe that is
// refused gives exactly one line under the declared detail store.refusal, for
// a new store and for the same store opened again; a probe the drive takes
// says nothing. The probe is a seam: no drive at hand refuses on demand.
func TestARefusedFullSyncIsSaidOnceForEachOpen(t *testing.T) {
	refused := &fullSyncRefused{errors.New("synthetic refusal")}
	prev := fullSyncProbe
	t.Cleanup(func() { fullSyncProbe = prev })
	const said = "the drive refused a full sync of a test file beside the store"
	path := filepath.Join(t.TempDir(), "store.db")
	log := logsink.CaptureForTest(t)

	fullSyncProbe = func(string) error { return refused }
	for i, open := range []string{"a new store", "the same store opened again"} {
		log.Reset()
		s, err := New(path)
		if err != nil {
			t.Fatalf("%s: %v", open, err)
		}
		s.Close()
		if n := strings.Count(log.String(), said); n != 1 {
			t.Fatalf("%s (open %d): the refusal was said %d times, want once:\n%s", open, i+1, n, log.String())
		}
		if !log.Contains("store.refusal") || !log.Contains("synthetic refusal") {
			t.Fatalf("%s: the line is not under store.refusal or does not name the refusal:\n%s", open, log.String())
		}
	}

	fullSyncProbe = func(string) error { return nil }
	log.Reset()
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if log.Contains(said) {
		t.Fatalf("a full sync the drive took was said as refused:\n%s", log.String())
	}
}

// A PROBE THAT COULD NOT BE MADE IS NOT A REFUSAL. When the test file cannot be made, written or removed, the drive
// was never asked, so the store says the answer is not known, under
// store.error, and never that the drive refused.
func TestAProbeThatCouldNotBeMadeIsNotSaidAsARefusal(t *testing.T) {
	prev := fullSyncProbe
	t.Cleanup(func() { fullSyncProbe = prev })
	log := logsink.CaptureForTest(t)
	fullSyncProbe = func(string) error { return errors.New("make the test file: synthetic") }
	s, err := New(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if log.Contains("refused") {
		t.Fatalf("a probe that was never made was said as the drive's refusal:\n%s", log.String())
	}
	if n := strings.Count(log.String(), "could not test whether the drive beside the store takes a full sync"); n != 1 || !log.Contains("store.error") || !log.Contains("synthetic") {
		t.Fatalf("the unmade probe was said %d times, or not under store.error with its cause:\n%s", n, log.String())
	}
}

// THE PROBE IS MADE BESIDE THE FILE THE PATH RESOLVES TO. A store path that is a link to a file in another folder,
// perhaps on another volume, is probed in that file's folder, not the link's.
func TestTheProbeFollowsALinkToTheStoresFile(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "volume", "store.db")
	link := filepath.Join(root, "home", "store.db")
	for _, d := range []string{filepath.Dir(real), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(real, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("this system makes no link here: %v", err)
	}
	got, err := probeDir(link)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Dir(real))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("the probe for a store reached through a link is made in %s, not beside the store's file in %s", got, want)
	}
}
