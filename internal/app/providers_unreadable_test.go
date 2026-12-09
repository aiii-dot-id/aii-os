package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/coder/websocket"
)

type wireProvidersEnvelope struct {
	Type               string                         `json:"type"`
	RequestID          string                         `json:"request_id"`
	Providers          []dashboard.ProviderInfo       `json:"providers"`
	BrokenProviders    []dashboard.BrokenProviderInfo `json:"broken_providers"`
	ProvidersError     string                         `json:"providers_error"`
	ProvidersUnchecked bool                           `json:"providers_unchecked"`
	LocalModels        *dashboard.LocalModelState     `json:"local_models"`
	Config             *wireConfigEnvelope            `json:"config"`
	Raw                []byte                         `json:"-"`
}

type wireConfigEnvelope struct {
	LLM struct {
		Error string `json:"error"`
	} `json:"llm"`
	Plugins struct {
		Providers      []dashboard.ProviderView `json:"providers"`
		ProvidersError string                   `json:"providers_error"`
		AuthProfiles   []struct {
			Name     string `json:"name"`
			Provider string `json:"provider"`
			Error    string `json:"error"`
		} `json:"auth_profiles"`
	} `json:"plugins"`
}

type wsFrameReader struct {
	conn *websocket.Conn
	ch   chan wireProvidersEnvelope
	errC chan error
}

func startWSFrameReader(t *testing.T, conn *websocket.Conn) *wsFrameReader {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := &wsFrameReader{
		conn: conn,
		ch:   make(chan wireProvidersEnvelope, 32),
		errC: make(chan error, 1),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				select {
				case r.errC <- err:
				default:
				}
				return
			}
			var env wireProvidersEnvelope
			if err := json.Unmarshal(raw, &env); err != nil {
				select {
				case r.errC <- err:
				default:
				}
				return
			}
			env.Raw = append([]byte(nil), raw...)
			select {
			case r.ch <- env:
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = conn.CloseNow()
		<-done
	})
	return r
}

func newProvidersUnreadableRig(t *testing.T, providersJSON string) (*App, *dashboard.Server, *wsFrameReader, *llm.Client, string, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.KeyPath = filepath.Join(dir, "identity.key")
	cfg.Tools.CWD = dir
	cfg.Dashboard.Host, cfg.Dashboard.Port, cfg.Dashboard.TLS = "127.0.0.1", 0, false
	cfg.LLM.Provider = "Primary"
	cfg.LLM.Model = "m1"
	cfg.Plugins.AuthProfiles = map[string]broker.AuthProfile{
		"gh": {
			Scheme:   broker.SchemeOAuth2,
			Provider: "github",
			ClientID: "cid-1",
			Scopes:   []string{"read:user"},
		},
	}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	provPath := providerFilePath(cfg.SourcePath)
	body := strings.ReplaceAll(providersJSON, "__URL__", srv.URL)
	if err := os.WriteFile(provPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New(cfg)
	a.rings = ring.NewManager()
	liveClient := llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "m1", APIKey: "k-live"})
	a.llmSwap = newSwappableLLM(liveClient)
	a.live.Store(true)

	d, err := a.newDashboard(&dashboard.WSHandler{
		GetConfig:    a.configState,
		GetProviders: a.providerDirectory,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.dashboard = d
	if _, err := d.Start(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })

	page := dialWSS(t, d.LocalURL())
	waitPageOpen(t, d)
	return a, d, startWSFrameReader(t, page), liveClient, provPath, srv.URL
}

func queryWireFrame(t *testing.T, r *wsFrameReader, queryName, wantType string) wireProvidersEnvelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := json.Marshal(dashboard.ClientMessage{Type: "query", RequestID: "q-" + queryName, Query: queryName})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.conn.Write(ctx, websocket.MessageText, req); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case env := <-r.ch:
			if env.Type == wantType {
				return env
			}
		case err := <-r.errC:
			t.Fatalf("websocket closed while waiting for %s reply: %v", wantType, err)
		case <-timer.C:
			t.Fatalf("timed out waiting for %s reply", wantType)
		}
	}
}

func readBroadcastPair(t *testing.T, r *wsFrameReader) (cfgEnv, provEnv wireProvidersEnvelope) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	var gotCfg, gotProv bool
	for !(gotCfg && gotProv) {
		select {
		case env := <-r.ch:
			if env.RequestID != "" {
				continue
			}
			switch env.Type {
			case "config":
				cfgEnv, gotCfg = env, true
			case "providers":
				provEnv, gotProv = env, true
			}
		case err := <-r.errC:
			t.Fatalf("websocket closed while waiting for config+providers broadcasts (gotCfg=%v gotProv=%v): %v", gotCfg, gotProv, err)
		case <-timer.C:
			t.Fatalf("timed out waiting for config+providers broadcasts (gotCfg=%v gotProv=%v)", gotCfg, gotProv)
		}
	}
	return cfgEnv, provEnv
}

func assertNoBroadcast(t *testing.T, r *wsFrameReader) {
	t.Helper()
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	select {
	case env := <-r.ch:
		t.Fatalf("unexpected broadcast over unchanged bad providers.json: %+v", env)
	case err := <-r.errC:
		t.Fatalf("websocket closed during quiet-period assertion: %v", err)
	case <-timer.C:
	}
}

