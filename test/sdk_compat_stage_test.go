package test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// sdk_compat_stage_test.go — the sdkcompat stage's own rules, held where
// they can be held without TinyGo or the SDK: the stage never skips, it
// refuses by name what it lacks, a skipped test or a run with no test
// fails it, its exit status is the tests' own, and the gate runs it as a
// stage whose evidence lands beside the others'.
//
// The script runs here against a fixture: a one-commit SDK repository,
// and a go, a TinyGo and an aiisdk that only pretend, each doing just
// enough for the script to reach its tests. What the tests print is the
// case's to choose.

const stageGo = `#!/bin/sh
case "$1" in
version) echo "go version go0.0.0-fixture"; exit 0 ;;
build)
  out=
  while [ $# -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done
  if [ -n "${FAKE_SKIP_WORKER_BUILD:-}" ] && [ "$(basename "$out")" = "aii-plugin-worker" ]; then exit 0; fi
  cp "$FAKE_TOOL" "$out" && chmod +x "$out"; exit $? ;;
test)
  [ -z "$FAKE_GO_LOG" ] || echo "dir=$PWD os=$AII_OS_DIR sdk=$AII_PLUGIN_SDK_DIR plan=$AII_PLANNING_REVIEW_FIXTURES worker=$AII_ACTUAL_PLUGIN_WORKER args=$*" >> "$FAKE_GO_LOG"
  if [ -n "${FAKE_SDK_INSPECT:-}" ] && [ -n "${AII_PLUGIN_SDK_DIR:-}" ] && [ ! -e "$FAKE_SDK_INSPECT" ]; then
    head_out=$(git -C "$AII_PLUGIN_SDK_DIR" rev-parse HEAD)
    head_rc=$?
    status_out=$(git -C "$AII_PLUGIN_SDK_DIR" status --porcelain)
    status_rc=$?
    objects_out=$(find "$AII_PLUGIN_SDK_DIR/.git/objects" -type f -print)
    objects_rc=$?
    hardlinks_out=$(find "$AII_PLUGIN_SDK_DIR/.git/objects" -type f -links +1 -print)
    hardlinks_rc=$?
    status_lines=0
    if [ -n "$status_out" ]; then
      status_lines=$(printf '%s\n' "$status_out" | wc -l | tr -d ' ')
    fi
    objects_count=0
    if [ -n "$objects_out" ]; then
      objects_count=$(printf '%s\n' "$objects_out" | wc -l | tr -d ' ')
    fi
    hardlinks_count=0
    if [ -n "$hardlinks_out" ]; then
      hardlinks_count=$(printf '%s\n' "$hardlinks_out" | wc -l | tr -d ' ')
    fi
    {
      printf 'dir=%s\n' "$AII_PLUGIN_SDK_DIR"
      printf 'head_rc=%s\n' "$head_rc"
      printf 'head=%s\n' "$head_out"
      printf 'status_rc=%s\n' "$status_rc"
      printf 'status_lines=%s\n' "$status_lines"
      if [ -n "$status_out" ]; then
        printf '%s\n' "$status_out" | sed 's/^/status_line=/'
      fi
      printf 'objects_rc=%s\n' "$objects_rc"
      printf 'objects_count=%s\n' "$objects_count"
      printf 'hardlinks_rc=%s\n' "$hardlinks_rc"
      printf 'hardlinks_count=%s\n' "$hardlinks_count"
      if [ -n "$hardlinks_out" ]; then
        printf '%s\n' "$hardlinks_out" | sed 's/^/hardlink=/'
      fi
      printf 'inspect_complete=1\n'
    } > "$FAKE_SDK_INSPECT"
  fi
  if [ -n "${FAKE_NO_MATCH_RUN:-}" ]; then
    prev=
    for a in "$@"; do
      if [ "$prev" = "-run" ] && [ "$a" = "$FAKE_NO_MATCH_RUN" ]; then
        printf 'testing: warning: no tests to run\nPASS\nok  \tfixture\t0.1s\n'
        exit 0
      fi
      prev=$a
    done
  fi
  printf '%b' "$FAKE_TEST_OUTPUT"
  exit "${FAKE_TEST_EXIT:-0}" ;;
esac
echo "fixture go: $*" >&2
exit 2
`

