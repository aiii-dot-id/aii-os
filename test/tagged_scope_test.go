package test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func isTopLevelTestDecl(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") {
		return false
	}
	if fn.Type.Results != nil && len(fn.Type.Results.List) != 0 {
		return false
	}
	if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	field := fn.Type.Params.List[0]
	if len(field.Names) > 1 {
		return false
	}
	star, ok := field.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "testing" && sel.Sel.Name == "T"
}

func packageTestsForTags(t *testing.T, root, relDir string, tags []string) map[string]string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(relDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := build.Default
	c.GOOS, c.GOARCH, c.CgoEnabled, c.BuildTags = "linux", "amd64", false, tags
	fset := token.NewFileSet()
	out := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, "_test.go") {
			continue
		}
		ok, err := c.MatchFile(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		relFile := relDir + "/" + name
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && isTopLevelTestDecl(fn) {
				out[relDir+":"+fn.Name.Name] = relFile
			}
		}
	}
	return out
}

func liveOnlyRootTests(t *testing.T, root string) []string {
	t.Helper()
	fset := token.NewFileSet()
	defCtx := build.Default
	defCtx.GOOS, defCtx.GOARCH, defCtx.CgoEnabled, defCtx.BuildTags = "linux", "amd64", false, nil
	liveCtx := defCtx
	liveCtx.BuildTags = []string{"live"}
	var found []string
	walkGo(t, root, func(path, name string) {
		if !strings.HasSuffix(name, "_test.go") {
			return
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte("//go:build")) || !bytes.Contains(raw, []byte("live")) {
			return
		}
		dir := filepath.Dir(path)
		inDef, err := defCtx.MatchFile(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		inLive, err := liveCtx.MatchFile(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		if inDef || !inLive {
			return
		}
		file, err := parser.ParseFile(fset, path, raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && isTopLevelTestDecl(fn) {
				found = append(found, rel+":"+fn.Name.Name)
			}
		}
	})
	slices.Sort(found)
	return found
}

func TestDefaultBuildIncludesOfflineControlsAndKeepsLiveProviderOptIn(t *testing.T) {
	root := repoRoot(t)
	appDef := packageTestsForTags(t, root, "internal/app", nil)
	wantColdOffline := []string{
		"internal/app:TestACapResendIsADispatchOfItsOwnInTheSameTurn",
		"internal/app:TestALegsRequestsAreItsOwnTurnNotTheOperators",
		"internal/app:TestEachAttemptIsJoinedToItsOwnDispatch",
		"internal/app:TestACanceledAttemptIsNeverTakenForItsSuccessor",
		"internal/app:TestACancellationAfterArrivalStaysWithItsAttempt",
		"internal/app:TestTheTestTransportKeepsTheHeaderTimeout",
		"internal/app:TestTheOpeningIsBoundAtTheMessagesStart",
		"internal/app:TestTheLiveRowsOnAKeyAskTheirOwnDialect",
		"internal/app:TestOnlyAReasoningItemTheParserKeepsIsCarried",
		"internal/app:TestAResetIsToldAsAFallOrAFlatCount",
	}
	for _, key := range wantColdOffline {
		if _, ok := appDef[key]; !ok {
			t.Errorf("cold-offline control %s is not compiled by the default build", key)
		}
	}
	wantBootedAppNoVendor := []string{
		"internal/app:TestTheAppsOwnTurnsAreTheAttemptsTurns",
	}
	for _, key := range wantBootedAppNoVendor {
		if _, ok := appDef[key]; !ok {
			t.Errorf("booted-App no-vendor control %s is not compiled by the default build", key)
		}
	}
	if file, ok := appDef["internal/app:TestALiveSessionKeepsEachVendorsCacheAndReasoning"]; ok {
		t.Errorf("live provider test must stay opt-in behind //go:build live, found in default build at %s", file)
	}

	wantLiveOnly := []string{"internal/app/prompt_cache_live_test.go:TestALiveSessionKeepsEachVendorsCacheAndReasoning"}
	if got := liveOnlyRootTests(t, root); !slices.Equal(got, wantLiveOnly) {
		t.Errorf("live-only tests = %v, want %v", got, wantLiveOnly)
	}

	if accDef := packageTestsForTags(t, root, "test/acceptance", nil); len(accDef) != 0 {
		t.Errorf("test/acceptance compiled in default build: %v", accDef)
	}
	accTagged := packageTestsForTags(t, root, "test/acceptance", []string{"acceptance"})

	wantAcc := []string{
		"test/acceptance:TestABusyStartIsDeclaredUnattributed",
		"test/acceptance:TestAWrongTokenFailsWithoutPrintingIt",
		"test/acceptance:TestAnAttemptThatNeverRestsIsRecordedNotQuiescent",
		"test/acceptance:TestAttemptReadsTheRestoredSlot",
		"test/acceptance:TestCaptureBindingNamesExactBytesAndFreshRun",
		"test/acceptance:TestDriveObservesAttemptsAndTheJudgeScoresThem",
		"test/acceptance:TestDriveReadsMetricsFromTheFrozenSeedRestore",
		"test/acceptance:TestDriveStopsBeforeSecondChatWhenConfiguredDatabaseLinkChanges",
		"test/acceptance:TestFreshSlotsCannotShareAnOutsideDatabase",
		"test/acceptance:TestOwnedArchiveBoundary",
		"test/acceptance:TestOwnedArchivePathStillNamesTheOpenedFile",
		"test/acceptance:TestOwnedArchiveRejectsFIFOWithoutWriter",
		"test/acceptance:TestOwnedAttemptKeepsSlotWhenStopReportsGroupAlive",
		"test/acceptance:TestOwnedRunV2LinuxControl",
		"test/acceptance:TestOwnedSeedCancelDuringFirstPassLeavesNoSlot",
		"test/acceptance:TestOwnedSeedCancellationCleansAttempt",
		"test/acceptance:TestOwnedSeedChangedBetweenPassesRefused",
		"test/acceptance:TestOwnedSeedDigestRefusedBeforeMkdirTemp",
		"test/acceptance:TestOwnedSeedParentAndConfigBoundaries",
		"test/acceptance:TestOwnedSeedRefusesIncompleteRestore",
		"test/acceptance:TestOwnedSeedResetsEachAttempt",
		"test/acceptance:TestPreparedOwnedTargetsReadIndependentStores",
		"test/acceptance:TestProtectedRootThroughAlias",
		"test/acceptance:TestProtectedRootUsesVolumeNameSemantics",
		"test/acceptance:TestSlotConfigMustStayOutsideProtectedRoot",
		"test/acceptance:TestTheDriverRefusesLiveIdentities",
		"test/acceptance:TestTheDriverRefusesWhatItCannotReachLocally",
		"test/acceptance:TestTheDriverRefusesWithoutTheDisposableDeclaration",
		"test/acceptance:TestTheDriverRefusesWithoutTheLiveIdentitiesNamed",
		"test/acceptance:TestUsageIsCompleteOnlyWhenEveryTableIsThereAndKnown",
	}
	var gotAcc []string
	for k := range accTagged {
		gotAcc = append(gotAcc, k)
	}
	slices.Sort(gotAcc)
	if !slices.Equal(gotAcc, wantAcc) {
		t.Errorf("test/acceptance under -tags acceptance = %v, want %v", gotAcc, wantAcc)
	}
}

const acceptanceScopeDriver = `#!/bin/sh
case "$1" in
  version) echo 'go version acceptance-fixture'; exit 0 ;;
esac
[ -z "${AII_ACC_RECORD:-}" ] || printf '%s\n' "browsers=${AII_TEST_BROWSERS-unset} $*" >> "$AII_ACC_RECORD"
mode="${AII_ACC_FIXTURE_MODE:-pass}"
pkgs=; listing=; tags=; json=; golist=; prev=
for arg in "$@"; do
  [ "$prev" = -tags ] && tags=$arg
  case "$arg" in
    -list) listing=1 ;;
    -json) json=1 ;;
    ./test/acceptance|./...) pkgs="$pkgs $arg" ;;
  esac
  prev=$arg
done
[ "$1" = list ] && golist=1
if [ -n "$golist" ]; then
  [ "$tags" = acceptance ] || { echo "missing -tags acceptance in go list" >&2; exit 2; }
  case "$mode" in
    import-fail) echo "go: cannot list ./test/acceptance" >&2; exit 1 ;;
    import-other) echo fixture/test/other; exit 0 ;;
  esac
  echo fixture/test/acceptance
  exit 0
fi
if [ -n "$listing" ]; then
  if [ "${AII_ACC_EXPECT_BROWSERS_ELSEWHERE:-0}" = 1 ] && [ "${AII_TEST_BROWSERS:-}" != elsewhere ]; then
    echo "missing AII_TEST_BROWSERS=elsewhere in discovery" >&2
    exit 2
  fi
  [ "$tags" = acceptance ] || { echo "missing -tags acceptance in discovery" >&2; exit 2; }
  case "$mode" in
    empty-discovery) echo "?   fixture/test/acceptance [no test files]"; exit 0 ;;
    discovery-fail) echo "go: build failed" >&2; exit 1 ;;
  esac
  printf 'TestAccAlpha\nTestAccBeta\n'
  echo "ok  fixture/test/acceptance 0s"
  exit 0
fi
pkg=fixture/test/acceptance
[ "$mode" = other-package-events ] && pkg=other.example/test/acceptance
ev() { # ACTION TEST OUTPUT: one go test -json event of the package
  t=; o=
  [ -n "$2" ] && t=",\"Test\":\"$2\""
  [ -n "$3" ] && o=",\"Output\":\"$3\\n\""
  printf '{"Action":"%s","Package":"%s"%s%s}\n' "$1" "$pkg" "$t" "$o"
}
passed() { ev run "$1"; ev output "$1" "=== RUN   $1"; ev output "$1" "--- PASS: $1 (0.01s)"; ev pass "$1"; }
case "$pkgs" in
  *" ./test/acceptance"*)
    [ "$tags" = acceptance ] || { echo "missing -tags acceptance in test run" >&2; exit 2; }
    [ -n "$json" ] || { echo "the acceptance run must be go test -json" >&2; exit 2; }
    if [ "${AII_ACC_EXPECT_BROWSERS_ELSEWHERE:-0}" = 1 ] && [ "${AII_TEST_BROWSERS:-}" != elsewhere ]; then
      echo "missing AII_TEST_BROWSERS=elsewhere in test run" >&2
      exit 2
    fi
    ev start ""
    case "$mode" in
      run-fail) passed TestAccAlpha; ev run TestAccBeta; ev output TestAccBeta "--- FAIL: TestAccBeta (0.01s)"; ev fail TestAccBeta; ev fail ""; exit 1 ;;
      not-json) passed TestAccAlpha; echo "--- PASS: TestAccBeta (0.01s)"; passed TestAccBeta ;;
      omit-second) passed TestAccAlpha ;;
      skip-second) passed TestAccAlpha; ev run TestAccBeta; ev output TestAccBeta "--- SKIP: TestAccBeta (0.00s)"; ev skip TestAccBeta ;;
      skip-subtest) ev run TestAccAlpha; ev run TestAccAlpha/child; ev output TestAccAlpha/child "--- SKIP: TestAccAlpha/child (0.00s)"; ev skip TestAccAlpha/child; ev output TestAccAlpha "--- PASS: TestAccAlpha (0.01s)"; ev pass TestAccAlpha; passed TestAccBeta ;;
      *) passed TestAccAlpha; passed TestAccBeta ;;
    esac
    ev output "" "PASS"
    ev output "" "ok  \\tfixture/test/acceptance\\t0.020s"
    [ "$mode" = missing-ok ] || printf '{"Action":"pass","Package":"%s","Elapsed":0.02}\n' "$pkg"
    exit 0 ;;
  *" ./..."*)
    printf '=== RUN   TestMainSuite\n--- PASS: TestMainSuite (0.01s)\nPASS\nok  \tfixture/internal/other\t0.020s\n'
    exit 0 ;;
esac
echo "unexpected invocation: $*" >&2
exit 2
`

type outerProcIdentity struct {
	pidNS string
	mntNS string
	dev   string
}

func readOuterProcIdentity(t *testing.T) outerProcIdentity {
	t.Helper()
	pidNS, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		t.Fatalf("read outer PID namespace: %v", err)
	}
	mntNS, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		t.Fatalf("read outer mount namespace: %v", err)
	}
	devOut, err := exec.Command("stat", "-c", "%d", "/proc").Output()
	if err != nil {
		t.Fatalf("stat outer /proc device: %v", err)
	}
	dev := strings.TrimSpace(string(devOut))
	if dev == "" {
		t.Fatal("empty outer /proc device")
	}
	return outerProcIdentity{pidNS: pidNS, mntNS: mntNS, dev: dev}
}

