package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type endingEngine struct {
	*fakeEngineSession
	done chan struct{}
	once sync.Once
}

func (e *endingEngine) CloseFor(ctx context.Context, sid, mode, reason string) error {
	err := e.fakeEngineSession.CloseFor(ctx, sid, mode, reason)
	e.once.Do(func() { close(e.done) })
	return err
}

func TestSAFEClosesAContainedEnginesSessionAndStopsTheEngine(t *testing.T) {
	a := &App{}
	plane := a.AudioPlane()
	for _, ep := range []*audio.Endpoint{{ID: "mic", Source: &liveSource{f: mono16k, every: 50 * time.Millisecond, total: 16000}}, {ID: "spk", Sink: audio.NewCaptureSink(mono16k)}} {
		if err := plane.Register(ep); err != nil {
			t.Fatal(err)
		}
	}
	b, err := plane.Bind("s1", "mic", "spk", true)
	if err != nil {
		t.Fatal(err)
	}
	ap := &pluginhost.ActivePlugin{ID: "org.example.engine", Runtime: "native_t3_component", Mode: pluginhost.ModeSupervised, Contained: true}
	act := &pluginhost.Activation{ID: ap.ID, Version: "1.0.0", Plugin: ap}
	setPlugins(a, []*pluginhost.ActivePlugin{ap})
	eng := &endingEngine{fakeEngineSession: &fakeEngineSession{}, done: make(chan struct{})}
	a.voiceSessions.Store("s1", &voiceHandle{id: "s1", v: eng, b: b, done: eng.done, engine: ap})

	a.enterSafe("the record cannot be trusted")
	defer a.resetModeForTest()
	if !stopsInSafe(pluginfacility.Evidence{}, act) {
		t.Fatal("SAFE does not name a native engine")
	}
	rt := pluginRuntime{a: a}
	rt.MarkHeld(act)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.StopHeld(ctx, act); err != nil {
		t.Fatalf("SAFE's stop of the engine: %v", err)
	}
	select {
	case <-eng.done:
	default:
		t.Fatal("SAFE's stop returned with the engine's session still open")
	}
	if c := eng.closes(); len(c) != 1 || c[0] != "abort: SAFE: the record cannot be trusted" {
		t.Fatalf("the session is closed with SAFE's words, once: %q", c)
	}

	h, ok := ap.StoppedBySafe()
	if !ok || h.Reason != "" {
		t.Fatalf("the engine is not marked as SAFE stopped it, with no reason of the runtime's: %+v %v", h, ok)
	}
	if got := tools.SafeStopped(h.Reason).Error; got != "refused: SAFE began while this ran, and the plugin was stopped. What it had done before it stopped is not known." {
		t.Fatalf("with no trigger named, the cut-off sentence says no reason: %q", got)
	}
	if a.activePlugin(ap.ID) != nil {
		t.Fatal("the engine SAFE stopped is still in the application's view")
	}
}

func TestSAFEStopsNativeProcessesAndNothingElse(t *testing.T) {
	for name, c := range map[string]struct {
		ev    pluginfacility.Evidence
		r     pluginfacility.Running
		stops bool
	}{
		"a native activation":             {r: &pluginhost.Activation{Plugin: &pluginhost.ActivePlugin{Runtime: "native_t3_component"}}, stops: true},
		"an attempt verified native":      {ev: pluginfacility.Evidence{Native: true}, stops: true},
		"a module in the worker":          {r: &pluginhost.Activation{Plugin: &pluginhost.ActivePlugin{Runtime: "wasm_component", Mode: pluginhost.ModeSupervised}}},
		"a module in this process":        {r: &pluginhost.Activation{Plugin: &pluginhost.ActivePlugin{Runtime: "wasm_component", Mode: pluginhost.ModeInProcess}}},
		"a section":                       {r: &pluginhost.Activation{}},
		"an attempt verified as a module": {ev: pluginfacility.Evidence{Native: false}},
	} {
		if got := stopsInSafe(c.ev, c.r); got != c.stops {
			t.Errorf("%s: SAFE stops it = %v, want %v", name, got, c.stops)
		}
	}
}

func TestACallSAFECutOffIsRecordedOnceAsAFailureInItsWords(t *testing.T) {
	a := standingApp(t)
	defer stopAppBackground(t, a)
	const reason = "the record cannot be trusted"
	words := "refused: SAFE began while this ran, and the plugin was stopped — " + reason + ". What it had done before it stopped is not known."
	name := "pl_org_example_engine_probe"
	if err := a.toolReg.RegisterDynamic(&fixtureTool{name: name, run: func(context.Context) (tools.Result, error) {
		return tools.SafeStopped(reason), nil
	}}, "org.example.engine"); err != nil {
		t.Fatal(err)
	}
	var tc llm.ToolCall
	tc.ID, tc.Type, tc.Function.Name, tc.Function.Arguments = "c1", "function", name, "{}"
	obs := appToolExecutor{a}.Execute(context.Background(), tc)
	if obs.ReasonCode != tools.ReasonSafeStopped || !obs.Failed || obs.Refused || !strings.HasPrefix(obs.Text, "Error: AII OS says: "+words) {
		t.Fatalf("the identity reads a SAFE_STOPPED failure in the approved words: %+v", obs)
	}
	r := &safeToolRecord{}
	if err := r.RecordToolStart("turn_1", 1, tc.ID, name, "{}", "m"); err != nil {
		t.Fatal(err)
	}
	if err := r.recordToolDone("turn_1", 1, name, observedOutcome(obs)); err != nil {
		t.Fatal(err)
	}
	if events := r.Events(); len(events) != 1 || !events[0].Done || events[0].Outcome != interaction.Failed {
		t.Fatalf("SAFE's record holds the call once, failed: %+v", events)
	}
}

