package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type CapFieldAdmission uint8

const (
	CapFieldNoRetry CapFieldAdmission = iota

	CapFieldNoModelRow

	CapFieldRowUnset
)

func (a CapFieldAdmission) why() string {
	if a == CapFieldRowUnset {
		return "the providers table's row for this model has no cap field recorded"
	}
	return "the providers table has no row for this model"
}

func (e *HTTPError) refusesMaxTokens() bool {
	if e.StatusCode != http.StatusBadRequest {
		return false
	}
	var body struct {
		Error struct {
			Code  string `json:"code"`
			Param string `json:"param"`
		} `json:"error"`
	}
	return json.Unmarshal([]byte(e.Body), &body) == nil &&
		body.Error.Code == "unsupported_parameter" && body.Error.Param == "max_tokens"
}

func (c *Client) CapFieldAdmissionMatches(a CapFieldAdmission) bool {
	return c.capFieldRetry == a
}

func (c *Client) sendsCompletionCap() bool {
	return c.maxCompletionTokens || c.learnedCompletionCap.Load()
}

func (c *Client) retriesCapField(ctx context.Context, body openAIBody, err error) bool {
	var refused *HTTPError
	return c.capFieldRetry != CapFieldNoRetry && ctx.Err() == nil &&
		body.has("max_tokens") && !body.has("max_completion_tokens") &&
		errors.As(err, &refused) && refused.refusesMaxTokens()
}

func (c *Client) resendWithCompletionCap(ctx context.Context, req ChatRequest, messages []Message, exactTools bool, rung int32, refused error) (*Response, error) {
	req.MaxCompletionTokens, req.MaxTokens = req.MaxTokens, 0
	body, err := c.openAIRequest(req, messages, exactTools)
	if err != nil {
		return nil, err
	}
	resp, err := c.chatOpenAIOnce(ctx, body, rung)
	if err != nil {
		logsink.Warn("llm.refusal", "provider %q, model %s: the vendor refused max_tokens, and the request sent again with max_completion_tokens failed too; nothing is learned. The first refusal: %s",
			c.entry, c.model, clip(refused.Error(), 300))
		return resp, &capResendFailed{err}
	}
	if c.learnedCompletionCap.CompareAndSwap(false, true) {
		logsink.Warn("llm.refusal", "provider %q, model %s: the vendor refused max_tokens and took max_completion_tokens: %s. This client sends max_completion_tokens from here on; a row for the model with \"max_completion_tokens\": true makes that the rule",
			c.entry, c.model, c.capFieldRetry.why())
	}
	return resp, nil
}

type capResendFailed struct{ err error }

func (e *capResendFailed) Error() string { return e.err.Error() }
func (e *capResendFailed) Unwrap() error { return e.err }

func (c *Client) chatOpenAIOnce(ctx context.Context, body openAIBody, mode int32) (*Response, error) {
	if mode < streamOff {
		resp, _, err := c.chatOpenAIStream(ctx, body, mode)
		return resp, err
	}
	whole, err := body.bytes()
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	return c.chatOpenAIWhole(ctx, whole)
}
