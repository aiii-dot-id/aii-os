package test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func copyIfDirExists(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	info, err := os.Stat(srcDir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("%s is not a directory", srcDir)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		src := filepath.Join(srcDir, e.Name())
		dst := filepath.Join(dstDir, e.Name())
		if e.IsDir() {
			copyIfDirExists(t, src, dst)
			continue
		}
		raw, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func resolveGoBinForSelection(t *testing.T) string {
	t.Helper()
	if goBin := os.Getenv("AII_GO"); goBin != "" {
		return goBin
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go on PATH and AII_GO unset")
	}
	return goBin
}

func runShippedGuardsIn(t *testing.T, dir string) (int, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("test/guards.sh is a POSIX shell script; Windows runs it through Git's sh in the native recipe, not here")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	goBin := resolveGoBinForSelection(t)
	root := repoRoot(t)
	for _, name := range []string{"guards.sh", "toolchain.sh"} {
		src, err := os.ReadFile(filepath.Join(root, "test", name))
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, filepath.Join("test", name), string(src))
		if err := os.Chmod(filepath.Join(dir, "test", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyIfDirExists(t, filepath.Join(root, "test", "testselect"), filepath.Join(dir, "test", "testselect"))

	cmd := exec.Command("sh", filepath.Join(dir, "test", "guards.sh"))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "AII_GO="+goBin, "GOWORK=off", "GOFLAGS=")
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running test/guards.sh: %v\n%s", err, out)
	}
	return code, string(out)
}

func initSelectionRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "config", "user.name", "fixture")
	git(t, dir, "config", "user.email", "fixture@example.invalid")
	write(t, dir, "go.mod", "module fixture\n\ngo 1.21\n")
	return dir
}

func TestGuardsSelectionIgnoresDecoysInStringsAndComments(t *testing.T) {
	dir := initSelectionRepo(t)
	write(t, dir, "guards_fixture_test.go", `package fixture

import "testing"

const decoyRaw = `+"`"+`
// guard:tree
func TestDecoyRawString(t *testing.T) {}
`+"`"+`

/*
// guard:tree
func TestDecoyBlockComment(t *testing.T) {}
*/

// guard:tree
func TestRealGuard(t *testing.T) {
	_ = decoyRaw
}
`)
	code, out := runShippedGuardsIn(t, dir)
	if code != 0 || !strings.Contains(out, "GUARDS_PASS") {
		t.Fatalf("guards.sh failed on valid marked test with decoys (exit %d):\n%s", code, out)
	}
	if !strings.Contains(out, "TestRealGuard") {
		t.Fatalf("guards.sh did not report real marked test:\n%s", out)
	}
	for _, decoy := range []string{"TestDecoyRawString", "TestDecoyBlockComment"} {
		if strings.Contains(out, decoy) {
			t.Errorf("guards.sh selected decoy %s from string/comment:\n%s", decoy, out)
		}
	}
}

func TestGuardsRefusesBuildExcludedOrAbsentSelectedTest(t *testing.T) {
	t.Run("build_excluded_only_file_is_not_selected_as_ok", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "doc.go", "package fixture\n")
		write(t, dir, "excluded_test.go", `//go:build neverbuilt

package fixture

import "testing"

// guard:tree
func TestExcludedGuard(t *testing.T) {}
`)
		code, out := runShippedGuardsIn(t, dir)
		if code == 0 || strings.Contains(out, "GUARDS_PASS") {
			t.Fatalf("guards.sh passed with only a build-excluded marked test (exit %d):\n%s", code, out)
		}
		if strings.Contains(out, "guards: ok") {
			t.Errorf("guards.sh printed ok for build-excluded test:\n%s", out)
		}
		if !strings.Contains(out, "no test in the active build carries // guard:tree") {
			t.Errorf("guards.sh did not report empty active-build selection refusal:\n%s", out)
		}
	})

	t.Run("selected_test_absent_from_execution_refuses", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "absent_test.go", `package fixture

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Deliberately exits 0 without running any selected test.
	os.Exit(0)
}

// guard:tree
func TestNeverExecutedGuard(t *testing.T) {}
`)
		code, out := runShippedGuardsIn(t, dir)
		if code == 0 || strings.Contains(out, "GUARDS_PASS") {
			t.Fatalf("guards.sh accepted exit 0 when selected TestNeverExecutedGuard never ran (exit %d):\n%s", code, out)
		}
		if !strings.Contains(out, "TestNeverExecutedGuard") {
			t.Errorf("refusal did not name absent test TestNeverExecutedGuard:\n%s", out)
		}
	})
}

func TestGuardsRefusesSelectedTestThatSkips(t *testing.T) {
	dir := initSelectionRepo(t)
	write(t, dir, "skip_test.go", `package fixture

import "testing"

// guard:tree
func TestSkippedGuard(t *testing.T) {
	t.Skip("skipped on purpose")
}
`)
	code, out := runShippedGuardsIn(t, dir)
	if code == 0 || strings.Contains(out, "GUARDS_PASS") {
		t.Fatalf("guards.sh passed a skipped guard test (exit %d):\n%s", code, out)
	}
	if !strings.Contains(out, "TestSkippedGuard") {
		t.Errorf("refusal did not name skipped test TestSkippedGuard:\n%s", out)
	}
}

const wallSetprivShim = `#!/bin/sh
while [ $# -gt 0 ]; do
	case "$1" in
		--reuid=*|--regid=*|--clear-groups) shift ;;
		*) break ;;
	esac
done
exec "$@"
`

func runShippedWallIn(t *testing.T, dir string) (int, string) {
	t.Helper()
	return runShippedWallWith(t, dir, nil, "", nil)
}

func wallSeam(seams ...string) []string {
	return []string{"AII_HANDOVER_SEAM=" + strings.Join(seams, ",")}
}

