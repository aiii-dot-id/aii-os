package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestExpandedOrdinaryPostKeepsObservedReceipt(t *testing.T) {
	// Fits the body read ceiling, but neither JSON escaping nor base64 fits the result frame.
	body := bytes.Repeat([]byte{1}, (maxOperationResultBytes*3)/4+1)
	for _, status := range []int{200, 503} {
		for _, optIn := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/opt-in=%v", status, optIn), func(t *testing.T) {
				var posts atomic.Int32
				ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						posts.Add(1)
					}
					w.Header().Set("Content-Type", "text/plain")
					w.WriteHeader(status)
					_, _ = w.Write(body)
				}))
				defer ts.Close()
				host, port := tsHostPort(t, ts)
				addr := fmt.Sprintf("%s:%d", host, port)
				st := newStore(t)
				h := newHost(t, st, Config{Grants: map[string]Grant{"p": {Hosts: []string{addr}}}, Guard: guardFor(ts), Transport: ts.Client().Transport})
				b := h.Bind("p", packagefmt.TierT2, []string{"net.outbound:" + addr})
				params := verbParams("http.post", ts.URL, `{"body":"one","content_type":"text/plain"}`)
				if optIn {
					params = params[:len(params)-1] + `,"accept_result_encoding":"opaque-v1"}`
				}
				wire, err := b.Dispatch(context.Background(), "invoke-call", []byte(params))
				if err != nil {
					t.Fatal(err)
				}
				var result struct {
					Status, ReasonCode string
					Payload            map[string]json.RawMessage `json:"operation_result"`
					Receipt            json.RawMessage            `json:"external_receipt"`
				}
				if err = json.Unmarshal(wire, &result); err != nil {
					t.Fatal(err)
				}
				var rec externalReceipt
				if err = json.Unmarshal(result.Receipt, &rec); err != nil {
					t.Fatal(err)
				}
				rows, err := st.PluginReceipts("p")
				if err != nil || len(rows) != 1 {
					t.Fatal(rows, err)
				}
				if rec.DeliveryOutcome == nil || *rec.DeliveryOutcome {
					t.Fatal("the receipt says an unencodable HTTP body was delivered")
				}
				gotHTTP := string(result.Payload["http_status"])
				if posts.Load() != 1 || !rec.TransportOutcome || rec.ProtocolStatus == nil || *rec.ProtocolStatus != status || !rec.AuditPersisted || rec.Effect != EffectPerformed || rec.Method != "POST" || rec.OperationOutcome != (status == 200) || rec.Success != (status == 200) || rows[0].Success != rec.OperationOutcome || rows[0].ReceiptID != rec.ID || !bytes.Equal(rows[0].ReceiptJSON, result.Receipt) || gotHTTP != strconv.Itoa(status) {
					t.Fatalf("posts=%d returned HTTP=%q receipt=%s stored success=%t", posts.Load(), gotHTTP, result.Receipt, rows[0].Success)
				}
				if result.Status != "failed" || result.Payload["body"] != nil || result.Payload["data_b64"] != nil || status == 503 && result.ReasonCode != reasonNetRemoteFailed || status == 200 && result.ReasonCode == "" {
					t.Fatal(result.Status, result.ReasonCode)
				}
			})
		}
	}
}
