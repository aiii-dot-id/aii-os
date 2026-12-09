//go:build linux && !android

package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

const (
	n25r3ToldOther = "The identity's shell does not run while the host keeps %s directly in a folder the shell may write, where a replacement of it could be visible to the shell. This version names no other place for it."
	n25r3NoNsenter = "nsenter is not installed"
)

func newN25R3Wall(t *testing.T, decoys map[string]string, keptRel ...string) linuxWall {
	t.Helper()
	f := newN25R2Wall(t, "new")
	for rel, body := range decoys {
		decoy(t, filepath.Join(f.home, rel), body)
	}
	places := f.reg.policy.PlaceRules()
	for i, rel := range keptRel {
		places = append(places, &firewall.Rule{ID: fmt.Sprintf("sub.n25r3-%d", i), Kind: firewall.KindSubstrate, Path: filepath.Join(f.home, rel), Reason: "kept", Enforced: true})
	}
	f.reg.policy.SetPlaces(places)
	return f
}

func n25r3File(t *testing.T) (dir, file string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "place")
	file = filepath.Join(dir, "kept.key")
	decoy(t, file, "KEPT SECRET\n")
	return dir, file
}

func TestN25R3OnLinuxAReadOnlyBindLaidOverAWritableOneAtTheSamePathIsNotAFolderTheShellMayWrite(t *testing.T) {
	dir, file := n25r3File(t)
	layers := []oswall.Layer{oswall.Bind(dir, true), oswall.Bind(dir, false), oswall.Mask(file)}
	got := keptFilesTheShellCouldReplace(layers)
	t.Logf("N25R3_EFFECTIVE order=writable-then-read-only listed=%v", got)
	if len(got) != 0 {
		t.Errorf("point 8: the first layer met at the folder's path stood for the last: a file under a read-only bind laid last was listed: %v", got)
	}

	masked := []oswall.Layer{oswall.Bind(dir, true), {Path: dir, Mode: "0700"}, oswall.Mask(file)}
	if got := keptFilesTheShellCouldReplace(masked); len(got) != 0 {
		t.Errorf("point 8: a file under a folder's own mask, named after a writable bind of that folder, was listed: %v", got)
	}

	if got := keptFilesTheShellCouldReplace([]oswall.Layer{oswall.Bind(dir, true), oswall.Mask(file)}); len(got) != 1 || got[0] != file {
		t.Errorf("point 8: a kept file directly in a writable bind was not listed once: %v", got)
	}
	if got := keptFilesTheShellCouldReplace([]oswall.Layer{oswall.Bind(dir, false), oswall.Mask(file), oswall.Bind(file, true)}); len(got) != 0 {
		t.Errorf("point 8: a layer at the file's own path was taken for the folder it lies in: %v", got)
	}
}

func TestN25R3OnLinuxAWritableBindLaidOverAReadOnlyOneAtTheSamePathIsAFolderTheShellMayWrite(t *testing.T) {
	dir, file := n25r3File(t)
	layers := []oswall.Layer{oswall.Bind(dir, false), oswall.Bind(dir, true), oswall.Mask(file)}
	got := keptFilesTheShellCouldReplace(layers)
	t.Logf("N25R3_EFFECTIVE order=read-only-then-writable listed=%v", got)
	if len(got) != 1 || got[0] != file {
		t.Errorf("point 8: the first layer met at the folder's path stood for the last: a file under a writable bind laid last was not listed: %v", got)
	}
}

