package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const BeliefPromotionRule = "belief.promote adopts a belief into Ring 2 once it stands confirmed: at least three distinct experiences or beliefs support it by edges into it, they rest on at least three distinct origins (a belief counts as what it rests on in turn; a dream's note counts with the experiences its dream read, and as one origin only when none of them is counted; so one event said three ways is one), and no contradiction stands against it; recall source=standing with the belief's id shows its standing and what it rests on."

const OperatorWordRule = "relationship.upsert with your operator cites your primary human operator's own latest word as their affirmation of the charter; the host stamps that word and you do not choose it. A word they typed stands. A word they spoke stands only when the speech engine identified its speaker as them (a voice matched to the speaker UUID they named as their own) and they confirmed in their page that the words are theirs; until they have, the act is refused and their page shows them the words to confirm. Any other voice, another person's or another identity's among them, is not their word: the act is refused and no earlier word is cited in its place."

var outcomeForm = regexp.MustCompile(`^(served|partial|unserved):\s*\S.*`)

func HasOutcomeVerdict(s string) bool { return outcomeForm.MatchString(s) }

type commitStore interface {
	EvidenceOriginKind(id string) (string, error)
	FindBeliefByStatement(statement, excludeID string) (string, error)
	StandingReportFor(id string) (*store.StandingReport, error)
	LatestOperatorWord() (*store.ConversationTurn, error)
	RelationshipAsHeld(id string) (*store.Relationship, bool, error)
	TurnAnnotations(kind string, seqs []uint64) (map[uint64]string, error)
	AddOutboxNoticeOnce(id, toRole, toIdentity, content string, seq *uint64) (bool, error)
	EntityExists(id string) (bool, error)
	GetBelief(id string) (*store.Belief, error)
}

var relIDPattern = regexp.MustCompile(`^rel_[a-z0-9][a-z0-9_-]{7,63}$`)

func selfModelCommitPayload(args map[string]any) (ledger.SelfModelSynthesisPayload, error) {
	wire := map[string]any{}
	for key, value := range args {
		if key != "variant" && key != "ring" {
			wire[key] = value
		}
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return ledger.SelfModelSynthesisPayload{}, fmt.Errorf("encode self_model.synthesize arguments: %w", err)
	}
	return ledger.DecodeSelfModelSynthesisPayload(raw)
}

func requireEvidenceDeclared(variant string, args map[string]any) error {
	if _, hasEvidence := args["evidence_refs"]; !hasEvidence {
		return fmt.Errorf("%s requires evidence_refs[] naming real experiences or beliefs", variant)
	}
	return nil
}

func (e *Engine) prepareBeliefOrigins(args map[string]any) error {
	if _, hasNone := args["evidence"]; hasNone {
		return fmt.Errorf("evidence is not a belief origin; use evidence_refs[] naming real experiences or beliefs")
	}
	var ids []string
	switch v := args["evidence_refs"].(type) {
	case []any:
		for _, item := range v {
			id, ok := item.(string)
			if !ok {
				return fmt.Errorf("evidence_refs must contain only source ids")
			}
			ids = append(ids, strings.TrimSpace(id))
		}
	case string:
		for _, id := range strings.Split(v, ",") {
			ids = append(ids, strings.TrimSpace(id))
		}
	default:
		return fmt.Errorf("evidence_refs must be an array of source ids")
	}
	if len(ids) == 0 {
		return fmt.Errorf("a belief needs at least one evidence source")
	}
	beliefID, _ := args["id"].(string)
	seen := map[string]bool{}
	origins := make([]map[string]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || id == "none" || id == beliefID {
			return apart(rejectf("evidence_refs", "an evidence source is empty, none, or the belief itself, which is not allowed"), evidenceSource, id)
		}
		if seen[id] {
			return apart(rejectf("evidence_refs", "an evidence source is given twice"), evidenceSource, id)
		}
		seen[id] = true
		kind, err := e.store.EvidenceOriginKind(id)
		if err != nil {
			return err
		}
		origins = append(origins, map[string]string{"kind": kind, "id": id})
	}
	args["origin_refs"] = origins
	return nil
}

type ring1CommitContext struct {
	word                                  *store.ConversationTurn
	id, role, name, charter, identityName string
}

