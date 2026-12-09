package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
)

const pkgUpdates = "github.com/aiii-dot-id/aii-os/internal/updates"

// What `go test -json` prints for a package in which one test passed, one
// skipped with a reason and one skipped without.
const asJSON = `native session=1 interactive=True
go version go1.27.1 windows/amd64
{"Action":"start","Package":"` + pkgUpdates + `"}
{"Action":"run","Package":"` + pkgUpdates + `","Test":"TestRan"}
{"Action":"output","Package":"` + pkgUpdates + `","Test":"TestRan","Output":"=== RUN   TestRan\n"}
{"Action":"output","Package":"` + pkgUpdates + `","Test":"TestRan","Output":"--- PASS: TestRan (0.01s)\n"}
{"Action":"pass","Package":"` + pkgUpdates + `","Test":"TestRan","Elapsed":0.01}
{"Action":"output","Package":"` + pkgUpdates + `","Test":"TestRig","Output":"    rig_test.go:48: the archive here is a zip\n"}
{"Action":"output","Package":"` + pkgUpdates + `","Test":"TestRig","Output":"--- SKIP: TestRig (0.00s)\n"}
{"Action":"skip","Package":"` + pkgUpdates + `","Test":"TestRig","Elapsed":0}
{"Action":"skip","Package":"` + pkgUpdates + `","Test":"TestSilent","Elapsed":0}
{"Action":"pass","Package":"` + pkgUpdates + `","Elapsed":1.2}
NATIVE_EXIT=0
`

// The same run as -v text, with a second package after it whose test has
// the first package's skipped test's name: a result belongs to the package
// whose line follows it.
const asText = `=== RUN   TestRan
--- PASS: TestRan (0.01s)
=== RUN   TestRig
    rig_test.go:48: the archive here is a zip
--- SKIP: TestRig (0.00s)
=== RUN   TestSilent
--- SKIP: TestSilent (0.00s)
PASS
ok  	` + pkgUpdates + `	1.2s
=== RUN   TestRig
=== PAUSE TestRig
=== RUN   TestOther
    other_test.go:9: said by another test
--- PASS: TestOther (0.00s)
=== CONT  TestRig
--- PASS: TestRig (0.00s)
PASS
ok  	github.com/aiii-dot-id/aii-os/internal/other	0.3s
`

func readAll(t *testing.T, logs ...string) *results {
	t.Helper()
	r := newResults()
	for _, log := range logs {
		if err := r.read(strings.NewReader(log)); err != nil {
			t.Fatal(err)
		}
	}
	r.settle()
	return r
}

func TestBothFormsOfARunSayTheSameOfIt(t *testing.T) {
	for name, log := range map[string]string{"json": asJSON, "text": asText} {
		r := readAll(t, log)
		if !r.passed[test{pkgUpdates, "TestRan"}] {
			t.Errorf("%s: the test that passed is not read as passed", name)
		}
		if why, ok := r.skipped[test{pkgUpdates, "TestRig"}]; !ok || why != "the archive here is a zip" {
			t.Errorf("%s: the skipped test is read as skipped=%v with the reason %q", name, ok, why)
		}
		if why, ok := r.skipped[test{pkgUpdates, "TestSilent"}]; !ok || why != "" {
			t.Errorf("%s: a test that skipped without a word is read as skipped=%v, reason %q", name, ok, why)
		}
		if r.passed[test{pkgUpdates, "TestRig"}] {
			t.Errorf("%s: a skipped test is read as passed", name)
		}
		if !r.packages[pkgUpdates] {
			t.Errorf("%s: the package is not read as having run", name)
		}
	}
	// In text a result is its package's: the second package's TestRig passed
	// and the first's skipped, and neither is the other's.
	r := readAll(t, asText)
	other := "github.com/aiii-dot-id/aii-os/internal/other"
	if !r.passed[test{other, "TestRig"}] || hasSkip(r, test{other, "TestRig"}) {
		t.Error("the second package's test of the same name took the first's result")
	}
	if why := r.skipped[test{pkgUpdates, "TestRig"}]; why != "the archive here is a zip" {
		t.Errorf("the first package's reason became %q", why)
	}
}

func TestATextLogCutBeforeItsPackageLineIsRefused(t *testing.T) {
	err := newResults().read(strings.NewReader("=== RUN   TestRan\n--- PASS: TestRan (0.01s)\n"))
	if err == nil {
		t.Fatal("results with no package line after them were read as a whole run")
	}
}

