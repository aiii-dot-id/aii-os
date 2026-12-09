package conversation

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func unhandledStop(reason string) string {
	switch reason {
	case "", "stop", "tool_calls", "length":
		return ""
	case "model_context_window_exceeded":
		return declare("The reply was cut off because the model context window filled (model_context_window_exceeded). Continue in a fresh turn or reduce the retained context.")
	case "refusal":
		return declare("The model provider declined this request. That is the substrate's safety layer, not the identity's choice.")
	}
	return declare("The model stopped for a reason this build does not recognise (%s). The turn ended there.", reason)
}

type TurnStop string

func (s TurnStop) Error() string { return string(s) }

func (TurnStop) Is(target error) bool { return target == context.Canceled }

type emptyReply string

func (e emptyReply) Error() string { return string(e) }

func interruptCause(ctx context.Context, err error) string {
	var answered *llm.HTTPError
	var failed *llm.StreamFailure
	var stop TurnStop
	var empty emptyReply
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		if errors.As(context.Cause(ctx), &stop) {
			return string(stop)
		}
		return cancelledUnnamed
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "the turn ran out of time"
	case errors.As(err, &empty):
		return "the model returned an empty reply"
	case errors.As(err, &answered):
		return providerAnswer(answered)
	case errors.As(err, &failed) && !failed.Transport:
		return providerFailedAnswering
	default:

		return SubstrateFailed
	}
}

const (
	ProviderUnreached    = "the provider could not be reached"
	ProviderServerError  = "the provider reported a server error"
	ProviderOverCapacity = "the provider was over capacity"
)

func ProviderUnavailable(ctx context.Context, err error) (cause string, ok bool) {
	if err == nil || ctx.Err() != nil {
		return "", false
	}

	var stop TurnStop
	if errors.Is(err, context.Canceled) || errors.As(err, &stop) {
		return "", false
	}
	var answered *llm.HTTPError
	if errors.As(err, &answered) {
		switch answered.StatusCode {
		case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return ProviderServerError, true
		case http.StatusTooManyRequests:
			if !answered.QuotaOrBilling() {
				return ProviderOverCapacity, true
			}
		}
		return "", false
	}
	var cut *llm.StreamFailure
	if errors.As(err, &cut) {
		if cut.Transport {
			return ProviderUnreached, true
		}
		return "", false
	}
	var unreached *llm.NoResponse
	if errors.As(err, &unreached) {
		return ProviderUnreached, true
	}
	return "", false
}

func FailureCause(err error) string {
	var stop TurnStop
	if errors.As(err, &stop) {
		return string(stop)
	}
	return interruptCause(context.Background(), err)
}

func providerAnswer(e *llm.HTTPError) string {
	status := fmt.Sprintf("HTTP %d", e.StatusCode)
	if text := http.StatusText(e.StatusCode); text != "" {
		status += " " + text
	}
	said := "the model provider refused the request: " + status
	if e.StatusCode >= 500 {
		said = "the model provider failed: " + status
	}
	if e.RetryAfter > 0 {
		said += fmt.Sprintf("; it asked for a wait of %s", e.RetryAfter.Round(time.Second))
	}
	return said
}
