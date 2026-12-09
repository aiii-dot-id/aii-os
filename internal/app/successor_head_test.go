package app

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

// the escrow's successor, set aside by a
// passing check, rides the next witnessed head, through the minter a running
// identity anchors with.

// setAsideSuccessor sets a new successor aside beside the identity key, as a
// passing check does, and returns its commitment and the pending file.
func setAsideSuccessor(t *testing.T, keyPath string) (string, []byte) {
	t.Helper()
	return continuitytest.SetSuccessorAside(t, keyPath)
}

// anchorOnce boots the identity, adds one record, runs one anchor pass and
// stops it.
func (f *sealedFixture) anchorOnce(t *testing.T, id string) {
	t.Helper()
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer stopApp(t, a)
	if reason, safe := a.SafeMode(); safe {
		t.Fatalf("the boot is SAFE: %s", reason)
	}
	appendFixtureEvent(t, a, f.keyPath, id)
	if err := a.anchorer.CheckAndAnchor(); err != nil {
		t.Fatalf("anchor: %v", err)
	}
}

// recordedSuccessors boots the identity and reads what its record carries,
// from the store the boot rebuilt from the verified record.
func (f *sealedFixture) recordedSuccessors(t *testing.T) []store.SuccessorRecord {
	t.Helper()
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer stopApp(t, a)
	recs, err := a.store.SuccessorCommitments()
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func commitments(recs []store.SuccessorRecord) []string {
	var out []string
	for _, r := range recs {
		out = append(out, r.Commitment)
	}
	return out
}

func besideKey(t *testing.T, keyPath string) []string {
	t.Helper()
	return continuitytest.SuccessorFilesBeside(t, keyPath)
}

// A CHECKED SUCCESSOR RIDES THE NEXT HEAD, AND IS WITNESSED BY THE ONE AFTER.
// Nothing set aside records nothing. Set aside, the next head carries it and
// nothing is left beside the key; the head's own receipt attests the record
// before it, so it is recorded and not yet witnessed; the next head's receipt
// witnesses it. A-B-A: B is recorded after A, and checking A again records
// nothing: B stays in force.
func TestACheckedSuccessorRidesTheNextHeadAndIsWitnessedByTheOneAfter(t *testing.T) {
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	if recs := f.recordedSuccessors(t); len(recs) != 0 {
		t.Fatalf("NOTHING WAS SET ASIDE, AND THE RECORD CARRIES %v", recs)
	}
	a, aFile := setAsideSuccessor(t, f.keyPath)
	f.anchorOnce(t, "exp_after_a")
	recs := f.recordedSuccessors(t)
	if len(recs) != 1 || recs[0].Commitment != a || recs[0].Witnessed {
		t.Fatalf("after the head that carries A: %+v, want A recorded and not yet witnessed", recs)
	}
	if left := besideKey(t, f.keyPath); len(left) != 0 {
		t.Fatalf("left beside the key after A was recorded: %v", left)
	}
	f.anchorOnce(t, "exp_witnesses_a")
	if recs := f.recordedSuccessors(t); len(recs) != 1 || !recs[0].Witnessed {
		t.Fatalf("after the next head: %+v, want A witnessed", recs)
	}

	b, _ := setAsideSuccessor(t, f.keyPath)
	f.anchorOnce(t, "exp_after_b")
	// A checked again: the record already carries it.
	if err := os.WriteFile(continuitytest.SuccessorPendingPath(f.keyPath), aFile, 0o600); err != nil {
		t.Fatal(err)
	}
	f.anchorOnce(t, "exp_after_a_again")
	if got := commitments(f.recordedSuccessors(t)); strings.Join(got, ",") != a+","+b {
		t.Fatalf("A-B-A: the record carries %v, want A then B (B in force)", got)
	}
	if left := besideKey(t, f.keyPath); len(left) != 0 {
		t.Fatalf("left beside the key after A was found recorded: %v", left)
	}
}

// A BAD PENDING FILE NEVER STOPS A HEAD: a truncated file, and
// the head is minted without the member; the file stays where it was.
func TestABadPendingSuccessorNeverStopsAHead(t *testing.T) {
	f := newSealedFixture(t)
	head := f.bootAndAnchor(t)
	setAsideSuccessor(t, f.keyPath)
	p := continuitytest.SuccessorPendingPath(f.keyPath)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	f.anchorOnce(t, "exp_after_the_bad_file")
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	recs, rerr := a.store.SuccessorCommitments()
	ordinal, _, lerr := a.store.LastWitnessReceipt()
	stopApp(t, a)
	if rerr != nil || lerr != nil {
		t.Fatal(rerr, lerr)
	}
	if ordinal <= int64(head) {
		t.Fatalf("NO HEAD WAS MINTED BESIDE A BAD FILE: the last receipt attests %d, the head before was %d", ordinal, head)
	}
	if len(recs) != 0 {
		t.Fatalf("a bad file was recorded: %v", recs)
	}
	if left := besideKey(t, f.keyPath); len(left) != 1 {
		t.Fatalf("the bad file is not where it was: %v", left)
	}
}

// THE MINTER, KILLED. A child
// process boots this identity, adds a record and anchors, and stops at a
// seam of the minter: after it took the successor (before the append), or
// after the append (before the claim's removal). There it is killed, or,
// for the overlap, a check in this process sets B aside while the child is
// held after its append and the child goes on. The record is then read from
// a restart, which anchors once more:
// - killed after the take: A is recorded once, at the restart's head;
// - killed after the take, B set aside before the restart: B is recorded and
// A is not (the newer check stands);
// - killed after the append: A is recorded once, never twice;
// - killed after the append, B set aside before the restart: A, then B;
// - B set aside by another process while A is being appended and removed: A,
// then B on the next head.
// The child is this test, run again with AII_H62_CHILD set.
func TestTheMinterKilledAtEitherSideOfTheAppendRecordsEachSuccessorOnce(t *testing.T) {
	if seam := os.Getenv("AII_H62_CHILD"); seam != "" {
		successorChild(t, seam)
		return
	}
	for _, c := range []struct {
		name, seam string
		kill, b    bool
		want       func(a, b string) []string
	}{
		{"killed after the take", "take", true, false, func(a, _ string) []string { return []string{a} }},
		{"killed after the take, a newer check before the restart", "take", true, true, func(_, b string) []string { return []string{b} }},
		{"killed after the append", "append", true, false, func(a, _ string) []string { return []string{a} }},
		{"killed after the append, a newer check before the restart", "append", true, true, func(a, b string) []string { return []string{a, b} }},
		{"a check from another process while A is appended", "append", false, true, func(a, b string) []string { return []string{a, b} }},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			f := newSealedFixture(t)
			f.bootAndAnchor(t)
			a, _ := setAsideSuccessor(t, f.keyPath)
			child := startSuccessorChild(t, f, c.seam)
			var b string
			if c.kill {
				child.kill(t)
				if c.b {
					b, _ = setAsideSuccessor(t, f.keyPath)
				}
			} else {
				b, _ = setAsideSuccessor(t, f.keyPath) // this process is the other check
				child.goOn(t)
			}
			f.anchorOnce(t, "exp_after_the_restart")
			if c.b {
				f.anchorOnce(t, "exp_after_b")
			}
			got := commitments(f.recordedSuccessors(t))
			if want := c.want(a, b); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("the record carries %v, want %v (A %s, B %s)", got, want, a, b)
			}
			if left := besideKey(t, f.keyPath); len(left) != 0 {
				t.Fatalf("left beside the key: %v", left)
			}
		})
	}
}