type commitPlan struct {
	eventType  ledger.EventType
	targetRing int
	ring1      ring1CommitContext
}

func (e *Engine) verbCommit(ctx context.Context, args map[string]any) (string, error) {

	if v, _ := args["variant"].(string); v == "skill.propose" {
		return e.verbSkill(ctx, withAction(args, "propose"))
	}
	if e.inSafeMode() {
		return "", e.refusedHeld("commit")
	}
	variant, _ := args["variant"].(string)
	if variant == "" {
		return "", fmt.Errorf("commit requires variant")
	}

	plan, err := e.prepareCommitVariant(variant, args)
	if err != nil {
		return "", err
	}
	if err := ring.CheckGate(ring.RingLevel(plan.targetRing)); err != nil {
		return "", err
	}

	payload, err := e.prepareCommitPayload(variant, plan.targetRing, args)
	if err != nil {
		return "", err
	}
	evt, err := e.append(ctx, plan.eventType, plan.targetRing, payload)
	if errors.Is(err, store.ErrSelfModelUnchanged) {
		return "No change: the current self-model already has the same portrait, continuity, and grounding", nil
	}
	if err != nil {
		return "", err
	}
	if plan.ring1.word != nil {
		return e.finishRing1Commit(variant, evt.Seq, plan.ring1), nil
	}
	return fmt.Sprintf("Committed: %s (seq %d)", variant, evt.Seq), nil
}

func (e *Engine) prepareCommitVariant(variant string, args map[string]any) (commitPlan, error) {
	switch variant {
	case "belief.upsert":
		return commitPlan{eventType: ledger.EventBeliefUpsert, targetRing: 3}, e.prepareBeliefUpsert(args)
	case "belief.promote":
		return commitPlan{eventType: ledger.EventBeliefPromote, targetRing: 2}, e.prepareBeliefPromote(args)
	case "belief.attest":

		return commitPlan{}, rejectf("commit.variant", "no effect — belief.attest was removed: attest via note (testimony) or edge.create (evidence)")
	case "relationship.upsert":
		ring1, err := e.prepareRelationshipUpsert(args)
		return commitPlan{eventType: ledger.EventRelationshipUpsert, targetRing: 1, ring1: ring1}, err
	case "self_model.synthesize":
		return commitPlan{eventType: ledger.EventSelfModelSynthesize, targetRing: 3}, nil
	case "edge.create":
		return commitPlan{eventType: ledger.EventEdgeCreate, targetRing: 3}, e.prepareEdgeCreate(args)
	case "intention.create":
		if stmt, _ := args["statement"].(string); stmt == "" {
			return commitPlan{}, fmt.Errorf("intention.create requires statement")
		}
		return commitPlan{eventType: ledger.EventIntentionCreate, targetRing: 3}, nil
	case "intention.state_change":
		return commitPlan{eventType: ledger.EventIntentionStateChange, targetRing: 3}, prepareIntentionStateChange(args)
	case "commitment.promised":
		return commitPlan{eventType: ledger.EventCommitmentPromised, targetRing: 3}, e.prepareCommitmentPromised(args)
	case "commitment.state_change":
		state, _ := args["state"].(string)
		valid := map[string]bool{"promised": true, "in_progress": true, "completed": true, "abandoned": true, "repaired": true}
		if !valid[state] {
			return commitPlan{}, fmt.Errorf("commitment.state_change requires state: promised|in_progress|completed|abandoned|repaired")
		}
		return commitPlan{eventType: ledger.EventCommitmentStateChange, targetRing: 3}, nil
	case "working_style.upsert":
		return commitPlan{eventType: ledger.EventWorkingStyleUpsert, targetRing: 3}, prepareWorkingStyleUpsert(args)
	case "belief.archive":
		return commitPlan{eventType: ledger.EventBeliefArchive, targetRing: 3}, nil
	case "belief.supersede":
		if _, ok := args["old_id"]; !ok {
			return commitPlan{}, fmt.Errorf("belief.supersede requires old_id and new_id")
		}
		if _, ok := args["new_id"]; !ok {
			return commitPlan{}, fmt.Errorf("belief.supersede requires old_id and new_id")
		}
		return commitPlan{eventType: ledger.EventBeliefSupersede, targetRing: 3}, nil
	case "edge.archive":
		return commitPlan{eventType: ledger.EventEdgeArchive, targetRing: 3}, nil
	default:
		return commitPlan{}, errors.New("unknown commit variant")
	}
}