func wallControl(t *testing.T, wallTest string, shims map[string]string, env []string) (code int, out, wallDir string) {
	t.Helper()
	dir := initSelectionRepo(t)
	write(t, dir, "internal/tools/wall_linux_test.go", wallTest)
	alloc := wallAlloc(t)
	code, out = runShippedWallWith(t, dir, shims, alloc, env)
	entries, err := os.ReadDir(alloc)
	if err != nil {
		t.Fatal(err)
	}
	switch len(entries) {
	case 0:
	case 1:
		wallDir = filepath.Join(alloc, entries[0].Name())
	default:
		t.Fatalf("run_wall.sh left %d folders in its TMPDIR %s, want at most one", len(entries), alloc)
	}
	return code, out, wallDir
}

func wallAlloc(t *testing.T) string {
	t.Helper()
	alloc, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return alloc
}

func wallRemovals(t *testing.T) (string, []string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "removals.log")
	return log, []string{"AII_HANDOVER_SEAM_LOG=" + log}
}

func noRecursiveRemoval(t *testing.T, log string) string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the removal log cannot be read: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.HasPrefix(line, "removeall ") {
			t.Errorf("a recursive removal ran after the hand-over: %s", line)
		}
	}
	return string(raw)
}

const wallLeavesAFile = `package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOnLinuxLeavesAFile(t *testing.T) {
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "left-by-the-worker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Log(%s)
}
`

func TestRunWallKeepsAHomeTheWorkerLeftFull(t *testing.T) {
	decoy := t.TempDir()
	if err := os.WriteFile(filepath.Join(decoy, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	line := strconv.Quote("wall: " + decoy + ": rmdir of home exited 1; what is left of it is kept")
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, line), nil, wallSeam("home-left-full"))
	if code == 0 || wallDir == "" || !strings.Contains(out, "wall: "+wallDir+": rmdir of home exited 1") || !strings.Contains(out, "wall: rmdir of "+wallDir+" exited 1") || !strings.Contains(out, "what is left of it is kept") {
		t.Fatalf("run_wall.sh with a home left full: exit %d, folder %q; want a failure that keeps and names that folder:\n%s", code, wallDir, out)
	}
	if _, err := os.Lstat(filepath.Join(wallDir, "home", "left-by-the-worker")); err != nil {
		t.Fatalf("the kept home no longer holds the worker's file: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(decoy, "keep")); err != nil {
		t.Fatalf("the decoy the output named was touched: %v", err)
	}
}

func TestRunWallFailsOnAFailedEmptyingStep(t *testing.T) {
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, wallSeam("empty-fails-after"))
	if code == 0 || wallDir != "" || !strings.Contains(out, ": the worker's emptying step exited 1") {
		t.Fatalf("run_wall.sh with a failed emptying step: exit %d, folder %q left; want a failure naming the step, and no folder left:\n%s", code, wallDir, out)
	}
}

func TestRunWallKeepsAHomeASilentRmdirRefused(t *testing.T) {
	log, env := wallRemovals(t)
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, append(wallSeam("rmdir-home-fails"), env...))
	if code == 0 || wallDir == "" || !strings.Contains(out, "wall: "+wallDir+": rmdir of home exited 1") {
		t.Fatalf("run_wall.sh with a failed rmdir: exit %d, folder %q; want a failure keeping and naming it:\n%s", code, wallDir, out)
	}
	if fi, err := os.Lstat(filepath.Join(wallDir, "home")); err != nil || !fi.IsDir() {
		t.Fatalf("home was not kept: %v", err)
	}
	if raw := noRecursiveRemoval(t, log); !strings.Contains(raw, "unlink tools.test\n") {
		t.Errorf("root did not unlink its own test binary by name:\n%s", raw)
	}
}

func TestRunWallFailsOnAFileOfItsOwnThatWillNotGo(t *testing.T) {
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, wallSeam("unlink-fails"))
	if code == 0 || wallDir == "" || !strings.Contains(out, "rm -f of "+filepath.Join(wallDir, "tools.test")+" exited 1") {
		t.Fatalf("run_wall.sh with an unlink that fails: exit %d, folder %q; want a failure naming the file:\n%s", code, wallDir, out)
	}
	if _, err := os.Lstat(filepath.Join(wallDir, "home")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("home is still there: %v", err)
	}
}

func TestRunWallTakesAFailedChownForAHandOver(t *testing.T) {
	log, env := wallRemovals(t)
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, append(wallSeam("chown-changes-then-fails"), env...))
	if code == 0 || wallDir != "" || !strings.Contains(out, "wall: planted: chown-changes-then-fails") {
		t.Fatalf("run_wall.sh with a chown that fails after a change: exit %d, folder %q left; want a failure and every step's removal:\n%s", code, wallDir, out)
	}
	if raw := noRecursiveRemoval(t, log); !strings.Contains(raw, "unlink tools.test\n") || !strings.Contains(raw, "rmdir home\n") {
		t.Fatalf("root did not remove home by rmdir and unlink its own test binary by name after the failed chown:\n%s", raw)
	}
}

func TestRunWallKeepsAHomeWhoseIdentityReadFailed(t *testing.T) {
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, wallSeam("home-ident-unreadable"))
	if code == 0 || wallDir == "" || !strings.Contains(out, "wall: "+wallDir+": home's identity could not be read") {
		t.Fatalf("run_wall.sh with a failed identity read: exit %d, folder %q; want a failure keeping and naming it:\n%s", code, wallDir, out)
	}
	if fi, err := os.Lstat(filepath.Join(wallDir, "home")); err != nil || !fi.IsDir() {
		t.Fatalf("home was not kept: %v", err)
	}
}

func TestRunWallRefusesAnOwnerReadThatFailed(t *testing.T) {
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, wallSeam("owner-read-fails"))
	if code == 0 || wallDir == "" || !strings.Contains(out, "wall: the owner of "+wallDir+" could not be read") {
		t.Fatalf("run_wall.sh with a failed owner read: exit %d, folder %q; want it to end at that read:\n%s", code, wallDir, out)
	}
	if entries, err := os.ReadDir(wallDir); err != nil || len(entries) != 0 {
		t.Fatalf("the stage made %v in its folder before ending (%v), want nothing", entries, err)
	}
}

