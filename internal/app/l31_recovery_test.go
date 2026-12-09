package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/filelock"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/updates"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func TestL31StartupDBLockProtectsPendingRestoreAndCleanNestedBoot(t *testing.T) {
	t.Run("clean_first_boot_with_new_nested_db_path_succeeds_and_locks_before_db_access", func(t *testing.T) {
		dir := t.TempDir()
		ledgerDir := filepath.Join(dir, "ledger")
		if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
			t.Fatal(err)
		}
		keyPath, ledgerPath, _ := birthFixture(t, ledgerDir, "NestedBoot")
		nestedDB := filepath.Join(dir, "brand", "new", "nested", "aii.db")
		if _, err := os.Stat(filepath.Dir(nestedDB)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rig: expected nested parent absent, got err=%v", err)
		}

		cfg := safebootConfig(t, dir, "NestedBoot", keyPath, ledgerPath, nestedDB)

		prevOpen := openForStartup
		t.Cleanup(func() { openForStartup = prevOpen })
		var openChecked bool
		var preOpenErr error
		openForStartup = func(ctx context.Context, path string, head store.MirrorHead, replay store.EventSource) (*store.Store, error) {
			if !openChecked {
				openChecked = true
				if _, err := os.Stat(nestedDB); !errors.Is(err, os.ErrNotExist) {
					preOpenErr = errors.New("expected nestedDB absent before first openForStartup")
				} else if _, err := os.Stat(nestedDB + ".lock"); err != nil {
					preOpenErr = errors.New("expected sidecar lock " + nestedDB + ".lock to exist before first openForStartup: " + err.Error())
				} else {
					f, ferr := os.OpenFile(nestedDB+".lock", os.O_RDWR, 0o600)
					if ferr != nil {
						preOpenErr = ferr
					} else {
						lerr := filelock.Lock(f)
						f.Close()
						if !errors.Is(lerr, filelock.ErrHeld) {
							preOpenErr = errors.New("nestedDB sidecar lock was NOT exclusively held before first openForStartup")
						}
					}
				}
			}
			return prevOpen(ctx, path, head, replay)
		}

		a := New(cfg)
		if err := startLiveUnseededForTest(a); err != nil {
			t.Fatalf("clean boot with new nested DBPath failed: %v", err)
		}
		if !openChecked {
			stopApp(t, a)
			t.Fatal("rig: openForStartup was not invoked during nested boot")
		}
		if preOpenErr != nil {
			stopApp(t, a)
			t.Fatal(preOpenErr)
		}

		if _, err := os.Stat(nestedDB + ".lock"); err != nil {
			stopApp(t, a)
			t.Fatalf("expected sidecar lock %s.lock to exist: %v", nestedDB, err)
		}
		ledgerDir2 := filepath.Join(dir, "ledger2")
		if err := os.MkdirAll(ledgerDir2, 0o700); err != nil {
			stopApp(t, a)
			t.Fatal(err)
		}
		key2, ledger2, _ := birthFixture(t, ledgerDir2, "NestedContender")
		contender := New(safebootConfig(t, ledgerDir2, "NestedContender", key2, ledger2, nestedDB))
		t.Cleanup(func() { stopApp(t, contender) })
		if err := contender.startLive(); !errors.Is(err, errIdentityRunning) {
			stopApp(t, a)
			t.Fatalf("nested DB lock was not exclusively held against distinct-ledger contender: err=%v", err)
		}

		stopApp(t, a)

		b := New(cfg)
		if err := startLiveForTest(b); err != nil {
			t.Fatalf("restart after Stop failed: %v", err)
		}
		stopApp(t, b)
	})

	setupRunningOwner1 := func(t *testing.T) (root, realDBDir, realDBPath string, owner1 *App) {
		t.Helper()
		root = t.TempDir()
		l1Dir := filepath.Join(root, "ledger1")
		realDBDir = filepath.Join(root, "realdb")
		if err := os.MkdirAll(l1Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(realDBDir, 0o700); err != nil {
			t.Fatal(err)
		}
		key1, ledger1, _ := birthFixture(t, l1Dir, "Owner1")
		realDBPath = filepath.Join(realDBDir, "aii.db")
		cfg1 := safebootConfig(t, l1Dir, "Owner1", key1, ledger1, realDBPath)
		owner1 = New(cfg1)
		if err := startLiveForTest(owner1); err != nil {
			t.Fatalf("owner1 startLive: %v", err)
		}
		t.Cleanup(func() { stopApp(t, owner1) })
		owner1.executor.Stop()

		future := time.Now().Add(24 * time.Hour).UnixMilli()
		if err := owner1.store.SetAlarm("owner1-marker", "timers", "wall", future, nil, `{"marker":"owner1-intact"}`); err != nil {
			t.Fatalf("seed owner1 marker alarm: %v", err)
		}
		now := time.Now().UTC().UnixMilli()
		if _, err := owner1.store.DB().Exec(
			`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms)
			 VALUES ('owner1-live-claim', 'alarm.timers', '{}', 'owner1-marker@1', 'time', 'CLAIMED', 1, 0, ?, 1800000, 0, 3, ?)`,
			now, now,
		); err != nil {
			t.Fatalf("seed owner1 live CLAIMED row: %v", err)
		}
		return root, realDBDir, realDBPath, owner1
	}

	verifyOwner1AndPendingUntouched := func(t *testing.T, owner1 *App, reqPath, reqBody, failedPath string) {
		t.Helper()
		al, ok, err := owner1.store.AlarmByID("owner1-marker")
		if err != nil || !ok || al.Payload != `{"marker":"owner1-intact"}` {
			t.Fatalf("owner1 DB content damaged: ok=%v payload=%q err=%v", ok, al.Payload, err)
		}
		var state string
		var retries int
		if err := owner1.store.DB().QueryRow(`SELECT state, retry_count FROM work_queue WHERE id='owner1-live-claim'`).Scan(&state, &retries); err != nil {
			t.Fatalf("read owner1 live CLAIMED row: %v", err)
		}
		if state != "CLAIMED" || retries != 0 {
			t.Fatalf("owner1 live CLAIMED row was disturbed: state=%s retry=%d", state, retries)
		}
		gotReq, err := os.ReadFile(reqPath)
		if err != nil || string(gotReq) != reqBody {
			t.Fatalf("owner2 pending restore request was consumed or modified: got=%q err=%v want=%q", gotReq, err, reqBody)
		}
		if _, err := os.Stat(failedPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("PerformPendingRestore ran and wrote %s: err=%v", failedPath, err)
		}
	}

	t.Run("parent_directory_symlink_alias_blocked_before_pending_restore_and_open", func(t *testing.T) {
		root, realDBDir, _, owner1 := setupRunningOwner1(t)

		dirLink := filepath.Join(root, "dirlink")
		if err := os.Symlink(realDBDir, dirLink); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}

		stage2 := filepath.Join(root, "owner2-stage")
		if err := os.MkdirAll(stage2, 0o700); err != nil {
			t.Fatal(err)
		}
		sKey2, sLedger2, _ := birthFixture(t, stage2, "Owner2")
		key2 := filepath.Join(dirLink, "identity.sec")
		ledger2 := filepath.Join(dirLink, "ledger.jsonl")
		if err := os.Rename(sKey2, key2); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(sLedger2, ledger2); err != nil {
			t.Fatal(err)
		}
		reqBody := `{"source":"snapshot","name":"pending-snap.tar.zst"}`
		reqPath := filepath.Join(dirLink, continuity.RestoreRequestName)
		if err := os.WriteFile(reqPath, []byte(reqBody), 0o600); err != nil {
			t.Fatal(err)
		}
		failedPath := filepath.Join(dirLink, continuity.RestoreFailedName)

		cfg2 := safebootConfig(t, dirLink, "Owner2", key2, ledger2, filepath.Join(dirLink, "aii.db"))
		owner2 := New(cfg2)
		t.Cleanup(func() { stopApp(t, owner2) })

		err := owner2.startLive()
		if !errors.Is(err, errIdentityRunning) {
			t.Fatalf("parent-directory symlink alias was not refused with errIdentityRunning: %v", err)
		}
		verifyOwner1AndPendingUntouched(t, owner1, reqPath, reqBody, failedPath)
	})

	t.Run("final_component_symlink_alias_refused_before_pending_restore_and_open", func(t *testing.T) {
		root, _, realDBPath, owner1 := setupRunningOwner1(t)

		otherDir := filepath.Join(root, "other")
		if err := os.MkdirAll(otherDir, 0o700); err != nil {
			t.Fatal(err)
		}
		aliasDB := filepath.Join(otherDir, "alias.db")
		if err := os.Symlink(realDBPath, aliasDB); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		key2, ledger2, _ := birthFixture(t, otherDir, "Owner2Sym")
		reqBody := `{"source":"snapshot","name":"pending-snap-sym.tar.zst"}`
		reqPath := filepath.Join(otherDir, continuity.RestoreRequestName)
		if err := os.WriteFile(reqPath, []byte(reqBody), 0o600); err != nil {
			t.Fatal(err)
		}
		failedPath := filepath.Join(otherDir, continuity.RestoreFailedName)

		cfg2 := safebootConfig(t, otherDir, "Owner2Sym", key2, ledger2, aliasDB)
		owner2 := New(cfg2)
		t.Cleanup(func() { stopApp(t, owner2) })

		err := owner2.startLive()
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "symlink") {
			t.Fatalf("final-component symlink DBPath was not refused as a symlink: %v", err)
		}
		if _, serr := os.Stat(aliasDB + ".lock"); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("refused final-component symlink created sidecar lock %s.lock: %v", aliasDB, serr)
		}
		verifyOwner1AndPendingUntouched(t, owner1, reqPath, reqBody, failedPath)
	})

	t.Run("retargeted_ancestor_symlink_during_startup_keeps_other_db_and_restore_untouched", func(t *testing.T) {
		root := t.TempDir()
		ledgerDir := filepath.Join(root, "ledger1")
		dir1 := filepath.Join(root, "dir1")
		dir2 := filepath.Join(root, "dir2")
		for _, d := range []string{ledgerDir, dir1, dir2} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		key1, ledger1, _ := birthFixture(t, ledgerDir, "RetargetOwner")

		dir2DB := filepath.Join(dir2, "aii.db")
		st2, err := store.NewForTest(dir2DB)
		if err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(24 * time.Hour).UnixMilli()
		if err := st2.SetAlarm("dir2-intact", "timers", "wall", future, nil, `{"marker":"dir2"}`); err != nil {
			st2.Close()
			t.Fatal(err)
		}
		st2.Close()
		reqBody := `{"source":"snapshot","name":"dir2-pending.tar.zst"}`
		reqPath := filepath.Join(dir2, continuity.RestoreRequestName)
		if err := os.WriteFile(reqPath, []byte(reqBody), 0o600); err != nil {
			t.Fatal(err)
		}
		failedPath := filepath.Join(dir2, continuity.RestoreFailedName)

		dirLink := filepath.Join(root, "dirlink")
		if err := os.Symlink(dir1, dirLink); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		cfg := safebootConfig(t, ledgerDir, "RetargetOwner", key1, ledger1, filepath.Join(dirLink, "aii.db"))
		a := New(cfg)
		rel, err := a.prepareStart()
		if err != nil {
			t.Fatalf("prepareStart: %v", err)
		}
		t.Cleanup(func() {
			stopApp(t, a)
			rel()
		})

		if err := os.Remove(dirLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir2, dirLink); err != nil {
			t.Fatal(err)
		}

		prevOpen := openForStartup
		t.Cleanup(func() { openForStartup = prevOpen })
		var openedPath string
		openForStartup = func(ctx context.Context, path string, head store.MirrorHead, replay store.EventSource) (*store.Store, error) {
			openedPath = path
			return prevOpen(ctx, path, head, replay)
		}

		startErr := a.startLive()
		if startErr == nil {
			t.Fatalf("expected startLive to refuse retargeted ancestor symlink (openedPath=%q)", openedPath)
		}
		if openedPath != "" {
			t.Fatalf("openForStartup was called after ancestor symlink retargeted: %q", openedPath)
		}
		if _, serr := os.Stat(dir2DB + ".lock"); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("retargeted dir2 DB acquired a sidecar lock unexpectedly: %v", serr)
		}
		gotReq, rerr := os.ReadFile(reqPath)
		if rerr != nil || string(gotReq) != reqBody {
			t.Fatalf("dir2 pending restore was modified: got=%q err=%v", gotReq, rerr)
		}
		if _, serr := os.Stat(failedPath); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("dir2 RestoreFailedName was written: %v", serr)
		}
		stCheck, err := store.NewForTest(dir2DB)
		if err != nil {
			t.Fatal(err)
		}
		defer stCheck.Close()
		al, ok, err := stCheck.AlarmByID("dir2-intact")
		if err != nil || !ok || al.Payload != `{"marker":"dir2"}` {
			t.Fatalf("dir2 DB marker damaged: ok=%v payload=%q err=%v", ok, al.Payload, err)
		}

		dirLinkStable := filepath.Join(root, "dirlink-stable")
		if err := os.Symlink(dir1, dirLinkStable); err != nil {
			t.Fatal(err)
		}
		realDir1, err := filepath.EvalSymlinks(dir1)
		if err != nil {
			t.Fatal(err)
		}
		wantCanonical := filepath.Join(realDir1, "aii.db")
		stopApp(t, a)
		rel()

		openedPath = ""
		cfgStable := safebootConfig(t, ledgerDir, "RetargetOwner", key1, ledger1, filepath.Join(dirLinkStable, "aii.db"))
		b := New(cfgStable)
		if err := startLiveUnseededForTest(b); err != nil {
			t.Fatalf("stable ancestor-symlink boot failed: %v", err)
		}
		t.Cleanup(func() { stopApp(t, b) })
		if openedPath != wantCanonical {
			t.Fatalf("openForStartup received %q instead of canonical claimed target %q", openedPath, wantCanonical)
		}
		if gotActive := b.activeIdentity(cfgStable.Identity).DBPath; gotActive != wantCanonical {
			t.Fatalf("activeIdentity DBPath=%q; want canonical claimed target %q", gotActive, wantCanonical)
		}
	})
}

