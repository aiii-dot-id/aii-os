//go:build linux

package tools

import "testing"

func TestAStrictReadingTellsATruncatedRecordFromAnExitedOne(t *testing.T) {
	const tail = " 1 2 3 4 5 0 7 8 9 10 11 12 13 14 15 16 17 18 4242 20"
	for _, c := range []struct {
		name, line string
		want       statState
	}{
		{"live", "12 (sleep) S" + tail, statLive},
		{"a zombie", "12 (sleep) Z" + tail, statExited},
		{"truncated", "12 (sleep) S 1 2 3", statMalformed},
		{"no closing parenthesis", "12 (sleep S" + tail, statMalformed},
		{"a group that does not parse", "12 (sleep) S 1 x 3 4 5 0 7 8 9 10 11 12 13 14 15 16 17 18 4242 20", statMalformed},
	} {
		if _, _, got := procStatStrict([]byte(c.line)); got != c.want {
			t.Errorf("CONTROL strict-parser %s: %v, want %v", c.name, got, c.want)
		}
	}
}