const stageTool = `#!/bin/sh
field() { sed -n "s/.*\"$1\": \"\([^\"]*\)\".*/\1/p" plugin.json | head -n 1; }
case "$1" in
build) mkdir -p dist && : > "dist/$(field id).wasm" ;;
package) mkdir -p dist && field version > "dist/$(field id)-$(field version).aiiospkg" ;;
devcert) mkdir -p .keys && : > .keys/certifier-root.pub.json && : > .keys/aiii_plugin_publisher_certifier_status.json ;;
sign) ;;
*) echo "fixture tool: $*" >&2; exit 2 ;;
esac
`

type stageFixture struct {
	root, sdk, rev, bin, planning string
}

func newStageFixture(t *testing.T) stageFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stage is a POSIX shell script, run by the gate")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	f := stageFixture{root: t.TempDir(), sdk: t.TempDir(), bin: t.TempDir(), planning: t.TempDir()}
	for _, name := range []string{"planning-0.9.1.aiiospkg", "planning-0.8.2.aiiospkg"} {
		write(t, f.planning, name, "fixture-"+name+"\n")
	}
	for _, name := range []string{"run_sdk_compat.sh", "toolchain.sh"} {
		script, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		write(t, f.root, filepath.Join("test", name), string(script))
	}
	git(t, f.sdk, "init", "-q", "-b", "main")
	write(t, f.sdk, "examples/compat/plugin.json", "{\n  \"id\": \"com.aiii.examples.compat\",\n  \"version\": \"0.1.0\"\n}\n")
	write(t, f.sdk, "examples/interaction-reader/plugin.json", "{\n  \"id\": \"org.example.interaction-reader\",\n  \"version\": \"0.1.0\"\n}\n")
	git(t, f.sdk, "add", "-A")
	git(t, f.sdk, "commit", "-qm", "the kit")
	f.rev = strings.TrimSpace(git(t, f.sdk, "rev-parse", "HEAD"))
	write(t, f.root, "test/sdk-compat.rev", f.rev+"\n")
	for name, body := range map[string]string{"go": stageGo, "tool": stageTool, "tinygo": "#!/bin/sh\necho tinygo version 0.0.0-fixture\n"} {
		write(t, f.bin, name, body)
		if err := os.Chmod(filepath.Join(f.bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// run runs the stage with the tests printing output and exiting code.
func (f stageFixture) run(t *testing.T, output string, code string, env ...string) (int, string) {
	t.Helper()
	cmd := exec.Command("bash", "test/run_sdk_compat.sh")
	cmd.Dir = f.root
	baseEnv := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AII_PLANNING_REVIEW_FIXTURES=") || strings.HasPrefix(kv, "AII_PLUGIN_SDK_DIR=") {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	cmd.Env = append(baseEnv,
		"AII_GO="+filepath.Join(f.bin, "go"), "TINYGO="+filepath.Join(f.bin, "tinygo"), "AII_SDK_DIR="+f.sdk,
		"AII_PLANNING_REVIEW_FIXTURES="+f.planning,
		"FAKE_TOOL="+filepath.Join(f.bin, "tool"), "FAKE_TEST_OUTPUT="+output, "FAKE_TEST_EXIT="+code)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	status := 0
	if ee, ok := err.(*exec.ExitError); ok {
		status = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running the stage: %v\n%s", err, out)
	}
	return status, string(out)
}

func TestTheSDKCompatStageComparesTheKitsVectorsWithThisTrees(t *testing.T) {
	f := newStageFixture(t)
	log := filepath.Join(t.TempDir(), "go-test.log")
	if status, out := f.run(t, stagePassed, "0", "FAKE_GO_LOG="+log); status != 0 {
		t.Fatalf("a passing run failed the stage (exit %d):\n%s", status, out)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "-tags e2e") && strings.Contains(line, "TestVectorsMatchSibling") && strings.Contains(line, "TestEveryVectorIsDeclared") && strings.Contains(line, "./e2e/") {
			found = true
			if !strings.Contains(line, "os="+f.root) && !strings.Contains(line, "/"+filepath.Base(f.root)) {
				t.Errorf("the host is not this tree (%s): %s", f.root, line)
			}
			if strings.Contains(line, "dir="+f.root+" ") {
				t.Errorf("the kit's test ran in this tree, not the extracted kit: %s", line)
			}
		}
	}
	if !found {
		t.Errorf("the stage never ran the kit's vector comparison:\n%s", raw)
	}
}

func TestTheSDKCompatStageHoldsTheVoiceEventNamesToTheKit(t *testing.T) {
	f := newStageFixture(t)
	log := filepath.Join(t.TempDir(), "go-test.log")
	if status, out := f.run(t, stagePassed, "0", "FAKE_GO_LOG="+log); status != 0 {
		t.Fatalf("a passing run failed the stage (exit %d):\n%s", status, out)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "TestTheVoiceEventNamesAreTheKits") && strings.Contains(line, "./internal/pluginhost/") {
			found = true
			if !strings.Contains(line, "dir="+f.root+" ") && !strings.Contains(line, "/"+filepath.Base(f.root)+" ") {
				t.Errorf("the voice event names were checked outside this tree (%s): %s", f.root, line)
			}
		}
	}
	if !found {
		t.Errorf("the stage never held the voice event names to the kit:\n%s", raw)
	}
}