func privateProcProbeScript(outer outerProcIdentity) string {
	return fmt.Sprintf(
		`[ "$$" = 1 ] && pidns=$(readlink /proc/self/ns/pid 2>/dev/null) && mntns=$(readlink /proc/self/ns/mnt 2>/dev/null) && dev=$(stat -c %%d /proc 2>/dev/null) && [ -n "$pidns" ] && [ -n "$mntns" ] && [ -n "$dev" ] && [ "$pidns" != %q ] && [ "$mntns" != %q ] && [ "$dev" != %q ] && proc1=$(readlink /proc/1/ns/pid 2>/dev/null) && [ "$proc1" = "$pidns" ]`,
		outer.pidNS, outer.mntNS, outer.dev,
	)
}

func privateProcRunnerScript(outer outerProcIdentity) string {
	return fmt.Sprintf(`
set -u
check_priv_proc() {
  when="$1"
  inner_pid=$(readlink /proc/self/ns/pid 2>/dev/null || echo unreadable)
  inner_mnt=$(readlink /proc/self/ns/mnt 2>/dev/null || echo unreadable)
  inner_dev=$(stat -c %%d /proc 2>/dev/null || echo unreadable)
  if [ "$$" != 1 ] || [ "$inner_pid" = %q ] || [ "$inner_pid" = unreadable ] || [ "$inner_mnt" = %q ] || [ "$inner_mnt" = unreadable ] || [ "$inner_dev" = %q ] || [ "$inner_dev" = unreadable ]; then
    echo "PROC_LEAK phase=self when=$when self=$$ inner_pid=$inner_pid outer_pid=%s inner_mnt=$inner_mnt outer_mnt=%s inner_dev=$inner_dev outer_dev=%s" >&2
    exit 91
  fi
  proc1_ns=$(readlink /proc/1/ns/pid 2>/dev/null || echo unreadable)
  if [ "$proc1_ns" != "$inner_pid" ]; then
    echo "PROC_LEAK phase=proc1 when=$when self=$$ proc1_ns=$proc1_ns inner_pid=$inner_pid" >&2
    exit 91
  fi
  set -- /proc/[0-9]*
  cnt=$#
  if [ "$cnt" -ne 1 ] || [ "$1" != /proc/1 ]; then
    echo "PROC_LEAK phase=enum when=$when self=$$ inner_pid=$inner_pid visible_procs=$cnt first=$1" >&2
    exit 91
  fi
  echo "PROC_ISOLATED when=$when self=$$ proc1_ns=$proc1_ns inner_pid=$inner_pid inner_mnt=$inner_mnt inner_dev=$inner_dev visible_procs=$cnt"
}
check_priv_proc pre
rc=0
"$@" || rc=$?
check_priv_proc post
exit "$rc"
`, outer.pidNS, outer.mntNS, outer.dev, outer.pidNS, outer.mntNS, outer.dev)
}

