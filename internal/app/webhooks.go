package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const webhookTimeout = 30 * time.Second

const webhookUnauthenticatedBody = "unauthorized"

const (
	webhookRefusalWindow  = 60 * time.Second
	maxWebhookRefusalKeys = 128
)

type webhookRefusalEntry struct {
	firstAt     time.Time
	firstReason string
	suppressed  int
}

type webhookRefusalCoalescer struct {
	mu      sync.Mutex
	window  time.Duration
	now     func() time.Time
	entries map[string]*webhookRefusalEntry
}

func (c *webhookRefusalCoalescer) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *webhookRefusalCoalescer) coalesceWindow() time.Duration {
	if c.window > 0 {
		return c.window
	}
	return webhookRefusalWindow
}

func (c *webhookRefusalCoalescer) record(key, reason string) (emit bool, summary string) {
	now := c.currentTime()
	win := c.coalesceWindow()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*webhookRefusalEntry)
	}
	if e, ok := c.entries[key]; ok {
		if now.Sub(e.firstAt) < win {
			e.suppressed++
			return false, ""
		}
		if e.suppressed > 0 {
			summary = fmt.Sprintf("%s: %d repeated refusal(s) suppressed since %s (first reason: %s)",
				key, e.suppressed, e.firstAt.UTC().Format(time.RFC3339), e.firstReason)
		}
		e.firstAt = now
		e.firstReason = reason
		e.suppressed = 0
		return true, summary
	}
	if len(c.entries) >= maxWebhookRefusalKeys {

		var (
			oldestKey         string
			oldestAt          time.Time
			expiredKeys       int
			expiredSuppressed int
		)
		for k, e := range c.entries {
			if now.Sub(e.firstAt) >= win {
				if e.suppressed > 0 {
					expiredKeys++
					expiredSuppressed += e.suppressed
				}
				delete(c.entries, k)
				continue
			}
			if oldestKey == "" || e.firstAt.Before(oldestAt) || (e.firstAt.Equal(oldestAt) && k < oldestKey) {
				oldestKey, oldestAt = k, e.firstAt
			}
		}
		if expiredSuppressed > 0 {
			summary = fmt.Sprintf("evicted %d expired webhook refusal key(s) with %d suppressed refusal(s)",
				expiredKeys, expiredSuppressed)
		}
		if len(c.entries) >= maxWebhookRefusalKeys && oldestKey != "" {
			if evicted := c.entries[oldestKey]; evicted != nil && evicted.suppressed > 0 {
				capSummary := fmt.Sprintf("%s: %d repeated refusal(s) suppressed since %s before capacity eviction (first reason: %s)",
					oldestKey, evicted.suppressed, evicted.firstAt.UTC().Format(time.RFC3339), evicted.firstReason)
				if summary != "" {
					summary += "; " + capSummary
				} else {
					summary = capSummary
				}
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = &webhookRefusalEntry{
		firstAt:     now,
		firstReason: reason,
	}
	return true, summary
}

func (c *webhookRefusalCoalescer) flush(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return ""
	}
	e, ok := c.entries[key]
	if !ok {
		return ""
	}
	delete(c.entries, key)
	if e.suppressed <= 0 {
		return ""
	}
	return fmt.Sprintf("%s: %d repeated refusal(s) suppressed since %s (first reason: %s)",
		key, e.suppressed, e.firstAt.UTC().Format(time.RFC3339), e.firstReason)
}

func (a *App) refuseUnauthenticatedWebhook(w http.ResponseWriter, pluginID, hookPath, reason string) {
	key := pluginID + "/" + hookPath
	emit, summary := a.webhookRefusals.record(key, reason)
	if summary != "" {
		logsink.Warn("webhook.refusal", "%s", summary)
	}
	if emit {
		logsink.Warn("webhook.refusal", "%s: %s — refused, the operation did not run", key, reason)
	}
	http.Error(w, webhookUnauthenticatedBody, http.StatusUnauthorized)
}

const maxWebhookArrivals = 50

type webhookResult struct {
	Arrival  *arrival  `json:"arrival"`
	Arrivals []arrival `json:"arrivals"`
	Response *struct {
		Status      int    `json:"status"`
		ContentType string `json:"content_type"`
		Body        string `json:"body"`
	} `json:"response"`
}

func (a *App) handleWebhook(w http.ResponseWriter, r *http.Request, pluginID, hookPath string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "webhooks are POST", http.StatusMethodNotAllowed)
		return
	}
	ap := a.activePlugin(pluginID)
	if ap == nil {
		http.NotFound(w, r)
		return
	}
	var decl *pluginhost.WebhookDecl
	for i := range ap.Webhooks {
		if ap.Webhooks[i].Path == hookPath {
			decl = &ap.Webhooks[i]
		}
	}
	if decl == nil {
		http.NotFound(w, r)
		return
	}
	limit := decl.MaxBodyBytes
	if limit <= 0 {
		limit = pluginhost.DefaultWebhookBytes
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	if len(body) > limit {
		http.Error(w, "body over the declared ceiling", http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webhookTimeout)
	defer cancel()

	var (
		needReplayClaim bool
		replayKey       string
		tsSec           int64
		wallNowSec      int64
	)
	switch decl.Signature.Scheme {
	case pluginhost.SchemeGoogleOIDC:
		if err := a.verifyGoogleOIDC(ctx, pluginID, hookPath, decl.Signature, r); err != nil {
			a.refuseUnauthenticatedWebhook(w, pluginID, hookPath, err.Error())
			return
		}
	case pluginhost.SchemeHMACSHA256Timestamped:
		secret, why := a.webhookSecret(pluginID, decl.Signature.SecretSetting)
		if secret == "" {
			logsink.Warn("webhook.refusal", "%s/%s: no secret to verify with (%s) — refused", pluginID, hookPath, why)
			http.Error(w, "unverifiable", http.StatusUnauthorized)
			return
		}
		targetURL := a.webhookURL(pluginID, hookPath)
		if targetURL == "" {
			logsink.Warn("webhook.refusal", "%s/%s: no advertised origin to verify timestamped webhook against — refused", pluginID, hookPath)
			http.Error(w, "unverifiable", http.StatusUnauthorized)
			return
		}
		wallNowSec = a.nowForWebhook().Unix()
		var reason string
		var ok bool
		replayKey, tsSec, reason, ok = verifyTimestampedWebhook(decl.Signature, secret, targetURL, r, body, wallNowSec)
		if !ok {
			logsink.Warn("webhook.refusal", "%s/%s: %s — refused, the operation did not run", pluginID, hookPath, reason)
			http.Error(w, reason, http.StatusUnauthorized)
			return
		}
		needReplayClaim = true
	default:
		secret, why := a.webhookSecret(pluginID, decl.Signature.SecretSetting)
		if secret == "" {
			a.refuseUnauthenticatedWebhook(w, pluginID, hookPath, fmt.Sprintf("no secret to verify with (%s)", why))
			return
		}
		if !verifyWebhook(decl.Signature, secret, r, body) {
			a.refuseUnauthenticatedWebhook(w, pluginID, hookPath, "signature FAILED")
			return
		}
	}
	if summary := a.webhookRefusals.flush(pluginID + "/" + hookPath); summary != "" {
		logsink.Warn("webhook.refusal", "%s", summary)
	}

	route, routed := a.webhookRoute(ctx, pluginID)
	if !routed {
		logsink.Warn("webhook.refusal", webhookUndescribedLog, pluginID, hookPath)
		http.Error(w, webhookUndescribedBody, http.StatusServiceUnavailable)
		return
	}

	if needReplayClaim {
		err := a.store.ClaimWebhookDelivery(pluginID, hookPath, replayKey, tsSec, wallNowSec, int64(decl.Signature.EffectiveMaxSkewSeconds()))
		if err != nil {
			switch {
			case errors.Is(err, store.ErrWebhookTimestampFuture), errors.Is(err, store.ErrWebhookTimestampStale):
				logsink.Warn("webhook.refusal", "%s/%s: %v — refused, the operation did not run", pluginID, hookPath, err)
				http.Error(w, "timestamp out of window", http.StatusUnauthorized)
			case errors.Is(err, store.ErrDuplicateWebhookDelivery):
				logsink.Warn("webhook.refusal", "%s/%s: duplicate delivery — refused with 409, the operation did not run", pluginID, hookPath)
				http.Error(w, "duplicate delivery", http.StatusConflict)
			default:

				logsink.Warn("webhook.refusal", "%s/%s: replay claim unavailable (%v) — answered 503, the operation did not run", pluginID, hookPath, err)
				http.Error(w, "webhook admission unavailable", http.StatusServiceUnavailable)
			}
			return
		}
	}

	excluded := map[string]bool{}
	if decl.Signature != nil {
		for _, h := range []string{decl.Signature.Header, decl.Signature.TimestampHeader, decl.Signature.DeliveryIDHeader} {
			if norm := strings.ToLower(strings.TrimSpace(h)); norm != "" {
				excluded[norm] = true
			}
		}
	}
	headers := map[string]any{}
	if !excluded["content-type"] {
		if v := r.Header.Get("Content-Type"); v != "" {
			headers["Content-Type"] = v
		}
	}
	query := ""
	if decl.Signature != nil && decl.Signature.Scheme == pluginhost.SchemeTwilio {
		query = r.URL.RawQuery
	}
	args := map[string]any{
		"method":  r.Method,
		"path":    hookPath,
		"query":   query,
		"headers": headers,
		"body":    string(body),
	}
	if route.Acknowledges {
		args["recorded"] = a.heldFor(pluginID)
	}
	res, err := a.toolReg.Execute(ctx, pluginhost.ToolNameFor(pluginID, decl.Operation), args)
	if err != nil || res.Error != "" {
		logsink.Warn("webhook.error", "%s/%s: the operation failed (%v %s) — the sender may retry", pluginID, hookPath, err, res.Error)
		http.Error(w, "the operation failed", http.StatusInternalServerError)
		return
	}
	out, terr := a.takeAnswer(route, pluginID, res.Output)
	if terr != nil {
		logsink.Warn("webhook.error", "%s/%s: %v — the sender may retry", pluginID, hookPath, terr)
		http.Error(w, "the operation's answer could not be taken", http.StatusInternalServerError)
		return
	}
	status, ctype, respBody := http.StatusOK, "text/plain; charset=utf-8", ""
	if out.Response != nil {
		if out.Response.Status >= 200 && out.Response.Status <= 599 {
			status = out.Response.Status
		}
		if out.Response.ContentType != "" {
			ctype = out.Response.ContentType
		}
		respBody = out.Response.Body
	}
	w.Header().Set("Content-Type", ctype)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, respBody)
}