func TestProvidersDirectoryOAuthViewsAndReloadDistinguishEmptyUnreadableAndBroken(t *testing.T) {
	const validSingle = `{"providers":[{"name":"Primary","api_type":"openai","url":"__URL__","api_key":"k-live","default":true,"models":["m1"],"default_model":"m1"}]}`

	t.Run("valid empty directory reports no load error and keeps shipped OAuth templates", func(t *testing.T) {
		_, _, page, _, _, _ := newProvidersUnreadableRig(t, `{"providers":[]}`)

		prov := queryWireFrame(t, page, "providers", "providers")
		if prov.ProvidersError != "" {
			t.Fatalf("valid empty directory reported providers_error=%q, want empty", prov.ProvidersError)
		}
		if len(prov.Providers) != 0 || len(prov.BrokenProviders) != 0 {
			t.Fatalf("valid empty directory returned providers=%d broken=%d, want 0/0", len(prov.Providers), len(prov.BrokenProviders))
		}

		cfg := queryWireFrame(t, page, "config", "config")
		if cfg.Config == nil {
			t.Fatal("config reply missing config payload")
		}
		if cfg.Config.Plugins.ProvidersError != "" {
			t.Fatalf("valid empty directory reported plugins.providers_error=%q, want empty", cfg.Config.Plugins.ProvidersError)
		}
		if len(cfg.Config.Plugins.Providers) == 0 {
			t.Fatal("valid empty directory returned no shipped OAuth provider templates")
		}
		if len(cfg.Config.Plugins.AuthProfiles) != 1 || cfg.Config.Plugins.AuthProfiles[0].Error != "" {
			t.Fatalf("valid empty directory reported unexpected auth_profiles=%+v", cfg.Config.Plugins.AuthProfiles)
		}
	})

	t.Run("whole-file decode failure reported directly by providers and config queries", func(t *testing.T) {
		_, _, page, _, _, _ := newProvidersUnreadableRig(t, `{"providers":[`)

		prov := queryWireFrame(t, page, "providers", "providers")
		if prov.ProvidersError == "" {
			t.Errorf("providers query missing providers_error on decode failure: %+v", prov)
		}
		if len(prov.Providers) != 0 || len(prov.BrokenProviders) != 0 {
			t.Errorf("decode failure should report 0 admitted and 0 broken entries, got %d/%d", len(prov.Providers), len(prov.BrokenProviders))
		}

		cfg := queryWireFrame(t, page, "config", "config")
		if cfg.Config == nil || cfg.Config.LLM.Error == "" {
			t.Errorf("config query missing llm.error on decode failure: %+v", cfg.Config)
		}
		if cfg.Config == nil || cfg.Config.Plugins.ProvidersError == "" {
			t.Errorf("config query missing plugins.providers_error on decode failure: %+v", cfg.Config)
		}
		if cfg.Config == nil || len(cfg.Config.Plugins.Providers) != 0 {
			t.Errorf("decode failure should report 0 OAuth provider templates, got %+v", cfg.Config)
		}
		if cfg.Config == nil || len(cfg.Config.Plugins.AuthProfiles) != 1 || cfg.Config.Plugins.AuthProfiles[0].Error == "" {
			t.Errorf("config query missing auth_profiles[0].error on decode failure: %+v", cfg.Config)
		}
	})

	t.Run("whole-file read failure reported directly by providers and config queries", func(t *testing.T) {
		_, _, page, _, provPath, _ := newProvidersUnreadableRig(t, validSingle)
		if err := os.Remove(provPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(provPath, 0o700); err != nil {
			t.Fatal(err)
		}

		prov := queryWireFrame(t, page, "providers", "providers")
		if prov.ProvidersError == "" {
			t.Errorf("providers query missing providers_error on read failure: %+v", prov)
		}
		cfg := queryWireFrame(t, page, "config", "config")
		if cfg.Config == nil || cfg.Config.Plugins.ProvidersError == "" {
			t.Errorf("config query missing plugins.providers_error on read failure: %+v", cfg.Config)
		}
		if cfg.Config == nil || len(cfg.Config.Plugins.AuthProfiles) != 1 || cfg.Config.Plugins.AuthProfiles[0].Error == "" {
			t.Errorf("config query missing auth_profiles[0].error on read failure: %+v", cfg.Config)
		}
	})

	t.Run("whole-file decode failure keeps live substrate and broadcasts failure then recovery on same page", func(t *testing.T) {
		a, _, page, liveClient, provPath, srvURL := newProvidersUnreadableRig(t, validSingle)
		now := time.Date(2026, 11, 25, 9, 45, 0, 0, time.UTC)
		a.reloads.now = func() time.Time { return now }

		a.reloadIfChanged()

		if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()

		if a.llmSwap.Current() != liveClient {
			t.Fatal("live LLM client was replaced on a whole-file providers.json decode failure")
		}

		cfgEnv, provEnv := readBroadcastPair(t, page)
		if provEnv.ProvidersError == "" {
			t.Fatalf("providers broadcast missing providers_error on decode failure: %+v", provEnv)
		}
		if len(provEnv.Providers) != 0 || len(provEnv.BrokenProviders) != 0 {
			t.Fatalf("decode failure should not report admitted or broken entries: providers=%d broken=%d", len(provEnv.Providers), len(provEnv.BrokenProviders))
		}
		if cfgEnv.Config == nil || cfgEnv.Config.LLM.Error == "" {
			t.Fatalf("config broadcast missing llm.error on decode failure: %+v", cfgEnv.Config)
		}
		if cfgEnv.Config.Plugins.ProvidersError == "" {
			t.Fatalf("config broadcast missing plugins.providers_error on decode failure: %+v", cfgEnv.Config.Plugins)
		}
		if len(cfgEnv.Config.Plugins.Providers) != 0 {
			t.Fatalf("decode failure should not return OAuth provider templates: %+v", cfgEnv.Config.Plugins.Providers)
		}
		if len(cfgEnv.Config.Plugins.AuthProfiles) != 1 || cfgEnv.Config.Plugins.AuthProfiles[0].Error == "" {
			t.Fatalf("config broadcast missing auth_profiles[0].error on decode failure: %+v", cfgEnv.Config.Plugins.AuthProfiles)
		}

		now = now.Add(5 * time.Minute)
		a.reloadIfChanged()
		assertNoBroadcast(t, page)

		validBytes := strings.ReplaceAll(validSingle, "__URL__", srvURL)
		if err := os.WriteFile(provPath, []byte(validBytes), 0o600); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		a.reloadIfChanged()

		recCfg, recProv := readBroadcastPair(t, page)
		if recProv.ProvidersError != "" || len(recProv.Providers) != 1 {
			t.Fatalf("recovery providers broadcast did not clear error: err=%q providers=%d", recProv.ProvidersError, len(recProv.Providers))
		}
		if recCfg.Config == nil || recCfg.Config.LLM.Error != "" || recCfg.Config.Plugins.ProvidersError != "" {
			t.Fatalf("recovery config broadcast did not clear errors: %+v", recCfg.Config)
		}
		if len(recCfg.Config.Plugins.AuthProfiles) != 1 || recCfg.Config.Plugins.AuthProfiles[0].Error != "" {
			t.Fatalf("recovery config broadcast left profile error: %+v", recCfg.Config.Plugins.AuthProfiles)
		}
		if len(recCfg.Config.Plugins.Providers) == 0 {
			t.Fatal("recovery config broadcast did not restore OAuth provider templates")
		}
	})

	t.Run("whole-file read failure keeps live substrate and broadcasts even before prior reload", func(t *testing.T) {
		a, _, page, liveClient, provPath, _ := newProvidersUnreadableRig(t, validSingle)

		if err := os.Remove(provPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(provPath, 0o700); err != nil {
			t.Fatal(err)
		}

		a.reloadIfChanged()

		if a.llmSwap.Current() != liveClient {
			t.Fatal("live LLM client was replaced on a whole-file providers.json read failure")
		}
		cfgEnv, provEnv := readBroadcastPair(t, page)
		if provEnv.ProvidersError == "" {
			t.Fatalf("read failure providers broadcast missing providers_error: %+v", provEnv)
		}
		if cfgEnv.Config == nil || cfgEnv.Config.LLM.Error == "" || cfgEnv.Config.Plugins.ProvidersError == "" {
			t.Fatalf("read failure config broadcast missing error fields: %+v", cfgEnv.Config)
		}
		if len(cfgEnv.Config.Plugins.AuthProfiles) != 1 || cfgEnv.Config.Plugins.AuthProfiles[0].Error == "" {
			t.Fatalf("read failure config broadcast missing auth_profiles[0].error: %+v", cfgEnv.Config.Plugins.AuthProfiles)
		}
	})

	t.Run("refused entry inside readable file keeps providers_error empty and broadcasts broken entry", func(t *testing.T) {
		a, _, page, liveClient, provPath, srvURL := newProvidersUnreadableRig(t, validSingle)
		a.reloadIfChanged()

		withBroken := strings.ReplaceAll(`{"providers":[`+
			`{"name":"Primary","api_type":"openai","url":"__URL__","api_key":"k-live","default":true,"models":["m1"],"default_model":"m1"},`+
			`{"name":"BrokenOne","api_kye":"typo"}`+
			`]}`, "__URL__", srvURL)
		if err := os.WriteFile(provPath, []byte(withBroken), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()

		if a.llmSwap.Current() != liveClient {
			t.Fatal("live LLM client was replaced when adding a refused sibling entry")
		}
		cfgEnv, provEnv := readBroadcastPair(t, page)
		if provEnv.ProvidersError != "" {
			t.Fatalf("readable file with refused entry set providers_error=%q, want empty", provEnv.ProvidersError)
		}
		if len(provEnv.Providers) != 1 || provEnv.Providers[0].Name != "Primary" {
			t.Fatalf("readable file with refused entry lost valid provider: %+v", provEnv.Providers)
		}
		if len(provEnv.BrokenProviders) != 1 || provEnv.BrokenProviders[0].Name != "BrokenOne" || provEnv.BrokenProviders[0].Reason == "" {
			t.Fatalf("readable file with refused entry did not report broken_providers: %+v", provEnv.BrokenProviders)
		}
		if cfgEnv.Config == nil || cfgEnv.Config.LLM.Error != "" || cfgEnv.Config.Plugins.ProvidersError != "" {
			t.Fatalf("readable file with refused entry unexpectedly set whole-file errors: %+v", cfgEnv.Config)
		}
		if len(cfgEnv.Config.Plugins.Providers) == 0 || len(cfgEnv.Config.Plugins.AuthProfiles) != 1 || cfgEnv.Config.Plugins.AuthProfiles[0].Error != "" {
			t.Fatalf("readable file with refused entry unexpectedly broke OAuth views: %+v", cfgEnv.Config.Plugins)
		}
	})
}

func TestPluginsStateDerivesOAuthProfilesAndTemplatesFromOneCoherentRead(t *testing.T) {
	const validSingle = `{"providers":[{"name":"Primary","api_type":"openai","url":"__URL__","api_key":"k-live","default":true,"models":["m1"],"default_model":"m1"}]}`

	t.Run("atomic repair after first read stays coherently failed in one packet", func(t *testing.T) {
		a, _, _, _, provPath, srvURL := newProvidersUnreadableRig(t, `{"providers":[`)
		validBytes := strings.ReplaceAll(validSingle, "__URL__", srvURL)

		var reads atomic.Int32
		prev := oauthContractsStep
		t.Cleanup(func() { oauthContractsStep = prev })
		oauthContractsStep = func(step string) {
			if step == "read" && reads.Add(1) == 1 {
				if err := os.WriteFile(provPath, []byte(validBytes), 0o600); err != nil {
					t.Errorf("swap to valid providers.json: %v", err)
				}
			}
		}

		cfg := a.configSnapshot()
		st := a.pluginsState(&cfg)
		if got := reads.Load(); got != 1 {
			t.Fatalf("pluginsState read oauthContracts %d times, want 1 coherent read", got)
		}
		if st.ProvidersError == "" {
			t.Fatalf("expected coherent failure packet with ProvidersError set, got %+v", st)
		}
		if len(st.Providers) != 0 {
			t.Fatalf("mixed packet: failed profiles paired with %d populated templates", len(st.Providers))
		}
		if len(st.AuthProfiles) != 1 || st.AuthProfiles[0].Error == "" {
			t.Fatalf("expected OAuth profile error in coherent failure packet, got %+v", st.AuthProfiles)
		}
	})

	t.Run("atomic corruption after first read stays coherently healthy in one packet", func(t *testing.T) {
		a, _, _, _, provPath, _ := newProvidersUnreadableRig(t, validSingle)

		var reads atomic.Int32
		prev := oauthContractsStep
		t.Cleanup(func() { oauthContractsStep = prev })
		oauthContractsStep = func(step string) {
			if step == "read" && reads.Add(1) == 1 {
				if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
					t.Errorf("swap to malformed providers.json: %v", err)
				}
			}
		}

		cfg := a.configSnapshot()
		st := a.pluginsState(&cfg)
		if got := reads.Load(); got != 1 {
			t.Fatalf("pluginsState read oauthContracts %d times, want 1 coherent read", got)
		}
		if st.ProvidersError != "" {
			t.Fatalf("mixed packet: healthy profiles paired with ProvidersError=%q", st.ProvidersError)
		}
		if len(st.Providers) == 0 {
			t.Fatal("coherent healthy packet returned 0 OAuth provider templates")
		}
		if len(st.AuthProfiles) != 1 || st.AuthProfiles[0].Error != "" {
			t.Fatalf("coherent healthy packet reported profile error: %+v", st.AuthProfiles)
		}
	})
}

func TestOverlappingSupersededReloadDoesNotOverwriteNewerProviderBaseline(t *testing.T) {
	const validSingle = `{"providers":[{"name":"Primary","api_type":"openai","url":"__URL__","api_key":"k-live","default":true,"models":["m1"],"default_model":"m1"}]}`
	a, _, page, liveClient, provPath, _ := newProvidersUnreadableRig(t, validSingle)

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 25, 10, 10, 0, 0, time.UTC)
	a.reloads.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	a.reloadIfChanged()

	pausedOld := make(chan struct{})
	releaseOld := make(chan struct{})
	var pauseOnce sync.Once
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseOld) }) }

	prev := reloadStep
	t.Cleanup(func() { reloadStep = prev })
	reloadStep = func(step string) {
		if step == "published" {
			paused := false
			pauseOnce.Do(func() {
				paused = true
				close(pausedOld)
			})
			if paused {
				<-releaseOld
			}
		}
	}

	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		a.reloadConfig()
	}()
	t.Cleanup(func() {
		release()
		<-oldDone
	})

	select {
	case <-pausedOld:
	case <-time.After(5 * time.Second):
		t.Fatal("older reload never reached reloadStep(published)")
	}

	if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.reloadIfChanged()

	if a.llmSwap.Current() != liveClient {
		t.Fatal("live LLM client was replaced during overlapping provider-only bad edit")
	}
	cfgEnv, provEnv := readBroadcastPair(t, page)
	if provEnv.ProvidersError == "" || cfgEnv.Config == nil || cfgEnv.Config.Plugins.ProvidersError == "" {
		t.Fatalf("newer reload did not broadcast malformed providers error: cfg=%+v prov=%+v", cfgEnv.Config, provEnv)
	}

	release()
	select {
	case <-oldDone:
	case <-time.After(5 * time.Second):
		t.Fatal("superseded older reload did not exit after release")
	}
	assertNoBroadcast(t, page)
	if rCount, _ := reloadRefusalState(a); rCount != 1 {
		t.Fatalf("superseded older reload cleared or mutated standing refusal count: got %d, want 1", rCount)
	}

	clockMu.Lock()
	now = now.Add(5 * time.Minute)
	clockMu.Unlock()
	a.reloadIfChanged()
	if rCount, _ := reloadRefusalState(a); rCount != 2 {
		t.Fatalf("backoff retry did not execute on surviving refusal state: got refusals=%d, want 2", rCount)
	}
	assertNoBroadcast(t, page)
}

