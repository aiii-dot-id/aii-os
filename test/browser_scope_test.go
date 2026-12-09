package test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// browserDriver stands in for the toolchain in a copy of the runner with a
// browserscope beside it. Its packages: internal/app, whose TestPage and
// TestJourney reach the finder and TestPlain does not; internal/browsertest,
// the finder's own, which nobody shards; internal/other, in rest; every
// other sharded package, one plain test; and test/acceptance, behind the
// acceptance tag, whose one TestAcceptance is listed only under the tag, its
// import path answered by go list -f, and its run's go test -json events
// printed. Every test run is recorded with
// whether the finder was allowed (AII_TEST_BROWSERS), -parallel, its
// package and its tests. A run outside the browser scope holds a file for
// the second it takes; a browser-scope run looks for such a file ten times
// in its own second, and records an overlap when it finds one.
const browserDriver = `#!/bin/sh
case "$1" in
  version) echo 'go version browser-fixture'; exit 0 ;;
  list)
    for a in "$@"; do last=$a; done
    case " $* " in *" -f "*) echo "fixture/${last#./}"; exit 0 ;; esac
    if [ "$2" = ./... ]; then
      printf 'fixture/internal/app\nfixture/internal/browsertest\nfixture/internal/other\n'
    else
      echo "fixture/${2#./}"
    fi
    exit 0 ;;
  run)
    out=; mode=; pkg=; target=; run=
    while [ $# -gt 0 ]; do
      case "$1" in
        ./test/genesiscache) target=genesiscache ;;
        -verify-offline) mode=verify-offline ;;
        -run) run=$2; shift ;;
        -out) out=$2; shift ;;
        -packages) mode=packages ;;
        -list) mode=list; shift ;;
        ./internal/*) pkg=$1 ;;
      esac
      shift
    done
    if [ "$target" = genesiscache ]; then
      if [ "$mode" = verify-offline ]; then
        [ "${AII_BROWSER_NETNS_ACTIVE:-}" = 1 ] && [ -s "${AII_GENESIS_CACHE:-}" ] || exit 1
        exit 0
      fi
      umask 077
      mkdir -p "$(dirname "$out")"
      printf '{"ring0":"fixture"}\n' > "$out"
      chmod 0600 "$out"
      echo "$out"
      exit 0
    fi
    # browserscope's answers close with the line of [r1.2]: "# end RUN
    # PACKAGE ROLE N SHA256", the digest of the bytes above it.
    closing() {
      n=$(grep -c . "$out")
      sum=$( (sha256sum < "$out" 2>/dev/null || shasum -a 256 < "$out") | cut -d' ' -f1)
      printf '# end %s %s %s %s %s\n' "$run" "$1" "$2" "$n" "$sum" >> "$out"
    }
    [ -n "$run" ] || { echo "browserscope stand-in: no -run" >&2; exit 1; }
    if [ "$mode" = packages ]; then
      printf 'fixture/internal/app internal/app\nfixture/internal/browsertest internal/browsertest\n' > "$out"
      closing - finder
    elif [ "$pkg" = ./internal/app ]; then
      printf 'TestJourney\nTestPage\n' > "$out"
      closing ./internal/app browser
    else
      : > "$out"
      closing "$pkg" browser
    fi
    # And its last line, as browserscope's (C4): the answer and its digest.
    sum=$( (sha256sum < "$out" 2>/dev/null || shasum -a 256 < "$out") | cut -d' ' -f1)
    printf '%s %s\n' "$out" "$sum"
    exit 0 ;;
esac
pkgs=; names=; parallel=default; listing=; tags=; json=
prev=
for arg in "$@"; do
  case "$prev" in
    -parallel) parallel=$arg ;;
    -tags) tags=$arg ;;
  esac
  case "$arg" in
    -list) listing=1 ;;
    -json) json=1 ;;
    ./internal/*|./test/*|fixture/*) pkgs="$pkgs ${arg#./}" ;;
    '^('*')$') names=${arg#??}; names=${names%??} ;;
  esac
  prev=$arg
done
if [ -n "$listing" ]; then
  case "$pkgs" in
    *internal/app) printf 'TestJourney\nTestPage\nTestPlain\n' ;;
    *internal/browsertest) printf 'TestAllows\nTestFinds\n' ;;
    *test/acceptance) [ "$tags" = acceptance ] && echo TestAcceptance ;;
    *) echo TestOne ;;
  esac
  echo "ok  fixture 0s"
  exit 0
fi
if [ -n "$json" ]; then
  case "$pkgs" in
    *test/acceptance) ;;
    *) echo "go test -json of $pkgs: not a package this fixture runs that way" >&2; exit 2 ;;
  esac
  [ "$tags" = acceptance ] || { echo "the acceptance run lacks -tags acceptance" >&2; exit 2; }
  names=TestAcceptance
  e() { printf '{"Action":"%s","Package":"fixture/test/acceptance"%s}\n' "$1" "$2"; }
  e start ""
  e run ",\"Test\":\"$names\""
  e output ",\"Test\":\"$names\",\"Output\":\"=== RUN   $names\\n\""
  e output ",\"Test\":\"$names\",\"Output\":\"--- PASS: $names (0.30s)\\n\""
  e pass ",\"Test\":\"$names\""
  e output ",\"Output\":\"ok  \\tfixture/test/acceptance\\t0.300s\\n\""
  e pass ",\"Elapsed\":0.3"
  echo "run browsers=${AII_TEST_BROWSERS-allowed} parallel=$parallel pkgs=$(echo $pkgs | tr ' ' ,) tests=$names" >> "$AII_DRIVER_DIR/runs"
  exit 0
fi
if [ "${AII_TEST_BROWSERS-allowed}" = allowed ]; then
  i=0
  while [ $i -lt 10 ]; do
    for f in "$AII_DRIVER_DIR"/running.*; do
      [ -e "$f" ] && echo "$pkgs began while $(cat "$f") ran" >> "$AII_DRIVER_DIR/overlaps"
    done
    sleep 0.1; i=$((i + 1))
  done
else
  echo "$pkgs" > "$AII_DRIVER_DIR/running.$$"
  sleep 1
  rm -f "$AII_DRIVER_DIR/running.$$"
fi
for name in $(printf '%s' "$names" | tr '|' ' '); do
  printf '=== RUN   %s\n--- PASS: %s (0.30s)\n' "$name" "$name"
done
printf 'PASS\n'
for p in $pkgs; do printf 'ok  \tfixture/%s\t0.300s\n' "${p#fixture/}"; done
echo "run browsers=${AII_TEST_BROWSERS-allowed} parallel=$parallel pkgs=$(echo $pkgs | tr ' ' ,) tests=$(printf '%s' "$names" | tr '|' ,)" >> "$AII_DRIVER_DIR/runs"
`

