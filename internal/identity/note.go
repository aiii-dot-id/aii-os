package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"uuid"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type noteStore interface {
	FindExperienceByContent(content string) (string, error)
	GetTurnBySeq(seq uint64) (*store.ConversationTurn, error)
	EntityExists(id string) (bool, error)
}

const notedUnderTheOldName = "Noted, and kept out of DREAM and CONSOLIDATE. That argument is now called unmetabolized. It never hid a note: your operator reads every note."

func (e *Engine) verbNote(ctx context.Context, args map[string]any) (string, error) {
	if e.inSafeMode() {
		return "", e.refusedHeld("note")
	}
	content, _ := args["_positional"].(string)
	if content == "" {
		content, _ = args["content"].(string)
	}
	if content == "" {
		return "", fmt.Errorf("note requires content")
	}

	category, _ := args["category"].(string)

	unmetabolized, _ := args["unmetabolized"].(bool)
	askedPrivate, _ := args["private"].(bool)
	unmetabolized = unmetabolized || askedPrivate

	if ok, _ := args["duplicate_ok"].(bool); !ok {

		dupID, derr := e.store.FindExperienceByContent(content)
		if derr != nil {
			return "", fmt.Errorf("the duplicate check could not run, so nothing was noticed: %w", derr)
		}
		if dupID != "" {
			return "", fmt.Errorf("you have noticed exactly this before (%s). If it recurring is itself the observation, mint anyway with duplicate_ok: true — or reinforce what it supports (note with reinforces: <belief_id>)", dupID)
		}
	}
	expID := "exp_" + uuid.New().String()

	provenance := "self"
	var sourceTurn uint64
	var sourceURL string
	rawTurn, hasTurn := args["source_turn"]
	rawURL, hasURL := args["source_url"]
	if hasTurn && hasURL {
		return "", rejectf("note.source", "note takes source_turn OR source_url, not both — a note has one source; nothing was noted")
	}
	if hasTurn {
		st, ok := sourceTurnArg(rawTurn)
		if !ok {
			return "", rejectf("note.source_turn", "source_turn must be a positive whole number; nothing was noted")
		}
		sourceTurn = st
	}
	if hasURL {
		u, ok := rawURL.(string)
		if !ok || strings.TrimSpace(u) == "" {
			return "", rejectf("note.source_url", "source_url must be a non-empty URL string; nothing was noted")
		}
		sourceURL = u
	}
	switch {
	case sourceTurn > 0:
		turn, err := e.store.GetTurnBySeq(sourceTurn)
		if err != nil {
			return "", fmt.Errorf("source_turn lookup failed: %w", err)
		}
		if turn == nil {
			return "", withCode("note.source_turn", fmt.Errorf("source_turn %d cites no real turn — fabricated citations fail closed", sourceTurn))
		}
		if turn.Role != "operator" {
			return "", withCode("note.source_turn", fmt.Errorf("source_turn %d is %s-authored, not operator — operator provenance requires an operator turn", sourceTurn, turn.Role))
		}
		provenance = "operator"
	case sourceURL != "":
		if !e.hasRecentFetch(sourceURL) {
			return "", withCode("note.source_url", errors.New("the source_url given was not fetched this session — external provenance requires a real fetch (web_fetch it first)"))
		}
		provenance = "external"
	}

	payload := map[string]any{
		"id":         expID,
		"content":    content,
		"category":   category,
		"provenance": provenance,
	}
	if unmetabolized {
		payload["unmetabolized"] = true
	}
	if sourceTurn > 0 {
		payload["source_turn"] = sourceTurn
	}
	if provenance == "external" {
		payload["source_url"] = sourceURL
	}

	if cites, ok := args["cites"]; ok && cites != nil {
		payload["cites"] = cites
	}

	_, err := e.append(ctx, ledger.EventExperienceCreate, 3, payload)
	if err != nil {
		return "", err
	}

	var edgeRefusals []string
	mintOrRefuse := func(arg, beliefID, fromID, edgeType string) {
		if err := e.mintEvidenceEdge(ctx, beliefID, fromID, edgeType); errors.Is(err, errNoEndpoint) {
			edgeRefusals = append(edgeRefusals, arg+" names no entity in your record")
		} else if err != nil {
			edgeRefusals = append(edgeRefusals, fmt.Sprintf("%s: %v", arg, err))
		}
	}
	if supportsID, ok := args["supports"].(string); ok && supportsID != "" {
		mintOrRefuse("supports", supportsID, expID, "SUPPORTS")
	}
	if derivedID, ok := args["derived_from"].(string); ok && derivedID != "" {
		mintOrRefuse("derived_from", derivedID, expID, "DERIVED_FROM")
	}
	if reinforcedID, ok := args["reinforces"].(string); ok && reinforcedID != "" {
		mintOrRefuse("reinforces", reinforcedID, expID, "REINFORCED_BY")
	}
	if contradictsID, ok := args["contradicts"].(string); ok && contradictsID != "" {
		mintOrRefuse("contradicts", contradictsID, expID, "CONTRADICTS")
	}
	said := "Noted."
	if askedPrivate {
		said = notedUnderTheOldName
	}
	if len(edgeRefusals) > 0 {
		return fmt.Sprintf("%s Edge refusals: %s", said, strings.Join(edgeRefusals, "; ")), nil
	}
	return said, nil
}