func TestRunWallRefusesAScratchFolderHoldingANewlineName(t *testing.T) {
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, wallSeam("stage-not-empty"))
	if code == 0 || wallDir == "" || !strings.Contains(out, "wall: "+wallDir+", just made, is not known to be empty") {
		t.Fatalf("run_wall.sh with a scratch folder holding a newline name: exit %d; want it to end at the check:\n%s", code, out)
	}
	if entries, err := os.ReadDir(wallDir); err != nil || len(entries) != 1 || entries[0].Name() != "\n" {
		t.Fatalf("the folder was changed: %v (%v)", entries, err)
	}
}

func TestRunWallFailsOnAFailedChmodInTheEmptyingStep(t *testing.T) {
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, wallSeam("empty-chmod-fails"))
	if code == 0 || wallDir != "" || !strings.Contains(out, ": the worker's emptying step exited 1") {
		t.Fatalf("run_wall.sh with a failed chmod: exit %d, folder %q left; want a failure naming the step, and no folder left:\n%s", code, wallDir, out)
	}
}

func TestRunWallKeepsTheBuildsExitAndLeavesNothingAfterAPartialBuild(t *testing.T) {
	goBin := resolveGoBinForSelection(t)
	partial := filepath.Join(t.TempDir(), "go")
	body := "#!/bin/sh\nif [ \"$1\" = test ] && [ \"$2\" = -c ] && [ \"$3\" = -o ]; then printf partial > \"$4\"; exit 3; fi\nexec " + strconv.Quote(goBin) + " \"$@\"\n"
	if err := os.WriteFile(partial, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, []string{"AII_GO=" + partial})
	if code != 3 || wallDir != "" || !strings.Contains(out, "wall: the build of ./internal/tools failed: 3") {
		t.Fatalf("a build that leaves part of its output and exits 3: exit %d, folder %q; want exit 3 and no folder:\n%s", code, wallDir, out)
	}
}

func TestRunWallKeepsAFolderThatChangedAsItsCleanUpBegins(t *testing.T) {
	for _, act := range []string{"replace", "move", "fail"} {
		t.Run(act, func(t *testing.T) {
			dir := initSelectionRepo(t)
			write(t, dir, "internal/tools/wall_linux_test.go", fmt.Sprintf(wallLeavesAFile, `"left"`))
			alloc := wallAlloc(t)
			seam := wallSeam("stage-swap-early=" + act)
			if act == "fail" {
				seam = wallSeam("stage-ident-unreadable-early")
			}
			code, out := runShippedWallWith(t, dir, nil, alloc, seam)
			es, err := os.ReadDir(alloc)
			if err != nil {
				t.Fatal(err)
			}
			var made, name string
			for _, e := range es {
				switch {
				case strings.HasSuffix(e.Name(), ".moved"):
					made = filepath.Join(alloc, e.Name())
					name = strings.TrimSuffix(made, ".moved")
				case act == "fail":
					made, name = filepath.Join(alloc, e.Name()), filepath.Join(alloc, e.Name())
				}
			}
			if made == "" {
				t.Fatalf("the planted fault did not act (TMPDIR holds %v):\n%s", es, out)
			}
			want := map[string]string{
				"replace": "wall: " + name + " is not the folder made for this run (now ",
				"move":    "wall: the identity of " + name + " could not be read: ",
				"fail":    "wall: the identity of " + name + " could not be read: planted; it is kept, and nothing is removed",
			}[act]
			if code == 0 || !strings.Contains(out, want) || !strings.Contains(out, "--- PASS: TestOnLinuxLeavesAFile") {
				t.Fatalf("the stage's folder %s at its clean-up: exit %d; want the wall's test passed and the stage failed with %q:\n%s", act, code, want, out)
			}
			for _, f := range []string{"home", "tools.test", "handover"} {
				if _, err := os.Lstat(filepath.Join(made, f)); err != nil {
					t.Errorf("the folder made for the run lost %s: %v", f, err)
				}
			}
			if act == "replace" {
				if left, err := os.ReadDir(name); err != nil || len(left) != 0 {
					t.Fatalf("the folder at the stage's name was touched: %v (%v)", left, err)
				}
			}
		})
	}
}

func TestRunWallRemovesNoReplacementOfItsNameButAnEmptyOne(t *testing.T) {
	for _, kind := range []string{"replace", "holding-a-file"} {
		t.Run(kind, func(t *testing.T) {
			dir := initSelectionRepo(t)
			write(t, dir, "internal/tools/wall_linux_test.go", fmt.Sprintf(wallLeavesAFile, `"left"`))
			alloc := wallAlloc(t)
			code, out := runShippedWallWith(t, dir, nil, alloc, wallSeam("stage-swap="+kind))
			es, err := os.ReadDir(alloc)
			if err != nil {
				t.Fatal(err)
			}
			var made, name string
			for _, e := range es {
				if strings.HasSuffix(e.Name(), ".moved") {
					made = filepath.Join(alloc, e.Name())
					name = strings.TrimSuffix(made, ".moved")
				}
			}
			if made == "" || !strings.Contains(out, "--- PASS: TestOnLinuxLeavesAFile") {
				t.Fatalf("the planted fault did not act (TMPDIR holds %v):\n%s", es, out)
			}
			if left, err := os.ReadDir(made); err != nil || len(left) != 0 {
				t.Fatalf("the folder made was not emptied through its handle: %v (%v)", left, err)
			}
			switch kind {
			case "replace":
				if code != 0 {
					t.Fatalf("an empty replacement: exit %d; want it removed and the stage passed:\n%s", code, out)
				}
				if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("the empty replacement is still at %s: %v", name, err)
				}
			case "holding-a-file":
				if code == 0 || !strings.Contains(out, "wall: rmdir of "+name+" exited 1") {
					t.Fatalf("a replacement holding a file: exit %d; want the stage failed naming it:\n%s", code, out)
				}
				if _, err := os.Lstat(filepath.Join(name, "kept")); err != nil {
					t.Fatalf("the replacement lost its file: %v", err)
				}
			}
		})
	}
}

