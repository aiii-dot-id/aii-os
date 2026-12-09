//go:build acceptance

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProtectedRootThroughAlias(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "owner")
	if err := os.MkdirAll(filepath.Join(real, "live", "slot"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"live", "future/nested"} {
		t.Run(filepath.Base(name), func(t *testing.T) {
			root := filepath.Join(real, name)
			e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": root, "AII_SLOT": "slot"}
			refusedFor(t, e, filepath.Join(alias, name), needNotLive)
		})
	}
	// Neither a dangling link nor a loop can establish a protected root.
	for _, name := range []string{"dangling", "loop"} {
		link := filepath.Join(base, name)
		dest := link
		if name == "dangling" {
			dest = filepath.Join(base, "absent")
		}
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": real, "AII_SLOT": "live"}
		_, err := resolveTarget(e.get, filepath.Join(link, "identities"))
		var rejection *refusal
		if !errors.As(err, &rejection) || rejection.requirement != needLiveNamed {
			t.Errorf("%s: could not resolve protected root, got %v", name, err)
		}
	}
}

func TestSlotConfigMustStayOutsideProtectedRoot(t *testing.T) {
	base := t.TempDir()
	live := filepath.Join(base, "identities")
	slot := filepath.Join(base, "scratch")
	for _, dir := range []string{live, slot} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(live, "example.json")
	if err := os.WriteFile(file, []byte("unreadable as a config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(slot, "config.json")); err != nil {
		t.Fatal(err)
	}
	refusedFor(t, env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": base, "AII_SLOT": "scratch"}, live, needNotLive)
}

func TestProtectedRootUsesVolumeNameSemantics(t *testing.T) {
	base := t.TempDir()
	protected := filepath.Join(base, "Guarded")
	alias := filepath.Join(base, "guarded")
	if err := os.MkdirAll(filepath.Join(protected, "slot"), 0700); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(protected)
	if err != nil {
		t.Fatal(err)
	}
	aliasInfo, err := os.Stat(alias)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": alias, "AII_SLOT": "slot"}
	if err == nil && os.SameFile(fi, aliasInfo) {
		refusedFor(t, e, protected, needNotLive)
		return
	}
	// On a case-sensitive filesystem the distinct sibling is allowed
	// through the root check and reaches its missing config.
	if err := os.MkdirAll(filepath.Join(alias, "slot"), 0700); err != nil {
		t.Fatal(err)
	}
	refusedFor(t, e, protected, needSlot)
}
