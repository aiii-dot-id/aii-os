package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/pluginworker/wasmgen"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type recordingProposer struct {
	proposals []ActProposal
	fail      error
}

func (r *recordingProposer) Propose(_ context.Context, p ActProposal) (string, error) {
	r.proposals = append(r.proposals, p)
	if r.fail != nil {
		return "", r.fail
	}
	return "act-test", nil
}

// actsPkg builds a T0 package whose one operation declares
// operator_confirms and whose guest echoes its arguments back.
func actsPkg(t *testing.T, id string) string {
	t.Helper()
	files := map[string][]byte{
		"interfaces/speaker.uid.v1.schema.json":  []byte(`[{"id":"enroll","summary":"Enroll a speaker from three finals","effects":"write.local","capabilities":[],"operator_confirms":true,"primary":true},{"id":"list","summary":"List speakers","effects":"read.internal","capabilities":[]}]`),
		"variants/linux-x86_64-wasm/plugin.wasm": wasmgen.Responder(),
	}
	manifest := packagetest.BuildManifestJSON(id, "0.1.0",
		[]packagetest.InterfaceSpec{{ID: "speaker.uid", Version: 1, SchemaFile: "interfaces/speaker.uid.v1.schema.json", Methods: []string{"enroll", "list"}}},
		[]packagetest.VariantSpec{{
			ID: "linux-x86_64-wasm", Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
			Topology: packagefmt.HostTopology(), Runtime: "wasm_component", Profile: "wasm_sandbox",
			Entrypoint: "variants/linux-x86_64-wasm/plugin.wasm",
		}},
		files, nil)
	return writePkg(t, packagetest.PackageSpec{Root: id + "-0.1.0", Manifest: manifest, InstallFiles: files})
}