func reloadRefusalState(a *App) (refusals int, applied bool) {
	a.reloads.mu.Lock()
	defer a.reloads.mu.Unlock()
	return a.reloads.refusals, a.reloads.applied
}

func TestSupersededMalformedOrChangedLLMReloadPreservesNewerRefusal(t *testing.T) {
	const validSingle = `{"providers":[{"name":"Primary","api_type":"openai","url":"__URL__","api_key":"k-live","default":true,"models":["m1"],"default_model":"m1"}]}`

	t.Run("superseded malformed config preserves newer provider refusal", func(t *testing.T) {
		a, _, page, liveClient, provPath, _ := newProvidersUnreadableRig(t, validSingle)
		cfgPath := a.configSnapshot().SourcePath
		origCfg, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}

		var clockMu sync.Mutex
		now := time.Date(2026, 11, 25, 10, 22, 0, 0, time.UTC)
		a.reloads.now = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		a.reloadIfChanged()

		if err := os.WriteFile(cfgPath, []byte(`{"llm":`), 0o600); err != nil {
			t.Fatal(err)
		}
		pausedOld := make(chan struct{})
		releaseOld := make(chan struct{})
		var pauseOnce, releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseOld) }) }

		prev := reloadStep
		t.Cleanup(func() { reloadStep = prev })
		reloadStep = func(step string) {
			if step == "afterDue" {
				paused := false
				pauseOnce.Do(func() {
					paused = true
					close(pausedOld)
				})
				if paused {
					<-releaseOld
				}
			}
		}

		oldDone := make(chan struct{})
		go func() {
			defer close(oldDone)
			a.reloadConfig()
		}()
		t.Cleanup(func() {
			release()
			<-oldDone
		})
		select {
		case <-pausedOld:
		case <-time.After(5 * time.Second):
			t.Fatal("malformed older reload never reached reloadStep(afterDue)")
		}

		if err := os.WriteFile(cfgPath, origCfg, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()
		if a.llmSwap.Current() != liveClient {
			t.Fatal("live LLM client was replaced during newer provider refusal")
		}
		cfgEnv, provEnv := readBroadcastPair(t, page)
		if provEnv.ProvidersError == "" || cfgEnv.Config == nil || cfgEnv.Config.Plugins.ProvidersError == "" {
			t.Fatalf("newer reload did not broadcast provider error pair: cfg=%+v prov=%+v", cfgEnv.Config, provEnv)
		}
		if rCount, _ := reloadRefusalState(a); rCount != 1 {
			t.Fatalf("expected standing refusal count 1 from newer reload, got %d", rCount)
		}

		release()
		select {
		case <-oldDone:
		case <-time.After(5 * time.Second):
			t.Fatal("superseded malformed reload did not exit")
		}
		assertNoBroadcast(t, page)
		if rCount, _ := reloadRefusalState(a); rCount != 1 {
			t.Fatalf("superseded malformed reload cleared or altered newer refusal: got %d, want 1", rCount)
		}

		clockMu.Lock()
		now = now.Add(5 * time.Minute)
		clockMu.Unlock()
		a.reloadIfChanged()
		if rCount, _ := reloadRefusalState(a); rCount != 2 {
			t.Fatalf("newer refusal retry did not stay armed after superseded malformed reload: got %d, want 2", rCount)
		}
		assertNoBroadcast(t, page)
	})

	t.Run("current malformed config clears standing refusal and stops retrying", func(t *testing.T) {
		a, _, page, _, provPath, _ := newProvidersUnreadableRig(t, validSingle)
		cfgPath := a.configSnapshot().SourcePath

		now := time.Date(2026, 11, 25, 10, 23, 0, 0, time.UTC)
		a.reloads.now = func() time.Time { return now }
		a.reloadIfChanged()

		if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()
		_, _ = readBroadcastPair(t, page)
		if rCount, _ := reloadRefusalState(a); rCount != 1 {
			t.Fatalf("expected standing refusal count 1, got %d", rCount)
		}

		if err := os.WriteFile(cfgPath, []byte(`{"llm":`), 0o600); err != nil {
			t.Fatal(err)
		}
		logs := logsink.CaptureForTest(t)
		a.reloadIfChanged()
		if !logs.Contains("config.error") {
			t.Fatalf("expected config.error on current malformed config, got:\n%s", logs.String())
		}
		rCount, applied := reloadRefusalState(a)
		if rCount != 0 || !applied {
			t.Fatalf("current malformed config must clear refusal and mark applied: got refusals=%d applied=%v", rCount, applied)
		}

		logs.Reset()
		now = now.Add(5 * time.Minute)
		a.reloadIfChanged()
		if logs.Contains("config.error") || logs.Contains("config.refusal") {
			t.Fatalf("unchanged malformed config retried after clearing refusal:\n%s", logs.String())
		}
		if rCount, applied := reloadRefusalState(a); rCount != 0 || !applied {
			t.Fatalf("unchanged malformed config mutated state on quiet tick: refusals=%d applied=%v", rCount, applied)
		}
	})

	t.Run("superseded changed llm config preserves newer provider refusal", func(t *testing.T) {
		a, _, page, _, provPath, _ := newProvidersUnreadableRig(t, validSingle)
		cfgPath := a.configSnapshot().SourcePath
		origCfg, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}

		var clockMu sync.Mutex
		now := time.Date(2026, 11, 25, 10, 24, 0, 0, time.UTC)
		a.reloads.now = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		a.reloadIfChanged()

		edited, err := ReadConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		edited.LLM.Provider = "MissingProvider"
		edited.LLM.Model = "m-other"
		if _, err := saveConfig(edited); err != nil {
			t.Fatal(err)
		}

		pausedOld := make(chan struct{})
		releaseOld := make(chan struct{})
		var pauseOnce, releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseOld) }) }

		prev := reloadStep
		t.Cleanup(func() { reloadStep = prev })
		reloadStep = func(step string) {
			if step == "afterDue" {
				paused := false
				pauseOnce.Do(func() {
					paused = true
					close(pausedOld)
				})
				if paused {
					<-releaseOld
				}
			}
		}

		oldDone := make(chan struct{})
		go func() {
			defer close(oldDone)
			a.reloadConfig()
		}()
		t.Cleanup(func() {
			release()
			<-oldDone
		})
		select {
		case <-pausedOld:
		case <-time.After(5 * time.Second):
			t.Fatal("changed-LLM older reload never reached reloadStep(afterDue)")
		}

		if err := os.WriteFile(cfgPath, origCfg, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()
		_, _ = readBroadcastPair(t, page)
		if rCount, _ := reloadRefusalState(a); rCount != 1 {
			t.Fatalf("expected standing refusal count 1 from newer reload, got %d", rCount)
		}

		release()
		select {
		case <-oldDone:
		case <-time.After(5 * time.Second):
			t.Fatal("superseded changed-LLM reload did not exit")
		}
		assertNoBroadcast(t, page)
		if rCount, _ := reloadRefusalState(a); rCount != 1 {
			t.Fatalf("superseded changed-LLM reload cleared or mutated newer refusal: got %d, want 1", rCount)
		}

		clockMu.Lock()
		now = now.Add(5 * time.Minute)
		clockMu.Unlock()
		a.reloadIfChanged()
		if rCount, _ := reloadRefusalState(a); rCount != 2 {
			t.Fatalf("newer refusal retry did not execute after superseded changed-LLM reload: got %d, want 2", rCount)
		}
		assertNoBroadcast(t, page)
	})
}