func TestL31BootRecoverySettlesAbandoned30MinAlarmImmediatelyAndClosesExhaustedSubagent(t *testing.T) {
	t.Run("abandoned_30m_alarm_claim_recovers_on_boot_without_waiting_30m", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "L31AlarmRecover")
		cfg := safebootConfig(t, dir, "L31AlarmRecover", keyPath, ledgerPath, dbPath)

		first := New(cfg)
		if err := startLiveForTest(first); err != nil {
			t.Fatalf("first boot: %v", err)
		}
		first.executor.Stop()
		first.timeFac.Stop()

		now := time.Now().UTC().UnixMilli()
		due := now - 5_000
		if err := first.store.SetAlarm("k3-timer", "timers", "wall", due, nil, `{"message":"check oven"}`); err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(map[string]any{
			"alarm_id":     "k3-timer",
			"owner":        "timers",
			"clock":        "wall",
			"deadline":     due,
			"repeat_every": nil,
			"payload":      `{"message":"check oven"}`,
			"hold_token":   1,
		})
		if _, err := first.store.DB().Exec(
			`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms)
			 VALUES ('k3-parent-claim', 'alarm.timers', ?, ?, 'time', 'CLAIMED', 1, 0, ?, 1800000, 0, 3, ?)`,
			string(payload), "k3-timer@"+itoa64(due), now, now-10,
		); err != nil {
			t.Fatal(err)
		}
		stopApp(t, first)

		restarted := New(cfg)
		start := time.Now()
		if err := startLiveForTest(restarted); err != nil {
			t.Fatalf("restarted boot: %v", err)
		}
		defer stopApp(t, restarted)

		deadline := time.Now().Add(5 * time.Second)
		var state string
		var retries int
		for time.Now().Before(deadline) {
			if err := restarted.store.DB().QueryRow(
				`SELECT state, retry_count FROM work_queue WHERE id='k3-parent-claim'`,
			).Scan(&state, &retries); err != nil {
				t.Fatal(err)
			}
			if state == "DONE" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if state != "DONE" || retries != 1 {
			t.Fatalf("abandoned 30m alarm claim did not settle promptly after boot (%s): state=%s retry_count=%d; want DONE, 1",
				time.Since(start).Round(time.Millisecond), state, retries)
		}
		if _, exists, err := restarted.store.AlarmByID("k3-timer"); err != nil || exists {
			t.Fatalf("settled one-shot alarm still present: exists=%v err=%v", exists, err)
		}
	})

	t.Run("safe_boot_preserves_abandoned_claimed_row_forensically", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "L31SafeForensic")
		cfg := safebootConfig(t, dir, "L31SafeForensic", keyPath, ledgerPath, dbPath)

		first := New(cfg)
		if err := startLiveForTest(first); err != nil {
			t.Fatal(err)
		}
		first.executor.Stop()
		now := time.Now().UTC().UnixMilli()
		if _, err := first.store.DB().Exec(
			`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms)
			 VALUES ('safe-forensic-claim', 'alarm.timers', '{}', 'safe@1', 'time', 'CLAIMED', 1, 0, ?, 1800000, 0, 3, ?)`,
			now, now,
		); err != nil {
			stopApp(t, first)
			t.Fatal(err)
		}
		stopApp(t, first)

		tamperChain(t, keyPath, ledgerPath)
		safeApp := New(cfg)
		if err := startLiveForTest(safeApp); err != nil {
			t.Fatalf("SAFE boot: %v", err)
		}
		defer stopApp(t, safeApp)
		if _, safe := safeApp.SafeMode(); !safe {
			t.Fatal("rig: expected SAFE boot after ledger tamper")
		}
		var state string
		var retries int
		if err := safeApp.store.DB().QueryRow(
			`SELECT state, retry_count FROM work_queue WHERE id='safe-forensic-claim'`,
		).Scan(&state, &retries); err != nil {
			t.Fatal(err)
		}
		if state != "CLAIMED" || retries != 0 {
			t.Fatalf("SAFE boot mutated forensic CLAIMED row: state=%s retry_count=%d; want CLAIMED, 0", state, retries)
		}
	})

	t.Run("exhausted_abandoned_subagent_claim_closes_orphan_session_on_same_boot", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "L31SubagentOrphan")
		cfg := safebootConfig(t, dir, "L31SubagentOrphan", keyPath, ledgerPath, dbPath)

		first := New(cfg)
		if err := startLiveForTest(first); err != nil {
			t.Fatal(err)
		}
		first.executor.Stop()
		now := time.Now().UTC().UnixMilli()
		if _, err := first.store.DB().Exec(
			`INSERT INTO work_sessions (id, description, status) VALUES ('sa_exhausted', 'crashing child', 'active')`,
		); err != nil {
			stopApp(t, first)
			t.Fatal(err)
		}
		if _, err := first.store.DB().Exec(
			`INSERT INTO work_queue (id, kind, payload, dedup_key, source, state, priority, scheduled_ms, claimed_at, lease_ms, retry_count, max_retries, created_ms)
			 VALUES ('sa-final-claim', ?, '{}', 'sa_exhausted', 'subagent', 'CLAIMED', 5, 0, ?, 1800000, 2, 3, ?)`,
			identity.SubagentWorkKind, now, now,
		); err != nil {
			stopApp(t, first)
			t.Fatal(err)
		}
		stopApp(t, first)

		restarted := New(cfg)
		if err := startLiveForTest(restarted); err != nil {
			t.Fatalf("restarted boot: %v", err)
		}
		defer stopApp(t, restarted)

		var qState string
		var retries int
		if err := restarted.store.DB().QueryRow(
			`SELECT state, retry_count FROM work_queue WHERE id='sa-final-claim'`,
		).Scan(&qState, &retries); err != nil {
			t.Fatal(err)
		}
		if qState != "FAILED" || retries != 3 {
			t.Fatalf("subagent row state=%s retry_count=%d; want FAILED, 3", qState, retries)
		}
		var sessStatus string
		if err := restarted.store.DB().QueryRow(
			`SELECT status FROM work_sessions WHERE id='sa_exhausted'`,
		).Scan(&sessStatus); err != nil {
			t.Fatal(err)
		}
		if sessStatus != "delivered" {
			t.Fatalf("orphaned work session was not closed on same boot: status=%q; want delivered", sessStatus)
		}
	})
}

