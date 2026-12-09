package store

import (
	"database/sql"
	"errors"
	"fmt"
)

const (
	WebhookReplayClockFloorKey = "__clock_floor__"

	MaxWebhookDeliveriesPlugin = 2048
	MaxWebhookDeliveriesGlobal = 10000
)

var (
	ErrWebhookTimestampFuture = errors.New("webhook timestamp is beyond the allowed future skew")

	ErrWebhookTimestampStale = errors.New("webhook timestamp is outside the freshness window")

	ErrDuplicateWebhookDelivery = errors.New("webhook delivery already claimed")

	ErrWebhookReplayCapacity = errors.New("webhook replay store is at capacity")
)

func (s *Store) ClaimWebhookDelivery(pluginID, hookPath, deliveryKey string, tsSec, wallNowSec, maxSkewSec int64) error {
	if pluginID == "" || hookPath == "" || deliveryKey == "" || deliveryKey == WebhookReplayClockFloorKey {
		return fmt.Errorf("claim webhook delivery: invalid coordinates (%q, %q, %q)", pluginID, hookPath, deliveryKey)
	}
	if maxSkewSec <= 0 {
		return fmt.Errorf("claim webhook delivery: maxSkewSec must be positive (got %d)", maxSkewSec)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.w().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var floorSec int64
	err = tx.QueryRow(
		`SELECT expires_at FROM webhook_deliveries
		  WHERE plugin_id = '' AND hook_path = '' AND delivery_key = ?`,
		WebhookReplayClockFloorKey,
	).Scan(&floorSec)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read webhook replay clock floor: %w", err)
	}

	effectiveNow := wallNowSec
	if floorSec > effectiveNow {
		effectiveNow = floorSec
	}

	if tsSec > wallNowSec+maxSkewSec {
		return ErrWebhookTimestampFuture
	}
	if tsSec < effectiveNow-maxSkewSec {
		return ErrWebhookTimestampStale
	}

	if _, err := tx.Exec(
		`DELETE FROM webhook_deliveries
		  WHERE expires_at < ?
		    AND NOT (plugin_id = '' AND hook_path = '' AND delivery_key = ?)`,
		effectiveNow, WebhookReplayClockFloorKey,
	); err != nil {
		return fmt.Errorf("prune expired webhook deliveries: %w", err)
	}

	var existing int
	err = tx.QueryRow(
		`SELECT 1 FROM webhook_deliveries
		  WHERE plugin_id = ? AND hook_path = ? AND delivery_key = ?`,
		pluginID, hookPath, deliveryKey,
	).Scan(&existing)
	if err == nil {
		return ErrDuplicateWebhookDelivery
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check duplicate webhook delivery: %w", err)
	}

	var pluginCount int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM webhook_deliveries
		  WHERE plugin_id = ?
		    AND NOT (plugin_id = '' AND hook_path = '' AND delivery_key = ?)`,
		pluginID, WebhookReplayClockFloorKey,
	).Scan(&pluginCount); err != nil {
		return fmt.Errorf("count plugin webhook deliveries: %w", err)
	}
	if pluginCount >= MaxWebhookDeliveriesPlugin {
		return ErrWebhookReplayCapacity
	}

	var globalCount int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM webhook_deliveries
		  WHERE NOT (plugin_id = '' AND hook_path = '' AND delivery_key = ?)`,
		WebhookReplayClockFloorKey,
	).Scan(&globalCount); err != nil {
		return fmt.Errorf("count global webhook deliveries: %w", err)
	}
	if globalCount >= MaxWebhookDeliveriesGlobal {
		return ErrWebhookReplayCapacity
	}

	if effectiveNow > floorSec {
		if _, err := tx.Exec(
			`INSERT INTO webhook_deliveries (plugin_id, hook_path, delivery_key, expires_at)
			 VALUES ('', '', ?, ?)
			 ON CONFLICT(plugin_id, hook_path, delivery_key) DO UPDATE SET
			   expires_at = MAX(webhook_deliveries.expires_at, excluded.expires_at)`,
			WebhookReplayClockFloorKey, effectiveNow,
		); err != nil {
			return fmt.Errorf("advance webhook replay clock floor: %w", err)
		}
	}

	anchor := effectiveNow
	if tsSec > anchor {
		anchor = tsSec
	}
	expiresAt := anchor + maxSkewSec + 1

	if _, err := tx.Exec(
		`INSERT INTO webhook_deliveries (plugin_id, hook_path, delivery_key, expires_at)
		 VALUES (?, ?, ?, ?)`,
		pluginID, hookPath, deliveryKey, expiresAt,
	); err != nil {
		return fmt.Errorf("record webhook delivery claim: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit webhook delivery claim: %w", err)
	}
	return nil
}