func TestRunWallWorkerRefusesWhatItWasNotGiven(t *testing.T) {
	realOf := func(tool string) string {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		return strconv.Quote(p)
	}
	for _, c := range []struct {
		name  string
		shims func() map[string]string
		seam  string
		want  []string
	}{
		{"environment", func() map[string]string {
			return map[string]string{"env": "#!/bin/sh\nif [ \"$1\" = -i ]; then shift; exec " + realOf("env") + " -i AII_WALL_EXTRA=1 \"$@\"; fi\nexec " + realOf("env") + " \"$@\"\n"}
		}, "", []string{"wall: the worker environment holds more than it was given: AII_WALL_EXTRA"}},
		{"uid", nil, "enter-uid=4242", []string{"wall: refused to run as 4242:"}},
		{"groups read", nil, "enter-groups-unreadable", []string{"wall: the worker could not read its groups"}},
		{"groups", nil, "enter-group=4242", []string{"wall: refused to run as ", "4242", " (want "}},
		{"working folder", nil, "enter-cwd-other", []string{"wall: the worker works in 1:1, not the home handed over ("}},
		{"working folder read", nil, "enter-cwd-unreadable", []string{"wall: the worker could not read the identity of its working folder"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var shims map[string]string
			if c.shims != nil {
				shims = c.shims()
			}
			var env []string
			if c.seam != "" {
				env = wallSeam(c.seam)
			}
			code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), shims, env)
			if code == 0 || strings.Contains(out, "--- PASS: TestOnLinuxLeavesAFile") {
				t.Fatalf("a worker given a different %s: exit %d; want it refused before the test ran:\n%s", c.name, code, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Fatalf("a worker given a different %s: want %q in the refusal:\n%s", c.name, w, out)
				}
			}
			if wallDir != "" {
				t.Fatalf("the stage left %s", wallDir)
			}
		})
	}

	t.Run("nothing changed", func(t *testing.T) {
		code, out, wallDir := wallControl(t, fmt.Sprintf(wallLeavesAFile, `"left"`), nil, nil)
		if code != 0 || wallDir != "" || !strings.Contains(out, "--- PASS: TestOnLinuxLeavesAFile") {
			t.Fatalf("an unchanged worker: exit %d, folder %q; want a pass and no folder:\n%s", code, wallDir, out)
		}
	})
}

func TestRunWallRefusesAWorkerThatDidNotDropAsRoot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test/run_wall.sh runs on Linux only")
	}
	if os.Geteuid() != 0 {
		t.Skip("this control is for root: as an ordinary account the stage has no drop to refuse")
	}
	dir := initSelectionRepo(t)
	write(t, dir, "internal/tools/wall_linux_test.go", fmt.Sprintf(wallLeavesAFile, `"left"`))
	alloc, err := os.MkdirTemp("", "wall-root-control-*")
	if err != nil {
		t.Fatal(err)
	}
	if alloc, err = filepath.EvalSymlinks(alloc); err != nil {
		t.Fatal(err)
	}

	registered := filepath.Join(t.TempDir(), "removals.log")
	t.Cleanup(func() { removeKeptWallStage(t, alloc, registered) })
	code, out := runShippedWallAs(t, dir, map[string]string{"setpriv": wallSetprivShim}, alloc, append(wallSeam("home-holds-a-file"), "AII_HANDOVER_SEAM_LOG="+registered))
	if code == 0 || !strings.Contains(out, "wall: refused to run as 0:") || !strings.Contains(out, "(want 65534:65534:65534)") || strings.Contains(out, "--- PASS: TestOnLinuxLeavesAFile") {
		t.Fatalf("as root with a setpriv that does not drop: exit %d; want the worker refused before the test ran:\n%s", code, out)
	}
	es, err := os.ReadDir(alloc)
	if err != nil || len(es) != 1 {
		t.Fatalf("the stage left %v (%v), want its one folder kept", es, err)
	}
	stage := filepath.Join(alloc, es[0].Name())
	if !strings.Contains(out, "wall: the worker refused to empty "+filepath.Join(stage, "home")+" as 0:") || !strings.Contains(out, "the worker's emptying step exited 97") || !strings.Contains(out, "rmdir of home exited 1") {
		t.Fatalf("want the emptying step refused and home kept, named:\n%s", out)
	}
	if fi, err := os.Lstat(filepath.Join(stage, "home", "left-by-chown")); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("the worker's file in the kept home is gone or not a file: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(stage, "home", "left-by-chown")); err != nil || string(raw) != "planted\n" {
		t.Fatalf("the worker's file in the kept home was changed: %q, %v", raw, err)
	}
}

func removeKeptWallStage(t *testing.T, alloc, registered string) {
	t.Helper()
	raw, err := os.ReadFile(registered)
	if err != nil {
		t.Errorf("kept %s: the stage's register %s cannot be read: %v", alloc, registered, err)
		return
	}
	ids := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if what, id, ok := strings.Cut(line, " "); ok && (what == "stage" || what == "home") {
			if _, seen := ids[what]; seen {
				t.Errorf("kept %s: the register names more than one %s", alloc, what)
				return
			}
			ids[what] = id
		}
	}
	if ids["stage"] == "" || ids["home"] == "" {
		t.Errorf("kept %s: the register names no stage or no home:\n%s", alloc, raw)
		return
	}
	es, err := os.ReadDir(alloc)
	if err != nil || len(es) != 1 {
		t.Errorf("kept %s: it holds %v (%v), not the one stage", alloc, es, err)
		return
	}
	stagePath := filepath.Join(alloc, es[0].Name())
	stage, ok := bindFolder(t, stagePath, ids["stage"], func(name string) (os.FileInfo, error) { return os.Lstat(name) }, os.OpenRoot)
	if !ok {
		return
	}
	defer stage.Close()
	home, ok := bindFolder(t, "home", ids["home"], stage.Lstat, stage.OpenRoot)
	if !ok {
		return
	}
	defer home.Close()
	if left := entriesOf(t, home); !slices.Equal(left, []string{"left-by-chown"}) {
		t.Errorf("kept %s: home holds %q, not the planted file alone", stagePath, left)
		return
	}
	if fi, err := home.Lstat("left-by-chown"); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("kept %s: the planted file is not a file (%v)", stagePath, err)
		return
	}
	if raw, err := home.ReadFile("left-by-chown"); err != nil || string(raw) != "planted\n" {
		t.Errorf("kept %s: the planted file reads %q (%v)", stagePath, raw, err)
		return
	}
	if err := home.Remove("left-by-chown"); err != nil {
		t.Errorf("kept %s: %v", stagePath, err)
		return
	}
	if err := stage.Remove("home"); err != nil {
		t.Errorf("kept %s: %v", stagePath, err)
		return
	}
	for _, name := range entriesOf(t, stage) {
		if !slices.Contains([]string{"handover", "tools.test", "bin-list.txt"}, name) {
			t.Errorf("kept %s: it holds %q, which this control does not expect", stagePath, name)
			return
		}
		if fi, err := stage.Lstat(name); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("kept %s: %s is not a file (%v)", stagePath, name, err)
			return
		}
		if err := stage.Remove(name); err != nil {
			t.Errorf("kept %s: %v", stagePath, err)
			return
		}
	}
	if err := os.Remove(stagePath); err != nil {
		t.Errorf("kept %s: %v", stagePath, err)
		return
	}
	if err := os.Remove(alloc); err != nil {
		t.Errorf("kept %s: %v", alloc, err)
	}
}

