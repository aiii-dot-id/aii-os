package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/coder/websocket"
)

func requestOptionsFixture(t *testing.T) *conversation.RequestOptions {
	t.Helper()
	var options conversation.RequestOptions
	if err := json.Unmarshal([]byte(`{"allowed_tools":["read"],"response_format":{"type":"json_schema","json_schema":{"name":"answer","strict":true,"schema":{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}}}}`), &options); err != nil {
		t.Fatal(err)
	}
	return &options
}

func TestRequestOptionsTravelWithoutReplacingSpokenWords(t *testing.T) {
	var admitted atomic.Bool
	h := &WSHandler{Speaker: "identity", HandleMessage: func(context.Context, string) (string, error) { return "", nil }, ReleaseTurn: func() {}}
	h.AdmitRequest = func(ctx context.Context, _ string) error {
		opts, present := conversation.RequestOptionsFromContext(ctx)
		if !present || opts.AllowedTools == nil || len(*opts.AllowedTools) != 1 || (*opts.AllowedTools)[0] != "read" {
			t.Error("admission lost tool scope")
		}
		admitted.Store(true)
		return nil
	}
	h.ObserveChat = func(ctx context.Context, _ string, _ func(string, string, string)) (string, error) {
		opts, present := conversation.RequestOptionsFromContext(ctx)
		if !present || opts.ResponseFormat == nil || !admitted.Load() {
			t.Error("turn lost request contract")
		}
		ChatStructuredOutput(ctx, json.RawMessage(`{"answer":42}`))
		return "I read the source.\n\n{\"answer\":42}", nil
	}
	s := New("127.0.0.1", 0, h)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn := dialWS(t, addr)
	sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "scoped-1", Message: "read", RequestOptions: requestOptionsFixture(t)})
	for {
		got := drainUntil(t, conn, "response")
		if !got.Done {
			continue
		}
		if got.RequestID != "scoped-1" || string(got.StructuredOutput) != `{"answer":42}` || got.Message != "I read the source.\n\n{\"answer\":42}" {
			t.Fatalf("response lost a contract: %+v", got)
		}
		break
	}
}

func TestRequestOptionsRejectAmbiguityBeforeAdmission(t *testing.T) {
	var calls atomic.Int32
	h := &WSHandler{HandleMessage: func(context.Context, string) (string, error) { calls.Add(1); return "", nil }, AdmitRequest: func(context.Context, string) error { calls.Add(1); return nil }, ReleaseTurn: func() {}}
	s := New("127.0.0.1", 0, h)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	for _, raw := range []string{
		`{"type":"chat","request_id":"x","message":"q","request_options":{"unknown":true}}`,
		`{"type":"chat","request_id":"x","message":"q","request_options":{}}`,
		`{"type":"chat","request_id":"x","message":"q","request_options":{"allowed_tools":["read"],"allowed_tools":[]}}`,
		`{"type":"chat","request_id":"x","message":"q","request_options":null}`,
		`{"type":"chat","request_id":"x","message":"q","request_options":{"allowed_tools":null}}`,
		`{"type":"chat","request_id":"x","message":"q","request_options":{"response_format":null}}`,
		`{"type":"chat","request_id":"x","message":"q","Request_Options":{"allowed_tools":[]}}`,
		`{"type":"chat","request_id":"x","message":"q","request_options":{"allowed_tools":["read","read"]}}`,
		`{"type":"chat","message":"q","request_options":{"allowed_tools":[]}}`,
		`{"type":"query","request_id":"x","query":"status","request_options":{"allowed_tools":[]}}`,
	} {
		conn := dialWS(t, addr)
		if err := conn.Write(t.Context(), websocket.MessageText, []byte(raw)); err != nil {
			t.Fatal(err)
		}
		got := drainUntil(t, conn, "error")
		if got.RequestErrorCode != "REQUEST_OPTIONS_INVALID" {
			t.Fatalf("wrong rejection: %+v", got)
		}
		conn.Close(websocket.StatusNormalClosure, "")
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid contract admitted %d times", calls.Load())
	}
}

