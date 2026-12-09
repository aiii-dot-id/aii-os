package supervisor

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type upstreamFrameBuffer struct{ bytes.Buffer }

func (*upstreamFrameBuffer) Close() error { return nil }

func TestBrokerBudgetsTheCompleteUpstreamFrame(t *testing.T) {
	for _, lane := range []string{"session", "serialized"} {
		for _, queued := range []bool{false, true} {
			audit := "stored"
			if queued {
				audit = "pending"
			}
			t.Run(lane+"/"+audit, func(t *testing.T) {
				st, err := store.NewForTest(filepath.Join(t.TempDir(), "test.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				var jobs []func()
				h, err := broker.New(broker.Config{Store: st, Later: func(job func()) bool {
					if queued {
						jobs = append(jobs, job)
					}
					return queued
				}})
				if err != nil {
					t.Fatal(err)
				}
				binding := h.Bind("p", packagefmt.TierT0, nil)
				defer binding.Close()
				value := "quoted \" & <"
				calls := 0
				binding.SetSettings(func() map[string]any { calls++; return map[string]any{"key": value} })
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					frames := make(chan []byte)
					var buf upstreamFrameBuffer
					sc := NewSessionClientFrames(frames, &buf, binding, 4)
					s := &Supervisor{dispatcher: binding}
					ch := &child{cmd: &exec.Cmd{}, stdin: &buf, abandon: make(chan struct{})}
					if lane == "session" {
						go sc.Run(ctx)
						defer close(frames)
					}
					id := strings.Repeat("long<&-", 40) + "end"
					request, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "invoke.call", "params": map[string]string{"operation": "settings.get", "plugin_operation": strings.Repeat("p", 9000)}})
					if err != nil {
						t.Fatal(err)
					}

					request = bytes.ReplaceAll(request, []byte(`\u003c\u0026`), []byte("<&"))
					type receipt struct {
						ID        string
						Operation bool  `json:"operation_outcome"`
						Delivery  *bool `json:"delivery_outcome"`
						Saved     bool  `json:"audit_persisted"`
					}
					round := func(want bool) int {
						t.Helper()
						if lane == "session" {
							frames <- request
							synctest.Wait()
						} else {
							_, _, err := s.consumeFrame(ctx, ch, request)
							if err != nil {
								t.Fatalf("could not deliver correlated reply: %v", err)
							}
						}
						f, err := bbb.ReadFrame(&buf, bbb.MaxControlFrameBytes)
						if err != nil {
							t.Fatalf("could not read correlated reply: %v, session: %s", err, sc.FaultReason())
						}
						var ans struct {
							ID     string
							Result struct {
								OK      bool
								Reason  string                             `json:"reasonCode"`
								Receipt receipt                            `json:"external_receipt"`
								Payload struct{ Values map[string]string } `json:"operation_result"`
							}
						}
						if err := json.Unmarshal(f, &ans); err != nil {
							t.Fatal(err)
						}
						rr := ans.Result.Receipt
						if ans.ID != id || rr.ID == "" || ans.Result.OK != want || !rr.Operation || rr.Delivery == nil || *rr.Delivery != want || rr.Saved == queued {
							t.Fatalf("wrong correlation, outcome or persistence for deliverable=%t", want)
						}
						if want && ans.Result.Payload.Values["key"] != value || !want && (ans.Result.Reason != "NET_RESPONSE_TOO_LARGE" || ans.Result.Payload.Values != nil) {
							t.Fatal("incorrect payload or delivery refusal")
						}
						for _, job := range jobs {
							job()
						}
						jobs = nil
						rows, err := st.PluginReceipts("p")
						if err != nil {
							t.Fatal(err)
						}
						matches := 0
						for _, row := range rows {
							if row.ReceiptID == rr.ID {
								matches++
								var saved receipt
								if err := json.Unmarshal(row.ReceiptJSON, &saved); err != nil {
									t.Fatal(err)
								}
								if !row.Success || !saved.Saved || !saved.Operation || saved.Delivery == nil || *saved.Delivery != want {
									t.Fatal("stored evidence disagrees with wire")
								}
							}
						}
						if matches != 1 {
							t.Fatalf("got %d stored receipts", matches)
						}
						return len(f)
					}
					small := round(true)
					value += strings.Repeat("x", bbb.MaxControlFrameBytes-small)
					if size := round(true); size != bbb.MaxControlFrameBytes {
						t.Fatalf("actual frame %d at ceiling", size)
					}
					value += "x"
					round(false)
					value = "next call"
					round(true)
					if calls != 4 {
						t.Fatalf("%d getter executions for four requests", calls)
					}
				})
			})
		}
	}
}
