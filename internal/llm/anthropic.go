package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"uuid"

	"github.com/aiii-dot-id/aii-os/internal/llm/wire"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const anthropicVersionHeader = "anthropic-version"

type HeaderNotConfiguredError struct {
	Header string
	Key    string
}

func (e *HeaderNotConfiguredError) Error() string {
	return fmt.Sprintf("the %s request header is not configured: set %s in providers.json (no value is compiled in)", e.Header, e.Key)
}

type anthContent struct {
	Raw          json.RawMessage `json:"-"`
	Type         string          `json:"type"`
	Text         string          `json:"text,omitempty"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Input        json.RawMessage `json:"input,omitempty"`
	ToolUseID    string          `json:"tool_use_id,omitempty"`
	Content      string          `json:"content,omitempty"`
	CacheControl *anthCache      `json:"cache_control,omitempty"`

	Thinking  *string `json:"thinking,omitempty"`
	Signature string  `json:"signature,omitempty"`
	Data      string  `json:"data,omitempty"`

	Source *anthSource `json:"source,omitempty"`
}

type anthSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthCache struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

func markLastBlock(msgs []anthMessage, mark func() *anthCache) {
	for i := len(msgs) - 1; i >= 0; i-- {
		blocks := msgs[i].Content
		for j := len(blocks) - 1; j >= 0; j-- {
			block := &blocks[j]
			if block.Type == "text" && block.Text == "" {
				continue
			}
			if block.Type == "text" || block.Type == "tool_result" || block.Type == "tool_use" {
				block.CacheControl = mark()
				return
			}
		}
	}
}

type anthMessage struct {
	Role    string        `json:"role"`
	Content []anthContent `json:"content"`
}

type anthTool struct {
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	InputSchema  map[string]any `json:"input_schema"`
	CacheControl *anthCache     `json:"cache_control,omitempty"`
}

type anthOutputConfig struct {
	Effort string `json:"effort,omitempty"`
}

type anthThinking struct {
	Type string `json:"type"`

	Display string `json:"display,omitempty"`

	BudgetTokens int `json:"budget_tokens,omitempty"`
}

type anthRequest struct {
	Stream            bool              `json:"stream,omitempty"`
	Metadata          *anthMetadata     `json:"metadata,omitempty"`
	ContextManagement json.RawMessage   `json:"context_management,omitempty"`
	Diagnostics       *anthDiagnostics  `json:"diagnostics,omitempty"`
	Model             string            `json:"model"`
	System            []anthContent     `json:"system,omitempty"`
	Messages          []anthMessage     `json:"messages"`
	Tools             []anthTool        `json:"tools,omitempty"`
	MaxTokens         int               `json:"max_tokens"`
	Temperature       *float64          `json:"temperature,omitempty"`
	TopP              *float64          `json:"top_p,omitempty"`
	Thinking          *anthThinking     `json:"thinking,omitempty"`
	ToolChoice        *anthToolChoice   `json:"tool_choice,omitempty"`
	OutputConfig      *anthOutputConfig `json:"output_config,omitempty"`
}

type anthDiagnostics struct {
	PreviousMessageID *string `json:"previous_message_id"`
}

type anthToolChoice struct {
	Type string `json:"type"`
}

type anthResponse struct {
	ID          string          `json:"id"`
	Model       reportedName    `json:"model"`
	Diagnostics json.RawMessage `json:"diagnostics"`
	Content     []anthContent   `json:"content"`
	StopReason  string          `json:"stop_reason"`
	StopDetails json.RawMessage `json:"stop_details"`

	Usage *anthUsage `json:"usage"`

	cutCall bool
	cutTool string
}

type anthUsage struct {
	missing       bool
	readReported  bool
	writeReported bool
	CacheCreation struct {
		FiveMinutes int `json:"ephemeral_5m_input_tokens"`
		OneHour     int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

func clampAnthropicThinkingBudget(maxTokens, thinkingBudget int) *anthThinking {
	if thinkingBudget <= 0 {
		return nil
	}
	const (
		anthVisibleFloor   = 1024
		anthMinThinkBudget = 1024
	)
	budget := thinkingBudget
	if maxTokens-budget < anthVisibleFloor {

		budget = maxTokens - anthVisibleFloor
	}

	if budget < anthMinThinkBudget {
		return nil
	}
	return &anthThinking{Type: "enabled", BudgetTokens: budget}
}

func (c *Client) chatAnthropic(ctx context.Context, messages []Message, opts ChatOptions) (*Response, error) {
	policy, err := c.cachePolicy()
	if err != nil {
		return nil, err
	}
	req, err := c.buildAnthropicRequest(messages, opts, policy, c.effectiveMaxOutputTokens(ctx))
	if err != nil {
		return nil, err
	}
	ar, requestID, err := c.sendAnthropicRequest(ctx, req, messages, policy)
	if err != nil {
		return nil, err
	}
	return decodeAnthropicResponse(ar, requestID)
}

func (c *Client) buildAnthropicRequest(messages []Message, opts ChatOptions, policy CachePolicy, maxTokens int) (anthRequest, error) {
	slots := 4
	marker := func(ttl string) *anthCache {
		if policy.Mode == CacheOff || slots == 0 {
			return nil
		}
		slots--
		return &anthCache{Type: "ephemeral", TTL: ttl}
	}
	tools, thinkingBudget := opts.Tools, opts.ThinkingBudget
	req := anthRequest{Model: c.model, MaxTokens: maxTokens, Temperature: c.temperature, TopP: c.topP}
	if opts.DisableTools {
		req.ToolChoice = &anthToolChoice{Type: "none"}
	}
	if opts.RequireTool {

		req.ToolChoice = &anthToolChoice{Type: "any"}
	}
	if policy.Diagnostics {
		req.Diagnostics = &anthDiagnostics{}
		if opts.PreviousResponseID != "" {
			id := opts.PreviousResponseID
			req.Diagnostics.PreviousMessageID = &id
		}
	}
	systemOnly := len(messages) == 1 && messages[0].Role == "system"

	switch c.thinkingMode {
	case "adaptive":
		req.Thinking = &anthThinking{Type: "adaptive"}
	case "budget", "enabled":

		req.Thinking = clampAnthropicThinkingBudget(req.MaxTokens, thinkingBudget)
	default:
	}

	if plan := c.summaryPlan(); req.Thinking != nil && plan.Sent {
		req.Thinking.Display = plan.Wire
	}

	if plan := c.effortPlan; plan.Sent {
		req.OutputConfig = &anthOutputConfig{Effort: plan.Wire}
	}
	if c.creds != nil && c.oauthBillingText != "" {
		req.System = append(req.System, anthContent{Type: "text", Text: c.oauthBillingText})
	}

	if len(tools) > 0 {
		slots--
	}
	if policy.Mode != CacheExplicit {
		slots--
	}

	for _, m := range messages {
		if m.Role != "system" || m.Content == "" {
			continue
		}
		if systemOnly {
			continue
		}
		if m.StableLen > 0 && m.StableLen < len(m.Content) {
			req.System = append(req.System,
				anthContent{Type: "text", Text: m.Content[:m.StableLen], CacheControl: marker(policy.TTL)},
				anthContent{Type: "text", Text: m.Content[m.StableLen:]},
			)
		} else {
			req.System = append(req.System, anthContent{Type: "text", Text: m.Content, CacheControl: marker(policy.TTL)})
		}
	}

	if len(tools) > 0 {
		slots++
	}

	for i, t := range tools {
		schema, lifted := liftTopLevelCombinators(t.Function.Parameters)
		at := anthTool{Name: t.Function.Name, Description: t.Function.Description, InputSchema: schema}
		if at.InputSchema == nil {
			at.InputSchema = map[string]any{"type": "object"}
		}
		if lifted != "" {

			at.Description = strings.TrimSpace(at.Description + "\n\n" + lifted)
		}
		if i == len(tools)-1 {
			at.CacheControl = marker(policy.TTL)
		}
		req.Tools = append(req.Tools, at)
	}

	if err := appendAnthropicMessages(&req, messages, systemOnly, policy, marker); err != nil {
		return anthRequest{}, err
	}

	if policy.Mode != CacheExplicit {
		slots++
		ttl := policy.TailTTL
		if ttl == "" {
			ttl = policy.TTL
		}
		markLastBlock(req.Messages, func() *anthCache { return marker(ttl) })
	}
	return req, nil
}

func appendAnthropicMessages(req *anthRequest, messages []Message, systemOnly bool, policy CachePolicy, marker func(string) *anthCache) error {
	for _, m := range messages {
		if m.CacheBefore && policy.Mode != CacheExplicit && m.Role == "user" {
			markLastBlock(req.Messages, func() *anthCache { return marker(policy.TTL) })
		}
		switch m.Role {
		case "system":
			if systemOnly {
				req.Messages = append(req.Messages, anthMessage{
					Role: "user", Content: []anthContent{{Type: "text", Text: m.Content}},
				})
			}
		case "assistant":
			if len(m.NativeContent) > 0 && (m.NativeDialect == "" || m.NativeDialect == "anthropic") {
				var blocks []anthContent
				if err := json.Unmarshal(m.NativeContent, &blocks); err != nil {
					return fmt.Errorf("invalid native assistant replay: %w", err)
				}
				req.Messages = append(req.Messages, anthMessage{Role: "assistant", Content: blocks})
				continue
			}
			am := anthMessage{Role: "assistant"}

			for _, tb := range m.Thinking {
				if tb.Kind == "redacted_thinking" {
					am.Content = append(am.Content, anthContent{Type: tb.Kind, Data: tb.Data})
					continue
				}
				text := tb.Text
				am.Content = append(am.Content, anthContent{
					Type: "thinking", Thinking: &text, Signature: tb.Signature,
				})
			}
			if m.Content != "" {
				am.Content = append(am.Content, anthContent{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				am.Content = append(am.Content, anthContent{
					Type: "tool_use", ID: tc.ID, Name: tc.Function.Name,
					Input: normalizeToolInput(tc.Function.Arguments),
				})
			}
			if len(am.Content) > 0 {
				req.Messages = append(req.Messages, am)
			}
		case "tool":
			block := anthContent{Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content}
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "user" && len(req.Messages[n-1].Content) > 0 && req.Messages[n-1].Content[0].Type == "tool_result" {
				req.Messages[n-1].Content = append(req.Messages[n-1].Content, block)
			} else {
				req.Messages = append(req.Messages, anthMessage{Role: "user", Content: []anthContent{block}})
			}
		default:

			content := make([]anthContent, 0, len(m.Images)+1)
			for _, img := range m.Images {
				block := "image"
				switch {
				case !Writes(DialectAnthropic, img.MediaType):
					return unwritten(DialectAnthropic, img)
				case img.MediaType == "application/pdf":
					block = "document"
				}
				content = append(content, anthContent{Type: block, Source: &anthSource{Type: "base64", MediaType: img.MediaType, Data: base64.StdEncoding.EncodeToString(img.Data)}})
			}
			req.Messages = append(req.Messages, anthMessage{Role: "user", Content: append(content, anthContent{Type: "text", Text: m.Content})})
		}
	}
	return nil
}

func (c *Client) sendAnthropicRequest(ctx context.Context, req anthRequest, messages []Message, policy CachePolicy) (anthResponse, string, error) {
	var promptID string
	var err error
	if c.creds != nil && c.claudeCode != nil {
		promptID, err = c.prepareClaudeRequest(&req, messages)
		if err != nil {
			return anthResponse{}, "", err
		}
	} else {

		req.Stream = !c.noStream
	}
	body, err := marshalAnthropic(req, c.claudeCode, c.creds != nil)
	if err != nil {
		return anthResponse{}, "", fmt.Errorf("marshal anthropic request: %w", err)
	}
	endpoint := strings.TrimSuffix(c.endpoint, "/")
	if endpoint == "" {
		endpoint = "https://api.anthropic.com"
	}
	requestPath := "/v1/messages"
	if c.creds != nil && c.claudeCode != nil {
		requestPath = c.claudeCode.RequestPath
	}
	if req.Stream {
		ctx = context.WithValue(ctx, streamKey{}, true)
	}
	attempt := 0
	httpResp, err := c.post(ctx, endpoint+requestPath, body, func(httpReq *http.Request, cred Credential) error {
		if c.creds != nil {

			applyAuth(httpReq, cred)
		} else if cred.Token != "" {
			httpReq.Header.Set("x-api-key", cred.Token)
		}
		if c.creds != nil && c.claudeCode != nil {
			for key, value := range c.claudeHeaders(promptID, uuid.New().String(), attempt) {
				httpReq.Header.Set(key, value)
			}
			attempt++
		}
		if policy.Diagnostics {
			if policy.DiagnosticsBeta == "" {
				return &HeaderNotConfiguredError{Header: "anthropic-beta (cache diagnostics)", Key: "the provider entry's cache.diagnostics_beta"}
			}
			httpReq.Header.Set("anthropic-beta", addBeta(httpReq.Header.Get("anthropic-beta"), policy.DiagnosticsBeta))
		}

		if httpReq.Header.Get(anthropicVersionHeader) == "" {
			key := `the provider entry's headers["anthropic-version"]`
			if c.creds != nil {
				key = `claude_code.headers["anthropic-version"] (or credential_options "header_anthropic-version")`
			}
			return &HeaderNotConfiguredError{Header: anthropicVersionHeader, Key: key}
		}
		return nil
	})
	if err != nil {
		return anthResponse{}, "", err
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		refusal, err := refusalError(httpResp)
		if err != nil {
			return anthResponse{}, "", err
		}
		return anthResponse{}, "", refusal
	}

	var ar anthResponse
	mediaType, _, _ := mime.ParseMediaType(httpResp.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		ar, err = readAnthropicStream(httpResp.Body, wire.TextObserver(ctx))
	} else {
		var body []byte
		var truncated bool
		body, truncated, err = readBounded(httpResp.Body, maxResponseBytes)
		if err == nil && truncated {
			err = fmt.Errorf("API response exceeds %d bytes", maxResponseBytes)
		}
		if err == nil {
			err = json.Unmarshal(body, &ar)
		}
	}
	if err != nil {
		return anthResponse{}, "", fmt.Errorf("decode anthropic response: %w", err)
	}
	if ar.cutCall {

		logsink.Warn("llm.return", "%s %s reached its output limit inside the arguments of a call to the tool %q — the incomplete call was left out and not run; the reply is returned as cut off", c.providerLabel(), c.model, ar.cutTool)
	}
	return ar, httpResp.Header.Get("request-id"), nil
}

