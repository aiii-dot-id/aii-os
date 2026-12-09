package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

type SpendKind string

const (
	SpendTurn     SpendKind = "turn"
	SpendFacility SpendKind = "facility"
	SpendSubagent SpendKind = "subagent"
)

type SpendRow struct {
	TsMs                          int64
	Kind                          SpendKind
	Name                          string
	Provider, Model               string
	Calls                         int
	Known, Complete               bool
	Tokens, Input, Output, Cached int
}

func (s *Store) SpendSince(sinceMs int64) ([]SpendRow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	columns := `source, provider, model, rounds, total_tokens, prompt_tokens, completion_tokens, cached_prompt_tokens, silent_calls, unknown_attempts`
	if s.historicalTurnMetrics {

		columns = `NULL, NULL, NULL, rounds, NULL, NULL, NULL, NULL, NULL, NULL`
	}
	rows, err := s.db.Query(`SELECT ts_ms, `+columns+` FROM turn_metrics WHERE ts_ms >= ? ORDER BY ts_ms`, sinceMs)
	if err != nil {
		return nil, err
	}
	var out []SpendRow
	for rows.Next() {
		var r SpendRow
		var source, provider, model sql.NullString
		var total, input, output, cached, silent, unknown sql.NullInt64
		if err := rows.Scan(&r.TsMs, &source, &provider, &model, &r.Calls, &total, &input, &output, &cached, &silent, &unknown); err != nil {
			rows.Close()
			return nil, err
		}
		r.Kind = SpendTurn
		if name, ok := strings.CutPrefix(source.String, facilitySourcePrefix); ok {
			r.Kind, r.Name = SpendFacility, name
		}
		r.Provider, r.Model = provider.String, model.String
		r.setReportedTotal(total, silent, unknown)
		if r.Known {
			r.Input, r.Output, r.Cached = int(input.Int64), int(output.Int64), int(cached.Int64)
		}
		out = append(out, r)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	children, err := s.db.Query(`SELECT ts_ms, role, model, tokens FROM subagent_metrics WHERE ts_ms >= ? ORDER BY ts_ms`, sinceMs)
	if err != nil {
		return nil, err
	}
	defer children.Close()
	for children.Next() {
		r := SpendRow{Kind: SpendSubagent, Known: true}
		if err := children.Scan(&r.TsMs, &r.Name, &r.Model, &r.Tokens); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, children.Err()
}

func (r *SpendRow) setReportedTotal(total, silent, unknown sql.NullInt64) {
	r.Known = total.Valid && silent.Valid && unknown.Valid && (total.Int64 > 0 || (silent.Int64 == 0 && unknown.Int64 == 0))
	if r.Known {
		r.Tokens = int(total.Int64)
		r.Complete = r.Calls > 0 && silent.Int64 == 0 && unknown.Int64 == 0
	}
}

func (s *Store) SpendForTurns(ctx context.Context, ids []string) (map[string]SpendRow, error) {
	out := make(map[string]SpendRow)
	if len(ids) == 0 {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.readOnly {
		cols, err := s.liveColumns("turn_metrics")
		if err != nil {
			return nil, err
		}
		if !cols["turn_id"] {
			return out, nil
		}
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT turn_id, rounds, total_tokens, silent_calls, unknown_attempts
		FROM turn_metrics WHERE turn_id != '' AND turn_id IN (SELECT value FROM json_each(?))
		AND (source IS NULL OR source NOT LIKE 'facility:%')`, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var row SpendRow
		var total, silent, unknown sql.NullInt64
		if err := rows.Scan(&id, &row.Calls, &total, &silent, &unknown); err != nil {
			return nil, err
		}

		if _, exists := out[id]; exists {
			out[id] = SpendRow{Kind: SpendTurn}
			continue
		}
		row.Kind = SpendTurn
		row.setReportedTotal(total, silent, unknown)
		out[id] = row
	}
	return out, rows.Err()
}