func TestProviderOnlyBadEditBroadcastsOnceWhileTokenRotationStandsRefused(t *testing.T) {
	const validSingle = `{"providers":[{"name":"Primary","api_type":"openai","url":"__URL__","api_key":"k-live","default":true,"models":["m1"],"default_model":"m1"}]}`
	a, _, page, liveClient, provPath, _ := newProvidersUnreadableRig(t, validSingle)

	now := time.Date(2026, 11, 25, 10, 15, 0, 0, time.UTC)
	a.reloads.now = func() time.Time { return now }

	a.reloadIfChanged()

	cfgPath := a.configSnapshot().SourcePath
	edited, err := ReadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	edited.Dashboard.RequireToken = true
	edited.Dashboard.AccessToken = "   "
	if _, err := saveConfig(edited); err != nil {
		t.Fatal(err)
	}
	logs := logsink.CaptureForTest(t)
	a.reloadIfChanged()
	if !logs.Contains("dashboard.refusal") {
		t.Fatalf("rig: expected dashboard.refusal on short token, got:\n%s", logs.String())
	}

	if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	a.reloadIfChanged()

	if a.llmSwap.Current() != liveClient {
		t.Fatal("live LLM client was replaced on provider-only bad edit during token refusal")
	}
	if !logs.Contains("dashboard.refusal") {
		t.Fatalf("expected continued token retry during provider-only edit, got:\n%s", logs.String())
	}
	cfgEnv, provEnv := readBroadcastPair(t, page)
	if provEnv.ProvidersError == "" || cfgEnv.Config == nil || cfgEnv.Config.LLM.Error == "" || cfgEnv.Config.Plugins.ProvidersError == "" {
		t.Fatalf("provider-only bad edit during pending token refusal did not broadcast error pair: cfg=%+v prov=%+v", cfgEnv.Config, provEnv)
	}

	logs.Reset()
	now = now.Add(time.Second)
	a.reloadIfChanged()
	if !logs.Contains("dashboard.refusal") {
		t.Fatalf("token rotation retry did not stay armed after provider publication:\n%s", logs.String())
	}
	assertNoBroadcast(t, page)
}