func decodeAnthropicResponse(ar anthResponse, requestID string) (*Response, error) {

	var msg Message
	var err error
	msg.Role = "assistant"
	msg.NativeDialect = "anthropic"
	msg.NativeContent, err = json.Marshal(ar.Content)
	if err != nil {
		return nil, fmt.Errorf("preserve assistant blocks: %w", err)
	}

	usage := anthUsageOf(ar.Usage)
	if usage.Reported {
		msg.OutputTokens = usage.CompletionTokens
	}
	var texts []string
	for _, blk := range ar.Content {
		switch blk.Type {
		case "text":
			texts = append(texts, blk.Text)
		case "thinking", "redacted_thinking":
			text := ""
			if blk.Thinking != nil {
				text = *blk.Thinking
			}
			msg.Thinking = append(msg.Thinking, ThinkingBlock{
				Kind: blk.Type, Text: text, Signature: blk.Signature, Data: blk.Data,
			})
		case "tool_use":
			tc := ToolCall{ID: blk.ID, Type: "function"}
			tc.Function.Name = blk.Name
			tc.Function.Arguments = string(blk.Input)
			msg.ToolCalls = append(msg.ToolCalls, tc)
		}
	}
	msg.Content = strings.Join(texts, "\n")

	var account []string
	for _, tb := range msg.Thinking {
		if tb.Kind == "thinking" && strings.TrimSpace(tb.Text) != "" {
			account = append(account, tb.Text)
		}
	}

	finish := "stop"
	switch ar.StopReason {
	case "tool_use":
		finish = "tool_calls"
	case "max_tokens":
		finish = "length"
	case "", "end_turn", "stop_sequence":
		finish = "stop"
	default:
		finish = ar.StopReason
	}

	return &Response{
		Choices: []Choice{{Message: msg, FinishReason: finish, ReasoningAccount: strings.Join(account, "\n\n")}},
		Usage:   usage, ID: ar.ID, ModelID: string(ar.Model), RequestID: requestID, Diagnostics: ar.Diagnostics, StopDetails: ar.StopDetails,
	}, nil
}

