package conversation

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

type closingCallProbe struct {
	scriptLLM
	disabled []bool
}

func (p *closingCallProbe) Chat(ctx context.Context, msgs []llm.Message, opts llm.ChatOptions) (*llm.Response, error) {
	p.disabled = append(p.disabled, opts.DisableTools)
	return p.scriptLLM.Chat(ctx, msgs, opts)
}

func TestRunTurnYieldInOverBudgetBatch(t *testing.T) {
	for _, wrap := range []bool{false, true} {
		t.Run(fmt.Sprintf("wrap=%v", wrap), func(t *testing.T) {
			batch := resp("working", toolCall("accepted", "work", `{"action":"yield"}`), toolCall("surplus", "note", `{}`))
			batch.Choices[0].Message.Role = "assistant"
			client := &closingCallProbe{scriptLLM: scriptLLM{script: []llm.Response{
				batch,
				textResp("closing"),
			}}}
			tools := &answerTools{fakeTools: fakeTools{results: map[string]string{"work": "yielded"}}, answer: "carried answer"}
			steering := &scriptSteering{words: []string{"still pending"}}
			loop := New(client, tools, &fakeDefs{}, nil, nil, testBounds(Config{MaxIterations: limits.Of(10), MaxToolCalls: limits.Of(1), WrapUpAtCallLimit: wrap}))
			loop.SetSteering(steering)
			result, err := loop.Run(t.Context(), "system", []llm.Message{{Role: "user", Content: "go"}})
			if err != nil {
				t.Fatal(err)
			}
			if !result.Yielded || !result.ExhaustedCallBudget || result.ExhaustedBudget || result.ContinuedAtCap || result.ContinuedAtRounds {
				t.Fatalf("yield and call-budget flags: %+v", result)
			}
			if !slices.Equal(tools.calls, []string{"work"}) || result.ToolCallsEmitted != 2 || result.ToolCallsUsed != 1 || steering.drains != 0 {
				t.Fatalf("surplus precedence: calls=%v emitted=%d used=%d steering drains=%d", tools.calls, result.ToolCallsEmitted, result.ToolCallsUsed, steering.drains)
			}
			if !wrap {
				if !slices.Equal(client.disabled, []bool{false}) || result.FinalText != "working" || !strings.Contains(result.Said(), "1 call(s) in the final batch were not executed") {
					t.Fatalf("child call-limit ending: requests=%v result=%+v", client.disabled, result)
				}
				return
			}
			if !slices.Equal(client.disabled, []bool{false, true}) || result.FinalText != "closing" || !strings.Contains(result.Said(), fmt.Sprintf(callLimitLine, 1)) {
				t.Fatalf("wrap-up call-limit ending: requests=%v result=%+v", client.disabled, result)
			}
			var ids []string
			surplusResult := false
			for _, msg := range client.requests[1] {
				if msg.Role == "assistant" {
					for _, call := range msg.ToolCalls {
						ids = append(ids, call.ID)
					}
				}
				if msg.Role == "tool" && msg.ToolCallID == "surplus" && strings.Contains(msg.Content, fmt.Sprintf(callLimitResult, 1)) {
					surplusResult = true
				}
			}
			if !slices.Equal(ids, []string{"accepted", "surplus"}) || !surplusResult {
				t.Fatalf("closing request lost the announced batch: ids=%v surplus result=%v", ids, surplusResult)
			}
		})
	}
}

type boundaryPictureTools struct{ fakeTools }

func (f *boundaryPictureTools) Execute(ctx context.Context, c llm.ToolCall) Observation {
	obs := f.fakeTools.Execute(ctx, c)
	obs.Image = &llm.Image{Name: "fixture.png", MediaType: "image/png", Data: []byte("fixture bytes"), Tokens: 16}
	return obs
}
func TestRunTurnPictureAndSteeringAtClosingBoundary(t *testing.T) {
	client := &closingCallProbe{scriptLLM: scriptLLM{script: []llm.Response{resp("", toolCall("picture", "read", `{}`)), textResp("seen")}}}
	tools := &boundaryPictureTools{fakeTools{results: map[string]string{"read": "fixture picture"}}}
	loop := New(client, tools, &fakeDefs{}, nil, nil, testBounds(Config{MaxIterations: limits.Of(1)}))
	steering := &scriptSteering{words: []string{"operator fixture message"}}
	loop.SetSteering(steering)
	result, err := loop.Run(t.Context(), "system", []llm.Message{{Role: "user", Content: "go"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(client.disabled, []bool{false, true}) || !result.ExhaustedBudget || result.FinalText != "seen" || steering.drains != 1 {
		t.Fatalf("closing boundary: requests=%v drains=%d result=%+v", client.disabled, steering.drains, result)
	}
	closing := client.requests[1]
	if len(closing) == 0 || trailingUserMessages(closing) != 1 {
		t.Fatalf("closing boundary must be one user message: %+v", closing)
	}
	last := closing[len(closing)-1]
	imageAt := strings.Index(last.Content, "sent here:")
	steeringAt := strings.Index(last.Content, "operator fixture message")
	limitAt := strings.Index(last.Content, roundLimitAsk)
	if imageAt < 0 || steeringAt <= imageAt || limitAt <= steeringAt || len(last.Images) != 1 || last.Images[0].Name != "fixture.png" || !bytes.Equal(last.Images[0].Data, []byte("fixture bytes")) {
		t.Fatalf("closing boundary payload: %+v", last)
	}
}
