package memory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/memory/carrd"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestRecallSplitPinsValidationAndRecentOrdering(t *testing.T) {
	s := newStore(t)
	now := time.Now().UTC()
	addPluginMemory(t, s, "pm1", "example.plug", "harbor note", "")
	f := New(s)

	if _, err := f.Recall(t.Context(), Query{Text: "harbor", AnyWords: true, Exact: true}); err == nil || !strings.Contains(err.Error(), "any_words requires a query without exact or recent") {
		t.Fatalf("AnyWords+Exact must fail with combined-flag error, got %v", err)
	}
	if _, err := f.Recall(t.Context(), Query{Text: "harbor", AnyWords: true, Recent: true}); err == nil || !strings.Contains(err.Error(), "any_words requires a query without exact or recent") {
		t.Fatalf("AnyWords+Recent must fail with combined-flag error, got %v", err)
	}

	res, err := f.Recall(t.Context(), Query{Recent: true, Stores: []string{"plugin_memories"}, PluginID: "example.plug", Text: ""})
	if err != nil {
		t.Fatalf("Recent with empty text must delegate to recentPluginMemories, got %v", err)
	}
	if len(res.Hits) != 1 || res.Hits[0].ID != "pm1" {
		t.Fatalf("Recent delegation expected pm1, got %+v", res.Hits)
	}
	if _, err := f.Recall(t.Context(), Query{Recent: true, Text: "   ", Decay: "not-a-policy"}); err == nil || !strings.Contains(err.Error(), "recent inspection requires only a plugin store") {
		t.Fatalf("Recent with invalid decay/empty text must hit recentPluginMemories validation first, got %v", err)
	}

	if _, err := f.Recall(t.Context(), Query{Text: "harbor", Decay: "bogus", Now: now}); err == nil || !strings.Contains(err.Error(), "decay policy") {
		t.Fatalf("unknown decay policy must fail, got %v", err)
	}
	if _, err := f.Recall(t.Context(), Query{Text: "   ", Now: now}); err == nil || !strings.Contains(err.Error(), "recall needs a query") {
		t.Fatalf("empty text without Recent must fail, got %v", err)
	}
}

func TestRecallSplitPinsLimitNormalizationAndReinforcementBound(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC)
	seedLedger(t, s, 10, now)
	addExperience(t, s, "e1", "lantern glowing at the pier", 1, now, false)
	addExperience(t, s, "e2", "lantern swinging on the dock", 2, now, false)
	addExperience(t, s, "e3", "lantern steady in the fog", 3, now, false)
	f := New(s)

	res1, err := f.Recall(t.Context(), Query{
		Text:      "lantern",
		Stores:    []string{"experiences"},
		Limit:     1,
		Decay:     DecayNone,
		Now:       now,
		Reinforce: true,
	})
	if err != nil {
		t.Fatalf("Limit=1 recall failed: %v", err)
	}
	if res1.Limit != 1 {
		t.Fatalf("Limit=1 must preserve res.Limit=1, got %d", res1.Limit)
	}
	if len(res1.Hits) != 1 {
		t.Fatalf("Limit=1 must return exactly 1 hit, got %d (%v)", len(res1.Hits), hitIDs(res1.Hits))
	}
	if !res1.Truncated {
		t.Fatalf("Limit=1 with 3 matches must set Truncated=true")
	}
	src := sourceOf(res1, "experiences")
	if src.Shown != 1 || src.Matched != 3 || src.Status != StatusPartial {
		t.Fatalf("Limit=1 source stats mismatch: %+v", src)
	}
	acc, err := s.MemoryAccesses("experiences", []string{"e1", "e2", "e3"})
	if err != nil {
		t.Fatalf("MemoryAccesses: %v", err)
	}
	returnedID := res1.Hits[0].ID
	for _, id := range []string{"e1", "e2", "e3"} {
		var want int64
		if id == returnedID {
			want = 1
		}
		if got := acc[id].Count; got != want {
			t.Fatalf("reinforcement for %s (returned=%s): got count %d, want %d", id, returnedID, got, want)
		}
	}

	for _, tc := range []struct {
		name string
		in   int
		want int
	}{
		{"zero", 0, DefaultLimit},
		{"negative", -5, DefaultLimit},
		{"positive_small", 3, 3},
		{"above_max", MaxLimit + 10, MaxLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := f.Recall(t.Context(), Query{
				Text:   "lantern",
				Stores: []string{"experiences"},
				Limit:  tc.in,
				Decay:  DecayNone,
				Now:    now,
			})
			if err != nil {
				t.Fatalf("limit %d recall failed: %v", tc.in, err)
			}
			if res.Limit != tc.want {
				t.Fatalf("limit %d: got res.Limit=%d, want %d", tc.in, res.Limit, tc.want)
			}
		})
	}
}

