package test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func (f boundFixture) runArgs(t *testing.T, args []string, dir string, more ...string) (int, string) {
	t.Helper()
	cmd := exec.Command("sh", append(append([]string{"test/native-run.sh"}, args...), dir)...)
	cmd.Dir = f.repo
	cmd.Env = append(append([]string{"AII_NATIVE_KNOWN_HOSTS=" + f.knownHosts}, f.env...), more...)
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), string(out)
	} else if err != nil {
		t.Fatalf("exec native-run.sh: %v\n%s", err, out)
	}
	return 0, string(out)
}

func noStorageName(t *testing.T, what, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s never ran, so no child was seen there: %v", what, err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(l, "=set") {
			t.Errorf("%s, a child that is not the transport, inherited a storage name: %s", what, l)
		}
	}
}

func TestNativeRunLeavesNoStorageNameToItsChildren(t *testing.T) {
	caller := []string{"mac_pw=caller-value", "win_pw=caller-value", "pw=caller-value"}
	t.Run("scripts only", func(t *testing.T) {
		f := newBoundFixture(t)
		dir := t.TempDir()
		code, out := f.runArgs(t, []string{"--scripts-only", "windows"}, dir, caller...)
		if code != 3 {
			t.Fatalf("exit=%d, want 3: the scripts-only path ends 3 with its scripts written\n%s", code, out)
		}
		rev := gitShort(t, f.repo)
		for _, n := range []string{"aii-native-" + rev + ".sh", "aii-native-" + rev + ".ps1"} {
			if fi, err := os.Stat(filepath.Join(dir, n)); err != nil || fi.Size() == 0 {
				t.Errorf("the scripts-only path did not write %s (%v)", n, err)
			}
		}
		noStorageName(t, "od", f.odLog)
	})
	t.Run("linux", func(t *testing.T) {
		f := newBoundFixture(t)
		code, out := f.runArgs(t, []string{"linux"}, t.TempDir(), caller...)
		if code != 0 {
			t.Fatalf("exit=%d, want 0: the Linux path runs its suite and its report\n%s", code, out)
		}
		raw, err := os.ReadFile(f.goEnv)
		if err != nil {
			t.Fatalf("go was never run: %v\n%s", err, out)
		}
		for _, want := range []string{"test -json ./...", "run ./test/skipreport"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("the Linux path did not reach go %s:\n%s", want, raw)
			}
		}
		noStorageName(t, "od", f.odLog)
		noStorageName(t, "go", f.goEnv)
		noStorageName(t, "tee", f.teeLog)
	})
	t.Run("windows", func(t *testing.T) {
		f := newBoundFixture(t)
		dir := t.TempDir()
		code, out := f.runArgs(t, []string{"windows"}, dir, append([]string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1"}, caller...)...)
		if code != 0 || !strings.Contains(recordOf(t, dir), " exit=0 ") {
			t.Fatalf("exit=%d, want 0 recorded: a Windows run that pulled its output\n%s", code, out)
		}
		raw, err := os.ReadFile(f.calls)
		if err != nil || !strings.Contains(string(raw), ".out") {
			t.Fatalf("the run's output was not pulled (%v):\n%s", err, raw)
		}
		noStorageName(t, "od", f.odLog)
		noStorageName(t, "tee", f.teeLog)
	})
}

func TestNativeRunPullsOnlyAfterOneOrderedPairReadWhole(t *testing.T) {
	f := newBoundFixture(t)
	for _, tc := range []struct {
		name string
		more []string
	}{
		{"the end before the start", []string{"STUB_LAUNCH_OUT=NATIVE_TASK_ENDED task=@TASK@ result=0\nNATIVE_STARTED task=@TASK@\n"}},
		{"a reader that fails after the right lines", []string{windowsTaskOK, "STUB_START_READ_FAILS=1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_ = os.Remove(f.calls)
			code, out := f.runIn(t, "windows", dir, append([]string{windowsSuite, "STUB_ECHO_INVOCATION=1"}, tc.more...)...)
			if code != 2 || !strings.Contains(recordOf(t, dir), " exit=2 ") {
				t.Fatalf("exit=%d, want 2 recorded: the task is not known to have ended\n%s", code, out)
			}
			raw, err := os.ReadFile(f.calls)
			if err != nil {
				t.Fatalf("the call trace could not be read: %v", err)
			}
			if !strings.Contains(string(raw), "powershell -NoProfile -ExecutionPolicy Bypass -File") {
				t.Fatalf("the launcher was not reached, so no pull could be refused:\n%s", raw)
			}
			if strings.Contains(string(raw), ".out") {
				t.Errorf("the output was pulled from a task not known to have ended:\n%s", raw)
			}
			if !strings.Contains(out, "unqualified") {
				t.Errorf("the run does not say it is unqualified:\n%s", out)
			}
		})
	}
}

func stagesOn(t *testing.T, host string) []string {
	t.Helper()
	es, err := os.ReadDir(host)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		if strings.HasPrefix(e.Name(), "aii-native-") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

func TestNativeRunRetiresOnlyItsOwnStage(t *testing.T) {
	withPeer := func(t *testing.T) (boundFixture, string, string) {
		t.Helper()
		f := newBoundFixture(t)
		rev := gitShort(t, f.repo)
		peer := "aii-native-" + rev + "-0123456789abcdef"
		if err := os.MkdirAll(filepath.Join(f.host, peer), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.host, peer, "theirs.txt"), []byte("theirs\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return f, rev, peer
	}
	peerKept := func(t *testing.T, f boundFixture, peer string) {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(f.host, peer, "theirs.txt")); err != nil || string(b) != "theirs\n" {
			t.Errorf("a peer's folder on the host was touched (%v)", err)
		}
	}
	for _, tc := range []struct {
		host string
		more []string
	}{
		{"windows", []string{windowsTaskOK, windowsSuite}},
		{"mac", []string{"STUB_LAUNCH_OUT=go version go1.27.3 darwin/arm64\nNATIVE_EXIT=0\n"}},
	} {
		t.Run(tc.host+": two runs that passed leave no stage of theirs", func(t *testing.T) {
			f, _, peer := withPeer(t)
			for i := 0; i < 2; i++ {
				if code, out := f.runIn(t, tc.host, t.TempDir(), append([]string{"STUB_ECHO_INVOCATION=1"}, tc.more...)...); code != 0 {
					t.Fatalf("run %d: exit=%d, want 0\n%s", i+1, code, out)
				}
			}
			if got := stagesOn(t, f.host); len(got) != 1 || got[0] != peer {
				t.Errorf("after two runs the host holds %v, want only the peer's %s", got, peer)
			}
			peerKept(t, f, peer)
		})
	}

	other := "STUB_SUITE_LOG=native invocation=0123456789abcdef archive=" + strings.Repeat("0", 64) + " commit=" + strings.Repeat("0", 40) + "\n" + strings.TrimPrefix(windowsSuite, "STUB_SUITE_LOG=")
	for _, tc := range []struct {
		name, host string
		code       int
		more       []string
		prep       func(t *testing.T, dir string)
		check      func(t *testing.T, f boundFixture, dir string)
	}{
		{"windows: a run whose end is not known", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_LAUNCH_RC=255"}, nil, nil},
		{"windows: a required qualification that did not come back", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence"}, nil, nil},
		{"windows: a log of another invocation", "windows", 2, []string{windowsTaskOK, other, "STUB_ECHO_INVOCATION=1"}, nil, nil},
		{"mac: a log not bound to this invocation", "mac", 2, []string{"STUB_LAUNCH_OUT=go version go1.27.3 darwin/arm64\nNATIVE_EXIT=0\n"}, nil, nil},

		{"windows: a bound suite failure whose qualification did not come back", "windows", 2, []string{windowsTaskOK, strings.Replace(windowsSuite, "NATIVE_EXIT=0", "NATIVE_EXIT=1", 1), "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence"}, nil, nil},
		{"windows: a log of another invocation whose qualification also did not come back", "windows", 2, []string{windowsTaskOK, other, "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence"}, nil, nil},

		{"windows: a log with no held-archive line", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_HELD=missing"}, nil, nil},
		{"windows: a log whose held archive is not the invocation's", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_HELD=other"}, nil, nil},
		{"windows: a log with two held-archive lines", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_HELD=twice"}, nil, nil},
		{"mac: a log with no held-archive line", "mac", 2, []string{"STUB_LAUNCH_OUT=go version go1.27.3 darwin/arm64\nNATIVE_EXIT=0\n", "STUB_ECHO_INVOCATION=1", "STUB_HELD=missing"}, nil, nil},

		{"windows: a report that failed before it judged", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_REPORT_DIES=1"}, nil, nil},
		{"windows: a report that judged damaged events", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_REPORT_DAMAGED=1"}, nil, nil},

		{"windows: a report that ended 0 without saying it judged", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_REPORT_SILENT=1"}, nil, nil},
		{"windows: a report that refused its log", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_REPORT_REFUSES=1"}, nil, nil},
		{"windows: a named width the log does not prove", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_NATIVE_JOBS=4"}, nil, nil},
		{"windows: a qualification receipt whose digest could not be taken", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence", "STUB_QUAL_RECEIPT={}", "STUB_QUAL_HASH_FAILS=1"}, nil, nil},
		{"windows: a qualification receipt whose hasher printed a digest and failed", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence", "STUB_QUAL_RECEIPT={}", "STUB_QUAL_HASH_LIES=1"}, nil, nil},

		{"windows: a qualification line that could not be written", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "AII_WINDOWS_VOICE_FIXTURE=C:/fixture", "AII_WINDOWS_VOICE_EVIDENCE=C:/evidence", "STUB_QUAL_RECEIPT={}", "STUB_QUAL_LINE_FAILS=1"}, nil, func(t *testing.T, f boundFixture, dir string) {
			if _, err := os.Stat(f.teeLog + ".qual-refused"); err != nil {
				t.Errorf("the binding line's write was never refused, so no failed write was tested: %v", err)
			}
			if !strings.Contains(recordOf(t, dir), " exit=2 ") {
				t.Errorf("the record after the failed binding write does not say exit 2")
			}
		}},
		{"windows: a record that could not be written", "windows", 2, []string{windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1"}, func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, "native.log"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(tc.name+" keeps its stage and names it", func(t *testing.T) {
			f, rev, peer := withPeer(t)
			dir := t.TempDir()
			if tc.prep != nil {
				tc.prep(t, dir)
			}
			code, out := f.runIn(t, tc.host, dir, tc.more...)
			if code != tc.code {
				t.Fatalf("exit=%d, want %d\n%s", code, tc.code, out)
			}

			raw, err := os.ReadFile(f.calls)
			if err != nil {
				t.Fatalf("the call trace could not be read: %v", err)
			}
			made := regexp.MustCompile(`mkdir (aii-native-`+rev+`-[0-9a-f]{16}) \|`).FindAllStringSubmatch(string(raw), -1)
			if len(made) != 1 {
				t.Fatalf("the run made %d folders on the host, want 1:\n%s", len(made), raw)
			}
			own := made[0][1]
			want := []string{own, peer}
			sort.Strings(want)
			if got := stagesOn(t, f.host); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("the host holds %v, want exactly the peer's and this run's %v", got, want)
			}

			if fi, err := os.Stat(filepath.Join(dir, "native.log")); err == nil && fi.Mode().IsRegular() {
				if rec := recordOf(t, dir); !strings.Contains(rec, fmt.Sprintf(" exit=%d ", tc.code)) {
					t.Errorf("the record does not say exit %d: %s", tc.code, rec)
				}
			}

			if raw, err := os.ReadFile(filepath.Join(dir, "native.log")); err == nil && regexp.MustCompile(`(?m)^qualification host=windows commit=\S+ sha256=`).Match(raw) {
				t.Errorf("a run whose stage is kept binds a qualification receipt:\n%s", raw)
			}
			if !strings.Contains(out, "native: the stage "+own+" is kept on the host: ") {
				t.Errorf("the run does not say its own stage %s is kept:\n%s", own, out)
			}
			peerKept(t, f, peer)
			if tc.check != nil {
				tc.check(t, f, dir)
			}
		})
	}
	t.Run("windows: a complete run whose suite failed retires its stage", func(t *testing.T) {
		f, _, peer := withPeer(t)
		dir := t.TempDir()
		failed := strings.Replace(windowsSuite, "NATIVE_EXIT=0", "NATIVE_EXIT=1", 1)
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, failed, "STUB_ECHO_INVOCATION=1")
		if code != 1 || !strings.Contains(recordOf(t, dir), " exit=1 ") {
			t.Fatalf("exit=%d, want 1 recorded: a complete run whose suite failed\n%s", code, out)
		}
		if got := stagesOn(t, f.host); len(got) != 1 || got[0] != peer {
			t.Errorf("the host holds %v, want only the peer's %s", got, peer)
		}
		peerKept(t, f, peer)
	})
}

func gitFull(t *testing.T, repo string) string {
	t.Helper()
	c := exec.Command("git", "rev-parse", "HEAD")
	c.Dir = repo
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func gitShort(t *testing.T, repo string) string {
	t.Helper()
	c := exec.Command("git", "rev-parse", "--short", "HEAD")
	c.Dir = repo
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}