func bindFolder(t *testing.T, name, id string, lstat func(string) (os.FileInfo, error), open func(string) (*os.Root, error)) (*os.Root, bool) {
	t.Helper()
	fi, err := lstat(name)
	if err != nil || !fi.IsDir() {
		t.Errorf("kept %s: not a folder (%v)", name, err)
		return nil, false
	}
	if got, ok := devIno(fi); !ok || got != id {
		t.Errorf("kept %s: it is not the folder registered when it was made (%s)", name, id)
		return nil, false
	}
	root, err := open(name)
	if err != nil {
		t.Errorf("kept %s: %v", name, err)
		return nil, false
	}
	held, err := root.Stat(".")
	if err != nil || !os.SameFile(fi, held) {
		root.Close()
		t.Errorf("kept %s: the folder opened is not the folder found (%v)", name, err)
		return nil, false
	}
	return root, true
}

func entriesOf(t *testing.T, root *os.Root) []string {
	t.Helper()
	d, err := root.Open(".")
	if err != nil {
		t.Errorf("kept %s: %v", root.Name(), err)
		return nil
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		t.Errorf("kept %s: %v", root.Name(), err)
	}
	slices.Sort(names)
	return names
}

func TestTheWallLauncherRunsOnlyTheProgramItIsGiven(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test/run_wall.sh runs on Linux only")
	}
	if os.Geteuid() == 0 {
		t.Skip("ROOT.handover: as root this control would hand a home to uid 65534, and the suite as root runs no real hand-over; it runs as an ordinary account")
	}
	helper := os.Getenv("AII_HANDOVER")
	if helper == "" {
		t.Fatal("AII_HANDOVER is not set: TestMain builds test/handover for the wall's controls")
	}
	raw, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}
	odd := filepath.Join(t.TempDir(), "a b'\"\nc")
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(odd, "handover")
	if err := os.WriteFile(copied, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	if copied, err = filepath.EvalSymlinks(copied); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	root := repoRoot(t)
	src, err := os.ReadFile(filepath.Join(root, "test", "run_wall.sh"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, env ...string) (int, string, string) {
		t.Helper()
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", fmt.Sprintf(wallLeavesAFile, `"left"`))
		write(t, dir, filepath.Join("test", "run_wall.sh"), string(src))
		copyIfDirExists(t, filepath.Join(root, "test", "testselect"), filepath.Join(dir, "test", "testselect"))
		alloc := wallAlloc(t)
		cmd := exec.Command("sh", filepath.Join(dir, "test", "run_wall.sh"))
		cmd.Dir = dir
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AII_HANDOVER=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "AII_GO="+resolveGoBinForSelection(t), "GOWORK=off", "GOFLAGS=", "TMPDIR="+alloc)
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		left, err := os.ReadDir(alloc)
		if err != nil {
			t.Fatal(err)
		}
		if len(left) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR:\n%s", left, out)
		}
		return code, string(out), alloc
	}
	t.Run("no program", func(t *testing.T) {
		code, out, _ := run(t)
		if code != 2 || !strings.Contains(out, "wall: AII_HANDOVER is not set") {
			t.Fatalf("run_wall.sh with no program: exit %d, want 2 and the refusal:\n%s", code, out)
		}
	})

	for _, name := range []string{"handover", "./handover"} {
		t.Run("the name "+name, func(t *testing.T) {
			bin := t.TempDir()
			marker := filepath.Join(bin, "ran")
			if err := os.WriteFile(filepath.Join(bin, "handover"), []byte("#!/bin/sh\n: > "+shellQuote(marker)+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			code, out, _ := run(t, "AII_HANDOVER="+name, "PATH="+bin+":"+os.Getenv("PATH"))
			if code != 2 || !strings.Contains(out, "wall: AII_HANDOVER names '"+name+"', not an absolute path") {
				t.Fatalf("run_wall.sh given %q: exit %d, want 2 and the refusal:\n%s", name, code, out)
			}
			if _, err := os.Lstat(marker); err == nil {
				t.Fatalf("run_wall.sh given %q ran the program on PATH", name)
			}
		})
	}
	t.Run("the program at an odd path", func(t *testing.T) {
		register := filepath.Join(t.TempDir(), "register")
		code, out, _ := run(t, "AII_HANDOVER="+copied, "AII_HANDOVER_SEAM_LOG="+register)
		if code != 0 {
			t.Fatalf("the wall stage failed: exit %d:\n%s", code, out)
		}

		if strings.Contains(out, "tool handover") || strings.Contains(out, "mode=") {
			t.Fatalf("the stage printed a tool or mode line of its own:\n%s", out)
		}
		reg, err := os.ReadFile(register)
		if err != nil || !strings.Contains(string(reg), "selfcopy "+sum+"\n") || strings.Count(string(reg), "selfcopy ") != 1 {
			t.Fatalf("the staged copy is not the file the stage was given (%v):\n%s", err, reg)
		}
	})
	for _, c := range []struct{ seam, says string }{
		{"self-read-fails", "wall: this program's own bytes cannot be read: planted"},
	} {
		t.Run(c.seam, func(t *testing.T) {
			code, out, _ := run(t, "AII_HANDOVER="+helper, "AII_HANDOVER_SEAM="+c.seam)
			if code != 1 || !strings.Contains(out, c.says) || strings.Contains(out, "=== RUN") {
				t.Fatalf("a stage whose %s: exit %d, want 1 before anything ran, saying %q:\n%s", c.seam, code, c.says, out)
			}
		})
	}
}

func wallUnpct(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", fmt.Errorf("%q is cut at byte %d", s, i)
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", err
		}
		b.WriteByte(byte(v))
		i += 2
	}
	return b.String(), nil
}