type driverRun struct{ browsers, parallel, pkgs, tests string }

func driverRuns(t *testing.T, dir string) ([]driverRun, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	overlaps, _ := os.ReadFile(filepath.Join(dir, "overlaps"))
	var runs []driverRun
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r driverRun
		for _, f := range strings.Fields(line)[1:] {
			k, v, _ := strings.Cut(f, "=")
			switch k {
			case "browsers":
				r.browsers = v
			case "parallel":
				r.parallel = v
			case "pkgs":
				r.pkgs = v
			case "tests":
				r.tests = v
			}
		}
		runs = append(runs, r)
	}
	return runs, string(overlaps)
}

// browserFixture is the real runner, its text and a run of a script over
// the stand-in toolchain browserDriver, scope all, one shard a package; extra
// is added to the run's environment.
func browserFixture(t *testing.T) ([]byte, func(t *testing.T, script string, extra ...string) (string, []driverRun, string, error)) {
	t.Helper()
	runner, err := os.ReadFile("run_race_scope.sh")
	if err != nil {
		t.Fatal(err)
	}
	netnsWrapper, err := os.ReadFile("browsernetns.sh")
	if err != nil {
		t.Fatal(err)
	}
	netnsMode := "off"
	if runtime.GOOS == "linux" {
		if exec.Command("unshare", "--net", "true").Run() == nil || exec.Command("unshare", "--user", "--map-root-user", "--net", "true").Run() == nil {
			netnsMode = "require"
		}
	}
	return runner, func(t *testing.T, script string, extra ...string) (string, []driverRun, string, error) {
		root, state := t.TempDir(), t.TempDir()
		write(t, root, "test/run_race_scope.sh", script)
		copySpaceTools(t, root)
		write(t, root, "test/browsernetns.sh", string(netnsWrapper))
		if err := os.Chmod(filepath.Join(root, "test", "run_race_scope.sh"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(root, "test", "browsernetns.sh"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "test", "browserscope"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "test", "genesiscache"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "test", "acceptance"), 0o755); err != nil {
			t.Fatal(err)
		}
		driver := filepath.Join(state, "go")
		if err := os.WriteFile(driver, []byte(browserDriver), 0o700); err != nil {
			t.Fatal(err)
		}
		records := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", "test/run_race_scope.sh", "all")
		cmd.Dir = root
		cmd.Env = append(append(os.Environ(), "AII_GO="+driver, "AII_TEST_SHARDS=1", "AII_DRIVER_DIR="+records, "TMPDIR="+state, "AII_BROWSER_NETNS="+netnsMode), extra...)
		out, err := cmd.CombinedOutput()
		runs, overlaps := driverRuns(t, records)
		return string(out), runs, overlaps, err
	}

}

// THE TESTS THAT DRIVE A BROWSER RUN IN THEIR OWN SCOPE, ONCE, AFTER EVERY
// OTHER SCOPE HAS ENDED, AND NOWHERE ELSE IS THE FINDER ALLOWED. The real
// runner over a stand-in toolchain: internal/app's two tests that reach the
// finder leave its scope, which runs its third with the finder refused;
// rest runs its package with the finder refused and leaves the finder's own
// package, which nobody shards, whole to the browser scope; the browser
// scope runs those, the finder allowed, one test at a time in each package,
// and begins only when every other scope has ended. A runner that starts
// the browser scope beside the others is caught here: the control below
// runs one, and must see the overlap.
func TestTheBrowserScopeTakesWhatReachesTheFinderAndRunsItLast(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the runner is a POSIX shell script")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	runner, run := browserFixture(t)
	out, runs, overlaps, err := run(t, string(runner))
	if err != nil {
		t.Fatalf("the runner failed over the fixture: %v\n%s", err, out)
	}
	var browser, others []driverRun
	ran := map[string]int{}
	for _, r := range runs {
		for _, name := range strings.Split(r.tests, ",") {
			if name != "" {
				ran[r.pkgs+" "+name]++
			}
		}
		if r.browsers == "allowed" {
			browser = append(browser, r)
		} else {
			others = append(others, r)
			if r.browsers != "elsewhere" {
				t.Errorf("a run outside the browser scope had AII_TEST_BROWSERS=%q: %+v", r.browsers, r)
			}
		}
	}
	// Each test once, in the scope that is its own.
	for key, n := range ran {
		if n != 1 {
			t.Errorf("%s ran %d times", key, n)
		}
	}
	for _, want := range []string{"internal/app TestPlain", "internal/app TestPage", "internal/app TestJourney", "internal/browsertest TestFinds", "internal/browsertest TestAllows", "test/acceptance TestAcceptance"} {
		if ran[want] != 1 {
			t.Errorf("%s did not run once: %v", want, ran)
		}
	}
	var browserTests []string
	for _, r := range browser {
		if r.parallel != "1" {
			t.Errorf("the browser scope ran %s at -parallel %s, not one test at a time", r.pkgs, r.parallel)
		}
		browserTests = append(browserTests, r.pkgs+":"+r.tests)
	}
	sort.Strings(browserTests)
	if want := []string{"internal/app:TestJourney,TestPage", "internal/browsertest:TestAllows,TestFinds"}; strings.Join(browserTests, " ") != strings.Join(want, " ") {
		t.Errorf("the browser scope ran %v, want %v", browserTests, want)
	}
	for _, r := range others {
		if strings.Contains(r.pkgs, "browsertest") {
			t.Errorf("the finder's own package ran outside the browser scope: %+v", r)
		}
	}
	// After every other scope, not beside it.
	if overlaps != "" {
		t.Errorf("the browser scope ran beside another scope:\n%s", overlaps)
	}
	for _, want := range []string{
		"race scope app: PASS (1 exact-once shards; 2 tests that drive a browser are the browser scope's)",
		"race scope acceptance: PASS (one exact-once shard of fixture/test/acceptance under -tags acceptance",
		"race scope browser: PASS (4 tests in 2 packages, 2 processes, one test at a time in each)",
		"race scope all: PASS",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the runner did not say %q:\n%s", want, out)
		}
	}

	// The control: the same runner with the browser scope started beside
	// the others. The check above must see it.
	mutant := strings.Replace(string(runner), "\trun_scopes browser || return 1\n", "", 1)
	mutant = strings.Replace(mutant, "\tif ! run_scopes $sharded_scope_list rest acceptance; then", "\tif ! run_scopes $sharded_scope_list rest acceptance browser; then", 1)
	if mutant == string(runner) || !strings.Contains(mutant, "rest acceptance browser; then") {
		t.Fatal("the control could not be made: run_all no longer has the lines it changes")
	}
	if _, _, overlaps, err := run(t, mutant); err != nil || overlaps == "" {
		t.Errorf("a runner that starts the browser scope beside the others was not seen to (%v): the order check above proves nothing", err)
	}
}

