package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (h *subagentHandler) legGoalMessage(ctx context.Context, p identity.SubagentRequest, target runTarget, leg int, maxLegs limits.Ceiling, wallSeconds int) llm.Message {
	h.a.emitToolEvent("subagent", "spawn", fmt.Sprintf("depth %d: %s", p.Depth, p.Goal))

	goalText := buildSubagentGoal(p.Depth, p.Goal, target.limits.Value(subRoundsSetting), target.limits.Value(subCallsSetting), maxLegs, wallSeconds)
	goalText += "\n\n" + sessionNotesLine(p.SessionID)
	if leg > 1 {
		ws, werr := h.a.store.WorkSessionByID(p.SessionID)
		if werr != nil {
			logsink.WarnCtx(ctx, "subagent.error", "%s: leg %d could not read its session: %v", p.SessionID, leg, werr)
		}
		goalText += "\n\n" + continuationPreface(leg, maxLegs, ws)
	}
	goalMsg := llm.Message{Role: "user", Content: goalText}

	h.a.emitPluginEvent(pluginhost.TopicSubagentSpawned, map[string]any{"session": p.SessionID, "role": p.Role, "model": target.modelID, "depth": p.Depth, "leg": leg})
	return goalMsg
}

func (h *subagentHandler) newLegLoop(p identity.SubagentRequest, target runTarget, cfg Config, safe safeReading, thinking int, predictedNow func() (remaining, ordinal int), beforeFirstCall func() error) *conversation.Loop {
	return conversation.New(target.client, appToolExecutor{h.a}, requestToolDefiner{a: h.a, safe: safe.holds},
		appTranscript{st: h.a.store, actor: p.SessionID, safe: h.a.safeTools}, appEmitter{a: h.a, actor: p.SessionID}, conversation.Config{

			MaxIterations: target.limits.Value(subRoundsSetting),

			MaxToolCalls: target.limits.Value(subCallsSetting),

			TurnTokenBudget: target.limits.Value(turnTokenBudgetSetting),

			TurnTime:           target.limits.turnTime,
			ToolSchemaRefusals: toolSchemaRefusalsSetting.n(cfg),
			WallFact:           h.a.wallFact,
			Checkpoint:         target.limits.cfg.Agency.checkpoint(),

			MaxToolResultChars:    target.limits.N(toolResultCharsSetting),
			ContextBudgetTokens:   target.budget,
			ContextBudgetFallback: target.budgetGuess,
			ThinkingBudget:        thinking,
			PredictedThisTurn:     predictedNow,

			ReplaySafe: replaySafeHook(h.a.toolReg),

			ImagesRefused:   h.a.imagesRefused,
			BeforeFirstCall: beforeFirstCall,
		})
}