func runShippedWallWith(t *testing.T, dir string, shims map[string]string, tmpdir string, env []string) (int, string) {
	t.Helper()
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		t.Skip("ROOT.handover: as root this control would hand a home to uid 65534, and the suite as root runs no real hand-over; it runs as an ordinary account")
	}
	return runShippedWallAs(t, dir, shims, tmpdir, env)
}

func runShippedWallAs(t *testing.T, dir string, shims map[string]string, tmpdir string, env []string) (int, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("test/run_wall.sh runs on Linux only")
	}
	if os.Getenv("AII_HANDOVER") == "" {
		t.Fatal("AII_HANDOVER is not set: TestMain builds test/handover for the wall's controls")
	}
	goBin := resolveGoBinForSelection(t)
	root := repoRoot(t)
	src, err := os.ReadFile(filepath.Join(root, "test", "run_wall.sh"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, filepath.Join("test", "run_wall.sh"), string(src))
	if err := os.Chmod(filepath.Join(dir, "test", "run_wall.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	copyIfDirExists(t, filepath.Join(root, "test", "testselect"), filepath.Join(dir, "test", "testselect"))

	shimDir := t.TempDir()
	for name, body := range shims {
		if err := os.WriteFile(filepath.Join(shimDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cmd := exec.Command("sh", filepath.Join(dir, "test", "run_wall.sh"))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"AII_GO="+goBin,
		"GOWORK=off",
		"GOFLAGS=",
		"PATH="+shimDir+":"+os.Getenv("PATH"),
	)
	cmd.Env = append(cmd.Env, env...)
	if tmpdir != "" {
		cmd.Env = append(cmd.Env, "TMPDIR="+tmpdir)
	}
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running test/run_wall.sh: %v\n%s", err, out)
	}
	return code, string(out)
}

func TestRunWallIgnoresDecoyDeclarationsInStringsAndComments(t *testing.T) {
	dir := initSelectionRepo(t)
	write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import "testing"

const decoy = `+"`"+`
func TestOnLinuxDecoyRaw(t *testing.T) {}
`+"`"+`

/*
func TestOnLinuxDecoyComment(t *testing.T) {}
*/

func TestOnLinuxReal(t *testing.T) {
	_ = decoy
}
`)
	code, out := runShippedWallIn(t, dir)
	if code != 0 {
		t.Fatalf("run_wall.sh failed when *_linux_test.go contained decoy declarations (exit %d):\n%s", code, out)
	}
	if strings.Contains(out, "TestOnLinuxDecoyRaw") || strings.Contains(out, "TestOnLinuxDecoyComment") {
		t.Errorf("run_wall.sh included decoy declaration in inventory:\n%s", out)
	}
}

func TestRunWallIncludesBuiltTestsOutsideLinuxFilenameGlob(t *testing.T) {
	dir := initSelectionRepo(t)
	write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import "testing"

func TestOnLinuxFromLinuxFile(t *testing.T) {}
`)
	write(t, dir, "internal/tools/wall_extra_test.go", `//go:build linux

package tools

import "testing"

func TestOnLinuxFromBuildTaggedFile(t *testing.T) {}
`)
	code, out := runShippedWallIn(t, dir)
	if code != 0 {
		t.Fatalf("run_wall.sh failed when a real TestOnLinux test lived outside *_linux_test.go (exit %d):\n%s", code, out)
	}
	if !strings.Contains(out, "TestOnLinuxFromLinuxFile") || !strings.Contains(out, "TestOnLinuxFromBuildTaggedFile") {
		t.Errorf("run_wall.sh did not run both active-build TestOnLinux tests:\n%s", out)
	}
}

func TestRunWallRefusesSkippedOrMissingNamedTest(t *testing.T) {
	t.Run("skipped_real_test_refuses", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import "testing"

func TestOnLinuxRuns(t *testing.T) {}

func TestOnLinuxSkips(t *testing.T) {
	t.Skip("skipped wall test")
}
`)
		code, out := runShippedWallIn(t, dir)
		if code == 0 {
			t.Fatalf("run_wall.sh passed with a skipped wall test:\n%s", out)
		}
		if !strings.Contains(out, "TestOnLinuxSkips") {
			t.Errorf("refusal did not name skipped test TestOnLinuxSkips:\n%s", out)
		}
	})

	t.Run("missing_named_test_refuses_even_when_numeric_pass_count_collides", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Only intercept when invoked as the wall run, never during -test.list.
	if os.Getenv("AII_REQUIRE_SHELL_WALL") == "1" {
		// Emit two PASS lines so a pure numeric count (2 == 2) collides,
		// while TestOnLinuxMissing never actually runs.
		fmt.Println("=== RUN   TestOnLinuxRuns")
		fmt.Println("--- PASS: TestOnLinuxRuns (0.00s)")
		fmt.Println("=== RUN   TestOnLinuxSpoofed")
		fmt.Println("--- PASS: TestOnLinuxSpoofed (0.00s)")
		fmt.Println("PASS")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestOnLinuxRuns(t *testing.T) {}

func TestOnLinuxMissing(t *testing.T) {}
`)
		code, out := runShippedWallIn(t, dir)
		if code == 0 {
			t.Fatalf("run_wall.sh passed when TestOnLinuxMissing never ran (numeric count collision):\n%s", out)
		}
		if !strings.Contains(out, "TestOnLinuxMissing") {
			t.Errorf("refusal did not name missing test TestOnLinuxMissing:\n%s", out)
		}
	})

	t.Run("unframed_diagnostic_naming_missing_test_stays_missing", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("AII_REQUIRE_SHELL_WALL") == "1" {
		// Emit ordinary unframed stdout lines naming the EXACT missing expected
		// test (TestOnLinuxMissing) while never executing TestOnLinuxMissing.
		fmt.Println("=== RUN   TestOnLinuxRuns")
		fmt.Println("--- PASS: TestOnLinuxRuns (0.00s)")
		fmt.Println("=== RUN   TestOnLinuxMissing")
		fmt.Println("--- PASS: TestOnLinuxMissing (0.00s)")
		fmt.Println("PASS")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestOnLinuxRuns(t *testing.T) {}

func TestOnLinuxMissing(t *testing.T) {}
`)
		code, out := runShippedWallIn(t, dir)
		if code == 0 {
			t.Fatalf("run_wall.sh accepted unframed stdout naming TestOnLinuxMissing:\n%s", out)
		}
		if !strings.Contains(out, "TestOnLinuxMissing") && !strings.Contains(out, "framing") {
			t.Errorf("refusal did not report missing test or missing framing:\n%s", out)
		}
	})

	t.Run("framed_pass_plus_unframed_missing_test_diagnostic_still_refuses_missing", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("AII_REQUIRE_SHELL_WALL") == "1" {
		// Force only TestOnLinuxRuns to execute through testing (so real ^V
		// framing IS present), while TestOnLinuxRuns prints unframed stdout
		// claiming TestOnLinuxMissing passed.
		filtered := []string{os.Args[0]}
		for i := 1; i < len(os.Args); i++ {
			if os.Args[i] == "-test.run" && i+1 < len(os.Args) {
				filtered = append(filtered, "-test.run", "^TestOnLinuxRuns$")
				i++
				continue
			}
			filtered = append(filtered, os.Args[i])
		}
		os.Args = filtered
	}
	os.Exit(m.Run())
}

func TestOnLinuxRuns(t *testing.T) {
	fmt.Println("=== RUN   TestOnLinuxMissing")
	fmt.Println("--- PASS: TestOnLinuxMissing (0.00s)")
}

func TestOnLinuxMissing(t *testing.T) {}
`)
		code, out := runShippedWallIn(t, dir)
		if code == 0 {
			t.Fatalf("run_wall.sh accepted unframed diagnostic inside a framed run for TestOnLinuxMissing:\n%s", out)
		}
		if !strings.Contains(out, "TestOnLinuxMissing") {
			t.Errorf("refusal did not name TestOnLinuxMissing as MISSING:\n%s", out)
		}
	})
}

