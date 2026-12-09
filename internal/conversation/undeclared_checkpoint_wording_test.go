package conversation

import (
	"context"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestUndeclaredCheckpointDoesNotClaimDeclaredBudget(t *testing.T) {

	_, undeclared := runCheckpointTurn(t, 4, 30, func() int { return 0 }, Checkpoint{Calls: limits.Of(3), GraceRounds: 1})
	if !undeclared.ContinuedAtCap || undeclared.ContinuedAtRounds {
		t.Fatalf("undeclared floor flags unexpected: cap=%v rounds=%v", undeclared.ContinuedAtCap, undeclared.ContinuedAtRounds)
	}
	if strings.Contains(undeclared.Said(), "declared budget") {
		t.Fatalf("undeclared checkpoint falsely claimed a declared budget: %q", undeclared.Said())
	}
	if !strings.Contains(undeclared.Said(), "undeclared tool-call checkpoint after 4 tool calls") {
		t.Fatalf("undeclared checkpoint missing accurate cause: %q", undeclared.Said())
	}

	_, declared := runCheckpointTurn(t, 4, 30, func() int { return 1 }, Checkpoint{Calls: limits.Of(100), GraceRounds: 1, Slack: 3})
	if !declared.ContinuedAtCap || declared.ContinuedAtRounds {
		t.Fatalf("declared turn flags unexpected: cap=%v rounds=%v", declared.ContinuedAtCap, declared.ContinuedAtRounds)
	}
	if !strings.Contains(declared.Said(), "at its declared budget after 4 tool calls") {
		t.Fatalf("declared turn lost declared-budget wording: %q", declared.Said())
	}

	_, byRounds := runCheckpointTurn(t, 4, 5, func() int { return 0 }, Checkpoint{Calls: limits.Of(100), GraceRounds: 1})
	if !byRounds.ContinuedAtRounds || byRounds.ContinuedAtCap {
		t.Fatalf("round checkpoint flags unexpected: cap=%v rounds=%v", byRounds.ContinuedAtCap, byRounds.ContinuedAtRounds)
	}
	if !strings.Contains(byRounds.Said(), "before its limit of 5 rounds") {
		t.Fatalf("round checkpoint lost round-limit wording: %q", byRounds.Said())
	}

	client := &captureLLM{script: []llm.Response{
		resp("", toolCall("c1", "ls", `{}`)),
		resp("", toolCall("c2", "ls", `{}`)),
		resp("", toolCall("c3", "ls", `{}`)),
		resp("", toolCall("c4", "ls", `{}`)),
		textResp("checkpointed after late steps="),
		textResp("checkpointed after late steps="),
	}}
	tools := &fakeTools{results: map[string]string{"ls": "ok"}}
	loop := New(client, tools, &fakeDefs{}, nil, nil, testBounds(Config{
		MaxIterations:       limits.Of(30),
		MaxToolCalls:        limits.Of(100),
		ContextBudgetTokens: 100000,
		Checkpoint:          Checkpoint{Calls: limits.Of(3), GraceRounds: 1, Slack: 2},
		PredictedThisTurn: func() (int, int) {

			if len(tools.calls) >= 4 {
				return 5, 3
			}
			return 0, 0
		},
	}))
	lateRes, err := loop.Run(context.Background(), "system", []llm.Message{{Role: "user", Content: "go"}})
	if err != nil {
		t.Fatal(err)
	}
	if !lateRes.ContinuedAtCap {
		t.Fatalf("late declaration during grace altered ContinuedAtCap: %+v", lateRes)
	}
	if strings.Contains(lateRes.Said(), "declared budget") {
		t.Fatalf("late declaration during grace falsely claimed declared budget: %q", lateRes.Said())
	}
}
