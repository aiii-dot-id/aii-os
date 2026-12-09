package acceptance

import "testing"

func TestMixedSourceCostsAndAttributionBounds(t *testing.T) {
	o := Observation{AttemptID: "mixed", UsageComplete: true, Usage: map[string][]map[string]any{
		"turn_metrics": {
			{"source": "operator", "rounds": 2, "total_tokens": 7},
			{"source": "facility:DREAM", "rounds": 1, "total_tokens": 101},
			{"source": nil, "rounds": 1, "total_tokens": 11},
		},
		"facility_usage": {{"total_tokens": 5}},
	}}
	u := newUsage()
	u.add(o)
	if u.Rows["turn_metrics"] != 2 || u.Totals["turn_metrics"]["total_tokens"] != 18 || u.Totals["turn_metrics"]["rounds"] != 3 {
		t.Errorf("ordinary and historical turn cost = %v, rows %d", u.Totals["turn_metrics"], u.Rows["turn_metrics"])
	}
	if u.Rows["turn_metrics.facility"] != 1 || u.Totals["turn_metrics.facility"]["total_tokens"] != 101 || u.Totals["facility_usage"]["total_tokens"] != 5 {
		t.Errorf("legacy facility calls and the separate facility table must remain distinguishable: %+v", u)
	}
	for _, first := range []bool{true, false} {
		u := newUsage()
		missing := Observation{AttemptID: "gap", UsageComplete: false}
		mixed := Observation{AttemptID: "busy", UsageComplete: true, Unattributed: true}
		if first {
			u.add(missing)
			u.add(mixed)
		} else {
			u.add(mixed)
			u.add(missing)
		}
		if u.LowerBound || !u.Unattributed {
			t.Errorf("cannot assert a lower bound when the window contains unattributed work: %+v", u)
		}
	}
}
