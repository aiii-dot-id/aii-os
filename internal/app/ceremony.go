package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/tlsfault"
)

type foundingState struct {
	foundingArtifacts
	recovered atomic.Pointer[foundingArtifacts]
}

type foundingArtifacts struct {
	ring0Content  string
	ring0Bundle   []byte
	ring5Content  string
	bootstrapText string

	ring0Why, ring5Why, bootstrapWhy string
	genesisClient                    *genesis.GenesisClient
}

func (f *foundingState) currentFounding() *foundingArtifacts {
	if view := f.recovered.Load(); view != nil {
		return view
	}
	return &f.foundingArtifacts
}

func (a *foundingArtifacts) fetchMissing(ctx context.Context, cfg Config) (limited *genesis.StatusError, retry bool) {
	canRetry := true
	if a.ring0Content == "" {
		logsink.Info("genesis.start", "Fetching RING0 from %s...", cfg.Genesis.ServerURL)
		ring0Result, err := a.genesisClient.FetchRing0()
		if err != nil {
			canRetry = notAnswered(err)
			a.ring0Why = foundingWhy(err)
			logsink.Error("genesis.error", "RING0 fetch failed: %s", tlsfault.ForTheLog(err))
			limited = ring0Limited(err)

		} else {
			a.ring0Why = ""
			a.ring0Content = ring0Result.Content
			a.ring0Bundle = ring0Result.Bundle
			a.genesisClient.SetToken(ring0Result.Token)
			logsink.Info("genesis.end", "RING0 verified (%d bytes)", len(a.ring0Content))
		}

	}
	if a.ring5Content == "" {
		logsink.Info("genesis.start", "Fetching Ring 5 from %s...", cfg.Genesis.FirewallURL)
		ring5Result, manifest, err := a.genesisClient.FetchRing5WithRetirement()
		if err != nil {
			canRetry = canRetry && notAnswered(err)
			a.ring5Why = foundingWhy(err)
			logsink.Error("genesis.error", "Ring 5 fetch failed — dashboard remains available, but birth will refuse: %s", tlsfault.ForTheLog(err))
		} else {
			a.ring5Why = ""
			a.ring5Content = ring5Result.Content
			logsink.Info("genesis.end", "Ring 5 verified (%d bytes), version %s, bundle %s", len(a.ring5Content), manifest.ArtifactVersion, manifest.ArtifactHash)
		}

	}

	if a.ring0Content == "" {
		logsink.Error("genesis.refusal", "Bootstrap fetch SKIPPED — RING0 did not verify, so no genesis token was minted to present. Birth refuses until the RING0 failure above is resolved.")
		return limited, canRetry
	}
	if a.bootstrapText != "" {
		return limited, a.ring5Content == "" && canRetry
	}

	logsink.Info("genesis.start", "Fetching bootstrap packet from %s...", cfg.Genesis.BootstrapURL)
	bootstrapResult, err := a.genesisClient.FetchBootstrap()

	if unusable := genesis.AddressUnusable(err); unusable || tokenRefused(err) {
		if unusable {
			logsink.Warn("genesis.refusal", "the bootstrap packet could not be asked for from the address RING0 came over (%v) — RING0 and the bootstrap packet are staged again with both hosts reached over one address family", err)
		} else {
			logsink.Warn("genesis.refusal", "the bootstrap server refused the genesis token RING0 minted (%v) — RING0 and the bootstrap packet are staged again with both hosts reached over one address family", err)
		}
		for i, family := range foundingFamilies {
			logsink.Info("genesis.start", "Fetching RING0 and the bootstrap packet again over %s alone, attempt %d of %d...", family.name, i+2, foundingAttempts)
			pause := time.NewTimer(foundingBackoff(i + 1))
			select {
			case <-ctx.Done():
				pause.Stop()
				return nil, false
			case <-pause.C:
			}
			pinned := a.genesisClient.OverFamily(family.network)
			ring0Result, serr := pinned.FetchRing0()
			if serr == nil {
				pinned.SetToken(ring0Result.Token)
				if bootstrapResult, serr = pinned.FetchBootstrap(); serr == nil {
					a.ring0Content, a.ring0Bundle, err = ring0Result.Content, ring0Result.Bundle, nil
					break
				}
			}
			if tokenRefused(serr) {
				logsink.Warn("genesis.refusal", "the bootstrap server refused the genesis token fetched over %s as well (%v)", family.name, serr)
				err = serr
				continue
			}
			logsink.Error("genesis.error", "RING0 and the bootstrap packet could not be fetched over %s: %s", family.name, tlsfault.ForTheLog(serr))
			if foundingWhy(serr) != "" {
				err = serr
			}
			limited = ring0Limited(serr)

			if unreachable := new(*url.Error); !errors.As(serr, unreachable) {
				break
			}
		}
	}
	if err != nil {
		a.bootstrapWhy = foundingWhy(err)
		logsink.Error("genesis.error", "Bootstrap fetch FAILED — birth will refuse until the signed packet verifies (operator law: bootstrap births only): %s", tlsfault.ForTheLog(err))
		return limited, limited == nil && canRetry && notAnswered(err)
	}
	a.bootstrapWhy = ""
	a.bootstrapText = bootstrapResult.Content
	logsink.Info("genesis.end", "Bootstrap packet verified (%d bytes)", len(a.bootstrapText))
	return limited, a.ring5Content == "" && canRetry
}

