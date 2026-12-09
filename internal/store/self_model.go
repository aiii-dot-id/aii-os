package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/tokenestimate"
)

const SelfModelDefaultMaxTokens = 2000

func (s *Store) SetSelfModelMaxTokens(n int) {
	if n <= 0 {
		n = SelfModelDefaultMaxTokens
	}
	s.selfModelMaxTokens.Store(int64(n))
}

func (s *Store) SelfModelMaxTokens() int { return s.selfModelBudget() }

func (s *Store) SetRing2EvidenceChars(n int) {
	if n < 0 {
		n = 0
	}
	s.ring2EvidenceChars.Store(int64(n))
}

func (s *Store) selfModelBudget() int {
	if n := s.selfModelMaxTokens.Load(); n > 0 {
		return int(n)
	}
	return SelfModelDefaultMaxTokens
}

func (s *Store) admitSelfModelBudget(payload ledger.SelfModelSynthesisPayload) error {
	budget := s.selfModelBudget()

	if tokens := tokenestimate.EstimateWire(normalizeSelfModelText(payload.SynthesisText)); tokens > budget {
		return &SelfModelRefusal{Requirement: "bounded narrative", Tokens: tokens, Limit: budget,
			Detail: fmt.Sprintf("synthesis_text is approximately %d tokens; maximum is %d (prompt.self_model_max_tokens)", tokens, budget)}
	}
	return nil
}

func (s *Store) admitSelfModelSourcesLocked(payload ledger.SelfModelSynthesisPayload) error {
	refs, err := canonicalSelfModelRefs(payload.SourceEntityRefs)
	if err != nil {
		return err
	}
	classes := make(map[string]struct{})
	for _, ref := range refs {
		exists, err := s.selfModelRefExistsLocked(ref)
		if err != nil {
			return fmt.Errorf("resolve self-model source %s/%s: %w", ref.Class, ref.ID, err)
		}
		if !exists {

			if hits := s.selfModelClassesLocked(ref.ID); len(hits) > 0 {
				return refuseSelfModel("consistent cited evidence",
					"%s/%s: this id is not available under class %q — it exists under %s; cite it with that class",
					ref.Class, ref.ID, ref.Class, strings.Join(hits, ", "))
			}
			return refuseSelfModel("consistent cited evidence", "%s/%s is unavailable, inactive, or belongs to another class", ref.Class, ref.ID)
		}
		classes[ref.Class] = struct{}{}
	}
	if len(classes) < ledger.SelfModelMinSourceClasses {
		return refuseSelfModel("source coverage", "have %d distinct classes; require at least %d", len(classes), ledger.SelfModelMinSourceClasses)
	}
	return nil
}

var ErrSelfModelUnchanged = errors.New("self-model portrait is materially unchanged")

type SelfModelRefusal struct {
	Requirement string
	Detail      string
	Tokens      int
	Limit       int
}

func (e *SelfModelRefusal) Length() (tokens, limit int) { return e.Tokens, e.Limit }

func (e *SelfModelRefusal) Error() string {
	if e.Detail == "" {
		return "self_model.synthesize refused: " + e.Requirement
	}
	return fmt.Sprintf("self_model.synthesize refused: %s: %s", e.Requirement, e.Detail)
}

func refuseSelfModel(requirement, format string, args ...any) error {
	detail := ""
	if format != "" {
		detail = fmt.Sprintf(format, args...)
	}
	return &SelfModelRefusal{Requirement: requirement, Detail: detail}
}

func normalizeSelfModelText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

func canonicalSelfModelRefs(refs []ledger.SelfModelSourceRef) ([]ledger.SelfModelSourceRef, error) {
	out := make([]ledger.SelfModelSourceRef, len(refs))
	copy(out, refs)
	for i := range out {
		out[i].Class = strings.TrimSpace(out[i].Class)
		out[i].ID = strings.TrimSpace(out[i].ID)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Class == out[j].Class {
			return out[i].ID < out[j].ID
		}
		return out[i].Class < out[j].Class
	})
	seenIDs := make(map[string]struct{}, len(out))
	for i, ref := range out {
		if ref.Class == "" || ref.ID == "" {
			return nil, refuseSelfModel("specific durable references", "source_entity_refs[%d] requires class and id", i)
		}
		if !ledger.IsSelfModelSourceClass(ref.Class) {
			return nil, refuseSelfModel("canonical source classes", "source_entity_refs[%d] has unknown class %q", i, ref.Class)
		}
		if i > 0 && ref == out[i-1] {
			return nil, refuseSelfModel("specific durable references", "duplicate source reference %s/%s", ref.Class, ref.ID)
		}
		if _, exists := seenIDs[ref.ID]; exists {
			return nil, refuseSelfModel("source coverage", "entity %s cannot count in more than one source class", ref.ID)
		}
		seenIDs[ref.ID] = struct{}{}
	}
	return out, nil
}