func isolatedPIDArgs(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS != "linux" {
		return nil
	}
	outer := readOuterProcIdentity(t)
	probeScript := privateProcProbeScript(outer)
	probe := func(args ...string) bool {
		cmd := exec.Command("unshare", append(args, "sh", "-c", probeScript)...)
		return cmd.Run() == nil
	}
	if probe("--pid", "--fork", "--mount-proc", "--kill-child") {
		return []string{"--pid", "--fork", "--mount-proc", "--kill-child"}
	}
	if os.Geteuid() == 0 {
		t.Fatal("root host could not establish private PID+mount namespace via unshare --pid --fork --mount-proc --kill-child")
	}
	if probe("--user", "--map-root-user", "--pid", "--fork", "--mount-proc", "--kill-child") {
		return []string{"--user", "--map-root-user", "--pid", "--fork", "--mount-proc", "--kill-child"}
	}
	t.Skip("kernel restricts unprivileged PID/mount namespace; refusing to run run_race_scope.sh with host /proc visibility")
	return nil
}

func runIsolatedRunner(t *testing.T, prefix []string, root string, extraEnv []string, scope string, timeout time.Duration) (string, error) {
	t.Helper()
	return runIsolatedRunnerIn(t, prefix, root, root, extraEnv, scope, timeout)
}

