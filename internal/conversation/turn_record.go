package conversation

import (
	"context"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"slices"
	"strings"
	"time"
	"uuid"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type turn struct {
	l   *Loop
	cfg Config

	started time.Time

	ctx context.Context

	messages []llm.Message
	fit      fitState

	systemBase         string
	toolDefs           []llm.ToolDefinition
	previousResponseID string

	spoken             []string
	finalText          string
	stateChangingCalls []RecordedActionRef
	modelID            string
	turnUsage          TurnUsage
	toolCallsSoFar     int

	lastStatus string

	doneOrdinals []int

	callsOK, callsFailed, callsRefused int
	toolCallsRecorded                  int
	emissionCoverageIncomplete         bool

	schemaRefusals int

	refusedDefs map[string]bool
	roundsUsed  int
	reasoning   []CallReasoning
	calls       int

	drainedSteering []string

	roundImages []llm.Image

	notes []string

	turnID  string
	ordinal int

	requests  int
	requestOf map[int]interaction.RequestFacts

	replyCalls int

	scoped  bool
	offered map[string]bool

	plainFacts string

	closing bool
}

func (l *Loop) newTurn(ctx context.Context, system llm.Message, history []llm.Message, omittedHistory int, facts string) (*turn, error) {
	started := l.clock()
	l.cfgMu.RLock()
	cfg := l.cfg
	l.cfgMu.RUnlock()
	if err := cfg.unset(); err != nil {
		return nil, err
	}
	if len(history) == 0 || history[len(history)-1].Role != "user" {
		return nil, fmt.Errorf("conversation context: current input must be the final user message")
	}
	if omittedHistory < 0 {
		omittedHistory = 0
	}
	for len(history) > 1 && !opensExchange(history[0]) {
		if !history[0].Qualifies {
			omittedHistory++
		}
		history = history[1:]
	}

	toolDefs := []llm.ToolDefinition{}
	if l.defs != nil {
		toolDefs = l.defs.ToolDefinitions(cfg.Checkpoint)
	}

	toolDefs, err := FilterRequestTools(ctx, toolDefs)
	if err != nil {
		return nil, err
	}

	var withheld []string
	if w, ok := l.llm.(toolWithholder); ok {
		toolDefs, withheld = w.WithheldTools(toolDefs)
	}

	plainFacts := facts
	facts, err = offerFacts(ctx, cfg.WallFact, toolDefs, toolDefs, plainFacts)
	if err != nil {
		return nil, err
	}

	system.Role = "system"

	messages := append([]llm.Message{system}, history...)
	fit := fitState{current: len(messages) - 1, omitted: omittedHistory, baseOmitted: omittedHistory,
		fallback: cfg.ContextBudgetFallback, readOnly: cfg.ReplaySafe, facts: facts, chunk: cfg.HistoryChunk,
		thinking: cfg.ThinkingKept != nil && cfg.ThinkingKept()}
	fit.base, fit.based = messages[fit.current].Content, true
	for _, name := range withheld {
		fit.base += "\n" + toolNotOffered(name)
	}

	messages[fit.current].CacheBefore = true
	renderCurrent(messages, &fit)

	turnID := interaction.TurnID(ctx)
	if turnID == "" {
		turnID = "turn_" + uuid.New().String()
	}
	ctx = interaction.WithTurn(ctx, turnID)

	ctx = withShown(ctx, toolDefs)

	ctx = logsink.WithSource(ctx, logsink.Source{Turn: shortTurn(turnID)})
	refusedDefs := map[string]bool{}
	for _, name := range withheld {
		refusedDefs[name] = true
	}
	offered := make(map[string]bool, len(toolDefs))
	for _, d := range toolDefs {
		offered[d.Function.Name] = true
	}
	return &turn{l: l, cfg: cfg, started: started, ctx: ctx, messages: messages, fit: fit,
		systemBase: system.Content, toolDefs: toolDefs, turnID: turnID, refusedDefs: refusedDefs,
		scoped: requestScoped(ctx), offered: offered, plainFacts: plainFacts}, nil
}

func (t *turn) keepReasoning(r *llm.Response) {
	t.calls++
	if r == nil || len(r.Choices) == 0 {
		return
	}
	text, account := r.Choices[0].Reasoning, false
	if strings.TrimSpace(text) == "" {
		text, account = r.Choices[0].ReasoningAccount, true
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	t.reasoning = append(t.reasoning, CallReasoning{Call: t.calls, Model: r.ModelID, Text: text, Account: account})
}

func (t *turn) fail(err error) (Result, error) {
	r := Result{Usage: t.turnUsage, ModelID: t.modelID, StatusLine: t.lastStatus, RefusedCalls: t.callsRefused, CallsDone: t.callsOK + t.callsFailed, ToolCallsUsed: t.toolCallsSoFar, ToolCallsEmitted: t.ordinal, ToolCallCoverageComplete: t.emissionCoverageComplete(), RoundsUsed: t.roundsUsed, Reasoning: t.reasoning}
	if len(t.drainedSteering) > 0 {
		r.Unanswered = append([]string(nil), t.drainedSteering...)
	}
	if len(t.spoken) > 0 {
		r.Spoken = strings.Join(t.spoken, "\n\n")
	}
	if len(t.stateChangingCalls) > 0 {
		r.InterruptedActions = append([]RecordedActionRef(nil), t.stateChangingCalls...)
	}
	r.Notes = t.notes
	if len(t.spoken) > 0 || len(r.Unanswered) > 0 {
		r.Interrupted = interruptCause(t.ctx, err)
	}

	var stop TurnStop
	if errors.Is(err, context.Canceled) && errors.As(context.Cause(t.ctx), &stop) && !errors.Is(err, stop) {
		err = fmt.Errorf("%w: %w", err, stop)
	}
	return r, err
}

func (t *turn) refreshDefs() {

	defer t.offerChanged()
	if t.l.defs == nil {
		return
	}
	defs, err := FilterRequestTools(t.ctx, t.l.defs.ToolDefinitions(t.cfg.Checkpoint))
	if err != nil {
		return
	}
	if w, ok := t.l.llm.(toolWithholder); ok {
		defs, _ = w.WithheldTools(defs)
	}
	kept := withoutRefused(defs, t.refusedDefs)
	if sameToolNames(kept, t.toolDefs) {
		return
	}
	t.toolDefs = kept
	t.ctx = withShown(t.ctx, kept)
	t.offered = make(map[string]bool, len(kept))
	for _, d := range kept {
		t.offered[d.Function.Name] = true
	}
}

func (t *turn) offerChanged() { t.offerFor(t.toolDefs) }

func (t *turn) offerFor(sent []llm.ToolDefinition) {
	callable := sent
	if t.closing {
		callable = nil
	}
	if f, err := offerFacts(t.ctx, t.cfg.WallFact, sent, callable, t.plainFacts); err == nil {
		t.fit.facts = f
	}
}

func sameToolNames(a, b []llm.ToolDefinition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Function.Name != b[i].Function.Name {
			return false
		}
	}
	return true
}

func (t *turn) leaveOutRefusedTool(err error) bool {
	var refused *llm.ToolSchemaRefusedError
	if !errors.As(err, &refused) || t.schemaRefusals >= t.cfg.ToolSchemaRefusals {
		return false
	}
	at := -1
	for i, d := range t.toolDefs {
		if d.Function.Name == refused.Tool {
			at = i
			break
		}
	}
	if at < 0 {
		return false
	}

	kept := make([]llm.ToolDefinition, 0, len(t.toolDefs)-1)
	kept = append(append(kept, t.toolDefs[:at]...), t.toolDefs[at+1:]...)
	t.toolDefs = kept
	t.schemaRefusals++
	t.refusedDefs[refused.Tool] = true

	note := toolNotOffered(refused.Tool)
	if last := len(t.messages) - 1; last == t.fit.current {
		t.fit.base += "\n" + note
	} else {
		t.messages[last].Content += "\n" + note
	}
	logsink.WarnCtx(t.ctx, "llm.refusal", "the tool %q is left out of this turn: the model provider would not accept its definition (%d of at most %d this turn)",
		refused.Tool, t.schemaRefusals, t.cfg.ToolSchemaRefusals)
	return true
}

func (t *turn) leaveOutRefusedImages(err error) bool {
	var refused *llm.HTTPError
	var tool *llm.ToolSchemaRefusedError
	var tooBig *llm.ContextLimitError
	var note, why string
	switch {
	case errors.As(err, &tooBig):

		note = declare("the picture(s) or file(s) sent here did not fit this model's window with the rest of the request (about %d tokens, where it takes %d), so it was sent without them and you were not shown them", tooBig.Required, tooBig.Limit)
		why = "did not fit the model's window"
	case !errors.As(err, &refused) || errors.As(err, &tool):
		return false
	default:

		switch refused.StatusCode {
		case 400, 413, 415, 422:
		default:
			return false
		}
		note = declare("the model's provider refused the request that carried the picture(s) or file(s) sent here (HTTP %d), so it was sent again without them and you were not shown them", refused.StatusCode)
		why = fmt.Sprintf("refused (HTTP %d)", refused.StatusCode)
	}
	left := 0
	for i := range t.messages {
		if len(t.messages[i].Images) == 0 {
			continue
		}
		left += len(t.messages[i].Images)
		t.messages[i].Images = nil
		if i == t.fit.current {

			t.fit.base += "\n" + note
		} else {
			t.messages[i].Content += "\n" + note
		}
	}
	if left == 0 {
		return false
	}
	logsink.WarnCtx(t.ctx, "llm.refusal", "a request that carried %d picture(s) or file(s) %s: sent again without them", left, why)
	if t.cfg.ImagesRefused != nil {
		t.cfg.ImagesRefused(t.ctx, err, t.toolCallsSoFar > 0 || len(t.spoken) > 0)
	}
	return true
}

func (t *turn) ask(opts func() llm.ChatOptions) (*llm.Response, error) {
	call, resp, err := t.chat(opts())
	for err != nil && (t.leaveOutRefusedTool(err) || t.leaveOutRefusedImages(err)) {
		t.replyEnded(call, nil, WithdrawnAskedAgain)
		if llm.UnknownAttempts(err) > 0 {
			t.emissionCoverageIncomplete = true
		}
		t.turnUsage.failed(err)

		o := opts()
		t.offerFor(o.Tools)
		if ferr := fitRequest(&t.messages, &t.fit, t.systemBase, o.Tools, t.cfg.ContextBudgetTokens, t.l.transcript); ferr != nil {
			t.emissionCoverageIncomplete = true
			return nil, ferr
		}
		call, resp, err = t.chat(o)
	}
	switch {
	case err == nil && resp != nil && len(resp.Choices) > 0:
		t.replyEnded(call, resp, "")
	case t.ctx.Err() != nil:
		t.replyEnded(call, nil, WithdrawnStopped)
	default:
		t.replyEnded(call, nil, WithdrawnProvider)
	}

	if err != nil || resp == nil || len(resp.Choices) == 0 {
		t.emissionCoverageIncomplete = true
	} else if resp.Usage.UnknownAttempts > 0 {
		t.emissionCoverageIncomplete = true
	}
	return resp, err
}

func (t *turn) chat(o llm.ChatOptions) (int, *llm.Response, error) {
	t.requests++
	if _, ok := t.l.emit.(ReplyEmitter); !ok || HasResponseFormat(t.ctx) {
		resp, err := t.l.llm.Chat(t.ctx, t.messages, o)
		return 0, resp, err
	}
	t.replyCalls++
	call, re := t.replyCalls, t.l.emit.(ReplyEmitter)
	o.OnText = func(piece string) { re.ReplyText(call, piece) }
	resp, err := t.l.llm.Chat(t.ctx, t.messages, o)
	return call, resp, err
}

func (t *turn) replyEnded(call int, resp *llm.Response, withdrawn string) {
	if call == 0 {
		return
	}
	taken := ""
	if resp != nil && len(resp.Choices) > 0 {
		taken = resp.Choices[0].Message.Content
	}
	t.l.emit.(ReplyEmitter).ReplyEnded(call, taken, withdrawn)
}

func (t *turn) numberEmissions(resp *llm.Response) llm.Choice {
	choice := resp.Choices[0]
	if choice.FinishReason == "length" || choice.FinishReason == "model_context_window_exceeded" {

		t.emissionCoverageIncomplete = true
	}
	choice.Message.ToolCalls = slices.Clone(choice.Message.ToolCalls)
	if len(choice.Message.ToolCalls) == 0 {
		return choice
	}
	if t.requestOf == nil {
		t.requestOf = map[int]interaction.RequestFacts{}
	}
	facts := requestFacts(t.requests, resp)
	for i := range choice.Message.ToolCalls {
		t.ordinal++
		choice.Message.ToolCalls[i].EmissionOrdinal = t.ordinal
		t.requestOf[t.ordinal] = facts
	}
	return choice
}

func requestFacts(ordinal int, resp *llm.Response) interaction.RequestFacts {
	u := resp.Usage
	f := interaction.RequestFacts{Ordinal: ordinal, Model: resp.ModelID, UnknownAttempts: u.UnknownAttempts}
	if !u.Reported {
		return f
	}
	f.PromptTokens, f.CompletionTokens, f.TotalTokens = &u.PromptTokens, &u.CompletionTokens, &u.TotalTokens
	if u.CacheReadReported {
		f.CachedPromptTokens = &u.CachedPromptTokens
	}
	if u.CacheWriteReported {
		f.CacheWriteTokens = &u.CacheWriteTokens
	}
	return f
}

func (t *turn) emissionCoverageComplete() bool {
	return t.l.transcript != nil && !t.emissionCoverageIncomplete && t.toolCallsRecorded == t.ordinal
}

func (t *turn) recordToolStart(model string, tc llm.ToolCall) error {
	if t.l.transcript == nil {
		return nil
	}
	durable := true
	var err error
	if tr, ok := t.l.transcript.(durableStartToolTranscript); ok {
		var reqPtr *interaction.RequestFacts
		if request, emitted := t.requestOf[tc.EmissionOrdinal]; emitted {
			reqCopy := request
			reqPtr = &reqCopy
		}
		durable, err = tr.RecordToolStartDurable(t.turnID, tc.EmissionOrdinal, tc.ID, tc.Function.Name, tc.Function.Arguments, model, reqPtr)
	} else if tr, keeps := t.l.transcript.(requestToolTranscript); keeps {
		if request, emitted := t.requestOf[tc.EmissionOrdinal]; emitted {
			err = tr.RecordToolStartOfRequest(t.turnID, tc.EmissionOrdinal, tc.ID, tc.Function.Name, tc.Function.Arguments, model, request)
		} else {
			err = t.l.transcript.RecordToolStart(t.turnID, tc.EmissionOrdinal, tc.ID, tc.Function.Name, tc.Function.Arguments, model)
		}
	} else {
		err = t.l.transcript.RecordToolStart(t.turnID, tc.EmissionOrdinal, tc.ID, tc.Function.Name, tc.Function.Arguments, model)
	}
	if err != nil {
		return fmt.Errorf("record tool start: %w", err)
	}
	if t.isStateChanging(tc) {
		t.stateChangingCalls = append(t.stateChangingCalls, RecordedActionRef{
			Tool:            tc.Function.Name,
			Ordinal:         tc.EmissionOrdinal,
			TurnID:          t.turnID,
			Outcome:         "unknown",
			StartRecorded:   durable,
			RecordedDurable: false,
		})
	}
	return nil
}

func (t *turn) isStateChanging(tc llm.ToolCall) bool {
	return t.cfg.ReplaySafe != nil && !t.cfg.ReplaySafe(tc)
}

func obsOutcomeName(obs Observation) string {
	switch {
	case obs.Cancelled:
		return "cancelled"
	case obs.Refused:
		return "refused"
	case obs.Failed:
		return "failed"
	default:
		return "succeeded"
	}
}

func (t *turn) updateStateChangingDone(tc llm.ToolCall, outcome string, durable bool) {
	for i := len(t.stateChangingCalls) - 1; i >= 0; i-- {
		if t.stateChangingCalls[i].Ordinal == tc.EmissionOrdinal {
			t.stateChangingCalls[i].Outcome = outcome
			t.stateChangingCalls[i].RecordedDurable = durable
			return
		}
	}
	t.stateChangingCalls = append(t.stateChangingCalls, RecordedActionRef{
		Tool:            tc.Function.Name,
		Ordinal:         tc.EmissionOrdinal,
		TurnID:          t.turnID,
		Outcome:         outcome,
		RecordedDurable: durable,
	})
}

func (t *turn) recordToolDone(tc llm.ToolCall, obs Observation) error {
	if t.l.transcript != nil {
		durable := true
		var err error
		if tr, ok := t.l.transcript.(durableToolTranscript); ok {
			durable, err = tr.RecordToolDoneDurable(t.turnID, tc.EmissionOrdinal, tc.Function.Name, tc.Function.Arguments, obs)
		} else {
			err = t.l.transcript.RecordToolDone(t.turnID, tc.EmissionOrdinal, tc.Function.Name, tc.Function.Arguments, obs)
		}
		if err != nil {
			if t.isStateChanging(tc) {
				t.updateStateChangingDone(tc, "unknown", false)
			}
			return fmt.Errorf("record tool result: %w", err)
		}
		if durable {
			t.toolCallsRecorded++
		}
		if t.isStateChanging(tc) {
			if durable {
				t.updateStateChangingDone(tc, obsOutcomeName(obs), true)
			} else {
				t.updateStateChangingDone(tc, "unknown", false)
			}
		}
	}
	return nil
}

func shortTurn(id string) string {
	id = strings.TrimPrefix(id, "turn_")
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