func (h *subagentHandler) finishLeg(ctx context.Context, p identity.SubagentRequest, target runTarget, leg int, maxLegs limits.Ceiling, legsOn bool, wallSeconds int, runWall time.Duration, result conversation.Result, err error) error {
	accCalls := p.AccCalls + result.ToolCallsUsed
	accTokens := p.AccTokens + result.Usage.TotalTokens
	accWall := p.AccWallMs + runWall.Milliseconds()
	p.AccEmissions = accumulateEmissions(p.AccEmissions, leg, result)

	if delivered, ok := h.deliveredResult(p.SessionID); ok {
		logsink.InfoCtx(ctx, "subagent.end", "%s: leg %d delivered by the child itself after %d calls — chain closed", p.SessionID, leg, result.ToolCallsUsed)
		if err != nil {
			logsink.WarnCtx(ctx, "subagent.error", "%s: run ended in error after its own delivery (the delivered result stands): %v", p.SessionID, err)
		}
		h.closeChild(p, leg, accCalls, accTokens, accWall, modelIDOf(result, target), err, delivered, fmt.Sprintf("delivered by the child (leg %d)", leg))
		return nil
	}

	unfinished := result.ExhaustedBudget || result.ExhaustedCallBudget || capReasonOf(result) != noCap
	bounded := err == nil && unfinished
	if bounded && legsOn && maxLegs.Allows(leg) {
		if merr := h.a.store.InsertSubagentMetric(store.SubagentMetric{
			SessionID: p.SessionID, TsMs: time.Now().UTC().UnixMilli(),
			Calls: accCalls, Tokens: accTokens, WallMs: accWall, Failed: false,
			Role: p.Role, Model: modelIDOf(result, target), Legs: leg,
			Emissions: p.AccEmissions,
		}); merr != nil {
			logsink.WarnCtx(ctx, "subagent.error", "%s: leg %d metric not recorded: %v", p.SessionID, leg, merr)
		}
		next := p
		next.Leg, next.AccCalls, next.AccTokens, next.AccWallMs = leg+1, accCalls, accTokens, accWall
		next.WallSeconds = wallSeconds
		payload, perr := json.Marshal(next)
		if perr != nil {
			logsink.WarnCtx(ctx, "subagent.error", "%s: leg %d could not encode its continuation: %v — delivering unfinished", p.SessionID, leg, perr)
		} else if _, qerr := h.a.store.EnqueueWork(&store.WorkItem{
			Kind: identity.SubagentWorkKind, Payload: string(payload),
			DedupKey: fmt.Sprintf("%s#%d", p.SessionID, leg+1), Source: "identity",
			LeaseMs: int64(wallSeconds+60) * 1000,
		}); qerr != nil {
			logsink.WarnCtx(ctx, "subagent.error", "%s: leg %d could not enqueue leg %d: %v — delivering unfinished", p.SessionID, leg, leg+1, qerr)
		} else {
			ended := legEnding(result)
			logsink.InfoCtx(ctx, "subagent.end", "%s: leg %d of %s ended %s after %d calls — leg %d enqueued", p.SessionID, leg, maxLegs, ended, result.ToolCallsUsed, leg+1)
			h.a.emitToolEvent("subagent", "continue", fmt.Sprintf("%s: leg %d → %d (%s)", p.SessionID, leg, leg+1, ended))
			if h.a.dashboard != nil {
				h.a.dashboard.BroadcastWork()
			}
			if h.a.queueWake != nil {
				h.a.queueWake()
			}
			return nil
		}
	}

	body := result.Said()
	if body == "" {
		body = "(completed with no spoken outcome)"
	}
	outcome := ""
	switch {
	case err != nil:

		outcome = "unserved: FAILED: " + err.Error()
	case result.ExhaustedBudget:
		outcome = "partial: UNFINISHED — the sub-agent reached its round ceiling before it was done. What follows is real but partial; decide whether to spawn a continuation.\n\n" + body
	case result.ExhaustedCallBudget:
		outcome = "partial: UNFINISHED — the sub-agent reached its tool-call budget before it was done; calls in its final batch were not executed. What follows is real but partial; decide whether to spawn a continuation.\n\n" + body
	case capReasonOf(result) != noCap:

		why := fmt.Sprintf("this was leg %d of %s, the last", leg, maxLegs)
		if !legsOn {
			why = "sub-agent continuation is off"
		} else if maxLegs.Allows(leg) {
			why = "its next leg could not be enqueued"
		}
		outcome = "partial: UNFINISHED — the sub-agent stopped " + capReasonOf(result).how() + " before it was done, and nothing continues it: " + why + ". What follows is real but partial; decide whether to spawn a continuation.\n\n" + body
	case result.Spoken == "":
		outcome = "unserved: " + body
	case identity.HasOutcomeVerdict(result.Spoken):
		outcome = body
	default:
		outcome = "partial: ended without a stated verdict; its final message follows.\n\n" + body
	}
	modelID := modelIDOf(result, target)
	tokens := fmt.Sprintf("%d", accTokens)
	if !result.Usage.Complete() {
		tokens = ">=" + tokens
	}

	header := subagentOutcomeHeader(p.Role, modelID, target.cause,
		result.RoundsUsed, target.limits.Value(subRoundsSetting),
		result.ToolCallsUsed, target.limits.Value(subCallsSetting),
		result.Usage.Calls, tokens, unfinished)
	if leg > 1 {

		header = strings.TrimSuffix(header, "]") + fmt.Sprintf(" legs=%d/%s]", leg, maxLegs)
		if bounded && (result.ExhaustedBudget || result.ExhaustedCallBudget) {
			outcome += fmt.Sprintf("\nThis was leg %d of %s; the chain is exhausted.", leg, maxLegs)
		}
	}

	if i := strings.IndexByte(outcome, '\n'); i >= 0 {
		outcome = outcome[:i] + "\n" + header + outcome[i:]
	} else {
		outcome = outcome + "\n" + header
	}
	if err != nil || unfinished {
		h.a.markFleetSpent()
	}

	if deliveryErr := h.a.store.DeliverWorkSession(context.WithoutCancel(ctx), p.SessionID, outcome, store.EvidenceWorkerReportOnly, ""); deliveryErr != nil {

		logsink.ErrorCtx(ctx, "subagent.error", "%s: outcome could not be delivered (run err: %v): %v — item completed to prevent trajectory replay", p.SessionID, err, deliveryErr)
		return nil
	}
	if err != nil {
		logsink.WarnCtx(ctx, "subagent.error", "%s: run failed after execution began (delivered as FAILED, not retried): %v", p.SessionID, err)
	}
	h.closeChild(p, leg, accCalls, accTokens, accWall, modelID, err, outcome, compactText(outcome, 120))
	return nil
}