// EACH SCOPE IS HELD TO ITS SEALED LIST, AND REPORTS THE LOGS IT CHECKED.
// The browser fixture again, the runner given a runtime folder of its own,
// so that the browser scope runs on a host whose /run/user it cannot use.
//
// A shard's list rewritten after the plan
// was checked, with its expression, so that the shard and its own check
// agree, fails the scope: the names run across a package's shards are held
// to its sealed list (scopedecide shards). In the browser scope internal/app
// loses TestJourney; in its sharded scope TestPlain gives way to another
// name. Each runner with that whole-package check taken out (a seam of
// scopedecide's test build) passes, so the check is what catches it.
//
// The skip report and the engine count read
// the logs the package checks read, sealed once, one for each shard started
// (seal -distinct -count), all judged by scopedecide shards from the job
// file. That file, changed after its shards ran so that a shard's row is
// lost, or another row stands in its place, is refused before the engine
// line is printed; and
// the PASS line's totals are the checks' own.
func TestEachScopeIsHeldToItsSealedListAndReportsTheLogsItChecked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the runner is a POSIX shell script")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	runner, run := browserFixture(t)
	runtimeDir := t.TempDir()
	if err := os.Chmod(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	own := "XDG_RUNTIME_DIR=" + runtimeDir
	if out, _, _, err := run(t, string(runner), own); err != nil || !strings.Contains(out, "race scope browser: engine subtests passed") {
		t.Fatalf("the runner over the fixture, with a runtime folder of its own: %v\n%s", err, out)
	}
	// The same run below a temporary parent whose name holds a space, the
	// sharded and the browser scopes both passing.
	spaced := filepath.Join(t.TempDir(), "build scratch")
	if err := os.Mkdir(spaced, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, _, _, err := run(t, string(runner), own, "TMPDIR="+spaced); err != nil || !strings.Contains(out, "race scope browser: engine subtests passed") || !strings.Contains(out, "race scope app: PASS") {
		t.Fatalf("the runner below a parent named %q: %v\n%s", spaced, err, out)
	}
	for _, c := range []struct{ name, after, cut, says string }{
		{
			"a browser shard that lost a name",
			"\t\tb_plan_ref=$(scopedecide plan -run \"$run_dir_id\" -role browser \"$b/tests\" \"$b/plan\" \"$shards\" \"$weights\" \"./$directory\") || fail \"invalid browser shard plan for $import\"\n",
			"\t\t[ \"$directory\" != internal/app ] || { rm \"$b/plan/0.tests\" && scopedecide seal -run \"$run_dir_id\" -pkg ./internal/app -role shard-0.tests \"$b/plan/0.tests\" TestPage && printf '%s\\n' '^(TestPage)$' > \"$b/plan/0.regex\"; } || exit 1\n",
			"the browser shards of fixture/internal/app did not run its tests, each once",
		},
		{
			"a sharded shard whose list was replaced",
			"\tplan_ref=$(scopedecide plan -run \"$run_dir_id\" -role stay \"$tests\" \"$plan\" \"$shards\" \"$weights\" \"$package\") || fail \"invalid shard plan for $package\"\n",
			"\t[ \"$package\" != ./internal/app ] || { rm \"$plan/0.tests\" && scopedecide seal -run \"$run_dir_id\" -pkg ./internal/app -role shard-0.tests \"$plan/0.tests\" TestOther && printf '%s\\n' '^(TestOther)$' > \"$plan/0.regex\"; } || exit 1\n",
			"the shards of app did not run its tests, each once",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Count(string(runner), c.after) != 1 {
				t.Fatal("the control could not be made: the runner no longer has the lines it changes")
			}
			cut := strings.Replace(string(runner), c.after, c.after+c.cut, 1)
			out, _, _, err := run(t, cut, own)
			if err == nil || !strings.Contains(out, c.says) {
				t.Fatalf("a runner whose shard list was cut after its plan was checked: %v, want a failed run saying %q:\n%s", err, c.says, out)
			}
			// The seam shards-no-package-check of scopedecide's test build
			// takes the whole-package check out, and nothing else.
			if out, _, _, err := run(t, cut, own, "AII_SCOPEDECIDE_SEAM=shards-no-package-check"); err != nil {
				t.Fatalf("the same runner with the whole-package check taken out failed (%v), so the cut is not what the check catches:\n%s", err, out)
			}
		})
	}
	const before = "\t{ browser_logs_ref=$(scopedecide shards -run \"$run_dir_id\" -scope browser -role browser \"$jobs\" \"$b_started\" \"$run_dir/browser-logs\" 3>&1 1>&4); } 4>&1 || return 1\n"
	for _, c := range []struct{ name, change, says string }{
		{
			"a shard's row lost",
			"\thead -n 6 \"$jobs\" > \"$jobs.cut\" && mv \"$jobs.cut\" \"$jobs\" || exit 1\n",
			"the browser scope read back 1 of the 2 shards it started",
		},
		{
			"another row in its place",
			"\t{ head -n 6 \"$jobs\" && head -n 6 \"$jobs\"; } > \"$jobs.cut\" && mv \"$jobs.cut\" \"$jobs\" || exit 1\n",
			"names the log ",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if strings.Count(string(runner), before) != 1 {
				t.Fatal("the control could not be made: the runner no longer has the lines it changes")
			}
			changed := strings.Replace(string(runner), before, c.change+before, 1)
			out, _, _, err := run(t, changed, own)
			if err == nil || !strings.Contains(out, c.says) || strings.Contains(out, "engine subtests passed") {
				t.Fatalf("a browser scope whose job file changed: %v, want a failed run saying %q before any engine line:\n%s", err, c.says, out)
			}
		})
	}

	// the PASS line's totals are the ones the checks counted.
	// The job file and the list of assigned tests, emptied after every
	// shard was checked, change none of them.
	t.Run("the job file emptied after the checks", func(t *testing.T) {
		const totals = "\t# The totals are the ones the checks counted: the tests\n"
		if strings.Count(string(runner), totals) != 1 {
			t.Fatal("the control could not be made: the runner no longer has the lines it changes")
		}
		changed := strings.Replace(string(runner), totals, "\t: > \"$jobs\" && : > \"$assigned\" || exit 1\n"+totals, 1)
		out, _, _, err := run(t, changed, own)
		if want := "race scope browser: PASS (4 tests in 2 packages, 2 processes, one test at a time in each)"; err != nil || !strings.Contains(out, want) {
			t.Fatalf("a browser scope whose job file was emptied after its checks: %v, want %q:\n%s", err, want, out)
		}
	})
}