func TestRequestOptionsRequireSupportingHandler(t *testing.T) {
	var called atomic.Bool
	h := &WSHandler{HandleMessage: func(context.Context, string) (string, error) { called.Store(true); return "no", nil }}
	s := New("127.0.0.1", 0, h)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn := dialWS(t, addr)
	sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "unsupported", Message: "q", RequestOptions: requestOptionsFixture(t)})
	got := drainUntil(t, conn, "error")
	if got.RequestErrorCode != "REQUEST_OPTIONS_UNSUPPORTED" || called.Load() {
		t.Fatalf("silently dropped contract: %+v", got)
	}
}

func TestARefusedRequestSaysWhetherItsOptionsOrTheMomentRefusedIt(t *testing.T) {
	for want, refusal := range map[string]error{
		"REQUEST_OPTIONS_INVALID": fmt.Errorf("admission: %w", &conversation.RequestOptionsError{Reason: "allowed_tools names a tool this turn does not have"}),
		"REQUEST_NOT_ADMITTED":    errors.New("another turn is active"),
	} {
		t.Run(want, func(t *testing.T) {
			var called atomic.Bool
			h := &WSHandler{
				AdmitRequest:  func(context.Context, string) error { return refusal },
				ReleaseTurn:   func() {},
				HandleMessage: func(context.Context, string) (string, error) { called.Store(true); return "no", nil },
			}
			s := New("127.0.0.1", 0, h)
			addr, err := s.Start(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Shutdown(context.Background())
			conn := dialWS(t, addr)
			sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "refused", Message: "q", RequestOptions: requestOptionsFixture(t)})
			got := drainUntil(t, conn, "error")
			if got.RequestID != "refused" || got.RequestErrorCode != want || called.Load() {
				t.Fatalf("want %s on the refused request's own frame, turn not run: %+v", want, got)
			}
		})
	}
}

func TestRequestOptionsCannotReturnUnvalidatedOutput(t *testing.T) {
	for _, output := range []string{"", `{"answer":"wrong"}`, `{"answer":1,"answer":2}`} {
		t.Run(output, func(t *testing.T) {
			h := &WSHandler{HandleMessage: func(ctx context.Context, _ string) (string, error) {
				ChatStructuredOutput(ctx, json.RawMessage(output))
				return "spoken words", nil
			}, AdmitRequest: func(context.Context, string) error { return nil }, ReleaseTurn: func() {}}
			s := New("127.0.0.1", 0, h)
			addr, err := s.Start(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Shutdown(context.Background())
			conn := dialWS(t, addr)
			sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "bad-result", Message: "q", RequestOptions: requestOptionsFixture(t)})
			got := drainUntil(t, conn, "error")
			if got.RequestID != "bad-result" || got.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" || !strings.Contains(got.Message, "identity error") {
				t.Fatalf("not failed: %+v", got)
			}
		})
	}
}

func TestRequestOptionsSurviveDisconnectAndEndAtShutdown(t *testing.T) {
	deadline, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, inspect := make(chan struct{}), make(chan struct{})
	checked, released := make(chan struct{}), make(chan struct{})
	h := &WSHandler{
		AdmitRequest: func(context.Context, string) error { return nil },
		ReleaseTurn:  func() {},
		HandleMessage: func(ctx context.Context, _ string) (string, error) {
			defer close(released)
			close(started)
			select {
			case <-inspect:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			opts, ok := conversation.RequestOptionsFromContext(ctx)
			if !ok || opts.AllowedTools == nil || len(*opts.AllowedTools) != 1 || opts.ResponseFormat == nil {
				t.Error("disconnect dropped admitted options")
			}
			close(checked)
			<-ctx.Done()
			return "", ctx.Err()
		},
	}
	s := New("127.0.0.1", 0, h)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn := dialWS(t, addr)
	sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "lifetime", Message: "q", RequestOptions: requestOptionsFixture(t)})
	select {
	case <-started:
	case <-deadline.Done():
		t.Fatal("turn did not start")
	}
	conn.CloseNow()
	waitForConnsAtMost(t, s, 0)
	close(inspect)
	select {
	case <-checked:
	case <-deadline.Done():
		t.Fatal("turn lost with connection")
	}
	s.Shutdown(context.Background())
	select {
	case <-released:
	case <-deadline.Done():
		t.Fatal("turn not released by shutdown")
	}
}

