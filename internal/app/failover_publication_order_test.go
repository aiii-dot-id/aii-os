package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

const (
	failoverCleanupDeadlineMarker = "FAILOVER CLEANUP DEADLINE EXPIRED"
	outerTeardownWriteErrMarker   = "OUTER TEARDOWN SENTINEL WRITE ERROR"
)

type cleanupOutcome int

const (
	cleanupWorkerExited cleanupOutcome = iota
	cleanupDeadlineExpired
)

type guardedSave struct {
	done chan struct{}
	err  error
}

func (g *guardedSave) exited() bool {
	select {
	case <-g.done:
		return true
	default:
		return false
	}
}

func (g *guardedSave) wait(timeout time.Duration) (error, bool) {
	if g.exited() {
		return g.err, true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-g.done:
		return g.err, true
	case <-timer.C:
		if g.exited() {
			return g.err, true
		}
		return nil, false
	}
}

func (g *guardedSave) awaitOrExpire(timeoutC <-chan time.Time, cleanupWait time.Duration, label string, onDeadline func(string, time.Duration)) cleanupOutcome {
	select {
	case <-g.done:
		return cleanupWorkerExited
	case <-timeoutC:

		if g.exited() {
			return cleanupWorkerExited
		}
		if onDeadline != nil {
			onDeadline(label, cleanupWait)
		}
		return cleanupDeadlineExpired
	}
}

func (g *guardedSave) finishCleanup(letGo func(), cleanupWait time.Duration, label string, onDeadline func(string, time.Duration)) cleanupOutcome {
	if letGo != nil {
		letGo()
	}
	if g.exited() {
		return cleanupWorkerExited
	}
	timer := time.NewTimer(cleanupWait)
	defer timer.Stop()
	return g.awaitOrExpire(timer.C, cleanupWait, label, onDeadline)
}

func abortCleanupDeadlineExpired(label string, waited time.Duration) {
	fmt.Fprintf(os.Stderr, "%s (%s): worker still running after %s; ending isolated test process inconclusively without continuing into App/TempDir teardown\n",
		failoverCleanupDeadlineMarker, label, waited)
	os.Exit(2)
}

func holdAppFailoverStep(a *App, step string) (arrived <-chan struct{}, letGo func()) {
	arrivedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var first atomic.Bool
	var releaseOnce sync.Once
	letGo = func() {
		releaseOnce.Do(func() {
			close(releaseCh)
		})
	}

	a.failoverStep = func(s string) {
		if s == step && first.CompareAndSwap(false, true) {
			close(arrivedCh)
			<-releaseCh
		}
	}
	return arrivedCh, letGo
}

func startGuardedSaveWith(t *testing.T, label string, letGo func(), cleanupWait time.Duration, onDeadline func(string, time.Duration), fn func() error) *guardedSave {
	t.Helper()
	g := &guardedSave{done: make(chan struct{})}

	t.Cleanup(func() {
		_ = g.finishCleanup(letGo, cleanupWait, label, onDeadline)
	})
	go func() {
		defer close(g.done)
		g.err = fn()
	}()
	return g
}

func startGuardedSave(t *testing.T, label string, letGo func(), fn func() error) *guardedSave {
	t.Helper()
	return startGuardedSaveWith(t, label, letGo, 30*time.Second, abortCleanupDeadlineExpired, fn)
}

func listedProviderNames(entries []providerEntry) []string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name
	}
	return names
}

func gradeFailoverRedReceipt(exitCode int, logText string, requiredFailTests []string, requiredAssertions []string) (bool, string) {
	if strings.Contains(logText, failoverCleanupDeadlineMarker) {
		return false, "cleanup deadline expired marker present"
	}
	if strings.Contains(logText, "WARNING: DATA RACE") {
		return false, "data race detected"
	}
	if strings.Contains(logText, "inconclusive interleaving:") {
		return false, "inconclusive interleaving"
	}
	if strings.Contains(logText, "never reached failoverStep") {
		return false, "arrival timeout"
	}
	if exitCode != 1 {
		return false, fmt.Sprintf("exit code %d, want 1", exitCode)
	}
	lines := strings.Split(logText, "\n")
	for _, name := range requiredFailTests {
		prefix := "--- FAIL: " + name + " "
		found := false
		for _, ln := range lines {
			if strings.HasPrefix(ln, prefix) {
				found = true
				break
			}
		}
		if !found {
			return false, fmt.Sprintf("missing FAIL record for %s", name)
		}
	}
	for _, want := range requiredAssertions {
		if !strings.Contains(logText, want) {
			return false, fmt.Sprintf("missing required assertion %q", want)
		}
	}
	return true, "red"
}

