package conversation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/untrusted"
)

func (t *turn) refuseCalls(model string, calls []llm.ToolCall, reason, text string) error {
	for _, tc := range calls {
		if err := t.recordToolStart(model, tc); err != nil {
			return err
		}
		if err := t.recordToolDone(tc, Observation{Text: text, Failed: true, Refused: true, ReasonCode: reason}); err != nil {
			return err
		}
	}
	return nil
}

func (t *turn) execute(ctx context.Context, tc llm.ToolCall, window int) Observation {
	name := tc.Function.Name
	if t.refusedDefs[name] {
		return Observation{Text: "Error: " + toolNotOffered(name), Failed: true, Refused: true, ReasonCode: ReasonToolDefinitionRefused}
	}

	if t.scoped && !t.offered[name] {

		said := "Error: " + toolOutsideRequest()
		return Observation{Text: said + "\n" + untrusted.Quote(name), HostNote: said, Foreign: "tool name your call gave, quoted", Failed: true, Refused: true, ReasonCode: ReasonToolOutsideRequest}
	}

	return t.l.tools.Execute(limits.WithToolResultChars(ctx, window), tc)
}

func withoutRefused(defs []llm.ToolDefinition, refused map[string]bool) []llm.ToolDefinition {
	if !slices.ContainsFunc(defs, func(d llm.ToolDefinition) bool { return refused[d.Function.Name] }) {
		return defs
	}
	kept := make([]llm.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		if !refused[d.Function.Name] {
			kept = append(kept, d)
		}
	}
	return kept
}

func (t *turn) executeCalls(model string, calls []llm.ToolCall) (yielded bool, yieldAnswer string, err error) {
	t.toolCallsSoFar += len(calls)

	told := make([]int, len(calls))

	preObs := map[int]Observation{}
	preStarted := map[int]bool{}
	if ps, ok := t.l.tools.(ParallelSafeExecutor); ok && len(calls) >= 2 {

		allSafe := true
		for _, tc := range calls {
			if !ps.ParallelSafe(tc) {
				allSafe = false
				break
			}
		}
		if allSafe {

			for idx, tc := range calls {
				logsink.InfoCtx(t.ctx, "tool.start", "Tool call: %s(%s)", tc.Function.Name, logPreview(tc.Function.Arguments))
				if t.l.emit != nil {
					t.l.emit.EmitToolEvent("tool_call", tc.Function.Name, tc.Function.Arguments)
				}
				if err := t.recordToolStart(model, tc); err != nil {
					return false, "", err
				}
				preStarted[idx] = true
			}
			sem := make(chan struct{}, 4)
			var mu sync.Mutex
			var wg sync.WaitGroup
			for idx := range calls {
				told[idx] = t.resultWindowFor(idx + 1)
			}
			for idx := range calls {
				idx := idx
				tc := calls[idx]
				window := told[idx]
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-sem }()

					o := notRun()
					if t.ctx.Err() == nil {
						o = t.execute(llm.WithModelID(t.ctx, model), tc, window)
					}
					mu.Lock()
					preObs[idx] = o
					if o.EndTurn {
						yielded = true
						if o.EndTurnAnswer != "" {
							yieldAnswer = o.EndTurnAnswer
						}
					}
					mu.Unlock()
				}()
			}
			wg.Wait()
			logsink.InfoCtx(t.ctx, "tool.start", "Parallel batch: %d read-only call(s) executed concurrently", len(calls))
		}
	}

	for tcIdx, tc := range calls {

		if !preStarted[tcIdx] {
			logsink.InfoCtx(t.ctx, "tool.start", "Tool call: %s(%s)", tc.Function.Name, logPreview(tc.Function.Arguments))
			if t.l.emit != nil {
				t.l.emit.EmitToolEvent("tool_call", tc.Function.Name, tc.Function.Arguments)
			}
		}
		if t.l.tools == nil {
			if err := t.refuseCalls(model, calls[tcIdx:], ReasonToolNoExecutor, "Not run: no tool executor is available."); err != nil {
				return false, "", err
			}
			return false, "", fmt.Errorf("tool %q requested but no executor is available", tc.Function.Name)
		}
		obs, pre := preObs[tcIdx]
		if !preStarted[tcIdx] {
			if err := t.recordToolStart(model, tc); err != nil {
				return false, "", err
			}
		}
		if !pre {
			if t.ctx.Err() != nil {

				obs = notRun()
			} else {

				told[tcIdx] = t.resultWindowFor(1)
				obs = t.execute(llm.WithModelID(t.ctx, model), tc, told[tcIdx])
			}
		}
		if obs.EndTurn {
			yielded = true
			if obs.EndTurnAnswer != "" {
				yieldAnswer = obs.EndTurnAnswer
			}
		}
		result := obs.Text
		if obs.Image != nil {
			t.roundImages = append(t.roundImages, *obs.Image)
		}

		heard := isHeardRecall(tc.Function.Name, tc.Function.Arguments)
		if err := t.recordToolDone(tc, obs); err != nil {
			return false, "", err
		}
		logsink.InfoCtx(t.ctx, "tool.end", "Tool result: %s", logPreview(result))

		retained := 0
		if t.l.transcript != nil {
			retained = t.l.transcript.TranscriptResultExcerptLimit()
		}
		if heard && retained > 0 {
			retained = retainedWhole
		}

		if obs.Refused {
			t.callsRefused++
		}
		if obs.Failed || obs.Refused || obs.Cancelled {
			t.callsFailed++
		} else {
			t.callsOK++
		}
		t.doneOrdinals = append(t.doneOrdinals, tc.EmissionOrdinal)

		status := t.statusLine()
		t.lastStatus = status
		window, scope := t.cfg.MaxToolResultChars, ""
		window = max(0, window-max(utf8.RuneCountInString(status)+1, t.cfg.MaxToolResultChars-told[tcIdx]))

		if obs.HostNote != "" {
			window = max(0, window-utf8.RuneCountInString(obs.HostNote)-1)
		}
		if heard && utf8.RuneCountInString(result) > window {

			if scope = heardScope(result); scope != "" {
				window = max(window-utf8.RuneCountInString(scope)-1, 0)
			}
		}
		modelResult := shownResult(obs, heard, result, window, retained)
		if heard {

			modelResult = untrusted.Wrap("heard context", modelResult)
			if scope != "" {
				modelResult = scope + "\n" + modelResult
			}
		}
		if obs.HostNote != "" {
			modelResult = obs.HostNote + "\n" + modelResult
		}
		modelResult += "\n" + status
		t.messages = append(t.messages, llm.FormatToolResult(tc.ID, modelResult))
	}
	return yielded, yieldAnswer, nil
}