func TestThePluginsPageSaysHowFarSAFEsStopHasGot(t *testing.T) {
	for state, want := range map[pluginfacility.HeldStopState]string{
		pluginfacility.HeldStopStopping:   "Stopping, because SAFE began.",
		pluginfacility.HeldStopStopped:    "Stopped when SAFE began. It can start again at the next start that passes.",
		pluginfacility.HeldStopNotStopped: "SAFE began, and stopping it did not complete: supervisor: org.example.engine: containment cleanup: the job would not close. Its tools are not offered.",
	} {
		if got := safeStopSentence(state, "supervisor: org.example.engine: containment cleanup: the job would not close."); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
	}
	raw, err := json.Marshal(dashboard.PluginPendingView{ID: "org.example.engine", Phase: lifeHeld, SafeStop: string(pluginfacility.HeldStopNotStopped)})
	if err != nil || !strings.Contains(string(raw), `"safe_stop":"not_stopped"`) {
		t.Fatalf("the row does not carry how far the stop has got: %s %v", raw, err)
	}
}

func TestSAFEsSentencesQuoteTheTriggersOwnLineNeverTheErrorsText(t *testing.T) {
	a := standingApp(t)
	defer stopAppBackground(t, a)
	a.toolReg.SetHoldSource(a.Hold)
	const marker = "MARKER-from-the-door-9c1e"
	a.integrityLost(safeRecordAtRuntime, errors.New("tail check: "+marker))
	defer a.resetModeForTest()
	defer a.stopSafeBeacon()
	held, _ := a.Hold()
	line := safePostures[safeRecordAtRuntime].what
	if !strings.Contains(held.Reason, marker) || held.Own != line {
		t.Fatalf("rig: SAFE's reason carries the door's error and its own line is the trigger's: %+v", held)
	}

	ap := &pluginhost.ActivePlugin{ID: "org.example.engine", Runtime: "native_t3_component"}
	pluginRuntime{a: a}.MarkHeld(&pluginhost.Activation{ID: ap.ID, Plugin: ap})
	kept, ok := ap.StoppedBySafe()
	if !ok || kept.Reason != line {
		t.Fatalf("the mark keeps the trigger's own line alone: %+v", kept)
	}
	reg := tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{})
	for name, res := range map[string]tools.Result{"pl_org_example_engine_cut": tools.SafeStopped(kept.Reason), "pl_org_example_engine_early": tools.SafeSuspendedRefusal(kept)} {
		res := res
		if err := reg.RegisterDynamic(&fixtureTool{name: name, run: func(context.Context) (tools.Result, error) { return res, nil }}, ap.ID); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		"pl_org_example_engine_cut":   "AII OS says: refused: SAFE began while this ran, and the plugin was stopped — " + line + ". What it had done before it stopped is not known.",
		"pl_org_example_engine_early": "AII OS says: refused: I am in safe mode — " + line + ". Only read-only tools continue while SAFE holds.",
	} {
		if res, err := reg.ExecuteModel(context.Background(), name, nil); err != nil || res.Error != want {
			t.Errorf("%s:\n got %q %v\nwant %q", name, res.Error, err, want)
		}
	}

	if err := a.toolReg.RegisterDynamic(&fixtureTool{name: "pl_org_example_module_probe", run: func(context.Context) (tools.Result, error) { return tools.Result{Output: "ran"}, nil }}, "org.example.module"); err != nil {
		t.Fatal(err)
	}
	gate := "AII OS says: refused: I am in safe mode — " + line + ". Only read-only tools continue while SAFE holds."
	if res, err := a.toolReg.ExecuteModel(context.Background(), "pl_org_example_module_probe", nil); err != nil || res.Error != gate || strings.Contains(res.Error, marker) {
		t.Errorf("SAFE's gate refusal of a plugin's operation:\n got %q %v\nwant %q", res.Error, err, gate)
	}
	builtin := "refused: I am in safe mode — " + held.Reason + ". Only read-only tools continue while SAFE holds."
	if res, err := a.toolReg.ExecuteModel(context.Background(), "write", map[string]any{"file_path": "x.txt", "content": "y"}); err != nil || res.Error != builtin {
		t.Errorf("a builtin's SAFE refusal changed:\n got %q %v\nwant %q", res.Error, err, builtin)
	}
}

func TestEverySAFETriggerHasAFixedLineForTheHostsSentences(t *testing.T) {
	for tr, p := range safePostures {
		if strings.TrimSpace(p.what) == "" {
			t.Errorf("safePostures[%d] has no fixed line (what): the host's sentences under it would say no reason", tr)
		}
	}
	for tr := safeRecord; tr <= lastSafeTrigger; tr++ {
		if _, ok := safePostures[tr]; !ok {
			t.Errorf("trigger %d has no entry in safePostures", tr)
		}
	}
	a := &App{}
	a.enterSafeFor(safeDivergence, "runtime-detail-MARKER-2b7d")
	defer a.resetModeForTest()
	defer a.stopSafeBeacon()
	if h, _ := a.Hold(); h.Own != safePostures[safeDivergence].what || strings.Contains(h.Own, "MARKER") {
		t.Fatalf("app.Hold hands the trigger's own line as Own, alone: %+v", h)
	}
}
