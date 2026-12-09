package app

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/tlsfault"
	"github.com/coder/websocket"
)

func TestConnectedPagesSeeContinuityWhenTheCauseChanges(t *testing.T) {
	dir := t.TempDir()
	key, record, db := birthFixture(t, dir, "ContinuityFixture")
	a := New(safebootConfig(t, dir, "ContinuityFixture", key, record, db))
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	pages := []*websocket.Conn{openReadingPage(t, a.dashboard), openReadingPage(t, a.dashboard)}
	for _, page := range pages {
		sendQuery(t, page, "continuity")
		m := readUntil(t, page, func(m *dashboard.ServerMessage) bool { return m.Continuity != nil })
		if m.Continuity.Mode != "" {
			t.Fatalf("fixture started in %q", m.Continuity.Mode)
		}
	}
	dark := errors.New("no witness answer")
	certificate := &tlsfault.Fault{Host: "fixture.invalid", Reason: tlsfault.KeyNotPinned}
	failed := func() { a.witnessAttempt(dark) }
	refused := func() { a.witnessAttempt(certificate) }
	succeeded := func() { a.witnessAttempt(nil) }
	var priorReason, priorSince string
	for i, step := range []struct {
		name, mode string
		act        func()
		push       bool
	}{
		{"first missed probe", "", failed, false},
		{"second missed probe", "", failed, false},
		{"third missed probe", "degraded_witness", failed, true},
		{"certificate refused", "degraded_witness", refused, true},
		{"same certificate refusal", "degraded_witness", refused, false},
		{"witness recovered", "", succeeded, true},
		{"integrity failure", "safe", func() { a.enterSafe("fixture integrity failure") }, true},
		{"witness success under SAFE", "safe", succeeded, false},
		{"held cause cleared", "safe", func() { a.sayHeldCauseCleared("fixture cause cleared") }, true},
	} {
		step.act()
		want, err := a.continuityState()
		if err != nil || want.Mode != step.mode {
			t.Fatalf("%s: independent state=%+v error=%v", step.name, want, err)
		}
		if i == 3 && (want.DegradedWhy == "" || want.DegradedSince == "") {
			t.Fatal("the fixture did not produce a dated certificate refusal")
		}
		if i == 4 && (want.DegradedWhy != priorReason || want.DegradedSince != priorSince) {
			t.Fatal("the same refusal changed its reason or start time")
		}
		if i == 6 && want.SafeReason == "" || i == 8 && want.SafeCleared != "fixture cause cleared" {
			t.Fatalf("%s: missing SAFE diagnosis: %+v", step.name, want)
		}
		priorReason, priorSince = want.DegradedWhy, want.DegradedSince
		marker := uint64(8000 + i)

		if !step.push {
			a.dashboard.BroadcastOverlayChanged(marker, nil)
		}
		for seat, page := range pages {
			var seen []*dashboard.ContinuityState
			readUntil(t, page, func(m *dashboard.ServerMessage) bool {
				if m.Continuity != nil {
					seen = append(seen, m.Continuity)
					if step.push {
						return true
					}
				}
				return m.Type == "overlay_changed" && m.Token == marker
			})
			if !step.push {
				if len(seen) != 0 {
					t.Errorf("%s: page %d got %d repeated updates", step.name, seat, len(seen))
				}
				continue
			}
			if len(seen) != 1 {
				t.Errorf("%s: page %d got %d updates for mode %q", step.name, seat, len(seen), want.Mode)
				continue
			}
			got := seen[0]
			if got.Mode != want.Mode || got.DegradedSince != want.DegradedSince || got.DegradedWhy != want.DegradedWhy ||
				got.SafeReason != want.SafeReason || got.SafeCleared != want.SafeCleared {
				t.Errorf("%s: page %d state %+v, independent state %+v", step.name, seat, got, want)
			}
		}
	}
}

func TestSafeEntryReturnsWhileAPagesContinuityReadIsParked(t *testing.T) {
	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.KeyPath = filepath.Join(dir, "identity.key")
	cfg.Dashboard.Host, cfg.Dashboard.Port, cfg.Dashboard.TLS = "127.0.0.1", 0, false
	a := New(cfg)
	reading, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	d, err := a.newDashboard(&dashboard.WSHandler{GetContinuity: func() (*dashboard.ContinuityState, error) {
		close(reading)
		<-release
		return &dashboard.ContinuityState{Mode: "safe"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	a.dashboard = d
	if _, err := d.Start(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })

	openReadingPage(t, d)
	t.Cleanup(func() { close(release); <-returned; a.stopSafeBeacon(); a.bgWG.Wait() })
	go func() { a.enterSafe("fixture integrity failure"); close(returned) }()
	select {
	case <-reading:
	case <-time.After(3 * time.Second):
		t.Fatal("the open page never began its continuity read")
	}
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("SAFE entry waited for the page's continuity read")
	}
	if _, held := a.SafeMode(); !held {
		t.Fatal("SAFE entry returned without entering SAFE")
	}
}

func TestARecoveredWitnessAnchorsWhileDashboardDeliveryIsParked(t *testing.T) {
	gate := withTestGate(t)
	gate.mu.Lock()
	gate.refuseAdmit = true
	gate.mu.Unlock()
	fixture := newSealedFixture(t)
	a := New(fixture.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	page := openReadingPage(t, a.dashboard)
	reading, release := make(chan struct{}), make(chan struct{})
	var park, unpark sync.Once
	t.Cleanup(func() { unpark.Do(func() { close(release) }) })
	a.dashboard.SwapHandler(&dashboard.WSHandler{GetContinuity: func() (*dashboard.ContinuityState, error) {
		snapshot, err := a.continuityState()
		park.Do(func() { close(reading); <-release })
		return snapshot, err
	}})

	go func() {
		for i := 0; i < 3; i++ {
			a.witnessAttempt(errors.New("fixture witness dark"))
		}
	}()
	select {
	case <-reading:
	case <-time.After(3 * time.Second):
		t.Fatal("degraded continuity read never parked")
	}
	asked, seq := fixture.witness.StatusAsks(), a.anchorer.LastAnchoredSeq()
	returned := make(chan struct{})
	go func() { a.witnessPass(t.Context(), a.anchorer); close(returned) }()
	t.Cleanup(func() { unpark.Do(func() { close(release) }); <-returned })

	select {
	case <-returned:
	case <-time.After(time.Minute):
		t.Fatal("dashboard delivery held the recovered witness pass: it had not returned while delivery stayed parked")
	}
	select {
	case <-release:
		t.Fatal("delivery was released before the pass returned: the boundary did not hold")
	default:
	}
	if a.anchorer.LastAnchoredSeq() <= seq || fixture.witness.StatusAsks() != asked+1 {
		t.Fatal("the pass returned without its probe and a fresh anchor")
	}
	gate.mu.Lock()
	admissions := gate.admissions
	gate.mu.Unlock()
	if admissions == 0 {
		t.Fatal("the pass never asked the test's producer gate: the seam was not on its path")
	}
	unpark.Do(func() { close(release) })
	for _, want := range []string{"degraded_witness", ""} {
		frame := readUntil(t, page, func(m *dashboard.ServerMessage) bool { return m.Continuity != nil })
		if frame.Continuity.Mode != want {
			t.Fatalf("open page got %q, want %q", frame.Continuity.Mode, want)
		}
	}
}