type failingTestAlarmOwner struct {
	mu      sync.Mutex
	failFor map[int64]bool
	calls   atomic.Int32
}

func (o *failingTestAlarmOwner) Name() string { return "l31test" }
func (o *failingTestAlarmOwner) OnAlarm(_ context.Context, _ string, _ string, deadline int64, _ string) cognitive.AlarmResult {
	o.calls.Add(1)
	o.mu.Lock()
	shouldFail := o.failFor[deadline]
	o.mu.Unlock()
	if shouldFail {
		return cognitive.AlarmResult{Accepted: false, Err: errors.New("owner crash")}
	}
	return cognitive.AlarmResult{Accepted: true}
}

func TestL31ExhaustedAlarmFiringStopsReEnqueueWithW1WarningAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "L31Bounded")
	cfg := safebootConfig(t, dir, "L31Bounded", keyPath, ledgerPath, dbPath)

	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	a.executor.Stop()
	a.timeFac.Stop()
	st := a.store
	t.Cleanup(func() { stopApp(t, a) })

	due1 := time.Now().UTC().UnixMilli() - 10_000
	if err := st.SetAlarm("poison-a1", "l31test", "wall", due1, nil, `{}`); err != nil {
		t.Fatal(err)
	}

	ex := cognitive.NewExecutor(st)
	enq := alarmEnqueuerAdapter{ex: ex}
	al1, ok, err := st.AlarmByID("poison-a1")
	if err != nil || !ok {
		t.Fatalf("read persisted poison-a1: ok=%v err=%v", ok, err)
	}
	if al1.ScheduleID == "" {
		t.Fatalf("persisted poison-a1 missing schedule_id")
	}
	if err := enq.EnqueueAlarm(al1, 1); err != nil {
		t.Fatalf("initial EnqueueAlarm: %v", err)
	}
	now := time.Now().UTC().UnixMilli()
	for i := 0; i < 3; i++ {
		w, err := st.ClaimWork(nil, now+int64(i)*10_000)
		if err != nil || w == nil {
			t.Fatalf("claim %d: w=%+v err=%v", i+1, w, err)
		}
		if err := st.FailWork(w.ID, "handler failed"); err != nil {
			t.Fatalf("fail %d: %v", i+1, err)
		}
	}

	owner := &failingTestAlarmOwner{failFor: map[int64]bool{due1: true}}
	tm1 := cognitive.NewTIME(st, st)
	tm1.RegisterOwner(owner)
	tm1.SetAlarmEnqueuer(enq)

	buf1 := logsink.CaptureForTest(t)
	if err := tm1.EvaluateAll(t.Context()); err != nil {
		t.Fatalf("process 1 EvaluateAll: %v", err)
	}

	if err := enq.EnqueueAlarm(al1, 2); err == nil {
		t.Fatalf("direct EnqueueAlarm on exhausted firing succeeded; want exhaustion refusal")
	}
	if err := tm1.EvaluateAll(t.Context()); err != nil {
		t.Fatalf("process 1 second EvaluateAll: %v", err)
	}
	if got := strings.Count(buf1.String(), "exhausted 3 consumed claims"); got != 1 {
		t.Fatalf("process 1 W1 warning count=%d; want 1\n%s", got, buf1.String())
	}

	var qCount int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind='alarm.l31test'`).Scan(&qCount); err != nil {
		t.Fatal(err)
	}
	if qCount != 1 {
		t.Fatalf("exhausted firing created extra work_queue rows: count=%d; want 1", qCount)
	}
	if _, ok, err := st.AlarmByID("poison-a1"); err != nil || !ok {
		t.Fatalf("unsettled alarm row was not preserved: ok=%v err=%v", ok, err)
	}

	buf2 := logsink.CaptureForTest(t)
	tm2 := cognitive.NewTIME(st, st)
	tm2.RegisterOwner(owner)
	tm2.SetAlarmEnqueuer(enq)
	if err := tm2.EvaluateAll(t.Context()); err != nil {
		t.Fatalf("restarted EvaluateAll: %v", err)
	}
	if got := strings.Count(buf2.String(), "exhausted 3 consumed claims"); got != 1 {
		t.Fatalf("restarted process W1 warning count=%d; want 1\n%s", got, buf2.String())
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind='alarm.l31test'`).Scan(&qCount); err != nil {
		t.Fatal(err)
	}
	if qCount != 1 {
		t.Fatalf("restart created extra work_queue rows for exhausted firing: count=%d; want 1", qCount)
	}

	due2 := due1 + 1000
	if err := st.SetAlarm("poison-a1", "l31test", "wall", due2, nil, `{}`); err != nil {
		t.Fatal(err)
	}
	al2, ok, err := st.AlarmByID("poison-a1")
	if err != nil || !ok {
		t.Fatalf("read rescheduled poison-a1: ok=%v err=%v", ok, err)
	}
	if err := enq.EnqueueAlarm(al2, 3); err != nil {
		t.Fatalf("new deadline on same alarm_id refused: %v", err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind='alarm.l31test' AND state='PENDING'`).Scan(&qCount); err != nil {
		t.Fatal(err)
	}
	if qCount != 1 {
		t.Fatalf("new deadline did not enqueue PENDING row: count=%d; want 1", qCount)
	}
}

func TestL31FirstbootAndSafeReadOnlyMountStayBoundToClaimedDB(t *testing.T) {
	newFoundingServer := func(t *testing.T) *httptest.Server {
		t.Helper()
		live, err := genesislive.Fetch()
		if err != nil {
			t.Fatal(err)
		}
		bodies := map[string][]byte{
			"/genesis/bundle":          live.Ring0,
			"/v1/ring5/pubkey.bundle":  live.Ring5PubkeyBundle,
			"/v1/ring5/bundle":         live.Ring5Bundle,
			"/v1/ring5/manifest":       live.Ring5Manifest,
			"/bootstrap/pubkey.bundle": live.BootstrapKey,
			"/bootstrap":               live.BootstrapPacket,
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/genesis/bundle" {
				w.Header().Set("X-Genesis-Token", "fixture-token")
			}
			body, ok := bodies[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(body)
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	t.Run("clean_linux_firstboot_through_ceremony_succeeds_and_binds_claimed_db", func(t *testing.T) {
		foundingSrv := newFoundingServer(t)
		root := t.TempDir()
		t.Chdir(root)
		home := filepath.Join(root, "home")
		dir1 := filepath.Join(root, "dir1")
		for _, d := range []string{home, dir1} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		dirLink := filepath.Join(root, "dirlink")
		if err := os.Symlink(dir1, dirLink); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		realDir1, err := filepath.EvalSymlinks(dir1)
		if err != nil {
			t.Fatal(err)
		}
		wantCanonicalDB := filepath.Join(realDir1, "nested", "aii.db")

		var modelsCalls, chatCalls atomic.Int64
		providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				modelsCalls.Add(1)
				fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
			case "/v1/chat/completions":
				chatCalls.Add(1)
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello, I am here."},"finish_reason":"stop"}]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer providerSrv.Close()

		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(home, "config.json")
		cfg.Identity = IdentityConfig{
			KeyPath:    filepath.Join(home, "identity.sec"),
			LedgerPath: filepath.Join(home, "ledger.jsonl"),
			DBPath:     filepath.Join(dirLink, "nested", "aii.db"),
		}
		cfg.Dashboard.Port = 0
		cfg.Tools.CWD = home
		cfg.Logs.Dir = filepath.Join(home, "log")
		cfg.Witness.URL = ""
		cfg.Certificate.ServerURL = "none"
		cfg.Genesis = GenesisConfig{
			ServerURL: foundingSrv.URL, FirewallURL: foundingSrv.URL, BootstrapURL: foundingSrv.URL, FetchAttempts: 1,
			AgentMemory: &AgentMemoryConfig{Off: true},
		}
		writeTestProviders(t, home, providerEntry{
			Name: "Local", APIType: "openai", URL: providerSrv.URL + "/v1",
			APIKey: "stored-birth-key", DefaultModel: "birth-model", Default: true,
		})
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}

		a := New(cfg)
		if err := a.startFirstboot(); err != nil {
			t.Fatalf("startFirstboot: %v", err)
		}
		var stopOnce sync.Once
		stop := func() { stopOnce.Do(func() { stopApp(t, a) }) }
		defer stop()
		greeting, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{
			Provider: "Local", Endpoint: providerSrv.URL + "/v1", Model: "birth-model",
		})
		if err != nil {
			t.Fatalf("clean ceremony handleGenesis failed: %v", err)
		}
		if !strings.Contains(greeting, "Hello, I am here.") {
			t.Fatalf("unexpected founding greeting: %q", greeting)
		}
		if chatCalls.Load() != 1 || modelsCalls.Load() < 1 {
			t.Fatalf("unexpected provider call counts: models=%d chat=%d; want models>=1 chat=1", modelsCalls.Load(), chatCalls.Load())
		}
		if reason, safe := a.SafeMode(); safe {
			t.Fatalf("clean ceremony first boot entered SAFE: %s", reason)
		}
		if got := a.activeIdentity(cfg.Identity).DBPath; got != wantCanonicalDB {
			t.Fatalf("activeIdentity DBPath=%q; want canonical claimed %q", got, wantCanonicalDB)
		}
		for _, p := range []string{cfg.Identity.KeyPath, cfg.Identity.LedgerPath, wantCanonicalDB, wantCanonicalDB + ".lock"} {
			if _, serr := os.Stat(p); serr != nil {
				t.Fatalf("expected artifact %s after clean ceremony birth: %v", p, serr)
			}
		}
		lf, err := os.OpenFile(wantCanonicalDB+".lock", os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		lerr := filelock.Lock(lf)
		lf.Close()
		if !errors.Is(lerr, filelock.ErrHeld) {
			t.Fatalf("expected canonical sidecar lock held while live after ceremony birth, got %v", lerr)
		}
		stop()
		lf2, err := os.OpenFile(wantCanonicalDB+".lock", os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := filelock.Lock(lf2); err != nil {
			lf2.Close()
			t.Fatalf("sidecar lock not released on shutdown: %v", err)
		}
		lf2.Close()
	})

	t.Run("firstboot_retargeted_ancestor_symlink_refuses_before_mint_and_leaves_other_dir_untouched", func(t *testing.T) {
		foundingSrv := newFoundingServer(t)

		for _, phase := range []string{"during_birth_form", "during_founding_call"} {
			t.Run(phase, func(t *testing.T) {
				root := t.TempDir()
				t.Chdir(root)
				home := filepath.Join(root, "home")
				dir1 := filepath.Join(root, "dir1")
				dir2 := filepath.Join(root, "dir2")
				for _, d := range []string{home, dir1, dir2} {
					if err := os.MkdirAll(d, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				dirLink := filepath.Join(root, "dirlink")
				if err := os.Symlink(dir1, dirLink); err != nil {
					t.Skipf("symlink creation unavailable: %v", err)
				}
				retarget := func() error {
					if err := os.Remove(dirLink); err != nil {
						return err
					}
					return os.Symlink(dir2, dirLink)
				}

				var retargetOnce sync.Once
				var modelsCalls, chatCalls atomic.Int64
				retargetErrCh := make(chan error, 1)
				providerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/v1/models":
						modelsCalls.Add(1)
						fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
					case "/v1/chat/completions":
						chatCalls.Add(1)
						if phase == "during_founding_call" {
							retargetOnce.Do(func() {
								retargetErrCh <- retarget()
							})
						}
						fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello, I am here."},"finish_reason":"stop"}]}`)
					default:
						http.NotFound(w, r)
					}
				}))
				defer providerSrv.Close()

				cfg := defaultConfig()
				cfg.SourcePath = filepath.Join(home, "config.json")
				cfg.Identity = IdentityConfig{
					KeyPath:    filepath.Join(home, "identity.sec"),
					LedgerPath: filepath.Join(home, "ledger.jsonl"),
					DBPath:     filepath.Join(dirLink, "nested", "aii.db"),
				}
				cfg.Dashboard.Port = 0
				cfg.Tools.CWD = home
				cfg.Logs.Dir = filepath.Join(home, "log")
				cfg.Witness.URL = ""
				cfg.Certificate.ServerURL = "none"
				cfg.Genesis = GenesisConfig{
					ServerURL: foundingSrv.URL, FirewallURL: foundingSrv.URL, BootstrapURL: foundingSrv.URL, FetchAttempts: 1,
					AgentMemory: &AgentMemoryConfig{Off: true},
				}
				writeTestProviders(t, home, providerEntry{
					Name: "Local", APIType: "openai", URL: providerSrv.URL + "/v1",
					APIKey: "stored-birth-key", DefaultModel: "birth-model", Default: true,
				})
				if _, err := saveConfig(cfg); err != nil {
					t.Fatal(err)
				}

				a := New(cfg)
				if err := a.startFirstboot(); err != nil {
					t.Fatalf("startFirstboot: %v", err)
				}
				defer stopApp(t, a)

				if phase == "during_birth_form" {
					if err := retarget(); err != nil {
						t.Fatalf("retarget during_birth_form: %v", err)
					}
				}

				_, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{
					Provider: "Local", Endpoint: providerSrv.URL + "/v1", Model: "birth-model",
				})
				if phase == "during_founding_call" {
					select {
					case rerr := <-retargetErrCh:
						if rerr != nil {
							t.Fatalf("retarget during_founding_call: %v", rerr)
						}
					default:
						t.Fatalf("rig: retarget callback did not execute inside chat handler (models=%d chat=%d err=%v)", modelsCalls.Load(), chatCalls.Load(), err)
					}
				}
				gotTarget, rlErr := os.Readlink(dirLink)
				if rlErr != nil || gotTarget != dir2 {
					t.Fatalf("symlink target=%q (err=%v); want %q", gotTarget, rlErr, dir2)
				}
				if err == nil || !strings.Contains(err.Error(), "changed after startup lock was taken") {
					t.Fatalf("handleGenesis err=%v (%s); want changed-after-startup-lock refusal", err, phase)
				}
				if phase == "during_birth_form" {
					if modelsCalls.Load() != 0 || chatCalls.Load() != 0 {
						t.Fatalf("during_birth_form made unnecessary provider calls before refusal: models=%d chat=%d", modelsCalls.Load(), chatCalls.Load())
					}
				} else {
					if chatCalls.Load() != 1 {
						t.Fatalf("during_founding_call chatCalls=%d; want 1", chatCalls.Load())
					}
				}
				if _, serr := os.Stat(cfg.Identity.KeyPath); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("handleGenesis minted key %s after alias retarget (%s): err=%v stat=%v", cfg.Identity.KeyPath, phase, err, serr)
				}
				if _, serr := os.Stat(cfg.Identity.LedgerPath); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("handleGenesis minted ledger %s after alias retarget (%s): err=%v stat=%v", cfg.Identity.LedgerPath, phase, err, serr)
				}
				if _, serr := os.Stat(filepath.Join(dir2, "nested")); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("handleGenesis touched retargeted dir2/nested (%s): err=%v stat=%v", phase, err, serr)
				}
			})
		}
	})

	t.Run("safe_readonly_mount_keeps_active_identity_and_recovery_list_on_mounted_db_after_alias_move", func(t *testing.T) {
		root := t.TempDir()
		t.Chdir(root)
		ledgerDir := filepath.Join(root, "ledger")
		dir1 := filepath.Join(root, "dir1")
		dir2 := filepath.Join(root, "dir2")
		for _, d := range []string{ledgerDir, dir1, dir2} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		key, record, _ := birthFixture(t, ledgerDir, "SafeMountView")
		dir1DB := filepath.Join(dir1, "aii.db")
		buildPriorProjection(t, record, dir1DB)
		tamperChain(t, key, record)

		realDir1, err := filepath.EvalSymlinks(dir1)
		if err != nil {
			t.Fatal(err)
		}
		wantMounted := filepath.Join(realDir1, "aii.db")
		rec1 := filepath.Join(realDir1, ".aii.db.format-mounted")
		rec2 := filepath.Join(dir2, ".aii.db.format-other")
		if err := os.Mkdir(rec1, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(rec2, 0o700); err != nil {
			t.Fatal(err)
		}

		dirLink := filepath.Join(root, "dirlink")
		if err := os.Symlink(dir1, dirLink); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		cfg := safebootConfig(t, ledgerDir, "SafeMountView", key, record, filepath.Join(dirLink, "aii.db"))
		a := New(cfg)
		if err := startLiveUnseededForTest(a); err != nil {
			t.Fatalf("SAFE boot failed: %v", err)
		}
		defer stopApp(t, a)
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("expected tampered chain to boot in SAFE")
		}

		if err := os.Remove(dirLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir2, dirLink); err != nil {
			t.Fatal(err)
		}

		if got := a.activeIdentity(cfg.Identity).DBPath; got != wantMounted {
			t.Fatalf("SAFE activeIdentity DBPath=%q; want mounted %q", got, wantMounted)
		}
		if got := a.databaseState().Recovery; !slices.Equal(got, []string{rec1}) {
			t.Fatalf("SAFE databaseState().Recovery=%v after alias move; want [%s]", got, rec1)
		}
	})

	t.Run("safe_memory_fallback_distinguishes_unmounted_view_after_alias_move", func(t *testing.T) {
		root := t.TempDir()
		t.Chdir(root)
		ledgerDir := filepath.Join(root, "ledger")
		dir1 := filepath.Join(root, "dir1")
		dir2 := filepath.Join(root, "dir2")
		for _, d := range []string{ledgerDir, dir1, dir2} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		key, record, _ := birthFixture(t, ledgerDir, "SafeMemoryView")
		tamperChain(t, key, record)

		rec2 := filepath.Join(dir2, ".aii.db.format-other")
		if err := os.Mkdir(rec2, 0o700); err != nil {
			t.Fatal(err)
		}

		dirLink := filepath.Join(root, "dirlink")
		if err := os.Symlink(dir1, dirLink); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		cfg := safebootConfig(t, ledgerDir, "SafeMemoryView", key, record, filepath.Join(dirLink, "aii.db"))
		a := New(cfg)
		if err := startLiveUnseededForTest(a); err != nil {
			t.Fatalf("SAFE boot failed: %v", err)
		}
		defer stopApp(t, a)
		if _, safe := a.SafeMode(); !safe {
			t.Fatal("expected tampered chain to boot in SAFE")
		}

		if err := os.Remove(dirLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir2, dirLink); err != nil {
			t.Fatal(err)
		}

		view := a.databaseView.Load()
		if view == nil || view.path != "" {
			t.Fatalf("expected in-memory databaseView with empty path, got %+v", view)
		}
		if got := a.databaseState().Recovery; len(got) != 0 {
			t.Fatalf("in-memory SAFE fallback leaked recovery dirs from moved alias: %v", got)
		}
	})
}