func runGuardedSaveDeadlineChild(t *testing.T, mode, sentinel string) {
	t.Cleanup(func() {
		if err := os.WriteFile(sentinel, []byte("outer-teardown-ran\n"), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", outerTeardownWriteErrMarker, err)
			t.Errorf("%s: %v", outerTeardownWriteErrMarker, err)
		}
	})
	switch mode {
	case "exit":
		g := startGuardedSaveWith(t, "exiting-worker", func() {}, 5*time.Second, abortCleanupDeadlineExpired, func() error {
			return nil
		})
		if _, exited := g.wait(5 * time.Second); !exited {
			t.Fatal("exit-mode worker did not finish before body return")
		}
	case "delayed-exit":

		_ = startGuardedSaveWith(t, "delayed-exiting-worker", func() {}, 5*time.Second, abortCleanupDeadlineExpired, func() error {
			time.Sleep(40 * time.Millisecond)
			return nil
		})
	case "block":
		unblock := make(chan struct{})
		_ = startGuardedSaveWith(t, "stuck-worker", func() {}, 20*time.Millisecond, abortCleanupDeadlineExpired, func() error {
			<-unblock
			return nil
		})
	default:
		t.Fatalf("unknown subprocess mode %q", mode)
	}
}

func TestGuardedSaveCleanupOutcomes(t *testing.T) {
	if mode := os.Getenv("AII_GUARDED_SAVE_SUBPROC_MODE"); mode != "" {
		runGuardedSaveDeadlineChild(t, mode, os.Getenv("AII_GUARDED_SAVE_SUBPROC_SENTINEL"))
		return
	}

	t.Run("body_already_observed_completion", func(t *testing.T) {
		wantErr := errors.New("save failed cleanly")
		g := &guardedSave{done: make(chan struct{})}
		go func() {
			defer close(g.done)
			g.err = wantErr
		}()
		err, exited := g.wait(time.Second)
		if !exited || !errors.Is(err, wantErr) {
			t.Fatalf("body wait = (%v, %v), want (%v, true)", err, exited, wantErr)
		}
		var deadlineCalled atomic.Bool
		outcome := g.finishCleanup(func() {}, time.Nanosecond, "already-done", func(string, time.Duration) {
			deadlineCalled.Store(true)
		})
		if outcome != cleanupWorkerExited {
			t.Fatalf("cleanup outcome = %v, want cleanupWorkerExited", outcome)
		}
		if deadlineCalled.Load() {
			t.Fatal("onDeadline was called after body already observed completion")
		}
		err2, exited2 := g.wait(time.Nanosecond)
		if !exited2 || !errors.Is(err2, wantErr) {
			t.Fatalf("second wait = (%v, %v), want (%v, true)", err2, exited2, wantErr)
		}
	})

	t.Run("release_before_join_lets_late_worker_exit", func(t *testing.T) {
		releaseCh := make(chan struct{})
		var releaseOnce sync.Once
		letGo := func() {
			releaseOnce.Do(func() { close(releaseCh) })
		}
		g := &guardedSave{done: make(chan struct{})}
		go func() {
			defer close(g.done)
			<-releaseCh
		}()
		var deadlineCalled atomic.Bool
		outcome := g.finishCleanup(letGo, 2*time.Second, "late-worker", func(string, time.Duration) {
			deadlineCalled.Store(true)
		})
		if outcome != cleanupWorkerExited {
			t.Fatalf("cleanup outcome = %v, want cleanupWorkerExited", outcome)
		}
		if deadlineCalled.Load() {
			t.Fatal("onDeadline was called even though release unblocked worker before deadline")
		}
		if !g.exited() {
			t.Fatal("worker reported exited but done channel is still open")
		}
	})

	t.Run("both_ready_prefers_worker_exited", func(t *testing.T) {
		g := &guardedSave{done: make(chan struct{})}
		close(g.done)
		readyTimer := make(chan time.Time)
		close(readyTimer)
		var deadlineCalled atomic.Bool
		for i := 0; i < 200; i++ {
			outcome := g.awaitOrExpire(readyTimer, 20*time.Millisecond, "both-ready", func(string, time.Duration) {
				deadlineCalled.Store(true)
			})
			if outcome != cleanupWorkerExited {
				t.Fatalf("iteration %d: outcome = %v, want cleanupWorkerExited", i, outcome)
			}
		}
		if deadlineCalled.Load() {
			t.Fatal("onDeadline was called when both done and timer were already ready")
		}
	})

	t.Run("delayed_worker_past_deadline_reports_expired", func(t *testing.T) {
		unblock := make(chan struct{})
		var released atomic.Bool
		g := &guardedSave{done: make(chan struct{})}
		go func() {
			defer close(g.done)
			<-unblock
		}()
		var deadlineCalled atomic.Bool
		var exitedWhenDeadlineFired bool
		outcome := g.finishCleanup(func() { released.Store(true) }, 20*time.Millisecond, "delayed-worker", func(string, time.Duration) {
			deadlineCalled.Store(true)
			exitedWhenDeadlineFired = g.exited()
		})
		if !released.Load() {
			t.Error("letGo was not called before joining")
		}
		if outcome != cleanupDeadlineExpired {
			t.Errorf("cleanup outcome = %v, want cleanupDeadlineExpired", outcome)
		}
		if !deadlineCalled.Load() {
			t.Error("onDeadline was not invoked when worker outlived cleanup deadline")
		}
		if exitedWhenDeadlineFired {
			t.Error("worker appeared exited when deadline fired")
		}
		if g.exited() {
			t.Error("worker exited unexpectedly before unblock")
		}
		close(unblock)
		if _, exited := g.wait(2 * time.Second); !exited {
			t.Fatal("delayed worker did not exit after explicit test unblock")
		}
	})

	runSubproc := func(t *testing.T, mode, sentinel string) ([]byte, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestGuardedSaveCleanupOutcomes$")
		cmd.Env = append(os.Environ(),
			"AII_GUARDED_SAVE_SUBPROC_MODE="+mode,
			"AII_GUARDED_SAVE_SUBPROC_SENTINEL="+sentinel,
		)
		return cmd.CombinedOutput()
	}

	t.Run("matched_child_reaches_outer_teardown_and_writes_sentinel", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "outer-teardown-ran")
		out, err := runSubproc(t, "exit", sentinel)
		if err != nil {
			t.Fatalf("matched child failed: err=%v output=%q", err, string(out))
		}
		data, readErr := os.ReadFile(sentinel)
		if readErr != nil {
			t.Fatalf("matched child did not write outer teardown sentinel: %v (output=%q)", readErr, string(out))
		}
		if string(data) != "outer-teardown-ran\n" {
			t.Fatalf("unexpected sentinel content %q", string(data))
		}
	})

	t.Run("delayed_exit_child_reaches_outer_teardown_and_writes_sentinel", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "outer-teardown-ran")
		out, err := runSubproc(t, "delayed-exit", sentinel)
		if err != nil {
			t.Fatalf("delayed-exit child failed: err=%v output=%q", err, string(out))
		}
		data, readErr := os.ReadFile(sentinel)
		if readErr != nil {
			t.Fatalf("delayed-exit child did not write outer teardown sentinel: %v (output=%q)", readErr, string(out))
		}
		if string(data) != "outer-teardown-ran\n" {
			t.Fatalf("unexpected sentinel content %q", string(data))
		}
	})

	t.Run("outer_teardown_sentinel_write_error_is_observable", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "missing-subdir", "outer-teardown-ran")
		out, err := runSubproc(t, "exit", sentinel)
		if err == nil {
			t.Fatalf("expected nonzero exit when outer teardown cannot write sentinel, output=%q", string(out))
		}
		if !strings.Contains(string(out), outerTeardownWriteErrMarker) {
			t.Errorf("child output missing %q: %q", outerTeardownWriteErrMarker, string(out))
		}
	})

	t.Run("delayed_exit_outer_teardown_write_error_is_observable", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "missing-subdir", "outer-teardown-ran")
		out, err := runSubproc(t, "delayed-exit", sentinel)
		if err == nil {
			t.Fatalf("expected nonzero exit when delayed-exit outer teardown cannot write sentinel, output=%q", string(out))
		}
		if !strings.Contains(string(out), outerTeardownWriteErrMarker) {
			t.Errorf("child output missing %q: %q", outerTeardownWriteErrMarker, string(out))
		}
	})

	t.Run("default_deadline_aborts_before_outer_teardown", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "outer-teardown-ran")
		out, err := runSubproc(t, "block", sentinel)
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("expected exit error from deadline abort child, got err=%v output=%q", err, string(out))
		}
		if exitErr.ExitCode() != 2 {
			t.Errorf("child exit code = %d, want 2 (output=%q)", exitErr.ExitCode(), string(out))
		}
		if !strings.Contains(string(out), failoverCleanupDeadlineMarker) {
			t.Errorf("child output missing %q: %q", failoverCleanupDeadlineMarker, string(out))
		}
		if strings.Contains(string(out), outerTeardownWriteErrMarker) {
			t.Errorf("outer teardown attempted to write sentinel despite deadline abort: %q", string(out))
		}
		if _, statErr := os.Stat(sentinel); !os.IsNotExist(statErr) {
			t.Errorf("outer t.Cleanup teardown ran despite deadline abort (sentinel stat err=%v)", statErr)
		}
	})
}