func exactCompactDashboardSchema(t *testing.T, targetBytes int, pattern string) map[string]any {
	t.Helper()
	makeSchema := func(pad int) map[string]any {
		answer := map[string]any{"type": "string", "description": strings.Repeat("a", pad)}
		if pattern != "" {
			answer["pattern"] = pattern
		}
		return map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"answer": answer},
			"required":             []any{"answer"},
			"additionalProperties": false,
		}
	}
	base, err := json.Marshal(makeSchema(0))
	if err != nil {
		t.Fatalf("marshal base schema: %v", err)
	}
	if targetBytes < len(base) {
		t.Fatalf("targetBytes %d < base %d", targetBytes, len(base))
	}
	s := makeSchema(targetBytes - len(base))
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal padded schema: %v", err)
	}
	if len(raw) != targetBytes {
		t.Fatalf("exactCompactDashboardSchema: got %d bytes, want %d", len(raw), targetBytes)
	}
	return s
}

func packDash256KSinglePatternFrame(t *testing.T, reqID string) ([]byte, int) {
	t.Helper()
	build := func(reps int) ([]byte, int) {
		schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"p": map[string]any{
					"type":    "string",
					"pattern": "^[" + strings.Repeat(`\p{L}`, reps) + "]$",
				},
			},
		}
		schemaBytes, err := json.Marshal(schema)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := json.Marshal(ClientMessage{
			Type:      "chat",
			RequestID: reqID,
			Message:   "probe",
			RequestOptions: &conversation.RequestOptions{
				ResponseFormat: &llm.ResponseFormat{
					Type: "json_schema",
					JSONSchema: &llm.JSONSchemaFormat{
						Name:   "dash256k_probe",
						Strict: true,
						Schema: schema,
					},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return frame, len(schemaBytes)
	}
	lo, hi, best := 1, maxTextFrameBytes/5, 1
	for lo <= hi {
		mid := (lo + hi) / 2
		frame, _ := build(mid)
		if len(frame) <= maxTextFrameBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	frame, schemaLen := build(best)
	if len(frame) > maxTextFrameBytes || len(frame) < 250<<10 {
		t.Fatalf("packed frame len = %d (schema=%d), want in [256000, %d]", len(frame), schemaLen, maxTextFrameBytes)
	}
	return frame, schemaLen
}

func TestResponseFormatSizeBoundUnderBothTokenPolicies(t *testing.T) {
	bound := limits.DefaultMaxInputSchemaBytes
	limitStr := strconv.Itoa(bound)
	const token = "fixture-token-0123456789"

	for _, requireToken := range []bool{false, true} {
		name := "token_not_required"
		if requireToken {
			name = "token_required"
		}
		t.Run(name, func(t *testing.T) {

			var turnEntryCalls atomic.Int32
			h := &WSHandler{
				Speaker: "identity",
				AdmitRequest: func(context.Context, string) error {
					turnEntryCalls.Add(1)
					return nil
				},
				ObserveChat: func(ctx context.Context, _ string, _ func(string, string, string)) (string, error) {
					ChatStructuredOutput(ctx, json.RawMessage(`{"answer":"ok"}`))
					return `{"answer":"ok"}`, nil
				},
				HandleMessage: func(context.Context, string) (string, error) {
					turnEntryCalls.Add(1)
					return "", nil
				},
				ReleaseTurn: func() {},
			}
			s := New("127.0.0.1", 0, h)
			if requireToken {
				s.SetAccessToken(true, token)
			} else {
				s.SetAccessToken(false, "")
			}
			boundAddr, err := s.Start("")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Shutdown(context.Background()) })

			openSession := func() *websocket.Conn {
				if !requireToken {
					return dialHello(t, boundAddr, "", "", "")
				}

				_, resp, dialErr := websocket.Dial(t.Context(), "ws://"+boundAddr+"/ws?interaction_version=1", &websocket.DialOptions{
					HTTPHeader: http.Header{"Origin": []string{"http://" + boundAddr}},
				})
				if dialErr == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
					t.Fatalf("token-required policy did not refuse unauthenticated handshake: err=%v resp=%v", dialErr, resp)
				}
				status, cookie, key := signIn(t, boundAddr, boundAddr, token)
				if status != http.StatusNoContent || cookie == "" || key == "" {
					t.Fatalf("signIn failed: status=%d has_cookie=%t has_key=%t", status, cookie != "", key != "")
				}
				return dialHello(t, boundAddr, cookie, key)
			}

			conn := openSession()
			frame256k, schemaLen256k := packDash256KSinglePatternFrame(t, "oversize-256k")
			t.Logf("policy=%s frame_bytes=%d schema_bytes=%d limit=%d", name, len(frame256k), schemaLen256k, bound)
			if err := conn.Write(t.Context(), websocket.MessageText, frame256k); err != nil {
				t.Fatal(err)
			}
			got256k := drainUntil(t, conn, "error")
			if got256k.RequestID != "oversize-256k" || got256k.RequestErrorCode != "REQUEST_OPTIONS_INVALID" {
				t.Fatalf("256 KiB schema refusal: want REQUEST_OPTIONS_INVALID for oversize-256k, got %+v", got256k)
			}
			if !strings.Contains(got256k.Message, strconv.Itoa(schemaLen256k)) || !strings.Contains(got256k.Message, limitStr) {
				t.Fatalf("256 KiB schema refusal must report size %d and limit %d, got %q", schemaLen256k, bound, got256k.Message)
			}
			if turnEntryCalls.Load() != 0 {
				t.Fatalf("256 KiB schema entered turn handler %d times, want 0", turnEntryCalls.Load())
			}

			benignOverMsg := ClientMessage{
				Type:      "chat",
				RequestID: "oversize-benign-plus1",
				Message:   "probe",
				RequestOptions: &conversation.RequestOptions{
					ResponseFormat: &llm.ResponseFormat{
						Type: "json_schema",
						JSONSchema: &llm.JSONSchemaFormat{
							Name:   "over_benign_plus1",
							Strict: true,
							Schema: exactCompactDashboardSchema(t, bound+1, "^[a-z]+$"),
						},
					},
				},
			}
			benignOverFrame, err := json.Marshal(benignOverMsg)
			if err != nil {
				t.Fatal(err)
			}
			if len(benignOverFrame) > maxTextFrameBytes {
				t.Fatalf("benign bound+1 frame len=%d exceeds maxTextFrameBytes=%d", len(benignOverFrame), maxTextFrameBytes)
			}
			if err := conn.Write(t.Context(), websocket.MessageText, benignOverFrame); err != nil {
				t.Fatal(err)
			}
			gotBenignPlus1 := drainUntil(t, conn, "error")
			if gotBenignPlus1.RequestID != "oversize-benign-plus1" || gotBenignPlus1.RequestErrorCode != "REQUEST_OPTIONS_INVALID" {
				t.Fatalf("benign bound+1 refusal: want REQUEST_OPTIONS_INVALID, got %+v", gotBenignPlus1)
			}
			if !strings.Contains(gotBenignPlus1.Message, strconv.Itoa(bound+1)) || !strings.Contains(gotBenignPlus1.Message, limitStr) {
				t.Fatalf("benign bound+1 refusal must report size %d and limit %d, got %q", bound+1, bound, gotBenignPlus1.Message)
			}
			if turnEntryCalls.Load() != 0 {
				t.Fatalf("benign bound+1 schema entered turn handler %d times, want 0", turnEntryCalls.Load())
			}

			overMsg := ClientMessage{
				Type:      "chat",
				RequestID: "oversize-plus1",
				Message:   "probe",
				RequestOptions: &conversation.RequestOptions{
					ResponseFormat: &llm.ResponseFormat{
						Type: "json_schema",
						JSONSchema: &llm.JSONSchemaFormat{
							Name:   "over_plus1",
							Strict: true,
							Schema: exactCompactDashboardSchema(t, bound+1, "[unclosed"),
						},
					},
				},
			}
			sendMsg(t, conn, overMsg)
			gotPlus1 := drainUntil(t, conn, "error")
			if gotPlus1.RequestID != "oversize-plus1" || gotPlus1.RequestErrorCode != "REQUEST_OPTIONS_INVALID" {
				t.Fatalf("bound+1 refusal: want REQUEST_OPTIONS_INVALID, got %+v", gotPlus1)
			}
			if !strings.Contains(gotPlus1.Message, strconv.Itoa(bound+1)) || !strings.Contains(gotPlus1.Message, limitStr) {
				t.Fatalf("bound+1 refusal must report size %d and limit %d, got %q", bound+1, bound, gotPlus1.Message)
			}
			if strings.Contains(gotPlus1.Message, "RE2") {
				t.Fatalf("bound+1 reached regex compile before size refusal: %q", gotPlus1.Message)
			}
			if turnEntryCalls.Load() != 0 {
				t.Fatalf("bound+1 schema entered turn handler %d times, want 0", turnEntryCalls.Load())
			}

			atBoundMsg := ClientMessage{
				Type:      "chat",
				RequestID: "exact-bound",
				Message:   "probe",
				RequestOptions: &conversation.RequestOptions{
					ResponseFormat: &llm.ResponseFormat{
						Type: "json_schema",
						JSONSchema: &llm.JSONSchemaFormat{
							Name:   "at_bound",
							Strict: true,
							Schema: exactCompactDashboardSchema(t, bound, "^[a-z]+$"),
						},
					},
				},
			}
			sendMsg(t, conn, atBoundMsg)
			for {
				got := drainUntil(t, conn, "response")
				if !got.Done {
					continue
				}
				if got.RequestID != "exact-bound" || string(got.StructuredOutput) != `{"answer":"ok"}` {
					t.Fatalf("exact bound response mismatch: %+v", got)
				}
				break
			}
			if turnEntryCalls.Load() != 1 {
				t.Fatalf("exact bound schema entered turn handler %d times, want 1", turnEntryCalls.Load())
			}
		})
	}
}

