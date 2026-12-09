//go:build linux

package pluginhost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

// standinProbe writes a stand-in bubblewrap of the given shell body into a fresh folder and returns its path.
func standinProbe(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "bwrap")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// A SIGNAL THAT CANNOT BE SENT DOES NOT HOLD THE STOP. The group's SIGKILL is made to fail and the
// stand-in lives five seconds: the stop must still return the cancellation within the probe's end bound and a
// margin, saying that a process it started may still be running.
func TestAProbeWhoseGroupCannotBeEndedStillLetsTheStopGo(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })
	probeKill = func(int, syscall.Signal) error { return unix.EPERM }
	t.Cleanup(func() { probeKill = unix.Kill })
	standin := standinProbe(t, "exec sleep 5")
	ctx, cancel := context.WithCancel(context.Background())
	stop := time.AfterFunc(300*time.Millisecond, cancel)
	t.Cleanup(func() { stop.Stop(); cancel() })
	began := time.Now()
	err := checkNamespace(ctx, standin, oswall.StartWait(30))
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("A FAILED SIGNAL HELD THE STOP: %s, against a stop at 0.3s and a probe that lives 5s", took)
	}
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "may still be running") {
		t.Fatalf("the stop must return the cancellation and say what may be left, got %v", err)
	}
}

// AN EXIT NOT SEEN IS NOT AN EXIT. waitid is made to answer ECHILD: the probe's group is then not
// known to be its own, so no signal may be sent to it on the strength of that answer, and what is left is said.
func TestAnExitThatWasNotSeenSendsNoSignalToTheGroup(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })
	var kills atomic.Int32
	probeKill = func(int, syscall.Signal) error { kills.Add(1); return nil }
	probeWaitid = func(int, int, *unix.Siginfo, int, *unix.Rusage) error { return unix.ECHILD }
	t.Cleanup(func() { probeKill = unix.Kill; probeWaitid = unix.Waitid })
	err := checkNamespace(context.Background(), standinProbe(t, "exit 0"), oswall.StartWait(30))
	if n := kills.Load(); n != 0 {
		t.Fatalf("A SIGNAL WAS SENT TO A GROUP NOT KNOWN TO BE THE PROBE'S: %d", n)
	}
	if err == nil || !strings.Contains(err.Error(), "may still be running") {
		t.Fatalf("an exit not seen must not be taken as proof, and must be said, got %v", err)
	}
	if namespaceProven.Load() {
		t.Fatal("nothing was proved")
	}
}

// AN EARLIER GROUP LEFT UNENDED IS NOT FORGOTTEN BY A LATER SUCCESS. The first attempt fails and its
// group's SIGKILL is made to fail; the second succeeds. The probe must still say what may be left, and prove nothing.
func TestAnUnendedGroupIsNotForgottenByALaterSuccess(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })
	var calls atomic.Int32
	probeKill = func(pid int, sig syscall.Signal) error {
		if calls.Add(1) == 1 {
			return unix.EPERM
		}
		return unix.Kill(pid, sig)
	}
	t.Cleanup(func() { probeKill = unix.Kill })
	seen := filepath.Join(t.TempDir(), "seen")
	standin := standinProbe(t, "if [ -e "+strconv.Quote(seen)+" ]; then exit 0; fi\n: > "+strconv.Quote(seen)+"\nexit 1")
	err := checkNamespace(context.Background(), standin, oswall.StartWait(30))
	if err == nil || !strings.Contains(err.Error(), "may still be running") {
		t.Fatalf("an earlier unended group must still be said after a later success, got %v", err)
	}
	if namespaceProven.Load() {
		t.Fatal("a probe whose earlier group was left unended proved nothing")
	}
}

