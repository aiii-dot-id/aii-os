package test

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// B4/private-tmp: every test/native-run.sh invocation must stage its tarball,
// remote script, launcher, and Linux work tree inside its own private (0700)
// unique staging directory under TMPDIR, cleaned up on exit without colliding
// with or removing a concurrent invocation's directory, and never writing to
// fixed shared /tmp/aii-native-<rev>.* paths.
func TestNativeRunUsesPrivateUniqueStagingPerInvocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native-run.sh runs on Unix hosts")
	}
	for _, tool := range []string{"sh", "git", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "test"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"native-run.sh", "toolchain.sh", "native-judge.sh"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "test", name), body, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Stub native-suite.sh records its work dir and parent stage dir, enforces
	// overlap between two concurrent invocations via barrier files, and checks
	// that its own tree stays intact after the peer invocation exits.
	stubSuite := `#!/bin/sh
set -u
work=$(pwd)
stage=$(dirname "$work")
printf '%s\n' "$work" > "$EVIDENCE_DIR/work.path"
printf '%s\n' "$stage" > "$EVIDENCE_DIR/stage.path"
if [ "$(uname -s)" = Darwin ]; then
	stat -f '%Lp' "$stage" > "$EVIDENCE_DIR/stage.mode" 2>/dev/null || echo unknown > "$EVIDENCE_DIR/stage.mode"
else
	stat -c '%a' "$stage" > "$EVIDENCE_DIR/stage.mode" 2>/dev/null || echo unknown > "$EVIDENCE_DIR/stage.mode"
fi
if [ "${RUN_ID:-}" = slow ]; then
	: > "$BARRIER_DIR/slow_entered"
	i=0
	while [ ! -e "$BARRIER_DIR/fast_exited" ] && [ "$i" -lt 100 ]; do
		sleep 0.05
		i=$((i + 1))
	done
	if [ ! -e "$BARRIER_DIR/fast_exited" ]; then
		echo "BARRIER_TIMEOUT_SLOW" >&2
		exit 1
	fi
	if [ ! -f "$work/test/native-suite.sh" ] || [ ! -d "$stage" ]; then
		echo "PEER_CLEANUP_DAMAGED_SLOW_STAGE" >&2
		exit 1
	fi
elif [ "${RUN_ID:-}" = fast ]; then
	i=0
	while [ ! -e "$BARRIER_DIR/slow_entered" ] && [ "$i" -lt 100 ]; do
		sleep 0.05
		i=$((i + 1))
	done
	if [ ! -e "$BARRIER_DIR/slow_entered" ]; then
		echo "BARRIER_TIMEOUT_FAST" >&2
		exit 1
	fi
fi
echo '{"Action":"pass","Package":"example/p","Test":"TestStub"}'
exit 0
`
	if err := os.WriteFile(filepath.Join(repo, "test", "native-suite.sh"), []byte(stubSuite), 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake go binary answers `go version` and `go run./test/skipreport...`.
	binDir := t.TempDir()
	fakeGo := filepath.Join(binDir, "go")
	if err := os.WriteFile(fakeGo, []byte("#!/bin/sh\nif [ \"${1:-}\" = version ]; then echo 'go version go1.27.3 linux/amd64'; fi\nif [ \"${1:-} ${2:-}\" = \"run ./test/skipreport\" ]; then echo 'SKIPREPORT_JUDGED fails=0 damaged=0'; fi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	gitEnv := append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(repo),
	)
	if out, err := func() ([]byte, error) {
		c := exec.Command("git", "init", "-q")
		c.Dir, c.Env = repo, gitEnv
		return c.CombinedOutput()
	}(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}

	// Mint a unique scratch commit and exclusively create (O_CREATE|O_EXCL)
	// sentinel files at the legacy /tmp/aii-native-<rev>.* paths so this
	// invocation demonstrably owns every path registered for cleanup and
	// proves the runner never overwrites or removes pre-existing files there.
	var rev, sentinelBody string
	var fixedPaths []string
	var ownedSentinels []string
	for attempt := 0; attempt < 8; attempt++ {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			t.Fatal(err)
		}
		nonce := hex.EncodeToString(rnd[:])
		if err := os.WriteFile(filepath.Join(repo, "nonce.txt"), []byte(nonce+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		commitArgs := []string{"commit", "-q", "-m", "fixture " + nonce}
		if attempt > 0 {
			commitArgs = []string{"commit", "-q", "--amend", "-m", "fixture " + nonce}
		}
		for _, args := range [][]string{{"add", "-A"}, commitArgs} {
			c := exec.Command("git", args...)
			c.Dir, c.Env = repo, gitEnv
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		revOut, err := exec.Command("git", "-C", repo, "rev-parse", "--short", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		candRev := strings.TrimSpace(string(revOut))
		candPaths := []string{
			fmt.Sprintf("/tmp/aii-native-%s.tgz", candRev),
			fmt.Sprintf("/tmp/aii-native-%s.sh", candRev),
			fmt.Sprintf("/tmp/aii-native-%s.ps1", candRev),
		}
		body := "pre-existing-sentinel-" + nonce + "\n"
		var created []string
		collided := false
		for _, p := range candPaths {
			f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				if os.IsExist(err) {
					collided = true
					break
				}
				for _, cp := range created {
					_ = os.Remove(cp)
				}
				t.Fatalf("create sentinel %s: %v", p, err)
			}
			_, werr := f.WriteString(body)
			cerr := f.Close()
			created = append(created, p)
			if werr != nil || cerr != nil {
				for _, cp := range created {
					_ = os.Remove(cp)
				}
				t.Fatalf("write sentinel %s: write=%v close=%v", p, werr, cerr)
			}
		}
		if collided {
			for _, cp := range created {
				_ = os.Remove(cp)
			}
			continue
		}
		rev = candRev
		sentinelBody = body
		fixedPaths = candPaths
		ownedSentinels = created
		break
	}
	if len(ownedSentinels) != 3 {
		t.Fatal("failed to allocate exclusive sentinel paths for fresh scratch commit")
	}
	t.Cleanup(func() {
		for _, p := range ownedSentinels {
			_ = os.Remove(p)
		}
	})

	sharedTmp := t.TempDir()
	barrierDir := t.TempDir()
	evSlow := t.TempDir()
	evFast := t.TempDir()

	baseEnv := []string{
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"AII_GO=" + fakeGo,
		"TMPDIR=" + sharedTmp,
		"BARRIER_DIR=" + barrierDir,
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(repo),
	}

	var wg sync.WaitGroup
	var slowErr, fastErr error
	var slowOut, fastOut []byte

	wg.Add(1)
	go func() {
		defer wg.Done()
		cmd := exec.Command("sh", "test/native-run.sh", "linux", evSlow)
		cmd.Dir = repo
		cmd.Env = append(baseEnv, "RUN_ID=slow", "EVIDENCE_DIR="+evSlow)
		slowOut, slowErr = cmd.CombinedOutput()
	}()

	cmdFast := exec.Command("sh", "test/native-run.sh", "linux", evFast)
	cmdFast.Dir = repo
	cmdFast.Env = append(baseEnv, "RUN_ID=fast", "EVIDENCE_DIR="+evFast)
	fastOut, fastErr = cmdFast.CombinedOutput()
	// Signal slow invocation that fast has completely exited and run its cleanup.
	if err := os.WriteFile(filepath.Join(barrierDir, "fast_exited"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	if fastErr != nil {
		t.Fatalf("fast invocation failed: %v\n%s", fastErr, fastOut)
	}
	if slowErr != nil {
		t.Fatalf("slow invocation failed: %v\n%s", slowErr, slowOut)
	}

	// 1. Neither invocation may overwrite or remove pre-existing files at the
	// legacy /tmp/aii-native-<rev>.* paths.
	for _, p := range fixedPaths {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("pre-existing sentinel %s missing or unreadable: %v", p, err)
			continue
		}
		if string(got) != sentinelBody {
			t.Errorf("native-run.sh overwrote pre-existing sentinel %s", p)
		}
	}

	// 2. Each invocation must have its own distinct 0700 staging dir under TMPDIR.
	readTrim := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		return strings.TrimSpace(string(b))
	}
	slowStage := readTrim(filepath.Join(evSlow, "stage.path"))
	fastStage := readTrim(filepath.Join(evFast, "stage.path"))
	slowWork := readTrim(filepath.Join(evSlow, "work.path"))
	fastWork := readTrim(filepath.Join(evFast, "work.path"))
	slowMode := readTrim(filepath.Join(evSlow, "stage.mode"))
	fastMode := readTrim(filepath.Join(evFast, "stage.mode"))

	if slowStage == fastStage || slowWork == fastWork {
		t.Fatalf("concurrent invocations reused staging/work dirs: slow=(%q,%q) fast=(%q,%q)", slowStage, slowWork, fastStage, fastWork)
	}
	for label, stage := range map[string]string{"slow": slowStage, "fast": fastStage} {
		rel, err := filepath.Rel(sharedTmp, stage)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			t.Errorf("%s stage dir %q is not strictly inside TMPDIR %q", label, stage, sharedTmp)
		}
	}
	if slowMode != "700" || fastMode != "700" {
		t.Errorf("stage dir permissions = (slow=%q, fast=%q), want (700, 700)", slowMode, fastMode)
	}

	// 3. Both private staging directories must be cleaned up after exit.
	entries, err := os.ReadDir(sharedTmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("leftover entries in TMPDIR after both runs exited: %v", names)
	}

	// 4. An early-exit failure after staging still cleans up its private stage dir.
	evErr := t.TempDir()
	cmdErr := exec.Command("sh", "test/native-run.sh", "unsupported-host", evErr)
	cmdErr.Dir = repo
	cmdErr.Env = baseEnv
	errOut, errRun := cmdErr.CombinedOutput()
	if ee, ok := errRun.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
		t.Fatalf("unsupported-host exit = %v (want 2)\n%s", errRun, errOut)
	}
	entriesAfterErr, err := os.ReadDir(sharedTmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesAfterErr) != 0 {
		t.Errorf("leftover entries in TMPDIR after failed run: %d", len(entriesAfterErr))
	}

	// 5. --scripts-only keeps writing into the caller's evidence dir without touching /tmp or TMPDIR.
	evDry := t.TempDir()
	cmdDry := exec.Command("sh", "test/native-run.sh", "--scripts-only", "windows", evDry)
	cmdDry.Dir = repo
	cmdDry.Env = baseEnv
	dryOut, dryErr := cmdDry.CombinedOutput()
	if ee, ok := dryErr.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Fatalf("--scripts-only exit = %v (want 3)\n%s", dryErr, dryOut)
	}
	for _, f := range []string{"aii-native-" + rev + ".sh", "aii-native-" + rev + ".ps1"} {
		if _, err := os.Stat(filepath.Join(evDry, f)); err != nil {
			t.Errorf("--scripts-only missing %s: %v", f, err)
		}
	}
	for _, p := range fixedPaths {
		got, err := os.ReadFile(p)
		if err != nil || string(got) != sentinelBody {
			t.Errorf("--scripts-only disturbed pre-existing sentinel %s: err=%v", p, err)
		}
	}
	entriesAfterDry, err := os.ReadDir(sharedTmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesAfterDry) != 0 {
		t.Errorf("--scripts-only left %d entries in TMPDIR", len(entriesAfterDry))
	}
}
