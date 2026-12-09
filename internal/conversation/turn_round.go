package conversation

import (
	"fmt"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func (t *turn) beginRound(i, silentSpent int) (budgetLine string, timeFence bool, err error) {

	if err := t.ctx.Err(); err != nil {
		return "", false, err
	}
	t.roundsUsed = i + 1

	ranFor := t.l.clock().Sub(t.started)
	byTime := t.cfg.TurnTime > 0 && ranFor >= t.cfg.TurnTime
	if i > 0 && (byTime || !t.cfg.TurnTokenBudget.Allows(t.turnUsage.TotalTokens+silentSpent)) {
		note := budgetPressureNote
		if byTime {
			note = timePressureNote
		}
		addBoundaryNote(&t.messages, &t.fit, note)
		if err := t.finalCall("LLM final call under budget pressure", "under budget pressure", false); err != nil {
			return "", false, err
		}

		spent := fmt.Sprint(t.turnUsage.TotalTokens + silentSpent)
		if !t.turnUsage.Complete() {
			spent = "about " + spent
		}
		if byTime {
			budgetLine = declare(timeFenceLine, t.cfg.TurnTime, spent, t.turnUsage.Calls)
			logsink.InfoCtx(t.ctx, "turn.budget", "TURN BUDGET: time fence at %s — ran %s, %s tokens over %d call(s)%s; turn ended with a bounded wrap-up",
				t.cfg.TurnTime, ranFor.Round(time.Second), spent, t.turnUsage.Calls, t.turnUsage.unreported())
		} else {
			budgetLine = declare("This turn's token budget (%s) is spent: %s tokens over %d calls. The answer above ends the turn; while its work session is still active, the work continues automatically in a fresh turn.",
				t.cfg.TurnTokenBudget, spent, t.turnUsage.Calls)
			logsink.InfoCtx(t.ctx, "turn.budget", "TURN BUDGET: fence at %s tokens — %s spent over %d call(s)%s; turn ended with a bounded wrap-up",
				t.cfg.TurnTokenBudget, spent, t.turnUsage.Calls, t.turnUsage.unreported())
		}
		t.spoken = append(t.spoken, t.finalText)
		t.notes = append(t.notes, budgetLine)
		return budgetLine, byTime, nil
	}
	return "", false, nil
}

func (t *turn) fitRound(i int) (string, error) {
	if i > 0 {
		t.refreshDefs()
	}
	err := fitRequest(&t.messages, &t.fit, t.systemBase, t.toolDefs, t.cfg.ContextBudgetTokens, t.l.transcript)
	if err != nil && t.leaveOutRefusedImages(err) {

		err = fitRequest(&t.messages, &t.fit, t.systemBase, t.toolDefs, t.cfg.ContextBudgetTokens, t.l.transcript)
	}
	if err != nil {
		if i == 0 {
			return "", err
		}

		addBoundaryNote(&t.messages, &t.fit, contextPressureNote)
		if err := t.finalCall("LLM final call under context pressure", "under context pressure", false); err != nil {
			return "", err
		}
		budgetLine := declare("The context filled during this turn after %d tool calls. The answer above was finished without further tool calls, and older turns were dropped from the request; while its work session is still active, the work continues automatically in a fresh turn.", t.toolCallsSoFar)
		t.spoken = append(t.spoken, t.finalText)
		t.notes = append(t.notes, budgetLine)
		return budgetLine, nil
	}
	return "", nil
}

type roundReply struct {
	choice          llm.Choice
	modelID         string
	estimatedTokens int
	markedTruncated bool
}

func (t *turn) askRound(i int, truncated bool) (roundReply, error) {
	if i == 0 && t.cfg.BeforeFirstCall != nil {
		if err := t.cfg.BeforeFirstCall(); err != nil {
			return roundReply{}, fmt.Errorf("before first provider call: %w", err)
		}
	}
	resp, err := t.ask(func() llm.ChatOptions {
		return llm.ChatOptions{Tools: t.toolDefs, ExactTools: t.scoped, ThinkingBudget: t.cfg.ThinkingBudget, PreviousResponseID: t.previousResponseID}
	})
	if err != nil {
		t.turnUsage.failed(err)
		return roundReply{}, fmt.Errorf("LLM call: %w", err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		if resp != nil {

			t.turnUsage.add(resp.Usage)
		} else {

			t.turnUsage.failed(err)
			return roundReply{}, fmt.Errorf("LLM response has no choices")
		}
		return roundReply{}, emptyReply("LLM response has no choices")
	}
	t.turnUsage.add(resp.Usage)
	t.keepReasoning(resp)
	t.previousResponseID = resp.ID

	t.drainedSteering = t.drainedSteering[:0]

	choice := t.numberEmissions(resp)
	reply := roundReply{choice: choice, modelID: resp.ModelID}
	if !resp.Usage.Reported {
		reply.estimatedTokens += estimateSilentCall(t.messages, t.toolDefs, choice.Message.Content)
	}
	reply.estimatedTokens += resp.Usage.UnknownAttempts * estimateSilentCall(t.messages, t.toolDefs, choice.Message.Content)
	t.finalText = choice.Message.Content
	t.modelID = resp.ModelID
	if t.finalText != "" {
		t.spoken = append(t.spoken, t.finalText)
	}

	logsink.InfoCtx(t.ctx, "llm.return", "LLM iteration %d: finish=%s, toolCalls=%d, contentLen=%d, model=%s, tokens=%s, %dms, id=%s",
		i, choice.FinishReason, len(choice.Message.ToolCalls), len(choice.Message.Content),
		resp.ModelID, reportedTotal(resp.Usage), resp.Duration.Milliseconds(), resp.CallID)

	if t.l.emit != nil {
		for _, tb := range choice.Message.Thinking {
			if strings.TrimSpace(tb.Text) != "" {
				t.l.emit.EmitToolEvent("thinking", "thinking", tb.Text)
			}
		}
	}

	if choice.FinishReason == "length" && !truncated {
		reply.markedTruncated = true
		t.notes = append(t.notes, outputCutNote)
	}
	return reply, nil
}

type replyDisposition int

const (
	replyHasTools replyDisposition = iota
	replyEndsTurn
	replyNeedsRetry
)

func (t *turn) classifyReply(choice llm.Choice, modelID string, degenNudged bool) (replyDisposition, error) {

	if note := unhandledStop(choice.FinishReason); note != "" {
		if err := t.refuseCalls(modelID, choice.Message.ToolCalls, ReasonToolStopRefused, "Not run: the provider ended this response with an unsupported or refused stop reason."); err != nil {
			return replyEndsTurn, err
		}
		t.notes = append(t.notes, note)
		return replyEndsTurn, nil
	}

	if degenerateEmission(choice.Message.Content) {
		if err := t.refuseCalls(modelID, choice.Message.ToolCalls, ReasonToolDegenerate, "Not run: degenerate repetition made this response's calls untrustworthy."); err != nil {
			return replyEndsTurn, err
		}
		if degenNudged {
			t.notes = append(t.notes, declare("Degenerate repetition was detected in the model's output twice this turn; the turn ends here rather than spending further."))
			logsink.WarnCtx(t.ctx, "turn.decision", "DEGENERATE OUTPUT: second detection (len %d) — turn ended", len(choice.Message.Content))
			return replyEndsTurn, nil
		}
		if len(choice.Message.ToolCalls) == 0 {
			logsink.WarnCtx(t.ctx, "turn.decision", "DEGENERATE OUTPUT: repetition detected in a final answer (len %d) — marked", len(choice.Message.Content))
			t.notes = append(t.notes, declare("Degenerate repetition was detected in this reply; treat its repeating tail as noise, not conclusions."))
			return replyEndsTurn, nil
		}
		logsink.WarnCtx(t.ctx, "turn.decision", "DEGENERATE OUTPUT: repetition detected in emission (len %d) — tool calls discarded, corrective note sent", len(choice.Message.Content))
		t.messages = append(t.messages, llm.Message{Role: "assistant", Content: choice.Message.Content})
		t.messages = append(t.messages, llm.Message{Role: "user",
			Content: "[loop note — your last output degenerated into repetition, and its tool calls were discarded unexecuted. Stop. State in ONE short sentence the single next tool call, then emit exactly that call — or give the final answer in plain prose.]"})
		return replyNeedsRetry, nil
	}

	if len(choice.Message.ToolCalls) == 0 {
		if strings.TrimSpace(t.finalText) == "" && choice.FinishReason != "length" {
			return replyEndsTurn, emptyReply("LLM response has no text or tool calls")
		}

		return replyEndsTurn, nil
	}
	return replyHasTools, nil
}

type batchOutcome struct {
	yielded             bool
	yieldAnswer         string
	exhaustedCallBudget bool
}

func (t *turn) executeRoundBatch(choice llm.Choice, modelID string) (batchOutcome, error) {

	t.messages = append(t.messages, choice.Message)

	var callBudgetSurplus []llm.ToolCall
	if !t.cfg.MaxToolCalls.Unlimited && t.toolCallsSoFar+len(choice.Message.ToolCalls) > t.cfg.MaxToolCalls.N {
		allowed := t.cfg.MaxToolCalls.N - t.toolCallsSoFar
		if allowed < 0 {
			allowed = 0
		}
		callBudgetSurplus = append(callBudgetSurplus, choice.Message.ToolCalls[allowed:]...)
		choice.Message.ToolCalls = choice.Message.ToolCalls[:allowed]
		logsink.InfoCtx(t.ctx, "turn.budget", "CALL BUDGET: %d of %d calls spent — %d call(s) in this batch not executed",
			t.toolCallsSoFar+allowed, t.cfg.MaxToolCalls.N, len(callBudgetSurplus))
	}

	yielded, yieldAnswer, err := t.executeCalls(modelID, choice.Message.ToolCalls)
	if err != nil {
		return batchOutcome{}, err
	}

	batch := batchOutcome{yielded: yielded, yieldAnswer: yieldAnswer}

	if len(callBudgetSurplus) > 0 && t.cfg.WrapUpAtCallLimit {
		for _, tc := range callBudgetSurplus {
			t.messages = append(t.messages, llm.FormatToolResult(tc.ID, fmt.Sprintf(callLimitResult, t.cfg.MaxToolCalls.N)))
		}
		batch.exhaustedCallBudget = true
		if err := t.finalCall("LLM final call at the call limit", "at the call limit", true); err != nil {
			return batchOutcome{}, err
		}
		t.spoken = append(t.spoken, t.finalText)
		t.notes = append(t.notes, declare(callLimitLine, t.cfg.MaxToolCalls.N))
		return batch, nil
	}
	if len(callBudgetSurplus) > 0 {
		if err := t.refuseCalls(modelID, callBudgetSurplus, ReasonToolCallBudget, "not executed: child call budget exhausted"); err != nil {
			return batchOutcome{}, err
		}
		for _, tc := range callBudgetSurplus {
			t.messages = append(t.messages, llm.FormatToolResult(tc.ID,
				"not executed: child call budget exhausted"))
		}
		batch.exhaustedCallBudget = true
		t.notes = append(t.notes, declare(
			"This run reached its budget of %d tool calls with work unfinished; %d call(s) in the final batch were not executed.",
			t.cfg.MaxToolCalls.N, len(callBudgetSurplus)))
		return batch, nil
	}
	return batch, nil
}

func (t *turn) armAndWarn(i, softCapFinal int, checkpointByRounds, checkpointDeclared bool) (int, bool, bool) {

	if softCapFinal < 0 && t.cfg.PredictedThisTurn != nil && len(t.messages) > 0 {
		limit, grace := t.cfg.Checkpoint.Calls, t.cfg.Checkpoint.GraceRounds
		declared, declarationOrdinal := 0, 0
		spent := t.toolCallsSoFar
		if p, ordinal := t.cfg.PredictedThisTurn(); p > 0 && ordinal >= 0 && ordinal <= t.ordinal {
			declared, declarationOrdinal = p, ordinal
			limit = limits.Of(t.cfg.Checkpoint.declaredLimit(p))

			spent = t.ordinal - ordinal
		}

		roundsLeft := t.cfg.MaxIterations.N - 1 - i
		fits := t.cfg.MaxIterations.Unlimited || grace < roundsLeft
		byRounds := !t.cfg.MaxIterations.Unlimited && !limit.Unlimited && grace+1 == roundsLeft
		if fits && (!limit.Allows(spent) || byRounds) {
			softCapFinal = i + grace
			note, armed := checkpointNote(declared, spent, grace), "calls"
			if limit.Allows(spent) {
				checkpointByRounds = true
				note, armed = roundCheckpointNote(i+1, t.cfg.MaxIterations.N, grace), "rounds"
			} else {
				checkpointDeclared = declared > 0
			}
			t.messages[len(t.messages)-1].Content += note
			logsink.InfoCtx(t.ctx, "nudge.decision", "NUDGE checkpoint sent: round %d, %d calls spent in budget window (declared %d at ordinal %d, limit %s, armed by %s) — the turn ends at its checkpoint after %d more rounds, and its caller decides what follows",
				i+1, spent, declared, declarationOrdinal, limit, armed, grace)
		}
	}

	end := t.cfg.MaxIterations.N - 1
	if softCapFinal >= 0 && softCapFinal < end {
		end = softCapFinal
	}
	if remaining := end - i; !t.cfg.MaxIterations.Unlimited && remaining > 0 && remaining <= toolBudgetWarnAt && len(t.messages) > 0 {
		t.messages[len(t.messages)-1].Content += toolBudgetNote(remaining)

		logsink.InfoCtx(t.ctx, "turn.budget", "Tool budget warning sent: %d round(s) remain of %d", remaining, t.cfg.MaxIterations.N)
	}
	return softCapFinal, checkpointByRounds, checkpointDeclared
}

func (t *turn) appendRoundBoundary(i, softCapFinal int, yielded bool) {

	var boundary []string

	shown := t.roundImages
	t.roundImages = nil
	if len(shown) > 0 {

		boundary = append(boundary, declare("sent here: the %d picture(s) this round's results describe, in the order read", len(shown)))
		logsink.InfoCtx(t.ctx, "turn.decision", "%d picture(s) the identity read this round ride the round's boundary message", len(shown))
	}
	if st := t.l.steering(); st != nil {
		if said := st.DrainSteering(); len(said) > 0 {
			for _, s := range said {
				t.drainedSteering = append(t.drainedSteering, s.Words)
			}
			boundary = append(boundary, steeringNote(said))
		}
	}
	if t.cfg.MaxIterations.Last(i) {
		boundary = append(boundary, roundLimitAsk)
	} else if yielded {
		boundary = append(boundary, "You yielded this turn. Reply with one line of status — your gate is free, and a delivery or message wakes you next.")
	} else if i == softCapFinal {
		boundary = append(boundary, "Budget checkpoint: reply now with a brief status of where this leg ended. While the work session is still active, the work continues automatically in a fresh turn.")
	}
	if len(boundary) > 0 {
		t.messages = append(t.messages, llm.Message{Role: "user", Content: strings.Join(boundary, "\n\n"), Images: shown})
	}
}

type roundEnding struct {
	budgetLine               string
	continuedAtCap           bool
	continuedAtUndeclaredCap bool
	continuedAtRounds        bool
	exhaustedBudget          bool
}

func (t *turn) finishRoundIfDue(i, softCapFinal int, checkpointByRounds, checkpointDeclared bool, batch batchOutcome, checkpointLine func() string) (roundEnding, error) {
	var end roundEnding
	if t.cfg.MaxIterations.Last(i) || i == softCapFinal || batch.yielded {

		if !batch.yielded && i == softCapFinal && !t.cfg.MaxIterations.Last(i) {
			end.continuedAtCap = !checkpointByRounds
			end.continuedAtUndeclaredCap = !checkpointByRounds && !checkpointDeclared
			end.continuedAtRounds = checkpointByRounds
		}

		if err := t.finalCall("LLM final call", "at the round limit", true); err != nil {
			return roundEnding{}, err
		}

		capLine := declare("This turn reached its limit of %d rounds and was finished without further tools; while its work session is still active, the work continues automatically in a fresh turn.", t.cfg.MaxIterations.N)
		end.budgetLine = capLine

		end.exhaustedBudget = !batch.yielded && !end.continuedAtCap && !end.continuedAtRounds
		if batch.yielded {
			capLine = declare("Turn yielded after %d tool calls — the gate is free; a delivery or message wakes the next turn.", t.toolCallsSoFar)
		} else if end.continuedAtCap || end.continuedAtRounds {
			capLine = checkpointLine()
			end.budgetLine = capLine
		}
		if batch.yielded && batch.yieldAnswer != "" {

			t.spoken = append(t.spoken, t.finalText, "Best current answer: "+batch.yieldAnswer)
		} else {
			t.spoken = append(t.spoken, t.finalText)
		}
		t.notes = append(t.notes, capLine)
	}
	return end, nil
}
