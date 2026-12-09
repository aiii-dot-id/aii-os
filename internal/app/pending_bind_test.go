package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/publicname"
	"github.com/aiii-dot-id/aii-os/internal/publicname/publicnametest"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestDashboardBindRetrySecondsConfigValidationAndInForce(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	bad := map[string]any{
		"dashboard": map[string]any{
			"host":               "127.0.0.1",
			"port":               8180,
			"bind_retry_seconds": -1,
		},
	}
	raw, _ := json.Marshal(bad)
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(cfgPath); err == nil || !strings.Contains(err.Error(), "dashboard.bind_retry_seconds") {
		t.Fatalf("negative bind_retry_seconds: got err=%v, want refusal naming dashboard.bind_retry_seconds", err)
	}

	good := map[string]any{
		"dashboard": map[string]any{
			"host":               "127.0.0.1",
			"port":               8180,
			"bind_retry_seconds": 12,
		},
	}
	raw, _ = json.Marshal(good)
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig valid bind_retry_seconds: %v", err)
	}
	if cfg.Dashboard.BindRetrySeconds != 12 {
		t.Fatalf("BindRetrySeconds = %d, want 12", cfg.Dashboard.BindRetrySeconds)
	}
	found := false
	for _, row := range cfg.Dashboard.inForce() {
		if row.Key == "dashboard.bind_retry_seconds" {
			found = true
			if row.Value != "12 seconds" || !row.Set {
				t.Fatalf("inForce row = %+v, want 12 seconds / set=true", row)
			}
		}
	}
	if !found {
		t.Fatal("dashboard.bind_retry_seconds missing from inForce()")
	}
}

func TestSafeBootStartsOnLoopbackWhenNetworkAddressIsUnavailable(t *testing.T) {

	dir, keyPath, ledgerPath, dbPath := recordedBy(t, "LoopSafe", nil)
	cfg := safebootConfig(t, dir, "LoopSafe", keyPath, ledgerPath, dbPath)
	cfg.Dashboard.Host = "192.0.2.10"
	cfg.Dashboard.Port = 0
	cfg.Dashboard.TLS = false
	cfg.Dashboard.BindRetrySeconds = 1
	a := New(cfg)

	if err := a.startSafeBoot(safeRing5, "loopback-first test"); err != nil {
		t.Fatalf("startSafeBoot with unassigned network address failed: %v", err)
	}
	defer stopApp(t, a)

	pending := a.dashboard.PendingBindAddr()
	if !strings.HasPrefix(pending, "192.0.2.10:") {
		t.Fatalf("PendingBindAddr = %q, want prefix 192.0.2.10:", pending)
	}
	if got := a.dashboard.AddressURL(); got != "" {
		t.Fatalf("AddressURL while pending = %q, want empty", got)
	}
	st := a.configState()
	if st.Dashboard.PendingAddr != pending {
		t.Fatalf("DashboardState.PendingAddr = %q, want %q", st.Dashboard.PendingAddr, pending)
	}

	resp, err := http.Get(a.dashboard.LocalURL() + "/")
	if err != nil {
		t.Fatalf("GET loopback in SAFE failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET loopback in SAFE status = %d, want 200", resp.StatusCode)
	}

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	a.printDashboardURLs()
	w.Close()
	os.Stdout = oldStdout
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	r.Close()
	out := buf.String()
	if !strings.Contains(out, a.dashboard.LocalURL()) || !strings.Contains(out, "waiting for this address to appear") {
		t.Fatalf("printDashboardURLs output while pending:\n%s", out)
	}
}

