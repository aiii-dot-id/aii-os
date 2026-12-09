package broker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestBufferedDomainMatchesBBBReference(t *testing.T) {
	raw, err := os.ReadFile("../../spec/bbb/vectors/json_domain.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Vectors []struct {
			Name, Kind string
			Text       string `json:"payload_utf8"`
			Hex        string `json:"payload_hex"`
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Vectors) < 20 {
		t.Fatalf("invalid fixture: %d %v", len(file.Vectors), err)
	}
	for _, v := range file.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			b := []byte(v.Text)
			if v.Hex != "" {
				b, err = hex.DecodeString(v.Hex)
				if err != nil {
					t.Fatal(err)
				}
			}
			if withinBBBDomain(b, 0) != (v.Kind == "accept") {
				t.Fatalf("wrong verdict for %s", v.Name)
			}
		})
	}
	for _, tc := range []struct {
		raw string
		ok  bool
	}{{"9007199254740991", true}, {"9007199254740992", false}, {"90071992547409910e-1", true}, {"9007199254740993.01", true}, {"1e100", false}, {"0 1", false}, {strings.Repeat("[", 64) + "1" + strings.Repeat("]", 64), true}, {strings.Repeat("[", 65) + "1" + strings.Repeat("]", 65), false}} {
		if withinBBBDomain([]byte(tc.raw), 0) != tc.ok {
			t.Fatal("wrong boundary for", tc.raw)
		}
	}
}

func TestBufferedResultNegotiationOnBroker(t *testing.T) {
	const raw = "{ \"id\":9007199254740993, \"id\":2, \"echo\":\"marker-only\" }"
	const scrub = "{ \"id\":9007199254740993, \"id\":2, \"echo\":\"{credential}\" }"
	t.Setenv("AII_SDK02_MARKER", "marker-only")
	for _, negotiated := range []bool{false, true} {
		t.Run(fmt.Sprintf("negotiated=%t", negotiated), func(t *testing.T) {
			var posts atomic.Int32
			ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" {
					t.Error("wrong operation")
				}
				posts.Add(1)
				if r.URL.Path == "/503" {
					w.WriteHeader(503)
				}
				fmt.Fprint(w, raw)
			}))
			defer ts.Close()
			host, port := tsHostPort(t, ts)
			addr := fmt.Sprintf("%s:%d", host, port)
			st := newStore(t)
			h := newHost(t, st, Config{Grants: map[string]Grant{"p": {Hosts: []string{addr}, KV: true, CredentialHandles: []string{"a"}}}, AuthProfiles: map[string]AuthProfile{"a": {SecretEnv: "AII_SDK02_MARKER", Host: host, Port: port}}, Guard: guardFor(ts), Transport: ts.Client().Transport})
			b := h.Bind("p", packagefmt.TierT2, []string{"net.outbound:" + addr, "ring4.kv"})
			if err := st.PluginKVPut(b.storageScope(), "key", "a\x00b", false, 10, 1000); err != nil {
				t.Fatal(err)
			}
			for i, name := range []string{"200", "503", "kv"} {
				params := kvParams("kv.get", "key", "")
				wantBytes := "a\x00b"
				wantKind := "kv_value"
				if name != "kv" {
					params = verbParams("http.post", ts.URL+"/"+name, `{"body":"hello","content_type":"text/plain","auth_profile":"a"}`)
					wantBytes = scrub
					wantKind = "http_body"
				}
				if negotiated {
					params = params[:len(params)-1] + `,"accept_result_encoding":"opaque-v1"}`
				}
				reply, err := b.Dispatch(context.Background(), "invoke-call", []byte(params))
				if err != nil {
					t.Fatal(err)
				}
				var env struct {
					Status, ReasonCode string
					Result             map[string]json.RawMessage `json:"operation_result"`
					Receipt            externalReceipt            `json:"external_receipt"`
				}
				if err := json.Unmarshal(reply, &env); err != nil {
					t.Fatal(err)
				}
				rec := env.Receipt
				rows, err := st.PluginReceipts("p")
				if err != nil || len(rows) != i+1 || rows[i].ReceiptID != rec.ID || rows[i].Success != (name != "503") || !rec.AuditPersisted || rec.OperationOutcome != (name != "503") {
					t.Fatal("persisted outcome mismatch", name, rows, rec, err)
				}
				if bytes.Contains(reply, []byte("marker-only")) {
					t.Fatal("redaction failed")
				}
				if name != "kv" && (rec.Effect != "performed" || string(env.Result["http_status"]) != name) {
					t.Fatal("lost effect or status", name)
				}
				if name == "503" && env.ReasonCode != "NET_REMOTE_OUTCOME_FAILED" {
					t.Fatal("lost remote reason")
				}
				if !negotiated {
					wantReason := map[string]string{"200": reasonNetEffectUnknown, "503": reasonNetRemoteFailed, "kv": reasonResultEncoding}[name]
					if env.Status != "failed" || env.ReasonCode != wantReason || env.Result["data_b64"] != nil || string(env.Result["delivery_error"]) != `"RESULT_ENCODING_UNSUPPORTED"` {
						t.Fatal("unadvertised encoding", string(reply))
					}
				} else {
					if (env.Status == "succeeded") != (name != "503") || string(env.Result["data_kind"]) != fmt.Sprintf("%q", wantKind) {
						t.Fatal("bad encoded outcome", string(reply))
					}
					var encoded string
					if err := json.Unmarshal(env.Result["data_b64"], &encoded); err != nil {
						t.Fatal(err)
					}
					data, err := base64.StdEncoding.DecodeString(encoded)
					if err != nil || string(data) != wantBytes {
						t.Fatal("not exact post-scrub bytes", name)
					}
				}
			}
			if posts.Load() != 2 {
				t.Fatal("unexpected delivery count", posts.Load())
			}
		})
	}
}

