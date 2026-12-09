package pluginhost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/hold"
	"github.com/aiii-dot-id/aii-os/internal/supervisor"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

// SAFE STOPS EVERY NATIVE PLUGIN PROCESS (D436.3), and a call it reaches
// is said as SAFE's: cut off after it was dispatched, SAFE_STOPPED in the
// approved words; refused before it was, SAFE's dispatch refusal. These are
// the activation's parts of the stop (safe_stop.go), against a real child.

const safeReason = "test: the chain does not verify"

// safeOwnLine is the trigger's fixed line, the host's own words; SAFE's
// full reason carries runtime detail beside it, which the two sentences
// said in the host's name never quote (D440.5, D441.1).
const safeOwnLine = "The signed record did not pass its checks while running"

var safeHeld = hold.Hold{Reason: safeOwnLine + ": runtime-detail-MARKER-7f3a. Verify the record and restart.", Own: safeOwnLine}

// safeStopWords is the approved sentence (D436.3), marked as the host's
// (D441.1), with the host's own line for its reason — as the model reads it.
var safeStopWords = "AII OS says: refused: SAFE began while this ran, and the plugin was stopped — " + safeOwnLine + ". What it had done before it stopped is not known."

// safeDispatchWords is the registry's own SAFE refusal, marked, which a
// call SAFE reaches before it is dispatched is told.
var safeDispatchWords = "AII OS says: refused: I am in safe mode — " + safeOwnLine + ". Only read-only tools continue while SAFE holds."

