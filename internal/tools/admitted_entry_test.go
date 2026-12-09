package tools

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func atTheGate(t *testing.T, r *Registry, act func()) *bool {
	t.Helper()
	tool, _ := r.Get("write")
	wt := tool.(*WriteTool)
	ran := new(bool)
	wt.window = func(stage, path string) {
		if stage == "gate" && !*ran {
			*ran = true
			act()
		}
	}
	t.Cleanup(func() { wt.window = nil })
	return ran
}

func TestADeleteOrAMoveOfNothingLeavesALaterArrivalIntact(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := NewRegistry(home, nil, Timeouts{})
	late, moved := filepath.Join(home, "late"), filepath.Join(home, "moved")
	for _, args := range []map[string]any{
		{"file_path": "late", "action": "delete"},
		{"file_path": "late", "action": "move", "to": "moved"},
	} {
		what := args["action"]
		if err := os.Remove(late); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		ran := atTheGate(t, r, func() {
			if err := os.WriteFile(late, []byte("ARRIVED\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		res := modelCall(t, r, "write", args)
		if !*ran {
			t.Fatalf("%s: the control did not reach the window between the gate and the act", what)
		}
		if bs, err := os.ReadFile(late); err != nil || string(bs) != "ARRIVED\n" {
			t.Errorf("A %s ADMITTED FOR NOTHING TOOK A FILE THAT ARRIVED AFTER THE GATE: %q %v (%+v)", what, bs, err, res)
		}
		if !res.Refused && res.Error == "" {
			t.Errorf("a %s admitted for nothing says it succeeded: %+v", what, res)
		}
		if _, err := os.Lstat(moved); err == nil {
			t.Errorf("a %s admitted for nothing put something at to", what)
		}
	}
	if err := os.Remove(late); err != nil {
		t.Fatal(err)
	}
	tool, _ := r.Get("write")
	tool.(*WriteTool).window = nil
	if res := modelCall(t, r, "write", map[string]any{"file_path": "late", "action": "delete"}); res.Refused || res.Error == "" {
		t.Errorf("control: a delete of nothing, with nothing arriving: %+v, want the plain answer that nothing is there", res)
	}
}

func undoRig(t *testing.T) (r *Registry, link, inside string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a directory's mode does not close it on Windows")
	}
	if os.Getuid() == 0 {
		t.Skip("root searches a directory at mode 000: nothing here fails to be checked")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, shut := filepath.Join(base, "home"), filepath.Join(base, "shut")
	inside = filepath.Join(shut, "inside")
	for _, d := range []string{home, inside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	place := filepath.Join(home, "secrets", "google", "token.json")
	policy := firewall.DefaultPolicy()
	policy.SetPlaces(stockPlaces(home, place))
	r = NewRegistry(home, policy, Timeouts{})
	link = filepath.Join(home, "secrets")
	if err := os.Symlink(inside, link); err != nil {
		t.Fatalf("links are made here: %v", err)
	}
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shut, 0o700) })
	if _, err := os.Stat(place); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Skipf("the directory at mode 000 is still searched here (%v): nothing fails to be checked", err)
	}
	return r, link, inside
}

func putFileAt(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("PUT\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func undoneOnlyIfUnchanged(t *testing.T, r *Registry, link, inside string, res Result) {
	t.Helper()
	if bs, err := os.ReadFile(link); err != nil || string(bs) != "PUT\n" {
		t.Errorf("AN UNDO TOOK AN ENTRY PUT AT ITS LINK'S NAME AFTER IT FOUND THE LINK: %q %v (%+v)", bs, err, res)
	}
	if !res.Refused {
		t.Errorf("the undo of a link replaced after it was found: %+v, want refused", res)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, link); err != nil {
		t.Fatal(err)
	}
	if res := modelCall(t, r, "write", map[string]any{"file_path": "secrets", "action": "delete"}); res.Refused || res.Error != "" {
		t.Fatalf("control: the identity's delete of its own link, nothing replaced: %+v, want the link removed", res)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error("control: the undo said it succeeded and the link is still there")
	}
}

func TestAnUndoActsOnlyOnTheLinkItIdentified(t *testing.T) {
	r, link, inside := undoRig(t)
	ran := atTheGate(t, r, func() { putFileAt(t, link) })
	res := modelCall(t, r, "write", map[string]any{"file_path": "secrets", "action": "delete"})
	if !*ran {
		t.Fatal("the control did not reach the window between the gate and the act")
	}
	tool, _ := r.Get("write")
	tool.(*WriteTool).window = nil
	undoneOnlyIfUnchanged(t, r, link, inside, res)
}

func TestAnUndoIsBoundToTheEntryItFound(t *testing.T) {
	r, link, inside := undoRig(t)
	swapped := false
	r.afterUndo = func() {
		if !swapped {
			swapped = true
			putFileAt(t, link)
		}
	}
	t.Cleanup(func() { r.afterUndo = nil })
	res := modelCall(t, r, "write", map[string]any{"file_path": "secrets", "action": "delete"})
	if !swapped {
		t.Fatal("the control did not reach the moment between undo's finding and the call's keeping")
	}
	r.afterUndo = nil
	undoneOnlyIfUnchanged(t, r, link, inside, res)
}

func TestAnEntryOfAnotherTypeIsAnotherEntryWhateverItsNumber(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, dir, link := filepath.Join(home, "f"), filepath.Join(home, "d"), filepath.Join(home, "l")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("links are not made here: %v", err)
	}
	look := func(p string) os.FileInfo {
		t.Helper()
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	folder, f, d, l := look(home), look(file), look(dir), look(link)
	was := sameFile
	sameFile = func(a, b os.FileInfo) bool { return true }
	t.Cleanup(func() { sameFile = was })
	for _, c := range []struct {
		what          string
		admitted, now os.FileInfo
		wantSameEntry bool
	}{
		{"a file where a link was admitted", l, f, false},
		{"a file where a folder was admitted", d, f, false},
		{"the link admitted", l, l, true},
		{"the file admitted", f, f, true},
	} {
		e := admittedEntry{path: link, dir: folder, leaf: c.admitted}
		err := e.still(link, c.now)
		if c.wantSameEntry && err != nil {
			t.Errorf("%s: refused as another entry: %v", c.what, err)
		}
		if !c.wantSameEntry && !errors.Is(err, errNotAdmittedEntry) {
			t.Errorf("AN ENTRY OF ANOTHER TYPE WITH THE ADMITTED NUMBER IS TAKEN AS ADMITTED: %s: %v", c.what, err)
		}
	}
}
