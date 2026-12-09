//go:build linux && !android

package pluginhost

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

func TestContainLayerArgsFailsClosedOnUnmaskableTarget(t *testing.T) {
	t.Run("symlink_mask_fails_closed", func(t *testing.T) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(base, "kept.link")
		if err := os.Symlink(filepath.Join(base, "target"), kept); err != nil {
			t.Fatal(err)
		}
		_, err = containLayerArgs([]string{base}, nil, "", []nativePath{
			{path: base, source: base, dir: true, read: true},
			{path: kept, source: kept, read: false},
		})
		var le *oswall.LayerError
		if !errors.As(err, &le) || le.Path != kept || le.Mode&fs.ModeSymlink == 0 {
			t.Fatalf("expected *oswall.LayerError for symlink %q, got %v", kept, err)
		}
	})

	t.Run("eacces_mask_fails_closed", func(t *testing.T) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		locked := filepath.Join(base, "locked")
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(locked, "secret.key")
		if err := os.WriteFile(kept, []byte("SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if _, statErr := os.Lstat(kept); !errors.Is(statErr, fs.ErrPermission) {
			if os.Geteuid() == 0 && os.Getenv("AII_REQUIRE_SHELL_WALL") != "1" {
				t.Skip("mode-0000 lookup succeeds as root; EACCES proof runs as ordinary account")
			}
			t.Fatalf("FIXTURE: expected EACCES from os.Lstat(%q), got %v", kept, statErr)
		}
		_, err = containLayerArgs([]string{base}, nil, "", []nativePath{
			{path: base, source: base, dir: true, read: true},
			{path: kept, source: kept, read: false},
		})
		var le *oswall.LayerError
		if !errors.As(err, &le) || !errors.Is(err, fs.ErrPermission) || le.Path != kept {
			t.Fatalf("expected *oswall.LayerError wrapping EACCES for %q, got %v", kept, err)
		}
	})
}
