package continuity

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func assertDriveLetterRefusal(t *testing.T, dir string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("PREF_SUBST_ACCEPTED: %q was accepted", dir)
	}
	var link *redirectedDataDir
	if errors.As(err, &link) {
		t.Errorf("PREF_SUBST_S1_REMEDY: %q was refused as link/junction instead of drive letter: %v", dir, err)
	}
	if !errors.Is(err, ErrDataDirNamedThroughDrive) || !errors.Is(err, ErrDataDirRedirected) {
		t.Errorf("PREF_SUBST_WRONG_CLASS: %q refused as %T (want ErrDataDirNamedThroughDrive + ErrDataDirRedirected): %v", dir, err, err)
	}
	if !strings.Contains(err.Error(), dir) {
		t.Errorf("PREF_SUBST_NO_NAME: refusal does not name %q: %v", dir, err)
	}
}

func TestN30PrefixedSubstDriveControl(t *testing.T) {
	t.Run("positive_control_ordinary_subst_drive_refused_in_drive_class", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dir     string
			answers map[string]string
		}{
			{"backslash_ordinary_subst", `Z:\parent\data`, map[string]string{
				`Z:\parent\data`: `C:\base\parent\data`, `Z:\parent`: `C:\base\parent`, `Z:\`: `C:\base`,
			}},
			{"slash_ordinary_subst", `Z:/parent/data`, map[string]string{
				`Z:/parent/data`: `C:/base/parent/data`, `Z:/parent`: `C:/base/parent`, `Z:/`: `C:/base`,
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Settings{PrivateDataDir: tc.dir}.ownPathWith(n30r4Resolver(tc.answers))
				assertDriveLetterRefusal(t, tc.dir, err)
			})
		}
	})

	t.Run("prefixed_subst_forward_slash_seam_refused_in_drive_class", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dir     string
			answers map[string]string
		}{
			{"extended_prefix_under_parent", `\\?\Z:/parent/data`, map[string]string{
				`\\?\Z:/parent/data`: `C:/base/parent/data`, `\\?\Z:/parent`: `C:/base/parent`, `Z:/`: `C:/base`,
			}},
			{"extended_prefix_direct_root", `\\?\Z:/data`, map[string]string{
				`\\?\Z:/data`: `C:/base/data`, `\\?\Z:`: `C:/base`, `\\?\Z:/`: `C:/base`, `Z:/`: `C:/base`,
			}},
			{"device_prefix_under_parent", `\\.\Z:/parent/data`, map[string]string{
				`\\.\Z:/parent/data`: `C:/base/parent/data`, `\\.\Z:/parent`: `C:/base/parent`, `Z:/`: `C:/base`,
			}},
			{"slash_extended_prefix_under_parent", `//?/Z:/parent/data`, map[string]string{
				`//?/Z:/parent/data`: `C:/base/parent/data`, `//?/Z:/parent`: `C:/base/parent`, `Z:/`: `C:/base`,
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Logf("goos=%s filepath.Dir=%q filepath.Base=%q", runtime.GOOS, filepath.Dir(tc.dir), filepath.Base(tc.dir))
				_, err := Settings{PrivateDataDir: tc.dir}.ownPathWith(n30r4Resolver(tc.answers))
				assertDriveLetterRefusal(t, tc.dir, err)
			})
		}
	})

	t.Run("prefixed_subst_literal_backslash_seam_refused_in_drive_class", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dir     string
			answers map[string]string
		}{
			{"extended_prefix_backslash_parent", `\\?\Z:\parent\data`, map[string]string{
				`\\?\Z:\parent\data`: `C:\base\parent\data`, `\\?\Z:\parent`: `C:\base\parent`, `Z:\`: `C:\base`,
			}},
			{"extended_prefix_backslash_direct_root", `\\?\Z:\data`, map[string]string{
				`\\?\Z:\data`: `C:\base\data`, `\\?\Z:\`: `C:\base`, `Z:\`: `C:\base`,
			}},
			{"device_prefix_backslash_parent", `\\.\Z:\parent\data`, map[string]string{
				`\\.\Z:\parent\data`: `C:\base\parent\data`, `\\.\Z:\parent`: `C:\base\parent`, `Z:\`: `C:\base`,
			}},
			{"extended_prefix_backslash_drive_root", `\\?\Z:\`, map[string]string{
				`\\?\Z:\`: `C:\base`, `Z:\`: `C:\base`,
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Logf("goos=%s filepath.Dir=%q filepath.Base=%q", runtime.GOOS, filepath.Dir(tc.dir), filepath.Base(tc.dir))
				_, err := Settings{PrivateDataDir: tc.dir}.ownPathWith(n30r4Resolver(tc.answers))
				assertDriveLetterRefusal(t, tc.dir, err)
			})
		}
	})

	t.Run("link_under_prefixed_subst_is_still_s1", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			dir     string
			answers map[string]string
		}{
			{"slash_link_under_subst", `\\?\Z:/link/data`, map[string]string{
				`\\?\Z:/link/data`: `C:/other/data`, `\\?\Z:/link`: `C:/other`, `Z:/`: `C:/base`,
			}},
			{"backslash_link_under_subst", `\\?\Z:\link\data`, map[string]string{
				`\\?\Z:\link\data`: `C:\other\data`, `\\?\Z:\link`: `C:\other`, `Z:\`: `C:\base`,
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				own, err := Settings{PrivateDataDir: tc.dir}.ownPathWith(n30r4Resolver(tc.answers))
				if err == nil {
					t.Fatalf("LINK_UNDER_PREF_SUBST_ACCEPTED: %q accepted as %q", tc.dir, own)
				}
				var link *redirectedDataDir
				if !errors.As(err, &link) || errors.Is(err, ErrDataDirNamedThroughDrive) {
					t.Errorf("link under prefixed subst must stay S1 redirectedDataDir, got %T: %v", err, err)
				}
			})
		}
	})
}

func TestN30R8PlainExtendedDrivePathIsAccepted(t *testing.T) {
	t.Run("slash_plain_extended_drive_green_on_parent_and_fix", func(t *testing.T) {
		dir := `\\?\C:/parent/data`
		own, err := Settings{PrivateDataDir: dir}.ownPathWith(n30r4Resolver(map[string]string{
			`\\?\C:/parent/data`: `C:/parent/data`,
			`\\?\C:/parent`:      `C:/parent`,
			`C:/`:                `C:/`,
		}))
		if err != nil || own != dir {
			t.Fatalf("plain %q was not accepted: own=%q err=%v", dir, own, err)
		}
	})

	t.Run("backslash_plain_extended_drive_accepted", func(t *testing.T) {
		dir := `\\?\C:\parent\data`
		own, err := Settings{PrivateDataDir: dir}.ownPathWith(n30r4Resolver(map[string]string{
			`\\?\C:\parent\data`: `C:\parent\data`,
			`\\?\C:\parent`:      `C:\parent`,
			`C:\`:                `C:\`,
		}))
		if err != nil || own != dir {
			t.Fatalf("plain %q was not accepted: own=%q err=%v", dir, own, err)
		}
	})

	t.Run("plain_extended_drive_below_linked_ancestor_accepted", func(t *testing.T) {
		dir := filepath.FromSlash(`\\?\C:/above-link/data`)
		own, err := Settings{PrivateDataDir: dir}.ownPathWith(n30r4Resolver(map[string]string{
			dir:                                     filepath.FromSlash(`C:/real/data`),
			filepath.FromSlash(`\\?\C:/above-link`): filepath.FromSlash(`C:/real`),
			filepath.FromSlash(`C:/`):               filepath.FromSlash(`C:/`),
		}))
		if err != nil || own != dir {
			t.Fatalf("ancestor-linked %q was not accepted: own=%q err=%v", dir, own, err)
		}
	})

	t.Run("control_link_at_extended_drive_data_folder_refused_as_s1", func(t *testing.T) {
		dir := filepath.FromSlash(`\\?\C:/home/data-link`)
		ancestor := filepath.FromSlash(`\\?\C:/home`)
		base := n30r4Resolver(map[string]string{
			dir:                       filepath.FromSlash(`C:/elsewhere/data`),
			ancestor:                  filepath.FromSlash(`C:/home`),
			filepath.FromSlash(`C:/`): filepath.FromSlash(`C:/`),
		})
		askedAncestor := false
		var missed []string
		resolve := func(name string) (string, error) {
			if name == ancestor {
				askedAncestor = true
			}
			at, err := base(name)
			if err != nil {
				missed = append(missed, name)
			}
			return at, err
		}
		own, err := Settings{PrivateDataDir: dir}.ownPathWith(resolve)
		if len(missed) > 0 {
			t.Fatalf("stub resolver missed lookup(s) %q; refusal did not decide from resolved ancestor", missed)
		}
		if !askedAncestor {
			t.Fatalf("stub resolver was never asked for ancestor %q", ancestor)
		}
		if err == nil {
			t.Fatalf("link at data folder %q was accepted as %q", dir, own)
		}
		var link *redirectedDataDir
		if !errors.As(err, &link) {
			t.Errorf("link at data folder %q refused as %T, want S1 *redirectedDataDir: %v", dir, err, err)
		}
	})
}

func TestN30R8NonDriveDeviceFormsFailClosed(t *testing.T) {
	const prefix = "no private snapshot workspace: "
	cases := []struct {
		name string
		dir  string
	}{
		{"nt_prefix_subst", `\??\Z:\parent\data`},
		{"nt_prefix_plain_drive", `\??\C:\parent\data`},
		{"nt_prefix_bare", `\??\data`},
		{"extended_unc", `\\?\UNC\server\share\data`},
		{"extended_unc_lower", `\\?\unc\server\share\data`},
		{"extended_volume_guid", `\\?\Volume{12345678-1234-1234-1234-1234567890ab}\data`},
		{"device_physical_drive", `\\.\PhysicalDrive0`},
		{"device_named_pipe", `\\.\pipe\aii`},
		{"device_plain_name", `\\.\data`},
		{"extended_missing_sep", `\\?\Z:`},
		{"extended_drive_relative", `\\?\Z:data`},
		{"extended_non_letter_drive", `\\?\1:\data`},
		{"extended_globalroot", `\\?\GLOBALROOT\Device\HarddiskVolume1\data`},
		{"slash_extended_unc", `//?/UNC/server/share/data`},
		{"slash_device_pipe", `//./pipe/aii`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0

			resolve := func(p string) (string, error) {
				calls++
				return p, nil
			}
			own, err := Settings{PrivateDataDir: tc.dir}.ownPathWith(resolve)
			if err == nil {
				t.Fatalf("DEVICE_FORM_ACCEPTED: %q was accepted as %q (resolver calls=%d)", tc.dir, own, calls)
			}
			if calls != 0 {
				t.Errorf("DEVICE_FORM_RESOLVED: %q invoked resolver %d time(s), want 0", tc.dir, calls)
			}
			if !errors.Is(err, ErrDataDirRedirected) {
				t.Errorf("DEVICE_FORM_NO_SENTINEL: %q refusal does not answer ErrDataDirRedirected: %v", tc.dir, err)
			}
			if errors.Is(err, ErrDataDirNamedThroughDrive) {
				t.Errorf("DEVICE_FORM_DRIVE_CLASS: %q must not answer ErrDataDirNamedThroughDrive: %v", tc.dir, err)
			}
			if !strings.Contains(err.Error(), tc.dir) {
				t.Errorf("DEVICE_FORM_NO_NAME: refusal does not name %q: %v", tc.dir, err)
			}
			if got, want := RedirectedReason(err), strings.TrimPrefix(err.Error(), prefix); got != want {
				t.Errorf("RedirectedReason mismatch:\n got %q\nwant %q", got, want)
			}

			if runtime.GOOS == "windows" {
				if _, derr := dataDirOwnPath(tc.dir); derr == nil || !errors.Is(derr, ErrDataDirRedirected) || errors.Is(derr, ErrDataDirNamedThroughDrive) || !strings.Contains(derr.Error(), tc.dir) {
					t.Errorf("dataDirOwnPath(%q) did not fail closed naming path: %v", tc.dir, derr)
				}
			}
		})
	}
}