// THE GATE BEGINS ITS BROWSER STAGE ONLY WHEN EVERY READ-ONLY STAGE HAS
// ENDED. The real gate over stand-in stages: one of the six read-only
// stages (deadcode) outlasts the scope by two seconds, and the browser
// stand-in fails unless that stage's end is already written. Then the
// control: the same gate with its browser stage moved before the settle,
// which must fail here, so the order is held by the gate's own lines and
// not by one run's timing.
func TestTheGateRunsItsBrowserStageAfterItsReadOnlyStages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the gate is a POSIX shell script")
	}
	for _, command := range []string{"sh", "git"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("no %s", command)
		}
	}
	gate, err := os.ReadFile("gate.sh")
	if err != nil {
		t.Fatal(err)
	}
	// The engine lines the browser stand-in prints, in order; the
	// three-engine controls below change them.
	const allEngines = "race scope browser: engine subtests passed: blink-chrome 1, blink-edge 0, gecko-firefox 1, webkit-playwright 1"
	engineLines := []string{allEngines}
	// run runs the gate once, with GATE_ONLY set to only, and returns its
	// output, its gate.log and the weights it kept. The weights stand-in
	// names each log the gate handed it, so the file says which were read.
	run := func(t *testing.T, gateScript, only string) (string, string, string, error) {
		// The evidence folder's name holds a space: the gate hands each log
		// to the weights reader whole.
		root, state, evidence := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "evidence dir")
		write(t, root, "test/gate.sh", gateScript)
		for _, name := range []string{"gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "evidence-seal.sh"} {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			write(t, root, "test/"+name, string(raw))
		}
		marker := filepath.Join(state, "deadcode-ended")
		say := ""
		for _, line := range engineLines {
			say += "echo '" + line + "'; "
		}
		stub := "#!/bin/sh\necho stand-in\n"
		for name, body := range map[string]string{
			"test/run_sdk_compat.sh":    stub,
			"test/run_staticcheck.sh":   stub,
			"test/run_crossvet.sh":      stub,
			"test/run_android_shell.sh": stub,
			"test/run_wall.sh":          stub,
			// The unprivileged stage ends with its closing line: a whole Linux
			// gate as root hands the scope its record only when the record
			// ends so (test/gatetmp, completed), and refuses before the scope
			// otherwise.
			"test/run_unprivileged.sh": "#!/bin/sh\necho 'unprivileged: PASS 1 top-level tests / 1 required entries across 1 packages, 0 skipped'\n",
			"test/no_silent_revert.sh": stub,
			"test/run_deadcode.sh":     "#!/bin/sh\nsleep 2\n: > '" + marker + "'\necho deadcode ended\n",
			"packaging/build-all.sh":   "#!/bin/sh\necho packaged > \"$OUT/build.log\"\n",
			// A whole Linux gate as root hands its scope the record of its
			// unprivileged stage, and only to parallel; a gate
			// run by another account hands none.
			"test/run_race_scope.sh": "#!/bin/sh\nanswered=\nif [ \"$1\" = --answered ]; then [ -f \"$2\" ] && [ -r \"$2\" ] || exit 3; s=$( (sha256sum < \"$2\" 2>/dev/null || shasum -a 256 < \"$2\") | cut -d' ' -f1); [ \"$s\" = \"${3:-}\" ] || { echo 'the record handed to the scope is not the digest given with it'; exit 6; }; answered=$2; shift 3; fi\ncase \"$1\" in\n" +
				"  parallel) [ -n \"$answered\" ] || [ -n \"$GATE_ONLY\" ] || [ \"$(uname -s)\" != Linux ] || [ \"$(id -u)\" != 0 ] || { echo 'the whole gate as root handed its scope no unprivileged record'; exit 4; }; [ -z \"$answered\" ] || [ \"$(id -u)\" = 0 ] || { echo 'a gate not run as root handed its scope a record'; exit 5; }; echo 'race scope parallel: PASS' ;;\n" +
				"  weights) shift; echo '# Seconds per top-level test'; for f in \"$@\"; do echo \"# read ${f##*/}\"; done ;;\n" +
				"  browser) if [ -e '" + marker + "' ]; then " + say + "echo 'race scope browser: PASS'; else echo 'the browser stage began before deadcode ended'; exit 1; fi ;;\n" +
				"  *) exit 2 ;;\nesac\n",
		} {
			write(t, root, name, body)
			if err := os.Chmod(filepath.Join(root, name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"gate.sh", "gate-lock.sh", "toolchain.sh", "gate_space.py", "gate_space.json", "evidence-seal.sh"} {
			if err := os.Chmod(filepath.Join(root, "test", name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		// The browser stage drives WebKit or fails: a stand-in
		// folder that its check accepts, and a node on PATH.
		for name, body := range map[string]string{
			"pw/node_modules/playwright-core/package.json": `{"name":"playwright-core"}`,
			"pw/browsers/webkit-1/INSTALLATION_COMPLETE":   "",
		} {
			write(t, state, name, body)
		}
		for name, body := range map[string]string{
			"go":    "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'go version barrier-fixture'; fi\nexit 0\n",
			"gofmt": "#!/bin/sh\nexit 0\n",
			"node":  "#!/bin/sh\nexit 0\n",
		} {
			if err := os.WriteFile(filepath.Join(state, name), []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		git(t, root, "init", "-q")
		git(t, root, "add", "-A")
		git(t, root, "commit", "-qm", "fixture")
		if only == "browser" {
			// A browser-only gate runs no deadcode stage to wait for.
			if err := os.WriteFile(marker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		cmd := gateCommand(t, ctx, root, gateTmpParent(t), append(os.Environ(), "AII_GO="+filepath.Join(state, "go"), "EVIDENCE_DIR="+evidence,
			"AII_GATE_LOCK="+filepath.Join(state, "gate.lock"), "GATE_ONLY="+only, "TMPDIR="+state, "AII_OPERATOR_ADDRESS=",
			"AII_PLAYWRIGHT_DIR="+filepath.Join(state, "pw"), "AII_BROWSER_ENGINES=", "AII_BROWSER_NETNS=require", "PATH="+state+string(os.PathListSeparator)+os.Getenv("PATH")))
		out, err := cmd.CombinedOutput()
		gateLog, _ := os.ReadFile(filepath.Join(evidence, "gate.log"))
		weights, _ := os.ReadFile(filepath.Join(evidence, "shard_weights.txt"))
		return string(out), string(gateLog), string(weights), err
	}

	out, gateLog, weights, err := run(t, string(gate), "")
	if err != nil || !strings.Contains(out, "GATE_RESULT_PASS") {
		t.Fatalf("the gate over stand-in stages did not pass: %v\n%s\n%s", err, out, gateLog)
	}
	order := []string{}
	for _, line := range strings.Split(gateLog, "\n") {
		if name, ok := strings.CutPrefix(line, "stage="); ok {
			order = append(order, strings.Fields(name)[0])
		}
	}
	got := strings.Join(order, " ")
	if want := "authorship fmt diffcheck revertcheck build vet unprivileged scope sdkcompat matrix staticcheck crossvet deadcode android browser wall packaging"; got != want {
		t.Errorf("the gate's stages were recorded as %q, want %q", got, want)
	}
	// B7: the weights a whole gate keeps are read from both logs it wrote.
	if !strings.Contains(weights, "# read scope.log\n# read browser.log\n") {
		t.Errorf("THE WHOLE GATE'S WEIGHTS ARE NOT READ FROM ITS SCOPE AND BROWSER LOGS:\n%s", weights)
	}
	// And a gate that ran the browser stage alone finishes and keeps what
	// that stage measured, with no scope.log to read.
	out, gateLog, weights, err = run(t, string(gate), "browser")
	if err != nil || !strings.Contains(out, "GATE_RESULT_PASS") {
		t.Fatalf("a browser-only gate did not pass: %v\n%s\n%s", err, out, gateLog)
	}
	if !strings.Contains(weights, "# read browser.log\n") || strings.Contains(weights, "scope.log") {
		t.Errorf("A BROWSER-ONLY GATE DID NOT KEEP THE WEIGHTS ITS BROWSER STAGE MEASURED, AND ONLY THOSE:\n%s", weights)
	}

	// THE THREE ENGINES: the
	// browser stage takes the runner's last engine line whole, and fails the
	// gate unless it gives Chrome, Firefox and WebKit each a positive count,
	// saying which engine it lacked. A gate that counted only WebKit while
	// expecting all three above 0 must fail;
	// and a count read from an earlier, complete line must not stand in for a
	// last line that lacks it.
	for _, c := range []struct {
		lines []string
		says  string
	}{
		{[]string{strings.Replace(allEngines, "blink-chrome 1", "blink-chrome 0", 1)}, "browser: no blink-chrome subtest passed (0)"},
		{[]string{strings.Replace(allEngines, "gecko-firefox 1", "gecko-firefox 0", 1)}, "browser: no gecko-firefox subtest passed (0)"},
		{[]string{strings.Replace(allEngines, "webkit-playwright 1", "webkit-playwright 0", 1)}, "browser: no webkit-playwright subtest passed (0)"},
		{[]string{strings.Replace(allEngines, "webkit-playwright 1", "webkit-playwright 00", 1)}, "browser: no webkit-playwright subtest passed (00)"},
		{[]string{allEngines, "race scope browser: engine subtests passed: blink-chrome 1, webkit-playwright 1"}, "browser: no gecko-firefox subtest passed (not on the runner's last engine line)"},
	} {
		engineLines = c.lines
		out, gateLog, _, err = run(t, string(gate), "browser")
		if err == nil || strings.Contains(out, "GATE_RESULT_PASS") || !strings.Contains(out, c.says) {
			t.Errorf("A BROWSER STAGE WHOSE LAST ENGINE LINE IS %q WAS NOT REFUSED WITH %q: %v\n%s\n%s", c.lines[len(c.lines)-1], c.says, err, out, gateLog)
		}
	}
	engineLines = []string{allEngines}

	// The control: the browser stage moved before the settle.
	const settle = "[ -n \"$ONLY\" ] || together_settle || fail\n"
	const browserStage = "stage browser run_browser\n"
	if !strings.Contains(string(gate), settle) || !strings.Contains(string(gate), browserStage) {
		t.Fatal("the control could not be made: gate.sh no longer has the lines it moves")
	}
	mutant := strings.Replace(string(gate), browserStage, "", 1)
	mutant = strings.Replace(mutant, settle, browserStage+settle, 1)
	out, gateLog, _, err = run(t, mutant, "")
	if err == nil || !strings.Contains(out, "the browser stage began before deadcode ended") {
		t.Errorf("a gate that starts its browser stage before its read-only stages end was not caught: %v\n%s\n%s", err, out, gateLog)
	}
}

// browserNames are the names and places a browser is started by, which
// only the finder (internal/browsertest) may hold: a test that named one
// itself would start a browser the finder never saw, in whatever scope it
// ran, and the runner's move of the tests that drive one would not hold.
var browserNames = []string{
	"google-chrome", "google-chrome-stable", "chromium", "chromium-browser",
	"microsoft-edge", "microsoft-edge-stable", "firefox", "firefox-esr",
	"chrome", "msedge", "chrome.exe", "msedge.exe", "firefox.exe",
	// WebKit has no browser of its own to start; the finder's script stands
	// in for one (browsertest.findWebKit). Named whole, a path to it starts
	// WebKit; named inside a sentence, it is an error's words.
	"webkit-playwright.mjs",
}

var browserPlaces = []string{"Google Chrome.app", "Chromium.app", "Firefox.app", "Microsoft Edge.app"}

// browserCredentialStoreFile and browserCredentialStoreVar locate the single
// local []string literal inside credentialStorePaths that lists Linux browser
// XDG config subdirectories for shell-wall credential denials. This guard
// exempts only the three listed string-literal AST nodes directly inside that
// declaration while the file's imports stay within browserCredentialStoreAllowedImports;
// it enforces the literal's data location and import set and does not claim
// type-checked call-graph purity.
const (
	browserCredentialStoreFile = "internal/tools/shell_credentials_unix.go"
	browserCredentialStoreVar  = "linuxBrowserCredentialConfigDirs"
)

var browserCredentialStoreAllowedNames = map[string]bool{
	"chromium":       true,
	"google-chrome":  true,
	"microsoft-edge": true,
}

var browserCredentialStoreAllowedImports = map[string]bool{
	"fmt":           true,
	"path/filepath": true,
	"slices":        true,
	"strings":       true,
}

func allowedBrowserCredentialLits(rel string, f *ast.File) map[*ast.BasicLit]bool {
	if filepath.ToSlash(rel) != browserCredentialStoreFile {
		return nil
	}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !browserCredentialStoreAllowedImports[p] {
			return nil
		}
	}
	var targetFn *ast.FuncDecl
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if ok && fd.Recv == nil && fd.Name.Name == "credentialStorePaths" && fd.Body != nil {
			targetFn = fd
			break
		}
	}
	if targetFn == nil {
		return nil
	}
	var comp *ast.CompositeLit
	defCount := 0
	ast.Inspect(targetFn.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok || id.Name != browserCredentialStoreVar {
			return true
		}
		defCount++
		cl, ok := as.Rhs[0].(*ast.CompositeLit)
		if !ok {
			return false
		}
		at, ok := cl.Type.(*ast.ArrayType)
		if !ok || at.Len != nil {
			return false
		}
		elt, ok := at.Elt.(*ast.Ident)
		if !ok || elt.Name != "string" {
			return false
		}
		comp = cl
		return false
	})
	if defCount != 1 || comp == nil {
		return nil
	}
	allowed := map[*ast.BasicLit]bool{}
	for _, elt := range comp.Elts {
		lit, ok := elt.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return nil
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return nil
		}
		if browserCredentialStoreAllowedNames[s] {
			allowed[lit] = true
		}
	}
	return allowed
}

// browserNamesIn is every string literal of src that names a browser to
// start.
func browserNamesIn(path string, src []byte) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	allowedLits := allowedBrowserCredentialLits(path, f)
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		for _, name := range browserNames {
			if s == name && !allowedLits[lit] {
				found = append(found, s)
			}
		}
		for _, place := range browserPlaces {
			if strings.Contains(s, place) {
				found = append(found, s)
			}
		}
		return true
	})
	return found, nil
}

