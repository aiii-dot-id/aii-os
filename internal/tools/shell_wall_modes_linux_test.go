//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

func TestTheShellWallsKeptFoldersCarryTheirModes(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	empty, store, open, named := filepath.Join(base, "empty"), filepath.Join(base, "store"), filepath.Join(base, "store", "open"), filepath.Join(base, "store", "named.db")
	for _, d := range []string{home, empty, open} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{named, filepath.Join(empty, "x")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := shellWall{boundary: true, kept: []*firewall.Rule{
		{Kind: firewall.KindSubstrate, Enforced: true, Path: empty},
		{Kind: firewall.KindSubstrate, Enforced: true, Path: store, Except: []string{open}},
		{Kind: firewall.KindSubstrate, Enforced: true, Path: named},
	}}
	layers, _ := shellLayers(home, w)
	want := map[string]string{firewall.ResolvePath(empty): "0000", firewall.ResolvePath(store): "0111", firewall.ResolvePath(named): ""}
	seen := map[string]bool{}
	for _, l := range layers {
		mode, ok := want[l.Path]
		if !ok || l.Source != "" {
			continue
		}
		seen[l.Path] = true
		if l.Mode != mode {
			t.Errorf("the mask of %s has mode %q, want %q", l.Path, l.Mode, mode)
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("masks seen %v, want one of each of %v: %+v", seen, want, layers)
	}
	args, err := oswall.Args(layers, nil)
	if err != nil {
		t.Fatalf("oswall.Args: %v", err)
	}
	if !hasSeq(args, "--perms", "0000", "--tmpfs", firewall.ResolvePath(empty)) || !hasSeq(args, "--perms", "0111", "--tmpfs", firewall.ResolvePath(store)) {
		t.Fatalf("bubblewrap's arguments do not carry the modes before their masks: %q", args)
	}
}

func hasSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j, s := range seq {
			match = match && args[i+j] == s
		}
		if match {
			return true
		}
	}
	return false
}

func TestAKeptFileInsideAKeptFolderIsNotInTheHoldersKey(t *testing.T) {
	f := newHolderKeyFixture(t)
	_, before := holderArgs(f.home, f.w)
	f.replace(f.named)
	if _, after := holderArgs(f.home, f.w); after != before {
		t.Error("a new file at a kept name inside a kept folder changed the holder's key: the sandbox would be built again")
	}
	_, before = holderArgs(f.home, f.w)
	f.replace(f.lone)
	if _, after := holderArgs(f.home, f.w); after == before {
		t.Error("a new kept file beside files that are not kept left the holder's key as it was: the old mask would not cover it")
	}
}

func TestAKeptFileUnderAPlaceHandedBackStaysInTheHoldersKey(t *testing.T) {
	f := newHolderKeyFixture(t)
	_, before := holderArgs(f.home, f.w)
	f.replace(f.handed)
	if _, after := holderArgs(f.home, f.w); after == before {
		t.Error("a new kept file inside a place handed back left the holder's key as it was: its parent there is the host's, and the old mask would not cover it")
	}
}

type holderKeyFixture struct {
	home, named, lone, handed string
	w                         shellWall
	replace                   func(string)
}

func newHolderKeyFixture(t *testing.T) holderKeyFixture {
	t.Helper()
	base := t.TempDir()
	home, store, beside := filepath.Join(base, "home"), filepath.Join(base, "store"), filepath.Join(base, "beside")
	f := holderKeyFixture{home: home, named: filepath.Join(store, "named.db"), lone: filepath.Join(beside, "kept.json"), handed: filepath.Join(store, "open", "inner.db")}
	for _, d := range []string{home, filepath.Join(store, "open"), beside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{f.named: "a", f.lone: "a", f.handed: "a", filepath.Join(beside, "notes.md"): "not kept", filepath.Join(store, "open", "notes.md"): "not kept"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.w = shellWall{boundary: true, kept: []*firewall.Rule{
		{Kind: firewall.KindSubstrate, Enforced: true, Path: store, Except: []string{filepath.Join(store, "open")}},
		{Kind: firewall.KindSubstrate, Enforced: true, Path: f.named},
		{Kind: firewall.KindSubstrate, Enforced: true, Path: f.lone},
		{Kind: firewall.KindSubstrate, Enforced: true, Path: f.handed},
	}}
	f.replace = func(path string) {
		t.Helper()
		if err := os.WriteFile(path+".new", []byte("b"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	return f
}
