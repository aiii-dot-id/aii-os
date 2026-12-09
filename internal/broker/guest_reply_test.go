package broker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

type settingsAnswer struct {
	OK      bool                               `json:"ok"`
	Reason  string                             `json:"reasonCode"`
	Receipt json.RawMessage                    `json:"external_receipt"`
	Result  struct{ Values map[string]string } `json:"operation_result"`
}

func callForSettings(t *testing.T, b *Binding, label string) ([]byte, settingsAnswer, externalReceipt) {
	t.Helper()
	request, err := json.Marshal(map[string]string{"operation": opSettingsGet, "plugin_operation": label})
	if err != nil || len(request) > bbb.MaxControlFrameBytes {
		t.Fatalf("invalid fixture request (%d bytes): %v", len(request), err)
	}
	wire, err := b.Dispatch(context.Background(), methodInvokeCall, request)
	if err != nil || len(wire) > bbb.MaxControlFrameBytes {
		t.Fatalf("reply %d bytes: %v", len(wire), err)
	}
	var answer settingsAnswer
	if err := json.Unmarshal(wire, &answer); err != nil {
		t.Fatal(err)
	}
	var rec externalReceipt
	if err := json.Unmarshal(answer.Receipt, &rec); err != nil {
		t.Fatal(err)
	}
	return wire, answer, rec
}

func TestSettingsDeliveryAtTheEncodedFrameBoundary(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "stored"
		if queued {
			name = "pending"
		}
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			jobs := &laterJobs{refuses: !queued}
			b := newHost(t, s, Config{Later: jobs.later}).Bind("p", packagefmt.TierT0, nil)
			text := "quote \" and <"
			calls := 0
			b.SetSettings(func() map[string]any { calls++; return map[string]any{"text": text} })

			synctest.Test(t, func(t *testing.T) {
				label := strings.Repeat("m", 9000)
				sample, answer, _ := callForSettings(t, b, label)
				if !answer.OK {
					t.Fatal("calibration result refused")
				}
				jobs.run()
				text += strings.Repeat("x", bbb.MaxControlFrameBytes-len(sample))
				for _, over := range []bool{false, true} {
					if over {
						text += "x"
					}
					wire, answer, guest := callForSettings(t, b, label)
					if answer.OK == over || guest.DeliveryOutcome == nil || *guest.DeliveryOutcome == over || !guest.OperationOutcome || guest.AuditPersisted == queued {
						t.Fatalf("over=%t: wrong operation, delivery or persistence", over)
					}
					if !over && (len(wire) != bbb.MaxControlFrameBytes || answer.Result.Values["text"] != text) {
						t.Fatalf("full answer has %d bytes", len(wire))
					}
					if over && (answer.Reason != reasonNetResponseTooBig || answer.Result.Values != nil) {
						t.Fatal("expected a size refusal without the settings value")
					}
					jobs.run()
					rows, err := s.PluginReceipts("p")
					if err != nil {
						t.Fatal(err)
					}
					matched := 0
					for _, r := range rows {
						if r.ReceiptID != guest.ID {
							continue
						}
						matched++
						var stored externalReceipt
						if err := json.Unmarshal(r.ReceiptJSON, &stored); err != nil {
							t.Fatal(err)
						}
						if !r.Success || !stored.AuditPersisted || stored.DeliveryOutcome == nil || *stored.DeliveryOutcome != *guest.DeliveryOutcome {
							t.Fatal("audit disagrees with guest")
						}
					}
					if matched != 1 {
						t.Fatalf("%d matching audit rows", matched)
					}
				}
			})
			if calls != 3 {
				t.Fatalf("%d settings reads for three calls", calls)
			}
		})
	}
}