// A HOST STOP IS NOT HELD BY THE PROBE, AND WHAT THE PROBE STARTED DOES NOT OUTLIVE IT. App.stop must not wait on
// checkNamespace when an output pipe is still held by a child the probe started. The stand-in bubblewrap leaves a
// child holding the probe's output and the write end of a FIFO; the child writes one byte there when it is up, and
// the probe is stopped only after the test has read that byte. Afterwards a read of the FIFO's end, made with
// read(2) on a non-blocking descriptor and so never waiting, says EAGAIN while a writer is left and end of file
// once none is, so the child's end is seen with no process number read or signalled. The stop must return the
// cancellation within five seconds and the child must be gone within three after that.
func TestAStoppedProbeIsNotHeldByWhatItStarted(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })
	dir := t.TempDir()
	fifo := filepath.Join(dir, "held")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	rfd, err := syscall.Open(fifo, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(rfd) })
	// read1 reads at most one byte without waiting: n, or 0 at end of file, or -1 with EAGAIN while a writer holds it.
	read1 := func() (int, error) {
		var b [1]byte
		return syscall.Read(rfd, b[:])
	}
	standin := filepath.Join(dir, "bwrap")
	script := "#!/bin/sh\n( exec 3>" + strconv.Quote(fifo) + "; printf u >&3; exec sleep 20 ) &\nexec sleep 20\n"
	if err := os.WriteFile(standin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	type result struct {
		err  error
		took time.Duration
	}
	done := make(chan result, 1)
	go func() {
		began := time.Now()
		err := checkNamespace(ctx, standin, oswall.StartWait(30))
		done <- result{err, time.Since(began)}
	}()
	for up := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if n, _ := read1(); n == 1 {
			break
		}
		if time.Now().After(up) {
			t.Fatal("the stand-in's child never wrote that it was up")
		}
	}
	stopped := time.Now()
	cancel()
	var r result
	select {
	case r = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the stopped probe did not return in 30s")
	}
	if !errors.Is(r.err, context.Canceled) {
		t.Fatalf("a stopped probe must return the cancellation, got %v", r.err)
	}
	if held := time.Since(stopped); held > 5*time.Second {
		t.Fatalf("THE STOP WAS HELD BY THE PROBE: %s after the stop, against a child that lives 20s", held)
	}
	returned := time.Now()
	for {
		if time.Since(returned) > 3*time.Second {
			t.Fatal("THE PROBE LEFT WHAT IT STARTED RUNNING: a writer still holds the FIFO 3s after the probe returned")
		}
		n, rerr := read1()
		if n == 0 && rerr == nil {
			return // end of file: no writer is left, so the child the probe started is gone
		}
		if rerr != nil && !errors.Is(rerr, syscall.EAGAIN) {
			t.Fatalf("reading the FIFO: %v", rerr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// WHAT THE OPERATOR IS TOLD when the wall cannot be built. The kernel
// says "apparmor=DENIED ... capname=net_admin" in the audit log, which
// is not where anyone looks when a plugin will not start; bwrap says
// "loopback: Failed RTM_NEWADDR: Operation not permitted", which names
// a symptom and no cause.
func TestAContainmentRefusalCarriesTheRemedyOnlyWhenItKnowsIt(t *testing.T) {
	const observed = "bwrap: loopback: Failed RTM_NEWADDR: Operation not permitted"

	// The kernel's own switch says this IS the cause: the remedy is
	// offered, exact enough to run.
	restricted := classifyContainmentFailure(observed, true)
	if restricted.Remedy == "" {
		t.Fatal("a known cause must carry its remedy")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{strconv.Quote(exe), "AppArmor", "security policy"} {
		if !strings.Contains(restricted.Error(), want) {
			t.Fatalf("the remedy must name %q: %s", want, restricted.Error())
		}
	}
	// And it must never propose running without the wall, or as root.
	for _, never := range []string{"--share-net", "run as root", "disable AppArmor", "sudo aii"} {
		if strings.Contains(restricted.Error(), never) {
			t.Fatalf("a containment refusal must not propose giving up containment (%q): %s", never, restricted.Error())
		}
	}

	// The switch says otherwise: report what was seen and instruct
	// nothing. A confident wrong instruction about a security policy is
	// worse than none.
	unknown := classifyContainmentFailure(observed, false)
	if unknown.Remedy != "" {
		t.Fatalf("an unexplained failure must not invent a remedy: %s", unknown.Remedy)
	}
	if !strings.Contains(unknown.Error(), observed) {
		t.Fatalf("what was seen must survive into the refusal: %s", unknown.Error())
	}
	// Silence is not a diagnosis either.
	if silent := classifyContainmentFailure("", true); !strings.Contains(silent.Error(), "without saying why") {
		t.Fatalf("a probe that said nothing must say so: %s", silent.Error())
	}
}

// THE PROBE CAN SEE A FAILURE — the control half. A preflight that
// cannot fail proves nothing about the host it passes on.
func TestTheContainmentProbeSeesAWallItCannotBuild(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })

	var unavailable *ContainmentUnavailableError
	if err := checkNamespace(context.Background(), "/bin/false", oswall.StartWait(0)); !errors.As(err, &unavailable) {
		t.Fatalf("a mechanism that cannot build a namespace must refuse typed, got %v", err)
	}
	// A failure is never remembered: the operator's fix must take effect
	// on the next attempt, not after a restart.
	if namespaceProven.Load() {
		t.Fatal("a failed probe must not be cached as proof")
	}

	// And on a host where it DOES work, it passes and is remembered.
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("no bubblewrap on this host")
	}
	if err := checkNamespace(context.Background(), bwrap, oswall.StartWait(0)); err != nil {
		t.Skipf("this host cannot build a namespace either — that is the condition under test, not a defect: %v", err)
	}
	if !namespaceProven.Load() {
		t.Fatal("a host that built one must not be asked again")
	}
}

// A PROBE THAT DID NOT FINISH ANSWERED NOTHING. The host shutting down
// is not a verdict about this machine's containment, and must reach the
// caller as the cancellation it is — otherwise every plugin still
// starting at shutdown reports a containment defect, and an operator
// goes looking for an AppArmor problem that does not exist.
func TestAnInterruptedProbeIsACancellationNotAVerdict(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := checkNamespace(ctx, "/bin/false", oswall.StartWait(0))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled probe must surface the cancellation, got %v", err)
	}
	var unavailable *ContainmentUnavailableError
	if errors.As(err, &unavailable) {
		t.Fatalf("and must not be dressed up as a diagnosis: %v", err)
	}
	if namespaceProven.Load() {
		t.Fatal("nothing was proved")
	}
}