func TestFailoverRedReceiptGrading(t *testing.T) {
	requiredFailTests := []string{
		"TestFailoverListedAndHeldSecretsAreNotRevertedByOlderSettingsSave",
		"TestStaleSettingsSaveDoesNotWipeLaterFailoverInUse",
	}
	line1 := "    failover_publication_order_test.go:618: older settings save reverted failoverListed: got names=[Beta] (count=1), want [Gamma]"
	line2 := "    failover_publication_order_test.go:621: older settings save dropped active failover provider Gamma's key from heldSecrets() (listed names=[Beta], count=1)"
	line3 := "    failover_publication_order_test.go:690: older settings save reverted failoverListed: got names=[B] (count=1), want [C]"
	line4 := "    failover_publication_order_test.go:699: stale settings save wiped live failover to C: third question failed (A turns=2, B heard=0, C turns=1): down"
	requiredAssertions := []string{
		"failover_publication_order_test.go:618: older settings save reverted failoverListed:",
		"failover_publication_order_test.go:621: older settings save dropped active failover provider Gamma's key from heldSecrets()",
		"failover_publication_order_test.go:690: older settings save reverted failoverListed:",
		"failover_publication_order_test.go:699: stale settings save wiped live failover to C:",
	}
	fail1 := "--- FAIL: TestFailoverListedAndHeldSecretsAreNotRevertedByOlderSettingsSave (0.10s)"
	fail2 := "--- FAIL: TestStaleSettingsSaveDoesNotWipeLaterFailoverInUse (0.10s)"
	goodLog := strings.Join([]string{fail1, line1, line2, fail2, line3, line4, "FAIL"}, "\n")

	t.Run("accepts_exit_1_with_both_fail_records_and_all_four_assertions", func(t *testing.T) {
		ok, reason := gradeFailoverRedReceipt(1, goodLog, requiredFailTests, requiredAssertions)
		if !ok {
			t.Fatalf("expected valid red receipt, got rejected: %s", reason)
		}
	})

	t.Run("refuses_cleanup_deadline_marker_even_with_exit_1_and_earlier_assertions", func(t *testing.T) {
		contaminated := goodLog + "\n" + failoverCleanupDeadlineMarker + " (first settings save): worker still running after 30s\n"
		ok, reason := gradeFailoverRedReceipt(1, contaminated, requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted receipt containing cleanup-deadline marker with exit 1 and earlier assertions")
		}
		if !strings.Contains(reason, "cleanup deadline expired") {
			t.Errorf("unexpected rejection reason: %q", reason)
		}
	})

	t.Run("refuses_missing_second_test_reverted_assertion", func(t *testing.T) {
		missingL3 := strings.Join([]string{fail1, line1, line2, fail2, line4, "FAIL"}, "\n")
		ok, reason := gradeFailoverRedReceipt(1, missingL3, requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted receipt missing second test's reverted failoverListed assertion")
		}
		if !strings.Contains(reason, "failover_publication_order_test.go:690:") {
			t.Errorf("unexpected rejection reason: %q", reason)
		}
	})

	t.Run("refuses_missing_first_test_fail_record", func(t *testing.T) {
		missingFail1 := strings.Join([]string{line1, line2, fail2, line3, line4, "FAIL"}, "\n")
		ok, reason := gradeFailoverRedReceipt(1, missingFail1, requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted receipt missing first test FAIL record")
		}
		if !strings.Contains(reason, "TestFailoverListedAndHeldSecretsAreNotRevertedByOlderSettingsSave") {
			t.Errorf("unexpected rejection reason: %q", reason)
		}
	})

	t.Run("refuses_missing_second_test_fail_record", func(t *testing.T) {
		missingFail2 := strings.Join([]string{fail1, line1, line2, line3, line4, "FAIL"}, "\n")
		ok, reason := gradeFailoverRedReceipt(1, missingFail2, requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted receipt missing second test FAIL record")
		}
		if !strings.Contains(reason, "TestStaleSettingsSaveDoesNotWipeLaterFailoverInUse") {
			t.Errorf("unexpected rejection reason: %q", reason)
		}
	})

	t.Run("refuses_exit_2_cleanup_abort", func(t *testing.T) {
		ok, _ := gradeFailoverRedReceipt(2, failoverCleanupDeadlineMarker+"\n", requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted exit code 2")
		}
	})

	t.Run("refuses_inconclusive_interleaving", func(t *testing.T) {
		ok, _ := gradeFailoverRedReceipt(1, goodLog+"\ninconclusive interleaving: second save did not finish\n", requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted inconclusive interleaving")
		}
	})

	t.Run("refuses_exit_0_green", func(t *testing.T) {
		ok, _ := gradeFailoverRedReceipt(0, goodLog, requiredFailTests, requiredAssertions)
		if ok {
			t.Fatal("grader accepted exit code 0 as red")
		}
	})
}