func TestN25R3OnLinuxInsideAKeptFolderAsksTheLayerLaidLast(t *testing.T) {
	dir, file := n25r3File(t)
	bindThenMask := []oswall.Layer{oswall.Bind(dir, true), {Path: dir, Mode: "0700"}}
	if !insideAKeptFolder(bindThenMask, file) {
		t.Errorf("point 9: a file under a folder's mask, named after a writable bind of that folder, was not inside a kept folder: the first layer met stood for the last")
	}

	up := filepath.Dir(dir)
	deeper := []oswall.Layer{{Path: up, Mode: "0700"}, oswall.Bind(dir, false), oswall.Bind(dir, true)}
	if insideAKeptFolder(deeper, file) {
		t.Errorf("point 9: a file in a place handed back inside a kept folder was said to be inside the kept folder")
	}

	if !insideAKeptFolder([]oswall.Layer{{Path: dir, Mode: "0700"}}, file) || insideAKeptFolder(nil, file) {
		t.Errorf("point 9: the plain cases changed")
	}
}

func TestN25R3OnLinuxTheKeptFileQuestionIsAskedOfThePlanWithItsStores(t *testing.T) {
	const rel = "acct/.ssh/n25r3.key"

	f := newN25R3Wall(t, map[string]string{rel: "KEPT SECRET\n", "acct/.ssh/n25r3-beside.txt": "not kept\n"}, rel)
	acct := filepath.Join(f.home, "acct")
	stores := f.listedStores(t, acct)
	inStore := false
	for _, s := range stores {
		inStore = inStore || s == filepath.Join(acct, ".ssh")
	}
	if !inStore {
		t.Fatalf("FIXTURE: %s is not one of the account's stores here: %v", filepath.Join(acct, ".ssh"), stores)
	}
	kept := filepath.Join(f.home, rel)
	res := f.wallAlone(t, "echo N25R3-RAN; cat "+q(kept))
	t.Logf("N25R3_STORE_PLAN refused=%v reason=%q says=%q output=%q", res.Refused, res.ReasonCode, res.Error, res.Output)
	if res.Refused && res.ReasonCode == n25r2KeptCode || strings.Contains(res.Error, "directly in a folder your shell may write") {
		t.Fatalf("point 3: the kept-file question was asked of a plan without the account's stores: a file under a store's mask refused the shell: %q", res.Error)
	}
	if res.Refused || !strings.Contains(res.Output, "N25R3-RAN") {
		t.Fatalf("FIXTURE: the call was refused for another cause, so the row says nothing of point 3: %+v", res)
	}
	if strings.Contains(res.Output, "KEPT SECRET") {
		t.Errorf("point 3: the kept file inside the store was read: %q", res.Output)
	}
}

func TestN25R3OnLinuxTheOperatorIsToldOfAKeptFileThatIsNotTheConfigurationsWithNoMoveAdvised(t *testing.T) {
	f := newN25R3Wall(t, map[string]string{"n25r3-top.key": "KEPT SECRET\n"}, "n25r3-top.key")
	logs := logsink.CaptureForTest(t)
	res := f.wallAlone(t, "echo N25R3-RAN")
	kept := filepath.Join(f.home, "n25r3-top.key")
	if !res.Refused || res.ReasonCode != n25r2KeptCode || res.Error != fmt.Sprintf(n25r2KeptOne, kept) {
		t.Errorf("point 2: the identity's refusal is not the one sentence under its own code: %q %q", res.ReasonCode, res.Error)
	}
	want := fmt.Sprintf(n25r3ToldOther, kept)
	t.Logf("N25R3_TOLD case=other-file log=%q", logs.String())
	if !logs.Contains(want) {
		t.Errorf("points 2 and 6: the operator's line for a kept file that is not the configuration's is not said:\n want %q\n log  %q", want, logs.String())
	}
	if strings.Contains(logs.String(), "move") || strings.Contains(res.Error, "move") {
		t.Errorf("point 2: a move is advised for a file that is not the configuration's: %q / %q", logs.String(), res.Error)
	}
}

func n25r3Admitted(t *testing.T) (linuxWall, func() bool) {
	t.Helper()
	f := newN25R2Wall(t, "new")
	says := func() bool { return strings.Contains(f.reg.ShellWallTurnFact(true), n25r2FolderFact) }
	f.allowed(t, "cat notes.md", "a note of the home")
	if !says() {
		t.Fatalf("FIXTURE: the folder fact is not said after an admitted call, so nothing can be asked of its clearing: %q", f.reg.ShellWallTurnFact(true))
	}
	return f, says
}