const stagePassed = `=== RUN   TestSDKCompat\n--- PASS: TestSDKCompat (0.01s)\nPASS\nok  \tfixture\t0.1s\n`

// A RUN THAT PASSED PASSES, and says what it built from: the pinned
// commit and the hash of every package the suite installed.
func TestTheSDKCompatStagePassesAPassingRunAndNamesWhatItBuilt(t *testing.T) {
	f := newStageFixture(t)
	status, out := f.run(t, stagePassed, "0")
	if status != 0 {
		t.Fatalf("a passing run failed the stage (exit %d):\n%s", status, out)
	}
	for _, want := range []string{"sdk revision=" + f.rev, `sdk tinygo="tinygo version 0.0.0-fixture"`,
		"sdk package compat-t0.aiiospkg sha256=", "sdk package compat-0.1.0.aiiospkg sha256=", "sdk package compat-0.2.0.aiiospkg sha256=",
		"sdk planning fixture planning-0.9.1.aiiospkg sha256=", "sdk planning fixture planning-0.8.2.aiiospkg sha256=",
		"sdkcompat exit=0"} {
		if !strings.Contains(out, want) {
			t.Errorf("the stage's record lacks %q:\n%s", want, out)
		}
	}
}

// A SKIP IS NOT A PASS, and neither is a run in which no test ran: the
// suite skips outside the gate, and a -run that matched nothing exits 0.
func TestTheSDKCompatStageFailsASkipAndARunWithNoTest(t *testing.T) {
	f := newStageFixture(t)
	for output, want := range map[string]string{
		`=== RUN   TestSDKCompat\n--- SKIP: TestSDKCompat (0.00s)\nPASS\nok  \tfixture\t0.1s\n`: "a skip is not a pass",
		`testing: warning: no tests to run\nPASS\nok  \tfixture\t0.1s\n`:                        "no test ran",
	} {
		status, out := f.run(t, output, "0")
		if status == 0 || !strings.Contains(out, want) {
			t.Errorf("the stage must fail saying %q, got exit %d:\n%s", want, status, out)
		}
	}
}

// THE EXIT STATUS IS THE TESTS' OWN: captured, not a pipeline's.
func TestTheSDKCompatStageExitsWithTheTestsOwnStatus(t *testing.T) {
	f := newStageFixture(t)
	status, out := f.run(t, `--- FAIL: TestSDKCompat (0.01s)\nFAIL\n`, "3")
	if status != 3 {
		t.Fatalf("a run that exited 3 must end the stage 3, got %d:\n%s", status, out)
	}
}

