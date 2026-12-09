//go:build unix

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHostNamesTheRunnersFolders(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "test", "run_race_scope.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	rc, out, msg := call(hostCall, script)
	f := strings.Split(strings.TrimSuffix(out, "\n"), "\t")
	if rc != 0 || len(f) != 4 || f[0] != runtime.GOOS || f[1] != filepath.Join(dir, "test") || f[2] != dir {
		t.Fatalf("host: %d %q %s", rc, out, msg)
	}
	if want := map[bool]string{true: "/run/user/" + strconv.Itoa(os.Getuid()), false: ""}[runtime.GOOS == "linux"]; f[3] != want {
		t.Fatalf("host's runtime folder is %q, want %q", f[3], want)
	}
	t.Setenv("XDG_RUNTIME_DIR", "/given")
	if _, out, _ := call(hostCall, script); !strings.HasSuffix(out, "\t\n") {
		t.Fatalf("host with XDG_RUNTIME_DIR set named a runtime folder: %q", out)
	}
	if rc, _, _ := call(hostCall, filepath.Join(dir, "gone", "run_race_scope.sh")); rc != 1 {
		t.Fatalf("host of a runner whose folder is gone: %d", rc)
	}
}

func TestToolchainFallsBackOnlyWhenThePreferredGoIsAbsent(t *testing.T) {

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	onPath := filepath.Join(dir, "path")
	if err := os.Mkdir(onPath, 0o755); err != nil {
		t.Fatal(err)
	}
	pathGo := filepath.Join(onPath, "go")
	real := filepath.Join(dir, "real-go")
	for _, p := range []string{pathGo, real} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", onPath)
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	old := preferredGo
	t.Cleanup(func() { preferredGo = old })
	for _, c := range []struct {
		name, preferred, out, msg string
		rc                        int
	}{
		{"absent: go on PATH", filepath.Join(dir, "absent"), pathGo + "\n", "", 0},
		{"a link to an executable, resolved", link, real + "\n", "", 0},
		{"under a file: it cannot be read", filepath.Join(plain, "go"), "", "cannot be read", 1},
		{"a dangling link: it cannot be resolved", dangling, "", "cannot be resolved", 1},
		{"not executable", plain, "", "Go toolchain is not executable: " + plain, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			preferredGo = c.preferred
			rc, out, msg := call(toolchain, "")
			if rc != c.rc || out != c.out || !strings.Contains(msg, c.msg) {
				t.Fatalf("toolchain with %s preferred: %d %q %q, want %d %q and %q", c.preferred, rc, out, msg, c.rc, c.out, c.msg)
			}
		})
	}
}