func TestPendingBindWithHeldPublicNamePreWireAndRefreshOnLiveAndSafeBoot(t *testing.T) {

	dir := t.TempDir()
	pub := &publicnametest.Publisher{Zone: "example.test"}
	var managers []*publicnametest.Manager
	seedCfg := birthNamed(t, dir)
	seedApp := bootNamed(t, seedCfg, pub, &managers)
	st, err := seedApp.pn.Claim()
	if err != nil {
		stopApp(t, seedApp)
		t.Fatalf("seed Claim: %v", err)
	}
	waitStatus(t, seedApp, publicname.StatusIssued)
	claimedName := st.Name
	if claimedName == "" {
		stopApp(t, seedApp)
		t.Fatal("seed Claim returned empty name")
	}
	stopApp(t, seedApp)

	t.Run("pre_wire_state_never_offers_claim_for_held_name", func(t *testing.T) {
		stDB, err := store.New(seedCfg.Identity.DBPath)
		if err != nil {
			t.Fatalf("open seeded store: %v", err)
		}
		defer stDB.Close()
		cfg := *seedCfg
		a := New(&cfg)
		a.store = stDB
		got := a.pn.State()
		if got.CanClaim || got.Name != claimedName {
			t.Fatalf("pre-Wire pn.State() = %+v, want CanClaim=false Name=%q", got, claimedName)
		}
	})

	dialAuthedLoopWS := func(t *testing.T, a *App) *websocket.Conn {
		t.Helper()
		base := a.dashboard.LocalURL()
		u, err := url.Parse(base)
		if err != nil {
			t.Fatalf("parse loopback url %q: %v", base, err)
		}
		header := http.Header{"Origin": []string{"http://" + u.Host}}
		var pageKey string
		if a.dashboard.AccessTokenRequired() {
			tok := a.dashboardToken()
			if tok == "" {
				t.Fatal("dashboard requires token but dashboardToken() is empty")
			}
			client := signedIn(t, base+"/", tok)
			pageKey = client.Transport.(*pageKeyed).pageKey()
			for _, c := range client.Jar.Cookies(u) {
				header.Add("Cookie", c.String())
			}
		}
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dcancel()
		conn, _, err := websocket.Dial(dctx, "ws://"+u.Host+"/ws?interaction_version=1", &websocket.DialOptions{HTTPHeader: header})
		if err != nil {
			t.Fatalf("ws dial loopback %s: %v", u.Host, err)
		}
		t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })
		if pageKey != "" {
			if err := conn.Write(dctx, websocket.MessageText, []byte(`{"type":"hello","page_key":"`+pageKey+`"}`)); err != nil {
				t.Fatalf("ws hello: %v", err)
			}
		}
		return conn
	}

	readNextConfig := func(t *testing.T, conn *websocket.Conn, wantName string) *dashboard.ConfigState {
		t.Helper()
		rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer rcancel()
		for {
			var msg dashboard.ServerMessage
			if err := wsjson.Read(rctx, conn, &msg); err != nil {
				t.Fatalf("read ws config frame: %v", err)
			}
			if msg.Type != "config" || msg.Config == nil {
				continue
			}
			pn := msg.Config.PublicName
			if pn.Status == publicname.StatusNone && pn.CanClaim {
				t.Fatalf("received bogus pre-Wire config frame offering Claim for held name %q: %+v", wantName, pn)
			}
			return msg.Config
		}
	}

	collectUntilWired := func(t *testing.T, conn *websocket.Conn, wantName string) *dashboard.ConfigState {
		t.Helper()
		rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer rcancel()
		for {
			var msg dashboard.ServerMessage
			if err := wsjson.Read(rctx, conn, &msg); err != nil {
				t.Fatalf("read ws config waiting for wired public name %q: %v", wantName, err)
			}
			if msg.Type != "config" || msg.Config == nil {
				continue
			}
			pn := msg.Config.PublicName
			if pn.Status == publicname.StatusNone && pn.CanClaim {
				t.Fatalf("received bogus pre-Wire config frame offering Claim for held name %q: %+v", wantName, pn)
			}
			if pn.Name == wantName && !pn.CanClaim && pn.Status != publicname.StatusNone {
				return msg.Config
			}
		}
	}

	for _, mode := range []string{"live", "safe"} {
		t.Run(mode, func(t *testing.T) {
			cfg := *seedCfg
			cfg.Dashboard.Host = "192.0.2.10"
			cfg.Dashboard.Port = 0
			cfg.Dashboard.TLS = false
			cfg.Dashboard.BindRetrySeconds = 1

			a := New(&cfg)
			slowPub := &publicnametest.BlockingAll{Publisher: &publicnametest.Publisher{Zone: "example.test"}}
			var bootMgrs []*publicnametest.Manager
			a.pn.NewPublisher = func(publicname.Settings) (publicname.NamePublisher, error) { return slowPub, nil }
			a.pn.NewCertManager = publicnametest.Holding[publicname.CertificateManager](&bootMgrs, false)

			var conn *websocket.Conn
			a.beforePublicNameWire = func() {
				conn = dialAuthedLoopWS(t, a)
				qctx, qcancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer qcancel()
				if err := wsjson.Write(qctx, conn, dashboard.ClientMessage{Type: "query", Query: "config", RequestID: "pre-wire"}); err != nil {
					t.Fatalf("pre-Wire query config: %v", err)
				}
				pre := readNextConfig(t, conn, claimedName)
				if pre.PublicName.CanClaim || pre.PublicName.Name != claimedName {
					t.Fatalf("pre-Wire config query = %+v, want CanClaim=false Name=%q", pre.PublicName, claimedName)
				}
			}

			bootStart := time.Now()
			if mode == "live" {
				if err := startLiveForTest(a); err != nil {
					stopApp(t, a)
					t.Fatalf("startLiveForTest: %v", err)
				}
			} else {
				if err := a.startSafeBoot(safeRing5, "held-name-safe-test"); err != nil {
					stopApp(t, a)
					t.Fatalf("startSafeBoot: %v", err)
				}
				if a.live.Load() {
					stopApp(t, a)
					t.Fatal("SAFE boot unexpectedly set a.live=true")
				}
			}
			defer stopApp(t, a)
			if conn == nil {
				t.Fatal("beforePublicNameWire did not run")
			}

			cfgFrame := collectUntilWired(t, conn, claimedName)
			if !strings.HasPrefix(cfgFrame.Dashboard.PendingAddr, "192.0.2.10:") {
				t.Fatalf("pushed config frame missing PendingAddr: %+v", cfgFrame.Dashboard)
			}
			if mode == "live" && cfgFrame.PublicName.Status != publicname.StatusIssued {
				t.Fatalf("live wired status = %q, want %q", cfgFrame.PublicName.Status, publicname.StatusIssued)
			}
			if mode == "safe" && cfgFrame.PublicName.Status != publicname.StatusHeld {
				t.Fatalf("safe wired status = %q, want %q", cfgFrame.PublicName.Status, publicname.StatusHeld)
			}
			if elapsed := time.Since(bootStart); elapsed > 5*time.Second {
				t.Fatalf("wired held-name refresh took %v (blocked on slow network?)", elapsed)
			}
		})
	}
}