func numArg(v any) (uint64, bool) {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return uint64(n), true
		}
	case int:
		if n > 0 {
			return uint64(n), true
		}
	case uint64:
		return n, true
	}
	return 0, false
}

const maxExactFloatUint = 1 << 53

func sourceTurnArg(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		return parsePositiveWholeJSONNumber(string(n))
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 1 && n <= maxExactFloatUint && math.Trunc(n) == n {
			return uint64(n), true
		}
	case int:
		if n > 0 {
			return uint64(n), true
		}
	case int64:
		if n > 0 {
			return uint64(n), true
		}
	case uint64:
		if n > 0 && n <= math.MaxInt64 {
			return n, true
		}
	}
	return 0, false
}

func parsePositiveWholeJSONNumber(s string) (uint64, bool) {
	if s == "" || s[0] == '-' || s[0] == '+' {
		return 0, false
	}
	mant, expStr := s, ""
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mant, expStr = s[:idx], s[idx+1:]
		if expStr == "" {
			return 0, false
		}
	}
	intPart, fracPart := mant, ""
	if dot := strings.IndexByte(mant, '.'); dot >= 0 {
		intPart, fracPart = mant[:dot], mant[dot+1:]
		if intPart == "" || fracPart == "" || strings.IndexByte(fracPart, '.') >= 0 {
			return 0, false
		}
	} else if intPart == "" {
		return 0, false
	}

	firstNZ, lastNZ := -1, -1
	var sig [20]byte
	sigLen := 0
	pos := 0
	scan := func(part string) bool {
		for i := 0; i < len(part); i++ {
			ch := part[i]
			if ch < '0' || ch > '9' {
				return false
			}
			if ch != '0' {
				if firstNZ < 0 {
					firstNZ = pos
				}
				lastNZ = pos
			}
			if firstNZ >= 0 && sigLen < len(sig) {
				sig[sigLen] = ch
				sigLen++
			}
			pos++
		}
		return true
	}
	if !scan(intPart) || !scan(fracPart) || firstNZ < 0 {
		return 0, false
	}
	span := lastNZ - firstNZ + 1

	var exp int64
	if expStr != "" {
		parsed, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil {
			return 0, false
		}
		exp = parsed
	}

	baseLast := int64(len(intPart)-1) - int64(lastNZ)
	if (exp > 0 && baseLast > math.MaxInt64-exp) || (exp < 0 && baseLast < math.MinInt64-exp) {
		return 0, false
	}
	scaleLast := baseLast + exp
	if scaleLast < 0 {
		return 0, false
	}
	if span > 19 || scaleLast > int64(19-span) {
		return 0, false
	}
	whole := string(sig[:span]) + strings.Repeat("0", int(scaleLast))
	n, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || n == 0 || n > math.MaxInt64 {
		return 0, false
	}
	return n, true
}

var errNoEndpoint = errors.New("an endpoint is no entity in your record")

func (e *Engine) mintEvidenceEdge(ctx context.Context, beliefID, fromID, edgeType string) error {
	if fromID == "" {
		return fmt.Errorf("empty source id")
	}
	for _, id := range []string{beliefID, fromID} {
		exists, err := e.store.EntityExists(id)
		if err != nil {
			return fmt.Errorf("endpoint check: %w", err)
		}
		if !exists {
			return errNoEndpoint
		}
	}
	edgeID := "edge_" + uuid.New().String()
	_, err := e.append(ctx, ledger.EventEdgeCreate, 3,
		map[string]string{
			"id":        edgeID,
			"from_id":   fromID,
			"to_id":     beliefID,
			"edge_type": edgeType,
		})
	return err
}