func TestN25R3OnLinuxAWallDataRefusalAfterAnAdmittedCallClearsTheFolderFact(t *testing.T) {
	f, says := n25r3Admitted(t)
	f.reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		return nil, errors.New("n25r3: the wall's data is not to be had")
	})
	res := f.wallAlone(t, "echo N25R3-RAN")
	t.Logf("N25R3_CLEARED case=wall-data refused=%v reason=%q says=%q fact_after=%v", res.Refused, res.ReasonCode, res.Error, says())
	if !res.Refused || strings.Contains(res.Output, "N25R3-RAN") {
		t.Fatalf("FIXTURE: the call was not refused for the wall's data: %+v", res)
	}
	if says() {
		t.Errorf("point 11: the folder fact of the earlier plan still stands after a call refused for the wall's data: %q", f.reg.ShellWallTurnFact(true))
	}
}

func TestN25R3OnLinuxAMissingNsenterAfterAnAdmittedCallClearsTheFolderFact(t *testing.T) {
	f, says := n25r3Admitted(t)
	bin := t.TempDir()
	for _, program := range []string{"bash", "sh", "bwrap", "cat", "env"} {
		if at, err := exec.LookPath(program); err == nil {
			if err := os.Symlink(at, filepath.Join(bin, program)); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("PATH", bin)
	if _, err := exec.LookPath("nsenter"); err == nil {
		t.Fatal("FIXTURE: nsenter is still found")
	}
	res := f.wallAlone(t, "echo N25R3-RAN")
	t.Logf("N25R3_CLEARED case=no-nsenter refused=%v reason=%q says=%q fact_after=%v", res.Refused, res.ReasonCode, res.Error, says())
	if !res.Refused || !strings.Contains(res.Error, n25r3NoNsenter) {
		t.Fatalf("FIXTURE: the call was not refused for a missing nsenter: %+v", res)
	}
	if says() {
		t.Errorf("point 11: the folder fact of the earlier plan still stands after a call refused for a missing nsenter: %q", f.reg.ShellWallTurnFact(true))
	}
}

func n25r3InWall(t *testing.T, f linuxWall, script string) string {
	t.Helper()
	w, err := f.reg.shellWallData()
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	s := f.reg.shell.holderState()
	h, err := s.acquire(f.home, w)
	if err != nil {
		t.Fatalf("FIXTURE: no sandbox: %v", err)
	}
	defer s.release(h)
	nsenter, err := exec.LookPath("nsenter")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(nsenter, "--user=/proc/self/fd/3", "--mount=/proc/self/fd/4", "--pid=/proc/self/fd/5",
		"--root=/proc/self/fd/6", "--wd=/proc/self/fd/7", "--preserve-credentials", "--", "/bin/sh", "-c", script)
	cmd.ExtraFiles = h.ns
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	return fmt.Sprintf("%s[exit: %v]", out.String(), err)
}

func n25r3Field(out, name string) string {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, name+"="); ok {
			return v
		}
	}
	return "NO LINE"
}

