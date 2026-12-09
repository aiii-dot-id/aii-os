package dashboard

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const AccessTokenMaxBytes = 4096

const legacyDashboardCookieName = "aii_token"

func (s *Server) hostAllowed(hostPort string) bool {
	s.hostsMu.RLock()
	defer s.hostsMu.RUnlock()
	if s.allowedHosts[hostPort] {
		return true
	}
	if s.anyHostPort == "" {
		return false
	}
	_, p, err := net.SplitHostPort(hostPort)
	return err == nil && p == s.anyHostPort
}

func (s *Server) SetWebhookHandler(fn func(w http.ResponseWriter, r *http.Request, pluginID, hookPath string)) {
	s.hostsMu.Lock()
	defer s.hostsMu.Unlock()
	s.webhook = fn
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	s.hostsMu.RLock()
	fn := s.webhook
	s.hostsMu.RUnlock()
	if fn == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	fn(w, r, r.PathValue("plugin"), r.PathValue("path"))
}

func (s *Server) AllowHost(hostPort string) {
	s.hostsMu.Lock()
	defer s.hostsMu.Unlock()
	if s.allowedHosts == nil {
		s.allowedHosts = map[string]bool{}
	}
	s.allowedHosts[hostPort] = true
}

func (s *Server) hostGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hostAllowed(r.Host) {
			if s.foreignHosts.own(s.refusalLines(), func(n uint64) {
				logsink.Warn("dashboard.refusal", "%d more request(s) with a foreign Host refused in the last minute", n)
			}) {
				logsink.Warn("dashboard.refusal", "refused request with foreign Host %q", peerSaid(r.Host, refusalPeerTextBytes))
			}
			refuseHost(w, r)
			return
		}
		if scrubTokenQuery(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

const (
	refusalHeader    = "Aii-Refusal"
	hostNotServed    = "host.not_served"
	hostRefusalWords = "AII OS doesn't answer at this address. To allow it, tick it in Settings → Access, under \"The route and addresses\"."
	hostRefusalStyle = `html{color-scheme:light dark}body{margin:0;background:var(--bg);color:var(--text);font-family:var(--font-page);font-size:var(--t-md);line-height:var(--t-md-lh)}main{box-sizing:border-box;max-width:calc(var(--measure) + 2 * var(--gutter));margin:0 auto;padding:var(--s-7) var(--gutter)}h1{margin:0 0 var(--s-3);font-family:var(--font-voice);font-size:var(--t-xl);line-height:var(--t-xl-lh);font-weight:600;color:var(--accent)}p{margin:0}`
)

var hostRefusalPage, hostRefusalPolicy = func() (string, string) {
	tokens, _ := staticFS.ReadFile("static/tokens/tokens.css")
	style := string(tokens) + hostRefusalStyle
	sum := sha256.Sum256([]byte(style))
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>AII OS</title><style>` + style + `</style></head><body><main><h1>AII OS</h1><p>` + hostRefusalWords + `</p></main></body></html>`,
		"default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; frame-ancestors 'none'"
}()

func refuseHost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(refusalHeader, hostNotServed)
	w.Header().Set("Cache-Control", "no-store")
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", hostRefusalPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusForbidden)
		if r.Method == http.MethodGet {
			io.WriteString(w, hostRefusalPage)
		}
		return
	}
	http.Error(w, hostRefusalWords, http.StatusForbidden)
}

func scrubTokenQuery(w http.ResponseWriter, r *http.Request) bool {

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	q := r.URL.Query()
	if _, present := q["token"]; !present {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	q.Del("token")

	loc := "/" + strings.TrimLeft(r.URL.EscapedPath(), "/")
	if enc := q.Encode(); enc != "" {
		loc += "?" + enc
	}
	http.Redirect(w, r, loc, http.StatusSeeOther)
	return true
}

func (s *Server) handleAccessToken(w http.ResponseWriter, r *http.Request) {
	if !s.accessRequired() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if missing := s.signInLacks(r, false); missing != signedInBoth {
			refuseSignIn(w, r, missing)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, AccessTokenMaxBytes+1))
	offered := strings.TrimSpace(string(body))

	p := s.auth.Load()
	status, refusal := http.StatusUnauthorized, "dashboard access token refused"
	if err == nil && len(body) <= AccessTokenMaxBytes && !tokenIsVerifier(offered, p.hash) {

		granted, ok, ended := s.redeemAccessCode(offered, r)
		if ok {
			if s.accessCodeSpent != nil {
				s.accessCodeSpent()
			}
			logsink.Info("dashboard.decision", "an access code signed a device in %s", cameFrom(r))
			s.signIn(w, r, granted)
			return
		}
		if ended != nil {

			status, refusal = http.StatusForbidden, ended.Error()
		}
	}
	if err != nil || len(body) > AccessTokenMaxBytes || !tokenIsVerifier(offered, p.hash) {
		s.credentialRefused(r)
		http.Error(w, refusal, status)
		return
	}
	s.signIn(w, r, p)
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request, p *accessPolicy) {
	s.setAccessCookieFor(w, r, p.hash)
	givePageKey(w, p)
	if s.overlayServesThePage() {
		w.Header().Set(overlayHeader, overlayReload)
	}
	w.WriteHeader(http.StatusNoContent)
}

const (
	overlayHeader = "Aii-Overlay"
	overlayReload = "reload"
)

func (s *Server) overlayServesThePage() bool {
	files, err := s.overlayReplacements()
	if err != nil || len(files) > 0 {
		return err == nil
	}
	added, err := s.overlayAdditions()
	return err == nil && len(added) > 0
}

func (s *Server) handleRotateAccessToken(w http.ResponseWriter, r *http.Request) {
	s.handleTokenAct(w, r, false)
}

func (s *Server) handleRequireAccessToken(w http.ResponseWriter, r *http.Request) {
	s.handleTokenAct(w, r, true)
}

func (s *Server) handleTokenAct(w http.ResponseWriter, r *http.Request, require bool) {
	done := "signed out"
	if require {
		done = "asked to sign in"
	}
	switch {
	case require && s.accessRequired():
		http.Error(w, "every device already has to sign in", http.StatusConflict)
		return
	case !require && !s.AccessTokenRequired():
		http.Error(w, "no device has to sign in yet. Turn on \"Ask every device to sign in\" in Settings → Access", http.StatusConflict)
		return
	case !require && !s.tokenAuthorized(r):
		http.Error(w, "this page isn't signed in. Sign in, then try again", http.StatusUnauthorized)
		return
	}

	if !sameSiteAs(r.Header.Get("Origin"), r.Host) {
		http.Error(w, "request came from another site", http.StatusForbidden)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		http.Error(w, "request came from another site", http.StatusForbidden)
		return
	}
	if !privateConnection(r) {
		http.Error(w, "Nothing changed: this connection isn't private. Do this on the AII OS computer, or over HTTPS.", http.StatusForbidden)
		return
	}
	var act func() error
	if h := s.currentHandler(); h != nil {
		act = h.RotateDashboardToken
		if require {
			act = h.RequireDashboardToken
		}
	}
	if act == nil {
		http.Error(w, "no device can be "+done+" from here", http.StatusNotFound)
		return
	}
	before := s.accessHash()
	err := act()

	if p := s.auth.Load(); p != nil && p.required && p.hash != before {
		s.setAccessCookieFor(w, r, p.hash)
		givePageKey(w, p)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

const DefaultStrangerBodySeconds, MinStrangerBodySeconds, MaxStrangerBodySeconds = 10, 1, 600

func (s *Server) strangerBodyTime() time.Duration {
	if s.strangerBodyWait > 0 {
		return s.strangerBodyWait
	}
	n := 0
	if h := s.currentHandler(); h != nil && h.StrangerBodySeconds != nil {
		n = h.StrangerBodySeconds()
	}
	return time.Duration(within(n, DefaultStrangerBodySeconds, MinStrangerBodySeconds, MaxStrangerBodySeconds)) * time.Second
}

const refusedLoginDelay = 400 * time.Millisecond

func (s *Server) credentialRefused(r *http.Request) {
	limit := 0
	if h := s.currentHandler(); h != nil && h.RefusedPauses != nil {
		limit = h.RefusedPauses()
	}
	limit = within(limit, DefaultRefusedPauses, MinRefusedPauses, MaxRefusedPauses)
	if s.refused.lines.own(s.refusalLines(), func(n uint64) {
		logsink.Warn("dashboard.refusal", "%d more access token(s) refused in the last minute, each answered and none written down one by one", n)
	}) {
		logsink.Warn("dashboard.refusal", "access token refused %s", cameFrom(r))
	}
	g := &s.refused
	g.mu.Lock()
	slow := g.pausing < limit
	if slow {
		g.pausing++
	}
	g.mu.Unlock()
	if !slow {
		return
	}
	pause := time.Sleep
	if s.refusedPause != nil {
		pause = s.refusedPause
	}
	pause(refusedLoginDelay)
	g.mu.Lock()
	g.pausing--
	g.mu.Unlock()
}

const (
	DefaultRefusedPauses, MinRefusedPauses, MaxRefusedPauses = 32, 1, 1024
	refusalMinute                                            = time.Minute
)

const (
	DefaultRefusalLinesPerMinute, MinRefusalLinesPerMinute, MaxRefusalLinesPerMinute = 120, 1, 600
	refusalPeerTextBytes                                                             = 300
)

func (s *Server) refusalLines() int {
	linesPerMinute := 0
	if h := s.currentHandler(); h != nil && h.RefusalLinesPerMinute != nil {
		linesPerMinute = h.RefusalLinesPerMinute()
	}
	return within(linesPerMinute, DefaultRefusalLinesPerMinute, MinRefusalLinesPerMinute, MaxRefusalLinesPerMinute)
}

func peerSaid(text string, most int) string {
	if len(text) <= most {
		return text
	}
	cut := most
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return fmt.Sprintf("%s… (%d bytes more)", text[:cut], len(text)-cut)
}

type refusalGate struct {
	mu      sync.Mutex
	pausing int
	lines   minuteLines
}

type minuteLines struct {
	mu       sync.Mutex
	counting bool
	said     int
	unsaid   uint64
}

func (m *minuteLines) own(most int, rest func(uncounted uint64)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.counting {
		m.counting = true
		time.AfterFunc(refusalMinute, func() {
			m.mu.Lock()
			n := m.unsaid
			m.counting, m.said, m.unsaid = false, 0, 0
			m.mu.Unlock()
			if n > 0 {
				rest(n)
			}
		})
	}
	if m.said < most {
		m.said++
		return true
	}
	m.unsaid++
	return false
}

const (
	DefaultUnsignedRequestsPerSecond, MinUnsignedRequestsPerSecond, MaxUnsignedRequestsPerSecond = 20, 1, 1000
	DefaultUnsignedRequestBurst, MinUnsignedRequestBurst, MaxUnsignedRequestBurst                = 100, 1, 10000
)

type unsignedGate struct {
	mu     sync.Mutex
	tokens float64
	at     time.Time
	lines  minuteLines
}

func (g *unsignedGate) take(now time.Time, perSecond, burst int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.at.IsZero() {
		g.tokens = float64(burst)
	} else if since := now.Sub(g.at); since > 0 {
		g.tokens += since.Seconds() * float64(perSecond)
	}
	g.tokens = min(g.tokens, float64(burst))
	g.at = now
	if g.tokens < 1 {
		return false
	}
	g.tokens--
	return true
}

func (s *Server) unsignedRate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(carriedKey{}) == nil || tokenAuthorizedUnder(s.auth.Load(), r) {
			next.ServeHTTP(w, r)
			return
		}
		perSecond, burst := 0, 0
		if h := s.currentHandler(); h != nil && h.UnsignedRequests != nil {
			perSecond, burst = h.UnsignedRequests()
		}
		perSecond = within(perSecond, DefaultUnsignedRequestsPerSecond, MinUnsignedRequestsPerSecond, MaxUnsignedRequestsPerSecond)
		burst = within(burst, DefaultUnsignedRequestBurst, MinUnsignedRequestBurst, MaxUnsignedRequestBurst)
		if s.unsigned.take(time.Now(), perSecond, burst) {
			next.ServeHTTP(w, r)
			return
		}

		s.unsigned.lines.own(0, func(n uint64) {
			logsink.Warn("dashboard.refusal", "%d unsigned request(s) through the relay were answered 429 in the last minute: more arrived than dashboard.unsigned_requests_per_second (%d, in bursts of %d) allows", n, perSecond, burst)
		})
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	})
}

func (s *Server) guessed(r *http.Request) bool {
	if s.accessHash() == "" {
		return false
	}
	guess := false
	for _, name := range [...]string{dashboardCookieName(r), plainCookieName(r), legacyDashboardCookieName} {
		c, err := r.Cookie(name)
		if err != nil {
			continue
		}
		if s.validAccessToken(c.Value) {
			return false
		}
		guess = true
	}
	return guess
}

func clientHost(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func clearLegacyCookie(w http.ResponseWriter, r *http.Request) {
	names := []string{legacyDashboardCookieName}
	if r.TLS != nil {
		names = append(names, plainCookieName(r))
	}
	for _, name := range names {
		if _, err := r.Cookie(name); err != nil {
			continue
		}
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   r.TLS != nil,
			MaxAge:   -1,
			Expires:  time.Unix(1, 0),
		})
	}
}

func (s *Server) setAccessCookieFor(w http.ResponseWriter, r *http.Request, hash string) {
	clearLegacyCookie(w, r)
	http.SetCookie(w, &http.Cookie{
		Name:     dashboardCookieName(r),
		Value:    hash,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,

		Secure: r.TLS != nil,
		MaxAge: 365 * 24 * 60 * 60,
	})
}

func dashboardCookieName(r *http.Request) string {
	if r.TLS != nil {
		return hostCookiePrefix + plainCookieName(r)
	}
	return plainCookieName(r)
}

const hostCookiePrefix = "__Host-"

func plainCookieName(r *http.Request) string {
	_, port, err := net.SplitHostPort(r.Host)
	if err != nil || port == "" {
		if r.TLS != nil {
			port = "443"
		} else {
			port = "80"
		}
	}
	return "aii_token_" + port
}

func (s *Server) validAccessToken(offered string) bool {
	return tokenIsVerifier(offered, s.accessHash())
}

func (s *Server) wsAuthorized(r *http.Request) bool {
	return s.wsAuthorizedUnder(s.auth.Load(), r)
}

func (s *Server) wsAuthorizedUnder(p *accessPolicy, r *http.Request) bool {
	return s.wsOriginAllowed(r) && tokenAuthorizedUnder(p, r)
}

func (s *Server) wsOriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == requestScheme(r) && s.hostAllowed(u.Host) && sameSiteAs(origin, r.Host)
}

type sessionLack string

const (
	lackOrigin      sessionLack = "it carried no Origin"
	lackOwnOrigin   sessionLack = "its Origin is not a page this dashboard served"
	lackToken       sessionLack = "no access token is in force, so no sign-in is good"
	lackCookie      sessionLack = "it carried no sign-in cookie for this address"
	lackCurrentForm sessionLack = "its sign-in cookie is in the form an earlier release wrote, which signs nothing in now: the device signs in again"
)

func (s *Server) sessionLacks(p *accessPolicy, r *http.Request) sessionLack {
	switch {
	case r.Header.Get("Origin") == "":
		return lackOrigin
	case !s.wsOriginAllowed(r):
		return lackOwnOrigin
	case p == nil || p.hash == "":
		return lackToken
	}
	for _, name := range [...]string{dashboardCookieName(r), plainCookieName(r), legacyDashboardCookieName} {
		if _, err := r.Cookie(name); err == nil {
			return lackCurrentForm
		}
	}
	return lackCookie
}

func (s *Server) tokenAuthorized(r *http.Request) bool {
	if tokenAuthorizedUnder(s.auth.Load(), r) {
		return true
	}
	if s.guessed(r) {
		s.credentialRefused(r)
	}
	return false
}

func tokenAuthorizedUnder(p *accessPolicy, r *http.Request) bool {
	required, hash := false, ""
	if p != nil {
		required, hash = p.required, p.hash
	}
	if !required {
		return true
	}
	if hash == "" {
		return false
	}
	c, cerr := r.Cookie(dashboardCookieName(r))
	if cerr != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(hash)) == 1
}

const ShortAccessToken = 16

type accessPolicy struct {
	required bool
	hash     string
	length   int

	secret []byte
}

func (s *Server) accessPolicy() (required bool, hash string) {
	p := s.auth.Load()
	if p == nil {
		return false, ""
	}
	return p.required, p.hash
}

func (s *Server) accessRequired() bool { required, _ := s.accessPolicy(); return required }
func (s *Server) accessHash() string   { _, hash := s.accessPolicy(); return hash }

func (s *Server) SetAccessToken(required bool, token string) {
	p := &accessPolicy{required: required, length: len(token), secret: pageSecret(token)}
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		p.hash = hex.EncodeToString(sum[:])
	}

	if old := s.auth.Swap(p); cutsOff(old, p) {
		if n := s.closeAdmitted(); n > 0 {
			logsink.Info("dashboard.decision", "access policy changed — %d open session(s) closed; each signs in again", n)
		}
	}
}

func cutsOff(before, after *accessPolicy) bool {
	if before == nil {
		before = &accessPolicy{}
	}
	if after == nil {
		after = &accessPolicy{}
	}
	return after.required && (!before.required || before.hash != after.hash)
}

func (s *Server) closeAdmitted() int {
	conns := s.conns(nil)
	for _, c := range conns {
		c.CloseNow()
	}
	return len(conns)
}

func (s *Server) AccessTokenRequired() bool {
	required, hash := s.accessPolicy()
	return required && hash != ""
}

func (s *Server) AccessTokenLength() int {
	if p := s.auth.Load(); p != nil {
		return p.length
	}
	return 0
}

func (s *Server) AccessTokenShort() bool {
	return s.AccessTokenRequired() && s.AccessTokenLength() < ShortAccessToken
}

func (s *Server) HostAllowedForTest(hostPort string) bool { return s.hostAllowed(hostPort) }
