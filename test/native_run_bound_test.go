package test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type boundFixture struct {
	transportFixture
	bin, teeLog, odLog, host string
}

func newBoundFixture(t *testing.T) boundFixture {
	t.Helper()
	f := boundFixture{transportFixture: newTransportFixture(t)}
	f.bin = strings.TrimPrefix(strings.SplitN(f.env[0], string(os.PathListSeparator), 2)[0], "PATH=")
	f.teeLog = filepath.Join(filepath.Dir(f.bin), "tee.calls")
	f.odLog = filepath.Join(filepath.Dir(f.bin), "od.calls")
	f.host = filepath.Join(filepath.Dir(f.bin), "host")
	if err := os.Mkdir(f.host, 0o755); err != nil {
		t.Fatal(err)
	}
	sshpass := fmt.Sprintf(`#!/bin/sh
printf '%%s | SSHPASS=%%s SSH_AUTH_SOCK=%%s SSH_ASKPASS=%%s\n' "$*" "${SSHPASS+set}" "${SSH_AUTH_SOCK+set}" "${SSH_ASKPASS+set}" >> %[1]q
said() { [ -z "${STUB_ECHO_INVOCATION:-}" ] || { sed -n 's/^echo "\(native invocation=[^"]*\)"$/\1/p' %[2]q/sent.sh; held=$(sha256sum %[2]q/sent.tgz | cut -c1-64)
	case "${STUB_HELD:-}" in missing) ;; other) echo "native archive held sha256=0000000000000000000000000000000000000000000000000000000000000000" ;; twice) echo "native archive held sha256=$held"; echo "native archive held sha256=$held" ;; *) echo "native archive held sha256=$held" ;; esac; }; }
task() { sed -n 's/^\$name = "\(.*\)"$/\1/p' %[2]q/sent.ps1 2>/dev/null | tr -d '\r'; }
tool=$2
for a in "$@"; do last=$a; done
case "$tool" in
scp)
	case "$*" in
	*:aii-native-*.out*) { said; printf '%%s' "${STUB_SUITE_LOG:-}"; } > "$last"; exit 0 ;;
	*:aii-native-*.qualification.json*) [ -n "${STUB_QUAL_RECEIPT:-}" ] || exit 1; printf '%%s' "$STUB_QUAL_RECEIPT" > "$last"; exit 0 ;;
	*) for a in "$@"; do case "$a" in
		*.sh) cp "$a" %[2]q/sent.sh; basename "$a" >> %[2]q/names ;;
		*.tgz) cp "$a" %[2]q/sent.tgz; basename "$a" >> %[2]q/names ;;
		*.ps1) cp "$a" %[2]q/sent.ps1; basename "$a" >> %[2]q/names ;;
		esac; done
		case "$last" in *:aii-native-*/) d=${last#*:}; d=${d%%/}; for a in "$@"; do case "$a" in *.sh | *.tgz | *.ps1) cp "$a" %[3]q/"$d"/ ;; esac; done ;; esac
		exit "${STUB_SCP_RC:-0}" ;;
	esac ;;
ssh)
	# The run's own folder is made on the host and says nothing (the transport's
	# exit under test is the run's call's, STUB_LAUNCH_RC); a call that removes a
	# folder of the run's names removes that one and says so.
	case "$last" in
	mkdir\ *) mkdir %[3]q/"${last#mkdir }" || exit 1; exit 0 ;;
	*Remove-Item* | *"rm -rf "*) d=$(printf '%%s' "$last" | grep -o 'aii-native-[0-9a-f]*-[0-9a-f]*' | head -n 1)
		[ -n "$d" ] && rm -rf %[3]q/"$d" && [ ! -e %[3]q/"$d" ] && echo "NATIVE_STAGE_REMOVED $d"; exit 0 ;;
	esac
	said; printf '%%s' "${STUB_LAUNCH_OUT:-}" | sed "s/@TASK@/$(task)/g"; exit "${STUB_LAUNCH_RC:-0}" ;;
esac
exit 9
`, f.calls, f.sent, f.host)
	realTee, err := exec.LookPath("tee")
	if err != nil {
		t.Skip("no tee")
	}
	realGrep, err := exec.LookPath("grep")
	if err != nil {
		t.Skip("no grep")
	}
	realAwk, err := exec.LookPath("awk")
	if err != nil {
		t.Skip("no awk")
	}
	realOd, err := exec.LookPath("od")
	if err != nil {
		t.Skip("no od")
	}

	tee := fmt.Sprintf("#!/bin/sh\nprintf 'tee SSHPASS=%%s WINDOWS_VM_PASSWORD=%%s MAC_STUDIO_PASSWORD=%%s mac_pw=%%s win_pw=%%s pw=%%s\\n' \"${SSHPASS+set}\" \"${WINDOWS_VM_PASSWORD+set}\" \"${MAC_STUDIO_PASSWORD+set}\" \"${mac_pw+set}\" \"${win_pw+set}\" \"${pw+set}\" >> %[1]q\n"+
		"if [ -n \"${STUB_QUAL_LINE_FAILS:-}\" ]; then t=$(mktemp) || exit 9; cat > \"$t\"; if grep -q '^qualification host=' \"$t\"; then rm -f \"$t\"; echo refused >> %[1]q.qual-refused; exit 1; fi; %[2]q \"$@\" < \"$t\"; rc=$?; rm -f \"$t\"; exit $rc; fi\n"+
		"exec %[2]q \"$@\"\n", f.teeLog, realTee)

	startFails := "case \"$*\" in *native-windows-start.txt*) if [ -n \"${STUB_START_READ_FAILS:-}\" ]; then %[1]q \"$@\"; exit 2; fi ;; esac\n"
	grep := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *'^NATIVE_EXIT='*) if [ -n \"${STUB_GREP_EXIT_FAILS:-}\" ]; then %[1]q \"$@\"; exit 2; fi ;; esac\n"+startFails+"exec %[1]q \"$@\"\n", realGrep)

	awk := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *'native invocation='*) if [ -n \"${STUB_AWK_INVOCATION_FAILS:-}\" ]; then %[1]q \"$@\"; exit 2; fi ;; esac\n"+startFails+"exec %[1]q \"$@\"\n", realAwk)

	realHash, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("no sha256sum")
	}
	hash := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *native-windows.qualification.json*) if [ -n \"${STUB_QUAL_HASH_FAILS:-}\" ]; then exit 1; fi\n  if [ -n \"${STUB_QUAL_HASH_LIES:-}\" ]; then %[1]q \"$@\"; exit 1; fi ;; esac\nexec %[1]q \"$@\"\n", realHash)
	od := fmt.Sprintf("#!/bin/sh\nprintf 'od mac_pw=%%s win_pw=%%s pw=%%s SSHPASS=%%s MAC_STUDIO_PASSWORD=%%s WINDOWS_VM_PASSWORD=%%s\\n' \"${mac_pw+set}\" \"${win_pw+set}\" \"${pw+set}\" \"${SSHPASS+set}\" \"${MAC_STUDIO_PASSWORD+set}\" \"${WINDOWS_VM_PASSWORD+set}\" >> %q\nexec %q \"$@\"\n", f.odLog, realOd)
	for name, body := range map[string]string{"sshpass": sshpass, "tee": tee, "grep": grep, "awk": awk, "od": od, "sha256sum": hash} {
		if err := os.WriteFile(filepath.Join(f.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	suite := "#!/bin/sh\ngo test -json ./... || exit $?\necho NATIVE_SUITE_RAN\n"
	if err := os.WriteFile(filepath.Join(f.repo, "test", "native-suite.sh"), []byte(suite), 0o755); err != nil {
		t.Fatal(err)
	}
	gitEnv := append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CEILING_DIRECTORIES="+filepath.Dir(f.repo))
	for _, args := range [][]string{{"add", "test/native-suite.sh"}, {"commit", "-q", "-m", "suite"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = f.repo, gitEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return f
}

func (f boundFixture) runIn(t *testing.T, host, dir string, more ...string) (int, string) {
	t.Helper()
	cmd := exec.Command("sh", "test/native-run.sh", host, dir)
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

var (
	windowsTaskOK = "STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n"
	windowsSuite  = "STUB_SUITE_LOG=native session=1 interactive=True\ngo version go1.27.3 windows/amd64\nNATIVE_EXIT=0\n"
)

var invocationField = regexp.MustCompile(`invocation=([0-9a-f]{16}) `)

func recordOf(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "native.log"))
	if err != nil {
		t.Fatal(err)
	}
	var recs []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(l, "native host=") {
			recs = append(recs, l)
		}
	}
	if len(recs) != 1 {
		t.Fatalf("native.log holds %d record lines, want 1:\n%s", len(recs), raw)
	}
	return recs[0]
}

func TestNativeRunBoundPositive(t *testing.T) {
	f := newBoundFixture(t)
	dir := t.TempDir()
	if code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1"); code != 0 {
		t.Fatalf("windows: exit=%d, want 0\n%s", code, out)
	}
	if !strings.Contains(recordOf(t, dir), " exit=0 ") {
		t.Fatalf("windows: the record does not say exit=0")
	}
	dir = t.TempDir()
	if code, out := f.runIn(t, "mac", dir, "STUB_LAUNCH_OUT=go version go1.27.3 darwin/arm64\nNATIVE_EXIT=0\n", "STUB_ECHO_INVOCATION=1"); code != 0 {
		t.Fatalf("mac: exit=%d, want 0\n%s", code, out)
	}
}

func TestNativeRunStagesEachAttemptUnderItsOwnNames(t *testing.T) {
	f := newBoundFixture(t)
	var seen []string
	for i := 0; i < 2; i++ {
		dir := t.TempDir()
		_ = os.Remove(filepath.Join(f.sent, "names"))
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1")
		if code != 0 {
			t.Fatalf("run %d: exit=%d\n%s", i+1, code, out)
		}
		m := invocationField.FindStringSubmatch(recordOf(t, dir))
		if m == nil {
			t.Fatalf("run %d: the record names no invocation", i+1)
		}
		raw, err := os.ReadFile(filepath.Join(f.sent, "names"))
		if err != nil {
			t.Fatal(err)
		}
		names := strings.Fields(string(raw))
		if len(names) != 3 {
			t.Fatalf("run %d: %d uploads (%v), want the script, the archive and the launcher", i+1, len(names), names)
		}
		ps1, err := os.ReadFile(filepath.Join(f.sent, "sent.ps1"))
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`(?m)^\$name = "[^"]*` + m[1] + `"`).Match(ps1) {
			t.Errorf("run %d: the launcher's task is not named for the invocation %s", i+1, m[1])
		}

		rawCalls, err := os.ReadFile(f.calls)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(f.calls)
		var places []string
		for _, c := range strings.Split(strings.TrimSpace(string(rawCalls)), "\n") {
			c = strings.SplitN(c, " | ", 2)[0]
			fields := strings.Fields(c)
			switch {
			case strings.Contains(c, " scp ") && strings.Contains(c, ".out"):
				for _, a := range fields {
					if strings.Contains(a, ":") && strings.Contains(a, ".out") {
						places = append(places, "pull "+a)
					}
				}
			case strings.Contains(c, " scp "):
				places = append(places, "upload to "+fields[len(fields)-1])
			case strings.Contains(c, " ssh "):
				places = append(places, "launch "+c[strings.LastIndex(c, "fixture@win.example.invalid")+len("fixture@win.example.invalid"):])
			}
		}
		if len(places) < 3 {
			t.Fatalf("run %d: the stub saw %d places, want an upload, a launch and a pull: %v", i+1, len(places), places)
		}
		for _, p := range places {
			if !strings.Contains(p, m[1]) {
				t.Errorf("run %d: %s does not name the invocation %s", i+1, p, m[1])
			}
		}
		sh, err := os.ReadFile(filepath.Join(f.sent, "sent.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`tar -C [^ ]*` + m[1]).Match(sh) {
			t.Errorf("run %d: the uploaded script does not unpack into a folder of the invocation %s", i+1, m[1])
		}
		seen = append(seen, names...)
	}
	if len(seen) != 6 {
		t.Fatalf("%d uploads across the two runs, want 6", len(seen))
	}
}

func TestNativeRunCountsOnlyItsOwnTaskEndedWell(t *testing.T) {
	f := newBoundFixture(t)
	for _, tc := range []struct{ name, out string }{
		{"the task failed though the launcher ended 0", "NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=1\n"},
		{"the start and end are another task's", "NATIVE_STARTED task=AII-Native-other\nNATIVE_TASK_ENDED task=AII-Native-other result=0\n"},
		{"two starts", "NATIVE_STARTED task=@TASK@\nNATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n"},
		{"an end with no result", "NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			code, out := f.runIn(t, "windows", dir, "STUB_LAUNCH_OUT="+tc.out, windowsSuite, "STUB_ECHO_INVOCATION=1")
			if code != 2 || !strings.Contains(recordOf(t, dir), " exit=2 ") {
				t.Fatalf("exit=%d, want 2 recorded\n%s", code, out)
			}
		})
	}
}

