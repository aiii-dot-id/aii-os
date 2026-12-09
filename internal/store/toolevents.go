package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"regexp"
	"sort"
	"strings"
	"time"
)

const openToolCall = `c.kind='tool_call' AND c.source_kind='tool' AND NOT EXISTS (
	SELECT 1 FROM conversations r WHERE r.source_kind='tool' AND r.source_id=c.source_id AND r.kind='tool_result')`

const openCallsSinceSQL = `SELECT c.turn_id, json_extract(c.details,'$.emission_ordinal'), json_extract(c.details,'$.tool')
	FROM conversations c WHERE c.turn_seq >= ? AND c.recorded_at >= ? AND ` + openToolCall + ` ORDER BY c.turn_seq`

const windowFloorSQL = `SELECT MIN(turn_seq) FROM conversations INDEXED BY idx_conversations_recorded_seq WHERE recorded_at >= ?`

const unfinishedWindow = 14 * 24 * time.Hour

func toolExecutionID(turnID string, ordinal int) string {
	return fmt.Sprintf("tex_%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d", turnID, ordinal))))
}

func ToolCallRecordID(turnID string, ordinal int) string {
	if turnID == "" || ordinal <= 0 {
		return ""
	}
	return "tool_call_" + toolExecutionID(turnID, ordinal)
}

func ToolResultRecordID(turnID string, ordinal int) string {
	if turnID == "" || ordinal <= 0 {
		return ""
	}
	return "tool_result_" + toolExecutionID(turnID, ordinal)
}

func metaRecord(s string) string {
	return fmt.Sprintf("[%d chars, sha256=%x]", len([]rune(s)), sha256.Sum256([]byte(s)))
}

func windowSince(q interface {
	QueryRow(string, ...any) *sql.Row
}, cutoff time.Time) (floor int64, stamp string, ok bool, err error) {
	stamp, err = interaction.NormalizeTime(cutoff)
	if err != nil {
		return 0, "", false, err
	}
	var min sql.NullInt64
	if err := q.QueryRow(windowFloorSQL, stamp).Scan(&min); err != nil {
		return 0, "", false, err
	}
	return min.Int64, stamp, min.Valid, nil
}

const SeveralActive = "several_active"

func actingSessionSQL(child string) string {
	return `SELECT id, COUNT(*) OVER () FROM work_sessions WHERE status='active' AND NOT ` + child + ` ORDER BY rowid DESC LIMIT 1`
}

func (s *Store) ActingSession() (id string, several bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	child, args, err := s.childTest()
	if err != nil {
		return "", false, err
	}
	var n int
	err = s.db.QueryRow(actingSessionSQL(child), args...).Scan(&id, &n)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, n > 1, err
}

type CallSeat struct {
	Actor, Session, Reason string
}

func startSeat(ctx context.Context, q queryer, turnID, actor, activeProject, child string, childArgs []any) (seat CallSeat, project string, err error) {
	seat.Actor = actor
	switch actor {
	case "operator":
		return CallSeat{Actor: actor, Reason: "operator_act"}, activeProject, nil
	case "main", "safe":

		if session, err := openingSessionOf(ctx, q, turnID); err != nil {
			return CallSeat{}, "", err
		} else if session != "" {
			seat.Session = session
			return seat, activeProject, nil
		}
		var active int
		err = q.QueryRowContext(ctx, actingSessionSQL(child), childArgs...).Scan(&seat.Session, &active)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			seat.Reason = "no_session"
		case err != nil:
			return CallSeat{}, "", err
		case active > 1:
			seat.Reason = SeveralActive
		}
		return seat, activeProject, nil
	default:
		err = q.QueryRowContext(ctx, `SELECT id,project_id FROM work_sessions WHERE id=?`, actor).Scan(&seat.Session, &project)
		if errors.Is(err, sql.ErrNoRows) {
			return CallSeat{Actor: actor, Reason: "acting_session_unavailable"}, "", nil
		}
		if err != nil {
			return CallSeat{}, "", err
		}
		return seat, project, nil
	}
}

