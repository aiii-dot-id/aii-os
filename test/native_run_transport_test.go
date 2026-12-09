package test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

type transportFixture struct {
	repo, calls, goEnv, knownHosts, sent string
	env                                  []string
}

func newTransportFixture(t *testing.T) transportFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("native-run.sh runs on Unix hosts")
	}
	for _, tool := range []string{"sh", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	f := transportFixture{repo: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(f.repo, "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"native-run.sh", "toolchain.sh", "native-judge.sh"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.repo, "test", name), body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitEnv := append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CEILING_DIRECTORIES="+filepath.Dir(f.repo))
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = f.repo, gitEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	work := t.TempDir()
	bin := filepath.Join(work, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	f.calls = filepath.Join(work, "sshpass.calls")
	f.goEnv = filepath.Join(work, "go.env")
	f.sent = filepath.Join(work, "sent")
	if err := os.Mkdir(f.sent, 0o755); err != nil {
		t.Fatal(err)
	}
	goStub := fmt.Sprintf("#!/bin/sh\nprintf '%%s | SSHPASS=%%s WINDOWS_VM_PASSWORD=%%s MAC_STUDIO_PASSWORD=%%s mac_pw=%%s win_pw=%%s pw=%%s\\n' \"$*\" \"${SSHPASS+set}\" \"${WINDOWS_VM_PASSWORD+set}\" \"${MAC_STUDIO_PASSWORD+set}\" \"${mac_pw+set}\" \"${win_pw+set}\" \"${pw+set}\" >> %q\ncase \"$1 $2 $3\" in \"run ./test/nativeprebuilt build\") mkdir prebuilt && : > prebuilt/packages.txt && : > prebuilt/parts.txt && echo PREBUILT_MANIFEST_SHA256="+strings.Repeat("a", 64)+"; exit $? ;; \"run ./test/nativeprebuilt convert\") for a in \"$@\"; do p=${l:-}; l=$a; done; cp \"$p\" \"$l\"; exit $? ;; esac\ncase \"$1 $2\" in \"run ./test/skipreport\") if [ -n \"${STUB_REPORT_REFUSES:-}\" ]; then echo SKIPREPORT_REFUSED; exit 1; fi; if [ -n \"${STUB_REPORT_DIES:-}\" ]; then exit 1; fi; if [ -n \"${STUB_REPORT_DAMAGED:-}\" ]; then echo 'SKIPREPORT_JUDGED fails=0 damaged=1'; exit 1; fi; [ -n \"${STUB_REPORT_SILENT:-}\" ] || echo 'SKIPREPORT_JUDGED fails=0 damaged=0' ;; esac\necho 'go version go1.27.3 linux/amd64'\n", f.goEnv)
	sshpassStub := fmt.Sprintf(`#!/bin/sh
printf '%%s | SSHPASS=%%s SSH_AUTH_SOCK=%%s SSH_ASKPASS=%%s\n' "$*" "${SSHPASS+set}" "${SSH_AUTH_SOCK+set}" "${SSH_ASKPASS+set}" >> %[1]q
said() { [ -z "${STUB_ECHO_INVOCATION:-}" ] || { sed -n 's/^echo "\(native invocation=[^"]*\)"$/\1/p' %[2]q/sent.sh; held=$(sha256sum %[2]q/sent.tgz | cut -c1-64)
	case "${STUB_HELD:-}" in missing) ;; other) echo "native archive held sha256=0000000000000000000000000000000000000000000000000000000000000000" ;; twice) echo "native archive held sha256=$held"; echo "native archive held sha256=$held" ;; *) echo "native archive held sha256=$held" ;; esac; }; }
tool=$2
for a in "$@"; do last=$a; done
case "$tool" in
scp)
	case "$*" in
	*:aii-native-*.out*) { said; printf '%%s' "${STUB_SUITE_LOG:-}"; } > "$last"; exit 0 ;;
	*) for a in "$@"; do case "$a" in *.sh) cp "$a" %[2]q/sent.sh ;; *.tgz) cp "$a" %[2]q/sent.tgz ;; *.ps1) cp "$a" %[2]q/sent.ps1 ;; esac; done; exit 0 ;;
	esac ;;
ssh)
	# The run's own folder is made on the host and says nothing; any other call
	# is the run's, and prints what the case gives, with @TASK@ the task the
	# uploaded launcher registers.
	case "$last" in mkdir\ *) exit 0 ;; esac
	said; printf '%%s' "${STUB_LAUNCH_OUT:-}" | sed "s/@TASK@/$(sed -n 's/^\$name = "\(.*\)"$/\1/p' %[2]q/sent.ps1 2>/dev/null | tr -d '\r')/g"; exit "${STUB_LAUNCH_RC:-0}" ;;
esac
exit 9
`, f.calls, f.sent)
	for name, body := range map[string]string{"go": goStub, "sshpass": sshpassStub} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.knownHosts = filepath.Join(work, "known_hosts")
	if err := os.WriteFile(f.knownHosts, []byte("win.example.invalid ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFixtureKeyNotARealKey000000000000000000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"AII_GO=" + filepath.Join(bin, "go"),
		"TMPDIR=" + t.TempDir(),
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(f.repo),
		"WINDOWS_VM_HOST=win.example.invalid", "WINDOWS_VM_USERNAME=fixture", "WINDOWS_VM_PASSWORD=fixture-password",
		"MAC_STUDIO_HOST=mac.example.invalid", "MAC_STUDIO_USERNAME=fixture", "MAC_STUDIO_PASSWORD=fixture-password",

		"SSH_AUTH_SOCK=" + filepath.Join(work, "never-made", "agent.sock"), "SSH_ASKPASS=" + filepath.Join(work, "never-made", "askpass"),
	}
	return f
}

func (f transportFixture) run(t *testing.T, host string, more ...string) (int, string, []string) {
	t.Helper()
	return f.runIn(t, t.TempDir(), host, more...)
}

func (f transportFixture) runIn(t *testing.T, dir, host string, more ...string) (int, string, []string) {
	t.Helper()
	cmd := exec.Command("sh", "test/native-run.sh", host, dir)
	cmd.Dir = f.repo
	cmd.Env = append(append([]string{}, f.env...), more...)
	out, err := cmd.CombinedOutput()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("exec native-run.sh: %v\n%s", err, out)
	}
	var calls []string
	if raw, err := os.ReadFile(f.calls); err == nil {
		calls = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	_ = os.Remove(f.calls)
	return code, string(out), calls
}

func TestNativeRunTrustsOneKeyAndOffersNone(t *testing.T) {
	f := newTransportFixture(t)
	for _, host := range []string{"windows", "mac"} {
		t.Run(host+" without a known-hosts file makes no call", func(t *testing.T) {
			code, out, calls := f.run(t, host)
			if code != 2 || len(calls) != 0 {
				t.Fatalf("exit=%d with %d call(s); want exit 2 and none\n%s\n%s", code, len(calls), out, strings.Join(calls, "\n"))
			}
			if !strings.Contains(out, "AII_NATIVE_KNOWN_HOSTS") {
				t.Errorf("the refusal does not name AII_NATIVE_KNOWN_HOSTS:\n%s", out)
			}
		})
		t.Run(host+" calls carry the strict, keyless options", func(t *testing.T) {
			_, out, calls := f.run(t, host, "AII_NATIVE_KNOWN_HOSTS="+f.knownHosts, "STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n")
			if len(calls) == 0 {
				t.Fatalf("no call was made\n%s", out)
			}
			for _, c := range calls {
				for _, want := range []string{"-F /dev/null", "StrictHostKeyChecking=yes", "UserKnownHostsFile=" + f.knownHosts,
					"GlobalKnownHostsFile=/dev/null", "UpdateHostKeys=no", "PubkeyAuthentication=no", "IdentityFile=none",
					"IdentityAgent=none", "SSH_AUTH_SOCK= ", "SSH_ASKPASS="} {
					if !strings.Contains(c+" ", want) {
						t.Errorf("a call lacks %q: %s", want, c)
					}
				}
				if strings.Contains(c, "StrictHostKeyChecking=no") || strings.HasSuffix(c, "SSH_ASKPASS=set") {
					t.Errorf("a call trusts any key or keeps a password helper: %s", c)
				}
			}
		})
	}
}

func TestNativeRunPullsOnlyFromATaskKnownToHaveEnded(t *testing.T) {
	f := newTransportFixture(t)
	kh := "AII_NATIVE_KNOWN_HOSTS=" + f.knownHosts
	pulled := func(calls []string) bool {
		for _, c := range calls {
			if strings.Contains(c, ":aii-native-") && strings.Contains(c, ".out ") {
				return true
			}
		}
		return false
	}
	for _, tc := range []struct{ name, out, rc string }{
		{"the connection dropped after the task ended", "NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n", "255"},
		{"the launcher ended 0 without the task's end", "NATIVE_STARTED task=@TASK@\nrunning 18:00:00Z\n", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, calls := f.run(t, "windows", kh, "STUB_LAUNCH_OUT="+tc.out, "STUB_LAUNCH_RC="+tc.rc,
				"STUB_SUITE_LOG=NATIVE_EXIT=0\n")
			if pulled(calls) {
				t.Errorf("the output was pulled:\n%s", strings.Join(calls, "\n"))
			}
			if code != 2 || !strings.Contains(out, "is not known to have ended") {
				t.Errorf("exit=%d; want 2 with the reason\n%s", code, out)
			}
		})
	}
	t.Run("a launcher that ended 0 after the task's end is pulled from", func(t *testing.T) {
		_, out, calls := f.run(t, "windows", kh, "STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n",
			"STUB_LAUNCH_RC=0", "STUB_SUITE_LOG=NATIVE_EXIT=0\n")
		if !pulled(calls) {
			t.Errorf("the output was not pulled:\n%s\n%s", strings.Join(calls, "\n"), out)
		}
	})
}

func TestNativeRunReadsBackWithARelativeEvidenceFolder(t *testing.T) {
	f := newTransportFixture(t)
	for _, dir := range []string{"ev-relative", filepath.Join(t.TempDir(), "ev-absolute")} {
		_ = os.Remove(f.goEnv)
		_, out, _ := f.runIn(t, dir, "windows", "AII_NATIVE_KNOWN_HOSTS="+f.knownHosts,
			"STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n", "STUB_LAUNCH_RC=0", "STUB_SUITE_LOG=NATIVE_EXIT=0\n")
		raw, err := os.ReadFile(f.goEnv)
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Split(string(raw), "\n")
		if !filepath.IsAbs(dir) {

			repo, err := filepath.EvalSymlinks(f.repo)
			if err != nil {
				t.Fatal(err)
			}
			dir = filepath.Join(repo, dir)
		}
		converted := false
		for _, c := range calls {
			if strings.Contains(c, "run ./test/nativeprebuilt convert ") && strings.Contains(c, " "+filepath.Join(dir, "native-windows.raw.out")+" "+filepath.Join(dir, "native-windows.log")+" ") {
				converted = true
			}
		}
		if !converted || strings.Contains(out, "could not be read back") {
			t.Errorf("%s: the output was not read back by the folder's absolute name:\n%s\n%s", dir, strings.Join(calls, "\n"), out)
		}

		for _, f := range []string{"native-windows.log", "native-windows.packages.txt", "native-windows.parts.txt"} {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				t.Errorf("%s: %v", dir, err)
			}
		}
		if want := "-plan " + filepath.Join(dir, "native-windows.packages.txt") + " -parts " + filepath.Join(dir, "native-windows.parts.txt") + " "; !strings.Contains(string(raw), want) {
			t.Errorf("%s: the read-back did not read the kept plan (%q):\n%s", dir, want, raw)
		}
	}
}

func TestNativeRunDropsThePasswordAfterTheLastTransfer(t *testing.T) {
	f := newTransportFixture(t)
	for _, host := range []string{"windows", "mac"} {
		t.Run(host, func(t *testing.T) {
			_ = os.Remove(f.goEnv)
			_, out, calls := f.run(t, host, "AII_NATIVE_KNOWN_HOSTS="+f.knownHosts,
				"STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n", "STUB_LAUNCH_RC=0",
				"STUB_SUITE_LOG=NATIVE_EXIT=0\n")
			for _, c := range calls {
				if !strings.Contains(c, "SSHPASS=set") {
					t.Errorf("a transfer was not handed the password: %s", c)
				}
			}
			raw, err := os.ReadFile(f.goEnv)
			if err != nil {
				t.Fatalf("go was not started after the transfers (%v):\n%s", err, out)
			}
			after := 0
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if !strings.Contains(line, "skipreport") {
					continue
				}
				after++
				for _, name := range []string{"SSHPASS", "WINDOWS_VM_PASSWORD", "MAC_STUDIO_PASSWORD"} {
					if strings.Contains(line, name+"=set") {
						t.Errorf("go, started after the last transfer, was handed %s: %s", name, line)
					}
				}
			}
			if after == 0 {
				t.Fatalf("the skip report's go was not started after the transfers:\n%s\n%s", raw, out)
			}
		})
	}
}