func TestBufferedResultFrameLimitPreservesTheObservedOperation(t *testing.T) {
	st := newStore(t)
	h := newHost(t, st, Config{Grants: map[string]Grant{"p": {KV: true}}})
	b := h.Bind("p", packagefmt.TierT2, []string{"ring4.kv"})
	source := bytes.Repeat([]byte{0xff}, maxOperationResultBytes)
	fields := map[string]any{"body": "legacy replacement", "http_status": 200}
	or, _ := json.Marshal(fields)
	status := 200
	reply, err := b.resultReply("http.post", "", "fixture", outcome{buffered: &bufferedPayload{kind: "http_body", encoding: opaqueEncoding, fields: fields, data: source}, operationResult: or, status: statusSucceeded, method: "POST", effect: EffectPerformed, protocolStatus: &status, transportOK: true})
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Status, ReasonCode string
		Result             map[string]json.RawMessage `json:"operation_result"`
		Receipt            externalReceipt            `json:"external_receipt"`
	}
	if err := json.Unmarshal(reply, &r); err != nil {
		t.Fatal(err)
	}
	if r.Status != "failed" || r.ReasonCode != reasonNetResponseTooBig || !r.Receipt.OperationOutcome || r.Receipt.Effect != EffectPerformed || r.Result["body"] != nil || r.Result["data_b64"] != nil || string(r.Result["http_status"]) != "200" {
		t.Fatalf("lost action at the frame limit: %s", reply)
	}
	rows, err := st.PluginReceipts("p")
	if err != nil || len(rows) != 1 || !rows[0].Success || rows[0].ReceiptID != r.Receipt.ID {
		t.Fatalf("audit disagrees: %v %v", rows, err)
	}
}

func TestInvalidBufferedMetadataCannotHideInOpaquePayload(t *testing.T) {
	st := newStore(t)
	b := newHost(t, st, Config{Grants: map[string]Grant{"p": {KV: true}}}).Bind("p", packagefmt.TierT2, []string{"ring4.kv"})
	result := json.RawMessage(`{"key":"bad\u0000key","value":"body\u0000"}`)
	reply, err := b.resultReply("kv.get", "", "fixture", outcome{buffered: &bufferedPayload{kind: "kv_value", encoding: opaqueEncoding, fields: map[string]any{"key": "bad\x00key", "value": "body\x00"}, data: []byte("body\x00")}, operationResult: result, status: statusSucceeded, transportOK: true})
	if err == nil || len(reply) != 0 {
		t.Fatalf("invalid metadata became a deliverable envelope: %s", reply)
	}
	rows, err := st.PluginReceipts("p")
	if err != nil || len(rows) != 1 || !rows[0].Success {
		t.Fatal("lost observed receipt", rows, err)
	}
}