var errInjectedSnapshotClose = errors.New("injected snapshot rollback failure")

type rollbackFaultDriver struct {
	driver.Driver
	failRollback atomic.Bool
	seenQuery    atomic.Bool
	fired        atomic.Bool
}

func (d *rollbackFaultDriver) Open(name string) (driver.Conn, error) {
	c, err := d.Driver.Open(name)
	if err != nil {
		return nil, err
	}
	return &rollbackFaultConn{Conn: c, owner: d}, nil
}

type rollbackFaultConn struct {
	driver.Conn
	owner *rollbackFaultDriver
}

func (c *rollbackFaultConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &rollbackFaultTx{Tx: tx, owner: c.owner}, nil
}

func (c *rollbackFaultConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *rollbackFaultConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.owner.failRollback.Load() && strings.Contains(query, "FROM experiences") {
		c.owner.seenQuery.Store(true)
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

type rollbackFaultTx struct {
	driver.Tx
	owner *rollbackFaultDriver
}

func (tx *rollbackFaultTx) Rollback() error {
	err := tx.Tx.Rollback()
	if tx.owner.failRollback.Load() && tx.owner.seenQuery.Load() && tx.owner.fired.CompareAndSwap(false, true) {
		return errors.Join(err, errInjectedSnapshotClose)
	}
	return err
}

func TestRecallSplitPinsReadWithFailureOutcomes(t *testing.T) {
	t.Run("snapshot never opened populates per-source statuses and returns nil error", func(t *testing.T) {
		s := newStore(t)
		now := time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC)
		if err := s.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
		res, err := New(s).Recall(t.Context(), Query{
			Text:      "lantern",
			Stores:    []string{"experiences", "beliefs"},
			Decay:     DecayNone,
			Now:       now,
			Reinforce: true,
		})
		if err != nil {
			t.Fatalf("not-began ReadWith failure must return nil error, got %v", err)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("not-began failure must return zero hits, got %+v", res.Hits)
		}
		if len(res.Sources) != 2 {
			t.Fatalf("expected 2 source statuses, got %+v", res.Sources)
		}
		for _, wantStore := range []string{"experiences", "beliefs"} {
			src := sourceOf(res, wantStore)
			if src.Store != wantStore || src.Status != StatusSourceUnavailable || src.Detail == "" {
				t.Fatalf("store %q missing StatusSourceUnavailable/detail: %+v", wantStore, src)
			}
		}
	})

	t.Run("snapshot fails after callback begins returns partial res and readErr before ranking or reinforcement", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "began_err.db")

		native, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("open native sqlite driver: %v", err)
		}
		d := &rollbackFaultDriver{Driver: native.Driver()}
		if err := native.Close(); err != nil {
			t.Fatalf("close native handle: %v", err)
		}
		driverName := "recall-snapshot-fault-" + rand.Text()
		sql.Register(driverName, d)

		s, err := store.NewWithDriverForTest(dbPath, driverName)
		if err != nil {
			t.Fatalf("NewWithDriverForTest: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })

		now := time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC)
		seedLedger(t, s, 5, now)
		addExperience(t, s, "e1", "lantern glowing at the pier", 1, now, false)
		addBelief(t, s, "b1", "lantern stays lit", 2, 2)

		d.failRollback.Store(true)
		res, readErr := New(s).Recall(t.Context(), Query{
			Text:      "lantern",
			Stores:    []string{"experiences", "beliefs"},
			Exact:     true,
			WordsOnly: true,
			Decay:     DecayNone,
			Now:       now,
			Reinforce: true,
		})
		d.failRollback.Store(false)

		if !d.fired.Load() {
			t.Fatalf("test setup: driver rollback fault never fired (seenQuery=%v)", d.seenQuery.Load())
		}
		if !errors.Is(readErr, errInjectedSnapshotClose) {
			t.Fatalf("began ReadWith close failure must return injected readErr; got %v (res=%+v)", readErr, res)
		}
		if len(res.Sources) == 0 {
			t.Fatalf("began ReadWith failure must preserve partial res.Sources; got empty (err=%v)", readErr)
		}
		if src := sourceOf(res, "experiences"); src.Store != "experiences" || src.Matched < 1 {
			t.Fatalf("expected experiences already accumulated before close error, got %+v (all=%+v)", src, res.Sources)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("began ReadWith failure must stop BEFORE ranking (want 0 hits), got %+v", res.Hits)
		}

		s2, err := store.NewForTest(dbPath)
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		defer s2.Close()
		acc, err := s2.MemoryAccesses("experiences", []string{"e1"})
		if err != nil {
			t.Fatalf("MemoryAccesses after began failure: %v", err)
		}
		if acc["e1"].Count != 0 {
			t.Fatalf("began ReadWith failure must stop BEFORE reinforcement; got count %d", acc["e1"].Count)
		}
	})
}

