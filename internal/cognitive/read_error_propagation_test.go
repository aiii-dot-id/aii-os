package cognitive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type failingRawSource struct {
	err error
}

func (f failingRawSource) ListRawExperiences(limit int) ([]store.Experience, error) {
	return nil, f.err
}

type failingPredicateStore struct {
	*mockStore
	countErr error
	listErr  error
}

func (s *failingPredicateStore) UnprocessedExperienceCount() (int, error) {
	if s.countErr != nil {
		return 0, s.countErr
	}
	return s.mockStore.UnprocessedExperienceCount()
}

func (s *failingPredicateStore) ListRawExperiences(n int) ([]store.Experience, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.mockStore.ListRawExperiences(n)
}

// a failed raw-experience query in Rhythm.OnAlarm must not
// record a decision that "no facility was due"; it must log and record the
// read error distinctly from zero work.
func TestRhythmRawReadErrorDoesNotRecordNoneDue(t *testing.T) {
	wantErr := errors.New("raw experience query failed")
	logs := logsink.CaptureForTest(t)

	dream := &fakeOwner{name: "dream"}
	consolidate := &fakeOwner{name: "consolidate"}
	r := NewRhythm(failingRawSource{err: wantErr}, freeGate(), dream, consolidate, nil, nil)
	r.lastConsolidate = time.Now()

	type rec struct{ facility, decision, reason string }
	var decisions []rec
	r.SetDecisionLog(func(facility, decision, reason string) {
		decisions = append(decisions, rec{facility, decision, reason})
	})

	res := r.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
	if !res.Accepted {
		t.Fatal("rhythm recurring alarm must still accept")
	}
	if dream.runs != 0 || consolidate.runs != 0 {
		t.Fatalf("raw-gated facilities ran on read error: dream=%d consolidate=%d", dream.runs, consolidate.runs)
	}

	sawError := false
	for _, d := range decisions {
		if d.facility == "metabolism" && d.decision == "skip" && d.reason == "no facility was due" {
			t.Fatalf("failed raw-experience read falsely recorded %+v", d)
		}
		if d.facility == "metabolism" && d.decision == "error" && strings.Contains(d.reason, wantErr.Error()) {
			sawError = true
		}
	}
	if !sawError {
		t.Fatalf("missing distinct metabolism error decision naming %q; got %+v", wantErr.Error(), decisions)
	}
	if !strings.Contains(logs.String(), wantErr.Error()) {
		t.Fatalf("rhythm warning log did not record %q:\n%s", wantErr.Error(), logs.String())
	}

	// Control: genuine zero raw work still records "no facility was due".
	rZero := NewRhythm(&fakeRaw{n: 0}, freeGate(), dream, consolidate, nil, nil)
	rZero.lastConsolidate = time.Now()
	var zeroDecisions []rec
	rZero.SetDecisionLog(func(facility, decision, reason string) {
		zeroDecisions = append(zeroDecisions, rec{facility, decision, reason})
	})
	rZero.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
	sawNoneDue := false
	for _, d := range zeroDecisions {
		if d.facility == "metabolism" && d.decision == "skip" && d.reason == "no facility was due" {
			sawNoneDue = true
		}
	}
	if !sawNoneDue {
		t.Fatalf("zero raw work did not record no-facility-due decision; got %+v", zeroDecisions)
	}
}

