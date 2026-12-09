//go:build windows

package continuity

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestN30R8PrefixedSubstAndPlainExtendedDriveOnWindows(t *testing.T) {
	base := t.TempDir()
	substRoot := filepath.Join(base, "x")
	parentData := filepath.Join(substRoot, "parent", "data")
	directData := filepath.Join(substRoot, "data")
	for _, d := range []string{parentData, directData} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	letter := ""
	for l := 'Z'; l >= 'G'; l-- {
		if _, err := os.Stat(string(l) + `:\`); err != nil {
			letter = string(l)
			break
		}
	}
	if letter == "" {
		t.Fatalf("FIXTURE: no free drive letter from G: to Z:; nothing below is a test of N30 r8")
	}
	drive := letter + ":"
	if out, err := exec.Command("subst", drive, substRoot).CombinedOutput(); err != nil {
		t.Fatalf("FIXTURE: subst %s was not made: %v %s", drive, err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("subst", drive, "/D").CombinedOutput(); err != nil {
			t.Errorf("CLEANUP: subst %s /D: %v %s", drive, err, out)
		}
	})

	ownParent, err := firewall.ResolveExisting(parentData)
	if err != nil {
		t.Fatalf("FIXTURE: ResolveExisting(%q): %v", parentData, err)
	}
	ownDirect, err := firewall.ResolveExisting(directData)
	if err != nil {
		t.Fatalf("FIXTURE: ResolveExisting(%q): %v", directData, err)
	}

	for _, tc := range []struct {
		name string
		dir  string
		own  string
	}{
		{"extended_prefix_subst_parent", `\\?\` + drive + `\parent\data`, ownParent},
		{"extended_prefix_subst_direct", `\\?\` + drive + `\data`, ownDirect},
		{"device_prefix_subst_parent", `\\.\` + drive + `\parent\data`, ownParent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, derr := dataDirOwnPath(tc.dir)
			t.Logf("dataDirOwnPath(%q) = %q, %v", tc.dir, got, derr)
			if derr == nil {
				t.Fatalf("PREF_SUBST_WIN_ACCEPTED: %q was accepted as %q (target %q)", tc.dir, got, tc.own)
			}
			var link *redirectedDataDir
			if errors.As(derr, &link) {
				t.Errorf("PREF_SUBST_WIN_S1: %q refused as link/junction instead of drive letter: %v", tc.dir, derr)
			}
			if !errors.Is(derr, ErrDataDirNamedThroughDrive) || !errors.Is(derr, ErrDataDirRedirected) {
				t.Errorf("PREF_SUBST_WIN_CLASS: %q refused as %T: %v", tc.dir, derr, derr)
			}
			if !strings.Contains(derr.Error(), tc.dir) || !strings.Contains(derr.Error(), tc.own) {
				t.Errorf("PREF_SUBST_WIN_WORDS: refusal missing path or own target: %v", derr)
			}
		})
	}

	t.Run("plain_extended_real_drive_is_accepted", func(t *testing.T) {
		prefixedReal := `\\?\` + ownParent
		got, derr := dataDirOwnPath(prefixedReal)
		t.Logf("dataDirOwnPath(%q) = %q, %v", prefixedReal, got, derr)
		if derr != nil || got != prefixedReal {
			t.Fatalf("PLAIN_EXTENDED_REAL_REFUSED: %q gave (%q, %v), want (%q, nil)", prefixedReal, got, derr, prefixedReal)
		}
	})

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"nt_prefix_subst", `\??\` + drive + `\data`},
		{"extended_unc", `\\?\UNC\localhost\c$\data`},
		{"extended_volume_guid", `\\?\Volume{00000000-0000-0000-0000-000000000000}\data`},
		{"device_physical_drive", `\\.\PhysicalDrive0`},
		{"slash_device_pipe", "//./pipe/aii"},
		{"slash_extended_unc", "//?/UNC/localhost/c$/data"},
	} {
		t.Run("fail_closed_"+tc.name, func(t *testing.T) {
			got, derr := dataDirOwnPath(tc.dir)
			t.Logf("dataDirOwnPath(%q) = %q, %v", tc.dir, got, derr)
			if derr == nil {
				t.Fatalf("WIN_DEVICE_FORM_ACCEPTED: %q accepted as %q", tc.dir, got)
			}
			if !errors.Is(derr, ErrDataDirRedirected) || errors.Is(derr, ErrDataDirNamedThroughDrive) {
				t.Errorf("WIN_DEVICE_FORM_CLASS: %q refused as %T: %v", tc.dir, derr, derr)
			}
			if !strings.Contains(derr.Error(), tc.dir) {
				t.Errorf("WIN_DEVICE_FORM_NO_NAME: refusal does not name %q: %v", tc.dir, derr)
			}
		})
	}
}
