//go:build unix

package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func atomicRetargetSymlink(t *testing.T, linkPath, newTarget string) {
	t.Helper()
	staged := linkPath + ".staged"
	_ = os.Remove(staged)
	if err := os.Symlink(newTarget, staged); err != nil {
		t.Fatalf("symlink %q -> %q: %v", staged, newTarget, err)
	}
	if err := os.Rename(staged, linkPath); err != nil {
		t.Fatalf("rename %q -> %q: %v", staged, linkPath, err)
	}
}

func TestBracketedSymlinkOmitsSuffixOnSwapAndKeepsOnMatch(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirSt, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	ld, err := openListDir(dir, dirSt)
	if err != nil {
		t.Fatal(err)
	}
	defer ld.close()

	t.Run("unswapped_symlink_keeps_verified_target", func(t *testing.T) {
		link := filepath.Join(dir, "00-steady")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Fatal(err)
		}
		lst, err := ld.root.Lstat("00-steady")
		if err != nil {
			t.Fatal(err)
		}
		st, target, ok := ld.readBracketedSymlink("00-steady", lst)
		if !ok || st != lst || target != "a.txt" {
			t.Fatalf("unswapped symlink want (lst, \"a.txt\", true), got (%v, %q, %v)", st, target, ok)
		}
		line := lsLine(lsEntry{rel: "00-steady", target: target, info: st})
		if !strings.Contains(line, "  -  00-steady -> a.txt\n") {
			t.Fatalf("expected verified suffix in lsLine, got %q", line)
		}
		if runtime.GOOS == "darwin" || runtime.GOOS == "freebsd" || runtime.GOOS == "netbsd" {
			id, ok := symlinkIdentity(lst)
			if !ok || !id.hasBirth {
				t.Fatalf("expected platform birthtime in symlinkIdentity on %s, got %+v ok=%v", runtime.GOOS, id, ok)
			}
		}
	})

	t.Run("swap_between_lstat1_and_readlink_omits_suffix", func(t *testing.T) {
		link := filepath.Join(dir, "01-swap-before")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Fatal(err)
		}
		lst, err := ld.root.Lstat("01-swap-before")
		if err != nil {
			t.Fatal(err)
		}
		swapped := false
		bracketSymlinkHook = func(phase, name string) {
			if phase == "before_readlink" && name == "01-swap-before" {
				atomicRetargetSymlink(t, link, "b.txt")
				swapped = true
			}
		}
		t.Cleanup(func() { bracketSymlinkHook = nil })

		st, target, ok := ld.readBracketedSymlink("01-swap-before", lst)
		if !swapped {
			t.Fatal("before_readlink hook did not fire")
		}
		if !ok || st != lst || target != "" {
			t.Fatalf("swapped symlink before Readlink must omit suffix: got st==lst=%v target=%q ok=%v", st == lst, target, ok)
		}
		line := lsLine(lsEntry{rel: "01-swap-before", target: target, info: st})
		if strings.Contains(line, " -> ") || !strings.HasSuffix(line, "  -  01-swap-before\n") {
			t.Fatalf("expected suffix-free lsLine after swap, got %q", line)
		}
	})

	t.Run("swap_between_readlink_and_lstat2_omits_suffix", func(t *testing.T) {
		link := filepath.Join(dir, "02-swap-after")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Fatal(err)
		}
		lst, err := ld.root.Lstat("02-swap-after")
		if err != nil {
			t.Fatal(err)
		}
		swapped := false
		bracketSymlinkHook = func(phase, name string) {
			if phase == "after_readlink" && name == "02-swap-after" {
				atomicRetargetSymlink(t, link, "b.txt")
				swapped = true
			}
		}
		t.Cleanup(func() { bracketSymlinkHook = nil })

		st, target, ok := ld.readBracketedSymlink("02-swap-after", lst)
		if !swapped {
			t.Fatal("after_readlink hook did not fire")
		}
		if !ok || st != lst || target != "" {
			t.Fatalf("swapped symlink after Readlink must omit suffix: got st==lst=%v target=%q ok=%v", st == lst, target, ok)
		}
	})

	t.Run("swap_to_regular_file_between_readlink_and_lstat2_omits_suffix", func(t *testing.T) {
		link := filepath.Join(dir, "03-swap-reg")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Fatal(err)
		}
		lst, err := ld.root.Lstat("03-swap-reg")
		if err != nil {
			t.Fatal(err)
		}
		bracketSymlinkHook = func(phase, name string) {
			if phase == "after_readlink" && name == "03-swap-reg" {
				staged := link + ".reg"
				if err := os.WriteFile(staged, []byte("plain"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(staged, link); err != nil {
					t.Fatal(err)
				}
			}
		}
		t.Cleanup(func() { bracketSymlinkHook = nil })

		st, target, ok := ld.readBracketedSymlink("03-swap-reg", lst)
		if !ok || st != lst || target != "" {
			t.Fatalf("symlink swapped to regular file must omit suffix: got st==lst=%v target=%q ok=%v", st == lst, target, ok)
		}
	})

	t.Run("missing_sys_omits_suffix_fail_closed", func(t *testing.T) {
		link := filepath.Join(dir, "04-nosys")
		if err := os.Symlink("a.txt", link); err != nil {
			t.Fatal(err)
		}
		lst, err := ld.root.Lstat("04-nosys")
		if err != nil {
			t.Fatal(err)
		}
		noSys := noSysFileInfo{FileInfo: lst}
		st, target, ok := ld.readBracketedSymlink("04-nosys", noSys)
		if !ok || st != noSys || target != "" {
			t.Fatalf("missing Stat_t must omit suffix fail-closed: got target=%q ok=%v", target, ok)
		}
	})

	t.Run("identity_comparator_checks_every_field", func(t *testing.T) {
		base := symlinkID{
			dev: 1, ino: 2,
			ctimeSec: 100, ctimeNsec: 200,
			hasBirth: true, birthSec: 90, birthNsec: 10,
			mode: 0o120777, size: 5,
		}
		muts := []struct {
			name string
			mod  func(*symlinkID)
		}{
			{"dev", func(s *symlinkID) { s.dev++ }},
			{"ino", func(s *symlinkID) { s.ino++ }},
			{"ctimeSec", func(s *symlinkID) { s.ctimeSec++ }},
			{"ctimeNsec", func(s *symlinkID) { s.ctimeNsec++ }},
			{"hasBirth", func(s *symlinkID) { s.hasBirth = false }},
			{"birthSec", func(s *symlinkID) { s.birthSec++ }},
			{"birthNsec", func(s *symlinkID) { s.birthNsec++ }},
			{"mode", func(s *symlinkID) { s.mode ^= 1 }},
			{"size", func(s *symlinkID) { s.size++ }},
		}
		for _, tc := range muts {
			cp := base
			tc.mod(&cp)
			if cp == base {
				t.Fatalf("mutation %s failed to distinguish symlinkID", tc.name)
			}
		}
	})
}