// NOTHING IS MISSING QUIETLY: a pin that is not a commit, a checkout that
// is not there or lacks the pin, and a TinyGo that is not there each end
// the stage by name, before anything is built or tested.
func TestTheSDKCompatStageRefusesWhatItLacksByName(t *testing.T) {
	for _, c := range []struct {
		name, want string
		setup      func(f stageFixture) []string
	}{
		{"pin", "must hold one full commit id", func(f stageFixture) []string {
			write(t, f.root, "test/sdk-compat.rev", "main\n")
			return nil
		}},
		{"checkout", "no SDK checkout", func(f stageFixture) []string { return []string{"AII_SDK_DIR=" + t.TempDir()} }},
		{"revision", "does not hold the pinned commit", func(f stageFixture) []string {
			write(t, f.root, "test/sdk-compat.rev", strings.Repeat("a", 40)+"\n")
			return nil
		}},
		{"tinygo", "no TinyGo", func(f stageFixture) []string {
			return []string{"TINYGO=" + filepath.Join(f.bin, "missing-tinygo")}
		}},
		{"planning_unset", "AII_PLANNING_REVIEW_FIXTURES is unset", func(f stageFixture) []string {
			return []string{"AII_PLANNING_REVIEW_FIXTURES="}
		}},
		{"planning_091", "missing planning-0.9.1.aiiospkg", func(f stageFixture) []string {
			if err := os.Remove(filepath.Join(f.planning, "planning-0.9.1.aiiospkg")); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
		{"planning_082", "missing planning-0.8.2.aiiospkg", func(f stageFixture) []string {
			if err := os.Remove(filepath.Join(f.planning, "planning-0.8.2.aiiospkg")); err != nil {
				t.Fatal(err)
			}
			return nil
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newStageFixture(t)
			status, out := f.run(t, stagePassed, "0", c.setup(f)...)
			if status == 0 || !strings.Contains(out, c.want) {
				t.Fatalf("the stage must refuse saying %q, got exit %d:\n%s", c.want, status, out)
			}
			if strings.Contains(out, "--- PASS") || strings.Contains(out, "sdk package") {
				t.Fatalf("the stage built or tested before refusing:\n%s", out)
			}
		})
	}
}

// THE GATE RUNS IT AS A STAGE: by name, with its log retained and its
// exit recorded in gate.log like every other stage's. A checkout that is
// not there is the cheapest way to watch it run and fail.
func TestTheGateRunsTheSDKCompatStage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the gate is a POSIX shell script")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", root, "rev-parse", "--git-dir").Run(); err != nil {
		t.Skip("an extracted source archive: the gate refuses without a tree, which the gate's own test proves")
	}
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		if goBin, err = exec.LookPath("go"); err != nil {
			t.Skip("no Go toolchain")
		}
	}
	evidence := t.TempDir()
	cmd := gateCommand(t, context.Background(), root, gateTmpParent(t), append(os.Environ(), "EVIDENCE_DIR="+evidence, "GATE_ONLY=sdkcompat", "AII_GO="+goBin, "AII_SDK_DIR="+t.TempDir()))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "GATE_RESULT_FAIL") {
		t.Fatalf("the stage must fail the gate without its checkout: %v\n%s", err, out)
	}
	gateLog, _ := os.ReadFile(filepath.Join(evidence, "gate.log"))
	if !strings.Contains(string(gateLog), "stage=sdkcompat ") || !strings.Contains(string(gateLog), "exit=1 log=sdkcompat.log") || !strings.Contains(string(gateLog), "verdict=FAIL") {
		t.Fatalf("gate.log must record the sdkcompat stage and its exit:\n%s", gateLog)
	}
	stageLog, _ := os.ReadFile(filepath.Join(evidence, "sdkcompat.log"))
	if !strings.Contains(string(stageLog), "no SDK checkout") {
		t.Fatalf("the stage's log must be retained, saying why: %q", stageLog)
	}
}

