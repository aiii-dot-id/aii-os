package test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestThePrebuiltSuiteRunsThePlanAndFramesEveryPart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native-suite.sh runs under POSIX sh; Windows runs it through Git's sh in native-run.sh")
	}
	for _, tool := range []string{"sh", "xargs", "awk", "paste", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	suite, err := os.ReadFile("native-suite.sh")
	if err != nil {
		t.Fatal(err)
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("test/native-suite.sh", string(suite), 0o755)
	for _, d := range []string{"heavy", "light", "none", "whole"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("prebuilt/packages.txt", "ex/heavy\theavy\theavy.test.exe\t^(TestOmit)$\n"+
		"ex/light\tlight\tlight.test.exe\t-\n"+
		"ex/none\tnone\t-\t-\n"+
		"ex/whole\twhole\twhole.test.exe\t*\n", 0o644)
	write("prebuilt/parts.txt", "h1-0\tex/heavy\t^(TestA|TestC)$\nh1-1\tex/heavy\t^(TestB)$\np2\tex/light\t-\n", 0o644)
	stand := `#!/bin/sh
case " $* " in *" -test.list "*) printf 'TestA\nTestB\nTestC\nTestOmit\n'; exit 0 ;; esac
echo "cwd=$(pwd)"
echo "args=$*"
echo PASS
exit ${FAKE_RC:-0}
`
	write("prebuilt/bin/heavy.test.exe", stand, 0o755)
	write("prebuilt/bin/light.test.exe", strings.Replace(stand, "${FAKE_RC:-0}", "${FAKE_LIGHT_RC:-0}", 1), 0o755)
	marker := filepath.Join(root, "whole-ran")
	write("prebuilt/bin/whole.test.exe", "#!/bin/sh\ntouch "+marker+"\n", 0o755)

	run := func(t *testing.T, env []string, args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command("sh", append([]string{"test/native-suite.sh"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(append(os.Environ(), "AII_NATIVE_PREBUILT=prebuilt", "AII_NATIVE_HEAVY=./heavy", "AII_NATIVE_SHARDS=2", "AII_NATIVE_JOBS=2"), env...)
		out, err := cmd.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), string(out)
		} else if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
	header := regexp.MustCompile(`^NATIVE_PART (\S+) (list|run) (\S+) rc=([0-9]+) bytes=([0-9]+) sha256=([0-9a-f]{64})$`)
	type part struct{ kind, pkg, body string }
	frames := func(t *testing.T, out string) (map[string]part, []string) {
		t.Helper()
		got, order := map[string]part{}, []string{}
		for len(out) > 0 {
			nl := strings.IndexByte(out, '\n')
			if nl < 0 {
				t.Fatalf("output ends mid-line: %q", out)
			}
			m := header.FindStringSubmatch(out[:nl])
			if m == nil {
				t.Fatalf("a line that is no frame: %q", out[:nl])
			}
			out = out[nl+1:]
			n, _ := strconv.Atoi(m[5])
			body, end := out[:n], "\nNATIVE_PART_END "+m[1]+"\n"
			if !strings.HasPrefix(out[n:], end) {
				t.Fatalf("part %s is not %d bytes and its end", m[1], n)
			}
			if sum := sha256.Sum256([]byte(body)); hex.EncodeToString(sum[:]) != m[6] {
				t.Fatalf("part %s is not its digest", m[1])
			}
			out = out[n+len(end):]
			got[m[1]] = part{m[2], m[3], body}
			order = append(order, m[1])
		}
		return got, order
	}

	t.Run("the plan, listed, dealt and framed", func(t *testing.T) {
		code, out := run(t, nil, "5m")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		got, order := frames(t, out)
		if strings.Join(order, " ") != "l1 l2 h1-0 h1-1 p2" {
			t.Fatalf("frames %v, want the listings first, then the parts in the queue's order:\n%s", order, out)
		}
		if got["l1"].kind != "list" || got["l1"].pkg != "ex/heavy" || !strings.Contains(got["l1"].body, "TestOmit") {
			t.Errorf("heavy's listing: %+v", got["l1"])
		}
		for name, run := range map[string]string{"h1-0": "^(TestA|TestC)$", "h1-1": "^(TestB)$"} {
			p := got[name]
			want := "args=-test.v=test2json -test.paniconexit0 -test.count=1 -test.timeout 5m -test.run " + run + " -test.skip ^(TestOmit)$\n"
			if p.kind != "run" || p.pkg != "ex/heavy" || !strings.Contains(p.body, want) || !strings.Contains(p.body, "cwd="+filepath.Join(root, "heavy")+"\n") {
				t.Errorf("part %s: %+v, want %q from heavy's folder", name, p, want)
			}
		}
		if p := got["p2"]; p.pkg != "ex/light" || !strings.Contains(p.body, "args=-test.v=test2json -test.paniconexit0 -test.count=1 -test.timeout 5m\n") {
			t.Errorf("light's one part: %+v", p)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Error("a package left out whole was started")
		}
	})
	t.Run("a part's exit is the suite's", func(t *testing.T) {
		code, out := run(t, []string{"FAKE_LIGHT_RC=1"}, "5m")
		got, _ := frames(t, out)
		if code != 1 || !strings.Contains(out, "NATIVE_PART p2 run ex/light rc=1 ") || got["p2"].body == "" {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})
	t.Run("one dedicated part, alone", func(t *testing.T) {
		code, out := run(t, []string{"FAKE_RC=3"}, "--one", "heavy", "7m", "^TestA$")
		got, order := frames(t, out)
		if code != 3 || strings.Join(order, " ") != "dedicated" || !strings.Contains(got["dedicated"].body, "-test.timeout 7m -test.run ^TestA$\n") {
			t.Fatalf("exit %d, frames %v:\n%s", code, order, out)
		}
	})
	t.Run("a part of no package of the plan, no suite", func(t *testing.T) {
		parts := filepath.Join(root, "prebuilt", "parts.txt")
		good, err := os.ReadFile(parts)
		if err != nil {
			t.Fatal(err)
		}
		defer os.WriteFile(parts, good, 0o644)
		write("prebuilt/parts.txt", string(good)+"p9\tex/elsewhere\t-\n", 0o644)
		code, out := run(t, nil, "5m")
		if code != 2 || !strings.Contains(out, "is of no package of the plan") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	})
	t.Run("no plan, no suite", func(t *testing.T) {
		cmd := exec.Command("sh", "test/native-suite.sh", "5m")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "AII_NATIVE_PREBUILT=absent")
		out, err := cmd.CombinedOutput()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "no plan at") {
			t.Fatalf("%v:\n%s", err, out)
		}
	})
}
