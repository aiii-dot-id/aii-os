package foreground

import (
	"sync"
	"testing"
	"time"
)

// Delivery is asynchronous by design (ordered queue, no locks held at
// the callback); the tests wait for it rather than assume it.

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) fn(needed bool, reason string, _ uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if needed {
		r.events = append(r.events, "on:"+reason)
	} else {
		r.events = append(r.events, "off")
	}
}

func (r *recorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *recorder) waitLen(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := r.snapshot()
		if len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited for %d event(s), have %v", n, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTransitionsFireOnEdgesOnly(t *testing.T) {
	h := &Holds{}
	rec := &recorder{}
	h.Subscribe(rec.fn)
	if got := rec.waitLen(t, 1); got[0] != "off" {
		t.Fatalf("subscribe catch-up on an idle registry must say off, got %v", got)
	}

	relA := h.Acquire("turn")
	relB := h.Acquire("work: alarm.rhythm")
	relA()
	relB()
	relB() // idempotent

	rec.waitLen(t, 3)
	time.Sleep(100 * time.Millisecond) // settle: no fourth edge may arrive
	got := rec.snapshot()
	want := []string{"off", "on:turn", "off"}
	if len(got) != len(want) {
		t.Fatalf("events %v, want %v — the OS cares whether, not how many", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events %v, want %v", got, want)
		}
	}
}

func TestLateSubscribeHearsCurrentState(t *testing.T) {
	h := &Holds{}
	rel := h.Acquire("turn")
	rec := &recorder{}
	h.Subscribe(rec.fn)
	if got := rec.waitLen(t, 1); got[0] != "on:turn" {
		t.Fatalf("late subscriber catch-up: %v", got)
	}
	rel()
	if got := rec.waitLen(t, 2); got[1] != "off" {
		t.Fatalf("release after late subscribe: %v", got)
	}
}

func TestNilHoldsIsInert(t *testing.T) {
	var h *Holds
	rel := h.Acquire("anything")
	rel()
	if got := h.Active(); got != nil {
		t.Fatalf("nil registry listed %v", got)
	}
	h.Subscribe(func(bool, string, uint64) { t.Fatal("nil registry called a subscriber") })
}

// The subscriber runs with no locks held — it may call back in (the
// shell asking Active() for its notification text is the real case).
func TestSubscriberMayReenter(t *testing.T) {
	h := &Holds{}
	done := make(chan struct{}, 4)
	h.Subscribe(func(needed bool, _ string, _ uint64) {
		_ = h.Active()
		done <- struct{}{}
	})
	rel := h.Acquire("turn")
	rel()
	for i := 0; i < 3; i++ {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("delivery wedged — a reentrant subscriber deadlocked the registry")
		}
	}
}

func TestActiveListsReasons(t *testing.T) {
	h := &Holds{}
	defer h.Acquire("turn")()
	defer h.Acquire("work: alarm.maintenance")()
	got := h.Active()
	if len(got) != 2 {
		t.Fatalf("Active() = %v, want both reasons", got)
	}
}

// Order is structural: under churn the delivered sequence alternates
// strictly, and the final edge matches the registry — delivery may
// lag, never lie (the race the first shape carried, the deadlock the
// second one carried).
func TestEdgesAlternateUnderChurn(t *testing.T) {
	h := &Holds{}
	rec := &recorder{}
	h.Subscribe(rec.fn)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				rel := h.Acquire("churn")
				rel()
			}
		}()
	}
	wg.Wait()

	deadline := time.Now().Add(3 * time.Second)
	for {
		got := rec.snapshot()
		if len(got) > 0 && (got[len(got)-1] == "off") == (len(h.Active()) == 0) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivery never converged to the registry: %v", rec.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := rec.snapshot()
	for i := 1; i < len(got); i++ {
		onPrev := got[i-1] != "off"
		onCur := got[i] != "off"
		if onPrev == onCur {
			t.Fatalf("edges did not alternate at %d: %v", i, got)
		}
	}
}