func (a *App) takeAnswer(route channelRoute, pluginID, output string) (webhookResult, error) {
	var out webhookResult
	if strings.TrimSpace(output) != "" {
		if err := json.Unmarshal([]byte(output), &out); err != nil {
			return out, fmt.Errorf("the operation's result is not a webhook result: %w", err)
		}
	}
	list := out.Arrivals
	if out.Arrival != nil {
		list = append([]arrival{*out.Arrival}, list...)
	}
	if len(list) > maxWebhookArrivals {
		return out, fmt.Errorf("the operation answered %d arrivals; at most %d", len(list), maxWebhookArrivals)
	}
	_, held, err := a.carryArrivals(route, list)
	if route.Acknowledges && len(held) > 0 {

		a.noteHeld(pluginID, held)
	}
	return out, err
}

func (a *App) heldFor(pluginID string) []string {
	a.channels.mu.Lock()
	defer a.channels.mu.Unlock()
	return append([]string{}, a.channels.held[pluginID]...)
}

func (a *App) noteHeld(pluginID string, held []string) {
	a.channels.mu.Lock()
	defer a.channels.mu.Unlock()
	if a.channels.held == nil {
		a.channels.held = map[string][]string{}
	}
	a.channels.held[pluginID] = held
}

const (
	webhookUndescribedLog  = "%s/%s: the plugin is a channel adapter whose channel is not described yet — answered 503, the operation did not run; the sender may retry"
	webhookUndescribedBody = "the channel is not ready"
)

