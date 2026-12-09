package tools

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestIsRecordedAccountHome(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "alice")
	sub := filepath.Join(home, "identity-0")
	other := filepath.Join(base, "other")
	for _, d := range []string{home, sub, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	restore := AccountHomeDirForTest(func() (string, error) { return home, nil })
	defer restore()

	if !IsRecordedAccountHome(home) {
		t.Fatalf("expected recorded account home %q to match", home)
	}
	if IsRecordedAccountHome(sub) {
		t.Fatalf("subdirectory %q must NOT match recorded account home", sub)
	}
	if IsRecordedAccountHome(other) {
		t.Fatalf("unrelated directory %q must NOT match recorded account home", other)
	}
	if IsRecordedAccountHome("") {
		t.Fatalf("empty dir must return false")
	}

	if runtime.GOOS != "windows" {
		link := filepath.Join(base, "home-link")
		if err := os.Symlink(home, link); err != nil {
			t.Fatal(err)
		}
		if !IsRecordedAccountHome(link) {
			t.Fatalf("symlink %q pointing to account home must match via os.SameFile", link)
		}
	}

	restoreErr := AccountHomeDirForTest(func() (string, error) { return "", errors.New("unavailable") })
	defer restoreErr()
	if IsRecordedAccountHome(home) {
		t.Fatalf("lookup error must return false")
	}

	restoreRel := AccountHomeDirForTest(func() (string, error) { return "relative/home", nil })
	defer restoreRel()
	if IsRecordedAccountHome(home) {
		t.Fatalf("relative recorded home must return false")
	}
}
