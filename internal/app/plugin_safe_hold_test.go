package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

type safeHoldRuntime struct {
	mu        sync.Mutex
	gates     map[string]chan struct{}
	starts    map[string]int
	cancelled map[string]int
	stops     map[string]int
}

func (r *safeHoldRuntime) Verify(_ context.Context, pkg string) (pluginfacility.Evidence, error) {
	return pluginfacility.Evidence{ID: "org.example." + pkg, Version: "1.0.0", Package: pkg, PackageHash: "hash:" + pkg, Tier: "T3"}, nil
}
func (r *safeHoldRuntime) Prepare(_ context.Context, ev pluginfacility.Evidence) (pluginfacility.Prepared, error) {
	return pluginfacility.Prepared{Evidence: ev, Present: true}, nil
}
func (r *safeHoldRuntime) Acquire(context.Context, pluginfacility.Prepared, func(pluginfacility.MaterialStatus)) error {
	return nil
}
func (r *safeHoldRuntime) Start(ctx context.Context, p pluginfacility.Prepared, _ *pluginfacility.Lease) (pluginfacility.Running, error) {
	pkg := p.Evidence.Package
	r.mu.Lock()
	r.starts[pkg]++
	gate := r.gates[pkg]
	r.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			r.mu.Lock()
			r.cancelled[pkg]++
			r.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	act := &pluginhost.Activation{ID: p.Evidence.ID, Version: p.Evidence.Version, Package: pkg}
	if pkg == "native" {
		// A native program on the native T3 lane: what SAFE stops.
		act.Plugin = &pluginhost.ActivePlugin{ID: p.Evidence.ID, Runtime: "native_t3_component"}
	}
	return act, nil
}
func (r *safeHoldRuntime) Health(context.Context, pluginfacility.Running) error { return nil }
func (r *safeHoldRuntime) Redirect(pluginfacility.Running, pluginfacility.Running) error {
	return nil
}
func (r *safeHoldRuntime) Stop(_ context.Context, run pluginfacility.Running) (pluginfacility.Retirement, error) {
	r.mu.Lock()
	r.stops[run.(*pluginhost.Activation).Package]++
	r.mu.Unlock()
	return pluginfacility.Retirement{Established: true}, nil
}
func (r *safeHoldRuntime) count(m map[string]int, pkg string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return m[pkg]
}