func (a *App) webhookRoute(ctx context.Context, pluginID string) (route channelRoute, routed bool) {
	for _, r := range a.channelRoutes(ctx) {
		if r.Plugin == pluginID {
			return r, true
		}
	}
	if ap := a.activePlugin(pluginID); ap != nil && ap.Channel != nil {
		a.wakeSweep()
		return channelRoute{}, false
	}
	return channelRoute{Channel: "hook:" + pluginID, Plugin: pluginID, Hook: true}, true
}

func (a *App) webhookSecret(pluginID, setting string) (string, string) {
	c := a.configSnapshot()
	handle, _ := c.Plugins.Settings[pluginID][setting].(string)
	if handle == "" {
		return "", fmt.Sprintf("setting %s names no credential handle", setting)
	}
	g, ok := a.effectiveGrant(c, a.activePlugin(pluginID))
	admitted := false
	if ok {
		for _, h := range g.CredentialHandles {
			if h == handle {
				admitted = true
			}
		}
	}
	if !admitted {
		return "", fmt.Sprintf("handle %s is not in the plugin's grant", handle)
	}
	prof, ok := c.Plugins.AuthProfiles[handle]
	if !ok {
		return "", fmt.Sprintf("handle %s names no auth profile", handle)
	}
	var secret string
	switch {
	case prof.SecretEnv != "":
		secret = os.Getenv(prof.SecretEnv)
	case prof.SecretFile != "":
		raw, err := os.ReadFile(prof.SecretFile)
		if err != nil {
			return "", "the secret file is unavailable"
		}
		secret = strings.TrimSpace(string(raw))
	}
	if secret == "" {
		return "", "the secret is unavailable"
	}
	return secret, ""
}

