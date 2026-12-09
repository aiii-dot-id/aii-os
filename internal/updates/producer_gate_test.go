package updates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func TestMain(m *testing.M) {
	if answer, ok := os.LookupEnv("AII_UPDATES_VERSION_ANSWER"); ok {
		if image := os.Getenv("AII_UPDATES_VERSION_GRANDCHILD"); image != "" {
			gc := exec.Command(image)
			gc.Env = append(os.Environ(), "AII_UPDATES_VERSION_GRANDCHILD=", "AII_UPDATES_VERSION_ANSWER=", "AII_UPDATES_VERSION_SLEEP_MS=6000")
			gc.Stdout = os.Stdout
			_ = gc.Start()
		}
		if ms, _ := strconv.Atoi(os.Getenv("AII_UPDATES_VERSION_SLEEP_MS")); ms > 0 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
		fmt.Print(answer)
		code, _ := strconv.Atoi(os.Getenv("AII_UPDATES_VERSION_EXIT"))
		os.Exit(code)
	}
	os.Exit(m.Run())
}

type gateRig struct {
	exe, data string
	gate      *ProducerGate
}

func newGateRig(t *testing.T, answer string) *gateRig {
	t.Helper()
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		t.Skip("no daemon to ask on " + runtime.GOOS)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "aii")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	copyFile(t, os.Args[0], exe)
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AII_UPDATES_VERSION_ANSWER", answer)
	return &gateRig{exe: exe, data: data, gate: &ProducerGate{dataDir: data, exePath: exe}}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func (r *gateRig) target(t *testing.T) target {
	t.Helper()
	tgt, err := targetOf(r.exe)
	if err != nil {
		t.Fatal(err)
	}
	return tgt
}

func wantClosed(t *testing.T, err error, because string) {
	t.Helper()
	if !errors.Is(err, ErrProducerGateClosed) || !strings.Contains(err.Error(), because) {
		t.Fatalf("WANT THE GATE CLOSED, saying %q; got: %v", because, err)
	}
}

const reader = "AII OS v0.2.3 (build test)\n"