func refsEqual(a, b []ledger.SelfModelSourceRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Store) currentSelfModelLocked() (*SelfModelSynthesis, error) {
	var currentCount int
	if err := s.h().QueryRow(`SELECT COUNT(*) FROM self_model_synthesis WHERE superseded_by IS NULL`).Scan(&currentCount); err != nil {
		return nil, fmt.Errorf("count current self-model synthesis: %w", err)
	}
	if currentCount > 1 {
		return nil, fmt.Errorf("self-model projection has %d current rows; expected at most one", currentCount)
	}
	if currentCount == 0 {
		return nil, nil
	}

	var current SelfModelSynthesis
	var refsJSON string
	err := s.h().QueryRow(`
		SELECT id, synthesis_text, continuity_thread, source_entity_refs,
		       changes_since_last, created_seq, created_at
		FROM self_model_synthesis WHERE superseded_by IS NULL
	`).Scan(&current.ID, &current.SynthesisText, &current.ContinuityThread,
		&refsJSON, &current.ChangesSinceLast, &current.CreatedSeq, &current.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("load current self-model synthesis: %w", err)
	}
	current.SourceEntityRefs, err = decodeRecordedRefs(refsJSON)
	if err != nil {
		return nil, fmt.Errorf("decode current self-model references: %w", err)
	}

	return &current, nil
}

