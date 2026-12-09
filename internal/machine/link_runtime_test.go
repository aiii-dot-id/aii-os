package machine

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func asked(yes bool) (question func(string) bool, of *[]string) {
	of = new([]string)
	return func(dir string) bool { *of = append(*of, dir); return yes }, of
}

func TestARuntimeDirectoryOfAnotherAccountHoldsNoLink(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "anothers")
	question, of := asked(true)
	got, err := linkRuntimeDir(rt, question)
	if got != "" || err == nil {
		t.Fatalf("a runtime directory known to be another account's answers the link's directory %q, error %v; want no path and a refusal", got, err)
	}
	if len(*of) != 1 || (*of)[0] != rt {
		t.Errorf("the owner question was asked of %q, want once of %q", *of, rt)
	}
	if errors.Is(err, ErrNoRuntimeDir) {
		t.Errorf("the refusal is ErrNoRuntimeDir (%v): the variable is set, and names another account's directory", err)
	}
	if !errors.Is(err, ErrAnothersRuntimeDir) {
		t.Errorf("errors.Is does not find ErrAnothersRuntimeDir in %v", err)
	}
	var typed *AnothersRuntimeDirError
	if !errors.As(err, &typed) || typed.Dir != rt {
		t.Fatalf("the refusal %v is not an AnothersRuntimeDirError naming %s", err, rt)
	}
	const said = "XDG_RUNTIME_DIR names %s, which belongs to another account, so the machine service's link has no place here. XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it."
	if want := strings.Replace(said, "%s", rt, 1); err.Error() != want {
		t.Errorf("the refusal reads %q, want %q", err.Error(), want)
	}
}

func TestARuntimeDirectoryNotSetOrNotAbsoluteIsStillNoRuntimeDirectory(t *testing.T) {
	for _, rt := range []string{"", "run", filepath.Join("run", "user", "1000")} {
		question, of := asked(true)
		got, err := linkRuntimeDir(rt, question)
		if got != "" || !errors.Is(err, ErrNoRuntimeDir) {
			t.Errorf("XDG_RUNTIME_DIR=%q answers %q, %v; want no path and ErrNoRuntimeDir", rt, got, err)
		}
		if errors.Is(err, ErrAnothersRuntimeDir) {
			t.Errorf("XDG_RUNTIME_DIR=%q is refused as another account's: %v", rt, err)
		}
		if len(*of) != 0 {
			t.Errorf("XDG_RUNTIME_DIR=%q: the owner question was asked of %q; a path that is not absolute is never asked about", rt, *of)
		}
	}
}

func TestARuntimeDirectoryNotKnownToBeAnothersHoldsTheLink(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "own")
	question, _ := asked(false)
	got, err := linkRuntimeDir(rt, question)
	if err != nil || got != rt {
		t.Fatalf("a runtime directory not known to be another account's answers %q, %v; want %q", got, err, rt)
	}
}