func TestPublicNameStateFailClosedOnReadErrorAndFailedManagerAfterClaim(t *testing.T) {
	t.Run("confirmed_empty_allows_claim_vs_nil_and_read_error_fail_closed", func(t *testing.T) {
		dir := t.TempDir()
		cfg := birthNamed(t, dir)
		a := New(cfg)

		if nilSt := a.pn.State(); nilSt.CanClaim {
			t.Fatalf("nil store: State() = %+v, want CanClaim=false", nilSt)
		}

		stDB, err := store.New(cfg.Identity.DBPath)
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		a.store = stDB

		empty := a.pn.State()
		if !empty.CanClaim || empty.Name != "" {
			stDB.Close()
			t.Fatalf("confirmed empty store: State() = %+v, want CanClaim=true Name=\"\"", empty)
		}

		if err := stDB.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
		unreadable := a.pn.State()
		if unreadable.CanClaim {
			t.Fatalf("unreadable store: State() = %+v, want CanClaim=false", unreadable)
		}
	})

	t.Run("recorded_claim_with_failed_manager_disables_claim", func(t *testing.T) {
		dir := t.TempDir()
		pub := &publicnametest.Publisher{Zone: "example.test"}
		cfg := birthNamed(t, dir)
		a := New(cfg)
		a.pn.NewPublisher = func(publicname.Settings) (publicname.NamePublisher, error) { return pub, nil }
		a.pn.NewCertManager = publicnametest.FailingManagers[publicname.CertificateManager](
			errors.New("injected manager initialization failure"),
		)
		if err := startLiveForTest(a); err != nil {
			t.Fatalf("startLiveForTest: %v", err)
		}
		defer stopApp(t, a)

		before := a.pn.State()
		if !before.CanClaim {
			t.Fatalf("initial empty boot State() = %+v, want CanClaim=true", before)
		}

		claimSt, err := a.pn.Claim()
		if err == nil {
			t.Fatal("Claim unexpectedly succeeded despite NewCertManager failure")
		}
		pn, ok, perr := a.store.PublicName()
		if perr != nil || !ok || pn.Name == "" {
			t.Fatalf("store.PublicName() after Claim = %+v ok=%v err=%v", pn, ok, perr)
		}
		if claimSt.CanClaim || claimSt.Name != pn.Name {
			t.Fatalf("State returned by failed-manager Claim = %+v, want CanClaim=false Name=%q", claimSt, pn.Name)
		}
		after := a.pn.State()
		if after.CanClaim || after.Name != pn.Name {
			t.Fatalf("subsequent State() after recorded Claim with failed manager = %+v, want CanClaim=false Name=%q", after, pn.Name)
		}
	})
}