var foundingFamilies = [...]struct{ network, name string }{{"tcp4", "IPv4"}, {"tcp6", "IPv6"}}

const foundingAttempts = 1 + len(foundingFamilies)

func tokenRefused(err error) bool {
	var refused *genesis.StatusError
	return errors.As(err, &refused) && refused.Artifact == "bootstrap" && refused.StatusCode == http.StatusPaymentRequired
}

func ring0Limited(err error) *genesis.StatusError {
	var refused *genesis.StatusError
	if !errors.As(err, &refused) || refused.Artifact != "ring0" || refused.StatusCode != http.StatusTooManyRequests {
		return nil
	}
	logsink.Warn("genesis.refusal", "%s — no further attempt is made in this start", ring0LimitNotice(refused))
	return refused
}

func ring0LimitNotice(limited *genesis.StatusError) string {
	notice := "the genesis server's hourly limit on Ring 0 downloads for this address has answered (HTTP 429)"
	if limited.RetryAfter > 0 {
		notice += fmt.Sprintf(", and says to try again in %s", limited.RetryAfter)
	}
	return notice
}

func (a *App) startFirstboot() (retErr error) {
	logsink.Info("genesis.start", "no identity found — starting the FIRSTBOOT flow")
	cfg := a.configSnapshot()

	release, err := a.claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
	if err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			release()
		}
	}()

	a.seedHomeDocs()

	a.rings = ring.NewManager()
	a.genesisClient = cfg.Genesis.clientForDataDir(a.lifetime(), a.ring5ObservedDir(cfg))
	limited, retry := a.foundingArtifacts.fetchMissing(a.lifetime(), cfg)
	if a.lifetime().Err() != nil {

		return fmt.Errorf("the first boot ended before its dashboard started: %w", errStopping)
	}

	if a.rings == nil {
		a.rings = ring.NewManager()
	}
	a.loadRing5()

	a.promptGate = prompt.NewGate(firstbootRings{a}, 0)

	handler := a.buildFirstbootHandler()
	d, derr := a.newDashboard(handler)
	if derr != nil {
		return fmt.Errorf("dashboard credentials: %w", derr)
	}
	a.dashboard = d
	a.dashboard.SetQuiesceGate(a.gate)
	_, err = a.dashboard.Start(tlsDirFor(cfg))
	if err != nil {

		return fmt.Errorf("dashboard start failed: %w", err)
	}

	fmt.Println("\n=== FIRSTBOOT ===")
	a.printDashboardURLs()
	fmt.Print(a.foundingArtifacts.report(limited, retry))
	if retry {
		initial := a.foundingArtifacts
		a.runBackground(func() { a.foundingState.recoverFounding(a.lifetime(), cfg, initial) })
	}
	return nil
}

