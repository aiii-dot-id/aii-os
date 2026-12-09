//go:build !windows

package continuity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestN30R9UnixSlashDotSpellingNormalizes(t *testing.T) {
	t.Run("real_temp_dir_accepted", func(t *testing.T) {
		realDir := t.TempDir()
		spelled := "//." + realDir
		got, err := dataDirOwnPath(spelled)
		if err != nil {
			t.Fatalf("UNIX_SLASHDOT_REFUSED: dataDirOwnPath(%q) returned error: %v", spelled, err)
		}
		want := filepath.Clean(realDir)
		if got != want {
			t.Fatalf("UNIX_SLASHDOT_PATH: dataDirOwnPath(%q) = %q, want %q", spelled, got, want)
		}
	})

	t.Run("symlink_data_dir_refused_as_ordinary_s1", func(t *testing.T) {
		base := t.TempDir()
		realDir := filepath.Join(base, "real")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(base, "link")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		spelled := "//." + linkDir
		got, err := dataDirOwnPath(spelled)
		if err == nil {
			t.Fatalf("UNIX_SLASHDOT_SYMLINK_ACCEPTED: dataDirOwnPath(%q) accepted as %q", spelled, got)
		}
		var link *redirectedDataDir
		if !errors.As(err, &link) {
			t.Errorf("UNIX_SLASHDOT_SYMLINK_CLASS: dataDirOwnPath(%q) refused as %T, want S1 *redirectedDataDir: %v", spelled, err, err)
		}
		if errors.Is(err, ErrDataDirNamedThroughDrive) {
			t.Errorf("UNIX_SLASHDOT_SYMLINK_DRIVE: %q must not answer ErrDataDirNamedThroughDrive: %v", spelled, err)
		}
		wantPath := filepath.Clean(linkDir)
		if !strings.Contains(err.Error(), wantPath) {
			t.Errorf("UNIX_SLASHDOT_SYMLINK_NAME: refusal does not name normalized %q: %v", wantPath, err)
		}
	})

	t.Run("ancestor_symlink_below_slash_dot_accepted", func(t *testing.T) {
		base := t.TempDir()
		realParent := filepath.Join(base, "real-parent")
		realData := filepath.Join(realParent, "data")
		if err := os.MkdirAll(realData, 0o700); err != nil {
			t.Fatal(err)
		}
		linkParent := filepath.Join(base, "link-parent")
		if err := os.Symlink(realParent, linkParent); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(linkParent, "data")
		spelled := "//." + want
		got, err := dataDirOwnPath(spelled)
		if err != nil {
			t.Fatalf("UNIX_SLASHDOT_ANCESTOR_REFUSED: dataDirOwnPath(%q) returned error: %v", spelled, err)
		}
		if got != filepath.Clean(want) {
			t.Fatalf("UNIX_SLASHDOT_ANCESTOR_PATH: dataDirOwnPath(%q) = %q, want %q", spelled, got, filepath.Clean(want))
		}
	})

	t.Run("missing_slash_dot_pipe_fails_not_exist_not_redirected", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "pipe", "aii")
		spelled := "//." + missing
		got, err := dataDirOwnPath(spelled)
		if err == nil {
			t.Fatalf("UNIX_SLASHDOT_MISSING_ACCEPTED: dataDirOwnPath(%q) accepted as %q", spelled, got)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("UNIX_SLASHDOT_MISSING_ERR: dataDirOwnPath(%q) returned %v, want os.ErrNotExist", spelled, err)
		}
		if errors.Is(err, ErrDataDirRedirected) {
			t.Errorf("UNIX_SLASHDOT_MISSING_REDIRECTED: dataDirOwnPath(%q) must not answer ErrDataDirRedirected: %v", spelled, err)
		}
	})

	t.Run("literal_slash_dot_pipe_judged_by_ordinary_rules", func(t *testing.T) {
		_, err := dataDirOwnPath("//./pipe/aii")
		if err != nil {
			var link *redirectedDataDir
			if errors.Is(err, ErrDataDirRedirected) && !errors.As(err, &link) {
				t.Fatalf("UNIX_SLASHDOT_PIPE_DEVICE_REFUSED: dataDirOwnPath(%q) returned non-S1 redirected refusal %T: %v", "//./pipe/aii", err, err)
			}
		}
	})
}