func TestH10L31ParentAliasRetargetedAfterClaimStaysOnLockedDirectory(t *testing.T) {
	shaFile := func(t *testing.T, p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}

	t.Run("shared_parent_alias_retargeted_before_key_wrap_and_load", func(t *testing.T) {
		root, realDir := privateFixtureHome(t)
		decoyDir := filepath.Join(root, "decoydata")
		if err := os.MkdirAll(decoyDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(root, "linkdata")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}

		keyPath, ledgerPath, dbPath := birthFixture(t, linkDir, "LockedAlias")
		buildPriorProjection(t, ledgerPath, dbPath)
		realKP, err := crypto.LoadKeyPair(filepath.Join(realDir, "identity.sec"))
		if err != nil {
			t.Fatal(err)
		}

		decoyKey, decoyLedger, decoyDB := birthFixture(t, decoyDir, "DecoyOther")
		buildPriorProjection(t, decoyLedger, decoyDB)
		decoyKP, err := crypto.LoadKeyPair(decoyKey)
		if err != nil {
			t.Fatal(err)
		}
		if decoyKP.Fingerprint() == realKP.Fingerprint() {
			t.Fatal("rig: decoy key unexpectedly matched real key")
		}
		decoyCfg := safebootConfig(t, decoyDir, "DecoyOther", decoyKey, decoyLedger, decoyDB)
		decoyApp := New(decoyCfg)
		if err := startLiveForTest(decoyApp); err != nil {
			t.Fatalf("decoy boot: %v", err)
		}
		decoyIDs := []string{"exp_decoy_0", "exp_decoy_1", "exp_decoy_2", "exp_decoy_3", "exp_decoy_4"}
		for _, id := range decoyIDs {
			appendFixtureEvent(t, decoyApp, decoyKey, id)
		}
		stopApp(t, decoyApp)

		for _, lockPath := range []string{filepath.Join(decoyDir, identityClaimName), decoyDB + ".lock"} {
			if err := os.Remove(lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("remove setup lock %s: %v", lockPath, err)
			}
			if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("setup lock still present at %s: err=%v", lockPath, err)
			}
		}

		decoyKeyBefore := shaFile(t, decoyKey)
		decoyLedgerBefore := shaFile(t, decoyLedger)
		decoyDBBefore := shaFile(t, decoyDB)

		cfg := safebootConfig(t, root, "LockedAlias", keyPath, ledgerPath, dbPath)
		snapIDs := []string{"exp_locked_snap_0", "exp_locked_snap_1"}
		afterIDs := []string{"exp_locked_after_0", "exp_locked_after_1", "exp_locked_after_2"}

		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("boot1: %v", err)
		}
		for _, id := range snapIDs {
			appendFixtureEvent(t, a, keyPath, id)
		}
		fixtureBackupPass(t, a)
		kept := continuityDoor(a).View().Snapshots
		if len(kept) == 0 {
			stopApp(t, a)
			t.Fatal("expected snapshot on realDir")
		}
		snap := kept[0].Name
		at := a.ledger.LastSeq()
		stopApp(t, a)

		a = New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("boot2: %v", err)
		}
		for _, id := range afterIDs {
			appendFixtureEvent(t, a, keyPath, id)
		}
		later := a.ledger.LastSeq()
		if err := askRestore(t, a, continuity.SourceSnapshot, snap); err != nil {
			stopApp(t, a)
			t.Fatalf("askRestore: %v", err)
		}
		stopApp(t, a)

		retargeted := false
		prevClaimStep := startupClaimStep
		t.Cleanup(func() { startupClaimStep = prevClaimStep })
		startupClaimStep = func(step string) {
			if step == "afterClaim" && !retargeted {
				if err := os.Remove(linkDir); err != nil {
					t.Errorf("remove linkDir: %v", err)
					return
				}
				if err := os.Symlink(decoyDir, linkDir); err != nil {
					t.Errorf("retarget linkDir: %v", err)
					return
				}
				retargeted = true
			}
		}

		var loadedKeyPath string
		prevLoadKey := loadKeyPair
		t.Cleanup(func() { loadKeyPair = prevLoadKey })
		loadKeyPair = func(path string) (*crypto.KeyPair, error) {
			loadedKeyPath = path
			return prevLoadKey(path)
		}
		var gotProducerGateDir string
		prevGate := producerGateFor
		t.Cleanup(func() { producerGateFor = prevGate })
		producerGateFor = func(dataDir string) (witness.ProducerGate, error) {
			gotProducerGateDir = dataDir
			return prevGate(dataDir)
		}

		a = New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("retargeted boot failed: %v", err)
		}
		defer stopApp(t, a)
		if reason, safe := a.SafeMode(); safe {
			t.Fatalf("retargeted boot entered SAFE (split authority): %s", reason)
		}
		if !retargeted {
			t.Fatal("test rig did not retarget linkDir after claimStartup")
		}
		wantRealDir, err := filepath.EvalSymlinks(realDir)
		if err != nil {
			t.Fatalf("resolve realDir: %v", err)
		}
		wantKeyPath := filepath.Join(wantRealDir, "identity.sec")
		if loadedKeyPath != wantKeyPath {
			t.Fatalf("loadKeyPair used %q, want claimed %q", loadedKeyPath, wantKeyPath)
		}
		if gotProducerGateDir != wantRealDir {
			t.Fatalf("producerGateFor used %q, want claimed %q", gotProducerGateDir, wantRealDir)
		}
		if a.keyPair.Fingerprint() != realKP.Fingerprint() {
			t.Fatalf("loaded wrong identity key: got %s, want real %s (decoy %s)", a.keyPair.Fingerprint(), realKP.Fingerprint(), decoyKP.Fingerprint())
		}

		if got := a.ledger.LastSeq(); got != at+saidRestore {
			t.Fatalf("locked restore seq=%d, want %d (at=%d + saidRestore=%d; later=%d)", got, at+saidRestore, at, saidRestore, later)
		}
		realLedger := filepath.Join(realDir, "ledger.jsonl")
		assertExperienceIDsState(t, realLedger, a, snapIDs, append(append([]string{}, afterIDs...), decoyIDs...))
		if _, err := os.Stat(filepath.Join(realDir, continuity.RestoreFailedName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected restore-failed.json in locked realDir: err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(realDir, continuity.RestoreRequestName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("restore-request.json remained in locked realDir: err=%v", err)
		}

		if got := shaFile(t, decoyKey); got != decoyKeyBefore {
			t.Fatalf("decoyDir key was modified: before=%s after=%s", decoyKeyBefore, got)
		}
		if got := shaFile(t, decoyLedger); got != decoyLedgerBefore {
			t.Fatalf("decoyDir ledger was modified: before=%s after=%s", decoyLedgerBefore, got)
		}
		if got := shaFile(t, decoyDB); got != decoyDBBefore {
			t.Fatalf("decoyDir DB was modified: before=%s after=%s", decoyDBBefore, got)
		}
		for _, untouched := range []string{
			filepath.Join(decoyDir, identityClaimName),
			decoyDB + ".lock",
			filepath.Join(decoyDir, continuity.RestoreFailedName),
			filepath.Join(decoyDir, "set-aside"),
		} {
			if _, err := os.Stat(untouched); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("decoyDir received unexpected artifact %s: err=%v", untouched, err)
			}
		}
	})

	t.Run("separate_key_path_preserved", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "realdata")
		decoyDir := filepath.Join(root, "decoydata")
		keyDir := filepath.Join(root, "keys")
		for _, d := range []string{realDir, decoyDir, keyDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		linkDir := filepath.Join(root, "linkdata")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}

		origKey, ledgerPath, dbPath := birthFixture(t, linkDir, "SeparateKey")
		sepKeyPath := filepath.Join(keyDir, "identity.sec")
		if err := os.Rename(origKey, sepKeyPath); err != nil {
			t.Fatal(err)
		}
		buildPriorProjection(t, ledgerPath, dbPath)

		decoyKey, _, _ := birthFixture(t, decoyDir, "DecoySep")
		decoyKeyBefore := shaFile(t, decoyKey)

		retargeted := false
		prevClaimStep := startupClaimStep
		t.Cleanup(func() { startupClaimStep = prevClaimStep })
		startupClaimStep = func(step string) {
			if step == "afterClaim" && !retargeted {
				if err := os.Remove(linkDir); err != nil {
					t.Errorf("remove linkDir: %v", err)
					return
				}
				if err := os.Symlink(decoyDir, linkDir); err != nil {
					t.Errorf("retarget linkDir: %v", err)
					return
				}
				retargeted = true
			}
		}
		var loadedKeyPath string
		prevLoadKey := loadKeyPair
		t.Cleanup(func() { loadKeyPair = prevLoadKey })
		loadKeyPair = func(path string) (*crypto.KeyPair, error) {
			loadedKeyPath = path
			return prevLoadKey(path)
		}

		cfg := safebootConfig(t, root, "SeparateKey", sepKeyPath, ledgerPath, dbPath)
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("separate-key boot failed: %v", err)
		}
		defer stopApp(t, a)
		if reason, safe := a.SafeMode(); safe {
			t.Fatalf("separate-key boot entered SAFE: %s", reason)
		}
		if !retargeted {
			t.Fatal("test rig did not retarget linkDir")
		}
		if loadedKeyPath != sepKeyPath {
			t.Fatalf("separate key path was altered: got %q, want %q", loadedKeyPath, sepKeyPath)
		}
		if got := shaFile(t, decoyKey); got != decoyKeyBefore {
			t.Fatalf("decoy key was modified: before=%s after=%s", decoyKeyBefore, got)
		}
	})

	t.Run("mixed_spelling_shared_alias_retargeted_before_key_load", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		realDir := filepath.Join(root, "realdata")
		decoyDir := filepath.Join(root, "decoydata")
		for _, d := range []string{realDir, decoyDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		linkDir := filepath.Join(root, "linkdata")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Chdir(root)

		relLedger := filepath.Join("linkdata", "ledger.jsonl")
		relDB := filepath.Join("linkdata", "aii.db")
		absKey := filepath.Join(root, "linkdata", "identity.sec")

		_, _, _ = birthFixture(t, linkDir, "MixedSpelling")
		buildPriorProjection(t, relLedger, relDB)
		realKP, err := crypto.LoadKeyPair(filepath.Join(realDir, "identity.sec"))
		if err != nil {
			t.Fatal(err)
		}

		decoyKey, decoyLedger, _ := birthFixture(t, decoyDir, "DecoyMixed")
		decoyKP, err := crypto.LoadKeyPair(decoyKey)
		if err != nil {
			t.Fatal(err)
		}
		if decoyKP.Fingerprint() == realKP.Fingerprint() {
			t.Fatal("rig: decoy key matched real key")
		}
		decoyKeyBefore := shaFile(t, decoyKey)
		decoyLedgerBefore := shaFile(t, decoyLedger)

		retargeted := false
		prevClaimStep := startupClaimStep
		t.Cleanup(func() { startupClaimStep = prevClaimStep })
		startupClaimStep = func(step string) {
			if step == "afterClaim" && !retargeted {
				if err := os.Remove(linkDir); err != nil {
					t.Errorf("remove linkDir: %v", err)
					return
				}
				if err := os.Symlink(decoyDir, linkDir); err != nil {
					t.Errorf("retarget linkDir: %v", err)
					return
				}
				retargeted = true
			}
		}
		var loadedKeyPath string
		prevLoadKey := loadKeyPair
		t.Cleanup(func() { loadKeyPair = prevLoadKey })
		loadKeyPair = func(path string) (*crypto.KeyPair, error) {
			loadedKeyPath = path
			return prevLoadKey(path)
		}
		var gotProducerGateDir string
		prevGate := producerGateFor
		t.Cleanup(func() { producerGateFor = prevGate })
		producerGateFor = func(dataDir string) (witness.ProducerGate, error) {
			gotProducerGateDir = dataDir
			return prevGate(dataDir)
		}

		cfg := safebootConfig(t, root, "MixedSpelling", absKey, relLedger, relDB)
		a := New(cfg)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("mixed-spelling retargeted boot failed: %v", err)
		}
		defer stopApp(t, a)
		if reason, safe := a.SafeMode(); safe {
			t.Fatalf("mixed-spelling retargeted boot entered SAFE: %s", reason)
		}
		if !retargeted {
			t.Fatal("test rig did not retarget linkDir")
		}
		wantRealDir, err := filepath.EvalSymlinks(realDir)
		if err != nil {
			t.Fatalf("resolve realDir: %v", err)
		}
		wantKeyPath := filepath.Join(wantRealDir, "identity.sec")
		if loadedKeyPath != wantKeyPath {
			t.Fatalf("mixed-spelling loadKeyPair used %q, want claimed %q", loadedKeyPath, wantKeyPath)
		}
		if gotProducerGateDir != wantRealDir {
			t.Fatalf("mixed-spelling producerGateFor used %q, want claimed %q", gotProducerGateDir, wantRealDir)
		}
		if a.keyPair.Fingerprint() != realKP.Fingerprint() {
			t.Fatalf("mixed-spelling loaded wrong key: got %s, want real %s (decoy %s)", a.keyPair.Fingerprint(), realKP.Fingerprint(), decoyKP.Fingerprint())
		}
		if got := shaFile(t, decoyKey); got != decoyKeyBefore {
			t.Fatalf("decoy key modified: before=%s after=%s", decoyKeyBefore, got)
		}
		if got := shaFile(t, decoyLedger); got != decoyLedgerBefore {
			t.Fatalf("decoy ledger modified: before=%s after=%s", decoyLedgerBefore, got)
		}
	})
}

