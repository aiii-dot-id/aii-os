package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"regexp"
	"strings"
	"time"
)

const subagentDescriptionPrefix = "sub-agent: "

const SubagentWorkKind = "subagent.run"

func queuedChild(also string) string {
	return `(EXISTS (SELECT 1 FROM work_queue w WHERE w.kind = ? AND w.dedup_key = work_sessions.id` + also + `)
	OR EXISTS (SELECT 1 FROM work_queue w WHERE w.kind = ? AND w.dedup_key >= (work_sessions.id || '#')
		AND w.dedup_key < (work_sessions.id || '$')` + also + `))`
}

func (s *Store) childTest() (string, []any, error) {
	if s.readOnly {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='work_queue'`).Scan(&n); err != nil {
			return "", nil, fmt.Errorf("read work queue schema: %w", err)
		}
		if n == 0 {
			return "0", nil, nil
		}
	}
	return queuedChild(""), []any{SubagentWorkKind, SubagentWorkKind}, nil
}

func SubagentDescription(goal string) string { return subagentDescriptionPrefix + goal }

func SubagentGoal(description string) string {
	return strings.TrimPrefix(description, subagentDescriptionPrefix)
}

type WorkSession struct {
	ID          string
	Description string
	Project     string
	Status      string
	State       string
	LeaseOwner  string
	LeaseUntil  string
	CreatedSeq  uint64
	UpdatedSeq  uint64
	Result      string
	HarvestedMs int64

	Focus    string
	NextMove string
	Plan     string

	ExpectedEvidence string
	Falsifier        string
	DecisionNeeded   string

	Evidence         string
	EvidenceReadback string

	Family         string
	StartedAt      int64
	ToolCalls      int
	ToolCallsKnown bool

	Promise      string
	ResumesOn    string
	PromisedTurn string

	ResumesUnder string

	ReflectEvery int

	Child bool
}

const workSessionFields = `id, description, status, state, lease_owner, lease_until, created_seq, updated_seq, result,
project_id, focus, next_move, plan, expected_evidence, falsifier, decision_needed, evidence, evidence_readback,
family, started_at, tool_calls, promise, resumes_on, promised_turn, resumes_under, reflect_every`

func scanWorkSession(row rowScanner, ws *WorkSession, extra ...any) error {
	var state, leaseOwner, leaseUntil, result, promise, resumesOn, promisedTurn, resumesUnder sql.NullString
	var createdSeq, updatedSeq, startedAt, toolCalls, reflectEvery sql.NullInt64
	dest := append([]any{&ws.ID, &ws.Description, &ws.Status, &state, &leaseOwner, &leaseUntil, &createdSeq, &updatedSeq, &result,
		&ws.Project, &ws.Focus, &ws.NextMove, &ws.Plan, &ws.ExpectedEvidence, &ws.Falsifier, &ws.DecisionNeeded, &ws.Evidence, &ws.EvidenceReadback,
		&ws.Family, &startedAt, &toolCalls, &promise, &resumesOn, &promisedTurn, &resumesUnder, &reflectEvery}, extra...)
	if err := row.Scan(dest...); err != nil {
		return err
	}
	ws.State, ws.LeaseOwner, ws.LeaseUntil, ws.Result = state.String, leaseOwner.String, leaseUntil.String, result.String
	ws.CreatedSeq, ws.UpdatedSeq = uint64(createdSeq.Int64), uint64(updatedSeq.Int64)
	ws.StartedAt, ws.ToolCalls = startedAt.Int64, int(toolCalls.Int64)
	ws.Promise, ws.ResumesOn, ws.PromisedTurn, ws.ResumesUnder = promise.String, resumesOn.String, promisedTurn.String, resumesUnder.String
	ws.ToolCallsKnown = toolCalls.Valid
	ws.ReflectEvery = int(reflectEvery.Int64)
	return nil
}

func (s *Store) SetWorkReflectEvery(ctx context.Context, sessionID string, every int) error {
	if every < 0 {
		return fmt.Errorf("reflect_every %d: not a count of calls", every)
	}
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.w().ExecContext(ctx, `UPDATE work_sessions SET reflect_every = ? WHERE id = ? AND status = 'active'`, every, sessionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("work session %s not found or not active", sessionID)
	}
	changed = true
	return nil
}

func (s *Store) workSessionSelect() (string, error) {
	if !s.readOnly {
		return workSessionFields, nil
	}
	live, err := s.liveColumns("work_sessions")
	if err != nil {
		return "", err
	}
	raw, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return "", err
	}
	ref, err := referenceSchema(string(raw))
	if err != nil {
		return "", err
	}
	fields := strings.Split(workSessionFields, ",")
	for i, field := range fields {
		name := strings.TrimSpace(field)
		fields[i] = quoteIdentifier(name)
		if live[name] {
			continue
		}
		shape, known := ref.Shapes["work_sessions"][name]
		switch {
		case known && shape.PK == 0 && shape.Dflt == "''":
			fields[i] = "'' AS " + quoteIdentifier(name)
		case known && shape.PK == 0 && !shape.NotNull:
			fields[i] = "NULL AS " + quoteIdentifier(name)
		default:
			return "", &SchemaError{Phase: "read-only work", Cause: fmt.Errorf("recorded column work_sessions.%s is unavailable", name)}
		}
	}
	return strings.Join(fields, ","), nil
}

func (s *Store) WorkSessionByID(id string) (*WorkSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fields, err := s.workSessionSelect()
	if err != nil {
		return nil, err
	}
	child, args, err := s.childTest()
	if err != nil {
		return nil, err
	}
	var ws WorkSession
	err = scanWorkSession(s.db.QueryRow(
		`SELECT `+fields+`, `+child+` FROM work_sessions WHERE id = ?`, append(args, id)...,
	), &ws, &ws.Child)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ws, nil
}

func (s *Store) HasWorkSessions() (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM work_sessions`).Scan(&n)
	return n > 0, err
}

