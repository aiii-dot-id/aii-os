//go:build linux

package test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheRootLinuxLaneAnswersItsTwoSkipsWithItsOwnRecord(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the lane runs the unprivileged stage only as root; as another account the two tests run themselves")
	}
	for _, tool := range []string{"sh", "git", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	root := repoRoot(t)
	bin := t.TempDir()
	report := filepath.Join(bin, "skipreport.real")
	gatetmp := filepath.Join(bin, "gatetmp.real")
	for out, pkg := range map[string]string{report: "./test/skipreport", gatetmp: "./test/gatetmp"} {
		build := exec.Command(goToolPath(), "build", "-o", out, pkg)
		build.Dir = root
		if o, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", pkg, err, o)
		}
	}
	repo := t.TempDir()
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"native-run.sh", "toolchain.sh", "native-judge.sh"} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		put("test/"+name, string(body))
	}
	const (
		probes = "TestCanStageBesideProbesTheRealDirectory"
		refuse = "TestCanStageBesideRefusesAnUnwritableDirectory"
		pkg    = "example.invalid/m/internal/updates"

		why = "this test does not run as root: root cannot observe what it checks, and nothing is handed to an unprivileged user; its evidence is the run as an ordinary account"
	)
	put("test/release_critical.txt", "internal/updates "+probes+" linux darwin\ninternal/updates "+refuse+" linux darwin\n")
	skip := func(name string) string {
		return `{"Action":"run","Package":"` + pkg + `","Test":"` + name + `"}
{"Action":"output","Package":"` + pkg + `","Test":"` + name + `","Output":"    unprivileged_test.go:24: ` + why + `\n"}
{"Action":"output","Package":"` + pkg + `","Test":"` + name + `","Output":"--- SKIP: ` + name + ` (0.00s)\n"}
{"Action":"skip","Package":"` + pkg + `","Test":"` + name + `","Elapsed":0}
`
	}
	put("test/native-suite.sh", "#!/bin/sh\ncat <<'EOF'\ngo version go1.27.3 linux/amd64\n"+`{"Action":"start","Package":"`+pkg+`"}`+"\n"+
		skip(probes)+skip(refuse)+`{"Action":"pass","Package":"`+pkg+`","Elapsed":0.1}`+"\nNATIVE_EXIT=0\nEOF\nexit 0\n")
	const closing = "unprivileged: PASS 2 top-level tests / 2 required entries across 1 packages, 0 skipped"

	put("test/run_unprivileged.sh", `#!/bin/sh
printf '%s %s %s\n' "$TMPDIR" "$(stat -c %a "$TMPDIR")" "$(dirname "$PWD")" > "$NATIVE_SEEN"
if [ "${NATIVE_STAGE:-}" = fail ]; then echo "unprivileged: FAIL ./internal/updates `+probes+`"; exit 1; fi
echo "unprivileged: PASS ./internal/updates `+probes+`"
[ "${NATIVE_STAGE:-}" = one ] || echo "unprivileged: PASS ./internal/updates `+refuse+`"
echo "`+closing+`"
# "kept": a stage begun in the root's ledger and never ended, so the root's removal is refused after this stage passed.
[ "${NATIVE_STAGE:-}" != kept ] || echo "begin wall" >> "$TMPDIR/.ledger" || exit 9
if [ "${NATIVE_STAGE:-}" = other ]; then
	r=$(sed 's/^native unprivileged commit=[0-9a-f]*/native unprivileged commit=0000000000000000000000000000000000000000/' "$NATIVE_REC") || exit 9
	printf '%s\n' "$r" > "$NATIVE_REC" || exit 9
fi
`)
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CEILING_DIRECTORIES="+filepath.Dir(repo))
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "fixture")

	fakeGo := filepath.Join(bin, "go")
	if err := os.WriteFile(fakeGo, []byte(`#!/bin/sh
case "${1:-} ${2:-}" in
	"version "*) echo 'go version go1.27.3 linux/amd64'; exit 0 ;;
	"build -o") case "${4:-}" in ./test/handover) : > "$3" && exit 0 ;; ./test/gatetmp) cp '`+gatetmp+`' "$3" && exit 0 ;; esac; exit 9 ;;
	"run ./test/skipreport") shift 2; exec '`+report+`' "$@" ;;
esac
exit 9
`), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, stage string) (int, string, string) {
		t.Helper()
		ev, parent, seen := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "seen")
		cmd := exec.Command("sh", "test/native-run.sh", "linux", ev)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "AII_GO="+fakeGo, "NATIVE_STAGE="+stage, "TMPDIR="+t.TempDir(), "AII_GATE_TMP_PARENT="+parent,
			"NATIVE_SEEN="+seen, "NATIVE_REC="+filepath.Join(ev, "native-linux.unprivileged.txt"))
		out, _ := cmd.CombinedOutput()
		code := cmd.ProcessState.ExitCode()
		skips, _ := os.ReadFile(filepath.Join(ev, "native-linux.skips.txt"))

		w, err := os.ReadFile(seen)
		f := strings.Fields(string(w))
		if err != nil || len(f) != 3 || filepath.Dir(f[0]) != parent || f[1] != "755" || strings.HasPrefix(f[0], f[2]+"/") {
			t.Errorf("the stage ran with %q (%v), want a 0755 TMPDIR directly below %s and not below the lane's stage", w, err, parent)
		}
		left, _ := os.ReadDir(parent)
		if kept := stage == "fail" || stage == "kept"; (len(left) == 1) != kept || len(left) > 1 {
			t.Errorf("%d folders left below the parent after stage %q, want %d", len(left), stage, map[bool]int{true: 1, false: 0}[kept])
		}
		return code, string(out), string(skips)
	}
	answered := func(name string) string {
		return "RELEASE_CRITICAL_ANSWERED internal/updates " + name + ": skipped here"
	}
	skipped := func(name string) string { return "RELEASE_CRITICAL_SKIPPED internal/updates " + name + ": " + why }
	t.Run("a record that passed both answers both, and the lane passes", func(t *testing.T) {
		code, out, skips := run(t, "whole")
		if code != 0 || !strings.Contains(skips, answered(probes)) || !strings.Contains(skips, answered(refuse)) || strings.Contains(skips, "RELEASE_CRITICAL_SKIPPED") {
			t.Errorf("exit %d, want 0 with both answered\nreport:\n%s\noutput:\n%s", code, skips, out)
		}
	})
	t.Run("a record that passed one leaves the other skipped", func(t *testing.T) {
		code, out, skips := run(t, "one")
		if code != 1 || !strings.Contains(skips, answered(probes)) || !strings.Contains(skips, skipped(refuse)) {
			t.Errorf("exit %d, want 1 with %s still skipped\nreport:\n%s\noutput:\n%s", code, refuse, skips, out)
		}
	})
	t.Run("a stage that failed answers nothing", func(t *testing.T) {
		code, out, skips := run(t, "fail")
		if code != 1 || !strings.Contains(out, "the unprivileged stage ended 1: its record answers nothing") || strings.Contains(skips, "RELEASE_CRITICAL_ANSWERED") ||
			!strings.Contains(skips, skipped(probes)) || !strings.Contains(skips, skipped(refuse)) {
			t.Errorf("exit %d, want 1 with both skipped\nreport:\n%s\noutput:\n%s", code, skips, out)
		}
	})
	t.Run("a stage that passed with a root that could not be removed answers nothing", func(t *testing.T) {
		code, out, skips := run(t, "kept")
		if code != 1 || !strings.Contains(out, "temporary root") || !strings.Contains(out, "is kept") ||
			!strings.Contains(out, "native unprivileged stage exit=1") || !strings.Contains(out, "its record answers nothing") ||
			strings.Contains(skips, "RELEASE_CRITICAL_ANSWERED") || !strings.Contains(skips, skipped(probes)) || !strings.Contains(skips, skipped(refuse)) {
			t.Errorf("exit %d, want 1 with the root kept and both skipped\nreport:\n%s\noutput:\n%s", code, skips, out)
		}
	})
	t.Run("a whole record of another commit is refused on its binding alone", func(t *testing.T) {
		code, out, skips := run(t, "other")
		if code != 2 || !strings.Contains(skips, "not bound to this run") || !strings.Contains(skips, "commit=0000000000000000000000000000000000000000") ||
			strings.Contains(skips, "RELEASE_CRITICAL_ANSWERED") || !strings.Contains(out, "SKIPREPORT_REFUSED") || !strings.Contains(out, "not bound to this run") {
			t.Errorf("exit %d, want 2 with the record refused as not bound to this run\nreport:\n%s\noutput:\n%s", code, skips, out)
		}
	})
}