func runIsolatedRunnerIn(t *testing.T, prefix []string, root, dir string, extraEnv []string, scope string, timeout time.Duration) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	runner := "test/run_race_scope.sh"
	if dir != root {
		runner = filepath.Join(root, "test", "run_race_scope.sh")
	}
	var cmd *exec.Cmd
	if len(prefix) > 0 {
		outer := readOuterProcIdentity(t)
		inner := privateProcRunnerScript(outer)
		args := append(append([]string(nil), prefix...), "sh", "-c", inner, "_", "bash", runner, scope)
		cmd = exec.CommandContext(ctx, "unshare", args...)
	} else {
		cmd = exec.CommandContext(ctx, "bash", runner, scope)
	}
	cmd.Dir = dir
	var hasPath bool
	for _, kv := range extraEnv {
		if strings.HasPrefix(kv, "PATH=") {
			hasPath = true
			break
		}
	}
	baseEnv := make([]string, 0, len(os.Environ())+len(extraEnv))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AII_TEST_RETAIN_DIR=") ||
			strings.HasPrefix(kv, "AII_TEST_SHARDS=") ||
			strings.HasPrefix(kv, "AII_TEST_FULL_RACE=") ||
			strings.HasPrefix(kv, "AII_TEST_BROWSERS=") ||
			(hasPath && strings.HasPrefix(kv, "PATH=")) {
			continue
		}
		baseEnv = append(baseEnv, kv)
	}
	cmd.Env = append(baseEnv, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runAcceptanceFixtureWithEnv(t *testing.T, prefix []string, scope, mode string, expectElsewhere bool, extraEnv ...string) (string, error) {
	t.Helper()
	return runAcceptanceFixtureIn(t, prefix, scope, mode, expectElsewhere, nil, extraEnv...)
}

func runAcceptanceFixtureIn(t *testing.T, prefix []string, scope, mode string, expectElsewhere bool, setup func(root string) string, extraEnv ...string) (string, error) {
	t.Helper()
	runner, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	root, state := t.TempDir(), t.TempDir()
	write(t, root, "test/run_race_scope.sh", string(runner))
	if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(root, "test", "acceptance"), 0o755); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(state, "go")
	if err := os.WriteFile(driver, []byte(acceptanceScopeDriver), 0o700); err != nil {
		t.Fatal(err)
	}
	wantBrowsers := "0"
	if expectElsewhere {
		wantBrowsers = "1"
	}
	env := append([]string{
		"AII_GO=" + driver,
		"TMPDIR=" + state,
		"AII_ACC_FIXTURE_MODE=" + mode,
		"AII_ACC_EXPECT_BROWSERS_ELSEWHERE=" + wantBrowsers,
	}, extraEnv...)
	dir := root
	if setup != nil {
		dir = setup(root)
	}
	return runIsolatedRunnerIn(t, prefix, root, dir, env, scope, 30*time.Second)
}