func TestDashboardDeliveryGuardReusesAdmittedCompiledSchema(t *testing.T) {
	h := &WSHandler{Speaker: "identity", HandleMessage: func(context.Context, string) (string, error) { return "", nil }, ReleaseTurn: func() {}}
	h.AdmitRequest = func(context.Context, string) error { return nil }
	h.ObserveChat = func(ctx context.Context, _ string, _ func(string, string, string)) (string, error) {

		if opts, ok := conversation.RequestOptionsFromContext(ctx); ok && opts.ResponseFormat != nil {
			opts.ResponseFormat.JSONSchema.Schema["properties"].(map[string]any)["answer"].(map[string]any)["type"] = "string"
		}
		ChatStructuredOutput(ctx, json.RawMessage(`{"answer":"wrong-type"}`))
		return `{"answer":"wrong-type"}`, nil
	}
	s := New("127.0.0.1", 0, h)
	addr, err := s.Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	conn := dialWS(t, addr)

	compiles, restore := llm.ObserveResponseFormatCompileForTest("answer")
	defer restore()

	sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "guard-once", Message: "q", RequestOptions: requestOptionsFixture(t)})
	var resp ServerMessage
	for {
		resp = drainUntil(t, conn, "response")
		if !resp.Done {
			if !resp.Stream || len(resp.StructuredOutput) != 0 {
				t.Fatalf("delivery guard unexpected intermediate response frame: %+v", resp)
			}
			continue
		}
		break
	}
	if resp.RequestID != "guard-once" || resp.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" || len(resp.StructuredOutput) != 0 {
		t.Fatalf("delivery guard response frame mismatch: %+v", resp)
	}
	errMsg := drainUntil(t, conn, "error")
	gotCompiles := compiles()
	if errMsg.RequestID != "guard-once" || errMsg.RequestErrorCode != "RESPONSE_FORMAT_VIOLATION" {
		t.Fatalf("delivery guard error frame mismatch: %+v", errMsg)
	}
	if gotCompiles != 1 {
		t.Fatalf("dashboard admission + delivery guard compiled schema %d times, want 1", gotCompiles)
	}
}
