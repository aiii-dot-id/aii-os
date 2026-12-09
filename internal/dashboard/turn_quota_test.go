package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/coder/websocket"
)

func TestTurnFailureDistinguishesQuotaFromThrottle(t *testing.T) {
	for _, c := range []struct {
		name            string
		err             error
		failure, reason string
	}{
		{
			"429 insufficient_quota",
			&llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: `{"error":{"type":"insufficient_quota","message":"You exceeded your current quota"}}`},
			"provider_quota_limited", "Too Many Requests",
		},
		{
			"429 credit balance",
			fmt.Errorf("turn: %w", &llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: `{"error":{"message":"Your credit balance is too low"}}`}),
			"provider_quota_limited", "Too Many Requests",
		},
		{
			"429 billing",
			&llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: `billing_hard_limit_reached`},
			"provider_quota_limited", "Too Many Requests",
		},
		{
			"429 plain rate limit throttle",
			&llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: `{"error":{"type":"rate_limit_error","message":"Too many requests, please slow down"}}`},
			"provider_rate_limited", "Too Many Requests",
		},
		{
			"429 empty body throttle",
			&llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: ""},
			"provider_rate_limited", "Too Many Requests",
		},
		{
			"402 payment required",
			&llm.HTTPError{StatusCode: http.StatusPaymentRequired, Body: "payment required"},
			"provider_quota_limited", "Payment Required",
		},
		{
			"400 credit balance",
			&llm.HTTPError{StatusCode: http.StatusBadRequest, Body: `{"error":{"message":"Your credit balance is too low to access the API"}}`},
			"provider_quota_limited", "Bad Request",
		},
		{
			"401 with quota text stays auth failure",
			&llm.HTTPError{StatusCode: http.StatusUnauthorized, Body: "invalid key for quota"},
			"provider_failed", "Unauthorized",
		},
		{
			"503 unavailable",
			&llm.HTTPError{StatusCode: http.StatusServiceUnavailable, Body: "overloaded"},
			"provider_failed", "Service Unavailable",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			failure, reason := turnFailure(c.err)
			if failure != c.failure || reason != c.reason {
				t.Fatalf("turnFailure(%v) = (%q, %q), want (%q, %q)", c.err, failure, reason, c.failure, c.reason)
			}
		})
	}
}

func readRawErrorFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws read: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("ws decode: %v", err)
		}
		if m["type"] == "error" {
			return m
		}
	}
}

func TestGenesisAndChatErrorFramesCarryQuotaClassAndProvider(t *testing.T) {
	t.Run("genesis_429_quota", func(t *testing.T) {
		s := New("127.0.0.1", 0, &WSHandler{
			HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
				return "", fmt.Errorf("the firstboot prompt got no answer: %w", &llm.HTTPError{
					StatusCode: http.StatusTooManyRequests,
					Body:       `{"error":{"type":"insufficient_quota"}}`,
				})
			},
		})
		addr, err := s.Start(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Shutdown(context.Background())
		conn := dialWS(t, addr)
		sendMsg(t, conn, ClientMessage{
			Type:    "genesis",
			Genesis: &GenesisRequest{Provider: "Claude (Pro/Max)", Endpoint: "https://api.example.test", Model: "claude-sonnet"},
		})
		frame := readRawErrorFrame(t, conn)
		if frame["turn_failure"] != "provider_quota_limited" {
			t.Fatalf("turn_failure = %v, want provider_quota_limited (frame=%v)", frame["turn_failure"], frame)
		}
		if frame["turn_provider"] != "Claude (Pro/Max)" {
			t.Fatalf("turn_provider = %v, want Claude (Pro/Max) (frame=%v)", frame["turn_provider"], frame)
		}
		if frame["provider"] != nil && frame["provider"] != "" {
			t.Fatalf("genesis error must not reuse discovery provider field: %v", frame["provider"])
		}
	})

	t.Run("genesis_429_plain_throttle", func(t *testing.T) {
		s := New("127.0.0.1", 0, &WSHandler{
			HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
				return "", &llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: `{"error":{"type":"rate_limit_error"}}`}
			},
		})
		addr, err := s.Start(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Shutdown(context.Background())
		conn := dialWS(t, addr)
		sendMsg(t, conn, ClientMessage{
			Type:    "genesis",
			Genesis: &GenesisRequest{Provider: "Claude (Pro/Max)", Endpoint: "https://api.example.test", Model: "claude-sonnet"},
		})
		frame := readRawErrorFrame(t, conn)
		if frame["turn_failure"] != "provider_rate_limited" {
			t.Fatalf("turn_failure = %v, want provider_rate_limited (frame=%v)", frame["turn_failure"], frame)
		}
		if frame["turn_provider"] != "Claude (Pro/Max)" {
			t.Fatalf("turn_provider = %v, want Claude (Pro/Max)", frame["turn_provider"])
		}
	})

	t.Run("chat_429_quota_vs_throttle", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			body    string
			wantCls string
		}{
			{"quota", `{"error":{"code":"insufficient_quota"}}`, "provider_quota_limited"},
			{"throttle", `{"error":{"code":"rate_limit_exceeded"}}`, "provider_rate_limited"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := New("127.0.0.1", 0, &WSHandler{
					Speaker: "identity",
					HandleMessage: func(ctx context.Context, msg string) (string, error) {
						return "", &llm.HTTPError{StatusCode: http.StatusTooManyRequests, Body: tc.body}
					},
				})
				addr, err := s.Start(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				defer s.Shutdown(context.Background())
				conn := dialWS(t, addr)
				sendMsg(t, conn, ClientMessage{Type: "chat", RequestID: "q1", Message: "Hello"})
				frame := readRawErrorFrame(t, conn)
				if frame["turn_failure"] != tc.wantCls {
					t.Fatalf("turn_failure = %v, want %q (frame=%v)", frame["turn_failure"], tc.wantCls, frame)
				}
			})
		}
	})
}