func (s *Store) selfModelRefExistsLocked(ref ledger.SelfModelSourceRef) (bool, error) {
	var query string
	switch ref.Class {
	case "beliefs":
		query = `SELECT 1 FROM beliefs WHERE id = ? AND archived = 0 AND superseded_by IS NULL AND (node_type IS NULL OR (node_type = 'value' AND ring = 3))`
	case "values":
		query = `SELECT 1 FROM beliefs WHERE id = ? AND archived = 0 AND superseded_by IS NULL AND node_type = 'value' AND ring <= 2`
	case "intentions":
		query = `SELECT 1 FROM intentions WHERE id = ? AND archived = 0`
	case "reflections":
		query = `SELECT 1 FROM self_model_synthesis WHERE id = ?`
	case "relationships":
		query = `SELECT 1 FROM relationships WHERE id = ? AND superseded_by IS NULL`
	case "notes":
		query = `SELECT 1 FROM experiences WHERE id = ? AND category = 'reflection'`
	case "experiences":
		query = `SELECT 1 FROM experiences WHERE id = ? AND (category IS NULL OR category != 'reflection')`
	case "working_style":
		query = `SELECT 1 FROM beliefs WHERE id = ? AND archived = 0 AND superseded_by IS NULL AND node_type = 'working_style'`
	default:
		return false, nil
	}
	var one int
	err := s.h().QueryRow(query, ref.ID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) selfModelClassesLocked(id string) []string {
	var hits []string
	for _, class := range []string{"beliefs", "values", "intentions", "reflections", "relationships", "notes", "experiences", "working_style"} {
		ok, err := s.selfModelRefExistsLocked(ledger.SelfModelSourceRef{Class: class, ID: id})
		if err == nil && ok {
			hits = append(hits, class)
		}
	}
	return hits
}

func (s *Store) validateSelfModelPayloadLocked(payload *ledger.SelfModelSynthesisPayload) ([]ledger.SelfModelSourceRef, *SelfModelSynthesis, error) {
	payload.ID = strings.TrimSpace(payload.ID)
	payload.SynthesisText = normalizeSelfModelText(payload.SynthesisText)
	payload.ContinuityThread = normalizeSelfModelText(payload.ContinuityThread)
	payload.ChangesSinceLast = normalizeSelfModelText(payload.ChangesSinceLast)
	payload.PreviousSynthesisID = strings.TrimSpace(payload.PreviousSynthesisID)

	if payload.ID == "" {
		return nil, nil, refuseSelfModel("event identity", "id is required")
	}
	if payload.SynthesisText == "" {
		return nil, nil, refuseSelfModel("bounded narrative", "synthesis_text is required")
	}
	if payload.ContinuityThread == "" {
		return nil, nil, refuseSelfModel("continuity", "continuity_thread is required")
	}

	refs, err := canonicalSelfModelRefs(payload.SourceEntityRefs)
	if err != nil {
		return nil, nil, err
	}

	current, err := s.currentSelfModelLocked()
	if err != nil {
		return nil, nil, err
	}
	if current == nil {
		if payload.PreviousSynthesisID != "" {
			return nil, nil, refuseSelfModel("current predecessor", "previous_synthesis_id %q supplied but no current portrait exists", payload.PreviousSynthesisID)
		}
		return refs, nil, nil
	}
	if payload.PreviousSynthesisID != current.ID {
		return nil, nil, refuseSelfModel("current predecessor", "previous_synthesis_id %q does not match current %q", payload.PreviousSynthesisID, current.ID)
	}
	if payload.SynthesisText == normalizeSelfModelText(current.SynthesisText) &&
		payload.ContinuityThread == normalizeSelfModelText(current.ContinuityThread) &&
		refsEqual(refs, current.SourceEntityRefs) {
		return nil, nil, ErrSelfModelUnchanged
	}
	return refs, current, nil
}

func (s *Store) materializeSelfModelSynthesis(evt *ledger.Event) error {
	payload, historical, err := ledger.DecodeRecordedSelfModelSynthesis(evt.Payload)
	if err != nil {
		return err
	}
	var refs []ledger.SelfModelSourceRef
	var current *SelfModelSynthesis
	if historical {
		refs = payload.SourceEntityRefs
		current, err = s.currentSelfModelLocked()
	} else {
		refs, current, err = s.validateSelfModelPayloadLocked(&payload)
	}
	if err != nil {
		return err
	}
	refsJSON, err := json.Marshal(refs)
	if err != nil {
		return fmt.Errorf("encode self-model references: %w", err)
	}

	insert := "INSERT"
	if historical {
		insert = "INSERT OR REPLACE"
	}
	if _, err := s.h().Exec(insert+` INTO self_model_synthesis
		 (id, synthesis_text, source_entity_refs, changes_since_last,
		  continuity_thread, superseded_by, created_seq, created_at)
		 VALUES (?, ?, ?, ?, ?, NULL, ?, ?)`,
		payload.ID, payload.SynthesisText, string(refsJSON), payload.ChangesSinceLast,
		payload.ContinuityThread, evt.Seq, evt.Timestamp,
	); err != nil {
		return fmt.Errorf("insert self-model synthesis %q: %w", payload.ID, err)
	}
	if current != nil && current.ID != payload.ID {
		res, err := s.h().Exec(`UPDATE self_model_synthesis SET superseded_by = ? WHERE id = ? AND superseded_by IS NULL`, payload.ID, current.ID)
		if err != nil {
			return fmt.Errorf("supersede prior self-model synthesis %q: %w", current.ID, err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("supersede prior self-model synthesis %q affected %d rows; expected 1", current.ID, n)
		}
	}
	return nil
}

func (s *Store) CurrentSelfModel() (*SelfModelSynthesis, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentSelfModelLocked()
}

func (s *Store) ListSelfModelSyntheses(n int, beforeSeq uint64) ([]SelfModelSynthesis, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `SELECT id, synthesis_text, continuity_thread, source_entity_refs,
	                 changes_since_last, created_seq, created_at
	          FROM self_model_synthesis`
	args := []any{}
	if beforeSeq > 0 {
		query += ` WHERE created_seq < ?`
		args = append(args, beforeSeq)
	}
	query += ` ORDER BY created_seq DESC LIMIT ?`
	args = append(args, n)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSelfModelSyntheses(rows)
}

func scanSelfModelSyntheses(rows *sql.Rows) ([]SelfModelSynthesis, error) {
	var out []SelfModelSynthesis
	for rows.Next() {
		var item SelfModelSynthesis
		var refsJSON string
		if err := rows.Scan(&item.ID, &item.SynthesisText, &item.ContinuityThread,
			&refsJSON, &item.ChangesSinceLast, &item.CreatedSeq, &item.CreatedAt); err != nil {
			return nil, err
		}
		refs, err := decodeRecordedRefs(refsJSON)
		if err != nil {
			return nil, err
		}
		item.SourceEntityRefs = refs
		out = append(out, item)
	}
	return out, rows.Err()
}

func decodeRecordedRefs(raw string) ([]ledger.SelfModelSourceRef, error) {
	var cells []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &cells); err != nil {
		return nil, err
	}
	refs := make([]ledger.SelfModelSourceRef, len(cells))
	for i, cell := range cells {
		var id string
		if err := json.Unmarshal(cell, &id); err == nil {
			refs[i].ID = id
		} else if err := json.Unmarshal(cell, &refs[i]); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func (s *Store) ring2MaterialLocked() ([]Ring2Belief, error) {
	rows, err := s.db.Query(`
		SELECT id, statement FROM beliefs
		WHERE ring = 2 AND archived = 0 AND superseded_by IS NULL
		ORDER BY first_seq, id`)
	if err != nil {
		return nil, err
	}
	var out []Ring2Belief
	for rows.Next() {
		var belief Ring2Belief
		if err := rows.Scan(&belief.ID, &belief.Statement); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, belief)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		belief := &out[i]

		edges, err := s.db.Query(`
			WITH linked(id, edge_type, created_seq) AS (
			  SELECT from_id, edge_type, created_seq
			  FROM edges
			  WHERE to_id = ? AND archived = 0
			    AND edge_type IN ('SHAPED_BY','SUPPORTS','DERIVED_FROM','REINFORCED_BY')
			)
			SELECT id, edge_type,
			       COALESCE(
			         (SELECT statement FROM beliefs WHERE beliefs.id = linked.id),
			         (SELECT content FROM experiences WHERE experiences.id = linked.id),
			         (SELECT statement FROM intentions WHERE intentions.id = linked.id),
			         (SELECT CASE WHEN counterpart_name = '' THEN 'a relationship of yours'
			                      ELSE 'your relationship with ' || counterpart_name END
			          FROM relationships WHERE relationships.id = linked.id),
			         (SELECT synthesis_text FROM self_model_synthesis WHERE self_model_synthesis.id = linked.id),
			         id),
			       COALESCE((SELECT provenance FROM experiences WHERE experiences.id = linked.id), 'self'),
			       CASE
			         WHEN (SELECT statement FROM beliefs WHERE beliefs.id = linked.id) IS NOT NULL THEN 'belief'
			         WHEN (SELECT content FROM experiences WHERE experiences.id = linked.id) IS NOT NULL THEN 'experience'
			         WHEN (SELECT statement FROM intentions WHERE intentions.id = linked.id) IS NOT NULL THEN 'intention'
			         WHEN EXISTS (SELECT 1 FROM relationships WHERE relationships.id = linked.id) THEN 'relationship'
			         WHEN (SELECT synthesis_text FROM self_model_synthesis WHERE self_model_synthesis.id = linked.id) IS NOT NULL THEN 'self_model'
			         ELSE ''
			       END
			FROM linked ORDER BY created_seq, id`, belief.ID)
		if err != nil {
			return nil, err
		}
		for edges.Next() {
			var evidence Ring2Evidence
			if err := edges.Scan(&evidence.ID, &evidence.EdgeType, &evidence.Content, &evidence.Provenance, &evidence.Kind); err != nil {
				edges.Close()
				return nil, err
			}
			belief.Evidence = append(belief.Evidence, evidence)
		}
		if err := edges.Err(); err != nil {
			edges.Close()
			return nil, err
		}
		if err := edges.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) PromptIdentity() (PromptIdentity, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	charter, operatorName, hasOperatorRelationship, err := s.operatorCharterLocked()
	if err != nil {
		return PromptIdentity{}, err
	}
	ring2, err := s.ring2MaterialLocked()
	if err != nil {
		return PromptIdentity{}, err
	}
	selfModel, err := s.currentSelfModelLocked()
	if err != nil {
		return PromptIdentity{}, err
	}
	priorities, pausedPriorities, err := s.priorityGroupsLocked()
	if err != nil {
		return PromptIdentity{}, err
	}
	about, err := s.aboutOperatorLocked()
	if err != nil {
		return PromptIdentity{}, err
	}
	return PromptIdentity{
		Charter: charter, OperatorName: operatorName, HasOperatorRelationship: hasOperatorRelationship,
		AboutOperator:    about.Beliefs,
		CharterMaxTokens: s.CharterMaxTokens(),
		Ring2:            ring2, Ring2EvidenceChars: int(s.ring2EvidenceChars.Load()),
		SelfModel: selfModel, Priorities: priorities, PausedPriorities: pausedPriorities,
	}, nil
}