func TestSAFEHoldsThePluginLifecycleStill(t *testing.T) {
	rt := &safeHoldRuntime{gates: map[string]chan struct{}{"rising": make(chan struct{})},
		starts: map[string]int{}, cancelled: map[string]int{}, stops: map[string]int{}}
	a := &App{cfg: &Config{Plugins: PluginsConfig{Autoload: "T0"}}, sweepPoke: make(chan struct{}, 4)}
	f := pluginfacility.New(pluginfacility.Config{Runtime: rt})
	a.facilityOnce.Do(func() { a.facility = f })
	ctx, cancel := context.WithCancel(context.Background())
	f.Attach(ctx)
	t.Cleanup(func() { cancel(); f.Close(); a.resetModeForTest() })
	tier, _, _ := autoloadTier("T0")
	observe := func(pkgs ...string) {
		set := make([]pluginfacility.Observed, 0, len(pkgs))
		for _, p := range pkgs {
			set = append(set, pluginfacility.Observed{ID: "org.example." + p, Package: p, Hash: "hash:" + p})
		}
		f.Observe(set, a.pluginPolicy(*a.cfg, tier, false))
	}
	state := func(id string) pluginfacility.State {
		for _, v := range f.Snapshot().Instances {
			if v.ID == id {
				return v.State
			}
		}
		return ""
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	const serving, native, rising = "org.example.serving", "org.example.native", "org.example.rising"

	observe("serving", "native")
	wait("a module and a native program to serve", func() bool {
		return state(serving) == pluginfacility.StateActive && state(native) == pluginfacility.StateActive
	})
	observe("serving", "native", "rising")
	wait("another to be on its way up", func() bool { return rt.count(rt.starts, "rising") == 1 })
	if pol := a.pluginPolicy(*a.cfg, tier, false); pol.Hold {
		t.Fatal("the policy holds before SAFE")
	}

	a.enterSafe("test: the chain does not verify")

	// What was on its way up is withdrawn — by SAFE's own entry, with no
	// scan and nobody poking anything.
	wait("the start in flight to be abandoned", func() bool { return rt.count(rt.cancelled, "rising") == 1 })
	pol := a.pluginPolicy(*a.cfg, tier, false)
	if !pol.Hold || !strings.Contains(pol.HoldWhy, "SAFE") || !strings.Contains(pol.HoldWhy, "the chain does not verify") {
		t.Fatalf("the policy does not carry the hold and its reason: %+v", pol)
	}
	select {
	case <-a.sweepPoke:
	default:
		t.Error("SAFE's entry asked for no pass over the plugins")
	}

	// THE NATIVE PROGRAM THAT SERVED IS STOPPED (D436.3), off SAFE's own
	// stack, and said stopped only once its stop has answered.
	wait("the native program to be stopped", func() bool { return rt.count(rt.stops, "native") == 1 })
	wait("its stop to be said", func() bool {
		for _, v := range a.pluginFacility().Snapshot().Instances {
			if v.ID == native {
				return v.HeldStop == pluginfacility.HeldStopStopped
			}
		}
		return false
	})

	// The pass SAFE asked for: the page says held, and says why.
	a.rescanPlugins(ctx)
	a.applyFacilitySnapshot()
	rowOf := func(id string) *dashboard.PluginPendingView {
		for _, v := range a.pluginPendingViews() {
			if v.ID == id {
				v := v
				return &v
			}
		}
		return nil
	}
	if row := rowOf(rising); row == nil || row.Phase != lifeHeld || !strings.Contains(row.Summary, "SAFE") || row.SafeStop != "" {
		t.Fatalf("what SAFE keeps from starting is not on the page as held: %+v", row)
	}
	if row := rowOf(native); row == nil || row.Phase != lifeHeld || row.SafeStop != string(pluginfacility.HeldStopStopped) ||
		row.Summary != "Stopped when SAFE began. It can start again at the next start that passes." {
		t.Fatalf("the native program SAFE stopped is not on the page as stopped: %+v", row)
	}
	if row := rowOf(serving); row != nil {
		t.Fatalf("a module that serves is not held on the page: %+v", row)
	}

	// NOTHING STARTS WHILE SAFE HOLDS: not Try again, not another scan,
	// not new code dropped beside what serves.
	if err := a.RetryPlugin(rising); err != nil {
		t.Fatal(err)
	}
	if err := a.RetryPlugin(native); err != nil {
		t.Fatal(err)
	}
	observe("serving", "native", "rising", "arrived-during-safe")
	a.rescanPlugins(ctx)
	time.Sleep(150 * time.Millisecond)
	if n := rt.count(rt.starts, "rising"); n != 1 {
		t.Errorf("a child was started %d more time(s) while SAFE held", n-1)
	}
	if n := rt.count(rt.starts, "native"); n != 1 {
		t.Errorf("the native program SAFE stopped was started %d more time(s) while SAFE held", n-1)
	}
	if n := rt.count(rt.starts, "arrived-during-safe"); n != 0 {
		t.Error("a package that arrived during SAFE was started")
	}
	// A MODULE THAT SERVES IS NOT TOUCHED: it is held where it is asked
	// to act (the registry's SAFE gate), and it is not stopped.
	if state(serving) != pluginfacility.StateActive || rt.count(rt.stops, "serving") != 0 {
		t.Errorf("SAFE stopped a module that serves: state=%s stops=%d", state(serving), rt.count(rt.stops, "serving"))
	}
	// An uninstall is still an uninstall.
	observe("rising")
	wait("an uninstall during SAFE to stop the plugin", func() bool { return rt.count(rt.stops, "serving") == 1 })
}
