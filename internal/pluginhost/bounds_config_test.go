package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/supervisor"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type deadlineTimeoutInvoker struct {
	pluginID  string
	immediate bool
	afterDone func(callCtx context.Context)
}

func (d deadlineTimeoutInvoker) Invoke(ctx context.Context, _ []byte) ([]byte, error) {
	if !d.immediate {
		<-ctx.Done()
	}
	if d.afterDone != nil {
		d.afterDone(ctx)
	}
	err := ctx.Err()
	if err == nil {
		err = context.DeadlineExceeded
	}
	return nil, &supervisor.InvokeTimeoutError{PluginID: d.pluginID, Err: err}
}

type boundsClockStep struct{ now time.Time }

func (c *boundsClockStep) Now() time.Time       { return c.now }
func (c *boundsClockStep) take(d time.Duration) { c.now = c.now.Add(d) }

func readBoundsChecks(t *testing.T, file string) []packagefmt.Check {
	t.Helper()
	v, err := packagefmt.ParseValidation([]byte(file), func(rel string) ([]byte, bool, error) {
		if rel == "embeddings.json" {
			return []byte(`{"probes":[{"kind":"cue","text":"where is the harbor","vector":[0.6,0.8]}],"probe_bound":0.95}`), true, nil
		}
		return nil, false, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return v.Checks
}

func TestRestartWindowAndFixedBackoffBoundsDoNotDrift(t *testing.T) {
	budget := pluginfacility.DefaultBudget()
	if budget.Window != supervisor.DefaultRestartWindow {
		t.Fatalf("facility window %v != supervisor.DefaultRestartWindow %v", budget.Window, supervisor.DefaultRestartWindow)
	}
	if budget.Window != 10*time.Minute {
		t.Fatalf("restart window = %v, want 10m", budget.Window)
	}
	if budget.Max != supervisor.DefaultMaxRestarts || DefaultRestartAttempts != supervisor.DefaultMaxRestarts {
		t.Fatalf("default restart attempts drifted: facility=%d host=%d supervisor=%d",
			budget.Max, DefaultRestartAttempts, supervisor.DefaultMaxRestarts)
	}
	if supervisor.DefaultBackoffInitial != 250*time.Millisecond || supervisor.DefaultBackoffMax != 8*time.Second {
		t.Fatalf("supervisor crash backoff drifted: initial=%v max=%v, want 250ms..8s",
			supervisor.DefaultBackoffInitial, supervisor.DefaultBackoffMax)
	}
	if bbb.MaxHTTPTimeout != 60*time.Second {
		t.Fatalf("bbb.MaxHTTPTimeout = %v, want 60s", bbb.MaxHTTPTimeout)
	}
	if bbb.DefaultInvokeTimeout != bbb.MaxHTTPTimeout+30*time.Second {
		t.Fatalf("bbb.DefaultInvokeTimeout = %v, want MaxHTTPTimeout+30s (%v)",
			bbb.DefaultInvokeTimeout, bbb.MaxHTTPTimeout+30*time.Second)
	}
	if SessionOperationCeiling != 60*time.Second {
		t.Fatalf("SessionOperationCeiling = %v, want 60s", SessionOperationCeiling)
	}
}

func TestValidationTimeoutRefusalsNameFixedLaneBounds(t *testing.T) {
	opChecks := readBoundsChecks(t, `{"checks":[{"name":"op check","sets":["*"],"lane":"operation","call":{"operation":"lookup"},"expect":{"result_contains":"ok"},"within_ms":5000}]}`)
	vecChecks := readBoundsChecks(t, `{"checks":[{"name":"embed cue","sets":["*"],"lane":"embeddings","input":{"kind":"cue","text":{"$ref":"embeddings.json#/probes/0/text"}},"expect":{"vector_cosine_at_least":{"reference":{"$ref":"embeddings.json#/probes/0/vector"},"min":{"$ref":"embeddings.json#/probe_bound"}}},"within_ms":5000}]}`)

	newEmbedPlugin := func(afterDone func(context.Context)) *ActivePlugin {
		ap := &ActivePlugin{
			ID:         "org.example.vec",
			Embeddings: &Embeddings{PluginID: "org.example.vec", Embed: MethodEmbed, Version: 1},
		}
		ap.pending = []pendingTool{{tool: &operationTool{
			name:      "pl_embed",
			operation: MethodEmbed,
			plugin:    "org.example.vec",
			inv:       deadlineTimeoutInvoker{pluginID: "org.example.vec", afterDone: afterDone},
			owner:     ap,
		}}}
		return ap
	}

	t.Run("operation lane fixed 90s default bound", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		got := RunChecks(t.Context(), opChecks, CheckLanes{
			Operation: func(context.Context, string, map[string]any) (tools.Result, error) {
				clock.take(12 * time.Millisecond)
				return tools.Result{}, &supervisor.InvokeTimeoutError{PluginID: "p", Err: context.DeadlineExceeded}
			},
		}, clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("operation timeout result = %+v, want CheckTimedOut", got)
		}
		for _, want := range []string{"within the fixed 90 s invocation bound", "60 s broker HTTP ceiling", "30 s allowance"} {
			if !strings.Contains(got[0].Words, want) {
				t.Fatalf("operation timeout refusal %q must name %q", got[0].Words, want)
			}
		}
	})

	t.Run("embeddings lane nil EmbedDeadline uses fixed 90s default", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		got := RunChecks(t.Context(), vecChecks, CheckLanes{
			Embed: func(context.Context, string, string) ([]float32, error) {
				clock.take(7 * time.Millisecond)
				return nil, &EmbedCallError{PluginID: "p", Kind: EmbedTimedOut}
			},
		}, clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("embeddings timeout result = %+v, want CheckTimedOut", got)
		}
		for _, want := range []string{"within the fixed 90 s invocation bound", "60 s broker HTTP ceiling", "30 s allowance"} {
			if !strings.Contains(got[0].Words, want) {
				t.Fatalf("embeddings timeout refusal %q must name %q", got[0].Words, want)
			}
		}
	})

	t.Run("production checkLanes nondefault per-kind EmbedDeadline distinct from elapsed", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		ap := newEmbedPlugin(func(context.Context) { clock.take(12 * time.Millisecond) })
		embedDeadline := func(kind string) time.Duration {
			if kind == EmbedKindCue {
				return 80 * time.Millisecond
			}
			return 15 * time.Second
		}
		got := RunChecks(context.Background(), vecChecks, ap.checkLanes(embedDeadline), clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("nondefault embeddings check = %+v, want CheckTimedOut", got)
		}
		if !strings.Contains(got[0].Words, "within the fixed 80 ms call bound") || !strings.Contains(got[0].Words, "elapsed 12 ms") {
			t.Fatalf("nondefault embeddings refusal %q must name fixed 80 ms bound separately from elapsed 12 ms", got[0].Words)
		}
		if strings.Contains(got[0].Words, "90 s") || strings.Contains(got[0].Words, "caller's deadline") || strings.Contains(got[0].Words, "broker HTTP") {
			t.Fatalf("nondefault embeddings refusal %q must not misattribute cause or origin", got[0].Words)
		}
	})

	t.Run("production checkLanes lane expiry followed by parent expiry during reap keeps lane cause", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		parentCtx, cancel := context.WithTimeout(context.Background(), 90*time.Millisecond)
		defer cancel()
		ap := newEmbedPlugin(func(context.Context) {

			<-parentCtx.Done()
			clock.take(15 * time.Millisecond)
		})
		embedDeadline := func(string) time.Duration { return 35 * time.Millisecond }
		got := RunChecks(parentCtx, vecChecks, ap.checkLanes(embedDeadline), clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("reap-race embeddings check = %+v, want CheckTimedOut", got)
		}
		if parentCtx.Err() == nil {
			t.Fatal("test invariant broken: parent context must have expired before return")
		}
		if !strings.Contains(got[0].Words, "within the fixed 35 ms call bound") {
			t.Fatalf("reap-race refusal %q must preserve lane's 35 ms bound cause", got[0].Words)
		}
		if strings.Contains(got[0].Words, "caller's deadline") {
			t.Fatalf("reap-race refusal %q must not misattribute later parent expiry to caller's deadline", got[0].Words)
		}
	})

	t.Run("production checkLanes earlier caller deadline wins over lane bound", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		ap := newEmbedPlugin(func(context.Context) { clock.take(11 * time.Millisecond) })
		embedDeadline := func(kind string) time.Duration {
			if kind == EmbedKindCue {
				return 5 * time.Second
			}
			return 15 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		got := RunChecks(ctx, vecChecks, ap.checkLanes(embedDeadline), clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("earlier caller deadline check = %+v, want CheckTimedOut", got)
		}
		if !strings.Contains(got[0].Words, "caller's deadline expired") || !strings.Contains(got[0].Words, "lane fixed bound is 5 s") {
			t.Fatalf("earlier caller deadline refusal %q must report caller deadline while naming 5 s lane bound", got[0].Words)
		}
		if strings.Contains(got[0].Words, "within the fixed") || strings.Contains(got[0].Words, "90 s") {
			t.Fatalf("earlier caller deadline refusal %q must not claim the fixed bound expired", got[0].Words)
		}
	})

	t.Run("caller cancellation after dispatch is not rendered as reaching fixed bound", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		parentCtx, cancel := context.WithCancel(context.Background())
		ap := newEmbedPlugin(func(context.Context) { clock.take(9 * time.Millisecond) })
		time.AfterFunc(40*time.Millisecond, cancel)
		got := RunChecks(parentCtx, vecChecks, ap.checkLanes(func(string) time.Duration { return 5 * time.Second }), clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("cancelled embeddings check = %+v, want CheckTimedOut", got)
		}
		if !strings.Contains(got[0].Words, "caller cancelled the call") {
			t.Fatalf("cancelled embeddings refusal %q must report caller cancellation", got[0].Words)
		}
		if strings.Contains(got[0].Words, "within the fixed") || strings.Contains(got[0].Words, "caller's deadline") {
			t.Fatalf("cancelled embeddings refusal %q must not claim fixed bound or deadline expiry", got[0].Words)
		}

		opGot := RunChecks(t.Context(), opChecks, CheckLanes{
			Operation: func(context.Context, string, map[string]any) (tools.Result, error) {
				clock.take(8 * time.Millisecond)
				return tools.Result{}, &supervisor.InvokeTimeoutError{PluginID: "p", Err: context.Canceled}
			},
		}, clock.Now)
		if len(opGot) != 1 || opGot[0].Outcome != pluginfacility.CheckTimedOut || !strings.Contains(opGot[0].Words, "caller cancelled the call") {
			t.Fatalf("cancelled operation refusal = %+v, want caller cancelled wording", opGot)
		}
	})

	t.Run("configured 90s embeddings deadline omits worker broker HTTP breakdown", func(t *testing.T) {
		clock := &boundsClockStep{now: time.Unix(1000, 0)}
		ap := &ActivePlugin{
			ID:         "org.example.vec",
			Embeddings: &Embeddings{PluginID: "org.example.vec", Embed: MethodEmbed, Version: 1},
		}
		ap.pending = []pendingTool{{tool: &operationTool{
			name:      "pl_embed",
			operation: MethodEmbed,
			plugin:    "org.example.vec",
			inv:       deadlineTimeoutInvoker{pluginID: "org.example.vec", immediate: true, afterDone: func(context.Context) { clock.take(14 * time.Millisecond) }},
			owner:     ap,
		}}}
		got := RunChecks(t.Context(), vecChecks, ap.checkLanes(func(string) time.Duration { return 90 * time.Second }), clock.Now)
		if len(got) != 1 || got[0].Outcome != pluginfacility.CheckTimedOut {
			t.Fatalf("configured 90s embeddings check = %+v, want CheckTimedOut", got)
		}
		if !strings.Contains(got[0].Words, "within the fixed 90 s call bound") {
			t.Fatalf("configured 90s embeddings refusal %q must name 90 s call bound", got[0].Words)
		}
		if strings.Contains(got[0].Words, "broker HTTP") || strings.Contains(got[0].Words, "30 s") {
			t.Fatalf("configured 90s embeddings refusal %q must not attach worker broker HTTP breakdown", got[0].Words)
		}
	})
}