func TestOverlappingSameBytesLateFailureDoesNotReopenRefusalAfterNewerSuccess(t *testing.T) {
	probe1Arrived := make(chan struct{})
	releaseProbe1 := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseProbe1) }) }

	var leg1Calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = w.Write([]byte(`{"data":[{"id":"m1"},{"id":"m2"}]}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), `"tools"`) {
			_, _ = w.Write([]byte(`{"id":"tool","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
			return
		}
		n := leg1Calls.Add(1)
		if n == 1 {
			close(probe1Arrived)
			<-releaseProbe1

			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"stale attempt unauthorized"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ok","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.KeyPath = filepath.Join(dir, "identity.key")
	cfg.Tools.CWD = dir
	cfg.LLM.Provider = "Primary"
	cfg.LLM.Model = "m1"
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	provPath := providerFilePath(cfg.SourcePath)
	provBody := `{"providers":[{"name":"Primary","api_type":"openai","url":"` + srv.URL + `","api_key":"k-live","default":true,"models":["m1","m2"],"default_model":"m1","context_length":128000}]}`
	if err := os.WriteFile(provPath, []byte(provBody), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New(cfg)
	bgCtx, bgCancel := context.WithCancel(context.Background())
	a.bgCtx = bgCtx
	t.Cleanup(func() {
		bgCancel()
		a.bgWG.Wait()
	})
	a.rings = ring.NewManager()
	initialClient := llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "m1", APIKey: "k-live"})
	a.llmSwap = newSwappableLLM(initialClient)
	a.live.Store(true)

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 25, 10, 35, 0, 0, time.UTC)
	a.reloads.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	a.reloadIfChanged()

	edited, err := ReadConfig(cfg.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	edited.LLM.Model = "m2"
	if _, err := saveConfig(edited); err != nil {
		t.Fatal(err)
	}

	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		a.reloadIfChanged()
	}()
	t.Cleanup(func() {
		release()
		<-oldDone
	})
	select {
	case <-probe1Arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("attempt 1 never reached Leg 1 substrate probe")
	}

	a.reloadConfig()
	settledClient := a.llmSwap.Current()
	if settledClient == initialClient {
		t.Fatal("attempt 2 did not swap live substrate to m2")
	}
	if got := a.configSnapshot().LLM.Model; got != "m2" {
		t.Fatalf("attempt 2 did not publish m2: got %q", got)
	}
	if rCount, applied := reloadRefusalState(a); rCount != 0 || !applied {
		t.Fatalf("expected clean settled state after attempt 2, got refusals=%d applied=%v", rCount, applied)
	}

	logs := logsink.CaptureForTest(t)
	release()
	select {
	case <-oldDone:
	case <-time.After(5 * time.Second):
		t.Fatal("attempt 1 did not finish after probe release")
	}

	if logs.Contains("llm refused") {
		t.Fatalf("stale same-bytes failure logged a refusal after newer attempt settled:\n%s", logs.String())
	}
	if rCount, applied := reloadRefusalState(a); rCount != 0 || !applied {
		t.Fatalf("stale same-bytes failure reopened refusal or unsettled state: refusals=%d applied=%v", rCount, applied)
	}
	if a.llmSwap.Current() != settledClient {
		t.Fatal("stale same-bytes failure displaced settled m2 substrate")
	}
	if got := leg1Calls.Load(); got != 2 {
		t.Fatalf("unexpected Leg 1 probe count before quiet tick: got %d, want 2", got)
	}

	clockMu.Lock()
	now = now.Add(5 * time.Minute)
	clockMu.Unlock()
	a.reloadIfChanged()
	if got := leg1Calls.Load(); got != 2 {
		t.Fatalf("reopened retry triggered extra Leg 1 probe calls: got %d, want 2", got)
	}
}

