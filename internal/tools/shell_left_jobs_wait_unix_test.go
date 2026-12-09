//go:build !windows

package tools

import (
	"testing"
	"time"
)

func TestTheWaitForAGroupsEndTakesOnlyAReadingThatWasHad(t *testing.T) {
	type reading struct{ live, known bool }
	reader := func(rs ...reading) func(int) (bool, bool) {
		i := 0
		return func(int) (bool, bool) {
			r := rs[min(i, len(rs)-1)]
			i++
			return r.live, r.known
		}
	}
	const within, poll = 100 * time.Millisecond, time.Millisecond
	if err := waitGoneBy(reader(reading{false, false}), 7, within, poll); err == nil {
		t.Error("readings that were never had were taken as the group gone")
	}
	if err := waitGoneBy(reader(reading{true, true}), 7, within, poll); err == nil {
		t.Error("a group that always reads live was taken as gone")
	}
	if err := waitGoneBy(reader(reading{false, false}, reading{false, true}), 7, within, poll); err != nil {
		t.Errorf("a reading not had and then one had and empty: %v", err)
	}
	if err := waitGoneBy(reader(reading{true, true}, reading{false, true}), 7, within, poll); err != nil {
		t.Errorf("a live reading and then an empty one: %v", err)
	}
}