func assertProcIsolated(t *testing.T, out string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return
	}
	if strings.Contains(out, "PROC_LEAK") {
		t.Fatalf("runner saw non-private /proc:\n%s", out)
	}
	if !strings.Contains(out, "PROC_ISOLATED when=pre ") || !strings.Contains(out, "PROC_ISOLATED when=post ") {
		t.Fatalf("missing pre/post private-/proc evidence:\n%s", out)
	}
}

func TestGateVetIncludesAcceptanceTag(t *testing.T) {
	gate, err := os.ReadFile("gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gate), `"$GO" vet -tags acceptance ./test/acceptance`) {
		t.Errorf("test/gate.sh does not vet ./test/acceptance under -tags acceptance")
	}
}

func TestRunRaceScopeAcceptanceRequiresTagAndExactExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the runner is a POSIX shell script")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}

	prefix := isolatedPIDArgs(t)

	const accPass = "race scope acceptance: PASS (one exact-once shard of fixture/test/acceptance under -tags acceptance; every test passed and none skipped, by its go test -json events)"
	const refPass = "race scope reference-acceptance: PASS (one exact-once shard of fixture/test/acceptance under -tags acceptance; every test passed and none skipped, by its go test -json events)"

	sameBuild := func(t *testing.T, record string, full bool) {
		t.Helper()
		raw, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		var list, imp, run string
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			switch {
			case strings.Contains(line, " -list ") && strings.Contains(line, "./test/acceptance"):
				list = line
			case strings.Contains(line, " list ") && strings.Contains(line, " -f "):
				imp = line
			case strings.Contains(line, " -json ") && strings.Contains(line, "./test/acceptance"):
				run = line
			}
		}
		flags := func(line, after, before string) string {
			_, rest, ok := strings.Cut(line, after)
			if !ok {
				return "<missing " + after + ">"
			}
			got, _, _ := strings.Cut(rest, before)
			return strings.TrimSpace(got)
		}
		lf, rf, ifl := flags(list, " test ", " -tags "), flags(run, " -json ", " -count="), flags(imp, " list ", " -tags ")
		if lf != rf || lf != ifl {
			t.Fatalf("the acceptance pass was not one build: discovery %q, run %q, import path %q\n%s", lf, rf, ifl, raw)
		}
		if full != (lf == "-race") || (!full && !strings.Contains(lf, "-gcflags=")) {
			t.Fatalf("the acceptance build %q is not the %s build", lf, map[bool]string{true: "reference's full race", false: "scope's race with its exclusions"}[full])
		}
		if !strings.HasPrefix(list, "browsers=elsewhere ") || !strings.HasPrefix(run, "browsers=elsewhere ") {
			t.Fatalf("the finder was not refused in discovery and run:\n%s", raw)
		}
		if !strings.Contains(run, " -run ^(TestAccAlpha|TestAccBeta)$ ") {
			t.Fatalf("the run did not name exactly the discovered tests: %q", run)
		}
	}
	t.Run("pass", func(t *testing.T) {
		record := filepath.Join(t.TempDir(), "calls")
		out, err := runAcceptanceFixtureWithEnv(t, prefix, "acceptance", "pass", true, "AII_ACC_RECORD="+record)
		assertProcIsolated(t, out)
		if err != nil {
			t.Fatalf("acceptance scope failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, accPass) {
			t.Errorf("missing acceptance pass summary:\n%s", out)
		}
		sameBuild(t, record, false)
	})

	refusals := []struct {
		name, mode, wantErr string
		noRun               bool
	}{
		{"refuses-empty-discovery", "empty-discovery", "invalid shard plan for ./test/acceptance", true},
		{"refuses-failed-discovery", "discovery-fail", "could not discover tests for ./test/acceptance: its listing exited 1", true},
		{"refuses-unresolved-import-path", "import-fail", "the acceptance package's import path could not be read", true},
		{"refuses-another-packages-import-path", "import-other", "the acceptance package's import path could not be read", true},
		{"refuses-omitted-execution", "omit-second", "executed top-level tests differ from assigned tests", false},
		{"refuses-skipped-test", "skip-second", "a test skipped in a scope that allows none", false},
		{"refuses-skipped-subtest", "skip-subtest", "a test skipped in a scope that allows none", false},
		{"refuses-missing-package-terminal", "missing-ok", "the log does not end its package with a pass", false},
		{"refuses-failed-run", "run-fail", "go test exited nonzero", false},
		{"refuses-a-line-that-is-not-an-event", "not-json", "its log is not go test -json output of its package", false},
		{"refuses-another-packages-events", "other-package-events", "its log is not go test -json output of its package", false},
	}
	for _, lane := range []struct {
		scope, prefix, pass string
		elsewhere, full     bool
	}{
		{"acceptance", "", accPass, true, false},
		{"reference", "reference-", refPass, false, true},
	} {
		if lane.scope == "reference" {
			t.Run("reference-pass", func(t *testing.T) {
				record := filepath.Join(t.TempDir(), "calls")
				out, err := runAcceptanceFixtureWithEnv(t, prefix, "reference", "pass", false, "AII_ACC_RECORD="+record)
				assertProcIsolated(t, out)
				if err != nil {
					t.Fatalf("reference scope failed: %v\n%s", err, out)
				}
				if !strings.Contains(out, refPass) || !strings.Contains(out, "TestAccAlpha") || !strings.Contains(out, "TestAccBeta") {
					t.Errorf("reference output omitted its acceptance pass:\n%s", out)
				}

				sameBuild(t, record, true)
			})
		}
		for _, tc := range refusals {
			t.Run(lane.prefix+tc.name, func(t *testing.T) {
				record := filepath.Join(t.TempDir(), "calls")
				out, err := runAcceptanceFixtureWithEnv(t, prefix, lane.scope, tc.mode, lane.elsewhere, "AII_ACC_RECORD="+record)
				assertProcIsolated(t, out)
				if err == nil {
					t.Fatalf("case %s exited 0 unexpectedly:\n%s", tc.name, out)
				}
				if !strings.Contains(out, tc.wantErr) || strings.Contains(out, lane.pass) {
					t.Errorf("case %s missing expected reason %q, or passed:\n%s", tc.name, tc.wantErr, out)
				}
				if tc.noRun {

					raw, err := os.ReadFile(record)
					if err != nil || !strings.Contains(string(raw), " -list ") {
						t.Fatalf("case %s: no call record shows the discovery (%v):\n%s", tc.name, err, raw)
					}
					if strings.Contains(string(raw), " -json ") {
						t.Errorf("case %s started the acceptance shard:\n%s", tc.name, raw)
					}
				}
			})
		}
	}

	t.Run("refuses-the-acceptance-tag-in-ambient-go-flags", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "go-env")
		if err := os.WriteFile(envFile, []byte("GOFLAGS=-mod=readonly -tags=other,acceptance\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		refuse := func(t *testing.T, scope, want string, env ...string) {
			t.Helper()
			record := filepath.Join(t.TempDir(), "calls")
			out, err := runAcceptanceFixtureWithEnv(t, prefix, scope, "pass", scope != "reference", append(env, "AII_ACC_RECORD="+record)...)
			if err == nil || !strings.Contains(out, want) {
				t.Fatalf("%s with %v: %v, want a refusal saying %q:\n%s", scope, env, err, want, out)
			}
			if strings.Contains(out, "-tags=") {
				t.Fatalf("%s with %v: the refusal printed the flags:\n%s", scope, env, out)
			}
			if raw, _ := os.ReadFile(record); len(raw) != 0 {
				t.Fatalf("%s with %v called the toolchain before refusing:\n%s", scope, env, raw)
			}
		}
		pass := func(t *testing.T, env ...string) {
			t.Helper()
			record := filepath.Join(t.TempDir(), "calls")
			out, err := runAcceptanceFixtureWithEnv(t, prefix, "acceptance", "pass", true, append(env, "AII_ACC_RECORD="+record)...)
			if err != nil || !strings.Contains(out, accPass) {
				t.Fatalf("acceptance with %v, which sets no acceptance tag: %v\n%s", env, err, out)
			}
		}
		const inEnv = "GOFLAGS in the environment sets the acceptance tag"
		for _, scope := range []string{"acceptance", "reference", "parallel"} {
			refuse(t, scope, inEnv, "GOFLAGS=-mod=readonly -tags=acceptance")
			refuse(t, scope, "GOFLAGS in the go env file "+envFile+" sets the acceptance tag", "GOFLAGS=", "GOENV="+envFile)
		}

		refuse(t, "acceptance", inEnv, "GOFLAGS=-tags=acceptance", "AII_SCOPEDECIDE=")

		for _, flags := range []string{`-tags='acceptance'`, `"-tags=other acceptance"`, `'-tags=acceptance other'`, `--tags=x,acceptance`,
			"-mod=readonly\n-tags=acceptance", "-mod=readonly\r\n-tags=other,acceptance", "-mod=readonly\t-tags=acceptance",
			"-tags=other -tags=acceptance", "-tags=,acceptance,"} {
			refuse(t, "acceptance", inEnv, "GOFLAGS="+flags)
		}
		refuse(t, "acceptance", "GOFLAGS in the environment has an unterminated quote", "GOFLAGS='-tags=acceptance")

		for _, flags := range []string{"-mod=readonly -tags=other", `"-tags=other more"`, `-tags=other '-ldflags=-X main.v=acceptance'`,
			"-tags=acceptance -tags=other", `-tags="acceptance"`} {
			pass(t, "GOFLAGS="+flags)
		}
		pass(t, "GOFLAGS=-mod=readonly", "GOENV="+envFile)

		record := filepath.Join(t.TempDir(), "calls")
		outside := t.TempDir()
		out, err := runAcceptanceFixtureIn(t, prefix, "acceptance", "pass", true, func(root string) string {
			if err := os.WriteFile(filepath.Join(root, "go-env"), []byte("GOFLAGS=-tags=acceptance\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return outside
		}, "GOFLAGS=", "GOENV=go-env", "AII_ACC_RECORD="+record)
		if err == nil || !strings.Contains(out, "GOFLAGS in the go env file ") || !strings.Contains(out, "/go-env sets the acceptance tag") {
			t.Fatalf("a relative GOENV from a caller outside the repository: %v, want the refusal of the root's file:\n%s", err, out)
		}

		for _, c := range []struct {
			body    string
			refused bool
		}{
			{"GOFLAGS=-tags=acceptance\nGOFLAGS=-tags=other\n", false},
			{"GOFLAGS=-tags=other\nGOFLAGS=-tags=acceptance\n", true},
		} {
			file := filepath.Join(t.TempDir(), "go-env")
			if err := os.WriteFile(file, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.refused {
				refuse(t, "acceptance", "GOFLAGS in the go env file "+file+" sets the acceptance tag", "GOFLAGS=", "GOENV="+file)
			} else {
				pass(t, "GOFLAGS=", "GOENV="+file)
			}
		}

		refuse(t, "acceptance", inEnv, "GOFLAGS=\"-tags=other\n,acceptance\"")
		cleared := filepath.Join(t.TempDir(), "go-env")
		if err := os.WriteFile(cleared, []byte("GOFLAGS=-tags=acceptance\nGOFLAGS=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pass(t, "GOFLAGS=", "GOENV="+cleared)

		record = filepath.Join(t.TempDir(), "calls")
		out, err = runAcceptanceFixtureIn(t, prefix, "acceptance", "pass", true, func(root string) string {
			if err := os.WriteFile(filepath.Join(root, "acceptance"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return root
		}, "GOFLAGS=-tags=x,*", "AII_ACC_RECORD="+record)
		if err != nil || !strings.Contains(out, accPass) {
			t.Fatalf("-tags=x,* with a file named acceptance beside it: %v, want a pass:\n%s", err, out)
		}
	})
	t.Run("parallel-runs-and-enforces-acceptance", func(t *testing.T) {
		runParallel := func(driverBody string) (string, error) {
			runner, err := os.ReadFile("run_race_scope.sh")
			if err != nil {
				t.Fatal(err)
			}
			root, state, records := t.TempDir(), t.TempDir(), t.TempDir()
			write(t, root, "test/run_race_scope.sh", string(runner))
			if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, "test", "acceptance"), 0o755); err != nil {
				t.Fatal(err)
			}
			driver := filepath.Join(state, "go")
			if err := os.WriteFile(driver, []byte(driverBody), 0o700); err != nil {
				t.Fatal(err)
			}
			env := []string{"AII_GO=" + driver, "AII_TEST_SHARDS=1", "AII_DRIVER_DIR=" + records, "TMPDIR=" + state}
			return runIsolatedRunner(t, prefix, root, env, "parallel", 60*time.Second)
		}
		out, err := runParallel(browserDriver)
		assertProcIsolated(t, out)
		if err != nil {
			t.Fatalf("parallel scope failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "=== SCOPE acceptance (ok)") || !strings.Contains(out, "race scope acceptance: PASS (one exact-once shard of fixture/test/acceptance under -tags acceptance") {
			t.Errorf("parallel scope did not run acceptance:\n%s", out)
		}
		broken := strings.Replace(browserDriver, "names=TestAcceptance", "echo FAIL_ACCEPTANCE; exit 1", 1)
		if broken == browserDriver {
			t.Fatal("could not plant failing acceptance driver")
		}
		out, err = runParallel(broken)
		assertProcIsolated(t, out)
		if err == nil {
			t.Fatalf("parallel scope exited 0 despite acceptance failure:\n%s", out)
		}
	})
	if len(prefix) > 0 {
		t.Run("refuses-unchanged-proc-device-before-pid-lookup", func(t *testing.T) {
			realReadlink, err := exec.LookPath("readlink")
			if err != nil {
				t.Fatalf("look up readlink: %v", err)
			}
			outer := readOuterProcIdentity(t)
			dir := t.TempDir()
			binDir := filepath.Join(dir, "bin")
			if err := os.MkdirAll(binDir, 0o700); err != nil {
				t.Fatal(err)
			}
			callsFile := filepath.Join(dir, "readlink.calls")
			childMarker := filepath.Join(dir, "child.ran")
			readlinkSpy := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nexec %q \"$@\"\n", callsFile, realReadlink)
			if err := os.WriteFile(filepath.Join(binDir, "readlink"), []byte(readlinkSpy), 0o700); err != nil {
				t.Fatal(err)
			}

			statSpy := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' %q\n", outer.dev)
			if err := os.WriteFile(filepath.Join(binDir, "stat"), []byte(statSpy), 0o700); err != nil {
				t.Fatal(err)
			}
			childScript := filepath.Join(dir, "child.sh")
			if err := os.WriteFile(childScript, []byte(fmt.Sprintf("#!/bin/sh\n: > %q\n", childMarker)), 0o700); err != nil {
				t.Fatal(err)
			}
			env := append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			assertNoNumericProcLookup := func(label string) {
				t.Helper()
				raw, err := os.ReadFile(callsFile)
				if err != nil {
					t.Fatalf("%s: readlink calls log missing: %v", label, err)
				}
				lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
				var sawSelfPID, sawSelfMnt bool
				for _, ln := range lines {
					if ln == "/proc/self/ns/pid" {
						sawSelfPID = true
					}
					if ln == "/proc/self/ns/mnt" {
						sawSelfMnt = true
					}
					if strings.HasPrefix(ln, "/proc/") && len(ln) > len("/proc/") && ln[len("/proc/")] >= '0' && ln[len("/proc/")] <= '9' {
						t.Errorf("%s: numeric /proc lookup %q occurred despite unchanged /proc device; calls:\n%s", label, ln, raw)
					}
				}
				if !sawSelfPID || !sawSelfMnt {
					t.Errorf("%s: expected self pid/mnt ns checks before refusal; calls:\n%s", label, raw)
				}
			}

			probeArgs := append(append([]string(nil), prefix...), "sh", "-c", privateProcProbeScript(outer))
			probeCmd := exec.Command("unshare", probeArgs...)
			probeCmd.Env = env
			if out, err := probeCmd.CombinedOutput(); err == nil {
				t.Fatalf("probe succeeded despite unchanged /proc device:\n%s", out)
			}
			assertNoNumericProcLookup("probe")

			if err := os.Remove(callsFile); err != nil {
				t.Fatal(err)
			}
			runnerArgs := append(append([]string(nil), prefix...), "sh", "-c", privateProcRunnerScript(outer), "_", childScript)
			runnerCmd := exec.Command("unshare", runnerArgs...)
			runnerCmd.Env = env
			out, err := runnerCmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 91 {
				t.Fatalf("runner error = %v (want exit 91):\n%s", err, out)
			}
			if !strings.Contains(string(out), "PROC_LEAK phase=self when=pre ") {
				t.Errorf("runner missing phase=self refusal marker:\n%s", out)
			}
			if _, statErr := os.Stat(childMarker); !os.IsNotExist(statErr) {
				t.Fatalf("child command launched despite unchanged /proc device (stat err=%v)", statErr)
			}
			assertNoNumericProcLookup("runner")
		})
	}
}