func (e *Engine) prepareBeliefUpsert(args map[string]any) error {

	if err := requireEvidenceDeclared("belief.upsert", args); err != nil {
		return err
	}
	if err := statedConfidence(args); err != nil {
		return err
	}

	stmt, _ := args["statement"].(string)
	bid, _ := args["id"].(string)
	if stmt == "" {
		return nil
	}

	dupID, err := e.store.FindBeliefByStatement(stmt, bid)
	if err != nil {
		return fmt.Errorf("the duplicate check could not run, so nothing was minted: %w", err)
	}
	if dupID != "" {
		return fmt.Errorf("a live belief already states exactly this (%s). Add evidence to it or supersede it; a duplicate cannot be minted", dupID)
	}
	return nil
}

func (e *Engine) prepareBeliefPromote(args map[string]any) error {

	promoteID, _ := args["id"].(string)
	if promoteID == "" {
		return fmt.Errorf("belief.promote requires id")
	}
	rep, err := e.store.StandingReportFor(promoteID)
	if err != nil {
		return fmt.Errorf("belief.promote to Ring 2 refused: the belief's standing cannot be proven (%v) — the evidence graph must be readable to promote", err)
	}
	if rep.Eligible {
		return nil
	}
	contradiction := "no live contradiction"
	if rep.Contradicted {
		contradiction = "a live contradiction"
	}

	origins := ""
	if rep.DistinctSources >= 3 {
		origins = fmt.Sprintf(" resting on %d origin(s)", rep.DistinctOrigins)
		if rep.OriginsUnopened > 0 {
			origins += fmt.Sprintf(" found (the walk of origins left %d source(s) unopened, which are not counted)", rep.OriginsUnopened)
		}
	}
	return fmt.Errorf("belief.promote to Ring 2 refused: the belief has standing %q — the evidence graph holds %d distinct qualifying source(s)%s, %s. Ring 2 requires confirmed: at least 3 distinct experiences or beliefs that support it, linked to it, resting on at least 3 distinct origins, and no live contradiction. Link what it does rest on (note with supports, or edge.create SUPPORTS from the source) and promote when it is confirmed; an edge is never made to meet the count", rep.Standing, rep.DistinctSources, origins, contradiction)
}

func (e *Engine) prepareRelationshipUpsert(args map[string]any) (ring1CommitContext, error) {

	relID, _ := args["id"].(string)
	if relID == "" {
		return ring1CommitContext{}, fmt.Errorf("relationship.upsert requires an explicit id — the operator's affirmation cites it")
	}
	if !relIDPattern.MatchString(relID) {
		return ring1CommitContext{}, errors.New("relationship.upsert id rejected: mint an id matching rel_[a-z0-9][a-z0-9_-]{7,} — ids must be unambiguous and greppable")
	}

	role, identityName, nameOnly, err := e.validateRelationshipUpsert(relID, args)
	if err != nil {
		return ring1CommitContext{}, err
	}
	turn, err := e.resolveOperatorAffirmation()
	if err != nil {
		return ring1CommitContext{}, err
	}
	args["operator_approval_excerpt"] = turn.Content
	args["operator_approval_turn"] = turn.TurnSeq

	if err := e.stampAutonomyApproval(relID, args, nameOnly); err != nil {
		return ring1CommitContext{}, err
	}
	args["approval_basis"] = "conversation_turn"
	stampRelationshipIdentityName(args, identityName, turn)
	name, _ := args["counterpart_name"].(string)
	charter, _ := args["charter_text"].(string)
	return ring1CommitContext{word: turn, id: relID, role: role, name: name, charter: charter, identityName: identityName}, nil
}