func TestAbortedLiveBootDiscardsDirtyPendingBindHoldWithoutBroadcast(t *testing.T) {
	dir := t.TempDir()
	cfg := birthNamed(t, dir)
	cfg.Dashboard.Host = "192.0.2.10"
	cfg.Dashboard.Port = 0
	cfg.Dashboard.TLS = false
	cfg.Dashboard.BindRetrySeconds = 1

	cfg.Agency.RhythmSeconds = -1

	a := New(cfg)
	var pullsAfterHold atomic.Int32

	d := dashboard.New("127.0.0.1", 0, &dashboard.WSHandler{
		GetConfig: func() *dashboard.ConfigState {
			if a.projectsPush != nil {
				pullsAfterHold.Add(1)
			}
			return &dashboard.ConfigState{}
		},
	})
	if _, err := d.Start(""); err != nil {
		t.Fatalf("pre-start dashboard: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(ctx)
	}()

	d.HoldPendingConfigBroadcast()
	d.MarkPendingConfigDirtyForTest()
	a.dashboard = d

	err := startLiveForTest(a)
	if err == nil {
		stopApp(t, a)
		t.Fatal("startLiveForTest unexpectedly succeeded despite invalid RhythmSeconds")
	}
	if !strings.Contains(err.Error(), "arm cognitive rhythm") {
		t.Fatalf("aborted boot error = %v, want wireCognitive arm cognitive rhythm failure", err)
	}
	if got := pullsAfterHold.Load(); got != 0 {
		t.Fatalf("aborted live boot flushed %d config broadcasts from dirty hold, want 0 (boot err=%v)", got, err)
	}

	a.closeLiveResources()
	if st := a.pn.State(); st.CanClaim {
		t.Fatalf("pn.State() after closeLiveResources cleared store = %+v, want CanClaim=false", st)
	}
	d.MarkPendingConfigDirtyForTest()
	if got := pullsAfterHold.Load(); got != 0 {
		t.Fatalf("post-abort teardown retry invoked aborted boot GetConfig %d times, want 0", got)
	}

	var replacementPulls atomic.Int32
	d.SwapHandler(&dashboard.WSHandler{
		GetConfig: func() *dashboard.ConfigState {
			replacementPulls.Add(1)
			return &dashboard.ConfigState{}
		},
	})
	d.ReleasePendingConfigBroadcast(true)
	if got := pullsAfterHold.Load(); got != 0 {
		t.Fatalf("aborted handler GetConfig was called %d times after swap, want 0", got)
	}
	if got := replacementPulls.Load(); got != 1 {
		t.Fatalf("replacement handler GetConfig was called %d times on release, want 1", got)
	}
}

func dialAuthedLoopWSForTest(t *testing.T, a *App) *websocket.Conn {
	t.Helper()
	base := a.dashboard.LocalURL()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse loopback url %q: %v", base, err)
	}
	header := http.Header{"Origin": []string{"http://" + u.Host}}
	var pageKey string
	if a.dashboard.AccessTokenRequired() {
		tok := a.dashboardToken()
		if tok == "" {
			t.Fatal("dashboard requires token but dashboardToken() is empty")
		}
		client := signedIn(t, base+"/", tok)
		pageKey = client.Transport.(*pageKeyed).pageKey()
		for _, c := range client.Jar.Cookies(u) {
			header.Add("Cookie", c.String())
		}
	}
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	conn, _, err := websocket.Dial(dctx, "ws://"+u.Host+"/ws?interaction_version=1", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("ws dial loopback %s: %v", u.Host, err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })
	if pageKey != "" {
		if err := conn.Write(dctx, websocket.MessageText, []byte(`{"type":"hello","page_key":"`+pageKey+`"}`)); err != nil {
			t.Fatalf("ws hello: %v", err)
		}
	}

	for {
		var msg dashboard.ServerMessage
		if err := wsjson.Read(dctx, conn, &msg); err != nil {
			t.Fatalf("wait initial ws status frame: %v", err)
		}
		if msg.Type == "status" {
			return conn
		}
	}
}

