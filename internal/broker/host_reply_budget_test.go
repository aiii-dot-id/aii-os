package broker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestAHostSettingsReplyAtItsResultBudget(t *testing.T) {
	for _, mode := range []string{"queued", "synchronous fallback"} {
		for _, size := range []string{"fits", "one byte over"} {
			t.Run(mode+"/"+size, func(t *testing.T) {
				s := newStore(t)
				jobs := &laterJobs{refuses: mode == "synchronous fallback"}
				h := newHost(t, s, Config{Later: jobs.later})
				const id = "org.example.fixture"
				b := h.Bind(id, packagefmt.TierT0, nil)

				settings := map[string]any{"text": ""}
				empty, err := json.Marshal(map[string]any{"values": settings})
				if err != nil {
					t.Fatal(err)
				}
				n := maxOperationResultBytes - len(empty)
				fits := size == "fits"
				if !fits {
					n++
				}
				text := strings.Repeat("x", n)
				settings["text"] = text
				calls := 0
				b.SetSettings(func() map[string]any { calls++; return settings })
				raw, err := b.Dispatch(context.Background(), methodInvokeCall, []byte("{\"operation\":\"settings.get\"}"))
				if err != nil || len(raw) > bbb.MaxControlFrameBytes || calls != 1 {
					t.Fatalf("calls=%d, reply bytes=%d, err=%v", calls, len(raw), err)
				}
				var reply struct {
					OK              bool
					ReasonCode      string
					OperationResult struct{ Values map[string]string } `json:"operation_result"`
					Receipt         externalReceipt                    `json:"external_receipt"`
				}
				if err := json.Unmarshal(raw, &reply); err != nil {
					t.Fatal(err)
				}
				if reply.OK != fits || (fits && reply.OperationResult.Values["text"] != text) || (!fits && (reply.ReasonCode != reasonNetResponseTooBig || reply.OperationResult.Values != nil)) {
					t.Fatalf("delivery ok=%v reason=%q returned text bytes=%d", reply.OK, reply.ReasonCode, len(reply.OperationResult.Values["text"]))
				}
				queued := mode == "queued"
				seen := reply.Receipt

				if seen.DeliveryOutcome == nil || *seen.DeliveryOutcome != fits {
					t.Errorf("wrong delivery result for fits=%t", fits)
				}
				if !seen.OperationOutcome || !seen.Success {
					t.Errorf("completed getter reported failure: guest operation=%v success=%v", seen.OperationOutcome, seen.Success)
				}
				if seen.ID == "" || !seen.HostAuthored || seen.AuditPersisted == queued {
					t.Fatalf("receipt id=%q authored=%v persisted=%v", seen.ID, seen.HostAuthored, seen.AuditPersisted)
				}
				rows, err := s.PluginReceipts(id)
				if err != nil {
					t.Fatal(err)
				}
				if queued {
					if len(rows) != 0 || len(jobs.jobs) != 1 {
						t.Fatalf("before write: %d receipts, %d jobs", len(rows), len(jobs.jobs))
					}
					jobs.run()
				} else if len(rows) != 1 || len(jobs.jobs) != 0 {
					t.Fatalf("inline write: %d receipts, %d jobs", len(rows), len(jobs.jobs))
				}
				rows, err = s.PluginReceipts(id)
				if err != nil || len(rows) != 1 {
					t.Fatalf("after write: %d receipts, err=%v", len(rows), err)
				}
				var recorded externalReceipt
				if err := json.Unmarshal([]byte(rows[0].ReceiptJSON), &recorded); err != nil {
					t.Fatal(err)
				}
				if recorded.DeliveryOutcome == nil || *recorded.DeliveryOutcome != fits {
					t.Errorf("stored wrong delivery result for fits=%t", fits)
				}
				if !recorded.OperationOutcome || !rows[0].Success {
					t.Errorf("completed getter recorded as failed: stored operation=%v success=%v", recorded.OperationOutcome, rows[0].Success)
				}
				if rows[0].ReceiptID != seen.ID || recorded.ID != seen.ID || !recorded.AuditPersisted || recorded.OperationOutcome != seen.OperationOutcome || rows[0].Success != seen.Success {
					t.Fatal("the stored receipt disagrees with the receipt delivered to the caller")
				}
				t.Logf("host reads=%d reply bytes=%d delivered=%v operation_outcome=%v persisted at return=%v stored receipts=%d", calls, len(raw), reply.OK, seen.OperationOutcome, seen.AuditPersisted, len(rows))
			})
		}
	}
}