func (s *Store) ActiveWorkSession() (*WorkSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fields, err := s.workSessionSelect()
	if err != nil {
		return nil, err
	}

	child, args, err := s.childTest()
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + fields + ` FROM work_sessions
		WHERE status = 'active' AND NOT ` + child + ` ORDER BY rowid DESC LIMIT 1`
	var ws WorkSession
	err = scanWorkSession(s.db.QueryRow(q, args...), &ws)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ws, nil
}

func (s *Store) UpdateWorkState(ctx context.Context, sessionID, state string) error {
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE work_sessions SET state=? WHERE id=?`, state, sessionID); err != nil {
		return err
	}
	if err = s.recordWorkChangeTx(ctx, tx, interaction.WorkChange{Session: sessionID, State: &state}, interaction.TurnID(ctx), "Work state updated"); err != nil {
		return err
	}
	err = tx.Commit()
	changed = true
	return err
}

func (s *Store) SetWorkPromise(ctx context.Context, sessionID string, promise, resumesOn *string, reason string) error {
	if reason == "" {
		reason = "Work promise updated"
	}
	if promise == nil && resumesOn == nil {
		return nil
	}
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if resumesOn != nil {
		if err := s.deliveryNeverComes(ctx, tx, sessionID, *resumesOn); err != nil {
			return err
		}
	}
	sets, args := make([]string, 0, 4), make([]any, 0, 5)
	if promise != nil {
		sets, args = append(sets, "promise = ?", "promised_turn = ?"), append(args, *promise, interaction.TurnID(ctx))
	}

	under := ""
	if resumesOn != nil {
		if promise != nil {
			under = *promise
		} else if err := tx.QueryRow(`SELECT COALESCE(promise, '') FROM work_sessions WHERE id = ?`, sessionID).Scan(&under); err != nil {
			return err
		}
		if *resumesOn == "" {
			under = ""
		}
		sets, args = append(sets, "resumes_on = ?", "resumes_under = ?"), append(args, *resumesOn, under)
	}
	args = append(args, sessionID)
	res, err := tx.Exec(`UPDATE work_sessions SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("work session %s not found", sessionID)
	}
	change := interaction.WorkChange{Session: sessionID, Promise: promise, ResumesOn: resumesOn}
	if resumesOn != nil && *resumesOn != "" {
		change.Under = under
	}
	if err = s.recordWorkChangeTx(ctx, tx, change, interaction.TurnID(ctx), reason); err != nil {
		return err
	}
	err = tx.Commit()
	changed = true
	return err
}