func TestAListedTestMustHaveRunAndPassedWhereItIsRequired(t *testing.T) {
	list := []critical{
		{"internal/updates", "TestRan", []string{"linux", "windows"}},
		{"internal/updates", "TestRig", []string{"windows"}},
		{"internal/updates", "TestGone", []string{"windows", "darwin"}},
		{"internal/absent", "TestNeverSeen", []string{"windows"}},
	}
	r := readAll(t, asJSON)

	got := judge(r, list, "windows", true, nil)
	want := []string{
		"RELEASE_CRITICAL_SKIPPED internal/updates TestRig: the archive here is a zip",
		"RELEASE_CRITICAL_MISSING internal/updates TestGone: the package ran and this test did not",
		"RELEASE_CRITICAL_MISSING internal/absent TestNeverSeen: its package did not run",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("on windows, a whole run:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// A run of some packages answers for those packages only.
	if got := judge(r, list, "windows", false, nil); len(got) != 2 {
		t.Errorf("a part of a run was held to a package it did not cover, or let one it covered go: %q", got)
	}
	// A platform an entry does not name is not held to it.
	if got := judge(r, list, "linux", true, nil); len(got) != 0 {
		t.Errorf("linux was held to tests listed for other platforms: %q", got)
	}
	if got := judge(r, list, "darwin", true, nil); len(got) != 1 || !strings.Contains(got[0], "TestGone") {
		t.Errorf("darwin: %q", got)
	}
}

// A TEST GIVEN TO ANOTHER RUN IS THAT RUN'S TO ANSWER FOR, AND NO OTHER
// TEST IS EXCUSED. The race scopes move the tests that drive a browser out
// of their package's scope into one of their own: the package's scope must
// not be held to a listed test it gave away, nor the browser scope, which
// covers the package too, to the tests it left there. Every other listed
// test is held as before: one gone from its package still fails.
func TestATestGivenToAnotherRunIsThatRunsToAnswerFor(t *testing.T) {
	list := []critical{
		{"internal/updates", "TestRan", []string{"windows"}},
		{"internal/updates", "TestGone", []string{"windows"}},
		{"internal/updates", "TestRig/sub", []string{"windows"}},
		{"internal/absent", "TestNeverSeen", []string{"windows"}},
	}
	r := readAll(t, asJSON)
	got := judge(r, list, "windows", false, map[test]bool{{"internal/updates", "TestGone"}: true})
	want := []string{"RELEASE_CRITICAL_MISSING internal/updates TestRig/sub: the package ran and this test did not"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("TestGone given elsewhere:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Given elsewhere by its top-level name, a subtest is excused too.
	if got := judge(r, list, "windows", false, map[test]bool{{"internal/updates", "TestGone"}: true, {"internal/updates", "TestRig"}: true}); len(got) != 0 {
		t.Errorf("a subtest of a test given elsewhere was held here: %q", got)
	}
	// Given nothing elsewhere, the gone test fails as it always did.
	if got := judge(r, list, "windows", false, map[test]bool{}); len(got) != 2 {
		t.Errorf("with nothing given elsewhere: %q", got)
	}

	// G1: one list a package, sealed for the run, that package and the role
	// elsewhere, as test/scopedecide elsewhere writes it (endline), its names
	// top-level tests; the package as the critical list names it.
	const run = "2049:131074"
	sealed := func(run, pkg, role string, names ...string) []byte {
		t.Helper()
		b, err := endline.Format(run, pkg, role, names)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	given := map[test]bool{}
	for _, raw := range [][]byte{sealed(run, "./internal/updates", "elsewhere", "TestRan"), sealed(run, "./internal/app", "elsewhere", "TestB")} {
		if err := addElsewhere(given, raw, run); err != nil {
			t.Fatal(err)
		}
	}
	if len(given) != 2 || !given[test{"internal/app", "TestB"}] || !given[test{"internal/updates", "TestRan"}] {
		t.Fatalf("two well-formed lists: %v", given)
	}
	good := sealed(run, "./internal/updates", "elsewhere", "TestRan")
	for name, raw := range map[string][]byte{
		"a subtest":            sealed(run, "./internal/updates", "elsewhere", "TestRig/sub"),
		"a name with a space":  sealed(run, "./internal/updates", "elsewhere", "TestRan extra"),
		"another run":          sealed("1:1", "./internal/updates", "elsewhere", "TestRan"),
		"another role":         sealed(run, "./internal/updates", "browser", "TestRan"),
		"the whole scope's":    sealed(run, "-", "elsewhere", "TestRan"),
		"a plain list":         []byte("internal/updates TestRan\n"),
		"one line added":       append([]byte("TestGone\n"), good...),
		"its closing line cut": good[:len(good)-3],
		"nothing":              nil,
	} {
		if err := addElsewhere(map[test]bool{}, raw, run); err == nil {
			t.Errorf("a list with %s was accepted", name)
		}
	}
}

func TestTheListIsReadStrictly(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "list.txt")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	list, err := readCritical(write("# a comment\n\ninternal/updates TestRan linux windows  # why\n"))
	if err != nil || len(list) != 1 || list[0].name != "TestRan" || len(list[0].platforms) != 2 {
		t.Fatalf("a well-formed list: %+v, %v", list, err)
	}
	for name, body := range map[string]string{
		"no platform":         "internal/updates TestRan\n",
		"an unknown platform": "internal/updates TestRan linux macos\n",
		"listed twice":        "internal/updates TestRan linux\ninternal/updates TestRan windows\n",
	} {
		if _, err := readCritical(write(body)); err == nil {
			t.Errorf("a list with %s was accepted", name)
		}
	}
}

// The list in the tree names tests that are there. A line whose test was
// renamed, or whose package moved, would be caught by the gate only for the
// platforms the gate runs on; this holds every line, on every platform's run
// of this package.
func TestEveryListedTestIsInItsPackage(t *testing.T) {
	list, err := readCritical(filepath.Join("..", "release_critical.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("the list of release-critical tests is empty")
	}
	for _, c := range list {
		files, _ := filepath.Glob(filepath.Join("..", "..", filepath.FromSlash(c.pkg), "*_test.go"))
		found := false
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(src), "\nfunc "+c.name+"(t *testing.T) {") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s %s is listed and no test file of that package declares it", c.pkg, c.name)
		}
	}
}

// Both runners read their runs through this program, and a native run reads
// a run of every package.
func TestTheGateAndTheNativeRunReportTheirSkips(t *testing.T) {
	for file, wants := range map[string][]string{
		"run_race_scope.sh": {
			`report_skips "$short_scope" -elsewhere "$elsewhere_ref" -run "$run_dir_id" -logs "$scope_logs_ref" || return`,
			`report_skips rest -run "$run_dir_id" -logs "$rest_logs_ref" || return`,
			`report_skips browser -elsewhere "$elsewhere_ref" -run "$run_dir_id" -logs "$browser_logs_ref" || return`,
			`start_job "$rs_log" "$rs_bin" -platform "$rs_goos" -critical "$script_dir/release_critical.txt" "$@"`,
			`set -- -answered "$answered" "$@"`,
		},
		"native-run.sh": {
			`log_sum=$( (sha256sum < "$log" 2>/dev/null || shasum -a 256 < "$log") | cut -d' ' -f1)`,
			`set -- -platform "$goos" -critical test/release_critical.txt`,
			`[ -z "${answer_ref:-}" ] || set -- "$@" -answered "$answer_ref" -answered-source "$answer_source"`,
			`run ./test/skipreport "$@" -whole -no-fail "$log@$log_sum"`,
			// the local run reports, then records, then exits
			"\n    skips\n    record \"$ver\" \"$rc\" \"$start\" || ",
			"\n    exit $rc ;;\n",
			// and a remote run the same, at the end of the script
			"\nskips\n",
			"\nrecord \"$ver\" \"$rc\" \"$start\" || ",
			"\nexit \"$rc\"\n",
			// and a Windows pass counts only from the desktop's session
			`if [ "$host" = windows ] && [ "$rc" = 0 ] && ! tr -d '\r' < "$log" | grep -qE '^native session=[1-9][0-9]* interactive=True'; then`,
		},
	} {
		src, err := os.ReadFile(filepath.Join("..", file))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(src), want) {
				t.Errorf("test/%s no longer holds %q", file, want)
			}
		}
	}
}

// A RUN THAT SAID IT PASSED HOLDS NO FAIL EVENT, as decoded: a test's or a package's, in
// -json with or without spaces in the event, or in -v text. A log that cannot be read whole is an error, never zero.
func TestEveryFailEventOfARunIsCounted(t *testing.T) {
	for _, c := range []struct {
		name, log string
		want      int
	}{
		{"a run that passed", asJSON, 0},
		{"a test's fail and its package's", `{"Action":"fail","Package":"` + pkgUpdates + `","Test":"TestA","Elapsed":1}` + "\n" + `{"Action":"fail","Package":"` + pkgUpdates + `","Elapsed":1}` + "\n", 2},
		{"spaces in the event", `{"Action": "fail", "Package": "` + pkgUpdates + `", "Test": "TestA"}` + "\r\n", 1},
		{"-v text", "=== RUN   TestA\n--- FAIL: TestA (0.00s)\nFAIL\n" + "FAIL\t" + pkgUpdates + "\t0.1s\n", 2},
		{"the words in a test's output are not an event", `{"Action":"output","Package":"` + pkgUpdates + `","Test":"TestA","Output":"--- FAIL: TestB\\n"}` + "\n", 0},
		{"spaces after the brace", `{ "Action": "fail", "Package": "` + pkgUpdates + `" }` + "\n", 1},
		{"spaces before the brace", "  \t" + `{"Action":"fail","Package":"` + pkgUpdates + `"}` + "\n", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := readAll(t, c.log).fails; got != c.want {
				t.Errorf("fails = %d, want %d", got, c.want)
			}
		})
	}
	t.Run("a log that cannot be read whole", func(t *testing.T) {
		if err := newResults().read(iotest.ErrReader(errors.New("the disk went away"))); err == nil {
			t.Error("a failed read was counted as a run with no fail event")
		}
	})
}