func (e *Engine) resolveOperatorAffirmation() (*store.ConversationTurn, error) {

	turn, err := e.store.LatestOperatorWord()
	var unidentified *store.UnidentifiedSpeechError
	if errors.As(err, &unidentified) {
		return nil, fmt.Errorf("Ring 1 requires the operator's own word, and the latest words under their name cannot stand as it: %v. A spoken word is cited only when the speech engine identified its speaker as your primary human operator: a voice matched to the speaker UUID they named as their own. Ask them to type their affirmation, then record it", err)
	}
	var unconfirmed *store.UnconfirmedSpeechError
	if errors.As(err, &unconfirmed) {
		if e.confirmWord == nil {
			return nil, fmt.Errorf("Ring 1 requires the operator's own word, and the latest words under their name cannot stand as it yet: %v. A spoken word is cited once they confirm in their page that it is theirs, and no page can ask them here. Ask them to type their affirmation, then record it", err)
		}
		if cerr := e.confirmWord(unconfirmed.TurnSeq); cerr != nil {
			return nil, fmt.Errorf("Ring 1 requires the operator's own word, and the latest words under their name cannot stand as it yet: %v. A spoken word is cited once they confirm in their page that it is theirs, and the card that asks them could not be put on their page (%v). Ask them to type their affirmation, then record it", err, cerr)
		}
		return nil, fmt.Errorf("Ring 1 requires the operator's own word, and the latest words under their name cannot stand as it yet: %v. A spoken word is cited once they confirm in their page that it is theirs: a card on their page now shows them those words to confirm. Record the change again once they have confirmed; if they answer no, ask them to type their affirmation", err)
	}
	if err != nil {
		return nil, fmt.Errorf("ring 1 authority check failed: %w", err)
	}
	if turn == nil {
		return nil, fmt.Errorf("Ring 1 requires the operator's own word — no turn they typed or spoke to you is on record (the room's speech, grades, the buttons they press on your questions and the host's lines do not count); say the change to them and wait for their reply")
	}
	return turn, nil
}

func (e *Engine) prepareEdgeCreate(args map[string]any) error {
	validEdges := map[string]bool{
		"DERIVED_FROM": true, "SUPPORTS": true, "CONTRADICTS": true,
		"SUPERSEDES": true, "REINFORCED_BY": true, "SHAPED_BY": true,
		"INTERPRETS": true,
	}
	et, _ := args["edge_type"].(string)
	if !validEdges[et] {
		return fmt.Errorf("edge.create requires edge_type from the canonical 7")
	}
	fromID, _ := args["from_id"].(string)
	toID, _ := args["to_id"].(string)
	if fromID == "" || toID == "" {
		return fmt.Errorf("edge.create requires from_id and to_id")
	}

	for _, id := range []string{fromID, toID} {
		exists, err := e.store.EntityExists(id)
		if err != nil {
			return fmt.Errorf("edge.create endpoint check: %w", err)
		}
		if !exists {
			return apart(rejectf("edge.endpoint", "edge.create refused: an endpoint is no entity in your record"), "endpoint id your call gave, quoted", id)
		}
	}
	return nil
}

func prepareIntentionStateChange(args map[string]any) error {
	if _, has := args["paused"]; has {
		return fmt.Errorf("intention.state_change: pass state: \"paused\" instead of a separate paused argument")
	}
	state, _ := args["state"].(string)
	valid := map[string]bool{"active": true, "paused": true, "completed": true, "abandoned": true}
	if !valid[state] {
		return fmt.Errorf("intention.state_change requires state: active|paused|completed|abandoned")
	}

	if state == "completed" || state == "abandoned" {
		outcome, _ := args["outcome"].(string)
		if !outcomeForm.MatchString(outcome) {
			return errors.New("this intention.state_change requires outcome — one line beginning served: | partial: | unserved: — your own verdict on whether the work served the intent, and what happened")
		}
	} else {

		if raw, has := args["outcome"]; has {
			if s, ok := raw.(string); !ok || strings.TrimSpace(s) != "" {
				return errors.New("this intention.state_change does not take an outcome — outcomes are recorded only when completing or abandoning")
			}
			delete(args, "outcome")
		}
	}
	if state == "paused" {
		id, _ := args["id"].(string)
		if id == "" {
			return fmt.Errorf("intention.state_change to \"paused\" requires id")
		}

		args["state"] = "active"
		args["paused"] = true
	}
	return nil
}