func TestResidentSessionFallbackTimeoutNamesFixedCeiling(t *testing.T) {
	frame, err := json.Marshal(invokeRequest{
		JSONRPC: "2.0",
		ID:      harnessRequestID,
		Method:  "invoke.call",
		Params:  invokeParams{Operation: "list", Arguments: map[string]any{}},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("no caller deadline names fixed fallback ceiling", func(t *testing.T) {
		p := newEpochProbe(t)
		inv := sessionInvoker{
			voice:   func() *VoiceSession { return p.v },
			ceiling: 80 * time.Millisecond,
		}
		_, err := inv.Invoke(context.Background(), frame)
		if err == nil {
			t.Fatal("expected timeout refusal when engine never answers")
		}
		if !errors.Is(err, supervisor.ErrAdmissionUnknown) {
			t.Fatalf("err = %v, want errors.Is(_, supervisor.ErrAdmissionUnknown)", err)
		}
		if !strings.Contains(err.Error(), "80ms") || !strings.Contains(err.Error(), "ceiling") {
			t.Fatalf("fallback timeout refusal %q must name the fixed ceiling bound", err.Error())
		}
		p.read("list")
	})

	t.Run("caller deadline does not claim fallback ceiling", func(t *testing.T) {
		p := newEpochProbe(t)
		inv := sessionInvoker{
			voice:   func() *VoiceSession { return p.v },
			ceiling: 5 * time.Second,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		_, err := inv.Invoke(ctx, frame)
		if err == nil {
			t.Fatal("expected timeout refusal on caller deadline")
		}
		if !errors.Is(err, supervisor.ErrAdmissionUnknown) {
			t.Fatalf("err = %v, want errors.Is(_, supervisor.ErrAdmissionUnknown)", err)
		}
		if strings.Contains(err.Error(), "ceiling") {
			t.Fatalf("caller deadline refusal %q must not claim the fallback ceiling fired", err.Error())
		}
		p.read("list")
	})
}