// A LINE SHAPED AS AN EVENT THAT DOES NOT DECODE is damaged, whatever spaces lead it: with
// -no-fail it refuses the run, since its events cannot all be read. Text that is not an object is not counted.
func TestADamagedEventIsCounted(t *testing.T) {
	for _, c := range []struct {
		name, log string
		want      int
	}{
		{"a run whole", asJSON, 0},
		{"an event cut off mid-record", `{"Action":"fail","Package":"` + pkgUpdates + "\n", 1},
		{"one cut off with spaces before it", ` { "Action": "pass", "Pack` + "\n", 1},
		{"an object with no action", `{"Package":"` + pkgUpdates + `"}` + "\n", 1},
		{"plain text", "native session=1 interactive=True\nNATIVE_EXIT=0\nFAIL\n", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := readAll(t, c.log).damaged; got != c.want {
				t.Errorf("damaged = %d, want %d", got, c.want)
			}
		})
	}
}

const pkgPluginhost = "github.com/aiii-dot-id/aii-os/internal/pluginhost"

// voicePhases is the Windows native log's two phases (test/native-run.sh):
// the ordinary suite, where the voice qualification skips without its
// inputs and other is what another required test did there, then, when
// dedicated is not "", the marker and the dedicated phase's events.
func voicePhases(other, dedicated string) string {
	log := `{"Action":"run","Package":"` + pkgPluginhost + `","Test":"TestWindowsVoiceQualification"}
{"Action":"output","Package":"` + pkgPluginhost + `","Test":"TestWindowsVoiceQualification","Output":"    voice_qualification_test.go:73: the Windows voice qualification needs AII_WINDOWS_VOICE_FIXTURE\n"}
{"Action":"skip","Package":"` + pkgPluginhost + `","Test":"TestWindowsVoiceQualification","Elapsed":0}
{"Action":"run","Package":"` + pkgPluginhost + `","Test":"TestOther"}
{"Action":"` + other + `","Package":"` + pkgPluginhost + `","Test":"TestOther","Elapsed":0}
{"Action":"pass","Package":"` + pkgPluginhost + `","Elapsed":3}
`
	if dedicated == "" {
		return log
	}
	log += "NATIVE_DEDICATED internal/pluginhost TestWindowsVoiceQualification\n"
	if dedicated != "missing" {
		log += `{"Action":"run","Package":"` + pkgPluginhost + `","Test":"TestWindowsVoiceQualification"}
{"Action":"` + dedicated + `","Package":"` + pkgPluginhost + `","Test":"TestWindowsVoiceQualification","Elapsed":200}
`
	}
	return log + `{"Action":"pass","Package":"` + pkgPluginhost + `","Elapsed":201}
NATIVE_EXIT=0
`
}

