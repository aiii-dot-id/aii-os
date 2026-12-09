package app

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type seatedDecodeProbe struct {
	declaredOp
	seen []map[string]any
}

func (p *seatedDecodeProbe) Parameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"first":  map[string]any{"type": "string"},
		"second": map[string]any{"type": "string"},
	}}
}

func (p *seatedDecodeProbe) Execute(_ context.Context, args map[string]any) (tools.Result, error) {
	p.seen = append(p.seen, maps.Clone(args))
	return tools.Result{Output: "probe ran"}, nil
}

func TestSeatedDecoderPreservesDispatch(t *testing.T) {
	a, _ := dyadApp(t)
	const name = "pl_org_example_memory_decodeprobe"
	probe := &seatedDecodeProbe{declaredOp: declaredOp{name: name, op: "decodeprobe", read: true, primary: true}}
	if err := a.toolReg.RegisterDynamic(probe, "org.example.memory"); err != nil {
		t.Fatal(err)
	}
	empty := map[string]any{}
	first := map[string]any{"first": "one"}
	both := map[string]any{"first": "one", "second": "two"}
	cases := []struct {
		id, raw              string
		want                 map[string]any
		malformed, duplicate uint64
		refused              bool
		errText              string
	}{
		{"absent", "", empty, 0, 0, false, ""},
		{"null", "null", empty, 0, 0, false, ""},
		{"empty_object", "{}", empty, 0, 0, false, ""},
		{"clean", `{"first":"one"}`, first, 0, 0, false, ""},
		{"invalid_json", `{"first":`, nil, 1, 0, false, "malformed tool arguments"},
		{"array", "[]", nil, 1, 0, false, "malformed tool arguments"},
		{"agree", `{"first":"one","first":"one"}`, first, 0, 1, false, ""},
		{"conflict", `{"first":"one","first":"other"}`, nil, 0, 1, true, "NOTHING was executed"},
		{"two_agree", `{"first":"one","second":"two","first":"one","second":"two"}`, both, 0, 1, false, ""},
		{"one_of_two_conflicts", `{"first":"one","second":"two","first":"one","second":"other"}`, nil, 0, 1, true, "NOTHING was executed"},
	}
	seat := callSeat{actor: actorMain, session: "dispatch-session"}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			call := readCall(tc.id, tc.raw)
			call.Function.Name = name
			n := len(probe.seen)
			mal, dup := a.toolReg.MalformedCallCount(), a.toolReg.DuplicateArgKeyCount()
			obs := a.executeSeated(context.Background(), call, seat)
			wantCalls := 0
			if tc.want != nil {
				wantCalls = 1
			}
			if got := len(probe.seen) - n; got != wantCalls {
				t.Fatalf("invocations = %d, want %d", got, wantCalls)
			}
			if wantCalls == 1 {
				got := probe.seen[n]
				if got == nil || !maps.Equal(got, tc.want) {
					t.Fatalf("received arguments = %#v, want allocated %#v", got, tc.want)
				}
			}
			if got := a.toolReg.MalformedCallCount() - mal; got != tc.malformed {
				t.Errorf("malformed count delta = %d, want %d", got, tc.malformed)
			}
			if got := a.toolReg.DuplicateArgKeyCount() - dup; got != tc.duplicate {
				t.Errorf("duplicate count delta = %d, want %d", got, tc.duplicate)
			}
			if obs.WorkSession != seat.session || obs.SessionReason != "" {
				t.Errorf("starting seat lost: session=%q reason=%q", obs.WorkSession, obs.SessionReason)
			}
			if obs.Failed != (tc.want == nil) || obs.Refused != tc.refused || obs.ReasonCode != "" {
				t.Errorf("unexpected outcome: failed=%t refused=%t (want %t) code=%q", obs.Failed, obs.Refused, tc.refused, obs.ReasonCode)
			}
			if tc.errText != "" && !strings.Contains(obs.Text, tc.errText) {
				t.Errorf("failure text = %q, want %q", obs.Text, tc.errText)
			}
		})
	}
	t.Run("routed_control", func(t *testing.T) {
		call := scriptCall("via", "tools", map[string]any{"action": "call", "name": name, "args": map[string]any{"first": "one"}})
		n := len(probe.seen)
		obs := a.executeSeated(context.Background(), call, seat)
		if obs.Failed || obs.Refused || len(probe.seen) != n+1 || !maps.Equal(probe.seen[n], first) || obs.WorkSession != seat.session || obs.SessionReason != "" {
			t.Fatalf("routed result = %+v, new calls = %d", obs, len(probe.seen)-n)
		}
	})
}

func TestSeatedDecodeFailureWithoutRegistryPreservesReason(t *testing.T) {
	a := &App{}
	seat := callSeat{actor: actorMain, reason: "no_session"}
	for _, tc := range []struct {
		id, raw, fragment string
		refused           bool
	}{
		{"invalid", `{"x":`, "malformed tool arguments", false},
		{"conflict", `{"x":1,"x":2}`, "NOTHING was executed", true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			obs := a.executeSeated(context.Background(), readCall(tc.id, tc.raw), seat)
			if !obs.Failed || obs.Refused != tc.refused || obs.ReasonCode != "" || !strings.Contains(obs.Text, tc.fragment) {
				t.Errorf("unexpected failure: %+v (want refused=%t)", obs, tc.refused)
			}
			if obs.WorkSession != "" || obs.SessionReason != seat.reason {
				t.Errorf("starting reason lost: session=%q reason=%q", obs.WorkSession, obs.SessionReason)
			}
		})
	}
}