// ConsolidateFacility must propagate UnprocessedExperienceCount
// and waiting-list read errors out of Execute (and log on Predicate) rather
// than treating them as zero due work.
func TestConsolidateDueReadErrorPropagatesDistinctFromZeroWork(t *testing.T) {
	t.Run("unprocessed_count_error", func(t *testing.T) {
		wantErr := errors.New("unprocessed count db error")
		logs := logsink.CaptureForTest(t)
		st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 10}, countErr: wantErr}
		c := NewConsolidate(st, &mockLLM{}, nil, &mockRingWriter{}, ConsolidateConfig{Threshold: 5})

		if due, err := c.Due(context.Background()); due || !errors.Is(err, wantErr) {
			t.Fatalf("Due = (%v, %v), want (false, wrapping %v)", due, err, wantErr)
		}
		if c.Predicate(context.Background()) {
			t.Fatal("Predicate returned true on count error")
		}
		if !strings.Contains(logs.String(), wantErr.Error()) {
			t.Fatalf("Predicate swallowed count error without warning:\n%s", logs.String())
		}
		err := c.Execute(context.Background())
		if !errors.Is(err, wantErr) {
			t.Fatalf("Execute err = %v, want error wrapping %v", err, wantErr)
		}
	})

	t.Run("waiting_list_error", func(t *testing.T) {
		wantErr := errors.New("waiting list db error")
		logs := logsink.CaptureForTest(t)
		st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 2}, listErr: wantErr}
		c := NewConsolidate(st, &mockLLM{}, nil, &mockRingWriter{}, ConsolidateConfig{Threshold: 5})

		if due, err := c.Due(context.Background()); due || !errors.Is(err, wantErr) {
			t.Fatalf("Due = (%v, %v), want (false, wrapping %v)", due, err, wantErr)
		}
		if c.Predicate(context.Background()) {
			t.Fatal("Predicate returned true on waiting-list error")
		}
		if !strings.Contains(logs.String(), wantErr.Error()) {
			t.Fatalf("Predicate swallowed waiting-list error without warning:\n%s", logs.String())
		}
		err := c.Execute(context.Background())
		if !errors.Is(err, wantErr) {
			t.Fatalf("Execute err = %v, want error wrapping %v", err, wantErr)
		}
	})

	t.Run("zero_work_succeeds", func(t *testing.T) {
		st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 0}}
		c := NewConsolidate(st, &mockLLM{}, nil, &mockRingWriter{}, ConsolidateConfig{Threshold: 5})
		if due, err := c.Due(context.Background()); due || err != nil {
			t.Fatalf("zero work Due = (%v, %v), want (false, nil)", due, err)
		}
		if err := c.Execute(context.Background()); err != nil {
			t.Fatalf("zero work Execute err = %v, want nil", err)
		}
	})
}

// DreamFacility must propagate UnprocessedExperienceCount read
// errors distinctly from zero work in pass, OnAlarm, Due, and Predicate.
func TestDreamDueReadErrorPropagatesDistinctFromZeroWork(t *testing.T) {
	wantErr := errors.New("dream count db error")
	logs := logsink.CaptureForTest(t)
	st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 3}, countErr: wantErr}
	d := NewDream(st, &mockLLM{}, nil, &mockRingWriter{}, DreamConfig{Threshold: 1})

	if due, err := d.Due(context.Background()); due || !errors.Is(err, wantErr) {
		t.Fatalf("Due = (%v, %v), want (false, wrapping %v)", due, err, wantErr)
	}
	if d.Predicate(context.Background()) {
		t.Fatal("Predicate returned true on count error")
	}
	if !strings.Contains(logs.String(), wantErr.Error()) {
		t.Fatalf("Predicate swallowed count error without warning:\n%s", logs.String())
	}

	outcome, err := d.pass(context.Background(), d.cfg())
	if !errors.Is(err, wantErr) || outcome != passStalled {
		t.Fatalf("pass = (%v, %v), want (passStalled, wrapping %v)", outcome, err, wantErr)
	}

	alarmLogs := logsink.CaptureForTest(t)
	res := d.OnAlarm(context.Background(), "rhythm:dream", "wall", 0, "")
	if res.Accepted {
		t.Fatal("OnAlarm accepted despite count read error")
	}
	if !strings.Contains(alarmLogs.String(), wantErr.Error()) {
		t.Fatalf("OnAlarm swallowed count read error without warning:\n%s", alarmLogs.String())
	}
}