// THE VOICE QUALIFICATION IS JUDGED BY ITS DEDICATED PHASE, AND NO OTHER TEST
// IS. The ordinary suite's skip
// is answered by a dedicated pass; a dedicated skip, a dedicated phase with no
// result, or no dedicated phase at all fails; another required test skipped in
// the ordinary suite still fails; a fail event is still counted.
func TestTheVoiceQualificationIsJudgedByItsDedicatedPhase(t *testing.T) {
	list := []critical{
		{"internal/pluginhost", "TestWindowsVoiceQualification", []string{"windows"}},
		{"internal/pluginhost", "TestOther", []string{"windows"}},
	}
	for _, c := range []struct {
		name, other, dedicated string
		want                   []string
		fails                  int
	}{
		{"dedicated pass answers the ordinary skip", "pass", "pass", nil, 0},
		{"no dedicated phase: the ordinary skip stands", "pass", "",
			[]string{"RELEASE_CRITICAL_SKIPPED internal/pluginhost TestWindowsVoiceQualification: the Windows voice qualification needs AII_WINDOWS_VOICE_FIXTURE"}, 0},
		{"dedicated skip fails", "pass", "skip",
			[]string{"RELEASE_CRITICAL_SKIPPED internal/pluginhost TestWindowsVoiceQualification: (the test gave no reason)"}, 0},
		{"dedicated phase with no result fails", "pass", "missing",
			[]string{"RELEASE_CRITICAL_MISSING internal/pluginhost TestWindowsVoiceQualification: the package ran and this test did not"}, 0},
		{"another required test skipped in the ordinary suite still fails", "skip", "pass",
			[]string{"RELEASE_CRITICAL_SKIPPED internal/pluginhost TestOther: (the test gave no reason)"}, 0},
		{"a dedicated failure is a fail event", "pass", "fail",
			[]string{"RELEASE_CRITICAL_MISSING internal/pluginhost TestWindowsVoiceQualification: the package ran and this test did not"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := readAll(t, voicePhases(c.other, c.dedicated))
			got := judge(r, list, "windows", true, nil)
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("judged:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
			if r.fails != c.fails {
				t.Errorf("fail events %d, want %d", r.fails, c.fails)
			}
		})
	}
	// An ordinary-suite failure before a dedicated pass is still a fail event.
	r := readAll(t, strings.Replace(voicePhases("pass", "pass"), `"Action":"skip","Package":"`+pkgPluginhost+`","Test":"TestWindowsVoiceQualification"`, `"Action":"fail","Package":"`+pkgPluginhost+`","Test":"TestWindowsVoiceQualification"`, 1))
	if r.fails != 1 {
		t.Errorf("an ordinary-suite failure of the voice test was not counted: %d fail events", r.fails)
	}
}

// ONE RULE OF THE CLOSING LINE: -answered takes exactly the
// records test/gatetmp's completed and scopedecide answered take: the bytes
// end with a newline, and the line it ends is the closing line.
func TestTheRecordHoldsTheOneRuleOfTheClosingLine(t *testing.T) {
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
		if _, err := parseAnswered([]byte(body)); (err == nil) != want {
			t.Errorf("parseAnswered(%q): %v, want taken=%v", body, err, want)
		}
	}
}

