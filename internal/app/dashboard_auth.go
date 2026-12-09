package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/publicname"
)

const shortAccessToken = dashboard.ShortAccessToken

func (a *App) ensureDashboardToken() error {
	cfg := a.configSnapshot()
	changed := false
	minted := ""

	if !cfg.Dashboard.RequireToken && !dashboard.IsLoopback(cfg.Dashboard.Host) {
		logsink.Warn("dashboard.decision", "bind %q is not loopback and require_token was false — REQUIRING a token, because Host and Origin gates bind a browser and not a direct client", dashboardBindName(cfg.Dashboard.Host))
		cfg.Dashboard.RequireToken = true
		changed = true
	}

	required := cfg.Dashboard.RequireToken || a.embeddedAuthentication

	if cfg.Dashboard.LegacyAuthTokenSHA256 != "" {
		if cfg.Dashboard.AccessToken == "" && required {
			logsink.Warn("dashboard.decision", "the access token from the previous format is retired — it was printed on every boot — and a new one is minted; read it with `aii dashboard-token`")
		}
		cfg.Dashboard.LegacyAuthTokenSHA256 = ""
		changed = true
	}
	if cfg.Dashboard.AccessToken != "" && cfg.Dashboard.LegacyAuthTokenSHA256 != "" {
		cfg.Dashboard.LegacyAuthTokenSHA256 = ""
		changed = true
	}

	dormantInvalid := a.embeddedAuthentication && !cfg.Dashboard.RequireToken && validateDashboardAccessToken(cfg.Dashboard.AccessToken) != nil
	if required && (cfg.Dashboard.AccessToken == "" || dormantInvalid) {
		if cfg.Dashboard.AccessToken != "" {
			logsink.Warn("dashboard.decision", "inactive access token cannot be used by login — minting the mobile credential in config.json")
		}
		var err error
		if minted, err = mintDashboardToken(); err != nil {
			return err
		}
		cfg.Dashboard.AccessToken = minted
		changed = true
	}
	if required {

		if n := len(cfg.Dashboard.AccessToken); n < shortAccessToken {
			if mode, _ := publicname.RouteMode(cfg.Certificate); mode == publicname.RouteRelay {
				logsink.Warn("dashboard.refusal", "the access token in %s is %d characters long and a relay exposes this dashboard's sign-in to the internet; Sign out all devices (Settings → Phone and other devices) makes a new one, or clear dashboard.access_token to mint one at the next start", cfg.SourcePath, n)
			} else if !dashboard.IsLoopback(cfg.Dashboard.Host) {
				logsink.Warn("dashboard.refusal", "the access token in %s is %d bytes long on a network bind; clear dashboard.access_token to mint a strong one", cfg.SourcePath, n)
			}
		}
		if err := validateDashboardAccessToken(cfg.Dashboard.AccessToken); err != nil {
			return fmt.Errorf("dashboard access token in %s: %w; clear dashboard.access_token to mint a new one", cfg.SourcePath, err)
		}
	}
	if changed {
		if _, err := saveConfig(&cfg); err != nil {
			return fmt.Errorf("persist dashboard access token in %s: %w", cfg.SourcePath, err)
		}
		a.cfgMu.Lock()
		*a.cfg = cfg
		a.cfgMu.Unlock()
	}

	if cfg.Dashboard.AccessToken != "" || !cfg.Dashboard.RequireToken {
		path := dashboardTokenPath(cfg)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {

			logsink.Warn("dashboard.error", "the retired token file %s could not be removed (%v); it grants nothing and can be deleted by hand", path, err)
		}
	}
	if minted != "" {
		logsink.Info("dashboard.decision", "access token minted and stored in config.json")
	}
	return nil
}

func dashboardTokenPath(cfg Config) string {
	dir := filepath.Dir(cfg.Identity.KeyPath)
	if dir == "" || dir == "." {
		dir = filepath.Dir(cfg.SourcePath)
	}
	if dir == "" || dir == "." {
		return "dashboard-token"
	}
	return filepath.Join(dir, "dashboard-token")
}