func (t *turn) resultWindowFor(k int) int {
	done := t.callsOK + t.callsFailed

	reserve := utf8.RuneCountInString(t.statusLineFor(done+k, t.callsOK+k, t.callsFailed+k, t.callsRefused+k))
	return max(0, t.cfg.MaxToolResultChars-reserve-1-4)
}

func (t *turn) statusLine() string {
	return t.statusLineFor(t.callsOK+t.callsFailed, t.callsOK, t.callsFailed, t.callsRefused)
}

func (t *turn) statusLineFor(done, ok, failed, refused int) string {
	calls := fmt.Sprintf("calls %d: %d ok, %d failed", done, ok, failed)

	if refused > 0 {
		calls += fmt.Sprintf(", %d refused before running", refused)
	}
	parts := []string{calls}
	declared := "undeclared"
	if t.cfg.PredictedThisTurn != nil {
		if p, ordinal := t.cfg.PredictedThisTurn(); p > 0 && ordinal >= 0 && ordinal <= t.ordinal {

			spent := 0
			for _, o := range t.doneOrdinals {
				if o > ordinal {
					spent++
				}
			}
			declared = fmt.Sprintf("declared %d, %d spent since, %d remain", p, spent, max(p-spent, 0))
		}
	}
	parts = append(parts, declared)
	tokens := fmt.Sprintf("tokens %d", t.turnUsage.TotalTokens)
	if !t.cfg.TurnTokenBudget.IsZero() && !t.cfg.TurnTokenBudget.Unlimited {
		tokens += fmt.Sprintf(" of %d", t.cfg.TurnTokenBudget.N)
	}
	parts = append(parts, tokens)
	ran := t.l.clock().Sub(t.started).Round(time.Second)
	clock := ran.String()
	if t.cfg.TurnTime > 0 {
		clock += " of " + t.cfg.TurnTime.Round(time.Second).String()
	}
	parts = append(parts, clock)
	line := "[status · " + strings.Join(parts, " · ") + "]"
	if t.cfg.ReflectEvery != nil {
		if n := t.cfg.ReflectEvery(t.ctx); n > 0 && done > 0 && done%n == 0 {
			line += fmt.Sprintf("\nReflect (METHOD.md, step 3): one line on the pattern of the last %d steps, before the next call.", n)
		}
	}
	return line
}