func TestTheProducerGateAdmitsOnlyASettledReader(t *testing.T) {
	t.Run("a settled reader", func(t *testing.T) {
		r := newGateRig(t, reader)
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatalf("a settled 0.2.3 was not admitted: %v", err)
		}
		if err := r.gate.Open(); err != nil {
			t.Fatalf("Open after admission: %v", err)
		}
	})
	t.Run("not admitted, Open is closed", func(t *testing.T) {
		r := newGateRig(t, reader)
		wantClosed(t, r.gate.Open(), "has not been admitted")
	})
	for _, c := range []struct {
		name, answer, exit, sleep, because string
		within                             time.Duration
	}{
		{"older than the first reader", "AII OS v0.1.23 (build old)\n", "", "", "older than 0.2.0", time.Minute},
		{"not a version line", "aii 0.2.3\n", "", "", "not its version line", time.Minute},
		{"overlong", reader + strings.Repeat("x", 5000), "", "", "longer than", time.Minute},
		{"a nonzero exit", reader, "3", "", "did not answer -version", time.Minute},
		{"no answer within the caller's time", reader, "", "8000", "did not answer -version", 3 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newGateRig(t, c.answer)
			t.Setenv("AII_UPDATES_VERSION_EXIT", c.exit)
			t.Setenv("AII_UPDATES_VERSION_SLEEP_MS", c.sleep)
			ctx, cancel := context.WithTimeout(context.Background(), c.within)
			defer cancel()
			wantClosed(t, r.gate.Admit(ctx), c.because)
			if r.gate.Open() == nil {
				t.Fatal("a refused admission was cached as an admission")
			}

			t.Setenv("AII_UPDATES_VERSION_ANSWER", reader)
			t.Setenv("AII_UPDATES_VERSION_EXIT", "")
			t.Setenv("AII_UPDATES_VERSION_SLEEP_MS", "")
			if err := r.gate.Admit(context.Background()); err != nil {
				t.Fatalf("a refusal was cached: %v", err)
			}
		})
	}
	t.Run("another owner's update in flight", func(t *testing.T) {
		r := newGateRig(t, reader)
		tgt := r.target(t)
		if err := os.WriteFile(tgt.record, []byte(`{"owner":"/elsewhere/another-identity"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Admit(context.Background()), "in flight")
	})
	t.Run("an update's backup beside the program", func(t *testing.T) {
		r := newGateRig(t, reader)
		if err := os.WriteFile(r.target(t).backup, []byte("the previous program"), 0o755); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Admit(context.Background()), "backup stands")
	})
	t.Run("the update lock held by a replacement", func(t *testing.T) {
		r := newGateRig(t, reader)
		release, err := lockTarget(r.target(t))
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		wantClosed(t, r.gate.Admit(context.Background()), "lock is not free")
	})
	t.Run("in flight after admission", func(t *testing.T) {
		r := newGateRig(t, reader)
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r.target(t).record, []byte(`{"owner":"/elsewhere/another-identity"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Open(), "in flight")
	})
}

func TestAChangedProgramKeepsProductionHeldUntilARestart(t *testing.T) {
	t.Run("replaced while it answers", func(t *testing.T) {
		r := newGateRig(t, reader)
		t.Setenv("AII_UPDATES_VERSION_SLEEP_MS", "4000")
		var admitted error
		done := make(chan struct{})
		go func() { admitted = r.gate.Admit(context.Background()); close(done) }()

		t.Cleanup(func() { <-done })
		time.Sleep(2 * time.Second)
		replaceImage(t, r.exe)
		<-done
		wantClosed(t, admitted, "changed since it was admitted")
	})
	t.Run("replaced after admission, and put back", func(t *testing.T) {
		r := newGateRig(t, reader)
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile(r.exe)
		if err != nil {
			t.Fatal(err)
		}
		replaceImage(t, r.exe)
		wantClosed(t, r.gate.Open(), "changed since it was admitted")
		back := r.exe + ".back"
		if err := os.WriteFile(back, original, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(back, r.exe); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Open(), "changed since it was admitted")
		wantClosed(t, r.gate.Admit(context.Background()), "changed since it was admitted")
	})
	t.Run("retargeted through a link after admission", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("a symbolic link needs a privilege the rig does not hold on Windows; a junction is targetOf's own test")
		}
		r := newGateRig(t, reader)
		link := filepath.Join(filepath.Dir(r.exe), "aii-link")
		if err := os.Symlink(r.exe, link); err != nil {
			t.Fatal(err)
		}
		r.gate.exePath = link
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(filepath.Dir(r.exe), "aii-other")
		copyFile(t, r.exe, other)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, link); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Open(), "production stays held until a restart")
	})
}