// THE PROBE WAITS AS LONG AS THE OPERATOR SET, AND NO LONGER
// (tools.wall_start_seconds, the shell's wall's bound too). A bubblewrap
// that never answers is held to the setting: one second here, and the
// refusal says it could not decide within it.
func TestTheContainmentProbeIsBoundedByTheWallStartSetting(t *testing.T) {
	namespaceProven.Store(false)
	t.Cleanup(func() { namespaceProven.Store(false) })
	slow := filepath.Join(t.TempDir(), "bwrap")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	err := checkNamespace(context.Background(), slow, oswall.StartWait(1))
	took := time.Since(began)
	var unavailable *ContainmentUnavailableError
	if !errors.As(err, &unavailable) || !strings.Contains(unavailable.Observed, "did not finish within 1s") {
		t.Fatalf("a probe that never answers must be refused at the setting's bound, saying so: %v", err)
	}
	if took > 5*time.Second {
		t.Fatalf("THE PROBE WAITED PAST THE OPERATOR'S BOUND: %s for a bound of 1s", took)
	}
}

// Identify the executable the administrator actually installed. The distribution
// owns its generic helper profile, even when the private installation moves.
func TestTheDocumentedProfileIsTheOneTheHostPrints(t *testing.T) {
	const guidance = "Check the AppArmor profile for the running AII OS executable"
	check := func(text string) {
		t.Helper()
		if !strings.Contains(text, guidance) {
			t.Errorf("missing executable-specific guidance %q", guidance)
		}
		for _, global := range []string{"sudo tee", "profile bwrap /usr/bin/bwrap", "apparmor_parser -r /etc/apparmor.d/bwrap"} {
			if strings.Contains(text, global) {
				t.Errorf("unexpected shared policy recipe %q", global)
			}
		}
	}
	check(bwrapProfileRemedy)
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "CONTAINMENT-LINUX.md"))
	if os.IsNotExist(err) {
		t.Log("private operator guide absent in this export")
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	check(string(raw))
}

// AN ENABLED SWITCH IS NOT A DIAGNOSIS. A full disk, a missing
// executable and a broken mount all fail the probe too, and prescribing
// a replacement of /etc/apparmor.d/bwrap for any of them tells an
// administrator to rewrite a security profile over a problem it has
// nothing to do with — and leaves the real one unexamined.
func TestTheRemedyNeedsEvidenceNotJustTheSwitch(t *testing.T) {
	// What the confinement actually looks like: a permission refusal,
	// about something a namespace is made of.
	for _, observed := range []string{
		"bwrap: loopback: Failed RTM_NEWADDR: Operation not permitted",
		"bwrap: setting up uid map: Permission denied",
		"bwrap: Creating new namespace failed: Operation not permitted",
	} {
		if got := classifyContainmentFailure(observed, true); got.Remedy == "" {
			t.Fatalf("this is the confinement and must carry the remedy: %q", observed)
		}
	}
	// What it does not look like. Each of these is a real failure with a
	// real cause, and none of them is answered by an AppArmor profile.
	for _, observed := range []string{
		"bwrap: Can't write to /newroot: No space left on device",
		"bwrap: execvp /bin/true: No such file or directory",
		"bwrap: Can't mount proc on /newroot/proc: Invalid argument",
		// A daemon in a container that masks its own /proc: the private
		// procfs every child gets cannot be mounted, and no profile helps.
		"bwrap: Can't mount proc on /newroot/proc: Operation not permitted",
		"bwrap: Can't find source path /opt/models: No such file or directory",
	} {
		got := classifyContainmentFailure(observed, true)
		if got.Remedy != "" {
			t.Fatalf("a %q failure must not prescribe rewriting a security profile", observed)
		}
		if !strings.Contains(got.Error(), observed) {
			t.Fatalf("and the real cause must survive: %s", got.Error())
		}
	}
	// With the switch off, even the matching shape carries no remedy:
	// the kernel says that is not what is happening here.
	if got := classifyContainmentFailure("bwrap: loopback: Failed RTM_NEWADDR: Operation not permitted", false); got.Remedy != "" {
		t.Fatalf("the switch is off; this cannot be the cause: %s", got.Remedy)
	}
}