func (f *foundingState) recoverFounding(life context.Context, cfg Config, previous foundingArtifacts) {
	longest := ring5Retry(cfg.Genesis)
	for wait := min(ring5RetryFirst, longest); ; wait = min(2*wait, longest) {
		timer := time.NewTimer(wait)
		select {
		case <-life.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		next := previous
		limited, retry := next.fetchMissing(life, cfg)
		if life.Err() != nil {
			return
		}
		f.recovered.Store(&next)
		if !retry {
			logsink.Info("genesis.end", "%s", strings.TrimSpace(next.report(limited, false)))
			return
		}
		previous = next
	}
}

func (a *foundingArtifacts) report(limited *genesis.StatusError, retry bool) string {
	var b strings.Builder
	for _, artifact := range []struct{ name, content string }{
		{"Ring 0", a.ring0Content}, {"Ring 5", a.ring5Content}, {"Bootstrap packet", a.bootstrapText},
	} {
		if artifact.content != "" {
			fmt.Fprintf(&b, "%s: verified ✓\n", artifact.name)
		} else {
			fmt.Fprintf(&b, "%s: NOT verified — birth will fail\n", artifact.name)
		}
	}
	switch {
	case a.bootstrapText != "" && a.ring5Content != "":
		b.WriteString("Open the dashboard to create a new identity.\n")
	case retry:
		b.WriteString("A founding server is unavailable. Setup stays open and will fetch the missing signed artifacts again.\n")
	case limited != nil:
		fmt.Fprintf(&b, "No identity can be born in this run: %s. Starting the runtime again at once only spends more of that limit.\n", ring0LimitNotice(limited))
	case a.foundingFault() != "":
		fmt.Fprintf(&b, "No identity can be born in this run: %s. Starting the runtime again helps once that is mended.\n", a.foundingFault())
	case a.bootstrapText != "":

		b.WriteString("No identity can be born in this run: Ring 5 did not verify, and the log says why. Start the runtime again to fetch it anew.\n")
	default:
		b.WriteString("No identity can be born in this run: the bootstrap packet did not verify, and the log says why. Start the runtime again to fetch it anew.\n")
	}
	return b.String()
}

func (a *App) buildFirstbootHandler() *dashboard.WSHandler {
	return &dashboard.WSHandler{
		Background: a.runBackground,
		Restart:    a.Restart,
		Speaker:    "system",
		GetStats: func() (*dashboard.StatsResponse, error) {
			return &dashboard.StatsResponse{}, nil
		},
		HandleMessage:  a.handleBootstrapMessage,
		SetProvider:    a.setProviderInfo,
		DeleteProvider: a.deleteProvider,

		RepairProvider:       a.repairBrokenProvider,
		RemoveBrokenProvider: a.removeBrokenProvider,
		HandleGenesis:        a.handleGenesis,

		RestoreNew: &dashboard.RestoreNewHooks{Keys: a.continuity.NewMachineKeys, Upload: a.continuity.NewMachineUpload, Restore: a.continuity.NewMachineRestore,
			UploadIdle: a.continuity.NewMachineUploadIdle, Begun: a.continuity.NewMachineBegun, Withdraw: a.continuity.NewMachineWithdraw},

		GetProviders:        a.providerDirectory,
		SignInProvider:      a.SignInProvider,
		CompleteSignIn:      a.CompleteSignIn,
		CancelSignIn:        a.CancelSignIn,
		CancelProfileSignIn: a.CancelProfileSignIn,
		OAuthCallback:       a.OAuthCallback,

		UpdateCheck:    func() (*dashboard.UpdateState, error) { return nil, errUpdatesUnavailable },
		DiscoverModels: a.discoverModels,
	}
}

type firstbootRings struct{ a *App }

func (f firstbootRings) Ring0() string { return f.a.currentFounding().ring0Content }
func (f firstbootRings) Ring5() string { return f.a.currentFounding().ring5Content }
func (f firstbootRings) Ring3() string { return "" }
func (f firstbootRings) Ring4() string { return "" }

func (a *App) handleBootstrapMessage(ctx context.Context, _ string) (string, error) {
	dashboard.ChatNotRecorded(ctx, "create or restore an identity before sending conversation messages")

	return "No identity lives here yet. Fill in the provider, model, API key, and names, then click Birth — the founding conversation begins with the birth.", nil
}

func (a *App) validateBirthProvider(ctx context.Context, req *dashboard.GenesisRequest) (providerEntry, *effectiveCaps, error) {
	bentry, beff, err := a.birthEntry(req.Provider, req.Endpoint, req.Model)
	if err != nil {
		return providerEntry{}, nil, fmt.Errorf("provider registry: %w", err)
	}
	if bentry.Name != "" {
		dashboard.TurnProvider(ctx, bentry.Name)
	}
	models, meta, err := a.discoverMetaForEntry(ctx, bentry, req.APIKey)
	if err != nil {
		return providerEntry{}, nil, fmt.Errorf("provider validation failed (%s): %w", req.Endpoint, err)
	}
	if !modelOffered(models, meta, req.Model) {
		return providerEntry{}, nil, fmt.Errorf("model %q is not offered by %s (%d models offered)", req.Model, req.Endpoint, len(models))
	}

	if discovered, ok := meta[req.Model]; ok {
		window, reserve := discoveredWindow(discovered, bentry, bentry.Name, req.Model)
		if bentry.ContextLength == 0 {
			bentry.ContextLength = window
		}
		if bentry.MaxOutputTokens == 0 {
			bentry.MaxOutputTokens = reserve
		}
	}

	bentry = limitModelWindow(bentry, req.Model, beff)
	if err := validateModelWindow(bentry, req.Model); err != nil {
		return providerEntry{}, nil, fmt.Errorf("provider validation failed: %w", err)
	}
	return resolveOutputAllocation(bentry), beff, nil
}

func (a *App) handleGenesis(ctx context.Context, req *dashboard.GenesisRequest) (string, error) {

	ctx, done := a.untilStopped(ctx)
	defer done()

	a.birthMu.Lock()
	defer a.birthMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	bootCfg := a.configSnapshot()

	if fileExists(bootCfg.Identity.LedgerPath) {
		return "", fmt.Errorf("an identity already exists at %s — restart the runtime to load it (a partial birth needs manual cleanup, not a resubmission)", bootCfg.Identity.LedgerPath)
	}

	if err := a.checkBirthGround(bootCfg); err != nil {
		return "", err
	}

	founding := a.currentFounding()

	if founding.ring0Content == "" {
		if founding.ring0Why != "" {
			return "", fmt.Errorf("RING0 not verified — cannot create identity without a signed constitution (%s)", founding.ring0Why)
		}
		return "", fmt.Errorf("RING0 not verified — cannot create identity without a signed constitution")
	}
	if founding.ring5Content == "" {
		return "", fmt.Errorf("Ring 5 not verified — cannot create identity without the platform security posture (%s)", orReachable(founding.ring5Why, bootCfg.Genesis.FirewallURL))
	}

	if founding.bootstrapText == "" {
		return "", fmt.Errorf("bootstrap packet not verified — birth refused: identities are born only through the bootstrap process (%s)", orReachable(founding.bootstrapWhy, bootCfg.Genesis.BootstrapURL))
	}
	if req.Endpoint == "" || req.Model == "" {
		return "", fmt.Errorf("provider endpoint and model are required")
	}

	bentry, beff, err := a.validateBirthProvider(ctx, req)
	if err != nil {
		return "", err
	}

	bootConfig, terr := a.clientConfigForEntry(beff, bentry, bootCfg.LLM, req.Model, req.APIKey)
	if terr != nil {
		return "", terr
	}
	bootConfig.MaxInputTokens, _ = promptBudgetFor(bentry, promptCeilingFor(bootCfg, bentry, req.Model))
	bootClient := llm.New(&bootConfig)
	bootResp, err := bootClient.Chat(ctx, []llm.Message{{Role: "system", Content: founding.bootstrapText}}, llm.ChatOptions{})

	foundingReason := "founding greeting"
	var refusal *llm.HTTPError
	if errors.As(err, &refusal) && (refusal.StatusCode == http.StatusBadRequest || refusal.StatusCode == http.StatusUnprocessableEntity) &&
		!refusal.AuthFailure() && llm.DialectFor(bootConfig.Provider) == llm.DialectOpenAI {
		logsink.Warn("genesis.refusal", "%s refused the firstboot prompt as the only system message (HTTP %d) — birth makes one more request, the same bytes as the only user message", req.Endpoint, refusal.StatusCode)
		first := err

		if bootResp, err = bootClient.Chat(llm.WithSystemText(ctx, founding.bootstrapText), []llm.Message{{Role: "user", Content: founding.bootstrapText}}, llm.ChatOptions{}); err != nil {
			err = fmt.Errorf("%w — and as the only user message: %v", first, err)
		}
		foundingReason += fmt.Sprintf(" (the founding prompt was sent as the only user message: the provider refused it as the only system message, HTTP %d)", refusal.StatusCode)
	}
	if err == nil && (bootResp == nil || len(bootResp.Choices) == 0) {
		err = fmt.Errorf("empty reply")
	}
	if err != nil {
		return "", fmt.Errorf("the firstboot prompt got no answer from %s: %w", req.Endpoint, err)
	}
	greeting := bootResp.Choices[0].Message.Content
	if strings.TrimSpace(greeting) == "" {
		return "", fmt.Errorf("the firstboot prompt returned an empty answer from %s — there is nothing to be born from (a model that puts its answer in a reasoning field returns exactly this); check the model's output settings and click Birth again", req.Endpoint)
	}
	if fr := bootResp.Choices[0].FinishReason; fr == "length" {
		return "", fmt.Errorf("the firstboot prompt was cut off by the output limit (finish_reason=%q) from %s — a founding record must not be half a sentence; raise the model's max output tokens and click Birth again", fr, req.Endpoint)
	}

	provName, perr := a.upsertBirthProvider(req)
	if perr != nil {
		return "", fmt.Errorf("cannot record the provider that will serve this identity: %w", perr)
	}
	cfg, cerr := a.persistBirthSubstrate(provName, req.Model)
	if cerr != nil {
		return "", cerr
	}

	model := bootResp.ModelID

	result, err := a.birthAtClaimedDatabase(founding, cfg, model, bootConfig.APIKey)
	if err != nil {
		return "", err
	}

	if err := result.Ledger.Close(); err != nil {
		return "", fmt.Errorf("identity created but final ledger durability failed; restart will verify the record before admitting it: %w", err)
	}

	if err := a.startLiveForSwap(); err != nil {
		return "", fmt.Errorf("identity created but startup failed: %w", err)
	}

	a.runBackground(func() { a.pn.PrepareAtBirth(publicNameSettingsOf(a.configSnapshot())) })

	a.swapToLiveDashboard()
	logsink.Info("genesis.end", "genesis complete: identity=%s, handler swapped", result.Fingerprint)

	if _, rerr := a.engine.RecordConversationRef(ctx, string(interaction.Resident), greeting, interaction.Details{Reason: foundingReason}); rerr != nil {
		return greeting, fmt.Errorf("identity created and greeted, but its first words were not recorded — "+
			"the chat replay will not show them: %w", rerr)
	}
	return greeting, nil
}

func (a *App) persistBirthSubstrate(provName, model string) (Config, error) {
	a.cfgMu.Lock()
	cfg, waiting, readErr := a.configAtBirth()
	if readErr != nil {
		a.cfgMu.Unlock()
		return Config{}, readErr
	}
	cfg.LLM.Provider = provName
	cfg.LLM.Model = model
	published, persistErr := saveConfig(&cfg)
	if published {
		*a.cfg = cfg
	}
	a.cfgMu.Unlock()
	if published {
		for _, key := range waiting {
			logsink.Info("config.decision", "%s was changed in config.json while the birth form showed: the dashboard serving this page keeps what it started with, and the change takes effect at the next start", key)
		}
	}
	if persistErr != nil {
		if published {
			return Config{}, fmt.Errorf("substrate pointer was published but directory durability is unconfirmed; birth did not start: %w", persistErr)
		}
		return Config{}, fmt.Errorf("cannot persist the substrate pointer: %w", persistErr)
	}
	return cfg, nil
}

func (a *App) configAtBirth() (cfg Config, waiting []string, err error) {
	started := *a.cfg
	if started.SourcePath == "" {
		return started, nil, nil
	}
	fresh, err := ReadConfig(started.SourcePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return started, nil, nil
	case err != nil:
		return Config{}, nil, fmt.Errorf("%s does not read, and a birth writes the substrate it chose into it, so nothing was born: %w — correct the file and click Birth again", started.SourcePath, err)
	}
	was, now := started.Identity, fresh.Identity
	if was.LedgerPath != now.LedgerPath || was.KeyPath != now.KeyPath || was.DBPath != now.DBPath {
		return Config{}, nil, fmt.Errorf("the identity's paths in %s changed since this program started (identity.ledger_path, key_path or db_path): this program holds %s, and a birth makes the identity only there, so nothing was born — start the program again to use the new paths, then click Birth",
			started.SourcePath, filepath.Dir(was.LedgerPath))
	}
	b, f := started.Dashboard, fresh.Dashboard
	for _, d := range []struct {
		key  string
		same bool
	}{
		{"dashboard.host", b.Host == f.Host},
		{"dashboard.port", b.Port == f.Port},
		{"dashboard.tls", b.TLS == f.TLS},
		{"dashboard.access_token", b.AccessToken == f.AccessToken},
		{"dashboard.require_token", b.RequireToken == f.RequireToken},
		{"dashboard.origin", b.Origin == f.Origin},
		{"dashboard.carried_idle_seconds", b.CarriedIdleSeconds == f.CarriedIdleSeconds},
	} {
		if !d.same {
			waiting = append(waiting, d.key)
		}
	}
	return *fresh, waiting, nil
}

func (a *App) upsertBirthProvider(req *dashboard.GenesisRequest) (string, error) {
	name := req.Provider
	if name == "" {
		if reg, err := a.loadProviders(); err == nil {
			for _, e := range reg.Providers {
				if e.URL == req.Endpoint {
					name = e.Name
					break
				}
			}
		}
	}
	if name == "" {
		if u, err := url.Parse(req.Endpoint); err == nil && u.Host != "" {
			name = u.Host
		} else {
			name = req.Endpoint
		}
	}
	entry, _, err := a.birthEntry(name, req.Endpoint, req.Model)
	if err != nil {
		return "", fmt.Errorf("providers.json: %w", err)
	}
	written := birthWritten(entry, name, req.APIKey)
	if err := a.setProvider(written, false); err != nil {
		return "", fmt.Errorf("providers.json: %w", err)
	}
	if entry.typedOnly && a.cfg != nil {
		if env := a.configSnapshot().LLM.APIKeyEnv; env != "" && blockEnvIsFor(written, env) && providerAPIKey(written, "", "") == "" {
			logsink.Warn("config.decision", "%s", movedBirthKeyLine(name, written.URL, env))
		}
	}
	return name, nil
}

func movedBirthKeyLine(provider, address, env string) string {
	return fmt.Sprintf("provider %q is now at %s, and config.json names the variable %s for the identity's key (llm.api_key_env): from the next start its value is sent there. To send another key, enter it on the provider's card (Settings → Providers); to send none, remove llm.api_key_env from config.json",
		provider, addressOrigin(address), env)
}

func birthWritten(entry providerEntry, name, typedKey string) providerEntry {
	entry.Name, entry.Default = name, true
	yes := true
	entry.Chat = &yes
	if typedKey != "" {
		entry.APIKey = typedKey
	}
	entry.typedOnly = false
	return entry
}

func foundingWhy(err error) string {
	if fault := (*tlsfault.Fault)(nil); errors.As(err, &fault) {
		return fault.Error()
	}

	if old := (*genesis.RuntimeTooOld)(nil); errors.As(err, &old) {
		return old.Error()
	}

	if errors.Is(err, genesis.ErrRing5Superseded) {
		return genesis.ErrRing5Superseded.Error()
	}

	if errors.Is(err, genesis.ErrRing5KeyRevoked) {
		return genesis.ErrRing5KeyRevoked.Error()
	}

	if errors.Is(err, genesis.ErrRing5Observed) {
		return err.Error()
	}
	return ""
}

func (a *foundingArtifacts) foundingFault() string {
	for _, why := range []string{a.ring0Why, a.ring5Why, a.bootstrapWhy} {
		if why != "" {
			return why
		}
	}
	return ""
}

func foundingRefusalNotice(r genesis.Refusal) {
	if r.Fault == nil {
		logsink.Info("genesis.start", "%s, attempt %d of %d: answered under a certificate this machine accepts; the refusal before it no longer holds", r.URL, r.Attempt, r.Attempts)
		return
	}
	again := ""
	if r.Attempt < r.Attempts {
		again = "; it is asked for again"
	}
	logsink.Warn("genesis.error", "%s, attempt %d of %d: %s%s", r.URL, r.Attempt, r.Attempts, tlsfault.ForTheLog(r.Fault), again)
}

func orReachable(why, url string) string {
	if why != "" {
		return why
	}
	return "is " + url + " reachable?"
}

func (a *App) checkBirthGround(cfg Config) error {
	if err := a.continuity.NewMachineRefusesBirth(); err != nil {
		return err
	}
	_, err := a.verifyBirthDatabaseTarget(cfg)
	return err
}

func (a *App) verifyBirthDatabaseTarget(cfg Config) (string, error) {
	if cfg.Identity.DBPath == "" {
		return "", nil
	}
	resolved, err := dbClaimPathFor(cfg.Identity.DBPath)
	if err != nil {
		return "", err
	}
	if a.dbClaim != nil && a.dbClaimPath != "" && resolved != a.dbClaimPath {
		return "", fmt.Errorf("database path %s changed after startup lock was taken (claimed %s, now resolves to %s)", cfg.Identity.DBPath, a.dbClaimPath, resolved)
	}
	return resolved, nil
}

func (a *App) birthAtClaimedDatabase(founding *foundingArtifacts, cfg Config, model, foundingAPIKey string) (*genesis.BirthResult, error) {
	dbPath, err := a.verifyBirthDatabaseTarget(cfg)
	if err != nil {
		return nil, err
	}
	return genesis.Birth(&genesis.BirthConfig{
		Ring0Bundle: founding.ring0Bundle,
		Root:        founding.genesisClient.Root(),
		KeyPath:     cfg.Identity.KeyPath,
		LedgerPath:  cfg.Identity.LedgerPath,
		DBPath:      dbPath,
		ModelID:     model,

		Held: a.heldSecretsForBirth(foundingAPIKey),
	})
}