func TestNativeRunCountsNoTraceOverAFailedTransport(t *testing.T) {
	f := newBoundFixture(t)
	dir := t.TempDir()
	code, out := f.runIn(t, "mac", dir, "STUB_LAUNCH_OUT=go version go1.27.3 darwin/arm64\nNATIVE_EXIT=0\n", "STUB_LAUNCH_RC=255", "STUB_ECHO_INVOCATION=1")
	if code != 2 || !strings.Contains(recordOf(t, dir), " exit=2 ") {
		t.Fatalf("exit=%d, want 2 recorded\n%s", code, out)
	}
}

func TestNativeRunTakesExactlyOneInvocationRecord(t *testing.T) {
	f := newBoundFixture(t)
	dir := t.TempDir()
	other := "native invocation=0123456789abcdef archive=" + strings.Repeat("0", 64) + " commit=" + strings.Repeat("0", 40) + "\n"
	code, out := f.runIn(t, "windows", dir, windowsTaskOK, "STUB_SUITE_LOG="+other+strings.TrimPrefix(windowsSuite, "STUB_SUITE_LOG="), "STUB_ECHO_INVOCATION=1")
	if code != 2 {
		t.Fatalf("exit=%d, want 2: the log holds another invocation's record too\n%s", code, out)
	}
}

