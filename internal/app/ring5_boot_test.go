package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func startLiveForTest(a *App) error {
	if path := a.configSnapshot().Identity.DBPath; path != "" {
		_ = store.SeedForTest(path)
	}
	return startLiveUnseededForTest(a)
}

func startLiveUnseededForTest(a *App) error {
	if err := startLiveUnsettled(a); err != nil {
		return err
	}
	if !settlePlugins(a, 30*time.Second) {
		stuck := inFlight(a)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return errors.Join(fmt.Errorf("the plugins never settled: %s", strings.Join(stuck, "; ")), a.Shutdown(ctx))
	}
	return nil
}

func startLiveUnsettled(a *App) error {
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		return err
	}
	a.ring5Content = ring5
	return a.startLive()
}

func TestMissingRing5EntersSafeBeforeReplay(t *testing.T) {
	checkMissingRing5(t, false)
}

func TestMissingRing5PreservesAnArmedRollback(t *testing.T) {
	if ranWithPrivateUpdateTarget(t) {
		return
	}
	checkMissingRing5(t, true)
}

func checkMissingRing5(t *testing.T, armed bool) {
	t.Helper()
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "NoRing5")
	buildPriorProjection(t, ledgerPath, dbPath)
	before, mtime := fileDigest(t, dbPath)

	cfg := safebootConfig(t, dir, "NoRing5", keyPath, ledgerPath, dbPath)
	cfg.Genesis.FirewallURL = ""
	if armed {
		armedUpdate(t, dir)
	}
	marker := filepath.Join(dir, ".boot_completed")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no boot marker before starting the fixture, stat: %v", err)
	}
	priorOpen := openForStartup
	t.Cleanup(func() { openForStartup = priorOpen })
	opens := 0
	openForStartup = func(ctx context.Context, path string, h store.MirrorHead, src store.EventSource) (*store.Store, error) {
		opens++
		return priorOpen(ctx, path, h, src)
	}
	a := New(cfg)
	stop := sync.OnceFunc(func() { stopApp(t, a) })
	t.Cleanup(stop)
	if err := a.startLive(); err != nil {
		t.Fatalf("missing Ring 5 must enter SAFE: %v", err)
	}
	reason, safe := a.SafeMode()
	if !safe || !strings.Contains(reason, "security_posture.absent") {
		t.Fatalf("SAFE reason = %q", reason)
	}
	if got := strings.Contains(reason, "restarting rolls back to the previous version"); got != armed {
		t.Fatalf("Ring 5 SAFE reason reported rollback = %t, want %t: %s", got, armed, reason)
	}
	if opens != 0 {
		t.Fatalf("missing Ring 5 reached projection replay %d times", opens)
	}
	if got := a.rings.GetContent(ring.Ring5); got != "" {
		t.Fatalf("missing Ring 5 was replaced with local content: %q", got)
	}
	if a.timeFac != nil || a.live.Load() {
		t.Fatal("missing Ring 5 started the live runtime")
	}

	_, err := os.Stat(marker)
	if (armed && !errors.Is(err, os.ErrNotExist)) || (!armed && err != nil) {
		t.Fatalf("wrong Ring 5 boot marker with rollback armed = %t: stat = %v", armed, err)
	}

	stop()
	after, afterMtime := fileDigest(t, dbPath)
	if after != before || !afterMtime.Equal(mtime) {
		t.Fatal("Ring 5 refusal modified the prior projection")
	}
}
