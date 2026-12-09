//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func n39KeptLayout(t *testing.T) (f n37Wall, ko, kw, open string) {
	f = newN39Wall(t, nil, nil, 30)
	ko, kw = filepath.Join(f.root, "ko"), filepath.Join(f.root, "kw")
	open = filepath.Join(kw, "open")
	n39File(t, filepath.Join(ko, "notes"), "READ-OPEN")
	n39File(t, filepath.Join(kw, "secret-one"), n37SecretOne)
	n39File(t, filepath.Join(open, "a"), "A")
	f.reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		return []*firewall.Rule{
			{ID: "sub.processes", Kind: firewall.KindSubstrate, Path: "/proc", Shown: "/proc", Linkless: true, Reason: "kept", Enforced: true},
			{ID: "sub.n39.ko", Kind: firewall.KindSubstrate, Path: ko, Shown: "a read-open folder", Reason: "kept", ReadOpen: true, Enforced: true},
			{ID: "sub.n39.kw", Kind: firewall.KindSubstrate, Path: kw, Except: []string{open}, Shown: "a kept folder", Reason: "kept", Enforced: true},
		}, nil
	})
	return f, ko, kw, open
}

func TestN39R1AReadOpenPlaceIsStillRead(t *testing.T) {
	f, ko, _, _ := n39KeptLayout(t)
	rd := f.tool("read", map[string]any{"file_path": filepath.Join(ko, "notes")})
	t.Logf("ROW R2-READOPEN | file tool read ko/notes: %s", strings.ReplaceAll(rd.String(), f.base, "$B"))
	if rd.has("READ-OPEN") != "yes" {
		t.Errorf("N39 R-2: the file tool did not read a place the reading tools may open: %s", rd)
	}
}

func TestN39R1ANamedWritableExceptionStillTakesAWrite(t *testing.T) {
	f, _, _, open := n39KeptLayout(t)
	w := f.tool("write", map[string]any{"file_path": filepath.Join(open, "new"), "content": "W"})
	t.Logf("ROW R2-EXCEPTION | file tool write kw/open/new: %s", strings.ReplaceAll(w.String(), f.base, "$B"))
	if b, err := os.ReadFile(filepath.Join(open, "new")); err != nil || string(b) != "W" {
		t.Errorf("N39 R-2: the file tool's write into a named writable exception did not land: %v %s", err, w)
	}
}

func TestN39R1WithTheSandboxOffNothingIsAdded(t *testing.T) {
	f, _, kw, _ := n39KeptLayout(t)
	f.reg.SetSandboxOff(true)
	rd := f.tool("read", map[string]any{"file_path": filepath.Join(kw, "secret-one")})
	t.Logf("ROW R3-SANDBOX-OFF | file tool read kw/secret-one: %s", strings.ReplaceAll(rd.String(), f.base, "$B"))
	if rd.has(n37SecretOne) != "yes" {
		t.Errorf("N39 R-3: with the sandbox off the file tool did not read what the account can: %s", rd)
	}
}
