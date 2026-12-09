//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAGenesisCacheTheCleanupCannotRemoveIsSaidAndTheRunFails(t *testing.T) {
	for _, c := range []struct {
		name  string
		plant func(t *testing.T, genesis string) (leftAlone func(t *testing.T))
	}{
		{"a link to a folder outside run_dir", func(t *testing.T, genesis string) func(t *testing.T) {
			outside := t.TempDir()
			sentinel := writeFile(t, filepath.Join(outside, "sentinel.txt"), genesisSentinel)
			if err := os.Symlink(outside, genesis); err != nil {
				t.Fatal(err)
			}
			return func(t *testing.T) {
				fi, err := os.Lstat(genesis)
				if err != nil || fi.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("%s is no longer the link planted: %v (%v)", genesis, fi, err)
				}
				if to, err := os.Readlink(genesis); err != nil || to != outside {
					t.Fatalf("%s now links to %q (%v), want %q", genesis, to, err, outside)
				}
				if raw, err := os.ReadFile(sentinel); err != nil || string(raw) != genesisSentinel {
					t.Fatalf("the link's target lost its sentinel: %q (%v)", raw, err)
				}
				es, err := os.ReadDir(outside)
				var got []string
				for _, e := range es {
					got = append(got, e.Name())
				}
				if err != nil || !slices.Equal(got, []string{"sentinel.txt"}) {
					t.Fatalf("the link's target now holds %q (%v), want only sentinel.txt", got, err)
				}
			}
		}},
		{"a plain file", func(t *testing.T, genesis string) func(t *testing.T) {
			writeFile(t, genesis, genesisSentinel)
			return func(t *testing.T) {
				fi, err := os.Lstat(genesis)
				if err != nil || !fi.Mode().IsRegular() {
					t.Fatalf("%s is no longer the plain file planted: %v (%v)", genesis, fi, err)
				}
				if raw, err := os.ReadFile(genesis); err != nil || string(raw) != genesisSentinel {
					t.Fatalf("%s now holds %q (%v), want its sentinel", genesis, raw, err)
				}
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, id := made(t)
			genesis := filepath.Join(path, "genesis")
			leftAlone := c.plant(t, genesis)
			rc, msg := runCleanup(path, id, "3", "1", "1")
			if rc != 1 {
				t.Fatalf("cleanup of a run that failed: %d %q, want 1", rc, msg)
			}
			said := "test scope: kept " + path + " with its genesis cache still on disk: "
			byHand := "; remove " + genesis + " by hand"
			if !strings.Contains(msg, said) || !strings.Contains(msg, byHand) {
				t.Errorf("cleanup said %q, want a line beginning %q and ending %q", msg, said, byHand)
			}
			leftAlone(t)
			there(t, filepath.Join(path, "tmp/job.1"))
			there(t, filepath.Join(path, "rest.log"))
			there(t, filepath.Join(path, "app-plan/0.log"))
		})
	}
}

func TestAnEarlyKeepThatCannotHoldItsFolderSaysItsCacheMayRemain(t *testing.T) {
	for _, c := range []struct {
		name               string
		complete, retained string
		break_             func(t *testing.T, path string) (kept string)
		why                string
	}{
		{"a sweep that did not complete, its marker gone", "0", "1", func(t *testing.T, p string) string {
			if err := os.Remove(filepath.Join(p, markerName)); err != nil {
				t.Fatal(err)
			}
			return p
		}, "its marker is gone, so it is not known to be this run's directory"},
		{"a retention that was not whole, its folder replaced", "1", "0", func(t *testing.T, p string) string {
			if err := os.Rename(p, p+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(p, 0o711); err != nil {
				t.Fatal(err)
			}
			return p + ".moved"
		}, "it is not the folder made for this run (now "},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, id := made(t)
			plantGenesis(t, path)
			kept := c.break_(t, path)
			rc, msg := runCleanup(path, id, "0", c.complete, c.retained)
			if rc != 1 {
				t.Fatalf("cleanup: %d %q, want 1", rc, msg)
			}
			said := "test scope: kept " + path + ": its genesis cache may still be on disk: "
			if !strings.Contains(msg, said) || !strings.Contains(msg, c.why) || !strings.Contains(msg, "; nothing in it is removed") {
				t.Errorf("cleanup said %q, want a line beginning %q, giving %q and ending %q", msg, said, c.why, "; nothing in it is removed")
			}
			if raw, err := os.ReadFile(filepath.Join(kept, "genesis", "genesis-live-v1.json")); err != nil || string(raw) != genesisSentinel {
				t.Fatalf("the genesis folder of the folder kept was touched: %q (%v)", raw, err)
			}
			there(t, path)
			there(t, filepath.Join(kept, "tmp/job.1"))
			there(t, filepath.Join(kept, "rest.log"))
			there(t, filepath.Join(kept, "app-plan/0.log"))
		})
	}
}