func TestFailoverListedAndHeldSecretsAreNotRevertedByOlderSettingsSave(t *testing.T) {
	dir := t.TempDir()
	keyB := "FailoverOrderBetaKey" + strings.Repeat("b", 14)
	keyC := "FailoverOrderGammaKey" + strings.Repeat("c", 14)
	writeTestProviders(t, dir, harnessEntry,
		providerEntry{Name: "Beta", APIType: "openai", URL: "https://beta.invalid/v1", APIKey: keyB, DefaultModel: "b", Models: []string{"b"}},
		providerEntry{Name: "Gamma", APIType: "openai", URL: "https://gamma.invalid/v1", APIKey: keyC, DefaultModel: "g", Models: []string{"g"}},
	)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.LLM = LLMConfig{Provider: "test", Model: "m"}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	t.Cleanup(a.bgCancel)

	choice := func(provider, model string) []any {
		return []any{map[string]any{"provider": provider, "model": model}}
	}
	isHeld := func(secret string) bool {
		t.Helper()
		removed, _, err := secretscreen.Find(ledger.EventExperienceCreate, []byte(`{"id":"e1","content":"leaked `+secret+`."}`), a.heldSecrets())
		return err == nil && len(removed) == 1 && removed[0].Kind == secretscreen.KindHeld
	}

	arrived, letGo := holdAppFailoverStep(a, "before-apply")
	firstSave := startGuardedSave(t, "first settings save", letGo, func() error {
		_, err := a.applyConfigChange(map[string]any{"llm.failover": choice("Beta", "b")})
		return err
	})
	arrivedTimer := time.NewTimer(30 * time.Second)
	select {
	case <-arrived:
		arrivedTimer.Stop()
	case <-firstSave.done:
		arrivedTimer.Stop()
		t.Fatalf("first settings save ended before pausing at failoverStep: %v", firstSave.err)
	case <-arrivedTimer.C:
		t.Fatal("first settings save never reached failoverStep")
	}

	secondSave := startGuardedSave(t, "second settings save", letGo, func() error {
		_, err := a.applyConfigChange(map[string]any{"llm.failover": choice("Gamma", "g")})
		return err
	})
	secondErr, secondExited := secondSave.wait(5 * time.Second)
	if !secondExited {
		t.Fatal("inconclusive interleaving: second settings save did not finish while first save was paused at failoverStep")
	}
	if secondErr != nil {
		t.Fatalf("second settings save failed: %v", secondErr)
	}

	if got := a.configSnapshot().LLM.Failover; !reflect.DeepEqual(got, []FailoverChoice{{Provider: "Gamma", Model: "g"}}) {
		t.Fatalf("rig: second save did not publish Gamma while first save was held: count=%d", len(got))
	}
	preNames := listedProviderNames(a.failoverListed())
	if !reflect.DeepEqual(preNames, []string{"Gamma"}) || !isHeld(keyC) {
		t.Fatalf("rig: before release, Gamma was not listed and screened (listed names=%v, count=%d, keyC_held=%v)", preNames, len(preNames), isHeld(keyC))
	}

	letGo()
	firstErr, firstExited := firstSave.wait(30 * time.Second)
	if !firstExited {
		t.Fatal("first settings save did not finish within 30s after release")
	}
	if firstErr != nil {
		t.Fatalf("first settings save returned error: %v", firstErr)
	}

	active := a.configSnapshot().LLM.Failover
	if len(active) != 1 || active[0].Provider != "Gamma" {
		t.Errorf("active configSnapshot llm.failover count=%d does not name Gamma", len(active))
	}
	gotNames := listedProviderNames(a.failoverListed())
	if !reflect.DeepEqual(gotNames, []string{"Gamma"}) {
		t.Errorf("older settings save reverted failoverListed: got names=%v (count=%d), want [Gamma]", gotNames, len(gotNames))
	}
	if !isHeld(keyC) {
		t.Errorf("older settings save dropped active failover provider Gamma's key from heldSecrets() (listed names=%v, count=%d)", gotNames, len(gotNames))
	}
}