func replaceImage(t *testing.T, exe string) {
	t.Helper()
	staged := exe + ".staged"
	copyFile(t, exe, staged)
	f, err := os.OpenFile(staged, os.O_APPEND|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("another image")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if published, err := atomicfile.ReplaceExecutable(staged, exe); err != nil {
		t.Fatalf("replace the image (published %v): %v", published, err)
	}
}

func TestTheProducerGateHoldsCompanionStateTheFirstAdmissionAndItsWholeQuery(t *testing.T) {
	t.Run("an incomplete install", func(t *testing.T) {
		r := newGateRig(t, reader)
		tgt := r.target(t)
		if tgt.incomplete == "" {
			t.Fatal("rig: a bare install names no incomplete marker")
		}
		if err := os.WriteFile(tgt.incomplete, []byte(`{"new_sha256":"x"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Admit(context.Background()), "install is incomplete")
		if err := os.Remove(tgt.incomplete); err != nil {
			t.Fatal(err)
		}
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatalf("the marker retired, the gate still closed: %v", err)
		}
		if err := os.WriteFile(tgt.incomplete, []byte(`{"new_sha256":"x"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Open(), "install is incomplete")
	})
	t.Run("overlapping first admissions of one image", func(t *testing.T) {
		r := newGateRig(t, reader)
		hold, release := make(chan struct{}), make(chan struct{})
		r.gate.entered = func() { hold <- struct{}{}; <-release }
		second := make(chan error, 1)
		go func() { second <- r.gate.Admit(context.Background()) }()
		<-hold
		r.gate.entered = nil
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatal(err)
		}
		r.gate.mu.Lock()
		first := r.gate.baseline
		r.gate.mu.Unlock()
		close(release)
		if err := <-second; err != nil {
			t.Fatalf("an overlapping admission of the same image was refused: %v", err)
		}
		r.gate.mu.Lock()
		after := r.gate.baseline
		r.gate.mu.Unlock()
		if first == nil || after != first {
			t.Fatal("A SECOND ADMISSION REPLACED THE FIRST BASELINE")
		}
	})
	t.Run("overlapping first admissions of two images", func(t *testing.T) {
		r := newGateRig(t, reader)
		hold, release := make(chan struct{}), make(chan struct{})
		r.gate.entered = func() { hold <- struct{}{}; <-release }
		second := make(chan error, 1)
		go func() { second <- r.gate.Admit(context.Background()) }()
		<-hold
		r.gate.entered = nil
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatal(err)
		}
		replaceImage(t, r.exe)
		close(release)
		wantClosed(t, <-second, "production stays held until a restart")
		wantClosed(t, r.gate.Open(), "production stays held until a restart")
	})
	t.Run("a daemon that leaves its output held open", func(t *testing.T) {
		r := newGateRig(t, reader)

		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("AII_UPDATES_VERSION_GRANDCHILD", self)
		start := time.Now()
		err = r.gate.Admit(context.Background())
		if took := time.Since(start); took > versionQueryTime/2 {
			t.Fatalf("THE QUERY WAITED %v ON A PIPE ITS DAEMON LEFT OPEN (%v)", took, err)
		}
		wantClosed(t, err, "did not answer -version")
	})
}

func TestTheProducerGateIsHeldByAnEarlierBuildsUpdaterFiles(t *testing.T) {
	t.Run("the pending marker alone", func(t *testing.T) {
		r := newGateRig(t, reader)
		pending := filepath.Join(r.data, pendingFile)
		if err := os.WriteFile(pending, []byte("0.2.2"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Admit(context.Background()), "an earlier build's updater files stand")
		if err := r.gate.Admit(context.Background()); err == nil || !strings.Contains(err.Error(), pending) {
			t.Fatalf("the refusal does not name the pending marker %s: %v", pending, err)
		}
		if r.gate.Open() == nil {
			t.Fatal("production opened with an earlier build's pending marker in the data directory")
		}
	})
	t.Run("a directory where a marker file belongs", func(t *testing.T) {
		r := newGateRig(t, reader)
		if err := os.Mkdir(filepath.Join(r.data, previousFile), 0o700); err != nil {
			t.Fatal(err)
		}
		wantClosed(t, r.gate.Admit(context.Background()), "whether an earlier build's updater files stand")
		if r.gate.Open() == nil {
			t.Fatal("production opened with an unreadable earlier-build entry")
		}
	})
	t.Run("neither marker", func(t *testing.T) {
		r := newGateRig(t, reader)
		if err := r.gate.Admit(context.Background()); err != nil {
			t.Fatalf("a healthy install was refused: %v", err)
		}
		if err := r.gate.Open(); err != nil {
			t.Fatalf("a healthy install's admitted gate did not open: %v", err)
		}
	})
}

func TestTheProducerGateClosesWhenAnEarlierBuildsUpdaterFileAppearsAfterAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		place      func(path string) error
		file       string
	}{
		{"the pending marker", "an earlier build's updater files stand", func(p string) error { return os.WriteFile(p, []byte("0.2.2"), 0o600) }, pendingFile},
		{"the previous marker", "an earlier build's updater files stand", func(p string) error { return os.WriteFile(p, []byte("0.2.2"), 0o600) }, previousFile},
		{"a directory where a marker file belongs", "whether an earlier build's updater files stand", func(p string) error { return os.Mkdir(p, 0o700) }, previousFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newGateRig(t, reader)
			if err := r.gate.Admit(context.Background()); err != nil {
				t.Fatalf("a healthy install was refused: %v", err)
			}
			if err := r.gate.Open(); err != nil {
				t.Fatalf("a healthy install's admitted gate did not open: %v", err)
			}
			path := filepath.Join(r.data, tc.file)
			if err := tc.place(path); err != nil {
				t.Fatal(err)
			}
			err := r.gate.Open()
			wantClosed(t, err, tc.want)
			if strings.Contains(err.Error(), "has not been admitted") {
				t.Fatalf("Open refused for want of admission, not for the marker: %v", err)
			}
			if tc.want == "an earlier build's updater files stand" && !strings.Contains(err.Error(), path) {
				t.Fatalf("the refusal does not name %s: %v", path, err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := r.gate.Open(); err != nil {
				t.Fatalf("with the earlier build's file gone the gate stayed closed: %v", err)
			}
		})
	}
}