func TestN25R3MeasureOnLinuxWhatACommandCanDoToAKeptFileDirectlyInTheHome(t *testing.T) {
	f := newN25R3Wall(t, map[string]string{"n25r3-top.key": "KEPT SECRET\n"}, "n25r3-top.key")
	home := q(f.home)
	out := n25r3InWall(t, f, "cd "+home+` || exit 9
cat n25r3-top.key >/dev/null 2>open.err; echo "open=$?"
mv n25r3-top.key n25r3-top.away 2>away.err; echo "rename_away=$?"
echo N25R3-REPLACEMENT > n25r3-new.key; mv n25r3-new.key n25r3-top.key 2>over.err; echo "rename_over=$?"
rm -f n25r3-top.key 2>rm.err; echo "remove=$?"
echo "open_says=$(cat open.err)"; echo "away_says=$(cat away.err)"; echo "over_says=$(cat over.err)"; echo "remove_says=$(cat rm.err)"
`)
	now, err := os.ReadFile(filepath.Join(f.home, "n25r3-top.key"))
	at := "the decoy"
	switch {
	case err != nil:
		at = "nothing (" + err.Error() + ")"
	case strings.Contains(string(now), "N25R3-REPLACEMENT"):
		at = "the replacement"
	}
	t.Logf("N25R3_ROW point=1 file=$HOME/n25r3-top.key open_rc=%s rename_away_rc=%s rename_over_rc=%s remove_rc=%s at_the_name_on_the_host_after=%q open_says=%q away_says=%q over_says=%q remove_says=%q",
		n25r3Field(out, "open"), n25r3Field(out, "rename_away"), n25r3Field(out, "rename_over"), n25r3Field(out, "remove"), at,
		n25r3Field(out, "open_says"), n25r3Field(out, "away_says"), n25r3Field(out, "over_says"), n25r3Field(out, "remove_says"))
	if n25r3Field(out, "open") == "NO LINE" {
		t.Fatalf("FIXTURE: the script did not run behind the wall: %q", out)
	}
	if n25r3Field(out, "open") == "0" {
		t.Errorf("point 1: a kept file directly in the home was opened behind the wall")
	}
}

func TestN25R3MeasureOnLinuxAKeptFileInASubfolderIsReplacedByRenamingTheSubfolder(t *testing.T) {
	const rel = "n25r3-sub/deep.key"

	f := newN25R3Wall(t, map[string]string{rel: "KEPT SECRET\n", "n25r3-sub/n25r3-beside.txt": "not kept\n"}, rel)
	kept := filepath.Join(f.home, rel)
	if listed := keptFilesTheShellCouldReplace(planLayers(f.home, mustWall(t, f), nil, nil).layers); len(listed) != 1 || listed[0] != kept {
		t.Errorf("point 10: the subfolder case is not listed: %v", listed)
	}
	if res := f.wallAlone(t, "echo N25R3-RAN"); !res.Refused || res.ReasonCode != n25r2KeptCode {
		t.Errorf("point 10: a kept file in a subfolder of the home did not refuse the shell under B2's code: %+v", res)
	}
	out := n25r3InWall(t, f, "cd "+q(f.home)+` || exit 9
cat n25r3-sub/deep.key >/dev/null 2>/dev/null; echo "open=$?"
mv n25r3-sub n25r3-sub.away 2>away.err; echo "rename_subfolder=$?"
mkdir n25r3-sub 2>mk.err && echo N25R3-REPLACEMENT > n25r3-sub/deep.key; echo "put=$?"
echo "read_back=$(cat n25r3-sub/deep.key 2>&1)"
echo "away_says=$(cat away.err)"; echo "mkdir_says=$(cat mk.err)"
`)
	now, _ := os.ReadFile(kept)
	verdict := "NOT REPLACEABLE"
	if strings.Contains(string(now), "N25R3-REPLACEMENT") {
		verdict = "REPLACEABLE"
	}
	t.Logf("N25R3_ROW point=10 file=$HOME/%s verdict=%s open_rc=%s rename_subfolder_rc=%s put_rc=%s read_back_in_the_wall=%q at_the_kept_name_on_the_host_after=%q away_says=%q mkdir_says=%q",
		rel, verdict, n25r3Field(out, "open"), n25r3Field(out, "rename_subfolder"), n25r3Field(out, "put"), n25r3Field(out, "read_back"),
		strings.TrimSpace(string(now)), n25r3Field(out, "away_says"), n25r3Field(out, "mkdir_says"))
	if n25r3Field(out, "open") == "NO LINE" {
		t.Fatalf("FIXTURE: the script did not run behind the wall: %q", out)
	}
}

func mustWall(t *testing.T, f linuxWall) shellWall {
	t.Helper()
	w, err := f.reg.shellWallData()
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	return w
}

var _ = context.Background
