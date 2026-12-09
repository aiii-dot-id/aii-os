//go:build unix && !linux && !android

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestNonLinuxUnixReadListSymlinkRejectsSwapBetweenLookups(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "01-link")
	if err := os.Symlink("a.txt", link); err != nil {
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

	lst, err := ld.root.Lstat("01-link")
	if err != nil {
		t.Fatal(err)
	}
	staged := link + ".staged"
	if err := os.Symlink("b.txt", staged); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, link); err != nil {
		t.Fatal(err)
	}

	st, target, ok := ld.readListSymlink("01-link", lst)
	if !ok || st != lst || target != "" {
		t.Fatalf("readListSymlink must omit suffix when link swapped between Lstat and Readlink: got st==lst=%v target=%q ok=%v", st == lst, target, ok)
	}
	line := lsLine(lsEntry{rel: "01-link", target: target, info: st})
	if strings.Contains(line, " -> ") || !strings.HasSuffix(line, "  -  01-link\n") {
		t.Fatalf("expected suffix-free lsLine after swap, got %q", line)
	}
}

func TestNonLinuxUnixLsOmitsSymlinkSuffixWhenSwappedInBracket(t *testing.T) {
	for _, phase := range []string{"before_readlink", "after_readlink", "unswapped"} {
		t.Run(phase, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(base, "home")
			dir := filepath.Join(home, "box")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("A\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("B\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, "01-link")
			if err := os.Symlink("a.txt", link); err != nil {
				t.Fatal(err)
			}
			policy := firewall.DefaultPolicy()
			policy.SetPlaces(stockPlaces(home, filepath.Join(home, "conf", "settings")))
			r := NewRegistry(home, policy, Timeouts{})

			swapped := false
			if phase != "unswapped" {
				bracketSymlinkHook = func(gotPhase, name string) {
					if gotPhase == phase && name == "01-link" {
						atomicRetargetSymlink(t, link, "b.txt")
						swapped = true
					}
				}
				t.Cleanup(func() { bracketSymlinkHook = nil })
			}

			res := modelCall(t, r, "ls", map[string]any{"path": dir})
			if res.Error != "" {
				t.Fatalf("ls error: %+v", res)
			}
			if phase == "unswapped" {
				if !strings.Contains(res.Output, "  -  01-link -> a.txt\n") {
					t.Fatalf("unswapped ls output missing verified suffix:\n%s", res.Output)
				}
				return
			}
			if !swapped {
				t.Fatalf("hook for phase %q did not fire", phase)
			}
			if strings.Contains(res.Output, "01-link -> ") {
				t.Fatalf("ls output included mismatched symlink suffix after %s swap:\n%s", phase, res.Output)
			}
			if !strings.Contains(res.Output, "  -  01-link\n") {
				t.Fatalf("ls output missing suffix-free symlink line after %s swap:\n%s", phase, res.Output)
			}
		})
	}
}