func TestProviderReloadDoesNotProbeProvidersWithOrWithoutConnectedBrowser(t *testing.T) {
	setup := func(t *testing.T) (a *App, d *dashboard.Server, first, beta, gamma *fakeProvider, dirReads *atomic.Int32, provPath string) {
		t.Helper()
		first = newFakeProvider(t, "A", "fake-a")
		beta = newFakeProvider(t, "B", "fake-b")
		gamma = newFakeProvider(t, "C", "fake-c")

		dir := t.TempDir()
		writeTestProviders(t, dir, first.entry(), beta.entry(), gamma.entry())

		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(dir, "config.json")
		cfg.Identity.KeyPath = filepath.Join(dir, "identity.key")
		cfg.Tools.CWD = dir
		cfg.Dashboard.Host, cfg.Dashboard.Port, cfg.Dashboard.TLS = "127.0.0.1", 0, false
		cfg.LLM = LLMConfig{
			Provider:            first.name,
			Model:               first.model,
			Failover:            []FailoverChoice{{Provider: gamma.name, Model: gamma.model}},
			Retries:             -1,
			ProbeTimeoutSeconds: 5,
		}
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		decoded, err := ReadConfig(cfg.SourcePath)
		if err != nil {
			t.Fatal(err)
		}

		a = New(decoded)
		t.Cleanup(a.bgCancel)
		a.rings = ring.NewManager()
		liveClient := llm.New(&llm.ClientConfig{
			Endpoint: first.srv.URL,
			Model:    first.model,
			APIKey:   first.entry().APIKey,
			Provider: "openai",
			Entry:    first.name,
		})
		a.llmSwap = newSwappableLLM(liveClient)
		a.live.Store(true)
		a.failoverMoved(a.configSnapshot(), true)

		dirReads = &atomic.Int32{}
		d, err = a.newDashboard(&dashboard.WSHandler{
			GetConfig: a.configState,
			GetProviders: func() dashboard.ProviderDirectory {
				dirReads.Add(1)
				return a.providerDirectory()
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		a.dashboard = d
		if _, err := d.Start(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Shutdown(context.Background()) })

		a.reloadIfChanged()
		if first.heard() != 0 || beta.heard() != 0 || gamma.heard() != 0 {
			t.Fatalf("rig: initial settle probed providers: A=%d B=%d C=%d", first.heard(), beta.heard(), gamma.heard())
		}
		return a, d, first, beta, gamma, dirReads, providerFilePath(cfg.SourcePath)
	}

	editGammaKeyAndModel := func(key, addedModel string) func(*providerRegistry) error {
		return func(reg *providerRegistry) error {
			for i := range reg.Providers {
				if reg.Providers[i].Name == "C" {
					reg.Providers[i].APIKey = key
					reg.Providers[i].Models = append(append([]string(nil), reg.Providers[i].Models...), addedModel)
					return nil
				}
			}
			return os.ErrNotExist
		}
	}

	t.Run("no connected client skips directory read and probes no provider on reload", func(t *testing.T) {
		a, _, first, beta, gamma, dirReads, _ := setup(t)
		beforeA, beforeB, beforeC := first.heard(), beta.heard(), gamma.heard()

		keyC2 := "ReloadNoProbeIdleC2" + strings.Repeat("d", 14)
		if err := a.changeProviders("C", editGammaKeyAndModel(keyC2, "fake-c-idle")); err != nil {
			t.Fatalf("changeProviders(C): %v", err)
		}
		a.reloadIfChanged()

		if got := dirReads.Load(); got != 0 {
			t.Errorf("reload called GetProviders %d time(s) with 0 connected clients, want 0", got)
		}
		dA, dB, dC := first.heard()-beforeA, beta.heard()-beforeB, gamma.heard()-beforeC
		if dA != 0 || dB != 0 || dC != 0 {
			t.Errorf("reload with 0 clients sent provider requests: delta A=%d (%v) B=%d (%v) C=%d (%v), want 0/0/0",
				dA, first.otherRequests(), dB, beta.otherRequests(), dC, gamma.otherRequests())
		}
	})

	t.Run("connected browser receives edited directory on reload with zero provider probes", func(t *testing.T) {
		a, d, first, beta, gamma, _, provPath := setup(t)

		page := dialWSS(t, d.LocalURL())
		waitPageOpen(t, d)
		reader := startWSFrameReader(t, page)
		beforeA, beforeB, beforeC := first.heard(), beta.heard(), gamma.heard()

		keyC2 := "ReloadNoProbeOpenC2" + strings.Repeat("e", 14)
		const addedModel = "fake-c-v2"
		if err := a.changeProviders("C", editGammaKeyAndModel(keyC2, addedModel)); err != nil {
			t.Fatalf("changeProviders(C): %v", err)
		}
		a.reloadIfChanged()

		cfgEnv, provEnv := readBroadcastPair(t, reader)
		if cfgEnv.Config == nil {
			t.Fatal("reload broadcast missing config payload")
		}
		if provEnv.ProvidersError != "" || len(provEnv.Providers) != 3 {
			t.Fatalf("reload providers broadcast = err:%q count:%d, want empty error and 3 providers", provEnv.ProvidersError, len(provEnv.Providers))
		}
		sawEditedC := false
		for _, p := range provEnv.Providers {
			if p.Name == "C" {
				for _, m := range p.ConfiguredModels {
					if m == addedModel {
						sawEditedC = true
					}
				}
			}
		}
		if !sawEditedC {
			t.Fatalf("connected-browser reload broadcast did not reflect edited model %q on provider C: %+v", addedModel, provEnv.Providers)
		}
		dA, dB, dC := first.heard()-beforeA, beta.heard()-beforeB, gamma.heard()-beforeC
		if dA != 0 || dB != 0 || dC != 0 {
			t.Errorf("connected-browser reload sent provider requests: delta A=%d (%v) B=%d (%v) C=%d (%v), want 0/0/0",
				dA, first.otherRequests(), dB, beta.otherRequests(), dC, gamma.otherRequests())
		}

		if err := os.WriteFile(provPath, []byte(`{"providers":[`), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reloadIfChanged()
		_, errProv := readBroadcastPair(t, reader)
		if errProv.ProvidersError == "" || len(errProv.Providers) != 0 {
			t.Fatalf("corrupted reload broadcast = err:%q count:%d, want non-empty error and 0 providers", errProv.ProvidersError, len(errProv.Providers))
		}
		if first.heard()-beforeA != 0 || beta.heard()-beforeB != 0 || gamma.heard()-beforeC != 0 {
			t.Errorf("corrupted reload sent provider requests: A=%d B=%d C=%d", first.heard()-beforeA, beta.heard()-beforeB, gamma.heard()-beforeC)
		}
	})
}

func TestReloadWithExpiredLocalCacheDoesNotProbeOrClaimLocalOutage(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a")
	gamma := newFakeProvider(t, "C", "fake-c")

	var localDown atomic.Bool
	var localReqs atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localReqs.Add(1)
		if localDown.Load() {
			http.Error(w, "local server down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen-local"}]}`))
	}))
	t.Cleanup(localSrv.Close)

	localEntry := providerEntry{
		Name:         "Local",
		APIType:      "openai",
		URL:          localSrv.URL,
		APIKey:       "sk-local",
		DefaultModel: "qwen-local",
		Models:       []string{"qwen-local"},
		Local:        true,
	}

	dir := t.TempDir()
	writeTestProviders(t, dir, first.entry(), localEntry, gamma.entry())

	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.KeyPath = filepath.Join(dir, "identity.key")
	cfg.Tools.CWD = dir
	cfg.Dashboard.Host, cfg.Dashboard.Port, cfg.Dashboard.TLS = "127.0.0.1", 0, false
	cfg.LLM = LLMConfig{
		Provider:            first.name,
		Model:               first.model,
		Failover:            []FailoverChoice{{Provider: gamma.name, Model: gamma.model}},
		Retries:             -1,
		ProbeTimeoutSeconds: 5,
	}
	cfg.Agency.PreferLocalForRoles = true
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	decoded, err := ReadConfig(cfg.SourcePath)
	if err != nil {
		t.Fatal(err)
	}

	a := New(decoded)
	t.Cleanup(a.bgCancel)
	a.rings = ring.NewManager()
	liveClient := llm.New(&llm.ClientConfig{
		Endpoint: first.srv.URL,
		Model:    first.model,
		APIKey:   first.entry().APIKey,
		Provider: "openai",
		Entry:    first.name,
	})
	a.llmSwap = newSwappableLLM(liveClient)
	a.live.Store(true)
	a.failoverMoved(a.configSnapshot(), true)

	d, err := a.newDashboard(&dashboard.WSHandler{
		GetConfig:    a.configState,
		GetProviders: a.providerDirectory,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.dashboard = d
	if _, err := d.Start(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })

	page := dialWSS(t, d.LocalURL())
	waitPageOpen(t, d)
	reader := startWSFrameReader(t, page)

	initial := queryWireFrame(t, reader, "providers", "providers")
	if initial.ProvidersUnchecked {
		t.Fatal("explicit providers query unexpectedly set providers_unchecked=true")
	}
	if initial.LocalModels == nil || initial.LocalModels.Provider != "Local" || initial.LocalModels.Model != "qwen-local" || initial.LocalModels.Unchecked {
		t.Fatalf("initial explicit query local_models = %+v, want answering Local/qwen-local", initial.LocalModels)
	}

	a.reloadIfChanged()
	a.providers.runtime.mu.Lock()
	if st, ok := a.providers.runtime.provStatus["Local"]; ok {
		st.checkedAt = time.Now().Add(-24 * time.Hour)
		a.providers.runtime.provStatus["Local"] = st
	}
	a.providers.runtime.mu.Unlock()

	beforeA, beforeLocal, beforeC := first.heard(), localReqs.Load(), gamma.heard()

	keyC2 := "ReloadExpiredLocalC2" + strings.Repeat("f", 14)
	if err := a.changeProviders("C", func(reg *providerRegistry) error {
		for i := range reg.Providers {
			if reg.Providers[i].Name == "C" {
				reg.Providers[i].APIKey = keyC2
				reg.Providers[i].Models = append(append([]string(nil), reg.Providers[i].Models...), "fake-c-v3")
				return nil
			}
		}
		return os.ErrNotExist
	}); err != nil {
		t.Fatalf("changeProviders(C): %v", err)
	}
	a.reloadIfChanged()

	_, provEnv := readBroadcastPair(t, reader)
	if !provEnv.ProvidersUnchecked {
		t.Fatalf("reload broadcast missing providers_unchecked=true: %+v", provEnv)
	}
	if provEnv.LocalModels == nil || provEnv.LocalModels.Marked != 1 || !provEnv.LocalModels.Unchecked || provEnv.LocalModels.Provider != "" {
		t.Fatalf("expired-cache reload local_models = %+v, want {Marked:1 Unchecked:true}", provEnv.LocalModels)
	}
	var gotLocal, gotC *dashboard.ProviderInfo
	for i := range provEnv.Providers {
		switch provEnv.Providers[i].Name {
		case "Local":
			gotLocal = &provEnv.Providers[i]
		case "C":
			gotC = &provEnv.Providers[i]
		}
	}
	if gotLocal == nil || gotLocal.Status != "" || !gotLocal.StatusUnchanged {
		t.Fatalf("unchanged expired Local = %+v, want empty status with StatusUnchanged=true", gotLocal)
	}
	if gotC == nil || gotC.Status != "" || gotC.StatusUnchanged {
		t.Fatalf("edited C = %+v, want empty status with StatusUnchanged=false", gotC)
	}
	if first.heard()-beforeA != 0 || localReqs.Load()-beforeLocal != 0 || gamma.heard()-beforeC != 0 {
		t.Fatalf("expired-cache reload probed providers: delta A=%d Local=%d C=%d, want 0/0/0",
			first.heard()-beforeA, localReqs.Load()-beforeLocal, gamma.heard()-beforeC)
	}

	localDown.Store(true)
	downReply := queryWireFrame(t, reader, "providers", "providers")
	if downReply.ProvidersUnchecked {
		t.Fatal("explicit down query unexpectedly set providers_unchecked=true")
	}
	if downReply.LocalModels == nil || downReply.LocalModels.Marked != 1 || downReply.LocalModels.Provider != "" || downReply.LocalModels.Unchecked {
		t.Fatalf("observed local failure local_models = %+v, want {Marked:1 Unchecked:false}", downReply.LocalModels)
	}

	beforeA2, beforeLocal2, beforeC2 := first.heard(), localReqs.Load(), gamma.heard()
	keyC3 := "ReloadFreshFailC3" + strings.Repeat("g", 14)
	if err := a.changeProviders("C", setProviderAPIKey("C", keyC3)); err != nil {
		t.Fatalf("changeProviders(C) #2: %v", err)
	}
	a.reloadIfChanged()
	_, freshFailEnv := readBroadcastPair(t, reader)
	if freshFailEnv.LocalModels == nil || freshFailEnv.LocalModels.Marked != 1 || freshFailEnv.LocalModels.Unchecked {
		t.Fatalf("fresh cached failure reload local_models = %+v, want observed failure (Unchecked:false)", freshFailEnv.LocalModels)
	}
	if first.heard()-beforeA2 != 0 || localReqs.Load()-beforeLocal2 != 0 || gamma.heard()-beforeC2 != 0 {
		t.Fatalf("fresh-failure reload probed providers: delta A=%d Local=%d C=%d, want 0/0/0",
			first.heard()-beforeA2, localReqs.Load()-beforeLocal2, gamma.heard()-beforeC2)
	}
}

func scanRawWireForSecrets(raw []byte, secrets ...string) error {
	if len(raw) == 0 {
		return fmt.Errorf("empty raw WebSocket frame")
	}
	text := string(raw)
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			return fmt.Errorf("raw WebSocket frame leaked secret marker %q", s)
		}
	}
	return nil
}

func TestReloadDistinguishesChangedKeyAndMixedLocalFreshnessInFileOrder(t *testing.T) {
	dir := t.TempDir()

	var reqsAct, reqsSpeech, reqsA, reqsB, reqsP, reqsE, reqsO atomic.Int32
	mkServer := func(counter *atomic.Int32, model string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"` + model + `"}]}`))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	srvAct := mkServer(&reqsAct, "m-active")
	srvP := mkServer(&reqsP, "m-primary")
	srvE := mkServer(&reqsE, "m-env")
	srvO := mkServer(&reqsO, "m-other")
	srvSpeech := mkServer(&reqsSpeech, "m-speech")
	srvLA := mkServer(&reqsA, "m-local-a")
	srvLB := mkServer(&reqsB, "m-local-b")

	keyAct := "ActiveSubstrateKey" + strings.Repeat("z", 14)
	keyP1 := "InlineSecretKeyOld" + strings.Repeat("a", 14)
	keyP2 := "InlineSecretKeyNew" + strings.Repeat("b", 14)
	keyO1 := "OtherProviderKey1" + strings.Repeat("c", 14)
	chatFalse := false

	entries := []providerEntry{
		{Name: "Active", APIType: "openai", URL: srvAct.URL, APIKey: keyAct, DefaultModel: "m-active", Models: []string{"m-active"}},
		{Name: "Primary", APIType: "openai", URL: srvP.URL, APIKey: keyP1, DefaultModel: "m-primary", Models: []string{"m-primary"}},
		{Name: "EnvProv", APIType: "openai", URL: srvE.URL, APIKeyEnv: "TEST_ENV_KEY_A", DefaultModel: "m-env", Models: []string{"m-env"}},
		{Name: "Other", APIType: "openai", URL: srvO.URL, APIKey: keyO1, DefaultModel: "m-other", Models: []string{"m-other"}},
		{Name: "LocalSpeech", APIType: "openai", URL: srvSpeech.URL, Local: true, Chat: &chatFalse, Speech: &speechBlock{TTS: &speechOffer{}}},
		{Name: "LocalA", APIType: "openai", URL: srvLA.URL, Local: true, APIKey: keyP1, DefaultModel: "m-local-a", Models: []string{"m-local-a"}},
		{Name: "LocalB", APIType: "openai", URL: srvLB.URL, Local: true, DefaultModel: "m-local-b", Models: []string{"m-local-b"}},
	}
	entryNamedMut := func(name string) *providerEntry {
		for i := range entries {
			if entries[i].Name == name {
				return &entries[i]
			}
		}
		t.Fatalf("missing test entry %q", name)
		return nil
	}
	writeEntries := func() {
		t.Helper()
		writeTestProviders(t, dir, entries...)
	}
	writeEntries()

	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.Identity.KeyPath = filepath.Join(dir, "identity.key")
	cfg.Tools.CWD = dir
	cfg.Dashboard.Host, cfg.Dashboard.Port, cfg.Dashboard.TLS = "127.0.0.1", 0, false
	cfg.LLM = LLMConfig{
		Provider:            "Active",
		Model:               "m-active",
		Retries:             -1,
		ProbeTimeoutSeconds: 5,
	}
	cfg.Agency.PreferLocalForRoles = true
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	decoded, err := ReadConfig(cfg.SourcePath)
	if err != nil {
		t.Fatal(err)
	}

	a := New(decoded)
	t.Cleanup(a.bgCancel)
	a.rings = ring.NewManager()
	a.llmSwap = newSwappableLLM(llm.New(&llm.ClientConfig{
		Endpoint: srvAct.URL,
		Model:    "m-active",
		APIKey:   keyAct,
		Provider: "openai",
		Entry:    "Active",
	}))
	a.live.Store(true)
	a.failoverMoved(a.configSnapshot(), true)

	d, err := a.newDashboard(&dashboard.WSHandler{
		GetConfig:    a.configState,
		GetProviders: a.providerDirectory,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.dashboard = d
	if _, err := d.Start(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })

	page := dialWSS(t, d.LocalURL())
	waitPageOpen(t, d)
	reader := startWSFrameReader(t, page)

	initFrame := queryWireFrame(t, reader, "providers", "providers")
	if initFrame.LocalModels == nil || initFrame.LocalModels.Marked != 3 || initFrame.LocalModels.Provider != "LocalA" || initFrame.LocalModels.Model != "m-local-a" || initFrame.LocalModels.Unchecked {
		t.Fatalf("initial local_models = %+v, want Marked=3 LocalA/m-local-a", initFrame.LocalModels)
	}
	if reqsSpeech.Load() != 0 {
		t.Fatalf("speech-only LocalSpeech was probed %d time(s) on explicit query, want 0", reqsSpeech.Load())
	}
	a.reloadIfChanged()

	findProv := func(env wireProvidersEnvelope, name string) *dashboard.ProviderInfo {
		for i := range env.Providers {
			if env.Providers[i].Name == name {
				return &env.Providers[i]
			}
		}
		return nil
	}
	totalReqs := func() int32 {
		return reqsAct.Load() + reqsSpeech.Load() + reqsP.Load() + reqsE.Load() + reqsO.Load() + reqsA.Load() + reqsB.Load()
	}

	before := totalReqs()
	entryNamedMut("Other").APIKey = "OtherProviderKey1b" + strings.Repeat("h", 14)
	writeEntries()
	a.reloadIfChanged()
	_, env0 := readBroadcastPair(t, reader)
	if totalReqs()-before != 0 {
		t.Fatalf("speech-first fresh-chat reload sent %d probe request(s), want 0", totalReqs()-before)
	}
	if p := findProv(env0, "LocalSpeech"); p == nil || p.Chat || !p.Local {
		t.Fatalf("LocalSpeech wire entry = %+v, want Local=true Chat=false", p)
	}
	if env0.LocalModels == nil || env0.LocalModels.Marked != 3 || env0.LocalModels.Unchecked || env0.LocalModels.Provider != "LocalA" || env0.LocalModels.Model != "m-local-a" {
		t.Fatalf("speech-first fresh-chat reload local_models = %+v, want Marked=3 LocalA/m-local-a Unchecked=false", env0.LocalModels)
	}

	a.providers.runtime.mu.Lock()
	for _, name := range []string{"Primary", "EnvProv", "LocalA"} {
		st := a.providers.runtime.provStatus[name]
		st.checkedAt = time.Now().Add(-24 * time.Hour)
		a.providers.runtime.provStatus[name] = st
	}
	a.providers.runtime.mu.Unlock()

	before = totalReqs()
	entryNamedMut("Other").APIKey = "OtherProviderKey2" + strings.Repeat("d", 14)
	writeEntries()
	a.reloadIfChanged()
	_, env1 := readBroadcastPair(t, reader)
	if totalReqs()-before != 0 {
		t.Fatalf("mixed-freshness reload sent %d probe request(s), want 0", totalReqs()-before)
	}
	if p := findProv(env1, "Primary"); p == nil || !p.HasKey || p.Status != "" || !p.StatusUnchanged {
		t.Fatalf("unchanged expired Primary = %+v, want HasKey=true Status='' StatusUnchanged=true", p)
	}
	if p := findProv(env1, "EnvProv"); p == nil || p.APIKeyEnv != "TEST_ENV_KEY_A" || p.Status != "" || !p.StatusUnchanged {
		t.Fatalf("unchanged expired EnvProv = %+v, want Status='' StatusUnchanged=true", p)
	}
	if p := findProv(env1, "Other"); p == nil || p.Status != "" || p.StatusUnchanged {
		t.Fatalf("edited Other = %+v, want Status='' StatusUnchanged=false", p)
	}
	if p := findProv(env1, "LocalA"); p == nil || p.Status != "" || !p.StatusUnchanged {
		t.Fatalf("unchanged expired LocalA = %+v, want Status='' StatusUnchanged=true", p)
	}
	if p := findProv(env1, "LocalB"); p == nil || p.Status != probeOK || p.StatusUnchanged {
		t.Fatalf("fresh LocalB = %+v, want Status=ok StatusUnchanged=false", p)
	}
	if env1.LocalModels == nil || env1.LocalModels.Marked != 3 || !env1.LocalModels.Unchecked || env1.LocalModels.Provider != "" {
		t.Fatalf("expired LocalA + fresh LocalB local_models = %+v, want {Marked:3 Unchecked:true Provider:''}", env1.LocalModels)
	}

	before = totalReqs()
	entryNamedMut("Primary").APIKey = keyP2
	entryNamedMut("EnvProv").APIKeyEnv = "TEST_ENV_KEY_B"
	entryNamedMut("LocalA").APIKey = keyP2
	writeEntries()
	a.reloadIfChanged()
	_, env2 := readBroadcastPair(t, reader)
	if totalReqs()-before != 0 {
		t.Fatalf("key-change reload sent %d probe request(s), want 0", totalReqs()-before)
	}

	extraFieldFrame := []byte(`{"type":"providers","providers":[],"extra_untyped_leak":"` + keyP2 + `"}`)
	var discarded wireProvidersEnvelope
	if err := json.Unmarshal(extraFieldFrame, &discarded); err != nil {
		t.Fatalf("unmarshal negative control frame: %v", err)
	}
	reencoded, err := json.Marshal(discarded)
	if err != nil {
		t.Fatalf("marshal negative control struct: %v", err)
	}
	if strings.Contains(string(reencoded), keyP2) {
		t.Fatalf("expected typed re-encoding to discard unknown extra envelope field")
	}
	if err := scanRawWireForSecrets(extraFieldFrame, keyP1, keyP2); err == nil {
		t.Fatalf("scanRawWireForSecrets failed to detect secret marker in extra envelope field")
	}
	if err := scanRawWireForSecrets(env2.Raw, keyP1, keyP2); err != nil {
		t.Fatal(err)
	}
	if p := findProv(env2, "Primary"); p == nil || !p.HasKey || p.Status != "" || p.StatusUnchanged {
		t.Fatalf("inline-key-changed Primary = %+v, want HasKey=true Status='' StatusUnchanged=false", p)
	}
	if p := findProv(env2, "LocalA"); p == nil || !p.HasKey || p.Status != "" || p.StatusUnchanged {
		t.Fatalf("inline-key-changed LocalA = %+v, want HasKey=true Status='' StatusUnchanged=false", p)
	}
	if p := findProv(env2, "EnvProv"); p == nil || p.APIKeyEnv != "TEST_ENV_KEY_B" || p.Status != "" || p.StatusUnchanged {
		t.Fatalf("api_key_env-changed EnvProv = %+v, want APIKeyEnv=TEST_ENV_KEY_B Status='' StatusUnchanged=false", p)
	}
	if env2.LocalModels == nil || env2.LocalModels.Marked != 3 || !env2.LocalModels.Unchecked || env2.LocalModels.Provider != "" {
		t.Fatalf("changed LocalA + fresh LocalB local_models = %+v, want {Marked:3 Unchecked:true Provider:''}", env2.LocalModels)
	}

	regNow, err := a.loadProviders()
	if err != nil {
		t.Fatal(err)
	}
	var entryLA, entryLB providerEntry
	for _, e := range regNow.Providers {
		switch e.Name {
		case "LocalA":
			entryLA = e
		case "LocalB":
			entryLB = e
		}
	}
	a.providers.runtime.mu.Lock()
	a.providers.runtime.provStatus["LocalA"] = providerProbe{key: probeKey(entryLA), state: probeUnreachable, checkedAt: time.Now()}
	a.providers.runtime.provStatus["LocalB"] = providerProbe{key: probeKey(entryLB), state: probeOK, checkedAt: time.Now(), models: []string{"m-local-b"}}
	a.providers.runtime.mu.Unlock()

	before = totalReqs()
	entryNamedMut("Other").APIKey = "OtherProviderKey3" + strings.Repeat("e", 14)
	writeEntries()
	a.reloadIfChanged()
	_, env3 := readBroadcastPair(t, reader)
	if totalReqs()-before != 0 {
		t.Fatalf("fresh-failed-A fresh-ok-B reload sent %d probe request(s), want 0", totalReqs()-before)
	}
	if env3.LocalModels == nil || env3.LocalModels.Marked != 3 || env3.LocalModels.Unchecked || env3.LocalModels.Provider != "LocalB" || env3.LocalModels.Model != "m-local-b" {
		t.Fatalf("fresh-failed LocalA + fresh-ok LocalB local_models = %+v, want Marked=3 LocalB/m-local-b Unchecked=false", env3.LocalModels)
	}

	a.providers.runtime.mu.Lock()
	stB := a.providers.runtime.provStatus["LocalB"]
	stB.checkedAt = time.Now().Add(-24 * time.Hour)
	a.providers.runtime.provStatus["LocalB"] = stB
	a.providers.runtime.mu.Unlock()

	before = totalReqs()
	entryNamedMut("Other").APIKey = "OtherProviderKey4" + strings.Repeat("f", 14)
	writeEntries()
	a.reloadIfChanged()
	_, env4 := readBroadcastPair(t, reader)
	if totalReqs()-before != 0 {
		t.Fatalf("fresh-failed-A expired-B reload sent %d probe request(s), want 0", totalReqs()-before)
	}
	if env4.LocalModels == nil || env4.LocalModels.Marked != 3 || !env4.LocalModels.Unchecked || env4.LocalModels.Provider != "" {
		t.Fatalf("fresh-failed LocalA + expired LocalB local_models = %+v, want {Marked:3 Unchecked:true}", env4.LocalModels)
	}

	a.providers.runtime.mu.Lock()
	a.providers.runtime.provStatus["LocalB"] = providerProbe{key: probeKey(entryLB), state: probeUnreachable, checkedAt: time.Now()}
	a.providers.runtime.mu.Unlock()

	before = totalReqs()
	entryNamedMut("Other").APIKey = "OtherProviderKey5" + strings.Repeat("g", 14)
	writeEntries()
	a.reloadIfChanged()
	_, env5 := readBroadcastPair(t, reader)
	if totalReqs()-before != 0 {
		t.Fatalf("both-fresh-failed reload sent %d probe request(s), want 0", totalReqs()-before)
	}
	if env5.LocalModels == nil || env5.LocalModels.Marked != 3 || env5.LocalModels.Unchecked || env5.LocalModels.Provider != "" {
		t.Fatalf("both fresh-failed local_models = %+v, want {Marked:3 Unchecked:false}", env5.LocalModels)
	}
}
