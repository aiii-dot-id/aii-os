package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func signTimestampedV1(secret, targetURL, formFlag, deliveryID string, ts int64, contentType, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("v1\nPOST\n" + targetURL + "\n" + formFlag + "\n" + deliveryID + "\n" + strconv.FormatInt(ts, 10) + "\n" + contentType + "\n" + body))
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

type countingWebhookOp struct {
	name    string
	out     string
	errText string
	calls   atomic.Int64
	mu      sync.Mutex
	args    []string
}

func (c *countingWebhookOp) Name() string        { return c.name }
func (c *countingWebhookOp) Description() string { return "counting webhook fixture" }
func (c *countingWebhookOp) Parameters() map[string]any {
	return map[string]any{"type": "object"}
}
func (c *countingWebhookOp) Execute(_ context.Context, args map[string]any) (tools.Result, error) {
	c.calls.Add(1)
	b, _ := json.Marshal(args)
	c.mu.Lock()
	c.args = append(c.args, string(b))
	c.mu.Unlock()
	if c.errText != "" {
		return tools.Result{Error: c.errText}, nil
	}
	return tools.Result{Output: c.out}, nil
}

func TestTimestampedWebhookIDFormReplayConcurrencyAndRetrySemantics(t *testing.T) {
	a := liveApp(t)
	a.dashboard = dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{})
	a.dashboard.SetOrigin("https://identity.example.test")

	var nowSec atomic.Int64
	nowSec.Store(1_700_000_000)
	a.webhookNow = func() time.Time { return time.Unix(nowSec.Load(), 0).UTC() }

	const (
		pluginID = "org.example.tsid"
		hookPath = "events"
		secret   = "ts-id-secret"
	)
	targetURL := "https://identity.example.test/hooks/" + pluginID + "/" + hookPath
	decl := pluginhost.WebhookDecl{
		Path:      hookPath,
		Operation: "events.in",
		Signature: &pluginhost.WebhookSignature{
			Scheme:           pluginhost.SchemeHMACSHA256Timestamped,
			Header:           "X-Signature",
			Prefix:           "sha256=",
			SecretSetting:    "auth_token",
			TimestampHeader:  "X-Timestamp",
			DeliveryIDHeader: "X-Delivery-Id",
			MaxSkewSeconds:   120,
		},
	}

	op := &countingWebhookOp{
		name: pluginhost.ToolNameFor(pluginID, decl.Operation),
		out:  `{"arrival":{"id":"ev1","from":"svc","body":"hello"}}`,
	}
	if err := a.toolReg.RegisterDynamic(op, pluginID); err != nil {
		t.Fatal(err)
	}
	a.pluginMu.Lock()
	a.plugins = append(a.plugins, &pluginhost.ActivePlugin{ID: pluginID, Tier: packagefmt.TierT1, PublisherID: "webhook.test", Webhooks: []pluginhost.WebhookDecl{decl}})
	a.pluginMu.Unlock()
	grantSecret(t, a, pluginID, "auth_token", "tsid", "AII_TEST_BROKER09_TSID", secret)

	send := func(ts int64, deliveryID, ct, body string, extra map[string]string) *httptest.ResponseRecorder {
		sig := signTimestampedV1(secret, targetURL, "id", deliveryID, ts, ct, body)
		r := httptest.NewRequest(http.MethodPost, targetURL+"?unsigned=1", strings.NewReader(body))
		r.Header.Set("X-Signature", sig)
		r.Header.Set("X-Timestamp", strconv.FormatInt(ts, 10))
		r.Header.Set("X-Delivery-Id", deliveryID)
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		for k, v := range extra {
			r.Header.Add(k, v)
		}
		rec := httptest.NewRecorder()
		a.handleWebhook(rec, r, pluginID, hookPath)
		return rec
	}

	const workers = 12
	var okCount, conflictCount, otherCount atomic.Int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := send(nowSec.Load(), "deliv-race-1", "application/json", `{"k":1}`, map[string]string{
				"User-Agent":   "ua/1",
				"X-Request-Id": "rid-1",
			})
			switch rec.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusConflict:
				conflictCount.Add(1)
			default:
				otherCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if okCount.Load() != 1 || conflictCount.Load() != workers-1 || otherCount.Load() != 0 {
		t.Fatalf("concurrent deliveries: 200=%d 409=%d other=%d", okCount.Load(), conflictCount.Load(), otherCount.Load())
	}
	if got := op.calls.Load(); got != 1 {
		t.Fatalf("recorded plugin invocations = %d, want 1", got)
	}

	var handed struct {
		Query   string         `json:"query"`
		Headers map[string]any `json:"headers"`
	}
	if err := json.Unmarshal([]byte(op.args[0]), &handed); err != nil {
		t.Fatal(err)
	}
	if handed.Query != "" {
		t.Fatalf("unsigned query leaked on timestamped webhook: %q", handed.Query)
	}
	if got, _ := handed.Headers["Content-Type"].(string); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	for _, forbidden := range []string{"User-Agent", "X-Request-Id", "X-Signature", "X-Timestamp", "X-Delivery-Id"} {
		if _, ok := handed.Headers[forbidden]; ok {
			t.Fatalf("header %q leaked to plugin: %+v", forbidden, handed.Headers)
		}
	}

	nowSec.Add(30)
	if rec := send(nowSec.Load(), "deliv-race-1", "application/json", `{"k":1}`, nil); rec.Code != http.StatusConflict {
		t.Fatalf("re-signed id-form retry after admission: status=%d, want 409", rec.Code)
	}
	if got := op.calls.Load(); got != 1 {
		t.Fatalf("plugin ran on re-signed id-form duplicate: calls=%d, want 1", got)
	}

	rTamperCT := httptest.NewRequest(http.MethodPost, targetURL, strings.NewReader(`{"k":2}`))
	rTamperCT.Header.Set("X-Signature", signTimestampedV1(secret, targetURL, "id", "deliv-ct", nowSec.Load(), "application/json", `{"k":2}`))
	rTamperCT.Header.Set("X-Timestamp", strconv.FormatInt(nowSec.Load(), 10))
	rTamperCT.Header.Set("X-Delivery-Id", "deliv-ct")
	rTamperCT.Header.Set("Content-Type", "text/plain")
	recCT := httptest.NewRecorder()
	a.handleWebhook(recCT, rTamperCT, pluginID, hookPath)
	if recCT.Code != http.StatusUnauthorized || op.calls.Load() != 1 {
		t.Fatalf("tampered Content-Type: status=%d calls=%d, want 401 and 1", recCT.Code, op.calls.Load())
	}

	if rec := send(nowSec.Load(), "deliv-dup-ct", "application/json", `{"k":3}`, map[string]string{"Content-Type": "text/plain"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate Content-Type: status=%d, want 401", rec.Code)
	}

	op.errText = "boom after side effect"
	if rec := send(nowSec.Load(), "deliv-fail-exec", "application/json", `{"k":4}`, nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed execution: status=%d, want 500", rec.Code)
	}
	if got := op.calls.Load(); got != 2 {
		t.Fatalf("calls after failed execution = %d, want 2", got)
	}
	op.errText = ""
	if rec := send(nowSec.Load()+5, "deliv-fail-exec", "application/json", `{"k":4}`, nil); rec.Code != http.StatusConflict {
		t.Fatalf("retry after admitted execution error: status=%d, want 409", rec.Code)
	}
	if got := op.calls.Load(); got != 2 {
		t.Fatalf("retry after execution error re-ran plugin: calls=%d, want 2", got)
	}

	a.store.SetFrozen(true, "safe test")
	if rec := send(nowSec.Load(), "deliv-safe", "application/json", `{"k":5}`, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("SAFE mode status=%d, want 503", rec.Code)
	}
	if got := op.calls.Load(); got != 2 {
		t.Fatalf("SAFE mode ran plugin: calls=%d, want 2", got)
	}
}