func (s *Store) MeetWorkCondition(ctx context.Context, sessionID, met, reason string) error {
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var under string
	if err := tx.QueryRow(`SELECT COALESCE(resumes_under, '') FROM work_sessions WHERE id = ?`, sessionID).Scan(&under); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE work_sessions SET resumes_on = '', resumes_under = '' WHERE id = ?`, sessionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("work session %s not found", sessionID)
	}
	none := ""
	change := interaction.WorkChange{Session: sessionID, ResumesOn: &none, Met: met}
	change.Under = under
	if err = s.recordWorkChangeTx(ctx, tx, change, interaction.TurnID(ctx), reason); err != nil {
		return err
	}
	err = tx.Commit()
	changed = true
	return err
}

func (s *Store) UpdateWorkPlan(ctx context.Context, sessionID string, focus, nextMove, plan, expectedEvidence, falsifier, decisionNeeded *string) error {
	return s.UpdateWorkPlanStep(ctx, sessionID, focus, nextMove, plan, expectedEvidence, falsifier, decisionNeeded, nil)
}

const AnnotationPlanStep = "plan_step"

const AnnotationPlanStepServed = "plan_step.served"

const PlanStepNone = "none"

var (
	ErrPlanStepNotALine  = errors.New("plan_step is not a line of the plan")
	ErrPlanStepNeedsPlan = errors.New("plan_step needs a plan")
)

type planStepLine struct {
	Line string `json:"line"`
}

func PlanStepLine(plan, step string) (string, error) {
	step = strings.TrimSpace(step)
	if step == PlanStepNone {
		return "", nil
	}
	if strings.TrimSpace(plan) == "" {
		return "", ErrPlanStepNeedsPlan
	}
	if step != "" {
		for _, line := range strings.Split(plan, "\n") {
			if strings.TrimSpace(line) == step {
				return step, nil
			}
		}
	}
	return "", ErrPlanStepNotALine
}

func (s *Store) UpdateWorkPlanStep(ctx context.Context, sessionID string, focus, nextMove, plan, expectedEvidence, falsifier, decisionNeeded, planStep *string) error {
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()

	if focus == nil && nextMove == nil && plan == nil && expectedEvidence == nil && falsifier == nil && decisionNeeded == nil && planStep == nil {
		return nil
	}
	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	if focus != nil {
		sets = append(sets, "focus = ?")
		args = append(args, *focus)
	}
	if nextMove != nil {
		sets = append(sets, "next_move = ?")
		args = append(args, *nextMove)
	}
	if plan != nil {
		sets = append(sets, "plan = ?")
		args = append(args, *plan)
	}
	if expectedEvidence != nil {
		sets = append(sets, "expected_evidence = ?")
		args = append(args, *expectedEvidence)
	}
	if falsifier != nil {
		sets = append(sets, "falsifier = ?")
		args = append(args, *falsifier)
	}
	if decisionNeeded != nil {
		sets = append(sets, "decision_needed = ?")
		args = append(args, *decisionNeeded)
	}
	args = append(args, sessionID)
	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var selected *planStepLine
	current := ""
	if planStep != nil || plan != nil {
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(plan,'') FROM work_sessions WHERE id = ?`, sessionID).Scan(&current); err != nil {
			return err
		}
	}
	if planStep != nil {
		text := current
		if plan != nil {
			text = *plan
		}
		line, err := PlanStepLine(text, *planStep)
		if err != nil {
			return err
		}
		selected = &planStepLine{Line: line}
	} else if plan != nil && *plan != current {
		selected = &planStepLine{}
	}
	if len(sets) > 0 {
		if _, err = tx.Exec(`UPDATE work_sessions SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
			return err
		}
	}
	notice, err := s.recordWorkChangeRefTx(ctx, tx, interaction.WorkChange{Session: sessionID, Focus: focus, NextMove: nextMove, Plan: plan, ExpectedEvidence: expectedEvidence, Falsifier: falsifier, DecisionNeeded: decisionNeeded}, interaction.TurnID(ctx), "Work plan updated")
	if err != nil {
		return err
	}
	if selected != nil {
		payload, err := json.Marshal(selected)
		if err != nil {
			return err
		}
		if err = annotateRowTx(ctx, tx, notice.Sequence, AnnotationPlanStep, sessionID, string(payload)); err != nil {
			return err
		}
	}
	err = tx.Commit()
	changed = true
	return err
}

func (s *Store) StartWorkSession(ctx context.Context, id, description string) error {
	return s.StartWorkSessionWith(ctx, id, description, WorkStart{})
}

type WorkStart struct {
	Family, State, Focus, NextMove, Plan, ExpectedEvidence, Falsifier, DecisionNeeded, Standing *string

	PlanStep *string

	Check *string
}

func (s *Store) StartWorkSessionWith(ctx context.Context, id, description string, w WorkStart) error {
	changed := false
	defer s.notifyInteraction(&changed)
	var ev *WorkEvent
	defer s.notifyWork(&ev)
	s.mu.Lock()
	defer s.mu.Unlock()

	if w.Family != nil && !familySlug.MatchString(*w.Family) {
		return fmt.Errorf("family %q is not a slug: lowercase letters, digits and hyphens, at most 40 characters", *w.Family)
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	var selected []byte
	if w.PlanStep != nil {
		line, err := PlanStepLine(str(w.Plan), *w.PlanStep)
		if err != nil {
			return err
		}
		if selected, err = json.Marshal(planStepLine{Line: line}); err != nil {
			return err
		}
	}
	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(
		`INSERT INTO work_sessions (id, description, status, state, project_id, started_at, family, focus, next_move, plan, expected_evidence, falsifier, decision_needed) VALUES (?, ?, 'active', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, description, str(w.State), s.activeProject, time.Now().UTC().UnixMilli(), str(w.Family), str(w.Focus), str(w.NextMove), str(w.Plan), str(w.ExpectedEvidence), str(w.Falsifier), str(w.DecisionNeeded))
	if err != nil {
		return err
	}
	notice, err := s.recordWorkChangeRefTx(ctx, tx, interaction.WorkChange{Session: id}, interaction.TurnID(ctx), "Work started: "+description)
	if err != nil {
		return err
	}
	if w.State != nil || w.Focus != nil || w.NextMove != nil || w.Plan != nil || w.ExpectedEvidence != nil || w.Falsifier != nil || w.DecisionNeeded != nil {
		change := interaction.WorkChange{Session: id, State: w.State, Focus: w.Focus, NextMove: w.NextMove, Plan: w.Plan, ExpectedEvidence: w.ExpectedEvidence, Falsifier: w.Falsifier, DecisionNeeded: w.DecisionNeeded}
		if notice, err = s.recordWorkChangeRefTx(ctx, tx, change, interaction.TurnID(ctx), "Work plan updated"); err != nil {
			return err
		}
	}

	if selected != nil {
		if err = annotateRowTx(ctx, tx, notice.Sequence, AnnotationPlanStep, id, string(selected)); err != nil {
			return err
		}
	}
	if w.Check != nil && *w.Check != "" {
		if err = s.declareCheckTx(ctx, tx, id, *w.Check); err != nil {
			return err
		}
	}
	if w.Standing != nil {
		if err = setStanding(tx, *w.Standing); err != nil {
			return err
		}
	}
	_, child, err := workRow(tx, id)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	changed = true
	ev = &WorkEvent{Kind: WorkStarted, ID: id, Project: s.activeProject, Actor: workActor(child)}
	return nil
}

func (s *Store) RecentPlan() (*WorkSession, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	child, args, err := s.childTest()
	if err != nil {
		return nil, false, err
	}
	var ws WorkSession
	err = scanWorkSession(s.db.QueryRow(
		`SELECT `+workSessionFields+` FROM work_sessions
		WHERE (focus != '' OR next_move != '' OR plan != '')
		AND NOT `+child+`
		ORDER BY rowid DESC LIMIT 1`,
		args...), &ws)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &ws, true, nil
}

const interruptedByRestart = "FAILED: interrupted by a runtime restart before delivery"

const preStartMarker = "unserved: failed before start:"

func PreStartFailure(cause string) string { return preStartMarker + " " + cause }

func IsPreStartFailure(result string) bool { return strings.HasPrefix(result, preStartMarker) }

const interruptedLeg = "unserved: " + interruptedByRestart

func InterruptedLeg(detail string) string { return interruptedLeg + detail }

func (s *Store) StartWorkSessionLeg(id string, leg int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.w().Exec(`UPDATE work_sessions SET started_leg = MAX(started_leg, ?) WHERE id = ?`, leg, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("start leg %d of work session %s: no such session", leg, id)
	}
	return nil
}

var familySlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func FamilySlug(s string) bool { return familySlug.MatchString(s) }

func (s *Store) SetWorkSessionFamily(ctx context.Context, id, family string) error {
	if !familySlug.MatchString(family) {
		return fmt.Errorf("family %q is not a slug: lowercase letters, digits and hyphens, at most 40 characters", family)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.w().ExecContext(ctx, `UPDATE work_sessions SET family = ? WHERE id = ? AND status = 'active'`, family, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("family of work session %s: no active session", id)
	}
	return nil
}

func (s *Store) WorkSessionStartedLeg(id string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var leg int
	err := s.db.QueryRow(`SELECT started_leg FROM work_sessions WHERE id = ?`, id).Scan(&leg)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return leg, err
}

func (s *Store) SweepOrphanWorkSessions() ([]WorkSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.w().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`UPDATE work_sessions SET status='delivered', result=?, evidence='external_effect_unknown', delivered_at=?
		WHERE status='active' AND COALESCE(resumes_on,'') = '' AND NOT `+queuedChild(` AND w.state IN ('PENDING','CLAIMED')`)+`
		RETURNING id, description, `+queuedChild(""), interruptedByRestart, time.Now().UTC().UnixMilli(),
		SubagentWorkKind, SubagentWorkKind, SubagentWorkKind, SubagentWorkKind)
	if err != nil {
		return nil, err
	}
	var swept []WorkSession
	for rows.Next() {
		ws := WorkSession{Status: "delivered", Result: interruptedByRestart, Evidence: EvidenceExternalUnknown}
		if err := rows.Scan(&ws.ID, &ws.Description, &ws.Child); err != nil {
			rows.Close()
			return nil, err
		}
		swept = append(swept, ws)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return swept, nil
}

func (s *Store) KeptPromisedSessions() ([]WorkSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT `+workSessionFields+`, `+queuedChild("")+` FROM work_sessions
		WHERE status='active' AND COALESCE(resumes_on,'') != '' ORDER BY created_seq`, SubagentWorkKind, SubagentWorkKind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkSession
	for rows.Next() {
		var ws WorkSession
		if err := scanWorkSession(rows, &ws, &ws.Child); err != nil {
			return nil, err
		}
		if !ws.Child {
			out = append(out, ws)
		}
	}
	return out, rows.Err()
}

func SweptSessionNote(swept []WorkSession) string {
	var lines []string
	for _, ws := range swept {
		if ws.Child {
			continue
		}
		lines = append(lines, fmt.Sprintf("Work session %s (%q) was active at the last shutdown and has been closed as interrupted — its external effects are unknown; verify before repeating them.", ws.ID, ws.Description))
	}
	return strings.Join(lines, "\n")
}

func (s *Store) DeliverWorkSession(ctx context.Context, id, result, evidence, readback string) error {
	if evidence != "" && !IsEvidenceClass(evidence) {
		return fmt.Errorf("deliver: unknown evidence class %q", evidence)
	}
	if EvidenceVerifiedTier(evidence) && evidenceReadbackClean(readback) == "" {
		return fmt.Errorf("deliver: evidence class %q requires a verification readback", evidence)
	}
	if EvidenceVerifiedTier(evidence) && !strings.HasPrefix(result, "served:") {
		return fmt.Errorf("deliver: a %s result must begin served: — a verified class cannot attach to a partial or unserved outcome", evidence)
	}
	var ev *WorkEvent
	defer s.notifyWork(&ev)
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE work_sessions SET status='delivered', result=?, evidence=?, evidence_readback=?, delivered_at=?, harvested_ms=NULL,
		tool_calls=(SELECT COUNT(*) FROM conversations WHERE kind='tool_call' AND json_extract(details,'$.work_session_id')=?)
		WHERE id=? AND (status != 'delivered' OR result LIKE ? || '%')`,
		result, evidence, readback, time.Now().UTC().UnixMilli(), id, id, preStartMarker)
	if err != nil {
		return err
	}
	if n, aerr := res.RowsAffected(); aerr != nil || n != 1 {
		return fmt.Errorf("delivery refused for %s: session already delivered with a real result (trajectory replay?)", id)
	}
	if err = s.recordWorkChangeTx(ctx, tx, interaction.WorkChange{Session: id, Result: &result, Evidence: &evidence, EvidenceReadback: &readback}, interaction.TurnID(ctx), "Work result delivered"); err != nil {
		return err
	}
	project, child, err := workRow(tx, id)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	changed = true
	ev = &WorkEvent{Kind: WorkDelivered, ID: id, Project: project, Actor: workActor(child), Outcome: outcomeClass(result), Evidence: evidence}
	return nil
}

func (s *Store) LifetimeTicks() (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var ticks int64
	err := s.db.QueryRow(
		`SELECT lifetime_ticks FROM identity_lifetime WHERE singleton_id = 'current'`,
	).Scan(&ticks)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return ticks, err
}

type Lived struct {
	Ticks        int64
	BirthAt      time.Time
	RecordBegins time.Time
}

func (s *Store) Lived() (Lived, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var l Lived
	var birth string
	var second sql.NullString
	err := s.db.QueryRow(`SELECT lifetime_ticks, birth_at, (SELECT ts FROM ledger WHERE seq = 2)
		FROM identity_lifetime WHERE singleton_id = 'current'`).Scan(&l.Ticks, &birth, &second)
	if errors.Is(err, sql.ErrNoRows) {
		return Lived{}, nil
	}
	if err != nil {
		return Lived{}, err
	}
	if l.BirthAt, err = time.Parse(time.RFC3339, birth); err != nil {
		return Lived{Ticks: l.Ticks}, fmt.Errorf("birth time %q: %w", birth, err)
	}
	if second.Valid {
		at, err := time.Parse(time.RFC3339, second.String)
		if err != nil {
			return l, fmt.Errorf("the time of the record after the genesis %q: %w", second.String, err)
		}
		if at.Before(l.BirthAt) {
			l.RecordBegins = at
		}
	}
	return l, nil
}

func (s *Store) IncrementLifetimeTicks() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.w().Exec(
		`UPDATE identity_lifetime SET lifetime_ticks = lifetime_ticks + 1, last_tick_at = ? WHERE singleton_id = 'current'`,
		time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) LiveSubagentSessions() ([]WorkSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	child, args, err := s.childTest()
	if err != nil {
		return nil, err
	}
	fields, err := s.workSessionSelect()
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(
		`SELECT `+fields+` FROM work_sessions
		 WHERE status = 'active' AND `+child+`
		 ORDER BY rowid DESC LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkSession
	for rows.Next() {
		w := WorkSession{Child: true}
		if err := scanWorkSession(rows, &w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) UnharvestedDeliveries(limit int) ([]WorkSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	child, args, err := s.childTest()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(
		`SELECT id, description, status, COALESCE(state,''), COALESCE(result,'')
		, project_id, COALESCE(evidence,''), COALESCE(harvested_ms,0) FROM work_sessions
		 WHERE status = 'delivered' AND harvested_ms IS NULL AND `+child+`
		 ORDER BY rowid ASC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkSession
	for rows.Next() {
		w := WorkSession{Child: true}
		if err := rows.Scan(&w.ID, &w.Description, &w.Status, &w.State, &w.Result, &w.Project, &w.Evidence, &w.HarvestedMs); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) TakeInDelivery(ctx context.Context, id string, ms int64, reason string) ([]string, error) {
	var ev *WorkEvent
	defer s.notifyWork(&ev)
	changed := false
	defer s.notifyInteraction(&changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.w().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE work_sessions SET harvested_ms=? WHERE id=?`, ms, id)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	met := "delivery:" + id
	rows, err := tx.Query(`SELECT id, COALESCE(resumes_under, '') FROM work_sessions WHERE status = 'active' AND resumes_on = ? ORDER BY id`, met)
	if err != nil {
		return nil, err
	}
	type waiter struct{ id, under string }
	var waiters []waiter
	for rows.Next() {
		var w waiter
		if err := rows.Scan(&w.id, &w.under); err != nil {
			rows.Close()
			return nil, err
		}
		waiters = append(waiters, w)
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var ids []string
	none := ""
	for _, w := range waiters {
		if _, err := tx.Exec(`UPDATE work_sessions SET resumes_on = '', resumes_under = '' WHERE id = ?`, w.id); err != nil {
			return nil, err
		}
		change := interaction.WorkChange{Session: w.id, ResumesOn: &none, Met: met, Under: w.under}
		if err := s.recordWorkChangeTx(ctx, tx, change, interaction.TurnID(ctx), reason); err != nil {
			return nil, err
		}
		ids = append(ids, w.id)
	}
	project, child, err := workRow(tx, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	changed = len(ids) > 0
	ev = &WorkEvent{Kind: WorkHarvested, ID: id, Project: project, Actor: workActor(child)}
	return ids, nil
}

func (s *Store) RecentDeliveredSubagents(limit int) ([]WorkSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	child, args, err := s.childTest()
	if err != nil {
		return nil, err
	}
	fields, err := s.workSessionSelect()
	if err != nil {
		return nil, err
	}

	rows, err := s.db.Query(
		`SELECT `+fields+` FROM work_sessions
		 WHERE status = 'delivered' AND `+child+`
		 ORDER BY rowid DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkSession
	for rows.Next() {
		w := WorkSession{Child: true}
		if err := scanWorkSession(rows, &w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) WorkSessionsByProject(projectID string, limit int) ([]WorkSession, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	child, args, err := s.childTest()
	if err != nil {
		return nil, false, err
	}
	fields, err := s.workSessionSelect()
	if err != nil {
		return nil, false, err
	}

	rows, err := s.db.Query(
		`SELECT `+fields+`, `+child+` FROM work_sessions
		 WHERE project_id = ?
		 ORDER BY rowid DESC LIMIT ?+1`, append(args, projectID, limit)...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []WorkSession
	for rows.Next() {
		var w WorkSession
		if err := scanWorkSession(rows, &w, &w.Child); err != nil {
			return nil, false, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

type ResumeFields struct {
	Focus            string
	Established      string
	NextAction       string
	ExpectedEvidence string
	Falsifier        string
	DecisionNeeded   string
	ResumePoint      string
	Evidence         string
}

func RenderResumeCard(f ResumeFields) string {
	if f.Focus == "" && f.Established == "" && f.NextAction == "" && f.ResumePoint == "" && f.ExpectedEvidence == "" && f.Falsifier == "" && f.DecisionNeeded == "" {
		return ""
	}
	orUnknown := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return "not specified"
		}
		return v
	}
	var b strings.Builder
	b.WriteString("### Resume — the one next thing, and what would confirm it")
	if f.Focus != "" {
		b.WriteString("\nFocus: " + f.Focus)
	}
	if f.Established != "" {
		b.WriteString("\nEstablished: " + f.Established)
	}
	if f.NextAction != "" {
		b.WriteString("\nNext action: " + f.NextAction)
	}
	b.WriteString("\nExpected evidence: " + orUnknown(f.ExpectedEvidence))
	b.WriteString("\nFalsifier: " + orUnknown(f.Falsifier))
	if f.DecisionNeeded != "" {
		b.WriteString("\nDecision needed: " + f.DecisionNeeded)
	}
	if f.Evidence != "" {
		b.WriteString("\nEvidence: " + EvidenceScopeLabel(f.Evidence))
		if rec := EvidenceRecovery(f.Evidence); rec != "" {
			b.WriteString("\nRecovery: " + rec)
		}
	}
	if f.ResumePoint != "" {
		b.WriteString("\nResume point: " + f.ResumePoint)
	}
	return b.String()
}

func (s *Store) RecentWorkSessions(limit int) ([]WorkSession, error) {
	if limit <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	fields, err := s.workSessionSelect()
	if err != nil {
		return nil, err
	}
	child, args, err := s.childTest()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT `+fields+` FROM work_sessions WHERE NOT `+child+` ORDER BY rowid DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkSession
	for rows.Next() {
		var ws WorkSession
		if err := scanWorkSession(rows, &ws); err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

func (s *Store) WorkSessionLastActivity(sessionID string) (time.Time, bool, error) {
	var created sql.NullString

	ctx := context.Background()
	if err := s.ReadWith(ctx, func(r Reader) error {
		return r.QueryRowContext(ctx, `SELECT MAX(created_at) FROM conversations WHERE json_extract(details,'$.work.session') = ? OR json_extract(details,'$.work_session_id') = ?`, sessionID, sessionID).Scan(&created)
	}); err != nil {
		return time.Time{}, false, err
	}
	if !created.Valid || created.String == "" {
		return time.Time{}, false, nil
	}
	at, err := time.Parse(time.RFC3339Nano, created.String)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("session %s: the record's time %q: %w", sessionID, created.String, err)
	}
	return at.UTC(), true, nil
}
