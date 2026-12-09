package execution

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener/openertest"
)

const (
	testRun  = "2049:131074"
	testPkg  = "./internal/sample"
	testRole = "shard-0.tests"
)

func writeExpected(t *testing.T, dir, runTok, pkg, role string, names []string) string {
	t.Helper()
	p := filepath.Join(dir, "0.tests")
	if _, err := endline.WriteFile(p, runTok, pkg, role, names); err != nil {
		t.Fatal(err)
	}
	return p
}

func shaOf(t *testing.T, path string) string {
	t.Helper()
	raw, _ := os.ReadFile(path)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func refOf(t *testing.T, path string) string {
	t.Helper()
	return endline.Ref(path, shaOf(t, path))
}

func fileDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(raw)
}

func TestExecutionExactMatchAndLongLines(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	names := []string{"TestBravo", "TestAlpha", "Example", "FuzzHotel"}
	exp := writeExpected(t, dir, testRun, testPkg, testRole, names)

	longLine := "    " + strings.Repeat("x", 110*1024) + "\n"
	logText := "=== RUN   TestAlpha\n" +
		"=== RUN   TestAlpha/subtest\n" +
		longLine +
		"=== RUN   TestBravo\n" +
		"=== RUN   Example\n" +
		"=== RUN   FuzzHotel\n" +
		"    === RUN   TestIndentedIgnored\n"
	logFile := filepath.Join(dir, "0.log")
	if err := os.WriteFile(logFile, []byte(logText), 0o644); err != nil {
		t.Fatal(err)
	}
	expDigestBefore := fileDigest(t, exp)
	logDigestBefore := fileDigest(t, logFile)

	outDir := filepath.Join(dir, "exec")
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, logFile), refOf(t, exp), logFile, outDir}, &out, &errBuf); rc != 0 {
		t.Fatalf("rc=%d stderr=%q", rc, errBuf.String())
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
	if fileDigest(t, exp) != expDigestBefore {
		t.Fatal("expected list file was modified")
	}
	if fileDigest(t, logFile) != logDigestBefore {
		t.Fatal("run log file was modified")
	}
	gotA, err := os.ReadFile(filepath.Join(outDir, "assigned"))
	if err != nil {
		t.Fatal(err)
	}
	gotE, err := os.ReadFile(filepath.Join(outDir, "executed"))
	if err != nil {
		t.Fatal(err)
	}
	want := "Example\nFuzzHotel\nTestAlpha\nTestBravo\n"
	if string(gotA) != want || string(gotE) != want {
		t.Fatalf("assigned=%q executed=%q want=%q", string(gotA), string(gotE), want)
	}
}

func TestExecutionPreservesMultiplicityAndRejectsMismatches(t *testing.T) {
	dir := t.TempDir()
	names := []string{"TestAlpha", "TestBravo"}
	exp := writeExpected(t, dir, testRun, testPkg, testRole, names)

	omittedLog := filepath.Join(dir, "omitted.log")
	if err := os.WriteFile(omittedLog, []byte("=== RUN   TestAlpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dupLog := filepath.Join(dir, "dup.log")
	if err := os.WriteFile(dupLog, []byte("=== RUN   TestAlpha\n=== RUN   TestAlpha\n=== RUN   TestBravo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extraLog := filepath.Join(dir, "extra.log")
	if err := os.WriteFile(extraLog, []byte("=== RUN   TestAlpha\n=== RUN   TestBravo\n=== RUN   TestExtra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goodLog := filepath.Join(dir, "good.log")
	if err := os.WriteFile(goodLog, []byte("=== RUN   TestAlpha\n=== RUN   TestBravo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		args   []string
		want   string
		opener bool
	}{
		{"bad usage", []string{"-run", testRun}, "usage:", false},
		{"omitted test", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, omittedLog), refOf(t, exp), omittedLog, filepath.Join(dir, "e1")}, "differ from assigned", true},
		{"duplicate execution (multiplicity)", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, dupLog), refOf(t, exp), dupLog, filepath.Join(dir, "e2")}, "differ from assigned", true},
		{"extra test", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, extraLog), refOf(t, exp), extraLog, filepath.Join(dir, "e3")}, "differ from assigned", true},
		{"wrong run token", []string{"-run", "2049:999", "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, goodLog), refOf(t, exp), goodLog, filepath.Join(dir, "e4")}, "names run", true},
		{"wrong package", []string{"-run", testRun, "-pkg", "./internal/other", "-role", testRole, "-sha", shaOf(t, goodLog), refOf(t, exp), goodLog, filepath.Join(dir, "e5")}, "names package", true},
		{"wrong role", []string{"-run", testRun, "-pkg", testPkg, "-role", "shard-1.tests", "-sha", shaOf(t, goodLog), refOf(t, exp), goodLog, filepath.Join(dir, "e6")}, "names role", true},
		{"missing log", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, filepath.Join(dir, "missing.log")), refOf(t, exp), filepath.Join(dir, "missing.log"), filepath.Join(dir, "e7")}, "could not be read", true},
		{"directory as log", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, dir), refOf(t, exp), dir, filepath.Join(dir, "e8")}, "it is a folder, not a regular file", true},
		{"a log that is not its ref's bytes", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, dupLog), refOf(t, exp), goodLog, filepath.Join(dir, "e9")}, "its digest is", true},
		{"no -sha", []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, exp, goodLog, filepath.Join(dir, "e10")}, "usage:", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.opener {
				openertest.Need(t)
			}
			var out, errBuf bytes.Buffer
			if rc := Main(tc.args, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), tc.want) {
				t.Fatalf("rc=%d stderr=%q; want non-zero containing %q", rc, errBuf.String(), tc.want)
			}
		})
	}
}