func TestTimestampedWebhookPreAdmission503DoesNotBurnIDAndBodyFormSemantics(t *testing.T) {
	t.Run("pre_admission_503_writes_no_claim_so_resigned_id_retry_succeeds", func(t *testing.T) {
		a := liveApp(t)
		a.dashboard = dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{})
		a.dashboard.SetOrigin("https://identity.example.test")
		var nowSec atomic.Int64
		nowSec.Store(1_700_100_000)
		a.webhookNow = func() time.Time { return time.Unix(nowSec.Load(), 0).UTC() }

		const (
			pluginID = "org.example.undesc"
			hookPath = "in"
			secret   = "undesc-secret"
		)
		targetURL := "https://identity.example.test/hooks/" + pluginID + "/" + hookPath
		decl := pluginhost.WebhookDecl{
			Path:      hookPath,
			Operation: "ch.in",
			Signature: &pluginhost.WebhookSignature{
				Scheme:           pluginhost.SchemeHMACSHA256Timestamped,
				Header:           "X-Sig",
				Prefix:           "sha256=",
				SecretSetting:    "auth_token",
				TimestampHeader:  "X-Ts",
				DeliveryIDHeader: "X-Id",
				MaxSkewSeconds:   120,
			},
		}
		op := &countingWebhookOp{
			name: pluginhost.ToolNameFor(pluginID, decl.Operation),
			out:  `{"arrival":{"id":"m1","from":"alice","body":"hi"}}`,
		}
		if err := a.toolReg.RegisterDynamic(op, pluginID); err != nil {
			t.Fatal(err)
		}

		descName := "pl_" + pluginID + "_describe"
		a.pluginMu.Lock()
		a.plugins = append(a.plugins, &pluginhost.ActivePlugin{
			ID:          pluginID,
			Tier:        packagefmt.TierT1,
			PublisherID: "webhook.test",
			Webhooks:    []pluginhost.WebhookDecl{decl},
			Channel:     &pluginhost.Channel{PluginID: pluginID, Describe: descName, Send: "pl_s", Receive: "pl_r"},
		})
		a.pluginMu.Unlock()
		grantSecret(t, a, pluginID, "auth_token", "u1", "AII_TEST_BROKER09_UNDESC", secret)

		send := func(ts int64, deliveryID string) *httptest.ResponseRecorder {
			body := `{"msg":"hello"}`
			ct := "application/json"
			sig := signTimestampedV1(secret, targetURL, "id", deliveryID, ts, ct, body)
			r := httptest.NewRequest(http.MethodPost, targetURL, strings.NewReader(body))
			r.Header.Set("X-Sig", sig)
			r.Header.Set("X-Ts", strconv.FormatInt(ts, 10))
			r.Header.Set("X-Id", deliveryID)
			r.Header.Set("Content-Type", ct)
			rec := httptest.NewRecorder()
			a.handleWebhook(rec, r, pluginID, hookPath)
			return rec
		}

		if rec := send(nowSec.Load(), "logical-42"); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("undescribed adapter status=%d, want 503", rec.Code)
		}
		if op.calls.Load() != 0 {
			t.Fatalf("undescribed adapter invoked plugin %d times, want 0", op.calls.Load())
		}

		if err := a.toolReg.RegisterHostOp(&fakeOp{name: descName, out: `{"channel":"chat"}`}, pluginID); err != nil {
			t.Fatal(err)
		}
		a.routesFor(t.Context(), true)
		nowSec.Add(15)
		if rec := send(nowSec.Load(), "logical-42"); rec.Code != http.StatusOK {
			t.Fatalf("retry after channel became ready: status=%d body=%s, want 200", rec.Code, rec.Body.String())
		}
		if op.calls.Load() != 1 {
			t.Fatalf("plugin calls after ready retry = %d, want 1", op.calls.Load())
		}

		if rec := send(nowSec.Load()+5, "logical-42"); rec.Code != http.StatusConflict || op.calls.Load() != 1 {
			t.Fatalf("post-admission retry: status=%d calls=%d, want 409 and 1", rec.Code, op.calls.Load())
		}
	})

	t.Run("body_form_dedups_identical_submission_and_admits_resigned_new_timestamp", func(t *testing.T) {
		a := liveApp(t)
		a.dashboard = dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{})
		a.dashboard.SetOrigin("https://identity.example.test")
		var nowSec atomic.Int64
		nowSec.Store(1_700_200_000)
		a.webhookNow = func() time.Time { return time.Unix(nowSec.Load(), 0).UTC() }

		const (
			pluginID = "org.example.tsbody"
			hookPath = "push"
			secret   = "ts-body-secret"
		)
		targetURL := "https://identity.example.test/hooks/" + pluginID + "/" + hookPath
		decl := pluginhost.WebhookDecl{
			Path:      hookPath,
			Operation: "push.in",
			Signature: &pluginhost.WebhookSignature{
				Scheme:          pluginhost.SchemeHMACSHA256Timestamped,
				Header:          "X-Sig",
				Prefix:          "sha256=",
				SecretSetting:   "auth_token",
				TimestampHeader: "X-Ts",
				MaxSkewSeconds:  60,
			},
		}
		op := &countingWebhookOp{
			name: pluginhost.ToolNameFor(pluginID, decl.Operation),
			out:  `{}`,
		}
		if err := a.toolReg.RegisterDynamic(op, pluginID); err != nil {
			t.Fatal(err)
		}
		a.pluginMu.Lock()
		a.plugins = append(a.plugins, &pluginhost.ActivePlugin{ID: pluginID, Tier: packagefmt.TierT1, PublisherID: "webhook.test", Webhooks: []pluginhost.WebhookDecl{decl}})
		a.pluginMu.Unlock()
		grantSecret(t, a, pluginID, "auth_token", "tb1", "AII_TEST_BROKER09_TSBODY", secret)

		sendBody := func(ts int64, ct, body string) *httptest.ResponseRecorder {
			sig := signTimestampedV1(secret, targetURL, "body", "", ts, ct, body)
			r := httptest.NewRequest(http.MethodPost, targetURL, strings.NewReader(body))
			r.Header.Set("X-Sig", sig)
			r.Header.Set("X-Ts", strconv.FormatInt(ts, 10))
			if ct != "" {
				r.Header.Set("Content-Type", ct)
			}
			rec := httptest.NewRecorder()
			a.handleWebhook(rec, r, pluginID, hookPath)
			return rec
		}

		ts1 := nowSec.Load()
		if rec := sendBody(ts1, "application/json", `{"event":"ping"}`); rec.Code != http.StatusOK || op.calls.Load() != 1 {
			t.Fatalf("initial body-form delivery: status=%d calls=%d", rec.Code, op.calls.Load())
		}

		if rec := sendBody(ts1, "application/json", `{"event":"ping"}`); rec.Code != http.StatusConflict || op.calls.Load() != 1 {
			t.Fatalf("identical body-form replay: status=%d calls=%d, want 409 and 1", rec.Code, op.calls.Load())
		}

		ts2 := ts1 + 10
		nowSec.Store(ts2)
		if rec := sendBody(ts2, "application/json", `{"event":"ping"}`); rec.Code != http.StatusOK || op.calls.Load() != 2 {
			t.Fatalf("re-signed body-form submission with new timestamp: status=%d calls=%d, want 200 and 2", rec.Code, op.calls.Load())
		}

		ts3 := ts1 + 62
		nowSec.Store(ts3)
		if rec := sendBody(ts3, "application/json", `{"event":"advance"}`); rec.Code != http.StatusOK || op.calls.Load() != 3 {
			t.Fatalf("advance delivery: status=%d calls=%d", rec.Code, op.calls.Load())
		}
		dbPath := filepath.Join(filepath.Dir(a.cfg.SourcePath), "aii.db")
		if err := a.store.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.New(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.Close() })
		a.store = reopened
		nowSec.Store(ts1)
		if rec := sendBody(ts1, "application/json", `{"event":"ping"}`); rec.Code != http.StatusUnauthorized || op.calls.Load() != 3 {
			t.Fatalf("backward clock step after restart reopened pruned delivery: status=%d calls=%d, want 401 and 3", rec.Code, op.calls.Load())
		}

		a.dashboard = nil
		if rec := sendBody(ts3, "application/json", `{"event":"no-origin"}`); rec.Code != http.StatusUnauthorized || op.calls.Load() != 3 {
			t.Fatalf("missing advertised origin: status=%d calls=%d, want 401 and 3", rec.Code, op.calls.Load())
		}
	})
}