type successorChildProc struct {
	cmd    *exec.Cmd
	in     interface{ Close() error }
	exited chan error
}

func startSuccessorChild(t *testing.T, f *sealedFixture, seam string) *successorChildProc {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTheMinterKilledAtEitherSideOfTheAppendRecordsEachSuccessorOnce$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AII_H62_CHILD="+seam, "AII_H62_DIR="+f.dir, "AII_H62_KEY="+f.keyPath,
		"AII_H62_LEDGER="+f.ledgerPath, "AII_H62_DB="+f.dbPath, "AII_H62_WITNESS="+f.cfg.Witness.URL,
		"AII_H62_PLATFORM="+f.cfg.Witness.PlatformPubkeyPath)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &successorChildProc{cmd: cmd, in: in, exited: make(chan error, 1)}
	at := make(chan bool, 1)
	go func() {
		seen := false
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			if strings.TrimSpace(lines.Text()) == "h62-at-the-seam" && !seen {
				seen = true
				at <- true
			}
		}
		if !seen {
			at <- false
		}
		p.exited <- cmd.Wait()
	}()
	select {
	case ok := <-at:
		if !ok {
			t.Fatalf("the child ended before the seam: %v", <-p.exited)
		}
	case <-time.After(3 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatal("the child never reached the seam")
	}
	return p
}