// safeStopPlugin is a native activation over a real fakechild in mode,
// with one operation registered under its id, as the lane registers one.
func safeStopPlugin(t *testing.T, mode string) (*ActivePlugin, *operationTool, *tools.Registry) {
	t.Helper()
	id := "org.example.safe-" + mode
	sup, err := supervisor.Start(supervisor.Spec{
		PluginID: id, Argv: []string{fakechildBin, mode}, Env: []string{"SEV_PLUGIN_SOCKET=stdio:"},
		ReadyMark: "child-ready", StopGrace: 200 * time.Millisecond,
		Backoff: supervisor.Backoff{Initial: 20 * time.Millisecond, Max: 100 * time.Millisecond, MaxRestarts: 3},
	}, nil)
	if err != nil {
		t.Fatalf("start the stand-in child: %v", err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	reg := tools.NewRegistry(t.TempDir(), nil, tools.Timeouts{})
	ap := &ActivePlugin{ID: id, Runtime: "native_t3_component", Mode: ModeSupervised, sup: sup, reg: reg, bounds: ChildBounds{}}
	name, err := toolName(id, "probe")
	if err != nil {
		t.Fatal(err)
	}
	tool := &operationTool{owner: ap, name: name, operation: "probe", inv: sup, inFlight: &ap.inFlight, plugin: id}
	if err := reg.RegisterDynamic(tool, id); err != nil {
		t.Fatal(err)
	}
	ap.ToolNames = []string{name}
	return ap, tool, reg
}

// stopForSafe is what the application's stop does to the activation, in
// its order: the mark, the tools taken back, the child closed.
func stopForSafe(t *testing.T, ap *ActivePlugin) error {
	t.Helper()
	ap.MarkStoppedBySafe(safeHeld)
	ap.TakeBackTools()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return ap.CloseChild(ctx)
}

// awaitSlotHeld waits until a call holds the activation's operation slot,
// and then a moment more for its frame to be written to the child.
func awaitSlotHeld(t *testing.T, ap *ActivePlugin) {
	t.Helper()
	pollUntil(t, "a call to hold the operation slot", func() bool { return ap.slotCall.Load() != nil })
	time.Sleep(150 * time.Millisecond)
}

type toolAnswer struct {
	res tools.Result
	err error
}

// callAsync calls the operation as the model does, through the registry,
// so its answer is what the model reads.
func callAsync(reg *tools.Registry, tool *operationTool) <-chan toolAnswer {
	out := make(chan toolAnswer, 1)
	go func() {
		res, err := reg.ExecuteModel(context.Background(), tool.name, map[string]any{})
		out <- toolAnswer{res, err}
	}()
	return out
}

func answerOf(t *testing.T, ch <-chan toolAnswer) toolAnswer {
	t.Helper()
	select {
	case a := <-ch:
		return a
	case <-time.After(30 * time.Second):
		t.Fatal("the call never answered")
	}
	return toolAnswer{}
}

// Control 4: a call dispatched to a native child that SAFE then stops,
// whose result is lost, answers SAFE_STOPPED once, in the approved words,
// as a failure (it ran, so it is not a refusal) — and its tool is gone from
// the registry. On main the call ran on: nothing stopped the child.
func TestACallSAFECutsOffAfterItWasDispatchedAnswersSAFEStopped(t *testing.T) {
	ap, tool, reg := safeStopPlugin(t, "sleep")
	call := callAsync(reg, tool)
	awaitSlotHeld(t, ap)
	if err := stopForSafe(t, ap); err != nil {
		t.Fatalf("the stop ends with the child reaped and cleaned up: %v", err)
	}
	got := answerOf(t, call)
	if got.err != nil {
		t.Fatalf("a call SAFE cut off is answered, not failed in Go: %v", got.err)
	}
	if got.res.ReasonCode != tools.ReasonSafeStopped || got.res.Error != safeStopWords || got.res.Refused {
		t.Fatalf("a call SAFE cut off after dispatch answers SAFE_STOPPED in the approved words, not refused:\n got %+v\nwant %q", got.res, safeStopWords)
	}
	select {
	case again := <-call:
		t.Fatalf("the call answered twice: %+v", again)
	default:
	}
	if slices.Contains(reg.Names(), tool.name) {
		t.Fatal("SAFE's stop left the plugin's tool in the registry")
	}
	if state, _ := ap.sup.State(); state != supervisor.StateStopped {
		t.Fatalf("the child's supervisor is %s after SAFE's stop", state)
	}
}

// Control 7: a call SAFE reaches before it was dispatched — one waiting for
// the operation slot when the stop came, and one that arrives after it — is
// refused with SAFE's dispatch words, and never told that something it did
// is not known. With control 4's cut-off call, and the registry's own gate
// once SAFE holds there, it is each of the three ways a plugin's call meets
// SAFE, as the model reads them: marked as the host's, the host's own line
// for the reason and none of the runtime's detail (D441.1); a builtin's
// refusal stays as on main.
func TestACallSAFEReachesBeforeItIsDispatchedIsRefusedAsSAFE(t *testing.T) {
	ap, tool, reg := safeStopPlugin(t, "sleep")
	first := callAsync(reg, tool)
	awaitSlotHeld(t, ap)
	waiting := callAsync(reg, tool)
	time.Sleep(100 * time.Millisecond) // it waits behind the first for the slot
	if err := stopForSafe(t, ap); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if got := answerOf(t, first); got.res.ReasonCode != tools.ReasonSafeStopped {
		t.Fatalf("rig: the call holding the slot was dispatched: %+v %v", got.res, got.err)
	}
	got := answerOf(t, waiting)
	if got.err != nil || got.res.ReasonCode != tools.ReasonSafeSuspended || got.res.Error != safeDispatchWords || !got.res.Refused {
		t.Errorf("a call waiting for the slot is refused with SAFE's dispatch words, marked, nothing ran:\n got %+v %v\nwant %q", got.res, got.err, safeDispatchWords)
	}
	// One that reaches the activation after the stop — its tool is taken
	// back, so only a caller already holding the operation finds it — is
	// refused before anything else is asked of it.
	res, err := tool.Execute(context.Background(), map[string]any{})
	if err != nil || res.ReasonCode != tools.ReasonSafeSuspended || "AII OS says: "+res.Error != safeDispatchWords || !res.HostSaid {
		t.Errorf("a call after the stop is refused with SAFE's dispatch words: %+v %v", res, err)
	}

	// The third path: with SAFE holding at the registry, a plugin's
	// operation is refused at its gate in the same marked sentence, the
	// host's own line and no runtime detail — and a builtin as on main,
	// unmarked, with SAFE's full reason.
	reg.SetHoldSource(func() (hold.Hold, bool) { return safeHeld, true })
	other := &operationTool{owner: &ActivePlugin{ID: "org.example.module"}, name: "pl_org_example_module_probe", operation: "probe", inv: ap.sup, plugin: "org.example.module"}
	if err := reg.RegisterDynamic(other, "org.example.module"); err != nil {
		t.Fatal(err)
	}
	if res, err := reg.ExecuteModel(context.Background(), other.name, map[string]any{}); err != nil || res.Error != safeDispatchWords || !res.Refused {
		t.Errorf("SAFE's gate refusal of a plugin's operation:\n got %+v %v\nwant %q", res, err, safeDispatchWords)
	}
	builtin := "refused: I am in safe mode — " + safeHeld.Reason + ". Only read-only tools continue while SAFE holds."
	if res, err := reg.ExecuteModel(context.Background(), "write", map[string]any{"file_path": "x.txt", "content": "y"}); err != nil || res.Error != builtin || res.HostSaid {
		t.Errorf("a builtin's SAFE refusal changed:\n got %+v %v\nwant %q", res, err, builtin)
	}
}

// The not-dispatched branch of the classification, by the supervisor's own
// word: an UnavailableError, a write that the stop closed under the frame
// (HostStopError, not dispatched) and a changed child are SAFE's dispatch
// refusal; only a dispatched HostStopError is SAFE_STOPPED; a child that
// died on its own first (ChildExitError) is not SAFE's at all.
func TestSAFEClassesACallByHowItsChildEnded(t *testing.T) {
	ap := &ActivePlugin{ID: "org.example.classes"}
	exit := &supervisor.ChildExitError{PluginID: ap.ID, Code: 9, Phase: "invoke"}
	if _, ok := ap.safeEnded(nil, exit); ok {
		t.Fatal("an activation SAFE is not stopping classes nothing as SAFE's")
	}
	ap.MarkStoppedBySafe(hold.Safe(safeReason))
	for name, c := range map[string]struct {
		err  error
		code string
	}{
		"dispatched":     {&supervisor.HostStopError{PluginID: ap.ID, Dispatched: true, Err: exit}, tools.ReasonSafeStopped},
		"not dispatched": {&supervisor.HostStopError{PluginID: ap.ID, Dispatched: false, Err: &supervisor.ChildIOError{PluginID: ap.ID, Op: "write", Err: errors.New("broken pipe")}}, tools.ReasonSafeSuspended},
		"stopped":        {&supervisor.UnavailableError{PluginID: ap.ID, State: supervisor.StateStopped}, tools.ReasonSafeSuspended},
		"changed child":  {supervisor.ErrGenerationChanged, tools.ReasonSafeSuspended},
	} {
		res, ok := ap.safeEnded(nil, c.err)
		if !ok || res.ReasonCode != c.code {
			t.Errorf("%s: %+v, want %s", name, res, c.code)
		}
	}
	if _, ok := ap.safeEnded(nil, exit); ok {
		t.Error("a child that died on its own before SAFE's stop is not SAFE's: it stays the plugin's fault")
	}
}

// THE WAITED MODULE CALL (D442.2). A module is not stopped by SAFE: a call
// to one that had passed the registry's gate and was waiting for its
// plugin's turn when SAFE began meets SAFE at the dispatch check. That
// refusal is the host speaking: the trigger's own line, never SAFE's full
// reason with its runtime detail, marked as the host's by the one
// attribution step.
//
// The registry's early gate says the same sentence, so the test makes sure
// it is the dispatch check that refused: SAFE is turned on only once the
// second call is parked waiting for the slot — past the gate, which it met
// with SAFE off — and the dispatch check's SAFE branch must be seen to have
// refused it (testHookSafeAtDispatchCheck). No sleep orders anything.
func TestAModuleCallThatWaitedForItsTurnIsRefusedInTheHostsNameWhenSAFEBegins(t *testing.T) {
	ap, tool, reg := safeStopPlugin(t, "sleep")
	ap.Runtime = "wasm_component" // a module's stand-in: SAFE does not stop it
	var safe atomic.Bool
	reg.SetHoldSource(func() (hold.Hold, bool) { return safeHeld, safe.Load() })
	var atCheck atomic.Int32
	testHookSafeAtDispatchCheck = func(pluginID string) {
		if pluginID == tool.plugin {
			atCheck.Add(1)
		}
	}
	t.Cleanup(func() { testHookSafeAtDispatchCheck = nil })
	parked := func() int {
		ap.inFlight.mu.Lock()
		defer ap.inFlight.mu.Unlock()
		return ap.inFlight.waiting
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan toolAnswer, 1)
	go func() {
		res, err := reg.ExecuteModel(ctx, tool.name, map[string]any{})
		first <- toolAnswer{res, err}
	}()
	pollUntil(t, "the first call to hold the slot", func() bool { return ap.slotCall.Load() != nil })
	waiting := callAsync(reg, tool)
	// Parked for the slot (past the gate, which it met with SAFE off), or
	// answered already — which only the gate could have done.
	pollUntil(t, "the second call to be parked for the slot", func() bool { return parked() == 1 || len(waiting) > 0 })
	safe.Store(true)
	cancel() // the first call gives its turn back
	answerOf(t, first)
	got := answerOf(t, waiting)
	if n := atCheck.Load(); n != 1 {
		t.Fatalf("the dispatch check's SAFE branch refused %d call(s): the call did not wait past the gate and meet SAFE at the check (%+v)", n, got.res)
	}
	if got.err != nil || got.res.Error != safeDispatchWords || !got.res.Refused || got.res.ReasonCode != tools.ReasonSafeSuspended || strings.Contains(got.res.Error, "MARKER") {
		t.Fatalf("a module call that waited and met SAFE at the dispatch check:\n got %+v %v\nwant %q", got.res, got.err, safeDispatchWords)
	}
}
