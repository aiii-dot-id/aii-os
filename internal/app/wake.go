package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func (a *App) wake(ctx context.Context, role, fact string) (string, error) {
	reply, err := a.wakeReply(ctx, role, fact)
	a.settleVoice(ctx, reply)
	return reply, err
}

func (a *App) wakeReply(ctx context.Context, role, fact string) (string, error) {
	if role == string(interaction.Operator) {

		return a.operatorTurn(ctx, fact)
	}
	return a.wakeInner(ctx, role, fact)
}

type turnError struct {
	recorded bool
	replied  bool
	started  bool
	cutShort bool
	err      error
}

func (e *turnError) Error() string { return e.err.Error() }
func (e *turnError) Unwrap() error { return e.err }

func unrecorded(err error) error { return &turnError{err: err} }

func turnStarted(ctx context.Context, r conversation.Result) bool {
	return r.ToolCallsUsed > 0 || r.Spoken != "" || len(r.Notes) > 0 || (r.Usage.Calls > 0 && ctx.Err() != nil)
}

func (a *App) operatorTurn(ctx context.Context, msg string) (string, error) {
	if a.conv == nil || a.composer == nil || a.engine == nil {
		return "", unrecorded(fmt.Errorf("the identity is not live"))
	}
	a.resetAsk()
	ctx, cancel := a.beginCancellableTurn(ctx)
	defer cancel()
	defer a.withToolEmit(a.pageToolEmit())()
	ctx = withTurnSource(ctx, turnSourceOperator)
	if err := a.recordOperatorMessage(ctx, msg); err != nil {
		return "", err
	}
	return a.runTurnLockedInner(ctx, msg)
}

func (a *App) wakeInner(ctx context.Context, role, fact string) (string, error) {

	if a.conv == nil || a.composer == nil || a.engine == nil {
		return "", unrecorded(fmt.Errorf("the identity is not live"))
	}
	ctx, cancel := a.beginCancellableTurn(ctx)
	defer cancel()

	ref, err := a.recordConversationRef(ctx, role, fact)
	if err != nil {
		return "", unrecorded(fmt.Errorf("record the fact: %w", err))
	}

	a.tagSpokenTurn(ref.Sequence, fact)

	result, err := a.think(ctx, llm.Message{Role: "user", Content: fact}, true)
	if err != nil {

		return "", &turnError{recorded: true, started: turnStarted(ctx, result), cutShort: turnStarted(ctx, result) && result.Spoken == "", err: err}
	}
	spoken := result.Spoken
	if spoken == "" {
		spoken = result.FinalText
	}
	if strings.TrimSpace(spoken) == "" {

		a.recordLoopNotes(ctx, "", result.Notes)
		return "", nil
	}

	return a.answer(ctx, spoken, result)
}

func (a *App) think(ctx context.Context, current llm.Message, appendCurrent bool) (conversation.Result, error) {

	onList, done := a.failoverTurn(ctx)
	defer done()
	workState, err := a.buildWorkState(ctx)
	if err != nil {
		return conversation.Result{}, fmt.Errorf("working state: %w", err)
	}

	firing, _ := ctx.Value(timerRecordKey{}).(string)
	facts, err := a.buildTurnFacts(ctx, true, firing)
	if err != nil {
		return conversation.Result{}, fmt.Errorf("turn facts: %w", err)
	}

	imageProvider, imageModel := "", ""
	if onList != nil {
		imageProvider, imageModel = onList.entry.Name, onList.model
	}
	ctx = withTurnImages(ctx, imageProvider, imageModel)
	conv, omitted, err := a.buildHistory(ctx)
	if err != nil {
		return conversation.Result{}, fmt.Errorf("history: %w", err)
	}
	history := conv
	if n := len(conv); appendCurrent && (n == 0 || conv[n-1].Role != "user" || conv[n-1].Content != current.Content) {
		history = append(conv, current)
	}

	if n := len(history); n > 0 && history[n-1].Role == "user" && history[n-1].Content != current.Content && strings.HasPrefix(history[n-1].Content, current.Content) {
		current = history[n-1]
	}

	safe := a.readSafe()
	reserve, err := a.promptReserveForIn(ctx, safe.holds, current, omitted+len(history)-1)
	if err != nil {
		return conversation.Result{}, fmt.Errorf("request estimate: %w", err)
	}
	contextSections := a.pluginContext(ctx, current.Content)
	p, err := a.composeTurn(safe, workState, facts, reserve, contextSections)
	if err != nil {
		return conversation.Result{}, fmt.Errorf("compose: %w", err)
	}
	defer a.tellTurnSafe(&safe.holds)()

	recordPluginContextComposition(ctx, p, contextSections)

	a.carriedEvents = a.eventsCarriedBy(p.Turn)
	if name := a.activeProviderName(); name != "" {
		dashboard.TurnProvider(ctx, name)
	}
	result, err := a.conv.RunTurn(ctx, a.gatedSystem(p), history, omitted, p.Turn)

	a.settlePictures(ctx, result, err)
	if err != nil {

		cause := conversation.FailureCause(err)
		moved, moving := a.failoverAfter(ctx, err, onList)
		if moving && moved == conversation.ProviderUnreached && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			cause = moved
		}
		kept := a.recordInterruptedTurnContext(ctx, result, cause)
		if !moving {
			a.resumeTimedOutTurn(ctx, err, kept)
		}
		return result, err
	}
	a.failoverServed(onList)
	a.recordTurnCost(ctx, result)
	if result.Usage.Calls > 0 {
		a.recordTurnEventDelivery(ctx, p.Turn)
		if firing != "" {
			if err := a.store.RecordTurnEvents(ctx, []store.TurnEvent{{Timer: &store.OutboxMessage{ID: firing}, Text: current.Content}}, interaction.TurnID(ctx)); err != nil {
				logsink.Warn("prompt.error", "timer input acknowledgment failed; its notice remains pending: %v", err)
			}
		}
	}

	a.markComposedHarvests(p.Turn)
	a.noteYield(result.Yielded)

	result.Notes = a.noteTurnShape(capReasonOf(result), interaction.TurnID(ctx), result.Yielded).closing(result)
	return result, nil
}