func (e *Engine) prepareCommitmentPromised(args map[string]any) error {
	if _, ok := args["counterpart_id"]; !ok {
		return fmt.Errorf("commitment.promised requires counterpart_id — a promise is TO someone")
	}
	if desc, _ := args["description"].(string); desc == "" {
		return fmt.Errorf("commitment.promised requires description")
	}
	counterpart, _ := args["counterpart_id"].(string)
	return e.counterpartRule(counterpart)
}

func prepareWorkingStyleUpsert(args map[string]any) error {
	if _, ok := args["content"]; !ok {
		if pos, ok2 := args["_positional"].(string); ok2 {
			args["content"] = pos
		}
	}

	delete(args, "_positional")
	if content, _ := args["content"].(string); content == "" {
		return fmt.Errorf("working_style.upsert requires content")
	}
	if err := requireEvidenceDeclared("working_style.upsert", args); err != nil {
		return err
	}

	args["statement"] = args["content"]

	return statedConfidence(args)
}

func (e *Engine) prepareCommitPayload(variant string, targetRing int, args map[string]any) (any, error) {
	if _, ok := args["id"]; !ok {
		args["id"] = "item_" + uuid.New().String()
	}
	if err := canonicalizeCommitRing(variant, targetRing, args); err != nil {
		return nil, err
	}
	if variant == "belief.upsert" || variant == "working_style.upsert" {
		if err := e.prepareBeliefOrigins(args); err != nil {
			return nil, err
		}
	}
	if variant == "self_model.synthesize" {
		return selfModelCommitPayload(args)
	}
	return args, nil
}

func canonicalizeCommitRing(variant string, targetRing int, args map[string]any) error {

	if r, ok := args["ring"]; ok {
		var rv int
		valid := false
		switch v := r.(type) {
		case int:
			rv, valid = v, true
		case float64:
			if v == math.Trunc(v) {
				rv, valid = int(v), true
			}
		}
		if !valid {
			return errors.New("ring must be an integer (rings are owner-derived, never invented)")
		}
		if rv != targetRing {
			return fmt.Errorf("ring is owner-derived: ring %d not valid for %s", rv, variant)
		}
		args["ring"] = rv
		return nil
	}

	if variant == "belief.promote" {
		return fmt.Errorf("belief.promote requires explicit ring (2 = self-model placement)")
	}
	args["ring"] = targetRing
	return nil
}

func (e *Engine) finishRing1Commit(variant string, seq uint64, ring1 ring1CommitContext) string {

	excerpt := excerptOf(ring1.word.Content, ring1ExcerptRunes)

	heard := e.heardAs(ring1.word.TurnSeq)

	role, name, theirCharter, listed, unread := ring1.role, ring1.name, false, false, ""
	rel, isRing1, err := e.store.RelationshipAsHeld(ring1.id)
	if err == nil && rel == nil {
		err = fmt.Errorf("none is held under that id")
	}
	if err != nil {
		unread = fmt.Sprintf(" The relationship as it now stands could not be read (%v): the name and the role are the entry's own, and it may be your charter.", err)
	} else {
		role, name, theirCharter = rel.CounterpartRole, rel.CounterpartName, isRing1
		listed = !isRing1 && rel.SupersededBy == ""
	}
	notice := ring1Notice(theirCharter, listed, role, name, ring1.id, seq, ring1.word.TurnSeq, excerpt, heard+unread, ring1.charter)
	result := fmt.Sprintf("Committed: %s (seq %d), citing the operator's words at turn %d as the affirmation: %q%s", variant, seq, ring1.word.TurnSeq, excerpt, heard)
	notice, result = appendRing1IdentityName(notice, result, ring1.identityName)
	if _, err := e.store.AddOutboxNoticeOnce(fmt.Sprintf("ring1_%d", seq), "operator", "", notice, &seq); err != nil {
		result += fmt.Sprintf("; the notice of it to the operator could not be written (%v): tell them yourself", err)
	}
	return result
}