func dashboardBindName(host string) string {
	if strings.TrimSpace(host) == "" {
		return "every interface"
	}
	return host
}

func validateDashboardOrigin(origin string) error {
	if origin == "" {
		return nil
	}
	refuse := func(why string) error {
		return fmt.Errorf("dashboard.origin must be an origin, scheme://host[:port] with the scheme http or https and nothing after it: the configured value %s", why)
	}
	if strings.TrimSpace(origin) != origin {
		return refuse("has space around it")
	}
	if !strings.HasPrefix(origin, "http://") && !strings.HasPrefix(origin, "https://") {
		return refuse("does not begin http:// or https://")
	}
	u, err := url.Parse(origin)
	if err != nil {
		return refuse("does not parse as a URL")
	}
	switch {
	case u.User != nil:
		return refuse("carries a user name")
	case u.Hostname() == "":
		return refuse("names no host")
	case u.RawQuery != "" || u.ForceQuery:
		return refuse("has a query")
	case u.Fragment != "" || strings.Contains(origin, "#"):
		return refuse("has a fragment")
	case u.Path != "" && u.Path != "/":
		return refuse("has a path")
	}
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return refuse("has a port that is not a plain number from 1 to 65535")
		}
	}
	return nil
}

func (a *App) newDashboard(handler *dashboard.WSHandler) (*dashboard.Server, error) {
	if err := a.ensureDashboardToken(); err != nil {
		return nil, err
	}
	c := a.configSnapshot().Dashboard
	d := dashboard.New(c.Host, c.Port, handler)
	d.SetOrigin(c.Origin)
	d.SetAccessToken(a.embeddedAuthentication || c.RequireToken, c.AccessToken)
	d.SetCarriedIdleSeconds(c.CarriedIdleSeconds)
	retrySec := c.BindRetrySeconds
	if retrySec <= 0 {
		retrySec = dashboard.DefaultBindRetrySeconds
	} else if retrySec < dashboard.MinBindRetrySeconds {
		retrySec = dashboard.MinBindRetrySeconds
	} else if retrySec > dashboard.MaxBindRetrySeconds {
		retrySec = dashboard.MaxBindRetrySeconds
	}
	d.SetBindRetryInterval(time.Duration(retrySec) * time.Second)

	a.dash.mu.Lock()
	a.dash.servingUnkept = ""
	a.dash.mu.Unlock()
	if src := a.configSnapshot().SourcePath; src != "" {
		key, err := install.WriteServingKey(identityHomeFromConfig(src))
		if err != nil {
			if _, held := a.SafeMode(); !held {
				return nil, err
			}
			unkept, logged := servingUnkeptWords(identityHomeFromConfig(src), err)
			logsink.Warn("dashboard.error", "%s", logged)
			a.dash.mu.Lock()
			a.dash.servingUnkept = unkept
			a.dash.mu.Unlock()
			key = make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				return nil, err
			}
		}
		d.SetServingKey(key)
	}
	a.setDashboardToken("")
	if d.AccessTokenRequired() {
		a.setDashboardToken(c.AccessToken)
	}
	return d, nil
}

func (a *App) dashboardToken() string {
	a.dash.mu.Lock()
	defer a.dash.mu.Unlock()
	return a.dash.dashboardAccessToken
}

func (a *App) StartAuthenticatedEmbedded() error {
	a.embeddedAuthentication = true
	return a.StartEmbedded()
}

var ErrDashboardOrigin = errors.New("dashboard credential requires the current local dashboard origin")