func TestReportOSStateKeepsFourDistinctOutcomesAndRejectsUnknown(t *testing.T) {
	h := &Holds{}
	release := h.Acquire("turn") // need 1
	defer release()
	if got := h.OSState(); got != "" {
		t.Fatalf("initial OSState() = %q, want empty", got)
	}
	cases := []struct {
		kind   string
		detail string
		want   string
	}{
		{OSGranted, "dataSync", "granted: dataSync"},
		{OSRefused, "start refused: ForegroundServiceStartNotAllowedException", "refused: start refused: ForegroundServiceStartNotAllowedException"},
		{OSReleased, "", "released"},
		{OSTimeout, "dataSync", "timeout: dataSync"},
	}
	for _, tc := range cases {
		if err := h.ReportOSState(tc.kind, tc.detail, 1); err != nil {
			t.Fatalf("ReportOSState(%q, %q) unexpected error: %v", tc.kind, tc.detail, err)
		}
		if got := h.OSState(); got != tc.want {
			t.Fatalf("OSState() after (%q, %q) = %q, want %q", tc.kind, tc.detail, got, tc.want)
		}
	}
	if err := h.ReportOSState("bogus", "detail", 1); err == nil {
		t.Fatal("ReportOSState accepted unknown kind \"bogus\"")
	}
	if got := h.OSState(); got != "timeout: dataSync" {
		t.Fatalf("rejected ReportOSState mutated OSState() to %q", got)
	}

	var nilHolds *Holds
	if err := nilHolds.ReportOSState(OSGranted, "dataSync", 1); err != nil {
		t.Fatalf("nil Holds rejected valid kind: %v", err)
	}
	if err := nilHolds.ReportOSState("bogus", "", 1); err == nil {
		t.Fatal("nil Holds accepted invalid kind")
	}
	if got := nilHolds.OSState(); got != "" {
		t.Fatalf("nil Holds OSState() = %q, want empty", got)
	}
}

// AN ANSWER COUNTS ONLY FOR THE NEED IT WAS GIVEN FOR.
// Each edge carries the number of the need it begins or ends, and the shell
// answers with that number. An answer to an earlier need that arrives after a
// later one has begun is kept for OSState and never counted as the later
// one's outcome; a number no edge carried is refused.
func TestAnAnswerCountsOnlyForTheNeedItWasGivenFor(t *testing.T) {
	h := &Holds{}
	type seen struct {
		needed bool
		need   uint64
	}
	edges := make(chan seen, 8)
	h.Subscribe(func(needed bool, _ string, need uint64) { edges <- seen{needed, need} })
	defer h.Subscribe(nil)
	next := func() seen {
		t.Helper()
		select {
		case e := <-edges:
			return e
		case <-time.After(10 * time.Second):
			t.Fatal("rig: no edge delivered")
			return seen{}
		}
	}
	if e := next(); e.needed {
		t.Fatalf("rig: the catch-up edge says nothing holds: %+v", e)
	}
	release := h.Acquire("turn")
	first := next()
	release()
	ended := next()
	release = h.Acquire("work: alarm.dream")
	defer release()
	second := next()
	if !first.needed || ended.needed || !second.needed || ended.need != first.need || second.need == first.need || first.need == 0 {
		t.Fatalf("each edge carries the number of the need it begins or ends: %+v %+v %+v", first, ended, second)
	}

	if err := h.ReportOSState(OSRefused, "late", first.need); err != nil {
		t.Fatal(err)
	}
	if got := h.OSOutcome(); got != "" {
		t.Errorf("a late answer to the earlier need is counted for the new one: %q", got)
	}
	if err := h.ReportOSState(OSGranted, "", second.need); err != nil {
		t.Fatal(err)
	}
	if err := h.ReportOSState(OSTimeout, "late", first.need); err != nil {
		t.Fatal(err)
	}
	if got := h.OSOutcome(); got != OSGranted {
		t.Errorf("the new need's own answer, then a late one for the earlier need: the outcome is %q, want %q", got, OSGranted)
	}
	for _, n := range []uint64{0, second.need + 1} {
		if err := h.ReportOSState(OSGranted, "", n); err == nil {
			t.Errorf("an answer for need %d, which no edge carried, was taken", n)
		}
	}
}

// NOW PAIRS WHAT HOLDS WITH THE ANSWER FOR THAT NEED.
// Across a turnover, each read of Now gives one need's reasons with that
// need's answer or none: the first need with its grant; after the turnover the
// second need's reasons with no answer, also after a late answer to the first;
// then with its own answer; and nothing once nothing holds.
func TestNowPairsWhatHoldsWithTheAnswerForThatNeed(t *testing.T) {
	h := &Holds{}
	pair := func(want []string, outcome string) {
		t.Helper()
		got, out := h.Now()
		if len(got) != len(want) || (len(want) == 1 && got[0] != want[0]) || out != outcome {
			t.Fatalf("Now() = %v, %q; want %v, %q", got, out, want, outcome)
		}
	}
	release := h.Acquire("turn")
	first := h.need
	if err := h.ReportOSState(OSGranted, "", first); err != nil {
		t.Fatal(err)
	}
	pair([]string{"turn"}, OSGranted)
	release()
	pair(nil, "")
	release = h.Acquire("work: alarm.dream")
	second := h.need
	pair([]string{"work: alarm.dream"}, "")
	if err := h.ReportOSState(OSRefused, "late", first); err != nil {
		t.Fatal(err)
	}
	pair([]string{"work: alarm.dream"}, "")
	if err := h.ReportOSState(OSRefused, "", second); err != nil {
		t.Fatal(err)
	}
	pair([]string{"work: alarm.dream"}, OSRefused)
	release()
	pair(nil, "")
}