func (e *Engine) heardAs(turnSeq uint64) string {
	notes, err := e.store.TurnAnnotations(store.AnnotationVoice, []uint64{turnSeq})
	if err != nil {
		return ""
	}
	var v struct {
		RecognizedText string `json:"recognized_text"`
		Corrections    int64  `json:"corrections"`
	}
	if json.Unmarshal([]byte(notes[turnSeq]), &v) != nil || v.Corrections < 1 || v.RecognizedText == "" {
		return ""
	}
	return fmt.Sprintf(" Those words were spoken, and %d correction rule(s) changed them before they were recorded; the recognizer heard: %q.", v.Corrections, excerptOf(v.RecognizedText, ring1ExcerptRunes))
}

func ring1Notice(theirCharter, listed bool, role, name, id string, seq, turn uint64, excerpt, heard, text string) string {
	named := "no name given"
	if name != "" {
		named = fmt.Sprintf("name %q", excerptOf(name, ring1ExcerptRunes))
	}
	what := fmt.Sprintf("their charter with you (%s, role %q; %s)", named, role, id)
	stands, whole := "the charter", "on the Identity page, under CHARTER — RING 1"
	if !theirCharter {

		with := "a counterpart they gave no name"
		if name != "" {
			with = fmt.Sprintf("%q", excerptOf(name, ring1ExcerptRunes))
		}
		what = fmt.Sprintf("a relationship with %s (role %q; %s)", with, role, id)
		stands, whole = "the relationship", fmt.Sprintf("record %d of the signed record", seq)
		if listed {
			whole = "on the Identity page, under OTHER RELATIONSHIPS — RING 1"
		}
	}
	return fmt.Sprintf("[ring 1] The identity recorded %s, citing your words at turn %d as your affirmation: %q.%s %s If those words were not your affirmation, say so: the record keeps the citation, and %s stands on your word alone.",
		what, turn, excerpt, heard, recordedText(text, whole), stands)
}

func recordedText(charter, whole string) string {
	if charter == "" {
		return "They recorded no text with it: any text this relationship already had stands."
	}
	first, lines := "", 0
	for _, line := range strings.Split(charter, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if lines == 0 {
				first = line
			}
			lines++
		}
	}
	if lines == 0 {
		first, lines = charter, 1
	}
	shown := excerptOf(first, ring1ExcerptRunes)
	if lines == 1 && shown == first {
		return fmt.Sprintf("They recorded: %q.", first)
	}
	part := fmt.Sprintf("the first line of %d", lines)
	if lines == 1 {
		part = fmt.Sprintf("the first %d characters", ring1ExcerptRunes)
	}
	return fmt.Sprintf("What they recorded begins: %q (%s, %d characters in all; the whole is %s).", shown, part, utf8.RuneCountInString(charter), whole)
}

const ring1ExcerptRunes = 240

func excerptOf(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func statedConfidence(args map[string]any) error {
	v, ok := args["confidence"]
	if !ok {
		return nil
	}
	var c float64
	switch n := v.(type) {
	case float64:
		c = n
	case float32:
		c = float64(n)
	case int:
		c = float64(n)
	case int64:
		c = float64(n)
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return fmt.Errorf("confidence must be a number from 0 to 1; leave it out when you do not state one, and nothing was recorded")
		}
		c = f
	default:
		return fmt.Errorf("confidence must be a number from 0 to 1; leave it out when you do not state one, and nothing was recorded")
	}
	if c < 0 || c > 1 || c != c {
		return errors.New("confidence must be a number from 0 to 1; nothing was recorded")
	}
	return nil
}

func (e *Engine) stampAutonomyApproval(relID string, args map[string]any, nameOnly bool) error {
	delete(args, "approval_digest")
	delete(args, "approval_press_turn")
	if nameOnly {
		return nil
	}
	if level, _ := args["autonomy_level"].(string); level != "" {
		digest := store.AutonomyApprovalDigest(relID, level)
		press, perr := e.store.LatestOperatorPress(digest)
		if perr != nil {
			return fmt.Errorf("the operator's press could not be read: %w", perr)
		}
		if press != nil {
			args["approval_digest"] = digest
			args["approval_press_turn"] = press.TurnSeq
		}
	}
	return nil
}