type oidcVerifier interface {
	Verify(ctx context.Context, token, audience, email string) error
}

func (a *App) verifyGoogleOIDC(ctx context.Context, pluginID, hookPath string, sig *pluginhost.WebhookSignature, r *http.Request) error {
	email, _ := a.configSnapshot().Plugins.Settings[pluginID][sig.EmailSetting].(string)
	if strings.TrimSpace(email) == "" {
		return fmt.Errorf("setting %s names no service account to verify the token against", sig.EmailSetting)
	}
	audience := a.webhookURL(pluginID, hookPath)
	if audience == "" {
		return fmt.Errorf("no advertised origin to verify the token's audience against")
	}
	if a.googleOIDC == nil {
		return fmt.Errorf("no verifier for Google's tokens")
	}
	token, ok := strings.CutPrefix(r.Header.Get(sig.Header), sig.Prefix)
	if !ok || token == "" {
		return fmt.Errorf("no bearer token")
	}
	return a.googleOIDC.Verify(ctx, token, audience, strings.TrimSpace(email))
}

func (a *App) webhookURL(pluginID, hookPath string) string {
	origin := a.advertisedOrigin()
	if origin == "" {
		return ""
	}
	return origin + "/hooks/" + pluginID + "/" + hookPath
}

func (a *App) nowForWebhook() time.Time {
	if a.webhookNow != nil {
		return a.webhookNow()
	}
	return time.Now()
}