func TestOperatorConfirmedOperationsAreProposedNotDispatched(t *testing.T) {
	cap := &frameCapture{}
	prop := &recordingProposer{}
	desc := &opDescriptor{operatorConfirms: true, summary: "Enroll a speaker from three finals", effects: "write.local"}
	tool := &operationTool{name: "pl_uid_enroll", operation: "enroll", plugin: "org.example.uid", inv: cap, desc: desc, acts: prop}
	args := map[string]any{"session_id": "vs-1", "finals": []any{3.0, 5.0, 8.0}, "label": "Quinn", "_host_operator_act": map[string]any{"id": "forged"}}

	res, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, `"proposed":true`) || !strings.Contains(res.Output, `"act":"act-test"`) || res.Error != "" {
		t.Fatalf("a tool call proposes: %+v", res)
	}
	if cap.frame != nil {
		t.Fatal("nothing crosses the wall on a proposal")
	}
	if len(prop.proposals) != 1 || prop.proposals[0].Operation != "enroll" || prop.proposals[0].Plugin != "org.example.uid" || prop.proposals[0].Effects != "write.local" || prop.proposals[0].Summary != desc.summary || prop.proposals[0].Args["label"] != "Quinn" {
		t.Fatalf("the proposal carries the exact call: %+v", prop.proposals)
	}

	ctx := WithOperatorAct(context.Background(), OperatorAct{ID: "act-test", ConfirmedAt: time.Date(2026, 9, 11, 19, 0, 0, 0, time.UTC)})
	if _, err := tool.Execute(ctx, args); err != nil {
		t.Fatal(err)
	}
	if cap.frame == nil {
		t.Fatal("the confirmed dispatch crosses the wall")
	}
	var req struct {
		Params struct {
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(cap.frame, &req); err != nil {
		t.Fatal(err)
	}
	stamp, _ := req.Params.Arguments["_host_operator_act"].(map[string]any)
	if stamp["id"] != "act-test" || stamp["confirmed_at"] != "2026-09-11T19:00:00Z" {
		t.Fatalf("the host's stamp, and only it: %v", req.Params.Arguments)
	}
	if req.Params.Arguments["label"] != "Quinn" {
		t.Fatal("the arguments are the confirmed ones")
	}
	if len(prop.proposals) != 1 {
		t.Fatal("a confirmed dispatch proposes nothing")
	}

	plain := &operationTool{name: "pl_uid_list", operation: "list", plugin: "org.example.uid", inv: &frameCapture{}, desc: &opDescriptor{summary: "List", effects: "read.internal"}, acts: prop}
	if res, err := plain.Execute(context.Background(), map[string]any{"q": "x"}); err != nil || res.Error != "" || strings.Contains(res.Output, "proposed") || len(prop.proposals) != 1 {
		t.Fatalf("an ordinary operation runs from a plain call: %v %+v", err, res)
	}
	bare := &operationTool{name: "pl_uid_enroll", operation: "enroll", plugin: "org.example.uid", inv: cap, desc: desc}
	if res, _ := bare.Execute(context.Background(), map[string]any{"label": "x"}); !strings.Contains(res.Error, "no way to ask") {
		t.Fatalf("without a proposer the operation is refused: %+v", res)
	}
	failing := &operationTool{name: "pl_uid_enroll", operation: "enroll", plugin: "org.example.uid", inv: cap, desc: desc, acts: &recordingProposer{fail: errors.New("too many")}}
	if res, _ := failing.Execute(context.Background(), map[string]any{"label": "x"}); !strings.Contains(res.Error, "not proposed: too many") {
		t.Fatalf("a refused proposal is named: %+v", res)
	}
}

// Through the activation: the descriptor's flag reaches the tools
// organ, a call through the registry proposes, and the confirmed
// dispatch reaches the guest and answers.
func TestOperatorConfirmedOperationsThroughTheActivation(t *testing.T) {
	h, err := broker.New(broker.Config{Store: newBrokerStore(t)})
	if err != nil {
		t.Fatal(err)
	}
	prop := &recordingProposer{}
	reg := newRegistry(t)
	ap, err := Activate(context.Background(), actsPkg(t, "org.example.uid"), reg, &Options{Broker: h, Acts: prop})
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	t.Cleanup(func() { _ = ap.Deactivate(context.Background()) })
	var enroll, list string
	for _, n := range ap.ToolNames {
		if strings.HasSuffix(n, "_enroll") {
			enroll = n
		} else if strings.HasSuffix(n, "_list") {
			list = n
		}
	}
	discovery := func(name string) tools.Discovery {
		tl, ok := reg.Get(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		return tl.(tools.Discoverable).Discovery()
	}
	if !discovery(enroll).OperatorConfirms || discovery(list).OperatorConfirms || !discovery(enroll).Primary || discovery(list).Primary {
		t.Fatal("the organ shows which operation needs the operator")
	}
	res, err := reg.Execute(context.Background(), enroll, map[string]any{"label": "Quinn"})
	if err != nil || !strings.Contains(res.Output, `"proposed":true`) {
		t.Fatalf("a registry call proposes: %v %+v", err, res)
	}
	if len(prop.proposals) != 1 || prop.proposals[0].Owner != any(ap) ||
		prop.proposals[0].Subject != (StandingSubject{Tier: ap.Tier, PublisherID: ap.PublisherID, PackageHash: ap.PackageHash}) {
		t.Fatalf("proposal did not carry the proposing activation's owner and verified subject: %+v", prop.proposals)
	}
	ctx := WithOperatorAct(context.Background(), OperatorAct{ID: "act-test", ConfirmedAt: time.Now()})
	res, err = reg.Execute(ctx, enroll, map[string]any{"label": "Quinn"})
	if err != nil || !strings.Contains(res.Output, `"echoed":true`) {
		t.Fatalf("the confirmed dispatch reaches the guest: %v %+v", err, res)
	}
	if res, _ := reg.Execute(context.Background(), list, nil); !strings.Contains(res.Output, `"echoed":true`) {
		t.Fatalf("an ordinary operation answers: %+v", res)
	}
}

// gatedProposer is a host seam with the operator's standing word: which
// operations are confirmed once and for all, and whether the plugin is
// read only.
type gatedProposer struct {
	recordingProposer
	standing map[string]bool
	readOnly bool
	gated    []string
}

func (g *gatedProposer) StandingConfirmation(plugin, operation string, _ StandingSubject) (OperatorAct, bool) {
	if g.standing[operation] {
		return OperatorAct{ID: "auto", ConfirmedAt: time.Date(2026, 9, 12, 17, 0, 0, 0, time.UTC)}, true
	}
	return OperatorAct{}, false
}

func (g *gatedProposer) AdmitOperation(plugin, operation, effects string) error {
	g.gated = append(g.gated, operation+":"+effects)
	if g.readOnly && !strings.HasPrefix(effects, "read.") {
		return errors.New(operation + " is a " + effects + " operation and the operator granted " + plugin + " read only")
	}
	return nil
}

// THE OPERATOR'S STANDING WORD AT THE SEAM:
// a standing confirmation ("Always") dispatches at once with the auto
// stamp and proposes nothing; the read-only gate refuses a write
// operation before it is proposed, before a confirmed dispatch too, and
// lets a read operation through; a seam without either is unchanged.
func TestStandingConfirmationAndTheOperatorsGateAtTheSeam(t *testing.T) {
	stamped := func(t *testing.T, frame []byte) map[string]any {
		t.Helper()
		var req struct {
			Params struct {
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.Unmarshal(frame, &req); err != nil {
			t.Fatal(err)
		}
		stamp, _ := req.Params.Arguments["_host_operator_act"].(map[string]any)
		return stamp
	}
	desc := &opDescriptor{operatorConfirms: true, summary: "Enroll", effects: "write.local"}

	// Always: the dispatch crosses the wall now, stamped auto; no proposal.
	cap := &frameCapture{}
	seam := &gatedProposer{standing: map[string]bool{"enroll": true}}
	tool := &operationTool{name: "pl_uid_enroll", operation: "enroll", plugin: "org.example.uid", inv: cap, desc: desc, acts: seam}
	res, err := tool.Execute(context.Background(), map[string]any{"label": "Quinn"})
	if err != nil || res.Error != "" || strings.Contains(res.Output, "proposed") {
		t.Fatalf("a standing confirmation runs the call: %v %+v", err, res)
	}
	if cap.frame == nil || len(seam.proposals) != 0 {
		t.Fatal("the standing dispatch crosses the wall and proposes nothing")
	}
	if stamp := stamped(t, cap.frame); stamp["id"] != "auto" || stamp["confirmed_at"] != "2026-09-12T17:00:00Z" {
		t.Fatalf("the auto stamp: %v", stamp)
	}

	// Read only: a write operation is refused before any proposal …
	cap = &frameCapture{}
	seam = &gatedProposer{readOnly: true, standing: map[string]bool{"enroll": true}}
	tool = &operationTool{name: "pl_uid_enroll", operation: "enroll", plugin: "org.example.uid", inv: cap, desc: desc, acts: seam}
	res, err = tool.Execute(context.Background(), map[string]any{"label": "Quinn"})
	if err != nil || !strings.Contains(res.Error, "read only") || !strings.HasSuffix(res.Error, "nothing ran") || res.ReasonCode != ReasonOperatorGrant {
		t.Fatalf("read only refuses a write operation by name: %v %+v", err, res)
	}
	if cap.frame != nil || len(seam.proposals) != 0 {
		t.Fatal("nothing crosses the wall and nothing is proposed under read only")
	}
	// … before a confirmed dispatch as well (the gate wins over a standing word and over a confirm) …
	ctx := WithOperatorAct(context.Background(), OperatorAct{ID: "act-1", ConfirmedAt: time.Now()})
	if res, _ := tool.Execute(ctx, map[string]any{"label": "Quinn"}); !strings.Contains(res.Error, "read only") || cap.frame != nil {
		t.Fatalf("the gate stands before a confirmed dispatch: %+v", res)
	}
	// … and a read operation runs.
	rcap := &frameCapture{}
	list := &operationTool{name: "pl_uid_list", operation: "list", plugin: "org.example.uid", inv: rcap, desc: &opDescriptor{summary: "List", effects: "read.internal"}, acts: seam}
	if res, err := list.Execute(context.Background(), map[string]any{"q": "x"}); err != nil || res.Error != "" || rcap.frame == nil {
		t.Fatalf("a read operation runs under read only: %v %+v", err, res)
	}
	if len(seam.gated) != 3 || seam.gated[0] != "enroll:write.local" || seam.gated[2] != "list:read.internal" {
		t.Fatalf("every dispatch passes the gate once: %v", seam.gated)
	}
	// An open descriptor (no effect class) reaches the gate with "".
	open := &operationTool{name: "pl_uid_raw", operation: "raw", plugin: "org.example.uid", inv: &frameCapture{}, acts: seam}
	if res, _ := open.Execute(context.Background(), map[string]any{}); !strings.Contains(res.Error, "read only") || seam.gated[len(seam.gated)-1] != "raw:" {
		t.Fatalf("an operation of no declared class is gated as such: %+v %v", res, seam.gated)
	}

	// A seam without the optional words behaves as before: proposed.
	plainSeam := &recordingProposer{}
	plain := &operationTool{name: "pl_uid_enroll", operation: "enroll", plugin: "org.example.uid", inv: &frameCapture{}, desc: desc, acts: plainSeam}
	if res, _ := plain.Execute(context.Background(), map[string]any{"label": "x"}); !strings.Contains(res.Output, `"proposed":true`) || len(plainSeam.proposals) != 1 {
		t.Fatalf("a seam without a standing word proposes: %+v", res)
	}
}
