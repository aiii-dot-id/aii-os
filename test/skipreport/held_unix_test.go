//go:build unix

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
)

func TestTheCriticalListMustBeARegularFile(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "critical.txt")
	if err := os.WriteFile(plain, []byte("./internal/a TestA linux\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if list, err := readCritical(plain); err != nil || len(list) != 1 {
		t.Fatalf("a regular list: %v, %v", list, err)
	}
	fifo := filepath.Join(dir, "fifo.txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := readCritical(fifo); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("a named pipe for the list: %v, want a refusal", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a named pipe for the list held the read")
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(plain, link); err != nil {
		t.Fatal(err)
	}
	if list, err := readCritical(link); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("a link to a good list was read as %v, %v; want a refusal naming the link", list, err)
	}
}

type reportFixture struct {
	bin, dir, run, critical string
	log, logRef             string
	logs, logsRef           string
}

func newReportFixture(t *testing.T) *reportFixture {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	f := &reportFixture{dir: t.TempDir(), run: "2049:131074"}
	f.bin = filepath.Join(f.dir, "skipreport")
	if out, err := exec.Command(goBin, "build", "-o", f.bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	f.critical = f.write(t, "critical.txt", "internal/app TestNeeded "+runtime.GOOS+"\n")
	f.log = f.write(t, "0.log", "=== RUN   TestPlain\n--- PASS: TestPlain (0.00s)\nok  \tfixture/internal/app\t0.1s\n")
	f.logRef = f.ref(t, f.log)
	f.logs = filepath.Join(f.dir, "logs")
	sum, err := endline.WriteFile(f.logs, f.run, "-", "logs", []string{f.digest(t, f.log) + " " + f.log})
	if err != nil {
		t.Fatal(err)
	}
	f.logsRef = endline.Ref(f.logs, sum)
	return f
}

func (f *reportFixture) write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(f.dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *reportFixture) digest(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (f *reportFixture) ref(t *testing.T, path string) string {
	t.Helper()
	return path + "@" + f.digest(t, path)
}

func (f *reportFixture) report(t *testing.T, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(f.bin, append([]string{"-platform", runtime.GOOS, "-critical", f.critical}, args...)...)
	done := make(chan struct{})
	timer := time.AfterFunc(20*time.Second, func() {
		select {
		case <-done:
		default:
			_ = cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	out, err := cmd.CombinedOutput()
	close(done)
	if ee, ok := err.(*exec.ExitError); ok {
		if !ee.Exited() {
			t.Fatalf("the report was held and killed:\n%s", out)
		}
		return ee.ExitCode(), string(out)
	} else if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}

func (f *reportFixture) elsewhere(t *testing.T, tag string, names ...string) (string, string) {
	t.Helper()
	list := filepath.Join(f.dir, tag+".list")
	sum, err := endline.WriteFile(list, f.run, "./internal/app", "elsewhere", names)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := endline.WriteManifest(filepath.Join(f.dir, tag+".manifest"), f.run, "-", "elsewhere", []string{endline.Ref(list, sum)})
	if err != nil {
		t.Fatal(err)
	}
	return list, ref
}

func TestEveryReadIsHeldToItsRef(t *testing.T) {
	f := newReportFixture(t)
	const missing = "RELEASE_CRITICAL_MISSING internal/app TestNeeded: the package ran and this test did not"
	if rc, out := f.report(t, "-run", f.run, "-logs", f.logsRef); rc != 1 || !strings.Contains(out, missing) {
		t.Fatalf("the fixture's own report: %d, want 1 naming the missing test:\n%s", rc, out)
	}

	t.Run("an elsewhere list with one line added", func(t *testing.T) {
		list, ref := f.elsewhere(t, "added", "TestOther")
		if rc, out := f.report(t, "-run", f.run, "-elsewhere", ref, "-logs", f.logsRef); rc != 1 || !strings.Contains(out, missing) {
			t.Fatalf("the list as sealed: %d, want 1 naming the missing test:\n%s", rc, out)
		}
		raw, err := os.ReadFile(list)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(list, append([]byte("TestNeeded\n"), raw...), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc, out := f.report(t, "-run", f.run, "-elsewhere", ref, "-logs", f.logsRef); rc != 2 || !strings.Contains(out, "its digest is") || strings.Contains(out, "release-critical tests") {
			t.Fatalf("an elsewhere list with a line added: %d, want 2 refusing its digest before any judgement:\n%s", rc, out)
		}
	})
	t.Run("an elsewhere list resealed with a test added", func(t *testing.T) {
		list, ref := f.elsewhere(t, "resealed", "TestOther")
		if err := os.Remove(list); err != nil {
			t.Fatal(err)
		}
		if _, err := endline.WriteFile(list, f.run, "./internal/app", "elsewhere", []string{"TestOther", "TestNeeded"}); err != nil {
			t.Fatal(err)
		}
		if rc, out := f.report(t, "-run", f.run, "-elsewhere", ref, "-logs", f.logsRef); rc != 2 || !strings.Contains(out, "its digest is") {
			t.Fatalf("an elsewhere list resealed: %d, want 2:\n%s", rc, out)
		}
	})
	t.Run("a list added to the elsewhere manifest", func(t *testing.T) {
		_, ref := f.elsewhere(t, "manifest", "TestOther")
		extra, _ := f.elsewhere(t, "extra", "TestNeeded")
		manifest := ref[:strings.LastIndexByte(ref, '@')]
		raw, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, append([]byte(f.digest(t, extra)+" "+extra+"\n"), raw...), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc, out := f.report(t, "-run", f.run, "-elsewhere", ref, "-logs", f.logsRef); rc != 2 || !strings.Contains(out, "its digest is") {
			t.Fatalf("an elsewhere manifest with a list added: %d, want 2:\n%s", rc, out)
		}
	})

	const closing = "unprivileged: PASS 1 top-level tests / 1 required entries across 1 packages, 0 skipped\n"
	t.Run("a record with a line after its closing line", func(t *testing.T) {
		rec := f.write(t, "after.record", "unprivileged: PASS ./internal/app TestNeeded\n"+closing+"unprivileged: PASS ./internal/app TestOther\n")
		if rc, out := f.report(t, "-answered", f.ref(t, rec), "-run", f.run, "-logs", f.logsRef); rc != 2 || !strings.Contains(out, "is not its stage's closing line") || strings.Contains(out, "release-critical tests") {
			t.Fatalf("a record with a line after its closing line: %d, want 2:\n%s", rc, out)
		}
	})
	t.Run("a record changed after its digest was taken", func(t *testing.T) {
		rec := f.write(t, "changed.record", closing)
		ref := f.ref(t, rec)
		if rc, out := f.report(t, "-answered", ref, "-run", f.run, "-logs", f.logsRef); rc != 1 || !strings.Contains(out, missing) {
			t.Fatalf("the record as taken: %d, want 1:\n%s", rc, out)
		}
		f.write(t, "changed.record", "unprivileged: PASS ./internal/app TestNeeded\n"+closing)
		if rc, out := f.report(t, "-answered", ref, "-run", f.run, "-logs", f.logsRef); rc != 2 || !strings.Contains(out, "its digest is") {
			t.Fatalf("a record changed after its digest was taken: %d, want 2:\n%s", rc, out)
		}
	})

	t.Run("a list of logs resealed after its ref", func(t *testing.T) {
		other := f.write(t, "other.log", "=== RUN   TestNeeded\n--- PASS: TestNeeded (0.00s)\nok  \tfixture/internal/app\t0.1s\n")
		logs := filepath.Join(f.dir, "logs-resealed")
		sum, err := endline.WriteFile(logs, f.run, "-", "logs", []string{f.digest(t, f.log) + " " + f.log})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(logs); err != nil {
			t.Fatal(err)
		}
		if _, err := endline.WriteFile(logs, f.run, "-", "logs", []string{f.digest(t, other) + " " + other}); err != nil {
			t.Fatal(err)
		}
		if rc, out := f.report(t, "-run", f.run, "-logs", endline.Ref(logs, sum)); rc != 2 || !strings.Contains(out, "its digest is") || strings.Contains(out, "skipped on") {
			t.Fatalf("a list of logs resealed after its ref: %d, want 2:\n%s", rc, out)
		}
	})

	t.Run("a LOG changed after its digest was taken", func(t *testing.T) {
		log := f.write(t, "native.log", "=== RUN   TestPlain\n--- PASS: TestPlain (0.00s)\nok  \tfixture/internal/app\t0.1s\n")
		ref := f.ref(t, log)
		if rc, out := f.report(t, ref); rc != 1 || !strings.Contains(out, missing) {
			t.Fatalf("the log as taken: %d, want 1:\n%s", rc, out)
		}
		f.write(t, "native.log", "=== RUN   TestNeeded\n--- PASS: TestNeeded (0.00s)\nok  \tfixture/internal/app\t0.1s\n")
		if rc, out := f.report(t, ref); rc != 2 || !strings.Contains(out, "is not the one its ref names") || strings.Contains(out, "skipped on") {
			t.Fatalf("a LOG changed after its digest was taken: %d, want 2:\n%s", rc, out)
		}
	})

	for _, c := range []struct{ name, flag string }{{"the record", "-answered"}, {"the elsewhere manifest", "-elsewhere"}, {"a LOG", ""}} {
		t.Run("a named pipe for "+c.name, func(t *testing.T) {
			fifo := filepath.Join(t.TempDir(), "fifo")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			ref := fifo + "@" + strings.Repeat("0", 64)
			args := []string{"-run", f.run, "-logs", f.logsRef}
			if c.flag == "" {
				args = []string{ref}
			} else {
				args = append([]string{c.flag, ref}, args...)
			}
			if rc, out := f.report(t, args...); rc != 2 || !strings.Contains(out, "a named pipe, not a regular file") {
				t.Fatalf("%s a named pipe: %d, want 2 naming it:\n%s", c.name, rc, out)
			}
		})
	}

	for name, args := range map[string][]string{
		"-answered given empty":     {"-answered", "", "-run", f.run, "-logs", f.logsRef},
		"-elsewhere given empty":    {"-elsewhere", "", "-run", f.run, "-logs", f.logsRef},
		"-answered by its path":     {"-answered", f.write(t, "plain.record", closing), "-run", f.run, "-logs", f.logsRef},
		"-elsewhere without -run":   {"-elsewhere", f.logsRef, f.logRef},
		"-elsewhere with -whole":    {"-whole", "-elsewhere", f.logsRef, "-run", f.run, "-logs", f.logsRef},
		"-elsewhere of another run": {"-elsewhere", func() string { _, r := f.elsewhere(t, "other-run", "TestOther"); return r }(), "-run", "1:1", f.logRef},
	} {
		t.Run(name, func(t *testing.T) {
			if rc, out := f.report(t, args...); rc != 2 {
				t.Fatalf("%s: %d, want 2:\n%s", name, rc, out)
			}
		})
	}
}

func TestTheCopyReadsAsTheOpenerDoes(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rec := write("job.rc", "0 "+strings.Repeat("ab", 32)+"\n")
	if _, err := Read(rec, Record(JobRecord)); err != nil {
		t.Fatalf("a job record: %v", err)
	}
	if _, err := Read(write("bad.rc", "0 X\n"), Record(JobRecord)); err == nil {
		t.Fatal("a job record with no digest was read")
	}
	a, b := write("a", "same\n"), write("b", "same\n")
	fa, err := Read(a, WeightsLogs())
	if err != nil {
		t.Fatal(err)
	}
	fa2, err := Read(a, Digest(fmt.Sprintf("%x", sha256.Sum256([]byte("same\n")))))
	if err != nil {
		t.Fatal(err)
	}
	fb, err := Read(b, Tree())
	if err != nil {
		t.Fatal(err)
	}
	if !Same(fa, fa2) || Same(fa, fb) {
		t.Fatalf("Same: one file read twice %v, two files of the same bytes %v", Same(fa, fa2), Same(fa, fb))
	}
	if _, err := Read(a, nil); err == nil {
		t.Fatal("a nil want was read")
	}
}

func TestANativeRecordAnswersOnlyForItsOwnRun(t *testing.T) {
	const (
		closing = "unprivileged: PASS 2 top-level tests / 2 required entries across 1 packages, 0 skipped\n"
		passes  = "unprivileged: PASS ./internal/updates TestA\nunprivileged: PASS ./internal/updates TestB\n"
		mine    = "commit=" + "1111111111111111111111111111111111111111" + " archive=aaaa invocation=bbbb"
		other   = "commit=" + "0000000000000000000000000000000000000000" + " archive=aaaa invocation=bbbb"
	)
	ref := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "record")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s@%x", p, sha256.Sum256([]byte(body)))
	}
	src := mine
	a, err := readAnswered(ref(t, "native unprivileged "+mine+"\n"+passes+closing), &src)
	if err != nil || !a[test{"internal/updates", "TestA"}] || !a[test{"internal/updates", "TestB"}] {
		t.Fatalf("a record bound to this run: %v %v, want both passed", a, err)
	}
	for name, body := range map[string]string{
		"another commit, both names, the closing line": "native unprivileged " + other + "\n" + passes + closing,
		"no binding line":   passes + closing,
		"two binding lines": "native unprivileged " + mine + "\n" + "native unprivileged " + mine + "\n" + passes + closing,
	} {
		if a, err := readAnswered(ref(t, body), &src); err == nil || !strings.Contains(err.Error(), "not bound to this run") {
			t.Errorf("%s: %v %v, want refused as not bound to this run", name, a, err)
		}
	}
	if _, err := readAnswered(ref(t, "native unprivileged "+other+"\n"+passes+closing), nil); err != nil {
		t.Errorf("without a source the binding line is not read: %v", err)
	}
	empty := ""
	if _, err := readAnswered(ref(t, "native unprivileged "+mine+"\n"+passes+closing), &empty); err == nil {
		t.Error("an empty source given is read as given, and binds the record to nothing")
	}
}