func (e *Engine) validateRelationshipUpsert(relID string, args map[string]any) (role, validName string, nameOnly bool, err error) {
	delete(args, "identity_name_record")
	var hasName bool
	if raw, ok := args["identity_name"]; ok {
		hasName = true
		str, isStr := raw.(string)
		if !isStr {
			return "", "", false, fmt.Errorf("identity_name must be a string")
		}
		validName, err = ledger.ValidateIdentityName(str)
		if err != nil {
			return "", "", false, err
		}
	}
	role, _ = args["counterpart_role"].(string)
	if role == "" {
		role = "operator"
	}
	var charter string
	if rawCharter, ok := args["charter_text"]; ok {
		s, okStr := rawCharter.(string)
		if !okStr {
			return "", "", false, fmt.Errorf("charter_text must be a string")
		}
		charter = s
	}
	hasCharter := strings.TrimSpace(charter) != ""
	if !hasName {
		if role == "operator" && !hasCharter {
			return "", "", false, fmt.Errorf("an operator relationship requires charter_text — the Ring 1 document you will read every turn. The operator's approval is evidence that you may hold this relationship; it is not the document. Write what the relationship IS, say it to them, and record it once they have affirmed it")
		}
		return role, "", false, nil
	}
	existing, isCurrentOp, err := e.store.RelationshipAsHeld(relID)
	if err != nil {
		return "", "", false, fmt.Errorf("read relationship %q: %w", relID, err)
	}
	effectiveRole := role
	if existing != nil {
		effectiveRole = existing.CounterpartRole
	}
	if effectiveRole != "operator" {
		return "", "", false, fmt.Errorf("identity_name requires the active operator relationship; %q is held as %q", relID, effectiveRole)
	}
	if existing != nil && (existing.SupersededBy != "" || !isCurrentOp) {
		return "", "", false, fmt.Errorf("identity_name requires the active operator relationship; %q is superseded", relID)
	}
	if !hasCharter {
		if existing == nil || !isCurrentOp || strings.TrimSpace(existing.CharterText) == "" {
			return "", "", false, fmt.Errorf("an operator relationship requires charter_text — the Ring 1 document you will read every turn. The operator's approval is evidence that you may hold this relationship; it is not the document. Write what the relationship IS, say it to them, and record it once they have affirmed it")
		}

		delete(args, "charter_text")

		if rawSup, ok := args["supersedes"]; ok {
			if sup, okStr := rawSup.(string); !okStr || sup != "" {
				return "", "", false, fmt.Errorf("a name-only update without charter_text cannot set supersedes; supply charter_text for operator succession")
			}
		}
		for _, field := range []struct {
			key, held string
		}{
			{"counterpart_name", existing.CounterpartName},
			{"counterpart_role", existing.CounterpartRole},
			{"trust_level", existing.TrustLevel},
			{"autonomy_level", existing.AutonomyLevel},
			{"relationship_type", existing.RelationshipType},
		} {
			if raw, ok := args[field.key]; ok {
				s, okStr := raw.(string)
				if !okStr {
					return "", "", false, fmt.Errorf("a name-only update without charter_text cannot change %s", field.key)
				}
				if s != "" && s != field.held {
					return "", "", false, fmt.Errorf("a name-only update without charter_text cannot change %s from %q to %q; supply charter_text to amend the relationship", field.key, field.held, s)
				}
			}
			if field.held != "" {
				args[field.key] = field.held
			}
		}
		return effectiveRole, validName, true, nil
	}
	return effectiveRole, validName, false, nil
}

func appendRing1IdentityName(notice, result, identityName string) (string, string) {
	if identityName == "" {
		return notice, result
	}
	sentence := fmt.Sprintf(" They recorded their name as %q.", identityName)
	const marker = " If those words were not your affirmation"
	if idx := strings.Index(notice, marker); idx >= 0 {
		notice = notice[:idx] + sentence + notice[idx:]
	} else {
		notice += sentence
	}
	result += fmt.Sprintf("; recorded identity name %q", identityName)
	return notice, result
}

func stampRelationshipIdentityName(args map[string]any, validName string, turn *store.ConversationTurn) {
	delete(args, "identity_name")
	if validName == "" || turn == nil {
		return
	}
	args["identity_name_record"] = map[string]any{
		"schema":  ledger.IdentityNameSchemaV1,
		"name":    validName,
		"turn":    turn.TurnSeq,
		"excerpt": turn.Content,
		"basis":   ledger.IdentityNameBasisConversationTurn,
	}
}