func TestNativeRunTellsThisInvocationFromAnother(t *testing.T) {
	f := newTransportFixture(t)
	kh := "AII_NATIVE_KNOWN_HOSTS=" + f.knownHosts
	launch := "STUB_LAUNCH_OUT=NATIVE_STARTED task=@TASK@\nNATIVE_TASK_ENDED task=@TASK@ result=0\n"
	head := exec.Command("git", "rev-parse", "HEAD")
	head.Dir = f.repo
	commit, err := head.Output()
	if err != nil {
		t.Fatal(err)
	}
	full := strings.TrimSpace(string(commit))
	for _, host := range []string{"windows", "mac"} {
		t.Run(host+": a log of another invocation does not count", func(t *testing.T) {
			other := "native invocation=0123456789abcdef archive=" + strings.Repeat("0", 64) + " commit=" + full + "\nNATIVE_EXIT=0\n"
			more := []string{kh, launch, "STUB_SUITE_LOG=" + other}
			if host == "mac" {
				more = []string{kh, "STUB_LAUNCH_OUT=" + other}
			}
			code, out, _ := f.run(t, host, more...)
			if code != 2 || !strings.Contains(out, "it is not this run's, and does not count") {
				t.Fatalf("exit=%d; want 2 with the reason\n%s", code, out)
			}
		})
		t.Run(host+": this invocation's log is bound to its archive and commit", func(t *testing.T) {
			more := []string{kh, launch, "STUB_ECHO_INVOCATION=1", "STUB_SUITE_LOG=NATIVE_EXIT=0\n"}
			if host == "mac" {
				more = []string{kh, "STUB_ECHO_INVOCATION=1", "STUB_LAUNCH_OUT=NATIVE_EXIT=0\n"}
			}
			_, out, _ := f.run(t, host, more...)
			if strings.Contains(out, "is not this run's") {
				t.Fatalf("this invocation's own log was refused:\n%s", out)
			}
			script, err := os.ReadFile(filepath.Join(f.sent, "sent.sh"))
			if err != nil {
				t.Fatal(err)
			}
			archive, err := os.ReadFile(filepath.Join(f.sent, "sent.tgz"))
			if err != nil {
				t.Fatal(err)
			}
			sum := fmt.Sprintf("%x", sha256.Sum256(archive))
			if !strings.Contains(string(script), `if [ "$sum" != "`+sum+`" ]; then echo "NATIVE_NOT_STARTED`) {
				t.Errorf("the remote script does not refuse an archive other than the one sent (%s):\n%s", sum, script)
			}
			want := regexp.MustCompile(`(?m)^native host=` + host + ` commit=` + full + ` .* invocation=[0-9a-f]{16} archive=` + sum + ` log=`)
			if !want.MatchString(out) {
				t.Errorf("native.log's line does not name the invocation and this archive (%s):\n%s", sum, out)
			}
		})
	}
}