func normalizeToolInput(arguments string) json.RawMessage {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return json.RawMessage(`{}`)
	}
	if json.Valid([]byte(trimmed)) && strings.HasPrefix(trimmed, "{") {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage(`{}`)
}

func anthUsageOf(u *anthUsage) Usage {
	if u == nil || u.missing {
		return Usage{Problem: "missing_usage"}
	}
	in, ok := wire.TokenSum(u.InputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens)
	total, valid := wire.TokenSum(in, u.OutputTokens)
	if !ok || !valid {
		return Usage{Problem: "invalid_usage", Refused: fmt.Sprintf("input_tokens=%d cache_read_input_tokens=%d cache_creation_input_tokens=%d output_tokens=%d",
			u.InputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens, u.OutputTokens)}
	}
	usage := Usage{PromptTokens: in, CompletionTokens: u.OutputTokens, TotalTokens: total, Reported: true,
		CachedPromptTokens: u.CacheReadInputTokens, CacheWriteTokens: u.CacheCreationInputTokens,
		CacheWrite5mTokens: u.CacheCreation.FiveMinutes, CacheWrite1hTokens: u.CacheCreation.OneHour,
		CacheReadReported: u.readReported || u.CacheReadInputTokens > 0, CacheWriteReported: u.writeReported || u.CacheCreationInputTokens > 0}
	usage.Validate()
	return usage
}

