package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

// WHAT MOVES THE NEXT TURN TO THE NEXT PROVIDER IS ONE TABLE (H10.S19, T7;
// D452.3.1, the table of codex 002503Z as ruled). Only typed unavailability
// counts, after the client's own retries, and only while the turn still had
// its time and nobody stopped it: no HTTP response, a stream the transport
// cut, a 500, 502, 503 or 504, and a 429 with no quota or billing marker.
// Every other failure keeps the provider: a 408, a credential refused, a
// quota, any other 4xx, a provider's error event or a malformed chunk in a
// stream, an empty reply, the host's own refusals, a stop, a shutdown, the
// turn's deadline. Each row says the neutral cause it is told by.
func TestOnlyAProvidersUnavailabilityMovesTheNextTurn(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	status := func(code int, body string) error { return &llm.HTTPError{StatusCode: code, Body: body} }
	var badChunk error
	{
		var v map[string]any
		badChunk = fmt.Errorf("decode stream chunk: %w", json.Unmarshal([]byte("{nope"), &v))
	}
	live := context.Background()
	stopped, stop := context.WithCancelCause(context.Background())
	stop(StoppedByOperator)
	out, done := context.WithTimeout(context.Background(), -time.Second)
	defer done()

	for _, c := range []struct {
		row   string
		ctx   context.Context
		err   error
		cause string // "" keeps the provider
	}{
		{"no HTTP response: connection refused", live, fmt.Errorf("LLM call: %w", &llm.NoResponse{Err: refused}), ProviderUnreached},
		{"no HTTP response: the client's ceiling on a silent server", live, &llm.NoResponse{Err: fmt.Errorf("client timeout: %w", context.DeadlineExceeded)}, ProviderUnreached},
		{"a stream the transport cut", live, fmt.Errorf("LLM call: %w", &llm.StreamFailure{Transport: true, Generated: true, Err: errors.New("read response stream: unexpected EOF")}), ProviderUnreached},
		{"HTTP 500", live, status(500, "fixture"), ProviderServerError},
		{"HTTP 502", live, status(502, "fixture"), ProviderServerError},
		{"HTTP 503", live, fmt.Errorf("LLM call: %w", status(503, "fixture")), ProviderServerError},
		{"HTTP 504", live, status(504, "fixture"), ProviderServerError},
		{"HTTP 429 with no quota or billing marker", live, status(429, `{"error":{"type":"rate_limit_error","message":"slow down"}}`), ProviderOverCapacity},
		{"HTTP 429 with a quota marker", live, status(429, `{"error":{"type":"insufficient_quota","message":"You exceeded your current quota"}}`), ""},
		{"HTTP 429 with a billing marker", live, status(429, `{"error":{"code":"billing_not_active"}}`), ""},
		{"HTTP 408", live, status(408, "fixture"), ""},
		{"HTTP 401", live, status(401, "fixture"), ""},
		{"HTTP 403", live, status(403, "fixture"), ""},
		{"HTTP 402", live, status(402, "fixture"), ""},
		{"HTTP 400", live, status(400, "fixture"), ""},
		{"HTTP 404", live, status(404, "fixture"), ""},
		{"HTTP 501", live, status(501, "fixture"), ""},
		{"a provider's error event in its stream", live, &llm.StreamFailure{Text: `{"type":"overloaded_error"}`}, ""},
		{"a malformed chunk", live, badChunk, ""},
		{"an empty reply", live, emptyReply("LLM response has no choices"), ""},
		{"the host's admission refusal", live, &llm.ContextLimitError{Required: 20, Limit: 10}, ""},
		{"an error of no type", live, errors.New("compose: something"), ""},
		{"the operator's stop, in the error", live, fmt.Errorf("LLM call: %w", StoppedByOperator), ""},
		{"a shutdown, in the error", live, RuntimeShuttingDown, ""},
		{"the operator's stop, in the turn's context", stopped, &llm.NoResponse{Err: refused}, ""},
		{"the turn's own deadline", out, &llm.NoResponse{Err: refused}, ""},
		{"no failure", live, nil, ""},
	} {
		t.Run(c.row, func(t *testing.T) {
			cause, moves := ProviderUnavailable(c.ctx, c.err)
			if moves != (c.cause != "") || cause != c.cause {
				t.Fatalf("ProviderUnavailable = %q, %t; want %q, %t", cause, moves, c.cause, c.cause != "")
			}
		})
	}
}

// A STREAM THE TRANSPORT CUT IS TOLD TO THE IDENTITY AS IT WAS BEFORE IT WAS
// TYPED: the substrate's failure, never "the provider failed while
// answering", which is a provider's own error event. Plant: drop
// the Transport test in interruptCause, and this is red.
func TestACutStreamIsToldAsTheSubstratesFailure(t *testing.T) {
	cut := fmt.Errorf("LLM call: %w", &llm.StreamFailure{Transport: true, Err: errors.New("read response stream: unexpected EOF")})
	if got := FailureCause(cut); got != SubstrateFailed {
		t.Fatalf("a cut stream is told as %q; it was %q", got, SubstrateFailed)
	}
	if got := FailureCause(&llm.StreamFailure{Text: "overloaded"}); got != providerFailedAnswering {
		t.Fatalf("rig: a provider's error event is told as %q", got)
	}
}
