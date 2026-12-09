//go:build unix

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func mustRun(t *testing.T, cmd string, args ...string) string {
	t.Helper()
	out, err := run(cmd, args)
	if err != nil {
		t.Fatalf("gatetmp %s %q: %v", cmd, args, err)
	}
	return out
}

type gateRoot struct{ path, id, run string }

func newRoot(t *testing.T, only string) gateRoot {
	t.Helper()
	f := strings.Split(mustRun(t, "make", t.TempDir(), only), "\t")
	if len(f) != 3 {
		t.Fatalf("make printed %q, want PATH, DEV:INO and RUN", f)
	}
	return gateRoot{f[0], f[1], f[2]}
}

func (g gateRoot) begin(t *testing.T, name string) { mustRun(t, "stage-begin", g.path, g.run, name) }
func (g gateRoot) end(t *testing.T, name string)   { mustRun(t, "stage-end", g.path, g.run, name) }
func (g gateRoot) remove() error {
	_, err := run("remove", []string{g.path, g.id, g.run})
	return err
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func hook[T any](t *testing.T, p *T, v T) {
	old := *p
	*p = v
	t.Cleanup(func() { *p = old })
}

func TestTheExpectedStagesComeFromTheInvocation(t *testing.T) {
	for only, want := range map[string][]string{
		"":             {"unprivileged", "scope", "browser", "wall"},
		"suite":        {"suite"},
		"wall":         {"wall"},
		"unprivileged": {"unprivileged"},
		"fmt":          nil,
		"selftest":     nil,
	} {
		if got := expected(only); !slices.Equal(got, want) {
			t.Errorf("GATE_ONLY=%q expects %q, want %q", only, got, want)
		}
	}
}

func TestMakePrintsTheFolderItHolds(t *testing.T) {
	g := newRoot(t, "")
	var st unix.Stat_t
	if err := unix.Lstat(g.path, &st); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(g.id, ":"+strconv.FormatUint(uint64(st.Ino), 10)) || st.Mode&0o777 != 0o755 {
		t.Fatalf("make printed %q for a folder of inode %d, mode %o", g.id, st.Ino, st.Mode&0o777)
	}
	raw, err := os.ReadFile(filepath.Join(g.path, ledgerName))
	if err != nil || string(raw) != "run "+g.run+"\nexpect unprivileged scope browser wall\n" {
		t.Fatalf("the ledger: %q %v", raw, err)
	}
}

func TestTheRootGoesOnlyWithAnEndOfEveryExpectedStage(t *testing.T) {
	full := []string{"unprivileged", "scope", "browser", "wall"}
	handed := func(t *testing.T, g gateRoot) string {
		t.Helper()
		p := filepath.Join(g.path, "handed-home", "sentinel")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Run("every expected stage ended", func(t *testing.T) {
		g := newRoot(t, "")
		handed(t, g)
		for _, s := range full {
			g.begin(t, s)
			g.end(t, s)
		}
		if err := g.remove(); err != nil || exists(g.path) {
			t.Fatalf("a full gate whose four stages ended: %v, root left %v", err, exists(g.path))
		}
	})
	t.Run("the ledger ends on the pair before the last expected stage", func(t *testing.T) {
		g := newRoot(t, "")
		s := handed(t, g)
		for _, n := range full[:3] {
			g.begin(t, n)
			g.end(t, n)
		}
		err := g.remove()
		if err == nil || !strings.Contains(err.Error(), "the expected wall stage has no end in this run's ledger") || !exists(s) {
			t.Fatalf("want the root kept, naming wall: %v, sentinel %v", err, exists(s))
		}
	})
	t.Run("a stage begun and not ended", func(t *testing.T) {
		g := newRoot(t, "wall")
		s := handed(t, g)
		g.begin(t, "wall")
		err := g.remove()
		want := "kept " + g.path + ": the wall stage did not end in success, so a folder it handed over may be in it, and it is not removed recursively"
		if err == nil || err.Error() != want || !exists(s) {
			t.Fatalf("want %q: %v, sentinel %v", want, err, exists(s))
		}
	})
	t.Run("the ledger removed after a handing stage failed", func(t *testing.T) {
		g := newRoot(t, "scope")
		s := handed(t, g)
		g.begin(t, "scope")
		if err := os.Remove(filepath.Join(g.path, ledgerName)); err != nil {
			t.Fatal(err)
		}
		if err := g.remove(); err == nil || !strings.Contains(err.Error(), "the ledger of") || !exists(s) {
			t.Fatalf("want the root kept for its lost ledger: %v, sentinel %v", err, exists(s))
		}
	})
	t.Run("a ledger of another run", func(t *testing.T) {
		g := newRoot(t, "fmt")
		s := handed(t, g)
		g.run = strings.Repeat("0", 32)
		if err := g.remove(); err == nil || !strings.Contains(err.Error(), "is not this run's") || !exists(s) {
			t.Fatalf("want the root kept: %v, sentinel %v", err, exists(s))
		}
	})
	t.Run("an unreadable ledger", func(t *testing.T) {
		g := newRoot(t, "fmt")
		s := handed(t, g)
		hook(t, &readLedgerFile, func(*os.Root) ([]byte, error) { return []byte("run "), errors.New("planted read failure") })
		if err := g.remove(); err == nil || !exists(s) {
			t.Fatalf("want the root kept: %v, sentinel %v", err, exists(s))
		}
	})
	t.Run("a stage ended once and begun again", func(t *testing.T) {
		g := newRoot(t, "wall")
		s := handed(t, g)
		g.begin(t, "wall")
		g.end(t, "wall")
		g.begin(t, "wall")
		if err := g.remove(); err == nil || !strings.Contains(err.Error(), "the wall stage did not end in success") || !exists(s) {
			t.Fatalf("want the root kept for the second, unfinished wall: %v, sentinel %v", err, exists(s))
		}
	})
	t.Run("an end without its begin", func(t *testing.T) {
		g := newRoot(t, "wall")
		s := handed(t, g)
		g.end(t, "wall")
		if err := g.remove(); err == nil || !strings.Contains(err.Error(), "ends wall without its begin") || !exists(s) {
			t.Fatalf("want the root kept: %v, sentinel %v", err, exists(s))
		}
	})
	t.Run("a gate that runs no handing stage", func(t *testing.T) {
		g := newRoot(t, "fmt")
		if err := g.remove(); err != nil || exists(g.path) {
			t.Fatalf("GATE_ONLY=fmt: %v, root left %v", err, exists(g.path))
		}
	})
	t.Run("the folder at the name replaced before the clean-up", func(t *testing.T) {
		g := newRoot(t, "fmt")
		if err := os.Rename(g.path, g.path+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(g.path, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(g.path, "theirs")
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := g.remove(); err == nil || !strings.Contains(err.Error(), "is not the folder made for this run") || !exists(p) {
			t.Fatalf("want nothing removed below a replacement: %v, its file %v", err, exists(p))
		}
	})
}

func swapBeforeRmdir(t *testing.T, holding bool) {
	hook(t, &beforeRmdir, func(parent *os.File, base string) {
		dir := parent.Name()
		if err := os.Rename(filepath.Join(dir, base), filepath.Join(dir, base+".moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, base), 0o755); err != nil {
			t.Fatal(err)
		}
		if holding {
			if err := os.WriteFile(filepath.Join(dir, base, "kept"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestTheLastRemovalIsAnRmdirOfTheFolderMade(t *testing.T) {
	t.Run("a replacement holding a file stands", func(t *testing.T) {
		g := newRoot(t, "fmt")
		swapBeforeRmdir(t, true)
		err := g.remove()
		if err == nil || !strings.Contains(err.Error(), "its rmdir failed") || !exists(filepath.Join(g.path, "kept")) {
			t.Fatalf("want the replacement kept whole: %v", err)
		}
	})
	t.Run("an empty replacement may go", func(t *testing.T) {
		g := newRoot(t, "fmt")
		swapBeforeRmdir(t, false)
		if err := g.remove(); err != nil || exists(g.path) {
			t.Fatalf("an empty replacement: %v, left %v", err, exists(g.path))
		}

		if names, err := os.ReadDir(g.path + ".moved"); err != nil || len(names) != 0 {
			t.Fatalf("the folder made: %v %v", names, err)
		}
	})
}

func TestMakeTakesOnlyAnEmptyListingForTheFolderItMade(t *testing.T) {
	parent := t.TempDir()
	hook(t, &readFirstName, func(*os.File) ([]string, error) { return nil, errors.New("planted listing failure") })
	if out, err := run("make", []string{parent, ""}); err == nil || out != "" || !strings.Contains(err.Error(), "planted listing failure") {
		t.Fatalf("a listing that failed: %q %v", out, err)
	}
	es, err := os.ReadDir(parent)
	if err != nil || len(es) != 1 {
		t.Fatalf("the parent holds %v (%v), want the one folder left", es, err)
	}
	left := filepath.Join(parent, es[0].Name())
	if fi, err := os.Stat(left); err != nil || fi.Mode().Perm() != 0o700 || exists(filepath.Join(left, ledgerName)) {
		t.Fatalf("the folder was changed: %v %v", fi, err)
	}
}

func TestARootIsMadeOnlyInAParentThatHoldsItsNames(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o777); err != nil {
		t.Fatal(err)
	}
	if out, err := run("make", []string{parent, ""}); err == nil || out != "" {
		t.Fatalf("a parent any account can write in: %q %v", out, err)
	}
	if err := os.Chmod(parent, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Stat(parent, &st); err != nil || st.Mode&unix.S_ISVTX == 0 {
		t.Fatalf("the parent is not sticky (mode %o): %v", st.Mode, err)
	}
	if _, err := run("make", []string{parent, ""}); err != nil {
		t.Fatalf("a sticky parent of the caller's: %v", err)
	}
}

func TestAStagesRecordIsItsGateLogLine(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("matrix", "2026-11-27T00:00:00Z 2026-11-27T00:01:00Z 0\n")
	write("crossvet", "2026-11-27T00:00:00Z 2026-11-27T00:01:00Z 3\n")
	write("deadcode", "2026-11-27T00:00:00Z")
	if out := mustRun(t, "record", dir, "matrix"); out != "stage=matrix start=2026-11-27T00:00:00Z end=2026-11-27T00:01:00Z exit=0 log=matrix.log" {
		t.Errorf("a whole record of exit 0: %q", out)
	}
	for _, name := range []string{"crossvet", "deadcode", "android"} {
		var e exitError
		if _, err := run("record", []string{dir, name}); !errors.As(err, &e) || e.code != 1 {
			t.Errorf("%s: want exit 1, got %v", name, err)
		}
	}
}

func TestTheScopeIsHandedTheRecordOnlyByAFullRootLinuxGate(t *testing.T) {
	root := filepath.Join(t.TempDir(), "gate root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(root, "aiig-unprivileged-record.x")
	closing := "unprivileged: PASS ./internal/updates TestA\nunprivileged: PASS 28 top-level tests / 32 required entries across 8 packages, 0 skipped\n"
	writeRec := func(body string) {
		if err := os.WriteFile(rec, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRec(closing)
	cmd := []string{"env", "AII_GO=go", "./test/run_race_scope.sh", "parallel"}
	call := func(only, record string) ([]string, error) {
		return scopeCommand(append([]string{root, only, record, "--"}, cmd...))
	}
	set := func(root, linux bool) {
		hook(t, &asRoot, func() bool { return root })
		hook(t, &onLinux, func() bool { return linux })
	}

	set(true, true)
	got, err := call("", rec)

	want := []string{"env", "AII_GO=go", "./test/run_race_scope.sh", "--answered", rec, fmt.Sprintf("%x", sha256.Sum256([]byte(closing))), "parallel"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("a full root Linux gate: %q %v, want %q", got, err, want)
	}
	for name, c := range map[string]struct{ rec, body string }{
		"no record":                           {"", ""},
		"a record not this gate's":            {filepath.Join(t.TempDir(), "x"), ""},
		"a record without its closing line":   {rec, "unprivileged: PASS ./internal/updates TestA\n"},
		"a closing line with output after it": {rec, closing + "unprivileged: FAIL ./internal/app late\n"},
	} {
		if c.body != "" {
			writeRec(c.body)
		}
		if got, err := call("", c.rec); err == nil {
			t.Errorf("%s: the scope would start as %q", name, got)
		}
		writeRec(closing)
	}
	set(false, true)
	if got, err := call("", rec); err != nil || !slices.Equal(got, cmd) {
		t.Errorf("another account: %q %v, want the command as given", got, err)
	}
	set(true, false)
	if got, err := call("", rec); err != nil || !slices.Equal(got, cmd) {
		t.Errorf("darwin: %q %v, want the command as given", got, err)
	}
	set(true, true)
	if got, err := call("scope", rec); err != nil || !slices.Equal(got, cmd) {
		t.Errorf("GATE_ONLY=scope: %q %v, want the command as given", got, err)
	}
}

func TestTheScopeReadsItsRecordBoundedAndWhole(t *testing.T) {
	hook(t, &asRoot, func() bool { return true })
	hook(t, &onLinux, func() bool { return true })
	const closing = "unprivileged: PASS ./internal/updates TestA\nunprivileged: PASS 28 top-level tests / 32 required entries across 8 packages, 0 skipped\n"
	scopeOf := func(t *testing.T, root, rec string) error {
		t.Helper()
		done := make(chan error, 1)

		go func() {
			_, err := run("scope", []string{root, "", rec, "--", "/bin/sh", "-c", "echo THE SCOPE STARTED WITH ITS RECORD TAKEN: $0 $1 $2; exit 3", "parallel"})
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("the scope call was held by its record's read")
			return nil
		}
	}
	for _, c := range []struct {
		name, says string
		make       func(t *testing.T, rec string)
	}{
		{"a named pipe", "not a regular file", func(t *testing.T, rec string) {
			if err := unix.Mkfifo(rec, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"a record larger than its bound", "more than the", func(t *testing.T, rec string) {
			if err := os.WriteFile(rec, []byte(closing), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Truncate(rec, 1<<20+1); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link to a whole record", "is a link", func(t *testing.T, rec string) {
			target := filepath.Join(filepath.Dir(rec), "target")
			if err := os.WriteFile(target, []byte(closing), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("target", rec); err != nil {
				t.Fatal(err)
			}
		}},
		{"a folder", "not a regular file", func(t *testing.T, rec string) {
			if err := os.Mkdir(rec, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"a closing line without its newline", "does not end with the stage's closing line", func(t *testing.T, rec string) {
			if err := os.WriteFile(rec, []byte(strings.TrimSuffix(closing, "\n")), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"an empty record", "does not end with the stage's closing line", func(t *testing.T, rec string) {
			if err := os.WriteFile(rec, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			rec := filepath.Join(root, "aiig-unprivileged-record.x")
			c.make(t, rec)
			var r refusal
			if err := scopeOf(t, root, rec); !errors.As(err, &r) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("the scope with %s: %v, want a refusal saying %q", c.name, err, c.says)
			}
		})
	}
}

func TestCompletedIsTheOneRuleOfTheClosingLine(t *testing.T) {
	const c = "unprivileged: PASS 28 top-level tests / 32 required entries across 8 packages, 0 skipped"
	for body, want := range map[string]bool{
		c + "\n": true,
		"unprivileged: PASS ./a TestA\n" + c + "\n": true,
		c:                                false,
		c + "\n\n":                       false,
		c + "\nlate\n":                   false,
		c + "\r\n":                       false,
		"\n":                             false,
		"":                               false,
		"unprivileged: PASS ./a TestA\n": false,
	} {
		if got := completed([]byte(body)); got != want {
			t.Errorf("completed(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestTheLogBesideTheRootGoesOnlyWithTheFolderMade(t *testing.T) {
	parent := t.TempDir()
	made := func() (string, string) {
		f := strings.Split(mustRun(t, "beside", parent, "suite"), "\t")
		if len(f) != 2 || filepath.Base(f[0]) != logName {
			t.Fatalf("beside printed %q", f)
		}
		return f[0], f[1]
	}
	log, id := made()
	if fi, err := os.Stat(filepath.Dir(log)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the log's folder: %v %v", fi, err)
	}
	if _, err := run("drop", []string{log, id}); err != nil || exists(filepath.Dir(log)) {
		t.Fatalf("the log made: %v", err)
	}
	log, id = made()
	dir := filepath.Dir(log)
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("drop", []string{log, id}); err == nil || !exists(log) {
		t.Fatalf("a folder put at its name: %v", err)
	}
}

func TestOnlyTheHooksAreSeams(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `Getenv("AII`) || strings.Contains(string(raw), "LookupEnv") {
		t.Error("main.go reads a variable of its own from its environment")
	}
}

func TestTheToolKnowsTheSourceItWasBuiltFrom(t *testing.T) {
	if err := verifySource("main.go"); err != nil {
		t.Fatalf("this package's own main.go: %v", err)
	}
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(other, append(raw, []byte("// an older or other helper\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifySource(other); err == nil {
		t.Fatal("a source that is not the tool's was accepted")
	}
	if out := mustRun(t, "self", "checkout", "go run ./test/gatetmp"); !strings.HasPrefix(out, "mode=checkout exe=go%20run%20./test/gatetmp sha256=") || !strings.Contains(out, " source=") || !strings.Contains(out, " path=") {
		t.Fatalf("self printed %q", out)
	}
}
