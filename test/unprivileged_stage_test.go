package test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func unprivilegedStagePassed(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "unprivileged: PASS ") && strings.Contains(line, " top-level tests / ") {
			return true
		}
	}
	return false
}

func TestUnprivilegedStageManifestReconcilesExpectedCounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX gate helper")
	}
	root := repoRoot(t)
	manifest := filepath.Join(root, "test", "unprivileged_tests.txt")
	verifier := filepath.Join(root, "test", "unprivileged_verify.py")

	cmd := exec.Command("python3", "-I", "-B", verifier, "plan", manifest)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("unprivileged_verify.py plan failed: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 9 {
		t.Fatalf("manifest covers %d packages, want 9:\n%s", len(lines), out)
	}
	var totalTops, totalReqs int
	for _, line := range lines {
		cols := strings.Split(line, "\t")
		if len(cols) != 5 {
			t.Fatalf("unexpected plan line %q", line)
		}
		var nt, nr int
		for _, r := range cols[3] {
			nt = nt*10 + int(r-'0')
		}
		for _, r := range cols[4] {
			nr = nr*10 + int(r-'0')
		}
		totalTops += nt
		totalReqs += nr
	}
	if totalTops != 32 || totalReqs != 39 {
		t.Fatalf("manifest counts = %d top-level / %d required entries, want 32 / 39:\n%s", totalTops, totalReqs, out)
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TestCanStageBesideProbesTheRealDirectory", "TestCanStageBesideRefusesAnUnwritableDirectory"} {
		if !strings.Contains(string(raw), "./internal/updates\t"+name+"\t"+name+"\n") {
			t.Errorf("the manifest does not require ./internal/updates %s as its own top-level PASS", name)
		}
	}
	if !strings.Contains(string(raw), "./internal/dashboard\tTestRootReplacedNoticeCoversAllReplacementCausesAndFailedWrite\tTestRootReplacedNoticeCoversAllReplacementCausesAndFailedWrite/genuine_read_error_unreadable_key_fails_closed_without_replacement_notice\n") {
		t.Errorf("the manifest does not require %s", "./internal/dashboard root-replaced unreadable-key subtest")
	}
	if !strings.Contains(string(raw), "./internal/dashboard\tTestRootReplacedNoticeCoversAllReplacementCausesAndFailedWrite\tTestRootReplacedNoticeCoversAllReplacementCausesAndFailedWrite/failed_root_write_emits_no_replacement_succeeded_notice/readonly_dir_on_mismatch\n") {
		t.Errorf("the manifest does not require %s", "./internal/dashboard root-replaced readonly-dir subtest")
	}
}