func openingSessionOf(ctx context.Context, q queryer, turnID string) (string, error) {
	if turnID == "" {
		return "", nil
	}
	var session sql.NullString
	err := q.QueryRowContext(ctx, `SELECT json_extract(a.payload, '$.session') FROM turn_annotations a JOIN conversations c ON c.turn_seq = a.turn_seq
		WHERE c.turn_id = ? AND a.kind = ? ORDER BY a.turn_seq LIMIT 1`, turnID, AnnotationTurnSource).Scan(&session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return session.String, err
}

func (s *Store) StartSeat(turnID, actor string) (CallSeat, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	child, args, err := s.childTest()
	if err != nil {
		return CallSeat{}, err
	}
	seat, _, err := startSeat(context.Background(), s.db, turnID, actor, s.activeProject, child, args)
	return seat, err
}

func (s *Store) ToolCallSeat(turnID string, ordinal int) (CallSeat, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var details string
	err := s.db.QueryRow(`SELECT details FROM conversations WHERE source_kind='tool' AND source_id=? AND kind='tool_call'`, toolExecutionID(turnID, ordinal)).Scan(&details)
	if errors.Is(err, sql.ErrNoRows) {
		return CallSeat{}, false, nil
	}
	if err != nil {
		return CallSeat{}, false, err
	}
	var d interaction.Details
	if err := json.Unmarshal([]byte(details), &d); err != nil {
		return CallSeat{}, false, fmt.Errorf("tool call %s #%d: its details do not decode: %w", turnID, ordinal, err)
	}
	return CallSeat{Actor: d.Actor, Session: d.WorkSession, Reason: d.SessionReason}, true, nil
}

func (s *Store) RecordToolStart(turnID string, ordinal int, actor, model, providerCallID, tool, args string) error {
	return s.RecordToolStartOfRequest(turnID, ordinal, actor, model, providerCallID, tool, args, nil)
}

const AnnotationRequest = "request"

func RequestKey(turnID string, ordinal int) string {
	return fmt.Sprintf("%s#%d", turnID, ordinal)
}

func (s *Store) RecordToolStartOfRequest(turnID string, ordinal int, actor, model, providerCallID, tool, args string, request *interaction.RequestFacts) error {
	var payload []byte
	if request != nil {
		if !request.Valid() {
			return interaction.Invalid("request facts: an ordinal from 1, no negative count, input, output and total together, cache counts only with them")
		}
		var err error
		if payload, err = json.Marshal(request); err != nil {
			return err
		}
	}
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := toolExecutionID(turnID, ordinal)
	seat, project, err := startSeat(context.Background(), tx, turnID, actor, s.activeProject, queuedChild(""), []any{SubagentWorkKind, SubagentWorkKind})
	if err != nil {
		return err
	}
	ref, added, err := s.appendInteractionTx(context.Background(), tx, InteractionInput{ID: "tool_call_" + id, Kind: interaction.ToolCall, Role: interaction.System, TurnID: turnID, ProjectID: project, Source: &interaction.Source{Kind: "tool", ID: id}, Content: toolExcerpt(tool, args, "", 0), Details: interaction.Details{WorkSession: seat.Session, SessionReason: seat.Reason, Tool: tool, Actor: actor, Model: model, ProviderCallID: providerCallID, Ordinal: ordinal, ArgsRecord: metaRecord(args)}})
	if err != nil {
		return err
	}
	if !added {
		return fmt.Errorf("tool start for turn %s ordinal %d is already recorded", turnID, ordinal)
	}
	if request != nil {
		if err := annotateRowTx(context.Background(), tx, ref.Sequence, AnnotationRequest, RequestKey(turnID, request.Ordinal), string(payload)); err != nil {
			return err
		}
	}
	if err := servePlanStepTx(context.Background(), tx, ref.Sequence, seat.Session); err != nil {
		return err
	}
	err = tx.Commit()
	changed = added
	return err

}

func servePlanStepTx(ctx context.Context, tx *sql.Tx, turnSeq uint64, session string) error {
	if session == "" {
		return nil
	}
	var payload string
	err := tx.QueryRowContext(ctx, `SELECT payload FROM turn_annotations WHERE kind=? AND key=? ORDER BY turn_seq DESC LIMIT 1`, AnnotationPlanStep, session).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var step planStepLine
	if err := json.Unmarshal([]byte(payload), &step); err != nil {
		return fmt.Errorf("the plan step of session %s does not decode: %w", session, err)
	}
	if step.Line == "" {
		return nil
	}
	served, err := json.Marshal(step)
	if err != nil {
		return err
	}
	return annotateRowTx(ctx, tx, turnSeq, AnnotationPlanStepServed, session, string(served))
}

func (s *Store) ToolCallStarted(turnID string, ordinal int) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM conversations c WHERE c.source_kind='tool' AND c.source_id=? AND `+openToolCall,
		toolExecutionID(turnID, ordinal)).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) AbandonUnfinishedToolCalls() ([]string, error) {
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	floor, stamp, found, err := windowSince(tx, time.Now().Add(-unfinishedWindow))
	if err != nil || !found {
		return nil, err
	}
	rows, err := tx.Query(openCallsSinceSQL, floor, stamp)
	if err != nil {
		return nil, err
	}
	var names []string
	type pending struct {
		tool, turn string
		ordinal    int
	}
	var pendingCalls []pending
	for rows.Next() {
		var t, turn string
		var ordinal sql.NullInt64
		if err := rows.Scan(&turn, &ordinal, &t); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, t)
		pendingCalls = append(pendingCalls, pending{t, turn, int(ordinal.Int64)})
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("scan unfinished tool calls: %w", err)
	}
	rows.Close()
	if len(names) == 0 {
		return nil, nil
	}
	for _, p := range pendingCalls {
		if _, err := s.appendToolOutcome(tx, p.turn, p.ordinal, p.tool, "", "outcome unknown: runtime ended before a recorded completion", interaction.Unknown, false, ToolMeasurement{}); err != nil {
			return nil, err
		}
	}
	changed = true
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return names, nil
}

const toolResultStatsSQL = `SELECT COUNT(*), COALESCE(SUM(outcome='failed'),0), COALESCE(SUM(json_extract(details,'$.truncated')),0)
	FROM conversations WHERE kind='tool_result' AND turn_seq >= ? AND recorded_at >= ? AND outcome IN ('succeeded','failed')`

func (s *Store) ToolResultStats(window time.Duration) (done, failed, truncated int, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return toolResultStatsSince(s.db, time.Now().Add(-window))
}

const toolDigestSQL = `SELECT COALESCE(json_extract(details,'$.tool'),''),
		outcome,
		COALESCE(json_extract(details,'$.reason_code'),''),
		COUNT(*)
	FROM conversations
	WHERE kind='tool_result' AND turn_seq >= ? AND recorded_at >= ?
	GROUP BY 1, 2, 3`

type ToolOutcome struct {
	Tool      string
	Succeeded int
	Failed    int
	Refused   int
	Cancelled int
	Unknown   int

	Reasons []ToolReason
}

const toolReasonOther = "other"

var (
	reToolReasonCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,47}$`)
	reToolDigestName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
)