func verifyTimestampedWebhook(sig *pluginhost.WebhookSignature, secret, targetURL string, r *http.Request, body []byte, wallNowSec int64) (replayKey string, tsSec int64, reason string, ok bool) {
	if sig == nil || targetURL == "" || strings.ContainsAny(targetURL, "\r\n\x00") {
		return "", 0, "unverifiable", false
	}
	sigVals := r.Header.Values(sig.Header)
	if len(sigVals) != 1 || sigVals[0] == "" {
		return "", 0, "signature failed", false
	}
	got := sigVals[0]
	if sig.Prefix != "" {
		if !strings.HasPrefix(got, sig.Prefix) {
			return "", 0, "signature failed", false
		}
		got = strings.TrimPrefix(got, sig.Prefix)
	}
	tsVals := r.Header.Values(sig.TimestampHeader)
	if len(tsVals) != 1 {
		return "", 0, "invalid timestamp", false
	}
	tsStr := strings.TrimSpace(tsVals[0])
	parsedTS, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || parsedTS <= 0 || strconv.FormatInt(parsedTS, 10) != tsStr {
		return "", 0, "invalid timestamp", false
	}
	formFlag := "body"
	deliveryID := ""
	if sig.DeliveryIDHeader != "" {
		formFlag = "id"
		idVals := r.Header.Values(sig.DeliveryIDHeader)
		if len(idVals) != 1 {
			return "", 0, "invalid delivery id", false
		}
		deliveryID = strings.TrimSpace(idVals[0])
		if deliveryID == "" || len(deliveryID) > 256 || strings.ContainsAny(deliveryID, "\r\n\x00") {
			return "", 0, "invalid delivery id", false
		}
	}
	ctVals := r.Header.Values("Content-Type")
	if len(ctVals) > 1 {
		return "", 0, "invalid content-type", false
	}
	contentType := ""
	if len(ctVals) == 1 {
		contentType = ctVals[0]
		if strings.ContainsAny(contentType, "\r\n\x00") {
			return "", 0, "invalid content-type", false
		}
	}

	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("v1\nPOST\n"))
	m.Write([]byte(targetURL))
	m.Write([]byte("\n"))
	m.Write([]byte(formFlag))
	m.Write([]byte("\n"))
	m.Write([]byte(deliveryID))
	m.Write([]byte("\n"))
	m.Write([]byte(tsStr))
	m.Write([]byte("\n"))
	m.Write([]byte(contentType))
	m.Write([]byte("\n"))
	m.Write(body)
	want := hex.EncodeToString(m.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(want)) != 1 {
		return "", 0, "signature failed", false
	}

	maxSkew := int64(sig.EffectiveMaxSkewSeconds())
	if parsedTS > wallNowSec+maxSkew || parsedTS < wallNowSec-maxSkew {
		return "", 0, "timestamp out of window", false
	}

	if formFlag == "id" {
		replayKey = "id:" + deliveryID
	} else {
		h := sha256.New()
		h.Write([]byte(contentType))
		h.Write([]byte("\n"))
		h.Write(body)
		replayKey = "body:" + tsStr + ":" + hex.EncodeToString(h.Sum(nil))
	}
	return replayKey, parsedTS, "", true
}

func verifyWebhook(sig *pluginhost.WebhookSignature, secret string, r *http.Request, body []byte) bool {
	got := r.Header.Get(sig.Header)
	if got == "" {
		return false
	}
	if sig.Prefix != "" {
		if !strings.HasPrefix(got, sig.Prefix) {
			return false
		}
		got = strings.TrimPrefix(got, sig.Prefix)
	}
	var want string
	switch sig.Scheme {
	case pluginhost.SchemeHMACSHA256Hex:
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		want = hex.EncodeToString(m.Sum(nil))
	case pluginhost.SchemeHMACSHA256Base64:
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		want = base64.StdEncoding.EncodeToString(m.Sum(nil))
	case pluginhost.SchemeTwilio:

		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") == "" {
			scheme = "http"
		}
		if fp := r.Header.Get("X-Forwarded-Proto"); fp != "" {
			scheme = fp
		}
		signed := scheme + "://" + r.Host + r.URL.RequestURI()
		if len(body) > 0 {
			ctVals := r.Header.Values("Content-Type")
			if len(ctVals) != 1 {
				return false
			}
			mediaType, _, err := mime.ParseMediaType(ctVals[0])
			if err != nil || mediaType != "application/x-www-form-urlencoded" {
				return false
			}
			form := parseForm(string(body))
			keys := make([]string, 0, len(form))
			for k := range form {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				for _, v := range form[k] {
					signed += k + v
				}
			}
		}
		m := hmac.New(sha1.New, []byte(secret))
		m.Write([]byte(signed))
		want = base64.StdEncoding.EncodeToString(m.Sum(nil))
	case pluginhost.SchemeToken:
		want = secret
	default:
		return false
	}
	if sig.Scheme == pluginhost.SchemeHMACSHA256Hex {
		got = strings.ToLower(got)
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func parseForm(body string) map[string][]string {
	out := map[string][]string{}
	for _, pair := range strings.Split(body, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		k, v = unescapeForm(k), unescapeForm(v)
		out[k] = append(out[k], v)
	}
	return out
}

func unescapeForm(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
				b.WriteByte(v[0])
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