func TestRunWallDropsPrivilegesAndScrubsEnvForBothListAndRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test/run_wall.sh runs on Linux only")
	}
	if os.Geteuid() == 0 {
		t.Skip("ROOT.handover: as root this test hands the wall's home to uid 65534, and the suite as root runs no real hand-over; the wall stage checks the drop itself, and this test runs as an ordinary account")
	}
	goBin := resolveGoBinForSelection(t)
	root := repoRoot(t)
	dir := initSelectionRepo(t)
	src, err := os.ReadFile(filepath.Join(root, "test", "run_wall.sh"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, filepath.Join("test", "run_wall.sh"), string(src))
	if err := os.Chmod(filepath.Join(dir, "test", "run_wall.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	copyIfDirExists(t, filepath.Join(root, "test", "testselect"), filepath.Join(dir, "test", "testselect"))

	obsDir, err := os.MkdirTemp("", "aii-wall-boundary-obs-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(obsDir) })

	if err := os.Chmod(obsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	obsFile := filepath.Join(obsDir, "obs.jsonl")
	obsFH, err := os.OpenFile(obsFile, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = obsFH.Close() })

	write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type boundarySample struct {
	Phase  string `+"`json:\"phase\"`"+`
	UID    int    `+"`json:\"uid\"`"+`
	GID    int    `+"`json:\"gid\"`"+`
	Groups []int  `+"`json:\"groups\"`"+`
	Home   string `+"`json:\"home\"`"+`
	Cwd    string `+"`json:\"cwd\"`"+`
	Marker string `+"`json:\"marker\"`"+`
}

func recordBoundary(phase string) {
	cwd, _ := os.Getwd()
	groups, _ := os.Getgroups()
	raw, err := json.Marshal(boundarySample{
		Phase:  phase,
		UID:    os.Getuid(),
		GID:    os.Getgid(),
		Groups: groups,
		Home:   os.Getenv("HOME"),
		Cwd:    cwd,
		Marker: os.Getenv("AII_WALL_INHERITED_MARKER"),
	})
	if err != nil {
		panic(err)
	}
	f, err := os.OpenFile(`+"`"+obsFile+"`"+`, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		panic(err)
	}
}

func init() {
	phase := "run"
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "-test.list") {
			phase = "list"
			break
		}
	}
	recordBoundary(phase)
}

func TestOnLinuxBoundaryCheck(t *testing.T) {
	cwd, _ := os.Getwd()
	if filepath.Clean(cwd) != filepath.Clean(os.Getenv("HOME")) {
		t.Fatalf("cwd %q != HOME %q", cwd, os.Getenv("HOME"))
	}
}
`)

	env := append(os.Environ(),
		"AII_GO="+goBin,
		"GOWORK=off",
		"GOFLAGS=",
		"AII_WALL_INHERITED_MARKER=harmless-marker-must-not-reach-tools-test",
	)
	shimDir := t.TempDir()
	setprivLog := filepath.Join(shimDir, "setpriv.log")
	if err := os.WriteFile(setprivLog, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	setprivShim := "#!/bin/sh\n{ printf '%s' \"$*\" | tr '\\n' ' ' && echo; } >> '" + setprivLog + "' || exit 97\nwhile [ $# -gt 0 ]; do case \"$1\" in --reuid=*|--regid=*|--clear-groups) shift ;; *) break ;; esac; done\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "setpriv"), []byte(setprivShim), 0o755); err != nil {
		t.Fatal(err)
	}
	realEnv, err := exec.LookPath("env")
	if err != nil {
		t.Fatal(err)
	}
	envLog := filepath.Join(shimDir, "env.log")
	if err := os.WriteFile(envLog, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	envShim := "#!/bin/sh\n{ printf '%s' \"$*\" | tr '\\n' ' ' && echo; } >> '" + envLog + "' || exit 97\nexec '" + realEnv + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "env"), []byte(envShim), 0o755); err != nil {
		t.Fatal(err)
	}
	env = append(env, "PATH="+shimDir+":"+os.Getenv("PATH"))

	cmd := exec.Command("sh", filepath.Join(dir, "test", "run_wall.sh"))
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run_wall.sh failed: %v\n%s", err, out)
	}

	if _, err := obsFH.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seeking observation handle: %v", err)
	}
	rawObs, err := io.ReadAll(obsFH)
	if err != nil {
		t.Fatalf("reading boundary observations: %v\nrun_wall out:\n%s", err, out)
	}
	type obsRecord struct {
		Phase  string `json:"phase"`
		UID    int    `json:"uid"`
		GID    int    `json:"gid"`
		Groups []int  `json:"groups"`
		Home   string `json:"home"`
		Cwd    string `json:"cwd"`
		Marker string `json:"marker"`
	}
	obsText := strings.TrimSpace(string(rawObs))
	if obsText == "" {
		t.Fatalf("no boundary observations recorded\nrun_wall out:\n%s", out)
	}
	byPhase := map[string][]obsRecord{}
	for _, line := range strings.Split(obsText, "\n") {
		var rec obsRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("malformed observation line %q: %v", line, err)
		}
		byPhase[rec.Phase] = append(byPhase[rec.Phase], rec)
	}
	if len(byPhase) != 2 || len(byPhase["list"]) != 1 || len(byPhase["run"]) != 1 {
		t.Fatalf("expected exactly one observation each for list and run, got list=%d run=%d total_phases=%d:\n%s",
			len(byPhase["list"]), len(byPhase["run"]), len(byPhase), obsText)
	}
	for _, phase := range []string{"list", "run"} {
		rec := byPhase[phase][0]
		if rec.Marker != "" {
			t.Errorf("phase %s inherited AII_WALL_INHERITED_MARKER: %+v", phase, rec)
		}
		if rec.Home == "" || filepath.Clean(rec.Cwd) != filepath.Clean(rec.Home) {
			t.Errorf("phase %s cwd %q != scratch home %q", phase, rec.Cwd, rec.Home)
		}
		if filepath.Clean(rec.Cwd) == filepath.Clean(dir) {
			t.Errorf("phase %s ran in repo dir %q instead of scratch home", phase, dir)
		}
	}
	if filepath.Clean(byPhase["list"][0].Home) != filepath.Clean(byPhase["run"][0].Home) {
		t.Errorf("list home %q != run home %q", byPhase["list"][0].Home, byPhase["run"][0].Home)
	}

	if spRaw, err := os.ReadFile(setprivLog); err != nil || len(spRaw) != 0 {
		t.Fatalf("the stage called setpriv as an ordinary account (%v):\n%s", err, spRaw)
	}
	envRaw, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatalf("reading env shim log: %v", err)
	}
	var envLines []string
	for _, l := range strings.Split(strings.TrimSpace(string(envRaw)), "\n") {
		if strings.HasPrefix(l, "-i ") {
			envLines = append(envLines, l)
		}
	}

	if len(envLines) != 3 || !strings.Contains(envLines[0], " -test.list ") || !strings.Contains(envLines[1], " -test.run ") || !strings.Contains(envLines[2], "/handover empty ") {
		t.Fatalf("expected exactly 3 env -i calls (list, run, and the worker emptying its home), got %d:\n%s", len(envLines), envRaw)
	}
}