// Each native calibration test and the signed released Planning review test
// runs in its own exact-name go test invocation so renaming or removing any
// single test fails the stage under the no-skip/no-empty rule.
func TestTheSDKCompatStageRunsCalibrationAndReleasedPlanningTestsByExactName(t *testing.T) {
	f := newStageFixture(t)
	logPath := filepath.Join(t.TempDir(), "go-test.log")
	if status, out := f.run(t, stagePassed, "0", "FAKE_GO_LOG="+logPath); status != 0 {
		t.Fatalf("a passing run failed the stage (exit %d):\n%s", status, out)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for _, name := range []string{
		"TestNativeCalibrationBrokerFailureKeepsOldBytes",
		"TestNativeCalibrationRetirementDrainsBeforeSuccessor",
		"TestNativeCalibrationCancelledDeliveryKeepsRedirectBusy",
	} {
		sel, hit := "-run ^"+name+"$", false
		for _, line := range lines {
			if strings.Contains(line, sel) && strings.Contains(line, "./internal/app/") {
				hit = true
				if !strings.Contains(line, "sdk=") || strings.Contains(line, "sdk= ") || strings.Contains(line, "sdk="+f.sdk+" ") {
					t.Errorf("%s did not receive disposable pinned AII_PLUGIN_SDK_DIR: %s", name, line)
				}
			}
		}
		if !hit {
			t.Errorf("sdkcompat did not run %s in its own exact-name invocation:\n%s", name, raw)
		}
	}
	wantPlan := f.planning
	if resolved, err := filepath.EvalSymlinks(f.planning); err == nil {
		wantPlan = resolved
	}
	reviewHit := false
	for _, line := range lines {
		if strings.Contains(line, "-run ^TestReleasedPlanningReviewsOnlyWithItsInteractionGrant$") && strings.Contains(line, "./internal/app/") {
			reviewHit = true
			if !strings.Contains(line, "plan="+wantPlan+" ") || strings.Contains(line, "worker= ") {
				t.Errorf("released Planning review test missing fixture dir or worker: %s", line)
			}
		}
	}
	if !reviewHit {
		t.Errorf("sdkcompat did not run TestReleasedPlanningReviewsOnlyWithItsInteractionGrant by exact name:\n%s", raw)
	}
}

// If TestReleasedPlanningReviewsOnlyWithItsInteractionGrant is removed or
// renamed while both Planning archives are present, the no-match failure line
// must identify that missing test selector by name.
func TestTheSDKCompatStageNamesMissingReleasedPlanningTestOnNoMatch(t *testing.T) {
	f := newStageFixture(t)
	status, out := f.run(t, stagePassed, "0",
		"FAKE_NO_MATCH_RUN=^TestReleasedPlanningReviewsOnlyWithItsInteractionGrant$")
	want := "sdkcompat: no test ran (selector=^TestReleasedPlanningReviewsOnlyWithItsInteractionGrant$)"
	if status == 0 || !strings.Contains(out, want) {
		t.Fatalf("missing signed Planning test must fail naming %q, got exit %d:\n%s", want, status, out)
	}
}

// The disposable pinned SDK checkout must never rely on hardlinks into
// AII_SDK_DIR: when TMPDIR and AII_SDK_DIR sit on different filesystems,
// `git clone --local` fails with EXDEV before any host test runs. Even on a
// single filesystem, object files must be independent copies (nlink == 1),
// and the checkout must resolve to the exact pinned test/sdk-compat.rev
// commit rather than a newer HEAD in AII_SDK_DIR.
func TestTheSDKCompatStageClonesPinnedSDKAcrossDevicesWithoutHardlinks(t *testing.T) {
	f := newStageFixture(t)
	// Advance AII_SDK_DIR past test/sdk-compat.rev so HEAD != pinned rev.
	write(t, f.sdk, "AFTER_PIN.txt", "newer commit after pin\n")
	git(t, f.sdk, "add", "AFTER_PIN.txt")
	git(t, f.sdk, "commit", "-qm", "advance sdk past pin")
	laterRev := strings.TrimSpace(git(t, f.sdk, "rev-parse", "HEAD"))
	if laterRev == f.rev {
		t.Fatalf("fixture failed to advance sdk HEAD past pin %s", f.rev)
	}

	assertInspect := func(t *testing.T, inspectPath, wantDirPrefix string) {
		t.Helper()
		raw, err := os.ReadFile(inspectPath)
		if err != nil {
			t.Fatalf("read inspect record: %v", err)
		}
		kv := map[string]string{}
		var hardlinks []string
		var statusLines []string
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if strings.HasPrefix(line, "hardlink=") {
				hardlinks = append(hardlinks, strings.TrimPrefix(line, "hardlink="))
				continue
			}
			if strings.HasPrefix(line, "status_line=") {
				statusLines = append(statusLines, strings.TrimPrefix(line, "status_line="))
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if ok {
				kv[k] = v
			}
		}
		requireKey := func(k string) string {
			t.Helper()
			v, ok := kv[k]
			if !ok {
				t.Fatalf("inspect record incomplete: missing %q\n%s", k, raw)
			}
			return v
		}
		if requireKey("inspect_complete") != "1" {
			t.Fatalf("inspect record incomplete (inspect_complete=%q)\n%s", kv["inspect_complete"], raw)
		}
		if requireKey("dir") == "" {
			t.Fatalf("inspect record missing sdk-pin dir\n%s", raw)
		}
		if rc := requireKey("head_rc"); rc != "0" {
			t.Fatalf("observer git rev-parse HEAD failed (rc=%q)\n%s", rc, raw)
		}
		if requireKey("head") != f.rev {
			t.Fatalf("sdk-pin HEAD=%q, want pinned rev %q (source HEAD=%q)\n%s", kv["head"], f.rev, laterRev, raw)
		}
		if rc := requireKey("status_rc"); rc != "0" {
			t.Fatalf("observer git status --porcelain failed (rc=%q)\n%s", rc, raw)
		}
		if lines := requireKey("status_lines"); lines != "0" || len(statusLines) > 0 {
			t.Fatalf("sdk-pin status not clean (status_lines=%q, lines=%v)\n%s", lines, statusLines, raw)
		}
		if rc := requireKey("objects_rc"); rc != "0" {
			t.Fatalf("observer object scan failed (rc=%q)\n%s", rc, raw)
		}
		objectsCount, err := strconv.Atoi(requireKey("objects_count"))
		if err != nil || objectsCount <= 0 {
			t.Fatalf("observer found no git objects to inspect (objects_count=%q, err=%v)\n%s", kv["objects_count"], err, raw)
		}
		if rc := requireKey("hardlinks_rc"); rc != "0" {
			t.Fatalf("observer hardlink scan failed (rc=%q)\n%s", rc, raw)
		}
		if hc := requireKey("hardlinks_count"); hc != "0" || len(hardlinks) > 0 {
			t.Fatalf("sdk-pin hardlinked object file(s) from source SDK (hardlinks_count=%q, len=%d): %v", hc, len(hardlinks), hardlinks)
		}
		if wantDirPrefix != "" {
			gotDir := kv["dir"]
			wantPrefix := wantDirPrefix
			if evalGot, err := filepath.EvalSymlinks(gotDir); err == nil {
				gotDir = evalGot
			}
			if evalWant, err := filepath.EvalSymlinks(wantPrefix); err == nil {
				wantPrefix = evalWant
			}
			if !strings.HasPrefix(gotDir, wantPrefix+string(os.PathSeparator)) {
				t.Fatalf("sdk-pin dir %q is not under expected TMPDIR %q", gotDir, wantPrefix)
			}
		}
	}

	t.Run("same_device_copies_objects_without_hardlinks", func(t *testing.T) {
		inspect := filepath.Join(t.TempDir(), "inspect-same.txt")
		status, out := f.run(t, stagePassed, "0", "FAKE_SDK_INSPECT="+inspect)
		if status != 0 {
			t.Fatalf("stage failed on same-device TMPDIR (exit %d):\n%s", status, out)
		}
		assertInspect(t, inspect, "")
	})

	t.Run("cross_device_tmp_clones_pinned_rev", func(t *testing.T) {
		requireXdev := os.Getenv("AII_REQUIRE_XDEV") == "1"
		srcDev, ok := statDevice(f.sdk)
		if !ok {
			if requireXdev {
				t.Fatalf("AII_REQUIRE_XDEV=1: could not stat device of sdk fixture %s (%s)", f.sdk, runtime.GOOS)
			}
			t.Skipf("device IDs unavailable on %s for %s; same-device subtest enforces --no-hardlinks copy semantics", runtime.GOOS, f.sdk)
		}
		var xdevRoot string
		var dstDev uint64
		for _, cand := range []string{"/dev/shm", "/tmp", "/var/tmp", os.TempDir()} {
			d, ok := statDevice(cand)
			if !ok || d == srcDev {
				continue
			}
			dir, err := os.MkdirTemp(cand, "aii-sdkcompat-xdev-*")
			if err != nil {
				continue
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			if realDev, ok := statDevice(dir); ok && realDev != srcDev {
				xdevRoot = dir
				dstDev = realDev
				break
			}
		}
		if xdevRoot == "" {
			if requireXdev {
				t.Fatalf("AII_REQUIRE_XDEV=1: no distinct writable filesystem found for cross-device control (os=%s, sdk_dev=%d)", runtime.GOOS, srcDev)
			}
			t.Skipf("no second writable filesystem distinct from %s (os=%s, sdk_dev=%d); same-device subtest enforces --no-hardlinks copy semantics", f.sdk, runtime.GOOS, srcDev)
		}
		t.Logf("verified distinct devices: sdk_dev=%d (%s) != tmp_dev=%d (%s)", srcDev, f.sdk, dstDev, xdevRoot)
		inspect := filepath.Join(t.TempDir(), "inspect-xdev.txt")
		status, out := f.run(t, stagePassed, "0",
			"TMPDIR="+xdevRoot,
			"FAKE_SDK_INSPECT="+inspect)
		if status != 0 {
			t.Fatalf("stage failed across devices sdk_dev=%d tmp_dev=%d (exit %d):\n%s", srcDev, dstDev, status, out)
		}
		assertInspect(t, inspect, xdevRoot)
	})
}

func TestTheSDKCompatStageRefusesMissingPluginWorker(t *testing.T) {
	f := newStageFixture(t)
	status, out := f.run(t, stagePassed, "0", "FAKE_SKIP_WORKER_BUILD=1")
	if status == 0 {
		t.Fatalf("stage passed without an executable plugin worker:\n%s", out)
	}
	if !strings.Contains(out, "the stage's plugin worker") {
		t.Fatalf("stage refusal did not name the missing plugin worker (exit %d):\n%s", status, out)
	}
}
