//go:build darwin && !ios

package install

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeLaunchctl puts a launchctl first on PATH that prints say and exits
// with status, replaying what the real one answered on macOS 27.0.
func fakeLaunchctl(t *testing.T, say string, status int) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\necho '" + say + "'\nexit " + strconv.Itoa(status) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// scratchHome is ownHome: a home of the test's own, taken for the
// account's (OwnAccount).
func scratchHome(t *testing.T) string { t.Helper(); return ownHome(t) }

// A STOP WITH NO PROCESS IS THE STATE ASKED FOR: launchd holds the agent
// and nothing runs (kill exits 3), which aii stop reports as not running.
func TestStopSaysNotRunningWhenLaunchdHoldsNoProcess(t *testing.T) {
	scratchHome(t)
	fakeLaunchctl(t, "No process to signal.", 3)
	if err := Stop("identity-90"); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("got %v, want ErrNotRunning", err)
	}
}

// A STOP OF A SLOT LAUNCHD DOES NOT HOLD IS A FAILURE, in launchctl's own
// words: the slot is not registered, so nothing launchd runs was stopped.
func TestStopOfASlotLaunchdDoesNotHoldIsAFailure(t *testing.T) {
	scratchHome(t)
	fakeLaunchctl(t, "Could not find service id.aiii.aii-os.identity-90 in domain for user gui: 501", 113)
	err := Stop("identity-90")
	if err == nil || errors.Is(err, ErrNotRunning) || !strings.Contains(err.Error(), "Could not find service") {
		t.Fatalf("got %v, want launchctl's refusal", err)
	}
}