func liftTopLevelCombinators(in map[string]any) (map[string]any, string) {
	var present []string
	for _, k := range []string{"anyOf", "oneOf", "allOf"} {
		if _, ok := in[k]; ok {
			present = append(present, k)
		}
	}
	if len(present) == 0 {
		return in, ""
	}

	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	var notes []string
	for _, k := range present {
		delete(out, k)
		if req := requiredGroups(in[k]); len(req) > 0 {
			switch k {
			case "allOf":
				notes = append(notes, "All of these are required: "+strings.Join(req, "; ")+".")
			default:
				notes = append(notes, "At least one of these is required: "+strings.Join(req, "; ")+".")
			}
			continue
		}
		notes = append(notes, "This tool declares a top-level "+k+" constraint that this provider cannot carry; consult the tool's documentation for the exact rule.")
	}
	return out, strings.Join(notes, " ")
}

func requiredGroups(v any) []string {
	branches, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, b := range branches {
		m, ok := b.(map[string]any)
		if !ok || len(m) != 1 {
			return nil
		}
		raw, ok := m["required"].([]any)
		if !ok || len(raw) == 0 {
			return nil
		}
		var names []string
		for _, n := range raw {
			s, ok := n.(string)
			if !ok {
				return nil
			}
			names = append(names, s)
		}
		out = append(out, strings.Join(names, " and "))
	}
	return out
}