func TestExecutionRefusesCollisionWithSourceFilesAndPreservesDigests(t *testing.T) {
	openertest.Need(t)
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string) (expPath, logPath, outDir string)
	}{
		{
			name: "run log is DIR/executed directly",
			setup: func(t *testing.T, dir string) (string, string, string) {
				outDir := filepath.Join(dir, "collide")
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					t.Fatal(err)
				}
				exp := writeExpected(t, dir, testRun, testPkg, testRole, []string{"TestAlpha"})
				logPath := filepath.Join(outDir, "executed")
				if err := os.WriteFile(logPath, []byte("=== RUN   TestAlpha\n--- PASS: TestAlpha (0.01s)\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				return exp, logPath, outDir
			},
		},
		{
			name: "run log hardlinked to DIR/assigned",
			setup: func(t *testing.T, dir string) (string, string, string) {
				outDir := filepath.Join(dir, "collide")
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					t.Fatal(err)
				}
				exp := writeExpected(t, dir, testRun, testPkg, testRole, []string{"TestAlpha"})
				logPath := filepath.Join(dir, "shard.log")
				if err := os.WriteFile(logPath, []byte("=== RUN   TestAlpha\n--- PASS: TestAlpha (0.01s)\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(logPath, filepath.Join(outDir, "assigned")); err != nil {
					t.Fatal(err)
				}
				return exp, logPath, outDir
			},
		},
		{
			name: "expected list is DIR/assigned directly",
			setup: func(t *testing.T, dir string) (string, string, string) {
				outDir := filepath.Join(dir, "collide")
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					t.Fatal(err)
				}
				exp := filepath.Join(outDir, "assigned")
				if _, err := endline.WriteFile(exp, testRun, testPkg, testRole, []string{"TestAlpha"}); err != nil {
					t.Fatal(err)
				}
				logPath := filepath.Join(dir, "shard.log")
				if err := os.WriteFile(logPath, []byte("=== RUN   TestAlpha\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				return exp, logPath, outDir
			},
		},
		{
			name: "pre-existing aliased assigned and executed files",
			setup: func(t *testing.T, dir string) (string, string, string) {
				outDir := filepath.Join(dir, "collide")
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					t.Fatal(err)
				}
				exp := writeExpected(t, dir, testRun, testPkg, testRole, []string{"TestAlpha", "TestBravo"})
				logPath := filepath.Join(dir, "shard.log")
				if err := os.WriteFile(logPath, []byte("=== RUN   TestAlpha\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				a := filepath.Join(outDir, "assigned")
				if err := os.WriteFile(a, []byte("preexisting\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(a, filepath.Join(outDir, "executed")); err != nil {
					t.Fatal(err)
				}
				return exp, logPath, outDir
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exp, logPath, outDir := tc.setup(t, dir)
			expDigestBefore := fileDigest(t, exp)
			logDigestBefore := fileDigest(t, logPath)
			var out, errBuf bytes.Buffer
			if rc := Main([]string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, logPath), refOf(t, exp), logPath, outDir}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), "already exists") {
				t.Fatalf("rc=%d stderr=%q; want pre-existing destination refusal", rc, errBuf.String())
			}
			if fileDigest(t, exp) != expDigestBefore {
				t.Fatal("expected source file digest changed on refused collision")
			}
			if fileDigest(t, logPath) != logDigestBefore {
				t.Fatal("run log digest changed on refused collision")
			}
		})
	}
}