// kill ends the child where it stands, as a power cut or a SIGKILL does.
func (p *successorChildProc) kill(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-p.exited
}

// goOn lets the child past the seam and waits for it to stop as usual.
func (p *successorChildProc) goOn(t *testing.T) {
	t.Helper()
	_ = p.in.Close()
	select {
	case err := <-p.exited:
		if err != nil {
			t.Fatalf("the child: %v", err)
		}
	case <-time.After(3 * time.Minute):
		_ = p.cmd.Process.Kill()
		t.Fatal("the child did not stop")
	}
}

// successorChild is the child's side: the fixture's identity, booted, one
// record added and one anchor pass, held at the seam it was named.
func successorChild(t *testing.T, seam string) {
	cfg := safebootConfig(t, os.Getenv("AII_H62_DIR"), "Sealed", os.Getenv("AII_H62_KEY"), os.Getenv("AII_H62_LEDGER"), os.Getenv("AII_H62_DB"))
	cfg.Witness = WitnessConfig{URL: os.Getenv("AII_H62_WITNESS"), IntervalEvents: 1, PlatformPubkeyPath: os.Getenv("AII_H62_PLATFORM")}
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("child boot: %v", err)
	}
	hold := func() {
		fmt.Println("h62-at-the-seam")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	switch seam {
	case "take":
		a.successor.afterTake = hold
	case "append":
		a.successor.afterAppend = hold
	default:
		t.Fatalf("no seam %q", seam)
	}
	appendFixtureEvent(t, a, cfg.Identity.KeyPath, "exp_in_the_child")
	if err := a.anchorer.CheckAndAnchor(); err != nil {
		t.Fatalf("child anchor: %v", err)
	}
	stopApp(t, a)
}

// A SUCCESSOR THAT IS NO KEY IS NEVER RECORDED, AND THE HEAD STILL ADVANCES
// . A is recorded; then a pending file
// whose bytes are no ML-DSA-87 public key, under their own fingerprint. The
// next head is minted without the member, and A stays the one in force.
func TestASuccessorThatIsNoKeyIsNeverRecordedAndTheHeadStillAdvances(t *testing.T) {
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	a, _ := setAsideSuccessor(t, f.keyPath)
	f.anchorOnce(t, "exp_after_a")
	before := f.lastReceiptOrdinal(t)
	continuitytest.SetUnusableSuccessorAside(t, f.keyPath)
	f.anchorOnce(t, "exp_after_the_unusable_file")
	if after := f.lastReceiptOrdinal(t); after <= before {
		t.Fatalf("NO HEAD WAS MINTED BESIDE A SUCCESSOR THAT IS NO KEY: the last receipt attests %d, before it %d", after, before)
	}
	if got := commitments(f.recordedSuccessors(t)); strings.Join(got, ",") != a {
		t.Fatalf("the record carries %v, want A alone still in force", got)
	}
}

// lastReceiptOrdinal boots the identity and reads the record its last
// witness receipt attests.
func (f *sealedFixture) lastReceiptOrdinal(t *testing.T) int64 {
	t.Helper()
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer stopApp(t, a)
	ordinal, _, err := a.store.LastWitnessReceipt()
	if err != nil {
		t.Fatal(err)
	}
	return ordinal
}