// ONLY THE FINDER NAMES A BROWSER TO START. Every test's browser comes
// through browsertest.Find, which refuses in every race scope but the
// browser scope; a Go file anywhere else that names a browser's executable
// or bundle could start one around it.
//
// guard:tree
func TestOnlyTheFinderNamesABrowserToStart(t *testing.T) {
	root := repoRoot(t)
	seenAllowed := false
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (strings.HasPrefix(n, ".") || n == "vendor" || n == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if !strings.HasSuffix(rel, ".go") || strings.HasPrefix(rel, "internal/browsertest/") || rel == "test/browser_scope_test.go" {
			return nil
		}
		if rel == browserCredentialStoreFile {
			seenAllowed = true
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		names, err := browserNamesIn(rel, src)
		if err != nil {
			return err
		}
		for _, name := range names {
			t.Errorf("%s names %q: a browser is found by browsertest.Find alone, so that the race runner can say where it runs", rel, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !seenAllowed {
		t.Errorf("%s is listed as browserCredentialStoreFile but was not found in the tree", browserCredentialStoreFile)
	}
}

// guard:tree
func TestTheBrowserNameGuardRefusesWhatItIsFor(t *testing.T) {
	for src, want := range map[string]int{
		"package p\nvar a = \"google-chrome\"\n":                              1,
		"package p\nvar a = `/Applications/Firefox.app/Contents/MacOS/x`\n":   1,
		"package p\nvar a = \"blink-chrome\" // google-chrome in a comment\n": 0,
		"package p\nvar a = \"chromedriver logs\"\n":                          0,
		"package p\nvar a = \"webkit-playwright.mjs\"\n":                      1,
		"package p\nvar a = \"webkit-playwright.mjs never said the size\"\n":  0,
	} {
		got, err := browserNamesIn("p.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != want {
			t.Errorf("%q: found %v, want %d", src, got, want)
		}
	}
	const validCred = `package tools
import "path/filepath"
func credentialStorePaths(home string) []string {
	var paths []string
	linuxBrowserCredentialConfigDirs := []string{"google-chrome", "chromium", "microsoft-edge"}
	for _, name := range linuxBrowserCredentialConfigDirs {
		paths = append(paths, filepath.Join(home, name))
	}
	return paths
}
`
	for _, tc := range []struct {
		name string
		rel  string
		src  string
		want int
	}{
		{
			name: "allowed_credential_dirs_in_credentialStorePaths",
			rel:  browserCredentialStoreFile,
			src:  validCred,
			want: 0,
		},
		{
			name: "literal_in_other_func_with_pure_imports",
			rel:  browserCredentialStoreFile,
			src:  validCred + "func other() { samePackageCall(\"google-chrome\") }\n",
			want: 1,
		},
		{
			name: "literal_in_credentialStorePaths_outside_slice_with_pure_imports",
			rel:  browserCredentialStoreFile,
			src:  strings.Replace(validCred, "return paths", "samePackageCall(\"chromium\")\n\treturn paths", 1),
			want: 1,
		},
		{
			name: "duplicate_slice_declaration_refused",
			rel:  browserCredentialStoreFile,
			src:  strings.Replace(validCred, "return paths", "if true { linuxBrowserCredentialConfigDirs := []string{\"chromium\"}; _ = linuxBrowserCredentialConfigDirs }\n\treturn paths", 1),
			want: 4,
		},
		{
			name: "disallowed_import_os_exec",
			rel:  browserCredentialStoreFile,
			src:  strings.Replace(validCred, "import \"path/filepath\"", "import (\n\t\"os/exec\"\n\t\"path/filepath\"\n)", 1),
			want: 3,
		},
		{
			name: "unlisted_name_bundle_and_script_in_slice",
			rel:  browserCredentialStoreFile,
			src:  strings.Replace(validCred, "\"google-chrome\", \"chromium\", \"microsoft-edge\"", "\"firefox\", \"webkit-playwright.mjs\", \"/Applications/Firefox.app/Contents/MacOS/x\"", 1),
			want: 3,
		},
		{
			name: "other_file_in_tools_package",
			rel:  "internal/tools/other.go",
			src:  validCred,
			want: 3,
		},
	} {
		got, err := browserNamesIn(tc.rel, []byte(tc.src))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(got) != tc.want {
			t.Errorf("%s: found %v, want %d", tc.name, got, tc.want)
		}
	}
}