func TestUnprivilegedStageFailClosedControls(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux ordinary-account stage runs on Linux only")
	}
	root := repoRoot(t)
	script := filepath.Join(root, "test", "run_unprivileged.sh")
	verifier := filepath.Join(root, "test", "unprivileged_verify.py")

	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		var err error
		goBin, err = exec.LookPath("go")
		if err != nil {
			t.Fatalf("go binary not found: %v", err)
		}
	}

	modDir, err := os.MkdirTemp("", "unpriv-mod-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(modDir) })
	if err := os.Chmod(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(modDir, "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pkg2Dir := filepath.Join(modDir, "second")
	if err := os.MkdirAll(pkg2Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.invalid/unprivfixture\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sampleTest := `package sample

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPermDeniedAsOrdinaryAccount(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads mode 0000")
	}
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	if _, err := os.ReadFile(p); err == nil {
		t.Fatal("expected mode 0000 read to fail as ordinary account")
	}
}

func TestDrainsStdin(t *testing.T) {
	if _, err := io.ReadAll(os.Stdin); err != nil {
		t.Fatal(err)
	}
}

func TestAlwaysSkips(t *testing.T) {
	t.Skip("deliberate skip")
}

func TestAlwaysFails(t *testing.T) {
	t.Fatal("deliberate failure")
}

func TestMovesItsStage(t *testing.T) {
	stage := filepath.Dir(os.Getenv("HOME"))
	if err := os.Rename(stage, stage+".moved"); err != nil {
		t.Fatal(err)
	}
}

func TestPrintsALot(t *testing.T) {
	line := strings.Repeat("x", 1023) + "\n"
	for i := 0; i < 16*1024; i++ {
		os.Stdout.WriteString(line)
	}
}

func TestLeavesAFileInHome(t *testing.T) {
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "left-by-the-worker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte(sampleTest), 0o644); err != nil {
		t.Fatal(err)
	}
	secondTest := `package second

import "testing"

func TestSecondPackageStillRuns(t *testing.T) {}
`
	if err := os.WriteFile(filepath.Join(pkg2Dir, "second_test.go"), []byte(secondTest), 0o644); err != nil {
		t.Fatal(err)
	}

	makeTmpRoot := func(t *testing.T) string {
		t.Helper()
		d, err := os.MkdirTemp("", "unpriv-tmp-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if os.Geteuid() != 0 {
				_ = os.RemoveAll(d)
			} else if err := os.Remove(d); err != nil {
				t.Errorf("kept %s: the stage left something in it, and root removes nothing recursively after a hand-over: %v", d, err)
			}
		})
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}

		resolved, err := filepath.EvalSymlinks(d)
		if err != nil {
			t.Fatal(err)
		}
		return resolved
	}

	makeShimDir := func(t *testing.T, shims map[string]string) string {
		t.Helper()
		d := t.TempDir()
		for name, body := range shims {
			if err := os.WriteFile(filepath.Join(d, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}

	seam := func(names ...string) string { return "AII_HANDOVER_SEAM=" + strings.Join(names, ",") }
	entries := func(t *testing.T, dir string) []string {
		t.Helper()
		es, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range es {
			names = append(names, e.Name())
		}
		return names
	}

	keptStage := func(t *testing.T, tmpRoot string) string {
		t.Helper()
		entries, err := os.ReadDir(tmpRoot)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("the stage left %d entries in its TMPDIR %s, want one", len(entries), tmpRoot)
		}
		return filepath.Join(tmpRoot, entries[0].Name())
	}

	ordinaryOnly := func(t *testing.T) {
		t.Helper()
		if os.Geteuid() == 0 {
			t.Skip("ROOT.handover: as root this control hands a home to uid 65534, and the suite as root runs no real hand-over (D863 item 3(a)); it runs as an ordinary account")
		}
	}

	writeManifest := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "manifest.txt")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	runStage := func(t *testing.T, manifest, tmpRoot string, extraEnv ...string) (string, error) {
		t.Helper()
		if os.Getenv("AII_HANDOVER") == "" {
			t.Fatal("AII_HANDOVER is not set: TestMain builds test/handover for the stage's controls")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		args := []string{script}
		if manifest != "" {
			args = append(args, "--manifest", manifest)
		}
		cmd := exec.CommandContext(ctx, "sh", args...)
		cmd.Dir = modDir
		env := append(os.Environ(),
			"AII_GO="+goBin,
			"TMPDIR="+tmpRoot,
		)
		env = append(env, extraEnv...)
		cmd.Env = env
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		err := cmd.Run()
		return buf.String(), err
	}

	t.Run("ordinary_account_passes_and_cleans_stage_under_caller_tmpdir", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		out, err := runStage(t, manifest, tmpRoot)
		if err != nil {
			t.Fatalf("expected PASS as ordinary account, got %v:\n%s", err, out)
		}
		if !strings.Contains(out, "unprivileged: PASS 1 top-level tests / 1 required entries across 1 packages, 0 skipped") {
			t.Fatalf("missing PASS summary:\n%s", out)
		}
		entries, err := os.ReadDir(tmpRoot)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("stage directory was left behind under caller TMPDIR %s: %v", tmpRoot, entries)
		}
	})

	t.Run("home_the_worker_left_full_is_kept_and_fails", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("home-left-full"))
		stage := keptStage(t, tmpRoot)
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: "+stage+": rmdir of home exited ") || !strings.Contains(out, "rmdir of "+stage+" exited ") {
			t.Fatalf("a home left full: %v, want the stage to fail with no PASS line, keeping and naming %s:\n%s", err, stage, out)
		}
		if _, err := os.Lstat(filepath.Join(stage, "home", "left-by-the-worker")); err != nil {
			t.Fatalf("the kept home no longer holds the worker's file: %v", err)
		}
	})

	t.Run("emptying_step_that_fails_on_an_emptied_home_fails_the_stage", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("empty-fails-after"))
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, ": the worker's emptying step exited 1") {
			t.Fatalf("a failed emptying step: %v, want the stage to fail naming it, with no PASS line:\n%s", err, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v), want nothing", entries, err)
		}
	})

	t.Run("silent_failed_rmdir_of_home_keeps_it_and_fails", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		log := filepath.Join(t.TempDir(), "removals.log")
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("rmdir-home-fails"), "AII_HANDOVER_SEAM_LOG="+log)
		stage := keptStage(t, tmpRoot)
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: "+stage+": rmdir of home exited 1") {
			t.Fatalf("a failed rmdir: %v, want the stage to fail keeping and naming %s:\n%s", err, stage, out)
		}
		if fi, err := os.Lstat(filepath.Join(stage, "home")); err != nil || !fi.IsDir() {
			t.Fatalf("home was not kept: %v", err)
		}
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("the removal log cannot be read: %v", err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if strings.HasPrefix(line, "removeall ") {
				t.Errorf("a recursive removal ran after the hand-over: %s", line)
			}
		}
		for _, want := range []string{"unlink plan.tsv\n", "unlink bin/01_sample.test\n", "rmdir raw\n"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("root did not remove its own %q by name:\n%s", strings.TrimSpace(want), raw)
			}
		}
	})

	t.Run("failed_chmod_in_the_emptying_step_fails_the_stage", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("empty-chmod-fails"))
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, ": the worker's emptying step exited 1") {
			t.Fatalf("a failed chmod: %v, want the stage to fail naming the step, with no PASS line:\n%s", err, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v), want nothing", entries, err)
		}
	})

	t.Run("failed_identity_read_of_home_keeps_it", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("home-ident-unreadable"))
		stage := keptStage(t, tmpRoot)
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: "+stage+": home's identity could not be read") {
			t.Fatalf("a failed identity read: %v, want the stage to fail keeping and naming %s:\n%s", err, stage, out)
		}
		if fi, err := os.Lstat(filepath.Join(stage, "home")); err != nil || !fi.IsDir() {
			t.Fatalf("home was not kept: %v", err)
		}
	})

	t.Run("failed_owner_read_ends_the_stage_first", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("owner-read-fails"))
		stage := keptStage(t, tmpRoot)
		if err == nil || !strings.Contains(out, "unprivileged: the owner of "+stage+" could not be read") {
			t.Fatalf("a failed owner read: %v, want the stage to end at that read:\n%s", err, out)
		}
		if entries, err := os.ReadDir(stage); err != nil || len(entries) != 0 {
			t.Fatalf("the stage made %v before ending (%v), want nothing", entries, err)
		}
	})

	t.Run("scratch_folder_holding_a_newline_name_is_refused", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestLeavesAFileInHome\tTestLeavesAFileInHome\n")
		out, err := runStage(t, manifest, tmpRoot, seam("stage-not-empty"))
		stage := keptStage(t, tmpRoot)
		if err == nil || !strings.Contains(out, "unprivileged: "+stage+", just made, is not known to be empty") {
			t.Fatalf("a scratch folder holding a newline name: %v, want the stage to end at the check:\n%s", err, out)
		}
		if entries, err := os.ReadDir(stage); err != nil || len(entries) != 1 || entries[0].Name() != "\n" {
			t.Fatalf("the folder was changed: %v (%v)", entries, err)
		}
	})

	t.Run("worker_with_another_uid_is_refused", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		out, err := runStage(t, manifest, tmpRoot, seam("enter-uid=4242"))
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: refused to run with uid=4242 (want ") || !strings.Contains(out, "test binary exited 97") {
			t.Fatalf("a worker with another uid: %v, want the worker refused with 97 and the stage failed:\n%s", err, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v), want nothing", entries, err)
		}
	})

	t.Run("plan_that_does_not_parse_ends_the_stage_before_any_package", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)

		goLog := filepath.Join(t.TempDir(), "go.log")
		if err := os.WriteFile(goLog, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		shimDir := makeShimDir(t, map[string]string{
			"logged-go": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + strconv.Quote(goLog) + " || exit 97\nexec " + strconv.Quote(goBin) + " \"$@\"\n",
		})
		loggedGo := filepath.Join(shimDir, "logged-go")
		if out, err := exec.Command(loggedGo, "env", "GOOS").CombinedOutput(); err != nil {
			t.Fatalf("the logged go stand-in did not run: %v\n%s", err, out)
		}
		if raw, err := os.ReadFile(goLog); err != nil || string(raw) != "env GOOS\n" {
			t.Fatalf("the logged go stand-in did not record its own call: %q, %v", raw, err)
		}
		if err := os.WriteFile(goLog, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		manifest := writeManifest(t, "./second\tTestSecondPackageStillRuns\tTestSecondPackageStillRuns\n")
		out, err := runStage(t, manifest, tmpRoot, seam("plan-row-garbled"), "AII_GO="+loggedGo)
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: the plan from "+manifest+" cannot be read: row 2 has 2 fields, not 5") {
			t.Fatalf("a plan that does not parse: %v, want the stage to end at the plan with no PASS line:\n%s", err, out)
		}
		raw, err := os.ReadFile(goLog)
		if err != nil {
			t.Fatalf("the go log cannot be read: %v", err)
		}
		if len(raw) != 0 {
			t.Fatalf("go ran after the plan failed to parse:\n%s\n%s", raw, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v), want nothing", entries, err)
		}
	})

	t.Run("stage_lost_after_the_hand_over_fails_and_is_kept", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestMovesItsStage\tTestMovesItsStage\n")
		out, err := runStage(t, manifest, tmpRoot)
		moved := keptStage(t, tmpRoot)
		if !strings.HasSuffix(moved, ".moved") {
			t.Fatalf("the stage's TMPDIR holds %s, want the moved stage", moved)
		}
		stage := strings.TrimSuffix(moved, ".moved")
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: the identity of "+stage+" could not be read: ") || !strings.Contains(out, "it is kept, and nothing is removed") {
			t.Fatalf("a stage lost after the hand-over: %v, want the stage to fail naming %s:\n%s", err, stage, out)
		}
		if fi, err := os.Lstat(filepath.Join(moved, "home")); err != nil || !fi.IsDir() {
			t.Fatalf("the moved stage no longer holds its home: %v", err)
		}
	})

	for _, act := range []string{"replace", "move"} {
		t.Run("stage_"+act+"d_as_the_clean_up_begins_is_kept", func(t *testing.T) {
			ordinaryOnly(t)
			tmpRoot := makeTmpRoot(t)
			manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
			out, err := runStage(t, manifest, tmpRoot, seam("stage-swap-early="+act))
			var moved, stage string
			for _, name := range entries(t, tmpRoot) {
				if strings.HasSuffix(name, ".moved") {
					moved = filepath.Join(tmpRoot, name)
					stage = strings.TrimSuffix(moved, ".moved")
				}
			}
			if moved == "" {
				t.Fatalf("the planted fault did not move the stage (TMPDIR holds %v):\n%s", entries(t, tmpRoot), out)
			}
			want := map[string]string{
				"replace": "unprivileged: " + stage + " is not the folder made for this run (now ",
				"move":    "unprivileged: the identity of " + stage + " could not be read: ",
			}[act]
			if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, want) || !strings.Contains(out, "OK ./sample") {
				t.Fatalf("a stage %sd as the clean-up began: %v, want the verification passed and the stage failed with %q:\n%s", act, err, want, out)
			}
			for _, f := range []string{"home", "bin", "raw", "json", "plan.tsv", "handover"} {
				if _, err := os.Lstat(filepath.Join(moved, f)); err != nil {
					t.Errorf("the original stage lost %s: %v", f, err)
				}
			}
			if act == "replace" {
				if left := entries(t, stage); len(left) != 0 {
					t.Fatalf("the replacement folder at the stage's name was touched: %v", left)
				}
			} else if _, err := os.Lstat(stage); !os.IsNotExist(err) {
				t.Fatalf("something stands at the moved stage's name: %v", err)
			}
		})
	}

	t.Run("launcher_runs_only_the_program_it_is_given", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		cmd := exec.Command("sh", script, "--manifest", manifest)
		cmd.Dir = modDir
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AII_HANDOVER=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "AII_GO="+goBin, "TMPDIR="+tmpRoot)
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(out), "unprivileged: AII_HANDOVER is not set") {
			t.Fatalf("the launcher with no program: %v, want exit 2 and its refusal:\n%s", err, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the launcher with no program left %v (%v)", entries, err)
		}

		bin := t.TempDir()
		marker := filepath.Join(bin, "ran")
		if err := os.WriteFile(filepath.Join(bin, "handover"), []byte("#!/bin/sh\n: > '"+marker+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"handover", "./handover"} {
			tmpRoot := makeTmpRoot(t)
			cmd := exec.Command("sh", script, "--manifest", manifest)
			cmd.Dir = modDir
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "AII_HANDOVER=") && !strings.HasPrefix(kv, "PATH=") {
					cmd.Env = append(cmd.Env, kv)
				}
			}
			cmd.Env = append(cmd.Env, "AII_GO="+goBin, "TMPDIR="+tmpRoot, "AII_HANDOVER="+name, "PATH="+bin+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(out), "unprivileged: AII_HANDOVER names '"+name+"', not an absolute path") {
				t.Fatalf("the launcher given %q: %v, want exit 2 and its refusal:\n%s", name, err, out)
			}
			if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
				t.Fatalf("the launcher given %q left %v (%v)", name, entries, err)
			}
			if _, err := os.Lstat(marker); err == nil {
				t.Fatalf("the launcher given %q ran the program on PATH", name)
			}
		}
		out2, err := runStage(t, manifest, makeTmpRoot(t))
		if err != nil || strings.Contains(out2, "mode=") || strings.Contains(out2, "tool handover") {
			t.Fatalf("the launcher with a program: %v, want a pass and no line about the program:\n%s", err, out2)
		}
	})

	t.Run("launcher_takes_only_its_manifest", func(t *testing.T) {
		ordinaryOnly(t)
		for _, args := range [][]string{{"-verifier", "/bin/true"}, {"-go", "/bin/false"}, {"--manifest"}, {"--manifest", ""}, {"extra"}} {
			tmpRoot := makeTmpRoot(t)
			cmd := exec.Command("sh", append([]string{script}, args...)...)
			cmd.Dir = modDir
			cmd.Env = append(os.Environ(), "AII_GO="+goBin, "TMPDIR="+tmpRoot)
			out, err := cmd.CombinedOutput()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != 2 || !strings.Contains(string(out), "unprivileged: ") {
				t.Fatalf("the launcher given %q: %v, want exit 2 and its refusal:\n%s", args, err, out)
			}
			if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
				t.Fatalf("the launcher given %q left %v (%v)", args, entries, err)
			}
		}
	})

	t.Run("worker_with_another_group_is_refused", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		out, err := runStage(t, manifest, tmpRoot, seam("enter-group=4242"))
		if err == nil || unprivilegedStagePassed(out) || !strings.Contains(out, "unprivileged: refused to run with uid=") || !strings.Contains(out, "4242") || !strings.Contains(out, "test binary exited 97") {
			t.Fatalf("a worker with another group: %v, want the worker refused with 97 and the stage failed:\n%s", err, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v), want nothing", entries, err)
		}
	})

	t.Run("large_output_is_streamed_through_the_stage", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestPrintsALot\tTestPrintsALot\n")
		out, err := runStage(t, manifest, tmpRoot)
		if err != nil || !strings.Contains(out, "unprivileged: PASS 1 top-level tests / 1 required entries across 1 packages, 0 skipped") {
			t.Fatalf("a test that prints 16 MiB: %v, want a pass:\n%.4000s", err, out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v), want nothing", entries, err)
		}
	})

	t.Run("missing_or_renamed_test_fails_closed", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestDoesNotExistInSample\tTestDoesNotExistInSample\n")
		out, err := runStage(t, manifest, tmpRoot)
		if err == nil {
			t.Fatalf("expected failure for missing test, got PASS:\n%s", out)
		}
		if !strings.Contains(out, "missing required top-level PASS") {
			t.Fatalf("expected missing required PASS refusal, got:\n%s", out)
		}
	})

	t.Run("injected_skip_fails_closed_even_when_binary_exits_zero", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestAlwaysSkips\tTestAlwaysSkips\n")
		out, err := runStage(t, manifest, tmpRoot)
		if err == nil {
			t.Fatalf("expected failure for skipping test, got PASS:\n%s", out)
		}
		if !strings.Contains(out, "1 skipped test(s): TestAlwaysSkips") {
			t.Fatalf("expected skip refusal, got:\n%s", out)
		}
	})

	t.Run("failing_test_binary_exit_fails_closed", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestAlwaysFails\tTestAlwaysFails\n")
		out, err := runStage(t, manifest, tmpRoot)
		if err == nil {
			t.Fatalf("expected failure for failing test, got PASS:\n%s", out)
		}
		if !strings.Contains(out, "test binary exited 1") {
			t.Fatalf("expected separate binary exit refusal, got:\n%s", out)
		}
	})

	t.Run("separate_test2json_exit_fails_closed_even_when_binary_exits_zero", func(t *testing.T) {
		manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		raw := filepath.Join(t.TempDir(), "raw.out")
		jfile := filepath.Join(t.TempDir(), "out.json")
		if err := os.WriteFile(raw, []byte("PASS\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		jsonBody := "{\"Action\":\"pass\",\"Package\":\"example.invalid/unprivfixture/sample\",\"Test\":\"TestPermDeniedAsOrdinaryAccount\"}\n"
		if err := os.WriteFile(jfile, []byte(jsonBody), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", "-I", "-B", verifier, "verify", manifest, "./sample", "0", "2", raw, jfile)
		cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected failure when test2json exits non-zero, got PASS:\n%s", out)
		}
		if !strings.Contains(string(out), "go tool test2json exited 2") {
			t.Fatalf("expected test2json exit refusal, got:\n%s", out)
		}
	})

	t.Run("root_uid_guard_refuses_undropped_setpriv_and_root_skip_fails_verifier", func(t *testing.T) {
		if os.Getuid() != 0 {

			manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
			raw := filepath.Join(t.TempDir(), "raw.out")
			jfile := filepath.Join(t.TempDir(), "root-skip.json")
			if err := os.WriteFile(raw, []byte("PASS\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			jsonBody := "{\"Action\":\"skip\",\"Package\":\"example.invalid/unprivfixture/sample\",\"Test\":\"TestPermDeniedAsOrdinaryAccount\"}\n"
			if err := os.WriteFile(jfile, []byte(jsonBody), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("python3", "-I", "-B", verifier, "verify", manifest, "./sample", "0", "0", raw, jfile)
			cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "1 skipped test(s)") {
				t.Fatalf("expected skip refusal, got err=%v out=%s", err, out)
			}
			return
		}

		fakeBin := t.TempDir()
		fakeSetpriv := filepath.Join(fakeBin, "setpriv")
		body := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in --*) shift ;; *) break ;; esac; done\nexec \"$@\"\n"
		if err := os.WriteFile(fakeSetpriv, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		out, err := runStage(t, manifest, tmpRoot, "PATH="+fakeBin+":"+os.Getenv("PATH"))
		if err == nil {
			t.Fatalf("expected failure when setpriv fails to drop uid 0, got PASS:\n%s", out)
		}
		if !strings.Contains(out, "refused to run with uid=0") || !strings.Contains(out, "test binary exited 97") {
			t.Fatalf("expected uid=0 refusal with exit 97, got:\n%s", out)
		}
		if !strings.Contains(out, "unprivileged: the worker refused to empty ") || !strings.Contains(out, "the worker's emptying step exited 97") {
			t.Fatalf("expected the emptying step refused with 97 too, got:\n%s", out)
		}
		if entries, err := os.ReadDir(tmpRoot); err != nil || len(entries) != 0 {
			t.Fatalf("the stage left %v in its TMPDIR (%v): home was empty and should have gone by rmdir", entries, err)
		}
	})

	t.Run("inherited_env_var_cannot_shrink_checked_in_inventory", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		small := writeManifest(t, "./sample\tTestPermDeniedAsOrdinaryAccount\tTestPermDeniedAsOrdinaryAccount\n")
		out, err := runStage(t, "", tmpRoot, "AII_UNPRIVILEGED_TESTS="+small)
		if err == nil {
			t.Fatalf("inherited AII_UNPRIVILEGED_TESTS overrode checked-in inventory:\n%s", out)
		}
		if !strings.Contains(out, "./cmd/aii") && !strings.Contains(out, "responder.wasm") {
			t.Fatalf("expected failure against checked-in inventory, got:\n%s", out)
		}
	})

	t.Run("child_consuming_stdin_cannot_truncate_plan_stream", func(t *testing.T) {
		ordinaryOnly(t)
		tmpRoot := makeTmpRoot(t)
		manifest := writeManifest(t,
			"./sample\tTestDrainsStdin\tTestDrainsStdin\n"+
				"./second\tTestSecondPackageStillRuns\tTestSecondPackageStillRuns\n",
		)
		out, err := runStage(t, manifest, tmpRoot)
		if err != nil {
			t.Fatalf("expected both packages to pass despite stdin read in first package, got %v:\n%s", err, out)
		}
		if !strings.Contains(out, "unprivileged: PASS 2 top-level tests / 2 required entries across 2 packages, 0 skipped") {
			t.Fatalf("second package was truncated or missing PASS:\n%s", out)
		}
	})
}