func TestNativeRunKeepsEveryReadersAndItsRecordsExit(t *testing.T) {
	f := newBoundFixture(t)
	t.Run("the exit's reader fails after its line", func(t *testing.T) {
		dir := t.TempDir()
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_GREP_EXIT_FAILS=1")
		if code != 2 || !strings.Contains(recordOf(t, dir), " exit=2 ") {
			t.Fatalf("exit=%d, want 2 recorded\n%s", code, out)
		}
	})
	t.Run("the invocation's reader fails after its count", func(t *testing.T) {
		dir := t.TempDir()
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1", "STUB_AWK_INVOCATION_FAILS=1")
		if code != 2 || !strings.Contains(recordOf(t, dir), " exit=2 ") {
			t.Fatalf("exit=%d, want 2 recorded\n%s", code, out)
		}
	})
	t.Run("the record cannot be written", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "native.log"), 0o755); err != nil {
			t.Fatal(err)
		}
		code, out := f.runIn(t, "windows", dir, windowsTaskOK, windowsSuite, "STUB_ECHO_INVOCATION=1")
		if code != 2 {
			t.Fatalf("exit=%d, want 2: the run's record was not written\n%s", code, out)
		}
	})
}

func TestNativeRunHandsThePasswordToTheTransportAlone(t *testing.T) {
	f := newBoundFixture(t)
	t.Run("linux", func(t *testing.T) {
		_ = os.Remove(f.goEnv)
		code, out := f.runIn(t, "linux", t.TempDir(), "SSHPASS=fixture-password")
		if code != 0 {
			t.Fatalf("exit=%d, want 0: the Linux path ran its suite and its report\n%s", code, out)
		}
		raw, err := os.ReadFile(f.goEnv)
		if err != nil {
			t.Fatalf("go was never run: %v\n%s", err, out)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		reached := map[string]bool{}
		for _, l := range lines {
			if strings.HasPrefix(l, "test -json ./...") {
				reached["the suite"] = true
			}
			if strings.HasPrefix(l, "run ./test/skipreport") {
				reached["the report"] = true
			}
			if strings.Contains(l, "=set") {
				t.Errorf("a go on the Linux path was handed a remote password: %s", l)
			}
		}
		for _, m := range []string{"the suite", "the report"} {
			if !reached[m] {
				t.Errorf("the Linux path did not reach %s:\n%s", m, raw)
			}
		}
	})
	t.Run("a failed upload", func(t *testing.T) {
		_ = os.Remove(f.teeLog)
		code, out := f.runIn(t, "windows", t.TempDir(), "STUB_SCP_RC=1")
		if code != 2 {
			t.Fatalf("exit=%d, want 2\n%s", code, out)
		}
		raw, err := os.ReadFile(f.teeLog)
		if err != nil {
			t.Fatalf("the failure was not recorded through tee: %v\n%s", err, out)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if strings.Contains(l, "=set") {
				t.Errorf("the record of a failed upload was written with a remote password in hand: %s", l)
			}
		}
	})
}