func TestStaleSettingsSaveDoesNotWipeLaterFailoverInUse(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
	beta := newFakeProvider(t, "B", "fake-b")
	gamma := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, first, []*fakeProvider{beta, gamma}, nil)
	cfg := app.configSnapshot()
	if _, err := saveConfig(&cfg); err != nil {
		t.Fatal(err)
	}

	choice := func(p *fakeProvider) []any {
		return []any{map[string]any{"provider": p.name, "model": p.model}}
	}

	arrived, letGo := holdAppFailoverStep(app, "before-apply")
	firstSave := startGuardedSave(t, "first settings save", letGo, func() error {
		_, err := app.applyConfigChange(map[string]any{"llm.failover": choice(beta)})
		return err
	})
	arrivedTimer := time.NewTimer(30 * time.Second)
	select {
	case <-arrived:
		arrivedTimer.Stop()
	case <-firstSave.done:
		arrivedTimer.Stop()
		t.Fatalf("first settings save ended before pausing at failoverStep: %v", firstSave.err)
	case <-arrivedTimer.C:
		t.Fatal("first settings save never reached failoverStep")
	}

	secondSave := startGuardedSave(t, "second settings save", letGo, func() error {
		_, err := app.applyConfigChange(map[string]any{"llm.failover": choice(gamma)})
		return err
	})
	secondErr, secondExited := secondSave.wait(5 * time.Second)
	if !secondExited {
		t.Fatal("inconclusive interleaving: second settings save did not finish while first save was paused at failoverStep")
	}
	if secondErr != nil {
		t.Fatalf("second settings save failed: %v", secondErr)
	}

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")
	if gamma.turnSaying("second question") == "" {
		t.Fatalf("inconclusive interleaving: second turn did not reach C before release (A turns=%d, B heard=%d, C turns=%d)",
			len(first.turnBodies()), beta.heard(), len(gamma.turnBodies()))
	}

	letGo()
	firstErr, firstExited := firstSave.wait(30 * time.Second)
	if !firstExited {
		t.Fatal("first settings save did not finish within 30s after release")
	}
	if firstErr != nil {
		t.Fatalf("first settings save returned error: %v", firstErr)
	}

	gotNames := listedProviderNames(app.failoverListed())
	if !reflect.DeepEqual(gotNames, []string{"C"}) {
		t.Errorf("older settings save reverted failoverListed: got names=%v (count=%d), want [C]", gotNames, len(gotNames))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.acquireTurn(ctx); err != nil {
		t.Fatalf("acquire turn for third question: %v", err)
	}
	if _, err := app.observeChat(ctx, "third question", func(kind, name, args string) {}); err != nil {
		t.Errorf("stale settings save wiped live failover to C: third question failed (A turns=%d, B heard=%d, C turns=%d): %v",
			len(first.turnBodies()), beta.heard(), len(gamma.turnBodies()), err)
		return
	}
	if gamma.turnSaying("third question") == "" {
		t.Errorf("third question was not answered by active failover C (A turns=%d, B heard=%d, C turns=%d)",
			len(first.turnBodies()), beta.heard(), len(gamma.turnBodies()))
	}
	if beta.heard() != 0 {
		t.Errorf("superseded failover B heard %d request(s)", beta.heard())
	}
}
