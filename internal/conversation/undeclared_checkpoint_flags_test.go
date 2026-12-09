package conversation

import (
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/limits"
)

func TestUndeclaredCheckpointFlagDistinguishesDeclaredFromUndeclared(t *testing.T) {
	_, undeclared := runCheckpointTurn(t, 4, 30, func() int { return 0 }, Checkpoint{Calls: limits.Of(3), GraceRounds: 1})
	if !undeclared.ContinuedAtCap || !undeclared.ContinuedAtUndeclaredCap || undeclared.ContinuedAtRounds {
		t.Fatalf("undeclared floor flags unexpected: cap=%v undeclared=%v rounds=%v", undeclared.ContinuedAtCap, undeclared.ContinuedAtUndeclaredCap, undeclared.ContinuedAtRounds)
	}
	_, declared := runCheckpointTurn(t, 4, 30, func() int { return 1 }, Checkpoint{Calls: limits.Of(100), GraceRounds: 1, Slack: 3})
	if !declared.ContinuedAtCap || declared.ContinuedAtUndeclaredCap || declared.ContinuedAtRounds {
		t.Fatalf("declared turn flags unexpected: cap=%v undeclared=%v rounds=%v", declared.ContinuedAtCap, declared.ContinuedAtUndeclaredCap, declared.ContinuedAtRounds)
	}
	_, byRounds := runCheckpointTurn(t, 4, 5, func() int { return 0 }, Checkpoint{Calls: limits.Of(100), GraceRounds: 1})
	if !byRounds.ContinuedAtRounds || byRounds.ContinuedAtCap || byRounds.ContinuedAtUndeclaredCap {
		t.Fatalf("round checkpoint flags unexpected: cap=%v undeclared=%v rounds=%v", byRounds.ContinuedAtCap, byRounds.ContinuedAtUndeclaredCap, byRounds.ContinuedAtRounds)
	}
}
