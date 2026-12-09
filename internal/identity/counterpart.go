package identity

import (
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type counterpartReader interface {
	RelationshipAsHeld(id string) (*store.Relationship, bool, error)
	CurrentOperatorRelationship() (*store.Relationship, error)
	OtherCurrentRelationships() ([]store.Relationship, error)
}

const counterpartListLimit = 5

func (e *Engine) counterpartRule(id string) error {
	r, ok := e.store.(counterpartReader)
	if !ok {
		return nil
	}
	rel, _, err := r.RelationshipAsHeld(id)
	if err != nil {
		return withCode("counterpart_id", err)
	}
	if rel != nil && rel.SupersededBy == "" {
		return nil
	}
	ring1, err := r.CurrentOperatorRelationship()
	if err != nil {
		return withCode("counterpart_id", err)
	}
	others, err := r.OtherCurrentRelationships()
	if err != nil {
		return withCode("counterpart_id", err)
	}

	var held []string
	total := len(others)
	if ring1 != nil {
		held = append(held, ring1.ID, ring1.CounterpartName, ring1.CounterpartRole)
		total++
	}
	for _, o := range others {
		if len(held) == 3*counterpartListLimit {
			break
		}
		held = append(held, o.ID, o.CounterpartName, o.CounterpartRole)
	}
	if total == 0 {
		return rejectf("counterpart_id", "counterpart_id names no relationship in your record, and you hold none yet; a promise is to someone you hold a relationship with.")
	}
	return apart(rejectf("counterpart_id", "counterpart_id names no relationship in your record. A promise is to someone you hold a relationship with; name them by its id. You hold %d.", total),
		"relationships you hold, quoted, each id then its name and role, your operator's first", held...)
}