// A SKIP AS ROOT IS ANSWERED ONLY BY THE SAME TEST'S PASS AS NOBODY IN THE
// SAME GATE. The record is the unprivileged stage's own output.
// It answers a listed test that skipped here, on linux, when it names that
// exact package and test and holds the stage's closing line. Nothing else
// changes: a skip it does not name, a test that did not run, a record that
// did not close, another platform, and a record that cannot be read are each
// what they were.
func TestASkipAsRootIsAnsweredOnlyByTheSameTestsPassAsNobody(t *testing.T) {
	const closing = "unprivileged: PASS 28 top-level tests / 32 required entries across 8 packages, 0 skipped\n"
	list := []critical{
		{"internal/updates", "TestRig", []string{"linux", "darwin"}},
		{"internal/updates", "TestSilent", []string{"linux"}},
		{"internal/updates", "TestGone", []string{"linux"}},
	}
	record := func(t *testing.T, body string) map[test]bool {
		t.Helper()
		a, err := parseAnswered([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	// The run as a gate as root makes it: TestRig skips with ranUnprivileged's
	// reason. asJSON's TestRig skips for another reason.
	asRoot := strings.Replace(asJSON, "the archive here is a zip", rootSkip, 1)
	judgedLog := func(t *testing.T, log, platform string, answered map[test]bool) (answeredBy, wrong []string) {
		t.Helper()
		r := readAll(t, log)
		r.answered = answered
		wrong = judge(r, list, platform, true, nil)
		return r.answeredBy, wrong
	}
	judged := func(t *testing.T, platform string, answered map[test]bool) (answeredBy, wrong []string) {
		t.Helper()
		r := readAll(t, asRoot)
		r.answered = answered
		wrong = judge(r, list, platform, true, nil)
		return r.answeredBy, wrong
	}
	full := "unprivileged: PASS ./internal/updates TestRig\nunprivileged: PASS ./internal/updates TestGone\n" +
		"unprivileged: OK ./internal/updates bin_rc=0 json_rc=0 top=2/2 req=2/2 skipped=0\n" + closing

	t.Run("answered", func(t *testing.T) {
		by, wrong := judged(t, "linux", record(t, full))
		if strings.Join(by, "\n") != "RELEASE_CRITICAL_ANSWERED internal/updates TestRig: skipped here ("+rootSkip+"); passed as nobody in this gate's unprivileged stage" {
			t.Errorf("answered: %q", by)
		}
		// TestSilent skipped and is not in the record; TestGone did not run here
		// at all, and a pass as nobody does not answer a test missing from the run.
		want := "RELEASE_CRITICAL_SKIPPED internal/updates TestSilent: (the test gave no reason)\n" +
			"RELEASE_CRITICAL_MISSING internal/updates TestGone: the package ran and this test did not"
		if strings.Join(wrong, "\n") != want {
			t.Errorf("still wrong:\n%s\nwant:\n%s", strings.Join(wrong, "\n"), want)
		}
	})
	t.Run("a skip for another reason is not answered", func(t *testing.T) {
		by, wrong := judgedLog(t, asJSON, "linux", record(t, full))
		if len(by) != 0 || len(wrong) != 3 || !strings.Contains(wrong[0], "RELEASE_CRITICAL_SKIPPED internal/updates TestRig: the archive here is a zip") {
			t.Errorf("answered %q, wrong %q", by, wrong)
		}
	})
	// R2: the closing line is the record's last line, as scopedecide
	// answered and test/gatetmp require; a record that did not close, or
	// one with a line after its closing line, is refused, never an answer.
	t.Run("a record that did not close is refused", func(t *testing.T) {
		if a, err := parseAnswered([]byte(strings.TrimSuffix(full, closing))); err == nil {
			t.Errorf("a record with no closing line answered %v", a)
		}
	})
	t.Run("a record with a line after its closing line is refused", func(t *testing.T) {
		for _, after := range []string{"unprivileged: PASS ./internal/updates TestSilent\n", "\n", "x\n"} {
			if a, err := parseAnswered([]byte(full + after)); err == nil {
				t.Errorf("a record with %q after its closing line answered %v", after, a)
			}
		}
		if a, err := parseAnswered([]byte(strings.TrimSuffix(full, "\n"))); err == nil {
			t.Errorf("a record whose closing line has no newline answered %v", a)
		}
	})
	t.Run("the other test's pass answers nothing", func(t *testing.T) {
		by, wrong := judged(t, "linux", record(t, "unprivileged: PASS ./internal/updates TestSilentOther\n"+closing))
		if len(by) != 0 || len(wrong) != 3 {
			t.Errorf("answered %q, wrong %q", by, wrong)
		}
	})
	t.Run("a pass of the name in another package answers nothing", func(t *testing.T) {
		by, wrong := judged(t, "linux", record(t, "unprivileged: PASS ./internal/other TestRig\n"+closing))
		if len(by) != 0 || len(wrong) != 3 {
			t.Errorf("answered %q, wrong %q", by, wrong)
		}
	})
	t.Run("darwin is never answered", func(t *testing.T) {
		by, wrong := judged(t, "darwin", record(t, full))
		if len(by) != 0 || len(wrong) != 1 || !strings.Contains(wrong[0], "RELEASE_CRITICAL_SKIPPED internal/updates TestRig") {
			t.Errorf("answered %q, wrong %q", by, wrong)
		}
	})
	t.Run("no record", func(t *testing.T) {
		by, wrong := judged(t, "linux", nil)
		if len(by) != 0 || len(wrong) != 3 {
			t.Errorf("answered %q, wrong %q", by, wrong)
		}
	})
}