func toolReasonLabel(reason string) string {
	if reToolReasonCode.MatchString(reason) {
		return reason
	}
	return toolReasonOther
}

type ToolReason struct {
	Reason string
	Count  int
}

func (t ToolOutcome) NonSuccess() int {
	return t.Failed + t.Refused + t.Cancelled + t.Unknown
}

func (s *Store) ToolOutcomeDigest(window time.Duration, limit int) ([]ToolOutcome, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return toolOutcomeDigestSince(s.db, time.Now().Add(-window), limit)
}

func toolOutcomeDigestSince(q interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}, cutoff time.Time, limit int) ([]ToolOutcome, error) {
	floor, stamp, found, err := windowSince(q, cutoff)
	if err != nil || !found {
		return nil, err
	}
	rows, err := q.Query(toolDigestSQL, floor, stamp)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct{ tool, outcome, reason string }
	counts := map[key]int{}
	order := []key{}
	for rows.Next() {
		var k key
		var n int
		if err := rows.Scan(&k.tool, &k.outcome, &k.reason, &n); err != nil {
			return nil, err
		}
		if !reToolDigestName.MatchString(k.tool) {

			continue
		}
		if _, seen := counts[k]; !seen {
			order = append(order, k)
		}
		counts[k] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	byTool := map[string]*ToolOutcome{}
	reasons := map[string]map[string]int{}
	index := []string{}
	for _, k := range order {
		t, ok := byTool[k.tool]
		if !ok {
			t = &ToolOutcome{Tool: k.tool}
			byTool[k.tool] = t
			index = append(index, k.tool)
		}
		n := counts[k]

		if interaction.Outcome(k.outcome) != interaction.Succeeded && k.reason != "" {
			if reasons[k.tool] == nil {
				reasons[k.tool] = map[string]int{}
			}
			reasons[k.tool][toolReasonLabel(k.reason)] += n
		}
		switch interaction.Outcome(k.outcome) {
		case interaction.Succeeded:
			t.Succeeded += n
		case interaction.Failed:
			t.Failed += n
		case interaction.Refused:
			t.Refused += n
		case interaction.Cancelled:
			t.Cancelled += n
		default:
			t.Unknown += n
		}
	}
	out := make([]ToolOutcome, 0, len(index))
	for _, name := range index {
		t := byTool[name]
		if t.NonSuccess() == 0 {
			continue
		}
		for reason, n := range reasons[name] {
			t.Reasons = append(t.Reasons, ToolReason{Reason: reason, Count: n})
		}
		sort.Slice(t.Reasons, func(i, j int) bool {
			if t.Reasons[i].Count != t.Reasons[j].Count {
				return t.Reasons[i].Count > t.Reasons[j].Count
			}
			return t.Reasons[i].Reason < t.Reasons[j].Reason
		})
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NonSuccess() != out[j].NonSuccess() {
			return out[i].NonSuccess() > out[j].NonSuccess()
		}
		return out[i].Tool < out[j].Tool
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func toolResultStatsSince(q interface {
	QueryRow(string, ...any) *sql.Row
}, cutoff time.Time) (done, failed, truncated int, err error) {
	floor, stamp, found, err := windowSince(q, cutoff)
	if err != nil || !found {
		return 0, 0, 0, err
	}
	err = q.QueryRow(toolResultStatsSQL, floor, stamp).Scan(&done, &failed, &truncated)
	return done, failed, truncated, err
}

type heldToolStart struct {
	turn, actor, model, call, tool, args string
	ordinal                              int
}

func (s *Store) heldToolStarts() ([]heldToolStart, error) {
	if ok, err := s.tableHasColumn("tool_events", "state"); err != nil || !ok {
		return nil, err
	}
	rows, err := s.h().Query(`SELECT turn_id,ordinal,actor,model,provider_call_id,tool,args_record FROM tool_events WHERE state='started' ORDER BY started_ms`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var held []heldToolStart
	for rows.Next() {
		var h heldToolStart
		if err := rows.Scan(&h.turn, &h.ordinal, &h.actor, &h.model, &h.call, &h.tool, &h.args); err != nil {
			return nil, err
		}
		held = append(held, h)
	}
	return held, rows.Err()
}

func (s *Store) carryToolStarts(held []heldToolStart) (string, error) {
	if len(held) == 0 {
		return "", nil
	}
	var before int64
	if err := s.h().QueryRow(`SELECT COUNT(*) FROM conversations`).Scan(&before); err != nil {
		return "", err
	}
	carried := 0
	for _, h := range held {
		id := toolExecutionID(h.turn, h.ordinal)
		var n int
		if err := s.h().QueryRow(`SELECT COUNT(*) FROM conversations WHERE source_kind='tool' AND source_id=? AND kind='tool_call'`, id).Scan(&n); err != nil {
			return "", err
		}
		if n > 0 {
			continue
		}
		details, err := json.Marshal(interaction.Details{Tool: h.tool, Actor: h.actor, Model: h.model, ProviderCallID: h.call, Ordinal: h.ordinal, ArgsRecord: h.args, LegacySource: "tool_events", OrderBasis: "import"})
		if err != nil {
			return "", err
		}
		stamp, err := interaction.NormalizeTime(time.Now())
		if err != nil {
			return "", err
		}

		if _, err := s.h().Exec(`INSERT INTO conversations(id,session_id,role,content,turn_seq,created_at,kind,turn_id,source_kind,source_id,recorded_at,details) VALUES(?,'default','system',?,COALESCE((SELECT MAX(turn_seq) FROM conversations),0)+1,?,'tool_call',?,'tool',?,?,?)`,
			"tool_call_"+id, fmt.Sprintf("→ %s(%s)", h.tool, h.args), stamp, h.turn, id, stamp, string(details)); err != nil {
			return "", err
		}
		carried++
	}
	if carried == 0 {
		return "", nil
	}
	var after int64
	if err := s.h().QueryRow(`SELECT COUNT(*) FROM conversations`).Scan(&after); err != nil {
		return "", err
	}
	if s.schemaConversions == nil {
		s.schemaConversions = map[string]RuntimeConversion{}
	}
	reason := "unfinished tool executions carried from the retired tool_events"
	if previous, ok := s.schemaConversions["conversations"]; ok {
		before = previous.Before
		reason = previous.Reason + "; " + reason
	}
	s.schemaConversions["conversations"] = RuntimeConversion{Before: before, After: after, Reason: reason}
	return fmt.Sprintf("RECONCILE: %d unfinished tool call(s) carried from tool_events into the conversation log for the boot warning", carried), nil
}

func InterruptedNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("%d tool call(s) were in flight at the last shutdown (%s) — their side effects may or may not have completed; verify before repeating them.",
		len(names), strings.Join(names, ", "))
}

func (s *Store) StartedToolInteraction(turn string, ordinal int) (id, parent, model string, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	err = s.db.QueryRow(`SELECT c.source_id, c.id, COALESCE(json_extract(c.details,'$.model'),'') FROM conversations c WHERE c.source_kind='tool' AND c.source_id=? AND `+openToolCall,
		toolExecutionID(turn, ordinal)).Scan(&id, &parent, &model)
	return
}