func TestRunWallAcceptsBenignNonNewlineOutputAndAliasTests(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("test/run_wall.sh runs on Linux only")
	}

	t.Run("benign_stdout_without_trailing_newline_before_framed_pass", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import (
	"fmt"
	"testing"
)

func TestOnLinuxNoNewline(t *testing.T) {
	fmt.Print("benign-diagnostic-without-newline")
}
`)
		code, out := runShippedWallIn(t, dir)
		if code != 0 {
			t.Fatalf("run_wall.sh failed on benign non-newline stdout (exit %d):\n%s", code, out)
		}
		if !strings.Contains(out, "1 of 1 wall tests passed") {
			t.Errorf("unexpected wall output:\n%s", out)
		}
	})

	t.Run("escaped_framing_byte_in_t_log_cannot_forge_missing_test", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("AII_REQUIRE_SHELL_WALL") == "1" {
		filtered := []string{os.Args[0]}
		for i := 1; i < len(os.Args); i++ {
			if os.Args[i] == "-test.run" && i+1 < len(os.Args) {
				filtered = append(filtered, "-test.run", "^TestOnLinuxRuns$")
				i++
				continue
			}
			filtered = append(filtered, os.Args[i])
		}
		os.Args = filtered
	}
	os.Exit(m.Run())
}

func TestOnLinuxRuns(t *testing.T) {
	t.Log("\x16=== RUN   TestOnLinuxMissing\n\x16--- PASS: TestOnLinuxMissing (0.00s)")
}

func TestOnLinuxMissing(t *testing.T) {}
`)
		code, out := runShippedWallIn(t, dir)
		if code == 0 {
			t.Fatalf("run_wall.sh accepted escaped ^V in t.Log as a pass for TestOnLinuxMissing:\n%s", out)
		}
		if !strings.Contains(out, "TestOnLinuxMissing") {
			t.Errorf("refusal did not name TestOnLinuxMissing:\n%s", out)
		}
	})

	t.Run("in_package_T_alias_is_selected_and_passes", func(t *testing.T) {
		dir := initSelectionRepo(t)
		write(t, dir, "internal/tools/wall_linux_test.go", `package tools

import "testing"

type T = testing.T

func TestOnLinuxAlias(t *T) {}
`)
		code, out := runShippedWallIn(t, dir)
		if code != 0 {
			t.Fatalf("run_wall.sh failed on in-package type T = testing.T alias (exit %d):\n%s", code, out)
		}
		if !strings.Contains(out, "1 of 1 wall tests passed") {
			t.Errorf("unexpected wall output:\n%s", out)
		}
	})
}