func TestToolchainTakesOnlyAnExecutable(t *testing.T) {
	dir := t.TempDir()
	goBin := filepath.Join(dir, "go")
	if err := os.WriteFile(goBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rc, out, msg := call(toolchain, goBin); rc != 0 || out != goBin+"\n" {
		t.Fatalf("toolchain: %d %q %s", rc, out, msg)
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{plain, dir, filepath.Join(dir, "gone")} {
		if rc, _, msg := call(toolchain, bad); rc != 1 || !strings.Contains(msg, "Go toolchain is not executable: "+bad) {
			t.Fatalf("toolchain %s: %d %q", bad, rc, msg)
		}
	}
}

func TestPrivateMakesTheFolderWithItsMode(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"711", "700"} {
		p := filepath.Join(dir, "job."+mode)
		if rc, _, msg := call(private, p, mode); rc != 0 {
			t.Fatalf("private %s: %d %s", mode, rc, msg)
		}
		fi, err := os.Lstat(p)
		want, _ := strconv.ParseUint(mode, 8, 32)
		if err != nil || !fi.IsDir() || uint64(fi.Mode().Perm()) != want {
			t.Fatalf("private made %v %v", fi, err)
		}
		if rc, _, msg := call(private, p, mode); rc != 1 || !strings.Contains(msg, "cannot make the scratch folder") {
			t.Fatalf("private over a folder that is there: %d %q", rc, msg)
		}
	}
}

func shaOf(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func TestAnsweredTakesOnlyAWholeRecordAtOrAboveTMPDIR(t *testing.T) {
	root := t.TempDir()
	tmpdir := filepath.Join(root, "aiig.x", "scope")
	if err := os.MkdirAll(tmpdir, 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(root, "aiig.x", "record")
	whole := "unprivileged: PASS ./a TestA\nunprivileged: PASS 1 top-level tests / 1 required entries across 1 packages, 0 skipped\n"
	writeFile(t, record, whole)
	sum := shaOf(t, record)
	if rc, out, msg := call(answered, record, sum, tmpdir); rc != 0 || out != record+"@"+sum+"\n" {
		t.Fatalf("answered: %d %q %s", rc, out, msg)
	}
	for _, c := range []struct{ name, body, tmpdir, says string }{
		{"cut before its closing line", "unprivileged: PASS ./a TestA\n", tmpdir, "does not end with its stage's closing line"},
		{"cut inside its closing line", whole[:len(whole)-4], tmpdir, "does not end with its stage's closing line"},
		{"output after its closing line", whole + "late\n", tmpdir, "does not end with its stage's closing line"},
		{"a TMPDIR not below it", whole, t.TempDir(), "is not at or above this run's TMPDIR"},
	} {
		t.Run(c.name, func(t *testing.T) {
			writeFile(t, record, c.body)
			if rc, out, msg := call(answered, record, shaOf(t, record), c.tmpdir); rc != 1 || out != "" || !strings.Contains(msg, c.says) {
				t.Fatalf("answered: %d %q %q, want 1 saying %q", rc, out, msg, c.says)
			}
		})
	}
	if rc, _, msg := call(answered, filepath.Join(root, "gone"), sum, tmpdir); rc != 1 || !strings.Contains(msg, "cannot be read") {
		t.Fatalf("answered of a record that is gone: %d %q", rc, msg)
	}
	if rc, _, msg := call(answered, filepath.Join(root, "aiig.x"), sum, tmpdir); rc != 1 || !strings.Contains(msg, "not a regular file") {
		t.Fatalf("answered of a folder: %d %q", rc, msg)
	}

	writeFile(t, record, whole)
	sum = shaOf(t, record)
	writeFile(t, record, "unprivileged: PASS ./a TestB\n"+whole)
	if rc, out, msg := call(answered, record, sum, tmpdir); rc != 1 || out != "" || !strings.Contains(msg, "its digest is") {
		t.Fatalf("answered of a record changed after gatetmp's check: %d %q %q, want 1 refusing its digest", rc, out, msg)
	}
	link := filepath.Join(root, "aiig.x", "link")
	if err := os.Symlink(record, link); err != nil {
		t.Fatal(err)
	}
	if rc, _, msg := call(answered, link, shaOf(t, record), tmpdir); rc != 1 || !strings.Contains(msg, "symbolic link") {
		t.Fatalf("answered of a link to a record: %d %q", rc, msg)
	}
	for name, s := range map[string]string{"an empty digest": "", "a short digest": sum[:63], "a digest in capitals": strings.ToUpper(sum)} {
		if rc, _, msg := call(answered, record, s, tmpdir); rc != 1 || !strings.Contains(msg, "not 64 lowercase hex") {
			t.Errorf("answered with %s: %d %q", name, rc, msg)
		}
	}
	if rc, _, _ := call(answered, record, tmpdir); rc != 2 {
		t.Errorf("answered with no digest: %d, want 2", rc)
	}
}

func TestAnsweredHoldsTheOneRuleOfTheClosingLine(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	const c = "unprivileged: PASS 28 top-level tests / 32 required entries across 8 packages, 0 skipped"
	for body, want := range map[string]bool{
		c + "\n": true,
		"unprivileged: PASS ./a TestA\n" + c + "\n": true,
		c:                                false,
		c + "\n\n":                       false,
		c + "\nlate\n":                   false,
		c + "\r\n":                       false,
		"\n":                             false,
		"":                               false,
		"unprivileged: PASS ./a TestA\n": false,
	} {
		writeFile(t, record, body)
		rc, _, msg := call(answered, record, shaOf(t, record), dir)
		if (rc == 0) != want {
			t.Errorf("answered of %q: %d %q, want taken=%v", body, rc, msg, want)
		}
	}
}

func TestAliveTellsRunningFromGone(t *testing.T) {
	if rc, _, _ := call(alive, strconv.Itoa(os.Getpid())); rc != 0 {
		t.Fatalf("alive of this test: %d", rc)
	}
	reaped := exec.Command("true")
	if err := reaped.Run(); err != nil {
		t.Fatal(err)
	}
	if rc, _, _ := call(alive, strconv.Itoa(reaped.Process.Pid)); rc != 1 {
		t.Fatalf("alive of a reaped process: %d", rc)
	}
	zombie := exec.Command("true")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	defer zombie.Wait()
	deadline := time.Now().Add(5 * time.Second)
	rc := 0
	for time.Now().Before(deadline) {
		if rc, _, _ = call(alive, strconv.Itoa(zombie.Process.Pid)); rc == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if rc != 1 {
		t.Fatalf("alive of a zombie not yet reaped: %d, want 1", rc)
	}
	if rc, _, _ := call(alive, "zero"); rc != 2 {
		t.Fatalf("alive of a word: %d", rc)
	}
}

func TestPsObserveTellsAFailedReadFromAGoneProcess(t *testing.T) {
	ps, err := exec.LookPath("ps")
	if err != nil {
		t.Skip("no ps on this system")
	}
	if rc := psObserve(ps, os.Getpid()); rc != 0 {
		t.Fatalf("psObserve of this test: %d", rc)
	}
	reaped := exec.Command("true")
	if err := reaped.Run(); err != nil {
		t.Fatal(err)
	}
	if rc := psObserve(ps, reaped.Process.Pid); rc != 1 {
		t.Fatalf("psObserve of a reaped process: %d, want 1", rc)
	}
	dir := t.TempDir()
	standIn := func(name, body string) string {
		p := filepath.Join(dir, name)
		writeFile(t, p, "#!/bin/sh\n"+body+"\n")
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct{ name, ps string }{
		{"a ps that is not there", filepath.Join(dir, "gone")},
		{"a ps that cannot be started", func() string { p := filepath.Join(dir, "plain"); writeFile(t, p, "x\n"); return p }()},
		{"a ps that fails with a message", standIn("says", "echo 'ps: cannot read the process table' >&2; exit 1")},
		{"a ps that fails another way", standIn("two", "exit 2")},
		{"a ps that prints a state and fails", standIn("both", "echo S; exit 1")},
		{"a ps that answers nothing and passes", standIn("quiet", "exit 0")},
	} {
		if rc := psObserve(c.ps, os.Getpid()); rc != 3 {
			t.Errorf("psObserve through %s: %d, want 3", c.name, rc)
		}
	}
	if rc := psObserve(standIn("nomatch", "exit 1"), os.Getpid()); rc != 1 {
		t.Errorf("psObserve through a ps giving its no-match answer: %d, want 1", rc)
	}
}

func TestRetainCopiesTheRunnersFilesWholeOrNamesTheCapture(t *testing.T) {
	runDir, root := t.TempDir(), t.TempDir()
	for _, d := range []string{"tmp/job.1", "app-plan"} {
		if err := os.MkdirAll(filepath.Join(runDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(runDir, "app-plan", "0.log"), "ok\n")
	writeFile(t, filepath.Join(runDir, "rest.log"), "rest\n")
	writeFile(t, filepath.Join(runDir, "tmp", "job.1", "test-file"), "not the runner's\n")
	writeFile(t, filepath.Join(runDir, jobLogsName), "1 app-plan/0.log\n2 rest.log\n")
	if rc, _, msg := call(retain, runDir, root, "app", "0"); rc != 0 {
		t.Fatalf("retain: %d %s", rc, msg)
	}
	es, _ := os.ReadDir(root)
	if len(es) != 1 || !strings.HasPrefix(es[0].Name(), "capture.") {
		t.Fatalf("retain made %v", es)
	}
	capture := filepath.Join(root, es[0].Name())
	for name, want := range map[string]string{"scope": "app\n", "scope-exit": "0\n", "app-plan/0.log": "ok\n", "rest.log": "rest\n", ".retained-complete": ""} {
		if raw, err := os.ReadFile(filepath.Join(capture, name)); err != nil || string(raw) != want {
			t.Fatalf("the capture's %s is %q (%v), want %q", name, raw, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(capture, "tmp")); err == nil {
		t.Fatal("the capture took tmp/, which holds the tests' files")
	}
	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(filepath.Join(runDir, "rest.log"), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(runDir, "rest.log"), 0o600)
	rc, _, msg := call(retain, runDir, root, "app", "0")
	if rc != 1 || !strings.Contains(msg, "incomplete diagnostic capture: "+root+"/capture.") {
		t.Fatalf("retain with a file it cannot read: %d %q", rc, msg)
	}
	es, _ = os.ReadDir(root)
	for _, e := range es {
		if _, err := os.Lstat(filepath.Join(root, e.Name(), ".retained-complete")); err != nil && !strings.Contains(msg, e.Name()) {
			t.Fatalf("the incomplete capture %s is not the one named: %q", e.Name(), msg)
		}
	}
}