func (t *turn) finalCall(failed, circumstance string, afterTools bool) error {

	t.closing = true
	finalTools, err := fitFinalRequest(&t.messages, &t.fit, t.systemBase, t.toolDefs, t.cfg.ContextBudgetTokens, t.l.transcript, t.offerFor)
	if err != nil && t.leaveOutRefusedImages(err) {
		finalTools, err = fitFinalRequest(&t.messages, &t.fit, t.systemBase, t.toolDefs, t.cfg.ContextBudgetTokens, t.l.transcript, t.offerFor)
	}
	if err != nil {
		return err
	}
	if afterTools {
		if err := t.ctx.Err(); err != nil {
			return err
		}
	}

	resp, err := t.ask(func() llm.ChatOptions {
		finalTools = withoutRefused(finalTools, t.refusedDefs)
		return llm.ChatOptions{Tools: finalTools, ExactTools: t.scoped, DisableTools: true, ThinkingBudget: t.cfg.ThinkingBudget, PreviousResponseID: t.previousResponseID}
	})
	if err != nil {
		t.turnUsage.failed(err)
		return fmt.Errorf("%s: %w", failed, err)
	}
	if resp != nil {
		t.turnUsage.add(resp.Usage)
		t.keepReasoning(resp)
		if len(resp.Choices) > 0 {
			choice := t.numberEmissions(resp)
			t.modelID = resp.ModelID
			if err := t.refuseCalls(resp.ModelID, choice.Message.ToolCalls, ReasonToolDisabled, "Not run: tools were disabled for this closing response."); err != nil {
				return err
			}
		}
	}

	var notes []string
	t.finalText, notes, t.modelID, err = finalResponse(resp, circumstance)
	t.notes = append(t.notes, notes...)
	return err
}

func finalResponse(response *llm.Response, circumstance string) (string, []string, string, error) {
	if response == nil {
		return "", nil, "", fmt.Errorf("LLM final response %s has no text", circumstance)
	}
	if len(response.Choices) == 0 {
		return "", nil, "", emptyReply(fmt.Sprintf("LLM final response %s has no text", circumstance))
	}
	choice := response.Choices[0]

	if len(choice.Message.ToolCalls) > 0 {
		return "", nil, response.ModelID, fmt.Errorf("LLM final response %s requested tools that were disabled", circumstance)
	}
	if strings.TrimSpace(choice.Message.Content) == "" {
		return "", nil, "", emptyReply(fmt.Sprintf("LLM final response %s has no text", circumstance))
	}
	var notes []string
	if choice.FinishReason == "length" {
		notes = append(notes, outputCutNote)
	}
	if note := unhandledStop(choice.FinishReason); note != "" {
		notes = append(notes, note)
	}
	return choice.Message.Content, notes, response.ModelID, nil
}

func notRun() Observation {
	return Observation{Text: "Not run: the turn ended before this call began.", Failed: true, Cancelled: true}
}

func shownResult(obs Observation, heard bool, result string, window, retained int) string {
	trailer := ""
	if obs.Foreign != "" && !heard {
		if obs.HostNote != "" {
			result = strings.TrimPrefix(result, obs.HostNote+"\n")
			if obs.Refused {
				return wholeLines(obs.Foreign, result, window)
			}
		}
		if strings.HasSuffix(result, obs.Trailer) {
			result, trailer = result[:len(result)-len(obs.Trailer)], obs.Trailer
		}
		window = max(0, window-utf8.RuneCountInString(trailer))
		if result != "" {
			result = untrusted.Wrap(shownForeignSource(obs.Foreign, window), result)
		} else {
			trailer = strings.TrimPrefix(trailer, "\n")
		}
	}
	return truncateToolResult(result, window, retained) + trailer
}

func wholeLines(source, text string, window int) string {
	lines := strings.Split(text, "\n")
	for n := len(lines); n > 0; n-- {
		shown := untrusted.Wrap(source, strings.Join(lines[:n], "\n"))
		if left := len(lines) - n; left > 0 {
			shown += fmt.Sprintf("\n[%d more line(s) of this did not fit in this result]", left)
		}
		if utf8.RuneCountInString(shown) <= window {
			return shown
		}
	}
	return fmt.Sprintf("[the %s did not fit in this result]", source)
}

func shownForeignSource(source string, window int) string {
	prefix := ""
	for _, p := range []string{"file ", "grep under ", "listing of "} {
		if strings.HasPrefix(source, p) {
			prefix = p
			break
		}
	}
	if prefix == "" {
		return source
	}
	shortened := prefix + "…"
	const frame = len(untrusted.Open) + len(untrusted.Close) + len(" source: ") + 2

	limit := max(utf8.RuneCountInString(shortened), (window-frame)/2)
	source = untrusted.OneLine(untrusted.Scrub(source))
	if utf8.RuneCountInString(source) <= limit {
		return source
	}
	suffix := []rune(source)
	return shortened + string(suffix[len(suffix)-(limit-utf8.RuneCountInString(shortened)):])
}