type failingOutcomeIntake struct{ err error }

func (f failingOutcomeIntake) OutcomesPendingSince() (bool, time.Time) {
	return true, time.Now().Add(-time.Hour)
}

func (f failingOutcomeIntake) ObserveOutcomes(context.Context) error { return f.err }

type failingToolOutcomeIntake struct{ err error }

func (f failingToolOutcomeIntake) ToolOutcomesPending() (bool, time.Time) {
	return true, time.Now().Add(-time.Hour)
}

func (f failingToolOutcomeIntake) ObserveToolOutcomes(context.Context) error { return f.err }

// when Rhythm's initial
// ListRawExperiences succeeds with work, and the dispatched facility's
// due-count store read fails — or a pending outcome / tool-outcome intake
// fails — Rhythm.OnAlarm must not record a healthy "no facility was due"
// idle tick, while a genuinely empty tick still records "no facility was due".
func TestRhythmFacilityDueErrorDoesNotRecordDeclineOrNoneDue(t *testing.T) {
	type rec struct{ facility, decision, reason string }

	t.Run("consolidate_due_error_after_list_succeeds", func(t *testing.T) {
		wantErr := errors.New("consolidate count failed after list")
		logs := logsink.CaptureForTest(t)
		st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 5}, countErr: wantErr}
		cons := NewConsolidate(st, &mockLLM{}, nil, &mockRingWriter{}, ConsolidateConfig{Threshold: 1})
		dream := &fakeOwner{name: "dream"}

		r := NewRhythm(&fakeRaw{n: 1}, freeGate(), dream, cons, nil, nil)
		// Leave lastConsolidate zero so spacing is satisfied and consolidate is selected.
		var decisions []rec
		r.SetDecisionLog(func(facility, decision, reason string) {
			decisions = append(decisions, rec{facility, decision, reason})
		})

		res := r.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
		if !res.Accepted {
			t.Fatal("rhythm recurring alarm must still accept")
		}
		sawErr := false
		for _, d := range decisions {
			if d.decision == "skip" && (d.reason == "the facility declined" || d.reason == "no facility was due") {
				t.Fatalf("consolidate read error recorded misleading skip %+v (all=%+v)", d, decisions)
			}
			if d.facility == "consolidate" && d.decision == "error" && strings.Contains(d.reason, wantErr.Error()) {
				sawErr = true
			}
		}
		if !sawErr {
			t.Fatalf("missing consolidate error decision naming %q; got %+v", wantErr.Error(), decisions)
		}
		if !strings.Contains(logs.String(), wantErr.Error()) {
			t.Fatalf("rhythm log missing %q:\n%s", wantErr.Error(), logs.String())
		}
	})

	t.Run("dream_due_error_after_list_succeeds", func(t *testing.T) {
		wantErr := errors.New("dream count failed after list")
		logs := logsink.CaptureForTest(t)
		st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 5}, countErr: wantErr}
		dream := NewDream(st, &mockLLM{}, nil, &mockRingWriter{}, DreamConfig{Threshold: 1})
		cons := &fakeOwner{name: "consolidate"}

		r := NewRhythm(&fakeRaw{n: 1}, freeGate(), dream, cons, nil, nil)
		r.lastConsolidate = time.Now() // within spacing so dream is selected
		var decisions []rec
		r.SetDecisionLog(func(facility, decision, reason string) {
			decisions = append(decisions, rec{facility, decision, reason})
		})

		res := r.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
		if !res.Accepted {
			t.Fatal("rhythm recurring alarm must still accept")
		}
		sawErr := false
		for _, d := range decisions {
			if d.decision == "skip" && (d.reason == "the facility declined" || d.reason == "no facility was due") {
				t.Fatalf("dream read error recorded misleading skip %+v (all=%+v)", d, decisions)
			}
			if d.facility == "dream" && d.decision == "error" && strings.Contains(d.reason, wantErr.Error()) {
				sawErr = true
			}
		}
		if !sawErr {
			t.Fatalf("missing dream error decision naming %q; got %+v", wantErr.Error(), decisions)
		}
		if !strings.Contains(logs.String(), wantErr.Error()) {
			t.Fatalf("rhythm log missing %q:\n%s", wantErr.Error(), logs.String())
		}
	})

	t.Run("outcome_intake_error_does_not_record_none_due", func(t *testing.T) {
		wantErr := errors.New("outcome intake db read failed")
		r := NewRhythm(&fakeRaw{n: 0}, freeGate(), &fakeOwner{name: "dream"}, &fakeOwner{name: "consolidate"}, nil, nil)
		r.SetOutcomes(failingOutcomeIntake{err: wantErr})
		var decisions []rec
		r.SetDecisionLog(func(facility, decision, reason string) {
			decisions = append(decisions, rec{facility, decision, reason})
		})

		r.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
		sawIntakeErr := false
		for _, d := range decisions {
			if d.facility == "metabolism" && d.decision == "skip" && d.reason == "no facility was due" {
				t.Fatalf("failed outcome intake recorded misleading idle skip %+v (all=%+v)", d, decisions)
			}
			if d.facility == "outcomes" && strings.Contains(d.reason, wantErr.Error()) {
				sawIntakeErr = true
			}
		}
		if !sawIntakeErr {
			t.Fatalf("missing outcomes error reason naming %q; got %+v", wantErr.Error(), decisions)
		}
	})

	t.Run("tool_outcome_intake_error_does_not_record_none_due", func(t *testing.T) {
		wantErr := errors.New("tool outcome intake db read failed")
		r := NewRhythm(&fakeRaw{n: 0}, freeGate(), &fakeOwner{name: "dream"}, &fakeOwner{name: "consolidate"}, nil, nil)
		r.SetToolOutcomes(failingToolOutcomeIntake{err: wantErr})
		var decisions []rec
		r.SetDecisionLog(func(facility, decision, reason string) {
			decisions = append(decisions, rec{facility, decision, reason})
		})

		r.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
		sawIntakeErr := false
		for _, d := range decisions {
			if d.facility == "metabolism" && d.decision == "skip" && d.reason == "no facility was due" {
				t.Fatalf("failed tool outcome intake recorded misleading idle skip %+v (all=%+v)", d, decisions)
			}
			if d.facility == "tool_outcomes" && strings.Contains(d.reason, wantErr.Error()) {
				sawIntakeErr = true
			}
		}
		if !sawIntakeErr {
			t.Fatalf("missing tool_outcomes error reason naming %q; got %+v", wantErr.Error(), decisions)
		}
	})

	t.Run("genuinely_empty_tick_records_none_due", func(t *testing.T) {
		st := &failingPredicateStore{mockStore: &mockStore{unprocessedCnt: 0}}
		cons := NewConsolidate(st, &mockLLM{}, nil, &mockRingWriter{}, ConsolidateConfig{Threshold: 1})
		dream := NewDream(st, &mockLLM{}, nil, &mockRingWriter{}, DreamConfig{Threshold: 1})

		r := NewRhythm(&fakeRaw{n: 0}, freeGate(), dream, cons, nil, nil)
		var decisions []rec
		r.SetDecisionLog(func(facility, decision, reason string) {
			decisions = append(decisions, rec{facility, decision, reason})
		})

		r.OnAlarm(context.Background(), "rhythm", "wall", 0, "")
		sawNoneDue := false
		for _, d := range decisions {
			if d.decision == "error" {
				t.Fatalf("genuinely empty tick recorded unexpected error %+v", d)
			}
			if d.facility == "metabolism" && d.decision == "skip" && d.reason == "no facility was due" {
				sawNoneDue = true
			}
		}
		if !sawNoneDue {
			t.Fatalf("genuinely empty tick did not record no-facility-due; got %+v", decisions)
		}
	})
}