func readFirstTransitionConfigFrame(t *testing.T, conn *websocket.Conn, wantHost string) *dashboard.ConfigState {
	t.Helper()
	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer rcancel()
	for {
		var msg dashboard.ServerMessage
		if err := wsjson.Read(rctx, conn, &msg); err != nil {
			t.Fatalf("wait for live transition config frame: %v", err)
		}
		if msg.Type != "config" || msg.Config == nil {
			continue
		}
		got := msg.Config
		if got.Dashboard.Host != wantHost || !strings.HasPrefix(got.Dashboard.PendingAddr, wantHost+":") || len(got.Dashboard.Settings) == 0 {
			t.Fatalf("first broadcast config frame after FIRSTBOOT transition was not a full live Settings frame (got Host=%q PendingAddr=%q Settings=%d, want Host=%q PendingAddr=%s:* Settings>0)",
				got.Dashboard.Host, got.Dashboard.PendingAddr, len(got.Dashboard.Settings), wantHost, wantHost)
		}
		return got
	}
}

func TestFirstbootTransitionsDeliverFirstFullSettingsFrameAfterLiveHandlerSwap(t *testing.T) {
	const wantHost = "192.0.2.10"

	t.Run("birth", func(t *testing.T) {
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
			case "/v1/chat/completions":
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Hello there."},"finish_reason":"stop"}]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer provider.Close()

		a := birthApp(t, providerEntry{
			Name: "Local", APIType: "openai", URL: provider.URL + "/v1",
			APIKey: "stored-birth-key", DefaultModel: "birth-model", Default: true,
		})
		a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true}
		a.cfg.Certificate.ServerURL = "none"
		a.cfg.Dashboard.Host = wantHost
		a.cfg.Dashboard.Port = 0
		a.cfg.Dashboard.TLS = false
		a.cfg.Dashboard.BindRetrySeconds = 1
		if _, err := saveConfig(a.cfg); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a)

		d := startFirstbootDashboardForTest(t, a)
		conn := dialAuthedLoopWSForTest(t, a)
		a.beforePublicNameWire = func() {
			d.MarkPendingConfigDirtyForTest()
		}

		if _, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{
			Provider: "Local", Endpoint: provider.URL + "/v1", Model: "birth-model",
		}); err != nil {
			t.Fatalf("handleGenesis: %v", err)
		}
		readFirstTransitionConfigFrame(t, conn, wantHost)
	})

	t.Run("new_machine_restore", func(t *testing.T) {
		left := oldMachine(t)
		a, _ := blankMachine(t)
		a.cfg.Certificate.ServerURL = "none"
		a.cfg.Dashboard.Host = wantHost
		a.cfg.Dashboard.Port = 0
		a.cfg.Dashboard.TLS = false
		a.cfg.Dashboard.BindRetrySeconds = 1
		if _, err := saveConfig(a.cfg); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a)

		d := startFirstbootDashboardForTest(t, a)
		conn := dialAuthedLoopWSForTest(t, a)

		if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
			t.Fatalf("NewMachineKeys: %v", err)
		}
		if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
			t.Fatalf("NewMachineUpload: %v", err)
		}
		a.beforePublicNameWire = func() {
			d.MarkPendingConfigDirtyForTest()
		}
		done, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
		if err != nil || done.RestoredTo != left.through || !a.live.Load() {
			t.Fatalf("NewMachineRestore: done=%+v err=%v live=%v", done, err, a.live.Load())
		}
		readFirstTransitionConfigFrame(t, conn, wantHost)
	})

	t.Run("new_machine_restore_safe", func(t *testing.T) {
		left := oldMachine(t)
		dir := t.TempDir()
		cfg := safebootConfig(t, dir, "New", filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db"))
		cfg.LLM = LLMConfig{Provider: "an-entry-that-is-not-there", Model: "m"}
		cfg.Certificate.ServerURL = "none"
		cfg.Dashboard.Host = wantHost
		cfg.Dashboard.Port = 0
		cfg.Dashboard.TLS = false
		cfg.Dashboard.BindRetrySeconds = 1
		a := New(cfg)
		if _, err := saveConfig(a.cfg); err != nil {
			t.Fatal(err)
		}
		defer stopApp(t, a)

		d := startFirstbootDashboardForTest(t, a)
		conn := dialAuthedLoopWSForTest(t, a)

		if _, err := a.continuity.NewMachineKeys(left.escrowFile, []byte(newMachinePass)); err != nil {
			t.Fatalf("NewMachineKeys: %v", err)
		}
		if err := a.continuity.NewMachineUpload(left.snapshotName, "", bytes.NewReader(left.snapshotBytes)); err != nil {
			t.Fatalf("NewMachineUpload: %v", err)
		}
		a.beforePublicNameWire = func() {
			d.MarkPendingConfigDirtyForTest()
		}
		_, err := a.continuity.NewMachineRestore(t.Context(), left.snapshotName, nil)
		if err == nil || !strings.Contains(err.Error(), "stopped in SAFE") {
			t.Fatalf("NewMachineRestore safe: got err=%v, want stopped in SAFE", err)
		}
		readFirstTransitionConfigFrame(t, conn, wantHost)
	})
}