func TestH10L31RollbackPredicateAndBootMarkerUseClaimedDirectoryWhenAliasMoves(t *testing.T) {
	if ranWithPrivateUpdateTarget(t) {
		return
	}

	t.Run("safe_record_preserves_armed_rollback_and_writes_no_marker", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "realdata")
		decoyDir := filepath.Join(root, "decoydata")
		for _, d := range []string{realDir, decoyDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		linkDir := filepath.Join(root, "linkdata")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}

		keyPath, ledgerPath, dbPath := birthFixture(t, linkDir, "ArmedSafe")
		buildPriorProjection(t, ledgerPath, dbPath)
		tamperChain(t, filepath.Join(realDir, "identity.sec"), filepath.Join(realDir, "ledger.jsonl"))

		armedUpdate(t, realDir)
		if updates.RollbackArmed(decoyDir) {
			t.Fatal("rig: decoyDir unexpectedly had an armed rollback")
		}

		retargeted := false
		prevClaimStep := startupClaimStep
		t.Cleanup(func() { startupClaimStep = prevClaimStep })
		startupClaimStep = func(step string) {
			if step == "afterClaim" && !retargeted {
				if err := os.Remove(linkDir); err != nil {
					t.Errorf("remove linkDir: %v", err)
					return
				}
				if err := os.Symlink(decoyDir, linkDir); err != nil {
					t.Errorf("retarget linkDir: %v", err)
					return
				}
				retargeted = true
			}
		}

		cfg := safebootConfig(t, root, "ArmedSafe", keyPath, ledgerPath, dbPath)
		a := New(cfg)
		if err := a.startLive(); err != nil {
			t.Fatalf("startLive with tampered record failed: %v", err)
		}
		reason, held := a.SafeMode()
		stopApp(t, a)
		if !retargeted {
			t.Fatal("test rig did not retarget linkDir")
		}
		if !held {
			t.Fatal("expected tampered record to enter SAFE")
		}
		if !strings.Contains(reason, rollbackArmedSays) {
			t.Fatalf("SAFE reason omitted armed-rollback notice: %q", reason)
		}
		if !updates.RollbackArmed(realDir) {
			t.Fatal("armed update rollback on claimed realDir was retired during SAFE boot")
		}
		if fileExists(filepath.Join(realDir, ".boot_completed")) || fileExists(filepath.Join(decoyDir, ".boot_completed")) {
			t.Fatalf("healthy boot marker written despite armed rollback: real=%v decoy=%v",
				fileExists(filepath.Join(realDir, ".boot_completed")), fileExists(filepath.Join(decoyDir, ".boot_completed")))
		}
	})

	armedRing5Unreachable := func(t *testing.T, name string) (a *App, realDir, decoyDir string, err error) {
		t.Helper()
		root := t.TempDir()
		realDir = filepath.Join(root, "realdata")
		decoyDir = filepath.Join(root, "decoydata")
		for _, d := range []string{realDir, decoyDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		linkDir := filepath.Join(root, "linkdata")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}

		keyPath, ledgerPath, dbPath := birthFixture(t, linkDir, name)
		buildPriorProjection(t, ledgerPath, dbPath)
		armedUpdate(t, realDir)
		if updates.RollbackArmed(decoyDir) {
			t.Fatal("rig: decoyDir unexpectedly had an armed rollback")
		}

		retargeted := false
		prevClaimStep := startupClaimStep
		t.Cleanup(func() { startupClaimStep = prevClaimStep })
		startupClaimStep = func(step string) {
			if step == "afterClaim" && !retargeted {
				if err := os.Remove(linkDir); err != nil {
					t.Errorf("remove linkDir: %v", err)
					return
				}
				if err := os.Symlink(decoyDir, linkDir); err != nil {
					t.Errorf("retarget linkDir: %v", err)
					return
				}
				retargeted = true
			}
		}

		cfg := safebootConfig(t, root, name, keyPath, ledgerPath, dbPath)
		cfg.Genesis.FirewallURL = "http://127.0.0.1:1"
		cfg.Genesis.FetchAttempts = 1
		a = New(cfg)
		err = a.startLive()
		if !retargeted {
			stopApp(t, a)
			t.Fatal("test rig did not retarget linkDir")
		}
		return a, realDir, decoyDir, err
	}
	noMarker := func(t *testing.T, realDir, decoyDir string) {
		t.Helper()
		if fileExists(filepath.Join(realDir, ".boot_completed")) || fileExists(filepath.Join(decoyDir, ".boot_completed")) {
			t.Fatalf("healthy boot marker written despite armed rollback: real=%v decoy=%v",
				fileExists(filepath.Join(realDir, ".boot_completed")), fileExists(filepath.Join(decoyDir, ".boot_completed")))
		}
	}

	t.Run("ring5_unreachable_ends_for_rollback_on_claimed_dir", func(t *testing.T) {
		whereAnEndedStartIsStartedAgain(t)
		a, realDir, decoyDir, err := armedRing5Unreachable(t, "ArmedRing5")
		stopApp(t, a)
		if err == nil || !strings.Contains(err.Error(), "fetch Ring 5") {
			t.Fatalf("expected Ring 5 unreachable start with armed rollback to end on fetch Ring 5, got err=%v", err)
		}
		if !updates.RollbackArmed(realDir) {
			t.Fatal("armed update rollback on claimed realDir was retired on Ring 5 failure")
		}
		noMarker(t, realDir, decoyDir)
	})

	t.Run("ring5_unreachable_holds_the_page_for_rollback_on_claimed_dir_where_nothing_restarts", func(t *testing.T) {
		prev := endedStartsRestart
		t.Cleanup(func() { endedStartsRestart = prev })
		endedStartsRestart = false
		caught := catchRetries(t)
		a, realDir, decoyDir, err := armedRing5Unreachable(t, "ArmedRing5Held")
		reason, held := a.SafeMode()
		stopApp(t, a)
		if err != nil {
			t.Fatalf("where nothing starts it again the start holds its page rather than ending: %v", err)
		}
		if !held || !strings.Contains(reason, "fetch Ring 5") || !strings.Contains(reason, "an update installed this program and it has not completed a boot") {
			t.Fatalf("the page does not hold the Ring 5 step with the armed rollback's retry: held=%v %q", held, reason)
		}
		if len(caught.delays) != 1 {
			t.Fatalf("the held start armed %d retries of itself, want 1", len(caught.delays))
		}
		if !updates.RollbackArmed(realDir) {
			t.Fatal("armed update rollback on claimed realDir was retired on Ring 5 failure")
		}
		noMarker(t, realDir, decoyDir)
	})
}
