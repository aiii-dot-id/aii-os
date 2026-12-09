package app

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (a *App) turnCancelRegistered() bool {
	a.turnMu.Lock()
	defer a.turnMu.Unlock()
	return a.turnCancel != nil
}

func (a *App) resetModeForTest() {
	a.mode.mu.Lock()
	a.mode.mode = ModeNormal
	a.mode.reason, a.mode.trigger, a.mode.detail = "", 0, ""
	a.mode.since = time.Time{}
	a.mode.witnessFails = 0
	a.mode.mu.Unlock()
	if a.store != nil {

		a.store.SetFrozen(false, "")
	}
	a.stopSafeBeacon()
}

func newBareApp(t testing.TB, cfg *Config) *App {
	t.Helper()
	a := New(cfg)
	t.Cleanup(func() { stopApp(t, a) })
	return a
}

func maintApp(t *testing.T) (*App, string, string) {
	t.Helper()
	home, dir := privateFixtureHome(t)
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Maint")
	buildPriorProjection(t, ledgerPath, dbPath)
	a := newBareApp(t, &Config{
		SourcePath: filepath.Join(home, "config.json"),
		Identity:   IdentityConfig{LedgerPath: ledgerPath, DBPath: dbPath, KeyPath: keyPath},
	})
	st, err := store.NewForTest(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	a.store = st
	lg, err := ledger.New(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	a.ledger = lg
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	a.door = &ledgerAdapter{Ledger: lg, kp: kp, st: st}
	return a, dir, keyPath
}

func appendFixtureEvent(t *testing.T, a *App, keyPath, id string) {
	t.Helper()

	if _, err := a.door.Append(ledger.EventExperienceCreate, 3,
		map[string]any{
			"id": id, "content": "observed " + id, "category": "observation", "provenance": "self",
		}, ""); err != nil {
		t.Fatal(err)
	}
}

func live(t *testing.T, a *App, turns int) {
	t.Helper()
	for i := 0; i < turns; i++ {
		if err := a.store.AddConversationTurn("operator", "a turn the record never holds"); err != nil {
			t.Fatal(err)
		}
		if err := a.store.IncrementLifetimeTicks(); err != nil {
			t.Fatal(err)
		}
	}
}

var snapshotNameRe = regexp.MustCompile(`^ledger-([0-9]{8}T[0-9]{6}Z)-seq([0-9]+)(-ondemand)?(\.tar\.age)?$`)

func continuityDoor(a *App) *dashboard.ContinuityHooks {
	h := &dashboard.WSHandler{}
	a.continuity.WireHooks(h)
	return h.Continuity
}

func maintenancePass(t testing.TB, a *App) {
	t.Helper()
	a.continuity.AlarmOwner().OnAlarm(t.Context(), "", "", 0, "")
}

func askedSnapshot(t testing.TB, a *App) (dashboard.ContinuitySnapshot, error) {
	t.Helper()
	door := continuityDoor(a)

	deadline := time.Now().Add(60 * time.Second)
	for {
		v, err := door.Take(t.Context())
		if err == nil {
			for _, snapshot := range v.Snapshots {
				if snapshot.OnDemand {
					return snapshot, nil
				}
			}
			return dashboard.ContinuitySnapshot{}, errors.New("the page lists no requested snapshot after Back up now")
		}
		if !strings.Contains(err.Error(), "maintenance pass is running") || time.Now().After(deadline) {
			return dashboard.ContinuitySnapshot{}, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func askRestore(t testing.TB, a *App, source, name string) error {
	t.Helper()
	door := continuityDoor(a)
	plan, err := door.RestorePlan(source, name)
	if err != nil {
		return err
	}
	return door.Restore(source, name, plan.ConfirmText)
}