func TestRecallSplitPinsMeaningUnavailableTieBreakAndContradictionFallback(t *testing.T) {
	t.Run("meaning layer unavailable across all stores reports StatusSourceUnavailable while exact words still answer", func(t *testing.T) {
		s := newStore(t)
		now := time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC)
		seedLedger(t, s, 5, now)
		addExperience(t, s, "e1", "harbor bells ringing", 1, now, false)
		if _, err := s.DB().Exec(`DROP TABLE memory_vectors`); err != nil {
			t.Fatalf("drop memory_vectors: %v", err)
		}
		f := New(s)
		f.SetEmbedder(&fakeEmbedder{basis: "test:v1"})
		res, err := f.Recall(t.Context(), Query{
			Text:   "harbor",
			Stores: []string{"experiences"},
			Decay:  DecayNone,
			Now:    now,
		})
		if err != nil {
			t.Fatalf("recall with unreadable vectors must still answer: %v", err)
		}
		if res.Meaning.Status != StatusSourceUnavailable {
			t.Fatalf("meaningErr && !meaningRead must set StatusSourceUnavailable, got %+v", res.Meaning)
		}
		if !strings.Contains(res.Meaning.Detail, "the vectors could not be read") {
			t.Fatalf("unexpected meaning detail: %q", res.Meaning.Detail)
		}
		if len(res.Hits) != 1 || res.Hits[0].ID != "e1" {
			t.Fatalf("exact words must still answer beside meaning failure, got %+v", res.Hits)
		}
		foundWarn := false
		for _, w := range res.Warnings {
			if strings.Contains(w, "the meaning layer failed") {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Fatalf("expected meaning failure warning, got %v", res.Warnings)
		}
	})

	t.Run("deterministic Store asc then ID asc tie-break under equal scores and BeliefClass override", func(t *testing.T) {
		s := newStore(t)
		now := time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC)
		oneHalfLifeAgo := now.Add(-21 * 24 * time.Hour)

		for _, row := range []struct {
			seq int
			ts  time.Time
		}{
			{1, oneHalfLifeAgo},
			{2, now},
		} {
			if _, err := s.DB().Exec(
				`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, '', ?, 'test.event', 3, '{}', '')`,
				row.seq, row.ts.UTC().Format(time.RFC3339Nano),
			); err != nil {
				t.Fatalf("insert ledger seq %d: %v", row.seq, err)
			}
		}

		addExperience(t, s, "a1", "port", 2, now, false)
		addBelief(t, s, "z1", "port", 1, 2)

		f := New(s)
		f.SetEmbedder(&fakeEmbedder{basis: "test:v1"})
		if _, err := f.Backfill(t.Context(), 20); err != nil {
			t.Fatalf("Backfill: %v", err)
		}

		addExperience(t, s, "a2", "harbor", 1, oneHalfLifeAgo, false)
		addBelief(t, s, "z2", "harbor", 3, 1)

		res, err := f.Recall(t.Context(), Query{
			Text:   "harbor",
			Stores: []string{"experiences", "beliefs"},
			Decay:  DecayDefault,
			Now:    now,
		})
		if err != nil {
			t.Fatalf("tie-break recall failed: %v", err)
		}
		if len(res.Hits) != 4 {
			t.Fatalf("expected 4 hits, got %d (%+v)", len(res.Hits), res.Hits)
		}
		wantOrder := [][2]string{
			{"beliefs", "z1"},
			{"beliefs", "z2"},
			{"experiences", "a1"},
			{"experiences", "a2"},
		}
		baseScore := res.Hits[0].Score
		for i, h := range res.Hits {
			if h.Score != baseScore {
				t.Fatalf("all 4 hits must share identical equal Score to exercise Store/ID tie-breaks: hit[%d]=(%s,%s) score=%v vs hit[0]=%v (fused=%v strength=%v)", i, h.Store, h.ID, h.Score, baseScore, h.Fused, h.Strength)
			}
			if h.Store != wantOrder[i][0] || h.ID != wantOrder[i][1] {
				t.Fatalf("tie-break order mismatch at %d: got (%s,%s), want (%s,%s) (all=%+v)", i, h.Store, h.ID, wantOrder[i][0], wantOrder[i][1], res.Hits)
			}
		}

		if !(res.Hits[1].Fused > res.Hits[0].Fused && res.Hits[3].Fused > res.Hits[2].Fused) {
			t.Fatalf("test setup: z2/a2 must have higher Fused than z1/a1 so fuse.RRF emits them first: z1=%v z2=%v a1=%v a2=%v",
				res.Hits[0].Fused, res.Hits[1].Fused, res.Hits[2].Fused, res.Hits[3].Fused)
		}

		classes := map[string]carrd.Class{}
		for _, h := range res.Hits {
			if h.Store == "beliefs" {
				classes[h.ID] = h.Class
			}
		}
		if want := BeliefClass(1, 0, store.BeliefFooting{}); classes["z1"] != want {
			t.Fatalf("ring-1 belief class: got %q, want %q", classes["z1"], want)
		}
		if want := BeliefClass(3, 0, store.BeliefFooting{}); classes["z2"] != want {
			t.Fatalf("ring-3 belief class: got %q, want %q", classes["z2"], want)
		}
	})

	t.Run("contradiction failure marks experiences partial and preserves pre-existing error status on other stores", func(t *testing.T) {
		s := newStore(t)
		now := time.Date(2026, 11, 22, 7, 0, 0, 0, time.UTC)
		seedLedger(t, s, 5, now)
		addExperience(t, s, "e1", "harbor note intact", 1, now, false)
		if _, err := s.DB().Exec(`DROP TABLE edges`); err != nil {
			t.Fatalf("drop edges: %v", err)
		}
		if _, err := s.DB().Exec(`DROP TABLE beliefs`); err != nil {
			t.Fatalf("drop beliefs: %v", err)
		}
		res, err := New(s).Recall(t.Context(), Query{
			Text:   "harbor",
			Stores: []string{"experiences", "beliefs"},
			Decay:  DecayNone,
			Now:    now,
		})
		if err != nil {
			t.Fatalf("recall with missing edges and beliefs must still answer: %v", err)
		}
		if len(res.Hits) != 1 || res.Hits[0].ID != "e1" {
			t.Fatalf("expected e1 hit, got %+v", res.Hits)
		}
		expSrc := sourceOf(res, "experiences")
		if expSrc.Status != StatusPartial || !strings.Contains(expSrc.Detail, "later contradiction references unavailable") {
			t.Fatalf("experiences must be marked partial with contradiction warning, got %+v", expSrc)
		}
		if expSrc.Shown != 1 {
			t.Fatalf("experiences Shown must be 1, got %d", expSrc.Shown)
		}
		belSrc := sourceOf(res, "beliefs")
		if belSrc.Status != StatusSourceUnavailable {
			t.Fatalf("pre-existing beliefs error status must be preserved (not overwritten to found_nothing), got %+v", belSrc)
		}
		var sawGraph, sawContra bool
		for _, w := range res.Warnings {
			if strings.Contains(w, "graph activation unavailable") {
				sawGraph = true
			}
			if strings.Contains(w, "later contradiction references unavailable") {
				sawContra = true
			}
		}
		if !sawGraph || !sawContra {
			t.Fatalf("expected both graph and contradiction warnings, got %v", res.Warnings)
		}
	})
}
