package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClaimWebhookDeliveryMonotonicExpiryAndBackwardClockStepAcrossRestart(t *testing.T) {
	t.Run("monotonic_clock_pruning_and_stale_rejection", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "aii.db")
		s, err := New(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		const skew int64 = 60

		if err := s.ClaimWebhookDelivery("org.p", "hook", "id:d1", 1000, 1000, skew); err != nil {
			t.Fatalf("initial claim failed: %v", err)
		}

		if err := s.ClaimWebhookDelivery("org.p", "hook", "id:d1", 1030, 1030, skew); !errors.Is(err, ErrDuplicateWebhookDelivery) {
			t.Fatalf("duplicate claim err = %v, want ErrDuplicateWebhookDelivery", err)
		}

		if err := s.ClaimWebhookDelivery("org.p", "hook", "id:future", 1100, 1030, skew); !errors.Is(err, ErrWebhookTimestampFuture) {
			t.Fatalf("future claim err = %v, want ErrWebhookTimestampFuture", err)
		}

		if err := s.ClaimWebhookDelivery("org.p", "hook", "id:stale", 900, 1030, skew); !errors.Is(err, ErrWebhookTimestampStale) {
			t.Fatalf("stale claim err = %v, want ErrWebhookTimestampStale", err)
		}

		if err := s.ClaimWebhookDelivery("org.p", "hook", "id:d2", 1062, 1062, skew); err != nil {
			t.Fatalf("second claim at t=1062 failed: %v", err)
		}

		var countD1 int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM webhook_deliveries WHERE delivery_key = 'id:d1'`).Scan(&countD1); err != nil {
			t.Fatal(err)
		}
		if countD1 != 0 {
			t.Fatalf("id:d1 was not pruned at t=1062 (count=%d)", countD1)
		}
		var floor int64
		if err := s.db.QueryRow(`SELECT expires_at FROM webhook_deliveries WHERE plugin_id = '' AND hook_path = '' AND delivery_key = ?`, WebhookReplayClockFloorKey).Scan(&floor); err != nil {
			t.Fatal(err)
		}
		if floor != 1062 {
			t.Fatalf("clock floor = %d, want 1062", floor)
		}

		if err := s.ClaimWebhookDelivery("org.p", "hook", "id:d1", 1000, 1062, skew); !errors.Is(err, ErrWebhookTimestampStale) {
			t.Fatalf("pruned delivery at t=1062 err = %v, want ErrWebhookTimestampStale", err)
		}
	})

	t.Run("backward_clock_step_across_restart_never_reopens_pruned_delivery", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "aii.db")
		s, err := New(dbPath)
		if err != nil {
			t.Fatal(err)
		}

		const skew int64 = 60
		if err := s.ClaimWebhookDelivery("org.p", "hook", "body:1000:abc", 1000, 1000, skew); err != nil {
			t.Fatal(err)
		}

		if err := s.ClaimWebhookDelivery("org.p", "hook", "body:1062:def", 1062, 1062, skew); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		s2, err := New(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer s2.Close()

		if err := s2.ClaimWebhookDelivery("org.p", "hook", "body:1000:abc", 1000, 1000, skew); !errors.Is(err, ErrWebhookTimestampStale) {
			t.Fatalf("backward clock step reopened pruned delivery: err = %v, want ErrWebhookTimestampStale", err)
		}

		if err := s2.ClaimWebhookDelivery("org.p", "hook", "body:1062:def", 1062, 1005, skew); !errors.Is(err, ErrDuplicateWebhookDelivery) {
			t.Fatalf("unexpired claim across backward clock step: err = %v, want ErrDuplicateWebhookDelivery", err)
		}
	})
}

func TestClaimWebhookDeliveryCapacitySafeAndConcurrency(t *testing.T) {
	t.Run("capacity_ceiling_excludes_floor_and_preserves_duplicate_conflict", func(t *testing.T) {
		s, err := New(filepath.Join(t.TempDir(), "aii.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO webhook_deliveries (plugin_id, hook_path, delivery_key, expires_at) VALUES ('', '', ?, 2000)`, WebhookReplayClockFloorKey); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < MaxWebhookDeliveriesPlugin; i++ {
			if _, err := tx.Exec(
				`INSERT INTO webhook_deliveries (plugin_id, hook_path, delivery_key, expires_at) VALUES ('org.full', 'h', ?, 2500)`,
				fmt.Sprintf("id:k%d", i),
			); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		if err := s.ClaimWebhookDelivery("org.full", "h", "id:overflow", 2000, 2000, 300); !errors.Is(err, ErrWebhookReplayCapacity) {
			t.Fatalf("plugin capacity overflow err = %v, want ErrWebhookReplayCapacity", err)
		}

		if err := s.ClaimWebhookDelivery("org.full", "h", "id:k0", 2000, 2000, 300); !errors.Is(err, ErrDuplicateWebhookDelivery) {
			t.Fatalf("existing duplicate at capacity err = %v, want ErrDuplicateWebhookDelivery", err)
		}

		if err := s.ClaimWebhookDelivery("org.other", "h", "id:ok", 2000, 2000, 300); err != nil {
			t.Fatalf("other plugin below global ceiling failed: %v", err)
		}

		tx2, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < MaxWebhookDeliveriesGlobal-(MaxWebhookDeliveriesPlugin+1); i++ {
			if _, err := tx2.Exec(
				`INSERT INTO webhook_deliveries (plugin_id, hook_path, delivery_key, expires_at) VALUES (?, 'h', ?, 2500)`,
				fmt.Sprintf("org.p%d", i%10), fmt.Sprintf("id:g%d", i),
			); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx2.Commit(); err != nil {
			t.Fatal(err)
		}

		if err := s.ClaimWebhookDelivery("org.brandnew", "h", "id:global-over", 2000, 2000, 300); !errors.Is(err, ErrWebhookReplayCapacity) {
			t.Fatalf("global capacity overflow err = %v, want ErrWebhookReplayCapacity", err)
		}
	})

	t.Run("safe_frozen_projection_fails_closed_without_writing", func(t *testing.T) {
		s, err := New(filepath.Join(t.TempDir(), "aii.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		s.SetFrozen(true, "test safe mode")
		err = s.ClaimWebhookDelivery("org.p", "h", "id:safe1", 2000, 2000, 300)
		var frozen *FrozenError
		if !errors.As(err, &frozen) {
			t.Fatalf("SAFE claim err = %v, want *FrozenError", err)
		}
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM webhook_deliveries`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("SAFE claim wrote %d rows, want 0", n)
		}
	})

	t.Run("concurrent_identical_claims_admit_exactly_one", func(t *testing.T) {
		s, err := New(filepath.Join(t.TempDir(), "aii.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		const workers = 16
		var admitted, duplicates, other int64
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := s.ClaimWebhookDelivery("org.race", "h", "id:same", 5000, 5000, 300)
				switch {
				case err == nil:
					atomic.AddInt64(&admitted, 1)
				case errors.Is(err, ErrDuplicateWebhookDelivery):
					atomic.AddInt64(&duplicates, 1)
				default:
					atomic.AddInt64(&other, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if admitted != 1 || duplicates != workers-1 || other != 0 {
			t.Fatalf("concurrent claims: admitted=%d duplicates=%d other=%d (want 1, %d, 0)", admitted, duplicates, other, workers-1)
		}
	})
}

func TestWebhookDeliveriesDowngradeToPredecessorAndReupgradeBoundary(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "aii.db")
	s, err := New(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimWebhookDelivery("org.p", "h", "id:pre-down", 1000, 1000, 60); err != nil {
		t.Fatal(err)
	}
	if err := s.ClaimWebhookDelivery("org.p", "h", "id:advance", 1062, 1062, 60); err != nil {
		t.Fatal(err)
	}

	predRaw, err := os.ReadFile(filepath.Join("testdata", "predecessor_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.reconcileSchema(string(predRaw)); err != nil {
		_ = s.Close()
		t.Fatalf("0.2.2 predecessor failed to reconcile 0.2.3 webhook_deliveries table: %v", err)
	}
	var tableCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='webhook_deliveries'`).Scan(&tableCount); err != nil {
		_ = s.Close()
		t.Fatal(err)
	}
	if tableCount != 0 {
		_ = s.Close()
		t.Fatalf("predecessor left webhook_deliveries present (count=%d)", tableCount)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := New(dbPath)
	if err != nil {
		t.Fatalf("reopen on 0.2.3 after downgrade: %v", err)
	}
	defer s2.Close()
	var rows int
	if err := s2.db.QueryRow(`SELECT COUNT(*) FROM webhook_deliveries`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("re-upgraded webhook_deliveries has %d rows, want 0", rows)
	}

	if err := s2.ClaimWebhookDelivery("org.p", "h", "id:pre-down", 1000, 1000, 60); err != nil {
		t.Fatalf("re-upgraded store unexpectedly remembered dropped claim: %v", err)
	}
}
