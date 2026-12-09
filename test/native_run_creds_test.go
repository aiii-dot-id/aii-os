package test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// H5/runner-shell: test/native-run.sh must read remote host credentials
// strictly from the caller's environment (never sourcing, grepping, or
// eval'ing /root/.bashrc or any shell startup file), must fail closed with
// exit 2 naming the missing variable when credentials are unset, and must
// pass caller-provided passwords verbatim without shell evaluation.
func TestNativeRunReadsRemoteCredentialsFromEnvNotShellStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native-run.sh runs on Unix hosts")
	}
	for _, tool := range []string{"sh", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}

	origScript, err := os.ReadFile("native-run.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"/root/.bashrc", ".bashrc", "creds()"} {
		if strings.Contains(string(origScript), forbidden) {
			t.Errorf("test/native-run.sh still references shell-startup credential loader %q", forbidden)
		}
	}

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"toolchain.sh", "native-judge.sh"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "test", name), body, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Point any legacy /root/.bashrc reference inside the temp copy at a
	// synthetic startup file containing a command-injection marker so the
	// control never reads the host's real /root/.bashrc and catches eval'd
	// startup files on unmodified main.
	markerDir := t.TempDir()
	marker := filepath.Join(markerDir, "eval-pwned")
	fakeBashrc := filepath.Join(markerDir, "fake.bashrc")
	bashrcBody := fmt.Sprintf(
		"export MAC_STUDIO_USERNAME=from-bashrc\n"+
			"export MAC_STUDIO_PASSWORD=\"$(touch %s)\"\n"+
			"export WINDOWS_VM_USERNAME=from-bashrc\n"+
			"export WINDOWS_VM_PASSWORD=\"$(touch %s)\"\n",
		marker, marker,
	)
	if err := os.WriteFile(fakeBashrc, []byte(bashrcBody), 0o600); err != nil {
		t.Fatal(err)
	}
	rewritten := strings.ReplaceAll(string(origScript), "/root/.bashrc", fakeBashrc)
	// Confine any legacy fixed /tmp staging paths (before B4/private-tmp lands)
	// inside a test-owned TempDir so this credential test never writes to /tmp.
	legacyTmp := t.TempDir()
	rewritten = strings.ReplaceAll(rewritten, "/tmp/aii-native-", filepath.Join(legacyTmp, "aii-native-"))
	if err := os.WriteFile(filepath.Join(repo, "test", "native-run.sh"), []byte(rewritten), 0o755); err != nil {
		t.Fatal(err)
	}

	// Stub go and sshpass on PATH so no real SSH or network connection is made.
	binDir := t.TempDir()
	fakeGo := filepath.Join(binDir, "go")
	if err := os.WriteFile(fakeGo, []byte("#!/bin/sh\ncase \"$1 $2 $3\" in \"run ./test/nativeprebuilt build\") mkdir prebuilt && : > prebuilt/packages.txt && : > prebuilt/parts.txt && echo PREBUILT_MANIFEST_SHA256="+strings.Repeat("a", 64)+"; exit $? ;; \"run ./test/nativeprebuilt convert\") for a in \"$@\"; do p=${l:-}; l=$a; done; cp \"$p\" \"$l\"; exit $? ;; esac\necho 'go version go1.27.3 linux/amd64'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	captureDir := t.TempDir()
	sshpassLog := filepath.Join(captureDir, "sshpass.log")
	sshpassPass := filepath.Join(captureDir, "sshpass.pass")
	// The run's first call makes its own folder on the host (native-run.sh staged()): that one succeeds, so the
	// next, the upload to that folder, is the call that fails 7.
	stubSSHPass := fmt.Sprintf(`#!/bin/sh
printf '%%s' "${SSHPASS:-}" > %q
printf '%%s\n' "$*" >> %q
case "$*" in *" mkdir aii-native-"*) exit 0 ;; esac
exit 7
`, sshpassPass, sshpassLog)
	if err := os.WriteFile(filepath.Join(binDir, "sshpass"), []byte(stubSSHPass), 0o755); err != nil {
		t.Fatal(err)
	}

	gitEnv := append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(repo),
	)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = repo, gitEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	sharedTmp := t.TempDir()
	// The remote client checks the host's key against one named file
	// (remote_ssh); the stubbed hosts here are given one.
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("win.example.invalid ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFixtureKeyNotARealKey000000000000000000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseEnv := []string{
		"AII_NATIVE_KNOWN_HOSTS=" + knownHosts,
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"AII_GO=" + fakeGo,
		"TMPDIR=" + sharedTmp,
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(repo),
	}

	// 1. Missing env credentials must fail closed with exit 2 without reading
	//    fakeBashrc, executing the eval marker, or invoking sshpass.
	for _, tc := range []struct {
		host      string
		hostEnv   string
		missingRe string
	}{
		{"mac", "MAC_STUDIO_HOST=mac.example.invalid", "MAC_STUDIO_USERNAME"},
		{"windows", "WINDOWS_VM_HOST=win.example.invalid", "WINDOWS_VM_USERNAME"},
	} {
		t.Run("refuses_missing_env_"+tc.host, func(t *testing.T) {
			_ = os.Remove(sshpassLog)
			_ = os.Remove(sshpassPass)
			_ = os.Remove(marker)
			ev := t.TempDir()
			cmd := exec.Command("sh", "test/native-run.sh", tc.host, ev)
			cmd.Dir = repo
			cmd.Env = append(baseEnv, tc.hostEnv)
			out, err := cmd.CombinedOutput()
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Errorf("%s executed command embedded in startup shell file (%s created)", tc.host, marker)
			}
			if _, statErr := os.Stat(sshpassLog); statErr == nil {
				t.Errorf("%s invoked sshpass despite missing env credentials (read startup shell file?)", tc.host)
			}
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 2 {
				t.Fatalf("%s exit = %v, want exit 2\n%s", tc.host, err, out)
			}
			if !strings.Contains(string(out), tc.missingRe) {
				t.Errorf("%s refusal did not name missing %s:\n%s", tc.host, tc.missingRe, out)
			}
		})
	}

	// 2. Caller-provided env credentials with shell metacharacters are passed
	//    verbatim through SSHPASS without eval.
	for _, tc := range []struct {
		host   string
		env    []string
		target string
		pass   string
	}{
		{
			host: "mac",
			env: []string{
				"MAC_STUDIO_HOST=mac.example.invalid",
				"MAC_STUDIO_USERNAME=alice",
				"MAC_STUDIO_PASSWORD=p$w;d$(touch " + marker + ")",
			},
			target: "alice@mac.example.invalid:",
			pass:   "p$w;d$(touch " + marker + ")",
		},
		{
			host: "windows",
			env: []string{
				"WINDOWS_VM_HOST=win.example.invalid",
				"WINDOWS_VM_USERNAME=bob",
				"WINDOWS_VM_PASSWORD=w$p;q$(touch " + marker + ")",
			},
			target: "bob@win.example.invalid:",
			pass:   "w$p;q$(touch " + marker + ")",
		},
	} {
		t.Run("accepts_env_verbatim_"+tc.host, func(t *testing.T) {
			_ = os.Remove(sshpassLog)
			_ = os.Remove(sshpassPass)
			_ = os.Remove(marker)
			ev := t.TempDir()
			cmd := exec.Command("sh", "test/native-run.sh", tc.host, ev)
			cmd.Dir = repo
			cmd.Env = append(baseEnv, tc.env...)
			out, err := cmd.CombinedOutput()
			// Stub sshpass exits 7 on scp, causing native-run.sh to exit 2 cleanly.
			if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
				t.Fatalf("%s with stub sshpass exit = %v, want 2\n%s", tc.host, err, out)
			}
			if _, statErr := os.Stat(marker); statErr == nil {
				t.Errorf("%s evaluated shell metacharacters in password (%s created)", tc.host, marker)
			}
			gotPass, err := os.ReadFile(sshpassPass)
			if err != nil {
				t.Fatalf("%s did not invoke sshpass with env credentials: %v\n%s", tc.host, err, out)
			}
			if string(gotPass) != tc.pass {
				t.Errorf("%s SSHPASS = %q, want verbatim %q", tc.host, string(gotPass), tc.pass)
			}
			gotArgs, err := os.ReadFile(sshpassLog)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(gotArgs), tc.target) {
				t.Errorf("%s scp args %q missing target %q", tc.host, string(gotArgs), tc.target)
			}
		})
	}

	// 3. --scripts-only requires no remote credentials.
	t.Run("scripts_only_needs_no_creds", func(t *testing.T) {
		ev := t.TempDir()
		cmd := exec.Command("sh", "test/native-run.sh", "--scripts-only", "windows", ev)
		cmd.Dir = repo
		cmd.Env = baseEnv
		out, err := cmd.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
			t.Fatalf("--scripts-only exit = %v, want 3\n%s", err, out)
		}
	})
}