func (a *App) DashboardAccessTokenForOrigin(origin string) (string, error) {
	want, err := url.Parse(a.DashboardURL())
	if err != nil || want.Host == "" {
		return "", ErrDashboardOrigin
	}
	got, err := url.Parse(origin)
	if err != nil || got.User != nil || got.RawQuery != "" || got.Fragment != "" || (got.Path != "" && got.Path != "/") {
		return "", ErrDashboardOrigin
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	if got.Scheme != want.Scheme || got.Hostname() != want.Hostname() || port(got) != port(want) {
		return "", ErrDashboardOrigin
	}
	return a.dashboardToken(), nil
}

func (a *App) setDashboardToken(token string) {
	a.dash.mu.Lock()
	a.dash.dashboardAccessToken = token
	a.dash.mu.Unlock()
}

type dashboardTokenRefusal struct{ Requirement string }

func (r *dashboardTokenRefusal) Error() string {
	return "dashboard authentication unchanged: " + r.Requirement + "; keeping the running token and connection"
}

func (a *App) rearmDashboardToken(d DashboardConfig) error {
	if a.dashboard == nil {
		return nil
	}

	bind := a.dashboard.BindHost()
	required := a.embeddedAuthentication || d.RequireToken || !dashboard.IsLoopback(bind)
	if !required {

		if !a.pn.WithoutRelay(func() { a.dashboard.SetAccessToken(false, d.AccessToken) }) {
			return &dashboardTokenRefusal{Requirement: "an access token is required while a relay can carry connections"}
		}
		a.setDashboardToken("")
		logsink.Warn("dashboard.decision", "access token no longer required on %s", dashboardBindName(bind))
		return nil
	}
	return a.installDashboardToken(d.AccessToken)
}

func (a *App) installDashboardToken(token string) error {
	if err := validateDashboardAccessToken(token); err != nil {
		return &dashboardTokenRefusal{Requirement: err.Error()}
	}
	a.dashboard.SetAccessToken(true, token)
	a.setDashboardToken(token)
	logsink.Info("dashboard.decision", "a new access token is in force — every browser signs in with it (aii dashboard-token)")
	return nil
}

var (
	errNoTokenToRotate      = errors.New("no device has to sign in yet. Turn on \"Ask every device to sign in\" in Settings → Access")
	errTokenAlreadyRequired = errors.New("every device already has to sign in")
	errDashboardNotServing  = errors.New("the dashboard is not serving, so there is no running server to put a token in force on")
)

func (a *App) rotateDashboardAccess() error  { return a.newDashboardToken(false, saveConfig) }
func (a *App) requireDashboardAccess() error { return a.newDashboardToken(true, saveConfig) }

func (a *App) newDashboardToken(require bool, persist func(*Config) (bool, error)) error {
	token, err := mintDashboardToken()
	if err != nil {
		return err
	}
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.dashboard == nil {
		return errDashboardNotServing
	}
	switch asked := a.dashboard.AccessTokenRequired(); {
	case require && asked:
		return errTokenAlreadyRequired
	case !require && !asked:
		return errNoTokenToRotate
	}
	candidate := *a.cfg
	candidate.Dashboard.AccessToken = token
	act := "rotated"
	if require {
		candidate.Dashboard.RequireToken = true
		act = "asked for"
	}
	published, persistErr := persist(&candidate)
	if persistErr != nil && !published {
		return fmt.Errorf("the access token was not %s: %w", act, persistErr)
	}
	*a.cfg = candidate
	a.reloads.ownSave()
	if err := a.installDashboardToken(token); err != nil {
		return err
	}
	if persistErr != nil {
		return fmt.Errorf("the access token was %s and is in force, but the directory durability of config.json is unconfirmed: %w", act, persistErr)
	}
	return nil
}

var (
	errDashboardTokenEmpty      = errors.New("a nonempty access token is required by the running listener")
	errDashboardTokenWhitespace = errors.New("access token has leading or trailing whitespace")
	errDashboardTokenSize       = fmt.Errorf("access token exceeds %d bytes", dashboard.AccessTokenMaxBytes)
)

func validateDashboardAccessToken(token string) error {
	switch {
	case strings.TrimSpace(token) == "":
		return errDashboardTokenEmpty
	case len(token) > dashboard.AccessTokenMaxBytes:
		return errDashboardTokenSize
	case strings.TrimSpace(token) != token:
		return errDashboardTokenWhitespace
	default:
		return nil
	}
}

func mintDashboardToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("dashboard access token mint: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func RotateDashboardToken(path string) (string, error) {
	cfg, err := ReadConfig(path)
	if err != nil {
		return "", err
	}
	token, err := mintDashboardToken()
	if err != nil {
		return "", err
	}
	cfg.Dashboard.AccessToken = token
	cfg.Dashboard.RequireToken = true
	if _, err := saveConfig(cfg); err != nil {
		return "", err
	}
	return token, nil
}

func (a *App) wireDashboardAccessHooks(h *dashboard.WSHandler) {
	h.RotateDashboardToken = a.rotateDashboardAccess
	h.RequireDashboardToken = a.requireDashboardAccess
	h.AccessCodeSeconds = func() int { return a.configSnapshot().Dashboard.AccessCodeSeconds }
	h.RefusedPauses = func() int { return a.configSnapshot().Dashboard.RefusedPauses }
	h.StrangerBodySeconds = func() int { return a.configSnapshot().Dashboard.StrangerBodySeconds }
	h.UnsignedRequests = func() (int, int) {
		d := a.configSnapshot().Dashboard
		return d.UnsignedRequestsPerSecond, d.UnsignedRequestBurst
	}
	h.PageTickets = func() (int, int) {
		d := a.configSnapshot().Dashboard
		return d.PageTicketSeconds, d.PageTickets
	}
	h.RefusalLinesPerMinute = func() int { return a.configSnapshot().Dashboard.RefusalLinesPerMinute }
	h.Channels = func() dashboard.ChannelSettings { return a.configSnapshot().Dashboard.channelSettings() }
	h.ApproveOverlayScript = a.approveOverlayScript
}

func (a *App) approveOverlayScript(approved dashboard.ApprovedScript) error {
	if !validScriptDigest(approved.SHA256) || approved.Path == "" {
		return errors.New("an approval names a script by its path and the SHA-256 of its bytes")
	}
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	candidate := *a.cfg
	list := make([]dashboard.ApprovedScript, 0, len(candidate.Dashboard.ApprovedScripts)+1)
	for _, old := range candidate.Dashboard.ApprovedScripts {
		if old.Path != approved.Path {
			list = append(list, old)
		}
	}
	candidate.Dashboard.ApprovedScripts = append(list, approved)
	published, persistErr := saveConfig(&candidate)
	if persistErr != nil && !published {
		return fmt.Errorf("the script was not approved: %w", persistErr)
	}
	*a.cfg = candidate
	if a.dashboard != nil {
		a.dashboard.SetApprovedScripts(candidate.Dashboard.ApprovedScripts)
	}
	logsink.Info("dashboard.decision", "the operator approved the identity's script %s (sha256 %s)", approved.Path, approved.SHA256[:12])
	if persistErr != nil {
		return fmt.Errorf("the script is approved and runs, but the directory durability of config.json is unconfirmed: %w", persistErr)
	}
	return nil
}

func validScriptDigest(d string) bool {
	if len(d) != 64 {
		return false
	}
	_, err := hex.DecodeString(d)
	return err == nil && strings.ToLower(d) == d
}

const (
	unkeptOldKeySentence = "The dashboard could not remove the key an earlier version of aii left at %s, so it did not save its own key. Until it does, aii init, aii register and the launcher cannot confirm that this page is this identity's, and say that an aii from before the update may still be running: it is this start that answers, without its key. The reason is in the identity's log. Starting the identity again removes the old key and saves the new one, once that reason is gone."
	unkeptSentence       = "The dashboard could not save its key in this identity's folder. Until it does, aii init, aii register and the launcher cannot confirm that this page is this identity's, and say that another program holds the port: it is this start that answers, without its key. The reason is in the identity's log. Starting the identity again saves the key, once that reason is gone."
)

func servingUnkeptWords(slot string, cause error) (page, logged string) {
	old := filepath.Join(slot, install.ServingKeyName)
	page = unkeptSentence
	if _, err := os.Lstat(old); err == nil {
		page = fmt.Sprintf(unkeptOldKeySentence, old)
	}
	first, rest, _ := strings.Cut(page, ". ")
	return page, fmt.Sprintf("%s: %v. %s", first, cause, rest)
}