func TestCompactRefusalPreservesTheStoredReceipt(t *testing.T) {
	s := newStore(t)
	b := newHost(t, s, Config{}).Bind("p", packagefmt.TierT0, nil)
	calls := 0
	b.SetSettings(func() map[string]any { calls++; return map[string]any{"answer": "small"} })
	label := strings.Repeat("x", bbb.MaxControlFrameBytes-160)
	wire, answer, rec := callForSettings(t, b, label)
	if calls != 1 || answer.OK || answer.Reason != reasonNetResponseTooBig || len(wire) >= 1024 || rec.ID == "" || rec.Timestamp == "" || rec.Detail == "" || !rec.HostAuthored || !rec.OperationOutcome || rec.DeliveryOutcome == nil || *rec.DeliveryOutcome || !rec.AuditPersisted || rec.PluginOperation != "" {
		t.Fatal("incomplete or unbounded compact receipt")
	}
	rows, err := s.PluginReceipts("p")
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected one recorded call: %v", err)
	}
	var stored externalReceipt
	if err := json.Unmarshal(rows[0].ReceiptJSON, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.PluginOperation != label || stored.ID != rec.ID || stored.Timestamp != rec.Timestamp || !stored.Success || stored.DeliveryOutcome == nil || *stored.DeliveryOutcome {
		t.Fatal("full audit lost metadata or changed the outcome")
	}
}

func TestSettingsDeliveryWhenReceiptAppendFails(t *testing.T) {
	s := newStore(t)
	b := newHost(t, s, Config{}).Bind("p", packagefmt.TierT0, nil)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, answer, rec := callForSettings(t, b, "fixture")
	if !answer.OK || !rec.OperationOutcome || rec.DeliveryOutcome == nil || !*rec.DeliveryOutcome || rec.AuditPersisted {
		t.Fatal("append failure changed the operation or overstated persistence")
	}
}

func TestFailedOperationReportsItsDeliverableResult(t *testing.T) {
	s := newStore(t)
	b := newHost(t, s, Config{}).Bind("p", packagefmt.TierT0, nil)
	wire, err := b.resultReply(opSettingsGet, "", "", outcome{status: statusFailed, reason: reasonNetRemoteFailed, detail: "the read failed"})
	if err != nil {
		t.Fatal(err)
	}
	var answer settingsAnswer
	if err = json.Unmarshal(wire, &answer); err != nil {
		t.Fatal(err)
	}
	var rec externalReceipt
	if err = json.Unmarshal(answer.Receipt, &rec); err != nil {
		t.Fatal(err)
	}
	if answer.OK || answer.Reason != reasonNetRemoteFailed || rec.OperationOutcome || rec.DeliveryOutcome == nil || !*rec.DeliveryOutcome || rec.Detail != "the read failed" {
		t.Fatal("a deliverable failure must preserve its operation error and delivery outcome")
	}
}

func TestCompactedHTTPReceiptKeepsObservedEffect(t *testing.T) {
	s := newStore(t)
	b := newHost(t, s, Config{}).Bind("p", packagefmt.TierT2, nil)
	httpStatus := 200
	data := json.RawMessage(`{"http_status":200,"body":"ok"}`)
	o := outcome{status: statusSucceeded, transportOK: true, protocolStatus: &httpStatus, method: "POST", effect: EffectPerformed, operationResult: data,
		buffered: &bufferedPayload{kind: "http_body", fields: map[string]any{"http_status": 200, "body": "ok"}, data: []byte("ok")}}
	wire, err := b.resultReply("http.post", strings.Repeat("m", bbb.MaxControlFrameBytes-200), "fixture", o)
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Reason  string          `json:"reasonCode"`
		Receipt externalReceipt `json:"external_receipt"`
		Result  struct {
			HTTP int `json:"http_status"`
		} `json:"operation_result"`
	}
	if err = json.Unmarshal(wire, &reply); err != nil {
		t.Fatal(err)
	}
	rec := reply.Receipt
	if len(wire) >= 1024 || reply.Reason != reasonNetEffectUnknown || reply.Result.HTTP != httpStatus || rec.DeliveryOutcome == nil || *rec.DeliveryOutcome || !rec.OperationOutcome || rec.Method != "POST" || rec.ProtocolStatus == nil || *rec.ProtocolStatus != httpStatus || rec.Effect != EffectPerformed {
		t.Fatal("compact delivery refusal lost the performed HTTP effect or its legacy code")
	}
}
