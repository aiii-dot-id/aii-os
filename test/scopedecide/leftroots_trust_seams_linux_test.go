//go:build linux && scopedecideseams

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClearLeftJudgesNothingUnlessItsOwnRunFolderIsThere(t *testing.T) {
	seen(t, thisView)
	leftRootsAvailable(t)
	then := thisView.with(func(v *view) { v.boot = bootThen })
	for _, c := range []struct {
		name   string
		change func(t *testing.T, self, other string) string
	}{
		{"its run folder gone", func(t *testing.T, self, _ string) string {
			id := runID(t, self)
			if err := os.RemoveAll(self); err != nil {
				t.Fatal(err)
			}
			return id
		}},
		{"another folder at its name", func(t *testing.T, self, _ string) string {
			id := runID(t, self)
			if err := os.Rename(self, self+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(self, 0o711); err != nil {
				t.Fatal(err)
			}
			return id
		}},
		{"another run's identity", func(t *testing.T, _, other string) string { return runID(t, other) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmpdir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ended := rootIn(t, tmpdir, then)
			self := rootIn(t, tmpdir, thisView)
			if err := os.RemoveAll(filepath.Join(self, "genesis")); err != nil {
				t.Fatal(err)
			}
			id := c.change(t, self, ended)
			before := tree(t, tmpdir)
			seen(t, thisView)
			rc, out, msg := call(calls["clear-left"], tmpdir, self, id)
			if rc != 1 || out != "" || !strings.Contains(msg, "is not this run's folder in the TMPDIR opened") {
				t.Errorf("clear-left: %d %q %q, want 1, nothing counted, and its folder named as not this run's", rc, out, msg)
			}
			unchangedBut(t, tmpdir, before, tree(t, tmpdir))
		})
	}
}

func TestARecordIsProofOnlyWhereNoOtherAccountCouldHaveWrittenIt(t *testing.T) {
	seen(t, thisView)
	leftRootsAvailable(t)
	then := thisView.with(func(v *view) { v.boot = bootThen })
	for _, c := range []struct {
		name   string
		change func(t *testing.T, root string) bool
		reader view
		why    string
	}{
		{"the folder and record as mkrun makes them", func(*testing.T, string) bool { return true }, thisView, ""},
		{"a folder another account can write", func(t *testing.T, root string) bool {
			return os.Chmod(root, 0o733) == nil
		}, thisView, "its folder can be written by another account"},
		{"a record another account can write", func(t *testing.T, root string) bool {
			return os.Chmod(filepath.Join(root, markerName), 0o622) == nil
		}, thisView, "its record can be written by another account"},
		{"a record of another account", func(t *testing.T, root string) bool {
			if os.Geteuid() != 0 {

				t.Skip("not root: no record of another account can be made here")
			}
			return os.Lchown(filepath.Join(root, markerName), 65534, 65534) == nil
		}, thisView, "its record is not the runner's own"},
		{"another local type on the same device", func(*testing.T, string) bool { return true },
			thisView.with(func(v *view) { v.fsType = "0x58465342" }), "its filesystem is not of the type it was made on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tmpdir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ended := rootIn(t, tmpdir, then)
			self := rootIn(t, tmpdir, thisView)
			if err := os.RemoveAll(filepath.Join(self, "genesis")); err != nil {
				t.Fatal(err)
			}
			if !c.change(t, ended) {
				t.Fatal("the case's change could not be made")
			}
			before := tree(t, tmpdir)
			out, msg := clearLeftIn(t, tmpdir, self, c.reader)
			if c.why == "" {
				removed(t, out, 1)
				notNamed(t, out, msg, ended)
				unchangedBut(t, tmpdir, before, tree(t, tmpdir), ended)
				return
			}
			removed(t, out, 0)
			keptAs(t, msg, ended, c.why)
			unchangedBut(t, tmpdir, before, tree(t, tmpdir))
		})
	}
}
