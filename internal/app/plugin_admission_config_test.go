package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestAdmissionKnobsLoadAndReachThePolicy(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		bad     bool
	}{
		{`{}`, false},
		{`{"admission_device_reserve_bytes":{}}`, false},
		{`{"admission_memory_reserve_bytes":1073741824,"admission_memory_budget_bytes":8589934592,"max_concurrent_starts":2,"admission_device_reserve_bytes":{"vulkan":1073741824,"cuda":2147483648}}`, false},
		{`{"admission_memory_reserve_bytes":-1}`, true},
		{`{"admission_memory_budget_bytes":-5}`, true},
		{`{"max_concurrent_starts":-2}`, true},
		{`{"admission_device_reserve_bytes":{"cpu":1024}}`, true},
		{`{"admission_device_reserve_bytes":{"Vulkan":1024}}`, true},
		{`{"admission_device_reserve_bytes":{"vulkan":-1}}`, true},
		{`{"admission_device_reserve_bytes":{"":1024}}`, true},
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"plugins":{"runtime":`+tc.runtime+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if tc.bad {
			if err == nil {
				t.Fatalf("a negative or invalid admission knob loaded: %s", tc.runtime)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.runtime, err)
		}
		a := &App{cfg: cfg}
		pol := a.pluginPolicy(*cfg, 0, false)
		want := pluginfacility.AdmissionPolicy{
			ReserveBytes:        cfg.Plugins.Runtime.AdmissionMemoryReserveBytes,
			BudgetBytes:         cfg.Plugins.Runtime.AdmissionMemoryBudgetBytes,
			MaxConcurrentStarts: cfg.Plugins.Runtime.MaxConcurrentStarts,
			DeviceReserveBytes:  cfg.Plugins.Runtime.AdmissionDeviceReserveBytes,
		}
		if !pol.Admission.Equal(want) {
			t.Fatalf("the policy carries the knobs: %+v, want %+v", pol.Admission, want)
		}
		if pol.Admission.DeviceReserveBytes != nil {
			snap := a.configSnapshot()
			snap.Plugins.Runtime.AdmissionDeviceReserveBytes["vulkan"] = 99
			if a.cfg.Plugins.Runtime.AdmissionDeviceReserveBytes["vulkan"] == 99 {
				t.Fatal("configSnapshot aliased AdmissionDeviceReserveBytes map")
			}
			pol.Admission.DeviceReserveBytes["vulkan"] = 77
			if cfg.Plugins.Runtime.AdmissionDeviceReserveBytes["vulkan"] == 77 {
				t.Fatal("pluginAdmissionPolicy aliased AdmissionDeviceReserveBytes map")
			}
		}
	}

	l := pluginLifecycle{phase: lifeStarting, note: "waiting for 3.0 GB of host memory: 1.0 GB free of 16.0 GB, 12.0 GB reserved by other engines"}
	if got := lifecycleText(l); !strings.Contains(got, "waiting for 3.0 GB") {
		t.Fatalf("the admission sentence reaches the card: %q", got)
	}
}

func TestConfigSnapshotIsolatesExplicitEmptyDeviceReserveMapAndKeepsOmittedNil(t *testing.T) {
	t.Run("explicit_empty_map_isolated", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"plugins":{"runtime":{"admission_device_reserve_bytes":{}}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.Plugins.Runtime.AdmissionDeviceReserveBytes == nil || len(cfg.Plugins.Runtime.AdmissionDeviceReserveBytes) != 0 {
			t.Fatalf("expected non-nil empty reserve map from explicit {}, got %#v", cfg.Plugins.Runtime.AdmissionDeviceReserveBytes)
		}
		a := &App{cfg: cfg}
		snap1 := a.configSnapshot()
		if snap1.Plugins.Runtime.AdmissionDeviceReserveBytes == nil || len(snap1.Plugins.Runtime.AdmissionDeviceReserveBytes) != 0 {
			t.Fatalf("expected non-nil empty reserve map in first snapshot, got %#v", snap1.Plugins.Runtime.AdmissionDeviceReserveBytes)
		}
		snap1.Plugins.Runtime.AdmissionDeviceReserveBytes["vulkan"] = 1024
		snap2 := a.configSnapshot()
		if len(snap2.Plugins.Runtime.AdmissionDeviceReserveBytes) != 0 {
			t.Fatalf("mutating explicit empty reserve map on first snapshot leaked into second snapshot: %#v", snap2.Plugins.Runtime.AdmissionDeviceReserveBytes)
		}
		if len(a.cfg.Plugins.Runtime.AdmissionDeviceReserveBytes) != 0 {
			t.Fatalf("mutating explicit empty reserve map on first snapshot leaked into app config: %#v", a.cfg.Plugins.Runtime.AdmissionDeviceReserveBytes)
		}
	})

	t.Run("omitted_setting_stays_nil", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"plugins":{"runtime":{}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.Plugins.Runtime.AdmissionDeviceReserveBytes != nil {
			t.Fatalf("expected nil reserve map when omitted, got %#v", cfg.Plugins.Runtime.AdmissionDeviceReserveBytes)
		}
		a := &App{cfg: cfg}
		snap := a.configSnapshot()
		if snap.Plugins.Runtime.AdmissionDeviceReserveBytes != nil {
			t.Fatalf("expected nil reserve map in snapshot when omitted, got %#v", snap.Plugins.Runtime.AdmissionDeviceReserveBytes)
		}
	})
}

func TestHostCapacityMeasuresOrSaysItCannot(t *testing.T) {
	av := hostCapacity{}.Measure()
	if av.HostKnown && (av.HostTotal <= 0 || av.HostAvailable <= 0 || av.HostAvailable > av.HostTotal) {
		t.Fatalf("a known measurement must be coherent: %+v", av)
	}
	t.Logf("host capacity: known=%v total=%d available=%d", av.HostKnown, av.HostTotal, av.HostAvailable)
}

type staticDeviceCapacity struct{ av pluginfacility.Availability }

func (s staticDeviceCapacity) Measure() pluginfacility.Availability { return s.av }

type deviceReserveFenceRuntime struct {
	mu      sync.Mutex
	needDev int64
	starts  int
}

func (r *deviceReserveFenceRuntime) Verify(_ context.Context, pkg string) (pluginfacility.Evidence, error) {
	return pluginfacility.Evidence{ID: "org.example." + pkg, Version: "1.0.0", Package: pkg, PackageHash: "hash:" + pkg, ManifestHash: "m", Tier: "T1"}, nil
}
func (r *deviceReserveFenceRuntime) Prepare(_ context.Context, ev pluginfacility.Evidence) (pluginfacility.Prepared, error) {
	need := r.needDev
	return pluginfacility.Prepared{
		Evidence:    ev,
		Present:     true,
		HostBytes:   1 << 30,
		DeviceBytes: &need,
		Backend:     "vulkan",
	}, nil
}
func (r *deviceReserveFenceRuntime) Acquire(context.Context, pluginfacility.Prepared, func(pluginfacility.MaterialStatus)) error {
	return nil
}
func (r *deviceReserveFenceRuntime) Start(_ context.Context, p pluginfacility.Prepared, _ *pluginfacility.Lease) (pluginfacility.Running, error) {
	r.mu.Lock()
	r.starts++
	r.mu.Unlock()
	return &pluginhost.Activation{ID: p.Evidence.ID, Version: p.Evidence.Version, Package: p.Evidence.Package}, nil
}
func (r *deviceReserveFenceRuntime) Health(context.Context, pluginfacility.Running) error {
	return nil
}
func (r *deviceReserveFenceRuntime) Redirect(pluginfacility.Running, pluginfacility.Running) error {
	return nil
}
func (r *deviceReserveFenceRuntime) Stop(context.Context, pluginfacility.Running) (pluginfacility.Retirement, error) {
	return pluginfacility.Retirement{Established: true}, nil
}

func TestDeviceReserveChangeFencesStaleObservation(t *testing.T) {
	const gib = int64(1) << 30
	a := &App{}
	cfgLow := Config{Plugins: PluginsConfig{
		Autoload: "T0",
		Runtime:  PluginRuntimeConfig{AdmissionDeviceReserveBytes: map[string]int64{"vulkan": 1 * gib}},
	}}
	cfgHigh := Config{Plugins: PluginsConfig{
		Autoload: "T0",
		Runtime:  PluginRuntimeConfig{AdmissionDeviceReserveBytes: map[string]int64{"vulkan": 3 * gib}},
	}}
	oldPol := a.pluginPolicy(cfgLow, 0, false)
	highPol := a.pluginPolicy(cfgHigh, 0, false)
	if highPol.Revision <= oldPol.Revision {
		t.Fatalf("raising admission_device_reserve_bytes did not bump Policy.Revision: old=%d high=%d", oldPol.Revision, highPol.Revision)
	}
	if again := a.pluginPolicy(cfgHigh, 0, false); again.Revision != highPol.Revision {
		t.Fatalf("re-reading unchanged admission_device_reserve_bytes moved Policy.Revision: %d -> %d", highPol.Revision, again.Revision)
	}

	rt := &deviceReserveFenceRuntime{needDev: 2 * gib}
	var logMu sync.Mutex
	var logs []string
	f := pluginfacility.New(pluginfacility.Config{
		Runtime: rt,
		Capacity: staticDeviceCapacity{av: pluginfacility.Availability{
			HostKnown:     true,
			HostTotal:     64 * gib,
			HostAvailable: 60 * gib,
			Devices: map[string]pluginfacility.DeviceAvailability{
				"vulkan": {Known: true, Total: 8 * gib, Available: 4 * gib},
			},
		}},
		AdmissionRefresh: 20 * time.Millisecond,
		Log: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	f.Attach(ctx)
	t.Cleanup(func() { cancel(); f.Close() })

	obs := []pluginfacility.Observed{{
		ID: "org.example.gpu", Package: "gpu", Hash: "hash:gpu", Dir: "d", ManifestHash: "m",
	}}

	f.Observe(obs, highPol)
	waitForWaiting := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, inst := range f.Snapshot().Instances {
				if inst.ID == "org.example.gpu" && strings.Contains(inst.Admission, "3.0 GB kept back by plugins.runtime.admission_device_reserve_bytes") {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("plugin did not report waiting on 3.0 GB device reserve; snapshot=%+v", f.Snapshot())
	}
	waitForWaiting()

	f.Observe(obs, oldPol)
	logMu.Lock()
	rejected := false
	for _, line := range logs {
		if strings.Contains(line, "not applied") {
			rejected = true
			break
		}
	}
	logMu.Unlock()
	if !rejected {
		t.Fatalf("stale observation with lower device reserve was not rejected by revision fence; logs=%v", logs)
	}
	time.Sleep(80 * time.Millisecond)
	rt.mu.Lock()
	startsAfterStale := rt.starts
	rt.mu.Unlock()
	if startsAfterStale != 0 {
		t.Fatalf("stale observation restored lower reserve and admitted plugin (%d start(s))", startsAfterStale)
	}

	lowerPol := a.pluginPolicy(cfgLow, 0, false)
	if lowerPol.Revision <= highPol.Revision {
		t.Fatalf("lowering admission_device_reserve_bytes did not bump Policy.Revision: high=%d lower=%d", highPol.Revision, lowerPol.Revision)
	}
	f.Observe(obs, lowerPol)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rt.mu.Lock()
		starts := rt.starts
		rt.mu.Unlock()
		if starts >= 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("fresh lower-reserve policy did not admit waiting plugin; snapshot=%+v", f.Snapshot())
}