func TestExecutionReadBackRefusesPostWriteTamperingAndAliasing(t *testing.T) {
	openertest.Need(t)
	cases := []struct {
		name      string
		assigned  []string
		logBody   string
		postFault func(t *testing.T, outDir, logPath string)
		want      string
	}{
		{
			name:     "single output altered after match",
			assigned: []string{"TestAlpha"},
			logBody:  "=== RUN   TestAlpha\n",
			postFault: func(t *testing.T, outDir, _ string) {
				if err := os.WriteFile(filepath.Join(outDir, "executed"), []byte("TestOther\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "does not match intended bytes",
		},
		{
			name:     "omitted test with both outputs truncated empty",
			assigned: []string{"TestAlpha", "TestBravo"},
			logBody:  "=== RUN   TestAlpha\n",
			postFault: func(t *testing.T, outDir, _ string) {
				for _, fn := range []string{"assigned", "executed"} {
					if err := os.WriteFile(filepath.Join(outDir, fn), nil, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
			want: "does not match intended bytes",
		},
		{
			name:     "omitted test with both outputs rewritten to identical subset",
			assigned: []string{"TestAlpha", "TestBravo"},
			logBody:  "=== RUN   TestAlpha\n",
			postFault: func(t *testing.T, outDir, _ string) {
				for _, fn := range []string{"assigned", "executed"} {
					if err := os.WriteFile(filepath.Join(outDir, fn), []byte("TestAlpha\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
			want: "does not match intended bytes",
		},
		{
			name:     "matching inputs with both outputs truncated empty",
			assigned: []string{"TestAlpha"},
			logBody:  "=== RUN   TestAlpha\n",
			postFault: func(t *testing.T, outDir, _ string) {
				for _, fn := range []string{"assigned", "executed"} {
					if err := os.WriteFile(filepath.Join(outDir, fn), nil, 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
			want: "does not match intended bytes",
		},
		{

			name:     "post-write swap aliasing assigned and executed",
			assigned: []string{"TestAlpha"},
			logBody:  "=== RUN   TestAlpha\n",
			postFault: func(t *testing.T, outDir, _ string) {
				execPath := filepath.Join(outDir, "executed")
				if err := os.Remove(execPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(filepath.Join(outDir, "assigned"), execPath); err != nil {
					t.Fatal(err)
				}
			},
			want: "alias the same file",
		},
		{

			name:     "post-write swap aliasing executed to run log",
			assigned: nil,
			logBody:  "",
			postFault: func(t *testing.T, outDir, logPath string) {
				execPath := filepath.Join(outDir, "executed")
				if err := os.Remove(execPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(logPath, execPath); err != nil {
					t.Fatal(err)
				}
			},
			want: "aliases an input file",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exp := writeExpected(t, dir, testRun, testPkg, testRole, tc.assigned)
			logFile := filepath.Join(dir, "run.log")
			if err := os.WriteFile(logFile, []byte(tc.logBody), 0o644); err != nil {
				t.Fatal(err)
			}
			outDir := filepath.Join(dir, "out")
			faultAfterWrite = func(od string) { tc.postFault(t, od, logFile) }
			t.Cleanup(func() { faultAfterWrite = nil })
			var out, errBuf bytes.Buffer
			if rc := Main([]string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, logFile), refOf(t, exp), logFile, outDir}, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), tc.want) {
				t.Fatalf("rc=%d stderr=%q; want non-zero containing %q", rc, errBuf.String(), tc.want)
			}
		})
	}
}

func TestTopLevelRunsReadsTheBytesAsTheFileIsRead(t *testing.T) {
	raw := "=== RUN   TestA\n=== RUN   TestA/sub\n    === RUN   TestIndented\n=== RUN   TestB\n=== RUN   TestA\nnoise\n=== RUN   Example"
	t.Run("TopLevelRuns reads the bytes", func(t *testing.T) {
		got := strings.Join(TopLevelRuns([]byte(raw)), " ")
		if got != "TestA TestB TestA Example" {
			t.Fatalf("TopLevelRuns read %q", got)
		}
	})
	t.Run("readExecuted reads the file as TopLevelRuns reads its bytes", func(t *testing.T) {
		openertest.Need(t)
		got := strings.Join(TopLevelRuns([]byte(raw)), " ")
		p := filepath.Join(t.TempDir(), "log")
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		fromFile, _, err := readExecuted(p, shaOf(t, p))
		if err != nil || strings.Join(fromFile, " ") != got {
			t.Fatalf("readExecuted read %q (%v), TopLevelRuns %q", fromFile, err, got)
		}
	})
}

func TestExecutionTakesExpectedOnlyByItsRef(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	exp := writeExpected(t, dir, testRun, testPkg, testRole, []string{"TestAlpha"})
	logFile := filepath.Join(dir, "0.log")
	if err := os.WriteFile(logFile, []byte("=== RUN   TestAlpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := refOf(t, exp)
	if err := os.Remove(exp); err != nil {
		t.Fatal(err)
	}
	writeExpected(t, dir, testRun, testPkg, testRole, []string{"TestBravo"})
	for i, c := range []struct{ ref, want string }{
		{"", "the ref is empty"},
		{exp, "is not a ref"},
		{exp + "@" + strings.Repeat("0", 63), "64 lowercase hex"},
		{stale, "its digest is"},
	} {
		var out, errBuf bytes.Buffer
		args := []string{"-run", testRun, "-pkg", testPkg, "-role", testRole, "-sha", shaOf(t, logFile), c.ref, logFile, filepath.Join(dir, fmt.Sprint("e", i))}
		if rc := Main(args, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), c.want) {
			t.Fatalf("EXPECTED %q: rc=%d stderr=%q, want a refusal saying %q", c.ref, rc, errBuf.String(), c.want)
		}
	}
}