func TestDelayedBindAutoClaimHonorsReloadedCertificateSettings(t *testing.T) {
	const wantHost = "192.0.2.19"

	runCase := func(t *testing.T, startTLS bool, mutateBeforeRecovery func(*Config)) (int32, bool) {
		t.Helper()
		dir := t.TempDir()
		cfg := birthNamed(t, dir)
		cfg.Dashboard.Host = wantHost
		cfg.Dashboard.Port = 0
		cfg.Dashboard.TLS = startTLS
		cfg.Dashboard.BindRetrySeconds = 1
		cfg.Certificate.ServerURL = "https://certs.example.test"
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}

		a := New(cfg)
		pub := &publicnametest.Publisher{Zone: "example.test"}
		a.pn.NewPublisher = func(publicname.Settings) (publicname.NamePublisher, error) { return pub, nil }
		a.pn.NewCertManager = publicnametest.Managers[publicname.CertificateManager](nil)

		var allowBind atomic.Bool
		d, err := a.newDashboard(a.buildLiveHandler())
		if err != nil {
			t.Fatalf("newDashboard: %v", err)
		}
		d.SetBindRetryInterval(15 * time.Millisecond)
		a.dashboard = d
		d.SetQuiesceGate(a.gate)
		if _, err := d.StartWithListen(tlsDirFor(*cfg), func(network, address string) (net.Listener, error) {
			if strings.HasPrefix(address, wantHost+":") {
				if !allowBind.Load() {
					return nil, &net.OpError{Op: "listen", Net: network, Err: dashboard.AddrNotAvailableErrorForTest()}
				}
				return net.Listen(network, "127.0.0.1:0")
			}
			return net.Listen(network, address)
		}); err != nil {
			t.Fatalf("dashboard StartWithListen: %v", err)
		}
		defer stopApp(t, a)

		done := make(chan struct{})
		var doneOnce sync.Once
		prevStep := startNameStep
		startNameStep = func() { doneOnce.Do(func() { close(done) }) }
		t.Cleanup(func() { startNameStep = prevStep })

		if err := startLiveForTest(a); err != nil {
			t.Fatalf("startLiveForTest: %v", err)
		}
		if a.dashboard.PendingBindAddr() == "" {
			t.Fatal("expected pending bind before recovery")
		}
		if got := int32(pub.ClaimCount()); got != 0 {
			t.Fatalf("Claim called %d times while bind was still pending, want 0", got)
		}

		if mutateBeforeRecovery != nil {
			updated := a.configSnapshot()
			mutateBeforeRecovery(&updated)
			if _, err := saveConfig(&updated); err != nil {
				t.Fatalf("save updated config: %v", err)
			}
			a.reload(true)
			got := a.configSnapshot()
			if got.Certificate.ServerURL != updated.Certificate.ServerURL || got.Dashboard.Host != updated.Dashboard.Host || got.Dashboard.TLS != updated.Dashboard.TLS {
				t.Fatalf("post-reload snapshot mismatch: got cert.server_url=%q host=%q tls=%v, want %q %q %v",
					got.Certificate.ServerURL, got.Dashboard.Host, got.Dashboard.TLS,
					updated.Certificate.ServerURL, updated.Dashboard.Host, updated.Dashboard.TLS)
			}
			t.Logf("post-reload snapshot: cert.server_url=%q dashboard.host=%q dashboard.tls=%v serving.host=%q serving.scheme=%q",
				got.Certificate.ServerURL, got.Dashboard.Host, got.Dashboard.TLS, a.dashboard.BindHost(), a.dashboard.Scheme())
		}

		allowBind.Store(true)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for delayed public-name callback after bind recovery")
		}
		_, hasName, perr := a.store.PublicName()
		if perr != nil {
			t.Fatalf("store.PublicName(): %v", perr)
		}
		return int32(pub.ClaimCount()), hasName
	}

	t.Run("declined_before_recovery_makes_zero_claims", func(t *testing.T) {
		claims, hasName := runCase(t, true, func(c *Config) {
			c.Certificate.ServerURL = "none"
		})
		if claims != 0 || hasName {
			t.Fatalf("delayed AutoClaim after reload server_url=none: claimCalls=%d hasName=%v, want 0 and false", claims, hasName)
		}
	})

	t.Run("enabled_through_recovery_claims_once", func(t *testing.T) {
		claims, hasName := runCase(t, true, nil)
		if claims != 1 || !hasName {
			t.Fatalf("delayed AutoClaim with service enabled: claimCalls=%d hasName=%v, want 1 and true", claims, hasName)
		}
	})

	t.Run("plain_http_listener_with_tls_saved_for_next_boot_makes_zero_claims", func(t *testing.T) {
		claims, hasName := runCase(t, false, func(c *Config) {
			c.Dashboard.TLS = true
		})
		if claims != 0 || hasName {
			t.Fatalf("plain HTTP serving listener with next-boot TLS=true: claimCalls=%d hasName=%v, want 0 and false", claims, hasName)
		}
	})

	t.Run("tls_network_listener_with_loopback_and_tls_off_saved_for_next_boot_still_claims", func(t *testing.T) {
		claims, hasName := runCase(t, true, func(c *Config) {
			c.Dashboard.Host = "127.0.0.1"
			c.Dashboard.TLS = false
		})
		if claims != 1 || !hasName {
			t.Fatalf("TLS network serving listener with next-boot loopback/TLS=false: claimCalls=%d hasName=%v, want 1 and true", claims, hasName)
		}
	})
}
