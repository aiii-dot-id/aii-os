package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestGrepAndLsMidWalkWindowSwaps(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	put := func(root, body string, parts ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	key := put(home, "INSIDE_KEY_SECRET\n", "data", "identity.sec")
	config := put(home, "KEPT_CONFIG_SECRET\n", "config.json")
	outsideFile := put(outside, "OUTSIDE_SANDBOX_SECRET\n", "secret.txt")
	_ = put(outside, "OUTSIDE_SUB_SECRET\n", "sub", "nested.txt")
	_ = put(home, "SAFE_NOTE\n", "notes", "keep.txt")

	policy := firewall.DefaultPolicy()
	policy.SetPlaces(stockPlaces(home, filepath.Join(home, "conf", "settings")))
	r := NewRegistry(home, policy, Timeouts{})

	gt, _ := r.Get("grep")
	grep := gt.(*GrepTool)
	lt, _ := r.Get("ls")
	ls := lt.(*LsTool)

	swapWithSymlink := func(t *testing.T, victim, target string) {
		t.Helper()
		if err := os.RemoveAll(victim); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, victim); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
	}

	t.Run("grep_file_swapped_after_deny_to_symlink_hardlink_and_outside", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			kind   string
			target string
			secret string
		}{
			{"symlink_to_kept_key", "symlink", key, "INSIDE_KEY_SECRET"},
			{"symlink_to_outside", "symlink", outsideFile, "OUTSIDE_SANDBOX_SECRET"},
			{"hardlink_to_kept_key", "hardlink", key, "INSIDE_KEY_SECRET"},
			{"hardlink_to_kept_config", "hardlink", config, "KEPT_CONFIG_SECRET"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sub := filepath.Join(home, "swap-"+tc.name)
				plain := put(sub, "HARMLESS\n", "target.txt")
				_ = put(sub, "VISIBLE_OK\n", "ok.txt")

				grep.window = func(at, p string) {
					if at != "file" || p != plain {
						return
					}
					switch tc.kind {
					case "symlink":
						swapWithSymlink(t, plain, tc.target)
					case "hardlink":
						staged := plain + ".staged"
						if err := os.Link(tc.target, staged); err != nil {
							t.Skipf("hard links unavailable here: %v", err)
						}
						if err := os.Rename(staged, plain); err != nil {
							t.Fatal(err)
						}
					}
				}
				t.Cleanup(func() { grep.window = nil })

				res := modelCall(t, r, "grep", map[string]any{"pattern": tc.secret + "|VISIBLE_OK", "path": sub})
				grep.window = nil
				if res.Error != "" {
					t.Fatalf("unexpected grep error: %+v", res)
				}
				if strings.Contains(res.Output, tc.secret) {
					t.Fatalf("grep leaked %s through %s swap:\n%s", tc.secret, tc.name, res.Output)
				}
				if strings.Contains(res.Output, "target.txt") {
					t.Fatalf("grep named denied swapped file:\n%s", res.Output)
				}
				if !strings.Contains(res.Output, "VISIBLE_OK") {
					t.Fatalf("grep lost positive sibling file:\n%s", res.Output)
				}
				if !strings.Contains(res.Output, "1 path(s) kept by the host (on the substrate floor, or among the places the shell's wall keeps)") {
					t.Fatalf("grep did not count denied swapped file in coverage note:\n%s", res.Output)
				}
			})
		}
	})

	t.Run("grep_and_ls_root_swapped_after_gate_to_kept_or_outside", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			target string
		}{
			{"to_kept_data", filepath.Join(home, "data")},
			{"to_outside", outside},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dirG := filepath.Join(home, "root-g-"+tc.name)
				_ = put(dirG, "OK\n", "a.txt")
				grep.window = func(at, p string) {
					if at == "root" && p == dirG {
						swapWithSymlink(t, dirG, tc.target)
					}
				}
				gres := modelCall(t, r, "grep", map[string]any{"pattern": "SECRET", "path": dirG})
				grep.window = nil
				if !gres.Refused || gres.ReasonCode != ReasonPathRefused || strings.Contains(gres.Output, "SECRET") {
					t.Fatalf("grep root swap %s must refuse: %+v", tc.name, gres)
				}

				dirL := filepath.Join(home, "root-l-"+tc.name)
				_ = put(dirL, "OK\n", "a.txt")
				ls.window = func(at, p string) {
					if at == "root" && p == dirL {
						swapWithSymlink(t, dirL, tc.target)
					}
				}
				lres := modelCall(t, r, "ls", map[string]any{"path": dirL, "recursive": true})
				ls.window = nil
				if !lres.Refused || lres.ReasonCode != ReasonPathRefused || lres.Output != "" {
					t.Fatalf("ls root swap %s must refuse with empty output: %+v", tc.name, lres)
				}
			})
		}
	})

	t.Run("grep_and_ls_subdir_swapped_midwalk_to_symlink", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			target string
			forbid string
		}{
			{"to_kept_data", filepath.Join(home, "data"), "identity.sec"},
			{"to_outside", outside, "secret.txt"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				parentG := filepath.Join(home, "sub-g-"+tc.name)
				childG := filepath.Join(parentG, "sub")
				_ = put(childG, "CHILD_OK\n", "c.txt")
				_ = put(parentG, "SIB_OK\n", "sib.txt")
				grep.window = func(at, p string) {
					if at == "dir" && p == childG {
						swapWithSymlink(t, childG, tc.target)
					}
				}
				gres := modelCall(t, r, "grep", map[string]any{"pattern": "SECRET|SIB_OK", "path": parentG})
				grep.window = nil
				if gres.Error != "" || strings.Contains(gres.Output, "SECRET") || !strings.Contains(gres.Output, "SIB_OK") {
					t.Fatalf("grep midwalk subdir swap %s failed: %+v", tc.name, gres)
				}

				parentL := filepath.Join(home, "sub-l-"+tc.name)
				childL := filepath.Join(parentL, "sub")
				_ = put(childL, "CHILD_OK\n", "c.txt")
				_ = put(parentL, "SIB_OK\n", "sib.txt")
				ls.window = func(at, p string) {
					if at == "dir" && p == childL {
						swapWithSymlink(t, childL, tc.target)
					}
				}
				lres := modelCall(t, r, "ls", map[string]any{"path": parentL, "recursive": true})
				ls.window = nil
				if lres.Error != "" || strings.Contains(lres.Output, tc.forbid) || !strings.Contains(lres.Output, "sib.txt") {
					t.Fatalf("ls midwalk subdir swap %s failed: %+v", tc.name, lres)
				}
			})
		}
	})

	t.Run("ls_parent_dir_swapped_midwalk_blocks_child_descent", func(t *testing.T) {
		outer := filepath.Join(home, "parent-swap")
		mid := filepath.Join(outer, "mid")
		child := filepath.Join(mid, "sub")
		_ = put(child, "INNER\n", "inner.txt")
		ls.window = func(at, p string) {
			if at == "dir" && p == child {

				swapWithSymlink(t, mid, outside)
			}
		}
		lres := modelCall(t, r, "ls", map[string]any{"path": outer, "recursive": true})
		ls.window = nil
		if lres.Error != "" || strings.Contains(lres.Output, "nested.txt") {
			t.Fatalf("ls parent swap midwalk leaked outside nested.txt: %+v", lres)
		}
	})

	t.Run("ls_entry_swapped_after_deny_to_kept_hardlink", func(t *testing.T) {
		dir := filepath.Join(home, "ls-entry-swap")
		plain := put(dir, "PLAIN\n", "target.txt")
		_ = put(dir, "KEEP\n", "keep.txt")
		ls.window = func(at, p string) {
			if at != "entry" || p != plain {
				return
			}
			staged := plain + ".staged"
			if err := os.Link(key, staged); err != nil {
				t.Skipf("hard links unavailable here: %v", err)
			}
			if err := os.Rename(staged, plain); err != nil {
				t.Fatal(err)
			}
		}
		lres := modelCall(t, r, "ls", map[string]any{"path": dir})
		ls.window = nil
		if lres.Error != "" || strings.Contains(lres.Output, "target.txt") || !strings.Contains(lres.Output, "keep.txt") ||
			!strings.Contains(lres.Output, "1 path(s) kept by the host (on the substrate floor, or among the places the shell's wall keeps)") {
			t.Fatalf("ls entry hardlink swap must deny target and keep sibling: %+v", lres)
		}
	})

	t.Run("ls_dir_entry_swapped_after_deny_to_kept_hardlink", func(t *testing.T) {
		dir := filepath.Join(home, "ls-dir-to-hardlink")
		victim := filepath.Join(dir, "victim")
		if err := os.MkdirAll(victim, 0o700); err != nil {
			t.Fatal(err)
		}
		_ = put(dir, "KEEP\n", "keep.txt")
		ls.window = func(at, p string) {
			if at != "entry" || p != victim {
				return
			}
			if err := os.Remove(victim); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(key, victim); err != nil {
				t.Skipf("hard links unavailable here: %v", err)
			}
		}
		lres := modelCall(t, r, "ls", map[string]any{"path": dir})
		ls.window = nil
		if lres.Error != "" || strings.Contains(lres.Output, "victim") || !strings.Contains(lres.Output, "keep.txt") ||
			!strings.Contains(lres.Output, "1 path(s) kept by the host (on the substrate floor, or among the places the shell's wall keeps)") {
			t.Fatalf("ls non-regular dir-to-hardlink swap must re-classify live handle, deny target, and keep sibling: %+v", lres)
		}
	})

	t.Run("ls_symlink_entry_swapped_after_deny_to_kept_hardlink", func(t *testing.T) {
		dir := filepath.Join(home, "ls-sym-to-hardlink")
		benign := put(dir, "BENIGN\n", "benign.txt")
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(benign, link); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
		ls.window = func(at, p string) {
			if at != "entry" || p != link {
				return
			}
			staged := link + ".staged"
			if err := os.Link(key, staged); err != nil {
				t.Skipf("hard links unavailable here: %v", err)
			}
			if err := os.Rename(staged, link); err != nil {
				t.Fatal(err)
			}
		}
		lres := modelCall(t, r, "ls", map[string]any{"path": dir})
		ls.window = nil
		if lres.Error != "" || strings.Contains(lres.Output, "link.txt") || !strings.Contains(lres.Output, "benign.txt") ||
			!strings.Contains(lres.Output, "1 path(s) kept by the host (on the substrate floor, or among the places the shell's wall keeps)") {
			t.Fatalf("ls symlink-to-hardlink swap must deny target and keep sibling: %+v", lres)
		}
	})

	t.Run("ls_symlink_target_captured_during_verified_lookup_not_format", func(t *testing.T) {
		dir := filepath.Join(home, "ls-sym-target-snap")
		_ = put(dir, "A\n", "a.txt")
		_ = put(dir, "B\n", "b.txt")
		trigger := put(dir, "T\n", "02-trigger.txt")
		link := filepath.Join(dir, "01-link")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
		ls.window = func(at, p string) {
			if at != "entry" || p != trigger {
				return
			}

			_ = os.Remove(link)
			_ = os.Symlink("b.txt", link)
		}
		lres := modelCall(t, r, "ls", map[string]any{"path": dir})
		ls.window = nil
		if lres.Error != "" || strings.Contains(lres.Output, "01-link -> b.txt") || !strings.Contains(lres.Output, "01-link") {
			t.Fatalf("ls formatted post-walk symlink target instead of lookup-bound target: %+v", lres)
		}
		if !strings.Contains(lres.Output, "01-link -> a.txt") && strings.Contains(lres.Output, "01-link -> ") {
			t.Fatalf("ls printed unexpected symlink target suffix: %+v", lres)
		}
	})

	t.Run("unavailable_link_count_is_refused_not_treated_as_single_name", func(t *testing.T) {
		plain := put(home, "SINGLE\n", "notes", "single-link.txt")
		realInfo, err := os.Stat(plain)
		if err != nil {
			t.Fatal(err)
		}
		noSys := noSysFileInfo{FileInfo: realInfo}
		if got := firewall.Names(noSys, nil); got != 0 {
			t.Fatalf("expected unavailable link count 0, got %d", got)
		}
		err = r.heldLs(context.Background(), plain, noSys, nil)
		if err == nil || !strings.Contains(err.Error(), "link count") {
			t.Fatalf("unavailable link count must be refused fail-closed, got err=%v", err)
		}

		f, st, oerr := openRegular(plain)
		if oerr != nil {
			t.Fatal(oerr)
		}
		defer f.Close()
		if err := r.heldLs(context.Background(), plain, st, f); err != nil {
			t.Fatalf("verified single-link opened handle must pass: %v", err)
		}
	})
}

type noSysFileInfo struct{ os.FileInfo }

func (noSysFileInfo) Sys() any { return nil }