// UNREGISTER OF AN AGENT LAUNCHD NO LONGER HOLDS STILL REMOVES ITS PLIST:
// bootout exits 3 when there is nothing to unload.
func TestUnregisterOfALabelLaunchdDoesNotHoldRemovesThePlist(t *testing.T) {
	home := scratchHome(t)
	plist := filepath.Join(home, agentDirRel, Unit+"identity-90.plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeLaunchctl(t, "Boot-out failed: 3: No such process", 3)
	if err := Unregister("identity-90"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Fatalf("the plist was kept: %v", err)
	}
}

// UNREGISTER REPORTS A BOOTOUT LAUNCHD REFUSED, and keeps the plist: the
// agent may still be loaded, and a removed plist would hide it.
func TestUnregisterReportsABootoutLaunchdRefused(t *testing.T) {
	home := scratchHome(t)
	plist := filepath.Join(home, agentDirRel, Unit+"identity-90.plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeLaunchctl(t, "Boot-out failed: 5: Input/output error", 5)
	if err := Unregister("identity-90"); err == nil || !strings.Contains(err.Error(), "Input/output error") {
		t.Fatalf("got %v, want launchctl's refusal", err)
	}
	if _, err := os.Stat(plist); err != nil {
		t.Fatalf("the plist must stay while the agent may be loaded: %v", err)
	}
}

func TestTheLaunchAgentRunsTheIdentityAsInteractiveWork(t *testing.T) {
	plist := agentPlist("id.aiii.aii-os.identity-9", "/Applications/AII OS.app/Contents/MacOS/aii", "/Users/x/.aii/identity-9")
	want := "\t<key>ProcessType</key>\n\t<string>Interactive</string>\n"
	if strings.Count(plist, "<key>ProcessType</key>") != 1 || !strings.Contains(plist, want) {
		t.Fatalf("the launch agent must name ProcessType Interactive exactly once:\n%s", plist)
	}
	for _, slow := range []string{"Background", "Adaptive"} {
		if strings.Contains(plist, "<string>"+slow+"</string>") {
			t.Fatalf("the launch agent names %s, which launchd runs at priority 4", slow)
		}
	}
}

// A SLOT'S PATHS ARE TEXT IN ITS PLIST. agentPlist put the label, the
// executable and the slot directory into the XML raw, so a valid path with
// "&" or "<" in it (an app kept under /Applications/R&D) wrote a plist that
// launchd cannot read, and the slot never started. Read back by the
// system's own plist parser and by this package's reader, each field is the
// string it was given.
func TestASlotsPlistCarriesItsPathsAsText(t *testing.T) {
	label := "id.aiii.aii-os.identity-9 & <test>"
	exe := "/Applications/R&D <tools>/AII OS.app/Contents/MacOS/aii"
	dir := "/Users/x/.aii/identity-9 & <old>"
	path := filepath.Join(t.TempDir(), "agent.plist")
	if err := os.WriteFile(path, []byte(agentPlist(label, exe, dir)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("plutil", "-convert", "json", "-o", "-", path).CombinedOutput()
	if err != nil {
		t.Fatalf("the system's plist parser cannot read the plist agentPlist wrote: %v: %s", err, out)
	}
	var got struct {
		Label            string
		ProgramArguments []string
		WorkingDirectory string
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("plutil's reading: %v: %s", err, out)
	}
	if got.Label != label || !slices.Equal(got.ProgramArguments, []string{exe, "-dir", dir}) || got.WorkingDirectory != dir {
		t.Fatalf("plutil read back %+v; it was given label %q, exe %q, dir %q", got, label, exe, dir)
	}
	own, err := readPlist(path)
	if err != nil {
		t.Fatalf("this package's reader: %v", err)
	}
	if args, _ := own["ProgramArguments"].([]string); own["Label"] != label || own["WorkingDirectory"] != dir || !slices.Equal(args, []string{exe, "-dir", dir}) {
		t.Fatalf("readPlist read back %v", own)
	}
}

// fakeLaunchctlBy puts a launchctl first on PATH that answers each
// subcommand as said: its words and its exit status. A subcommand it is not
// given answers nothing and 0.
func fakeLaunchctlBy(t *testing.T, answers map[string]struct {
	say    string
	status int
}) {
	t.Helper()
	script := "#!/bin/sh\ncase \"$1\" in\n"
	for sub, a := range answers {
		script += sub + ") echo '" + a.say + "'; exit " + strconv.Itoa(a.status) + " ;;\n"
	}
	script += "esac\nexit 0\n"
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The real launchctl acts on this account's own session: never reach it.
	if found, err := exec.LookPath("launchctl"); err != nil || found != filepath.Join(bin, "launchctl") {
		t.Fatalf("the fake launchctl is not the one found: %q, %v", found, err)
	}
}

// A RE-REGISTER IS A SUCCESS ONLY WHEN THE NEW JOB IS LOADED. Register
// read a bootout launchd refused as nothing, and a failed bootstrap whose
// words said "already" as success, so it could report success while the old
// job kept running. As the machine agent does, a refused bootout (other than
// "nothing there") and any bootstrap error now fail it, and a clean
// registration still succeeds. launchctl's words here are the ones each
// failure prints; whether launchd itself gets into these states is W1's run.
func TestARegisterThatDidNotReplaceTheJobIsNotASuccess(t *testing.T) {
	type answer = struct {
		say    string
		status int
	}
	for _, c := range []struct {
		name    string
		answers map[string]answer
		fails   string
	}{
		{"a bootout launchd refused", map[string]answer{"bootout": {"Boot-out failed: 5: Input/output error", 5}}, "unload"},
		{"a bootstrap that found the old job still loaded", map[string]answer{
			"bootout":   {"", 0},
			"bootstrap": {"Bootstrap failed: 5: Input/output error. Service is already loaded", 5},
		}, "load"},
		{"a clean registration", map[string]answer{"bootout": {"Boot-out failed: 3: No such process", 3}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			scratchHome(t)
			fakeLaunchctlBy(t, c.answers)
			started, _, err := Register("identity-91")
			switch {
			case c.fails == "" && (err != nil || !started):
				t.Fatalf("a clean registration: started %t, %v", started, err)
			case c.fails != "" && (err == nil || started || !strings.HasPrefix(err.Error(), c.fails+" ")):
				t.Fatalf("%s: started %t, err %v; want a %q failure", c.name, started, err, c.fails)
			}
		})
	}
}

// fakeLaunchctlWithProcess puts a launchctl first on PATH whose kill succeeds
// and whose print shows a pid for the first `shown` asks (every ask when shown
// is negative), then none; it answers how many prints were asked. What it
// prints is what the real launchctl print answered (testdata/launchctl-print).
func fakeLaunchctlWithProcess(t *testing.T, shown int) func() int {
	t.Helper()
	bin := t.TempDir()
	count := filepath.Join(bin, "prints")
	running, notRunning := launchctlPrinted(t, "running.txt"), launchctlPrinted(t, "not-running.txt")
	script := "#!/bin/sh\ncase \"$1\" in\nkill) exit 0 ;;\nprint)\n" +
		"  n=$(cat '" + count + "' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '" + count + "'\n" +
		"  if [ " + strconv.Itoa(shown) + " -lt 0 ] || [ $n -le " + strconv.Itoa(shown) + " ]; then\n" +
		"    cat '" + running + "'\n" +
		"  else\n    cat '" + notRunning + "'\n  fi\n  exit 0 ;;\nesac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		raw, _ := os.ReadFile(count)
		n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		return n
	}
}

// A STOP IS DONE WHEN LAUNCHD SHOWS NO PROCESS, NOT WHEN THE SIGNAL IS SENT
// . launchctl kill returns once SIGTERM is sent; the
// identity may still be shutting down. Stop asks launchd until it shows no
// pid for the job.
func TestStopWaitsUntilLaunchdShowsNoProcess(t *testing.T) {
	scratchHome(t)
	prints := fakeLaunchctlWithProcess(t, 2)
	if err := Stop("identity-90"); err != nil {
		t.Fatal(err)
	}
	if n := prints(); n < 3 {
		t.Fatalf("Stop returned after %d look(s) at launchd, before it showed no process (the third look is the first without one)", n)
	}
}

// A PROCESS THAT OUTLASTS THE WAIT IS SAID AS STILL RUNNING, never as stopped.
// Where a look is still under way when the wait ends, it is cut, and the
// stop says what the last answer showed and that the present is not known
// : that is the other honest ending, and either is accepted here.
func TestAStopTheProcessOutlastsIsStillRunning(t *testing.T) {
	scratchHome(t)
	fakeLaunchctlWithProcess(t, -1)
	shortStopWait(t, 2*time.Second)
	err := Stop("identity-90")
	if !errors.Is(err, ErrStillRunning) && !(errors.Is(err, ErrStopUnknown) && strings.Contains(err.Error(), "showed it running")) {
		t.Fatalf("got %v, want ErrStillRunning, or not known with the last answer showing it running", err)
	}
}

// fakeLaunchctlAnswering puts a launchctl alone on PATH (the real one is in
// /bin, out of reach) that runs kill and print as the shell text given.
func fakeLaunchctlAnswering(t *testing.T, kill, print string) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\nkill) " + kill + " ;;\nprint) " + print + " ;;\nesac\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// shortStopWait sets StopWait for one test.
func shortStopWait(t *testing.T, wait time.Duration) {
	t.Helper()
	prev := StopWait
	StopWait = wait
	t.Cleanup(func() { StopWait = prev })
}

// launchctlPrinted is the path of one captured launchctl print answer.
func launchctlPrinted(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "launchctl-print", name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	return p
}

// WHAT LAUNCHCTL PRINT REALLY ANSWERS IS READ AS IT MEANS. The answers are
// captured from a disposable LaunchAgent on macOS 27.2.1
// (testdata/launchctl-print/README.txt): a job started, with its pid, reads as
// running though its coalition blocks say "state = active" two tabs in; a job
// loaded and never started reads as gone; and a print of a label launchd does
// not hold, exit 113 with its own two lines, ends a stop as gone.
func TestWhatLaunchctlPrintReallyAnswersIsReadAsItMeans(t *testing.T) {
	for name, want := range map[string]stopLook{"running.txt": lookRunning, "not-running.txt": lookGone} {
		raw, err := os.ReadFile(launchctlPrinted(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := readLaunchd(string(raw)); got != want {
			t.Errorf("readLaunchd(%s) = %v, want %v", name, got, want)
		}
	}
	scratchHome(t)
	fakeLaunchctlAnswering(t, "exit 0", "/bin/cat '"+launchctlPrinted(t, "absent.txt")+"'; exit 113")
	shortStopWait(t, 5*time.Second)
	if err := Stop("identity-90"); err != nil {
		t.Fatalf("a stop whose print answers that launchd holds no such job: %v; want stopped", err)
	}
}

// AN ANSWER THAT SHOWS NEITHER A PROCESS NOR NONE IS NEVER A STOP.
// Only "state = not running" with no pid, or no job at all, says the
// identity is gone. An empty answer, a running state with no pid to match
// it, a pid beside "not running", a pid with no state, a state launchd
// gives a job between runs, two states that disagree, a pid that is no
// number and an answer that is not launchd's each read as neither, and a
// stop that ends on one is not known, never stopped or still running.
func TestAnAnswerLaunchdGivesThatShowsNeitherIsNeverAStop(t *testing.T) {
	for name, printed := range map[string]string{
		"empty":                    "",
		"running with no pid":      "\tstate = running\n",
		"a pid beside not running": "\tstate = not running\n\tpid = 4242\n",
		"a pid with no state":      "\tpid = 4242\n",
		"between runs":             "\tstate = spawn scheduled\n",
		"two states":               "\tstate = running\n\tstate = not running\n",
		"a pid that is no number":  "\tstate = not running\n\tpid = ?\n",
		"not launchd's":            "something else entirely\n",
		"not the job's own place":  "    state = not running\n",
		"a nested not running":     "\tstate = spawn scheduled\n\tevents = {\n\t\tstate = not running\n\t}\n",
	} {
		if got := readLaunchd(printed); got != lookNeither {
			t.Errorf("%s: readLaunchd(%q) = %v, want neither", name, printed, got)
		}
	}
	for printed, want := range map[string]stopLook{
		"\tstate = not running\n":                                                          lookGone,
		"\tstate = running\n\tpid = 4242\n":                                                lookRunning,
		"{\n\tstate = not running\n\truns = 3\n}":                                          lookGone,
		"\tstate = not running\n\tsubsystem = {\n\t\tpid = 77\n\t}\n":                      lookGone,
		"\tstate = running\n\tpid = 4242\n\tendpoints = {\n\t\tstate = not running\n\t}\n": lookRunning,
	} {
		if got := readLaunchd(printed); got != want {
			t.Errorf("readLaunchd(%q) = %v, want %v", printed, got, want)
		}
	}
	// End to end: a stop whose every answer is empty ends as not known.
	scratchHome(t)
	fakeLaunchctlAnswering(t, "exit 0", "exit 0")
	shortStopWait(t, 2*time.Second)
	err := Stop("identity-90")
	if !errors.Is(err, ErrStopUnknown) || errors.Is(err, ErrStillRunning) || !strings.Contains(err.Error(), "neither a process nor none") {
		t.Fatalf("got %v, want ErrStopUnknown saying the answer showed neither", err)
	}
}

// A LOOK THAT STALLS CANNOT OUTLAST THE WAIT. Each launchctl call runs
// under the time left: a print that never answers, or a kill that never
// returns, ends with the wait, as not known, saying a call did not answer.
func TestALookThatStallsCannotOutlastTheWait(t *testing.T) {
	const wait = 2 * time.Second
	for name, c := range map[string]struct{ kill, print, says string }{
		"print": {"exit 0", "exec /bin/sleep 30", "did not answer within"},
		"kill":  {"exec /bin/sleep 30", "exit 0", "launchctl kill did not answer within"},
	} {
		t.Run(name, func(t *testing.T) {
			scratchHome(t)
			fakeLaunchctlAnswering(t, c.kill, c.print)
			shortStopWait(t, wait)
			started := time.Now()
			err := Stop("identity-90")
			if took := time.Since(started); took > wait+3*time.Second {
				t.Fatalf("a stalled %s held the stop %s past a %s wait", name, took, wait)
			}
			if !errors.Is(err, ErrStopUnknown) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("got %v, want ErrStopUnknown saying %q", err, c.says)
			}
		})
	}
}

// THE LAUNCH AGENT CAPTURES STDERR BESIDE THE IDENTITY'S LOGS (H11-sev-ops-07).
// Without StandardErrorPath, launchd binds fd 2 to /dev/null and any pre-sink
// error, dyld failure, or runtime crash output vanishes silently. Register also
// prepares the log directory so launchd can open StandardErrorPath at load.
func TestTheLaunchAgentCapturesStandardError(t *testing.T) {
	dir := "/Users/x/.aii/identity-9 & <old>"
	wantErr := filepath.Join(dir, "log", "stderr.log")
	plist := agentPlist("id.aiii.aii-os.identity-9", "/Applications/AII OS.app/Contents/MacOS/aii", dir)
	path := filepath.Join(t.TempDir(), "agent.plist")
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("plutil", "-convert", "json", "-o", "-", path).CombinedOutput()
	if err != nil {
		t.Fatalf("plutil refused plist with StandardErrorPath: %v: %s", err, out)
	}
	var got struct {
		StandardErrorPath string
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("plutil json: %v: %s", err, out)
	}
	if got.StandardErrorPath != wantErr {
		t.Fatalf("plutil StandardErrorPath = %q, want %q", got.StandardErrorPath, wantErr)
	}
	own, err := readPlist(path)
	if err != nil {
		t.Fatalf("readPlist: %v", err)
	}
	if own["StandardErrorPath"] != wantErr {
		t.Fatalf("readPlist StandardErrorPath = %q, want %q", own["StandardErrorPath"], wantErr)
	}

	home := scratchHome(t)
	fakeLaunchctlBy(t, map[string]struct {
		say    string
		status int
	}{"bootout": {"Boot-out failed: 3: No such process", 3}})
	started, _, err := Register("identity-92")
	if err != nil || !started {
		t.Fatalf("Register: started=%t err=%v", started, err)
	}
	logDir := filepath.Join(home, Dir, "identity-92", "log")
	fi, err := os.Stat(logDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("Register did not prepare log directory %s: err=%v", logDir, err)
	}
	written, err := readPlist(filepath.Join(home, agentDirRel, Unit+"identity-92.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if written["StandardErrorPath"] != filepath.Join(logDir, "stderr.log") {
		t.Fatalf("registered plist StandardErrorPath = %q, want %q", written["StandardErrorPath"], filepath.Join(logDir, "stderr.log"))
	}
}
