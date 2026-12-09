package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func setProviderAPIKey(name, apiKey string) func(*providerRegistry) error {
	return func(reg *providerRegistry) error {
		for i := range reg.Providers {
			if reg.Providers[i].Name == name {
				reg.Providers[i].APIKey = apiKey
				return nil
			}
		}
		return fmt.Errorf("provider %q not found", name)
	}
}

func isSecretHeld(t *testing.T, a *App, secret string) bool {
	t.Helper()
	removed, _, err := secretscreen.Find(ledger.EventExperienceCreate, []byte(`{"id":"e1","content":"leaked `+secret+`."}`), a.heldSecrets())
	return err == nil && len(removed) == 1 && removed[0].Kind == secretscreen.KindHeld
}

func failoverGen(a *App) uint64 {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	return a.failover.gen
}

func TestNewerNonResetProviderEditCarriesEarlierSkippedFailoverReset(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
	beta := newFakeProvider(t, "B", "fake-b")
	gamma := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, first, []*fakeProvider{beta, gamma}, listing(beta))
	ensureSaveableFailoverHostConfig(t, app)
	app.failoverMoved(app.configSnapshot(), true)

	failingTurn(t, app, "first question")
	operatorTurn(t, app, "second question")
	if inUse := app.failoverInUse(); inUse == nil || inUse.entry.Name != "B" {
		t.Fatalf("rig: expected live failover inUse=B before edits, got %v", inUse != nil)
	}

	keyC2 := "FailoverOrderCarriedResetC2" + strings.Repeat("c", 14)
	arrived, letGo := holdAppFailoverStep(app, "before-apply")
	save1 := startGuardedSave(t, "first settings save", letGo, func() error {
		_, err := app.applyConfigChange(map[string]any{
			"llm.failover": []any{map[string]any{"provider": gamma.name, "model": gamma.model}},
		})
		return err
	})
	arrivedTimer := time.NewTimer(30 * time.Second)
	select {
	case <-arrived:
		arrivedTimer.Stop()
	case <-save1.done:
		arrivedTimer.Stop()
		t.Fatalf("first settings save ended before pausing at failoverStep: %v", save1.err)
	case <-arrivedTimer.C:
		t.Fatal("first settings save never reached failoverStep")
	}

	edit2 := startGuardedSave(t, "non-primary provider edit", letGo, func() error {
		return app.changeProviders("C", setProviderAPIKey("C", keyC2))
	})
	edit2Err, edit2Exited := edit2.wait(5 * time.Second)
	if !edit2Exited {
		t.Fatal("inconclusive interleaving: provider edit did not finish while first save was paused at failoverStep")
	}
	if edit2Err != nil {
		t.Fatalf("provider edit failed: %v", edit2Err)
	}

	if inUse := app.failoverInUse(); inUse != nil {
		t.Errorf("newer non-reset provider edit dropped earlier pending reset: inUse still set (provider=%q)", inUse.entry.Name)
	}
	if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"C"}) {
		t.Errorf("before release, failoverListed mismatch: got names=%v (count=%d), want [C]", got, len(got))
	}
	if !isSecretHeld(t, app, keyC2) {
		t.Errorf("before release, updated provider C key was not held in heldSecrets()")
	}

	letGo()
	save1Err, save1Exited := save1.wait(30 * time.Second)
	if !save1Exited {
		t.Fatal("first settings save did not finish within 30s after release")
	}
	if save1Err != nil {
		t.Fatalf("first settings save returned error: %v", save1Err)
	}
	if inUse := app.failoverInUse(); inUse != nil {
		t.Errorf("after release, inUse unexpectedly non-nil (provider=%q)", inUse.entry.Name)
	}
	if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"C"}) {
		t.Errorf("after release, failoverListed mismatch: got names=%v (count=%d), want [C]", got, len(got))
	}
	if !isSecretHeld(t, app, keyC2) {
		t.Errorf("after release, updated provider C key was lost from heldSecrets()")
	}
}

func TestOlderResetThenFallbackThenNewerNonResetEditPreservesFallbackAndNotice(t *testing.T) {
	first := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
	beta := newFakeProvider(t, "B", "fake-b")
	gamma := newFakeProvider(t, "C", "fake-c")
	app := failoverHost(t, first, []*fakeProvider{beta, gamma}, listing(beta))
	ensureSaveableFailoverHostConfig(t, app)
	app.failoverMoved(app.configSnapshot(), true)

	if _, err := app.applyConfigChange(map[string]any{
		"llm.failover": []any{map[string]any{"provider": gamma.name, "model": gamma.model}},
	}); err != nil {
		t.Fatalf("settings save failed: %v", err)
	}

	keyC2 := "FailoverOrderPreserveNoticeC2" + strings.Repeat("d", 14)
	arrived, letGo := holdAppFailoverStep(app, "before-apply")
	edit2 := startGuardedSave(t, "non-primary provider edit", letGo, func() error {
		return app.changeProviders("C", setProviderAPIKey("C", keyC2))
	})
	arrivedTimer := time.NewTimer(30 * time.Second)
	select {
	case <-arrived:
		arrivedTimer.Stop()
	case <-edit2.done:
		arrivedTimer.Stop()
		t.Fatalf("provider edit ended before pausing at failoverStep: %v", edit2.err)
	case <-arrivedTimer.C:
		t.Fatal("provider edit never reached failoverStep")
	}

	failingTurn(t, app, "first question")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := app.acquireTurn(ctx); err != nil {
		t.Fatalf("acquire turn for settle: %v", err)
	}
	app.failoverSettle(ctx, app.configSnapshot())
	app.releaseTurn()

	wantModel := modelNamed(gamma.model, gamma.name)
	if inUse := app.failoverInUse(); inUse == nil || inUse.entry.Name != "C" {
		t.Fatalf("rig: expected failoverInUse=C before releasing edit2")
	}
	saidBefore := app.failoverSaid(wantModel)
	if saidBefore == "" {
		t.Fatalf("rig: expected non-empty pending failover notice for %q before releasing edit2", wantModel)
	}

	letGo()
	edit2Err, edit2Exited := edit2.wait(30 * time.Second)
	if !edit2Exited {
		t.Fatal("provider edit did not finish within 30s after release")
	}
	if edit2Err != nil {
		t.Fatalf("provider edit returned error: %v", edit2Err)
	}

	if inUse := app.failoverInUse(); inUse == nil || inUse.entry.Name != "C" {
		t.Errorf("newer non-reset provider edit cleared active fallback C")
	}
	if saidAfter := app.failoverSaid(wantModel); saidAfter != saidBefore || saidAfter == "" {
		t.Errorf("newer non-reset provider edit cleared or altered pending failover notice (present=%v)", saidAfter != "")
	}
	if !isSecretHeld(t, app, keyC2) {
		t.Errorf("newer non-reset provider edit did not place updated keyC2 in heldSecrets()")
	}

	operatorTurn(t, app, "second question")
	if gamma.turnSaying("second question") == "" {
		t.Errorf("second question did not answer on preserved fallback C (A turns=%d, B heard=%d, C turns=%d)",
			len(first.turnBodies()), beta.heard(), len(gamma.turnBodies()))
	}
	if beta.heard() != 0 {
		t.Errorf("superseded failover B heard %d request(s)", beta.heard())
	}
}

func TestStaleProviderEditDoesNotRevertNewerFailoverList(t *testing.T) {
	dir := t.TempDir()
	keyB1 := "FailoverCrossDoorBeta1" + strings.Repeat("b", 14)
	keyB2 := "FailoverCrossDoorBeta2" + strings.Repeat("e", 14)
	keyC := "FailoverCrossDoorGamma" + strings.Repeat("c", 14)
	writeTestProviders(t, dir, harnessEntry,
		providerEntry{Name: "Beta", APIType: "openai", URL: "https://beta.invalid/v1", APIKey: keyB1, DefaultModel: "b", Models: []string{"b"}},
		providerEntry{Name: "Gamma", APIType: "openai", URL: "https://gamma.invalid/v1", APIKey: keyC, DefaultModel: "g", Models: []string{"g"}},
	)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.LLM = LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Beta", Model: "b"}}}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	t.Cleanup(a.bgCancel)
	a.failoverMoved(a.configSnapshot(), true)

	arrived, letGo := holdAppFailoverStep(a, "before-apply")
	edit1 := startGuardedSave(t, "older provider edit", letGo, func() error {
		return a.changeProviders("Beta", setProviderAPIKey("Beta", keyB2))
	})
	arrivedTimer := time.NewTimer(30 * time.Second)
	select {
	case <-arrived:
		arrivedTimer.Stop()
	case <-edit1.done:
		arrivedTimer.Stop()
		t.Fatalf("older provider edit ended before pausing at failoverStep: %v", edit1.err)
	case <-arrivedTimer.C:
		t.Fatal("older provider edit never reached failoverStep")
	}

	save2 := startGuardedSave(t, "newer settings save", letGo, func() error {
		_, err := a.applyConfigChange(map[string]any{
			"llm.failover": []any{map[string]any{"provider": "Gamma", "model": "g"}},
		})
		return err
	})
	save2Err, save2Exited := save2.wait(5 * time.Second)
	if !save2Exited {
		t.Fatal("inconclusive interleaving: newer settings save did not finish while older provider edit was paused")
	}
	if save2Err != nil {
		t.Fatalf("newer settings save failed: %v", save2Err)
	}
	if pre := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(pre, []string{"Gamma"}) || !isSecretHeld(t, a, keyC) {
		t.Fatalf("rig: before release, Gamma was not listed and screened (names=%v, count=%d)", pre, len(pre))
	}

	letGo()
	edit1Err, edit1Exited := edit1.wait(30 * time.Second)
	if !edit1Exited {
		t.Fatal("older provider edit did not finish within 30s after release")
	}
	if edit1Err != nil {
		t.Fatalf("older provider edit returned error: %v", edit1Err)
	}

	gotNames := listedProviderNames(a.failoverListed())
	if !reflect.DeepEqual(gotNames, []string{"Gamma"}) {
		t.Errorf("older provider edit reverted failoverListed: got names=%v (count=%d), want [Gamma]", gotNames, len(gotNames))
	}
	if !isSecretHeld(t, a, keyC) {
		t.Errorf("older provider edit dropped newer failover provider Gamma's key from heldSecrets() (listed names=%v, count=%d)", gotNames, len(gotNames))
	}
}

func TestStalePostReadFailoverListDoesNotOverwriteNewerProviderKey(t *testing.T) {
	dir := t.TempDir()
	keyB1 := "FailoverPostReadBeta1" + strings.Repeat("b", 14)
	keyB2 := "FailoverPostReadBeta2" + strings.Repeat("f", 14)
	writeTestProviders(t, dir, harnessEntry,
		providerEntry{Name: "Beta", APIType: "openai", URL: "https://beta.invalid/v1", APIKey: keyB1, DefaultModel: "b", Models: []string{"b"}},
	)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(dir, "config.json")
	cfg.LLM = LLMConfig{Provider: "test", Model: "m"}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	t.Cleanup(a.bgCancel)

	arrived, letGo := holdAppFailoverStep(a, "after-read")
	save1 := startGuardedSave(t, "save1 post-read", letGo, func() error {
		_, err := a.applyConfigChange(map[string]any{
			"llm.failover": []any{map[string]any{"provider": "Beta", "model": "b"}},
		})
		return err
	})
	arrivedTimer := time.NewTimer(30 * time.Second)
	select {
	case <-arrived:
		arrivedTimer.Stop()
	case <-save1.done:
		arrivedTimer.Stop()
		t.Fatalf("save1 ended before pausing at after-read: %v", save1.err)
	case <-arrivedTimer.C:
		t.Fatal("save1 never reached after-read")
	}

	edit2 := startGuardedSave(t, "edit2 rotate key", letGo, func() error {
		return a.changeProviders("Beta", setProviderAPIKey("Beta", keyB2))
	})
	edit2Err, edit2Exited := edit2.wait(5 * time.Second)
	if !edit2Exited {
		t.Fatal("inconclusive interleaving: edit2 did not finish while save1 was paused at after-read")
	}
	if edit2Err != nil {
		t.Fatalf("edit2 failed: %v", edit2Err)
	}
	if !isSecretHeld(t, a, keyB2) {
		t.Fatalf("rig: keyB2 not held before releasing save1")
	}

	letGo()
	save1Err, save1Exited := save1.wait(30 * time.Second)
	if !save1Exited {
		t.Fatal("save1 did not finish within 30s after release")
	}
	if save1Err != nil {
		t.Fatalf("save1 returned error: %v", save1Err)
	}
	gotNames := listedProviderNames(a.failoverListed())
	if !reflect.DeepEqual(gotNames, []string{"Beta"}) {
		t.Errorf("post-read release broke failoverListed: got names=%v (count=%d), want [Beta]", gotNames, len(gotNames))
	}
	if !isSecretHeld(t, a, keyB2) {
		t.Errorf("stale post-read failover list overwrote newer provider keyB2 in heldSecrets()")
	}
}

func TestFailoverReadErrorPreservesListedAndAllowsEmptyListClear(t *testing.T) {
	t.Run("read_error_preserves_listed_suppresses_unchanged_malformed_ticks_and_heals", func(t *testing.T) {
		dir := t.TempDir()
		keyB := "FailoverReadErrBetaKey" + strings.Repeat("b", 14)
		keyC := "FailoverReadErrGammaKey" + strings.Repeat("c", 14)
		writeTestProviders(t, dir, harnessEntry,
			providerEntry{Name: "Beta", APIType: "openai", URL: "https://beta.invalid/v1", APIKey: keyB, DefaultModel: "b", Models: []string{"b"}},
			providerEntry{Name: "Gamma", APIType: "openai", URL: "https://gamma.invalid/v1", APIKey: keyC, DefaultModel: "g", Models: []string{"g"}},
		)
		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(dir, "config.json")
		cfg.LLM = LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Beta", Model: "b"}}}
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		provPath := providerFilePath(cfg.SourcePath)
		validSnap, err := os.ReadFile(provPath)
		if err != nil {
			t.Fatal(err)
		}

		a := New(cfg)
		t.Cleanup(a.bgCancel)
		a.live.Store(true)
		a.failoverMoved(a.configSnapshot(), true)
		if pre := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(pre, []string{"Beta"}) || !isSecretHeld(t, a, keyB) {
			t.Fatalf("rig: initial Beta not listed/held (names=%v, count=%d)", pre, len(pre))
		}

		logs := logsink.CaptureForTest(t)
		arrived, letGo := holdAppFailoverStep(a, "before-apply")
		saveGamma := startGuardedSave(t, "save gamma", letGo, func() error {
			_, err := a.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": "Gamma", "model": "g"}},
			})
			return err
		})
		arrivedTimer := time.NewTimer(30 * time.Second)
		select {
		case <-arrived:
			arrivedTimer.Stop()
		case <-saveGamma.done:
			arrivedTimer.Stop()
			t.Fatalf("save gamma ended before pausing at failoverStep: %v", saveGamma.err)
		case <-arrivedTimer.C:
			t.Fatal("save gamma never reached failoverStep")
		}

		if err := os.WriteFile(provPath, []byte("{malformed-failover-1"), 0o600); err != nil {
			t.Fatal(err)
		}
		letGo()
		saveErr, saveExited := saveGamma.wait(30 * time.Second)
		if !saveExited {
			t.Fatal("save gamma did not finish within 30s after release")
		}
		if saveErr != nil {
			t.Fatalf("save gamma returned error: %v", saveErr)
		}

		genAfterSave := failoverGen(a)
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Beta"}) {
			t.Errorf("read error discarded previous failoverListed: got names=%v (count=%d), want [Beta]", got, len(got))
		}
		if !isSecretHeld(t, a, keyB) {
			t.Errorf("read error dropped previous failover key from heldSecrets()")
		}

		countNotRead := func() int {
			return strings.Count(logs.String(), "llm.failover was not read")
		}
		initialWarns := countNotRead()
		if initialWarns != 1 {
			t.Fatalf("expected 1 initial read-error warning, got %d", initialWarns)
		}

		a.reload(false)
		if afterTick1 := countNotRead(); afterTick1 != initialWarns {
			t.Errorf("unchanged malformed providers.json emitted extra decode warning(s) on tick 1: got %d, want %d", afterTick1, initialWarns)
		}
		a.reload(false)
		if afterTick2 := countNotRead(); afterTick2 != initialWarns {
			t.Errorf("unchanged malformed providers.json emitted extra decode warning(s) on tick 2: got %d, want %d", afterTick2, initialWarns)
		}
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Beta"}) {
			t.Errorf("malformed ticks altered preserved failoverListed: got names=%v (count=%d), want [Beta]", got, len(got))
		}

		if err := os.WriteFile(provPath, []byte("{malformed-failover-2"), 0o600); err != nil {
			t.Fatal(err)
		}
		a.reload(false)
		afterChangedBad := countNotRead()
		if afterChangedBad != initialWarns+1 {
			t.Errorf("changed malformed providers.json expected 1 warning (total %d), got %d", initialWarns+1, afterChangedBad)
		}
		a.reload(false)
		if afterChangedBadRepeat := countNotRead(); afterChangedBadRepeat != afterChangedBad {
			t.Errorf("unchanged second malformed payload emitted extra warning(s): got %d, want %d", afterChangedBadRepeat, afterChangedBad)
		}

		if err := os.WriteFile(provPath, validSnap, 0o600); err != nil {
			t.Fatal(err)
		}
		a.reload(false)
		if gotGen := failoverGen(a); gotGen != genAfterSave {
			t.Errorf("restoring first snapshot advanced failover.gen (%d -> %d) instead of healing on the same ticket", genAfterSave, gotGen)
		}
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Gamma"}) {
			t.Errorf("restoring valid providers.json did not heal failoverListed: got names=%v (count=%d), want [Gamma]", got, len(got))
		}
		if !isSecretHeld(t, a, keyC) {
			t.Errorf("restoring valid providers.json did not restore Gamma's key to heldSecrets()")
		}
	})

	t.Run("read_error_enoent_does_not_cache_and_heals_on_same_ticket", func(t *testing.T) {
		dir := t.TempDir()
		keyB := "FailoverEnoentBetaKey" + strings.Repeat("b", 14)
		keyC := "FailoverEnoentGammaKey" + strings.Repeat("c", 14)
		writeTestProviders(t, dir, harnessEntry,
			providerEntry{Name: "Beta", APIType: "openai", URL: "https://beta.invalid/v1", APIKey: keyB, DefaultModel: "b", Models: []string{"b"}},
			providerEntry{Name: "Gamma", APIType: "openai", URL: "https://gamma.invalid/v1", APIKey: keyC, DefaultModel: "g", Models: []string{"g"}},
		)
		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(dir, "config.json")
		cfg.LLM = LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Beta", Model: "b"}}}
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		provPath := providerFilePath(cfg.SourcePath)
		validSnap, err := os.ReadFile(provPath)
		if err != nil {
			t.Fatal(err)
		}

		a := New(cfg)
		t.Cleanup(a.bgCancel)
		a.live.Store(true)
		a.failoverMoved(a.configSnapshot(), true)

		logs := logsink.CaptureForTest(t)
		arrived, letGo := holdAppFailoverStep(a, "before-apply")
		saveGamma := startGuardedSave(t, "save gamma enoent", letGo, func() error {
			_, err := a.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": "Gamma", "model": "g"}},
			})
			return err
		})
		arrivedTimer := time.NewTimer(30 * time.Second)
		select {
		case <-arrived:
			arrivedTimer.Stop()
		case <-saveGamma.done:
			arrivedTimer.Stop()
			t.Fatalf("save gamma ended before pausing: %v", saveGamma.err)
		case <-arrivedTimer.C:
			t.Fatal("save gamma never reached failoverStep")
		}

		if err := os.Remove(provPath); err != nil {
			t.Fatal(err)
		}
		letGo()
		if saveErr, saveExited := saveGamma.wait(30 * time.Second); !saveExited || saveErr != nil {
			t.Fatalf("save gamma did not finish cleanly: exited=%v err=%v", saveExited, saveErr)
		}
		genAfterSave := failoverGen(a)
		if _, err := os.Stat(provPath); !os.IsNotExist(err) {
			t.Errorf("missing providers.json was recreated during failover read: stat err=%v", err)
		}
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Beta"}) {
			t.Errorf("missing providers.json discarded previous failoverListed: got names=%v (count=%d), want [Beta]", got, len(got))
		}
		if !isSecretHeld(t, a, keyB) {
			t.Errorf("missing providers.json dropped previous failover key from heldSecrets()")
		}
		initialWarns := strings.Count(logs.String(), "llm.failover was not read")
		if initialWarns != 1 {
			t.Errorf("expected 1 initial read-error warning for ENOENT, got %d", initialWarns)
		}
		a.reload(false)
		if _, err := os.Stat(provPath); !os.IsNotExist(err) {
			t.Errorf("missing providers.json was recreated during reload: stat err=%v", err)
		}
		if afterMissing := strings.Count(logs.String(), "llm.failover was not read"); afterMissing != initialWarns {
			t.Errorf("missing providers.json emitted extra warnings on reload: got %d, want %d", afterMissing, initialWarns)
		}
		if err := os.WriteFile(provPath, validSnap, 0o600); err != nil {
			t.Fatal(err)
		}
		a.reload(false)
		if gotGen := failoverGen(a); gotGen != genAfterSave {
			t.Errorf("restoring first snapshot after ENOENT advanced failover.gen (%d -> %d)", genAfterSave, gotGen)
		}
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Gamma"}) {
			t.Errorf("restoring valid providers.json after ENOENT did not heal failoverListed: got names=%v (count=%d), want [Gamma]", got, len(got))
		}
		if !isSecretHeld(t, a, keyC) {
			t.Errorf("restoring valid providers.json after ENOENT did not hold Gamma key")
		}
	})

	t.Run("live_llm_swap_enoent_preserves_absence_and_heals_on_same_ticket", func(t *testing.T) {
		first := newFakeProvider(t, "A", "fake-a")
		beta := newFakeProvider(t, "B", "fake-b")
		gamma := newFakeProvider(t, "C", "fake-c")
		app := failoverHost(t, first, []*fakeProvider{beta, gamma}, listing(beta))
		ensureSaveableFailoverHostConfig(t, app)
		keyB := "LiveEnoentBetaScreeningKey" + strings.Repeat("b", 12)
		keyC := "LiveEnoentGammaScreeningKey" + strings.Repeat("c", 12)
		if err := app.changeProviders("B", setProviderAPIKey("B", keyB)); err != nil {
			t.Fatal(err)
		}
		if err := app.changeProviders("C", setProviderAPIKey("C", keyC)); err != nil {
			t.Fatal(err)
		}
		app.live.Store(true)
		app.failoverMoved(app.configSnapshot(), true)
		if !isSecretHeld(t, app, keyB) {
			t.Fatal("rig: expected B screening key held before ENOENT")
		}
		provPath := app.providersPath()
		validSnap, err := os.ReadFile(provPath)
		if err != nil {
			t.Fatal(err)
		}

		app.reload(false)

		logs := logsink.CaptureForTest(t)
		arrived, letGo := holdAppFailoverStep(app, "before-apply")
		saveGamma := startGuardedSave(t, "save gamma live enoent", letGo, func() error {
			_, err := app.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": gamma.name, "model": gamma.model}},
			})
			return err
		})
		arrivedTimer := time.NewTimer(30 * time.Second)
		select {
		case <-arrived:
			arrivedTimer.Stop()
		case <-saveGamma.done:
			arrivedTimer.Stop()
			t.Fatalf("save gamma live enoent ended before pausing: %v", saveGamma.err)
		case <-arrivedTimer.C:
			t.Fatal("save gamma live enoent never reached failoverStep")
		}
		if err := os.Remove(provPath); err != nil {
			t.Fatal(err)
		}
		letGo()
		if saveErr, saveExited := saveGamma.wait(30 * time.Second); !saveExited || saveErr != nil {
			t.Fatalf("save gamma live enoent did not finish cleanly: exited=%v err=%v", saveExited, saveErr)
		}

		genAfterSave := failoverGen(app)
		countNotRead := func() int {
			return strings.Count(logs.String(), "llm.failover was not read")
		}
		if _, err := os.Stat(provPath); !os.IsNotExist(err) {
			t.Errorf("live ENOENT recreated providers.json during failover apply: stat err=%v", err)
		}
		if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"B"}) {
			t.Errorf("live ENOENT discarded previous failoverListed: got names=%v (count=%d), want [B]", got, len(got))
		}
		if !isSecretHeld(t, app, keyB) {
			t.Errorf("live ENOENT dropped previous B screening key from heldSecrets()")
		}
		if got := countNotRead(); got != 1 {
			t.Errorf("live ENOENT initial read-error warning count: got %d, want 1", got)
		}

		app.reload(false)
		app.reload(false)
		if _, err := os.Stat(provPath); !os.IsNotExist(err) {
			t.Errorf("live reload recreated missing providers.json: stat err=%v", err)
		}
		if got := countNotRead(); got != 1 {
			t.Errorf("live reload on absent providers.json emitted extra failover read warning(s): got %d, want 1", got)
		}
		if gotGen := failoverGen(app); gotGen != genAfterSave {
			t.Errorf("live reload on absent providers.json advanced failover.gen (%d -> %d)", genAfterSave, gotGen)
		}
		if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"B"}) {
			t.Errorf("live reload on absent providers.json discarded previous failoverListed: got names=%v (count=%d), want [B]", got, len(got))
		}
		if !isSecretHeld(t, app, keyB) {
			t.Errorf("live reload on absent providers.json dropped previous B screening key from heldSecrets()")
		}

		if err := os.WriteFile(provPath, validSnap, 0o600); err != nil {
			t.Fatal(err)
		}
		app.reload(false)
		if gotGen := failoverGen(app); gotGen != genAfterSave {
			t.Errorf("live restore after ENOENT advanced failover.gen (%d -> %d) instead of healing on the same ticket", genAfterSave, gotGen)
		}
		if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"C"}) {
			t.Errorf("live restore after ENOENT did not heal failoverListed: got names=%v (count=%d), want [C]", got, len(got))
		}
		if !isSecretHeld(t, app, keyC) {
			t.Errorf("live restore after ENOENT did not hold C screening key")
		}
	})

	t.Run("live_llm_swap_malformed_reload_heals_on_same_ticket", func(t *testing.T) {
		first := newFakeProvider(t, "A", "fake-a")
		beta := newFakeProvider(t, "B", "fake-b")
		gamma := newFakeProvider(t, "C", "fake-c")
		app := failoverHost(t, first, []*fakeProvider{beta, gamma}, listing(beta))
		ensureSaveableFailoverHostConfig(t, app)
		app.live.Store(true)
		app.failoverMoved(app.configSnapshot(), true)
		provPath := app.providersPath()
		validSnap, err := os.ReadFile(provPath)
		if err != nil {
			t.Fatal(err)
		}

		app.reload(false)

		logs := logsink.CaptureForTest(t)
		arrived, letGo := holdAppFailoverStep(app, "before-apply")
		saveGamma := startGuardedSave(t, "save gamma live", letGo, func() error {
			_, err := app.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": gamma.name, "model": gamma.model}},
			})
			return err
		})
		arrivedTimer := time.NewTimer(30 * time.Second)
		select {
		case <-arrived:
			arrivedTimer.Stop()
		case <-saveGamma.done:
			arrivedTimer.Stop()
			t.Fatalf("save gamma live ended before pausing: %v", saveGamma.err)
		case <-arrivedTimer.C:
			t.Fatal("save gamma live never reached failoverStep")
		}
		if err := os.WriteFile(provPath, []byte("{malformed-live-1"), 0o600); err != nil {
			t.Fatal(err)
		}
		letGo()
		if saveErr, saveExited := saveGamma.wait(30 * time.Second); !saveExited || saveErr != nil {
			t.Fatalf("save gamma live did not finish cleanly: exited=%v err=%v", saveExited, saveErr)
		}

		genAfterSave := failoverGen(app)
		countNotRead := func() int {
			return strings.Count(logs.String(), "llm.failover was not read")
		}
		if got := countNotRead(); got != 1 {
			t.Fatalf("expected 1 initial read-error warning on live app, got %d", got)
		}
		app.reload(false)
		app.reload(false)
		if got := countNotRead(); got != 1 {
			t.Errorf("live app reload on unchanged malformed providers.json emitted extra decode warning(s): got %d, want 1", got)
		}
		if gotGen := failoverGen(app); gotGen != genAfterSave {
			t.Errorf("live app reload on malformed providers.json advanced failover.gen (%d -> %d)", genAfterSave, gotGen)
		}
		if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"B"}) {
			t.Errorf("live app malformed read discarded previous failoverListed: got names=%v (count=%d), want [B]", got, len(got))
		}

		if err := os.WriteFile(provPath, validSnap, 0o600); err != nil {
			t.Fatal(err)
		}
		app.reload(false)
		if gotGen := failoverGen(app); gotGen != genAfterSave {
			t.Errorf("live app restoring first snapshot advanced failover.gen (%d -> %d) instead of healing on the same ticket", genAfterSave, gotGen)
		}
		if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"C"}) {
			t.Errorf("live app restoring first snapshot did not heal failoverListed: got names=%v (count=%d), want [C]", got, len(got))
		}
	})

	t.Run("read_error_still_resets_active_fallback", func(t *testing.T) {
		first := newFakeProvider(t, "A", "fake-a", func(p *fakeProvider) { p.down = true })
		beta := newFakeProvider(t, "B", "fake-b")
		gamma := newFakeProvider(t, "C", "fake-c")
		app := failoverHost(t, first, []*fakeProvider{beta, gamma}, listing(beta))
		ensureSaveableFailoverHostConfig(t, app)
		app.failoverMoved(app.configSnapshot(), true)
		failingTurn(t, app, "first question")
		operatorTurn(t, app, "second question")
		if inUse := app.failoverInUse(); inUse == nil || inUse.entry.Name != "B" {
			t.Fatalf("rig: expected inUse=B before read-error edit")
		}

		arrived, letGo := holdAppFailoverStep(app, "before-apply")
		saveC := startGuardedSave(t, "save C", letGo, func() error {
			_, err := app.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": gamma.name, "model": gamma.model}},
			})
			return err
		})
		arrivedTimer := time.NewTimer(30 * time.Second)
		select {
		case <-arrived:
			arrivedTimer.Stop()
		case <-saveC.done:
			arrivedTimer.Stop()
			t.Fatalf("save C ended before pausing: %v", saveC.err)
		case <-arrivedTimer.C:
			t.Fatal("save C never reached failoverStep")
		}
		if err := os.WriteFile(app.providersPath(), []byte("{malformed-reset"), 0o600); err != nil {
			t.Fatal(err)
		}
		letGo()
		saveErr, saveExited := saveC.wait(30 * time.Second)
		if !saveExited || saveErr != nil {
			t.Fatalf("save C did not finish cleanly: exited=%v err=%v", saveExited, saveErr)
		}
		if inUse := app.failoverInUse(); inUse != nil {
			t.Errorf("read error skipped required reset of active fallback (still %q)", inUse.entry.Name)
		}
		if got := listedProviderNames(app.failoverListed()); !reflect.DeepEqual(got, []string{"B"}) {
			t.Errorf("read error discarded previous failoverListed: got names=%v (count=%d), want [B]", got, len(got))
		}
	})

	t.Run("intentional_empty_list_clears_failover_listed", func(t *testing.T) {
		dir := t.TempDir()
		keyC := "FailoverEmptyClearGamma" + strings.Repeat("c", 14)
		writeTestProviders(t, dir, harnessEntry,
			providerEntry{Name: "Gamma", APIType: "openai", URL: "https://gamma.invalid/v1", APIKey: keyC, DefaultModel: "g", Models: []string{"g"}},
		)
		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(dir, "config.json")
		cfg.LLM = LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Gamma", Model: "g"}}}
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		a := New(cfg)
		t.Cleanup(a.bgCancel)
		a.failoverMoved(a.configSnapshot(), true)
		if !isSecretHeld(t, a, keyC) {
			t.Fatal("rig: Gamma key not held initially")
		}
		if _, err := a.applyConfigChange(map[string]any{"llm.failover": []any{}}); err != nil {
			t.Fatalf("clear llm.failover failed: %v", err)
		}
		if got := listedProviderNames(a.failoverListed()); len(got) != 0 {
			t.Errorf("intentional empty llm.failover did not clear failoverListed: got names=%v (count=%d)", got, len(got))
		}
		if isSecretHeld(t, a, keyC) {
			t.Errorf("intentional empty llm.failover left cleared Gamma key in heldSecrets()")
		}
	})
}

func TestPendingFailoverRetryDoesNotInstallAfterNewerPublication(t *testing.T) {
	runCase := func(t *testing.T, failNewerRead bool) {
		dir := t.TempDir()
		keyA := "FailoverRetryAlphaKey" + strings.Repeat("a", 14)
		keyB := "FailoverRetryBetaKey" + strings.Repeat("b", 14)
		keyC := "FailoverRetryGammaKey" + strings.Repeat("c", 14)
		writeTestProviders(t, dir, harnessEntry,
			providerEntry{Name: "Alpha", APIType: "openai", URL: "https://alpha.invalid/v1", APIKey: keyA, DefaultModel: "a", Models: []string{"a"}},
			providerEntry{Name: "Beta", APIType: "openai", URL: "https://beta.invalid/v1", APIKey: keyB, DefaultModel: "b", Models: []string{"b"}},
			providerEntry{Name: "Gamma", APIType: "openai", URL: "https://gamma.invalid/v1", APIKey: keyC, DefaultModel: "g", Models: []string{"g"}},
		)
		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(dir, "config.json")
		cfg.LLM = LLMConfig{Provider: "test", Model: "m", Failover: []FailoverChoice{{Provider: "Alpha", Model: "a"}}}
		if _, err := saveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		provPath := providerFilePath(cfg.SourcePath)
		validSnap, err := os.ReadFile(provPath)
		if err != nil {
			t.Fatal(err)
		}

		a := New(cfg)
		t.Cleanup(a.bgCancel)
		a.live.Store(true)
		a.failoverMoved(a.configSnapshot(), true)
		if pre := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(pre, []string{"Alpha"}) || !isSecretHeld(t, a, keyA) {
			t.Fatalf("rig: initial Alpha not listed/held (names=%v, count=%d)", pre, len(pre))
		}

		var phase atomic.Int32
		save2Arrived, save2Release := make(chan struct{}), make(chan struct{})
		retryArrived, retryRelease := make(chan struct{}), make(chan struct{})
		save3Arrived, save3Release := make(chan struct{}), make(chan struct{})
		var save2Once, retryOnce, save3Once atomic.Bool
		var rel2Once, relRetryOnce, rel3Once sync.Once
		release2 := func() { rel2Once.Do(func() { close(save2Release) }) }
		releaseRetry := func() { relRetryOnce.Do(func() { close(retryRelease) }) }
		release3 := func() { rel3Once.Do(func() { close(save3Release) }) }
		releaseAll := func() { release2(); releaseRetry(); release3() }

		a.failoverStep = func(step string) {
			switch phase.Load() {
			case 1:
				if step == "before-apply" && save2Once.CompareAndSwap(false, true) {
					close(save2Arrived)
					<-save2Release
				}
			case 2:
				if step == "after-retry-read" && retryOnce.CompareAndSwap(false, true) {
					close(retryArrived)
					<-retryRelease
				} else if step == "before-apply" && save3Once.CompareAndSwap(false, true) {
					close(save3Arrived)
					<-save3Release
				}
			}
		}

		phase.Store(1)
		save2 := startGuardedSave(t, "save2 beta", releaseAll, func() error {
			_, err := a.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": "Beta", "model": "b"}},
			})
			return err
		})
		t1 := time.NewTimer(30 * time.Second)
		select {
		case <-save2Arrived:
			t1.Stop()
		case <-save2.done:
			t1.Stop()
			t.Fatalf("save2 ended before pausing: %v", save2.err)
		case <-t1.C:
			t.Fatal("save2 never reached before-apply")
		}
		if err := os.WriteFile(provPath, []byte("{malformed-for-save2"), 0o600); err != nil {
			t.Fatal(err)
		}
		release2()
		if err, ok := save2.wait(30 * time.Second); !ok || err != nil {
			t.Fatalf("save2 failed to finish: exited=%v err=%v", ok, err)
		}
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Alpha"}) || !isSecretHeld(t, a, keyA) {
			t.Fatalf("rig: after save2 read error, expected preserved [Alpha], got names=%v (count=%d)", got, len(got))
		}

		if err := os.WriteFile(provPath, validSnap, 0o600); err != nil {
			t.Fatal(err)
		}
		phase.Store(2)
		retryRun := startGuardedSave(t, "retry seq=2", releaseAll, func() error {
			a.reload(false)
			return nil
		})
		t2 := time.NewTimer(30 * time.Second)
		select {
		case <-retryArrived:
			t2.Stop()
		case <-retryRun.done:
			t2.Stop()
			t.Fatal("retry seq=2 ended before pausing at after-retry-read")
		case <-t2.C:
			t.Fatal("retry seq=2 never reached after-retry-read")
		}

		save3 := startGuardedSave(t, "save3 gamma", releaseAll, func() error {
			_, err := a.applyConfigChange(map[string]any{
				"llm.failover": []any{map[string]any{"provider": "Gamma", "model": "g"}},
			})
			return err
		})
		t3 := time.NewTimer(30 * time.Second)
		select {
		case <-save3Arrived:
			t3.Stop()
		case <-save3.done:
			t3.Stop()
			t.Fatalf("save3 ended before pausing at before-apply: %v", save3.err)
		case <-t3.C:
			t.Fatal("save3 never reached before-apply")
		}

		releaseRetry()
		if _, ok := retryRun.wait(5 * time.Second); !ok {
			t.Fatal("inconclusive interleaving: retry seq=2 did not exit after release")
		}
		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Alpha"}) {
			t.Errorf("older pending retry overwrote failoverListed after newer publication: got names=%v (count=%d), want [Alpha]", got, len(got))
		}
		if isSecretHeld(t, a, keyB) {
			t.Errorf("older pending retry installed superseded Beta key into heldSecrets() after newer publication")
		}

		if failNewerRead {
			if err := os.WriteFile(provPath, []byte("{malformed-for-save3"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		release3()
		if err, ok := save3.wait(30 * time.Second); !ok || err != nil {
			t.Fatalf("save3 failed to finish: exited=%v err=%v", ok, err)
		}

		if failNewerRead {
			if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Alpha"}) {
				t.Errorf("when newer save3 read failed, previous screening list did not survive: got names=%v (count=%d), want [Alpha]", got, len(got))
			}
			if !isSecretHeld(t, a, keyA) {
				t.Errorf("when newer save3 read failed, previous Alpha key was dropped from heldSecrets()")
			}
			if err := os.WriteFile(provPath, validSnap, 0o600); err != nil {
				t.Fatal(err)
			}
			phase.Store(3)
			a.reload(false)
			if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Gamma"}) {
				t.Errorf("recovery reload after save3 read error did not install Gamma: got names=%v (count=%d), want [Gamma]", got, len(got))
			}
			if !isSecretHeld(t, a, keyC) {
				t.Errorf("recovery reload after save3 read error did not hold Gamma key")
			}
			return
		}

		if got := listedProviderNames(a.failoverListed()); !reflect.DeepEqual(got, []string{"Gamma"}) {
			t.Errorf("after newer save3 succeeded, failoverListed mismatch: got names=%v (count=%d), want [Gamma]", got, len(got))
		}
		if !isSecretHeld(t, a, keyC) {
			t.Errorf("after newer save3 succeeded, Gamma key was not held in heldSecrets()")
		}
	}

	t.Run("newer_read_succeeds", func(t *testing.T) {
		runCase(t, false)
	})
	t.Run("newer_read_fails_preserves_previous_list", func(t *testing.T) {
		runCase(t, true)
	})
}

func TestPostStartupReadsNeverScaffoldMissingProvidersAndInitialLoadStillDoes(t *testing.T) {
	t.Run("initial_provisioning_still_scaffolds_missing_providers", func(t *testing.T) {
		dir1 := t.TempDir()
		path1 := filepath.Join(dir1, ProvidersFileName)
		reg1, err := loadProvidersFile(path1)
		if err != nil {
			t.Fatalf("loadProvidersFile on empty dir failed: %v", err)
		}
		if len(reg1.Providers) == 0 {
			t.Fatal("loadProvidersFile scaffolded empty registry")
		}
		if _, err := os.Stat(path1); err != nil {
			t.Fatalf("loadProvidersFile did not scaffold providers.json: %v", err)
		}

		dir2 := t.TempDir()
		cfg := defaultConfig()
		cfg.SourcePath = filepath.Join(dir2, "config.json")
		a := New(cfg)
		t.Cleanup(a.bgCancel)
		reg2, err := a.loadProviders()
		if err != nil {
			t.Fatalf("pre-startup loadProviders on empty dir failed: %v", err)
		}
		if len(reg2.Providers) == 0 {
			t.Fatal("pre-startup loadProviders scaffolded empty registry")
		}
		if _, err := os.Stat(a.providersPath()); err != nil {
			t.Fatalf("pre-startup loadProviders did not scaffold providers.json: %v", err)
		}
	})

	t.Run("post_startup_live_and_safe_reads_never_scaffold_missing_providers", func(t *testing.T) {
		newAbsentApp := func(t *testing.T, setLive bool, setSafe bool) (*App, string) {
			t.Helper()
			dir := t.TempDir()
			cfg := defaultConfig()
			cfg.SourcePath = filepath.Join(dir, "config.json")
			cfg.Machine.Dir = filepath.Join(dir, "machine")
			cfg.LLM = LLMConfig{Provider: "test", Model: "m"}
			if _, err := saveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			a := New(cfg)
			t.Cleanup(a.bgCancel)
			if setLive {
				a.live.Store(true)
			}
			if setSafe {
				a.enterSafeFor(safeRing5Unreached, "test")
			}
			provPath := a.providersPath()
			if _, err := os.Stat(provPath); !os.IsNotExist(err) {
				t.Fatalf("rig: expected absent providers.json before test, stat err=%v", err)
			}
			return a, provPath
		}

		a1, p1 := newAbsentApp(t, true, false)
		if _, err := a1.loadProviders(); err == nil {
			t.Errorf("live loadProviders succeeded on missing providers.json")
		}
		if _, err := os.Stat(p1); !os.IsNotExist(err) {
			t.Errorf("live loadProviders recreated missing providers.json: stat err=%v", err)
		}

		safeDir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, safeDir, "SafeCold")
		cfg2 := safebootConfig(t, safeDir, "SafeCold", keyPath, ledgerPath, dbPath)
		cfg2.LLM.Provider = ""
		cfg2.LLM.Model = ""
		p2 := providerFilePath(cfg2.SourcePath)
		_ = os.Remove(p2)
		if _, err := os.Stat(p2); !os.IsNotExist(err) {
			t.Fatalf("rig: expected absent providers.json before cold SAFE start, stat err=%v", err)
		}
		a2 := New(cfg2)
		t.Cleanup(func() { stopApp(t, a2) })
		if err := a2.startSafeBoot(safeRecord, "test: cold SAFE scaffolds absent providers table"); err != nil {
			t.Fatalf("cold startSafeBoot failed: %v", err)
		}
		if _, err := os.Stat(p2); err != nil {
			t.Errorf("cold startSafeBoot did not scaffold absent providers.json: stat err=%v", err)
		}

		if err := os.Remove(p2); err != nil {
			t.Fatal(err)
		}
		if a2.live.Load() {
			t.Fatalf("rig: expected a2.live false in SAFE mode")
		}
		if _, err := a2.loadProviders(); err == nil {
			t.Errorf("post-SAFE loadProviders succeeded after providers.json disappeared")
		}
		if _, err := os.Stat(p2); !os.IsNotExist(err) {
			t.Errorf("post-SAFE loadProviders recreated missing providers.json: stat err=%v", err)
		}
		if err := a2.changeProviders("Beta", func(*providerRegistry) error { return nil }); err == nil {
			t.Errorf("post-SAFE changeProviders succeeded after providers.json disappeared")
		}
		if _, err := os.Stat(p2); !os.IsNotExist(err) {
			t.Errorf("post-SAFE changeProviders recreated missing providers.json: stat err=%v", err)
		}

		a3, p3 := newAbsentApp(t, true, false)
		if err := a3.changeProviders("Beta", func(*providerRegistry) error { return nil }); err == nil {
			t.Errorf("live changeProviders succeeded on missing providers.json")
		}
		if _, err := os.Stat(p3); !os.IsNotExist(err) {
			t.Errorf("live changeProviders recreated missing providers.json: stat err=%v", err)
		}

		a4, p4 := newAbsentApp(t, true, false)
		if _, err := a4.applyConfigChange(map[string]any{
			"llm.failover": []any{map[string]any{"provider": "Beta", "model": "b"}},
		}); err == nil {
			t.Errorf("live applyConfigChange succeeded on missing providers.json")
		}
		if _, err := os.Stat(p4); !os.IsNotExist(err) {
			t.Errorf("live applyConfigChange recreated missing providers.json: stat err=%v", err)
		}

		a5, p5 := newAbsentApp(t, true, false)
		if _, err := a5.proveFirstChoice(context.Background(), a5.configSnapshot(), 1); err == nil {
			t.Errorf("live proveFirstChoice succeeded on missing providers.json")
		}
		if _, err := os.Stat(p5); !os.IsNotExist(err) {
			t.Errorf("live proveFirstChoice recreated missing providers.json: stat err=%v", err)
		}

		homeDir := t.TempDir()
		t.Setenv("HOME", homeDir)
		t.Setenv("SUDO_USER", "")
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("XDG_RUNTIME_DIR", filepath.Join(homeDir, "run"))
		customBorrowed := filepath.Join(t.TempDir(), "custom-borrowed-token.json")
		if err := os.WriteFile(customBorrowed, []byte("inert-fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		a6, p6 := newAbsentApp(t, true, false)
		writeTestProviders(t, filepath.Dir(p6), providerEntry{
			Name:         "CustomBorrowed",
			APIType:      "openai",
			URL:          "https://custom-borrowed.invalid/v1",
			Credential:   oauth.KindFilePrefix + customBorrowed,
			DefaultModel: "m",
			Models:       []string{"m"},
		})
		cfg6 := a6.configSnapshot()
		cfg6.Tools.CWD = filepath.Join(filepath.Dir(p6), "home")
		if err := os.MkdirAll(cfg6.Tools.CWD, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg6.Identity = IdentityConfig{
			KeyPath:    filepath.Join(filepath.Dir(p6), "identity.sec"),
			LedgerPath: filepath.Join(filepath.Dir(p6), "ledger.jsonl"),
			DBPath:     filepath.Join(filepath.Dir(p6), "aii.db"),
		}
		a6.cfgMu.Lock()
		*a6.cfg = cfg6
		a6.cfgMu.Unlock()
		rulesBefore, err := hostMachinery(cfg6)
		if err != nil {
			t.Fatalf("rig: hostMachinery with custom borrowed entry failed: %v", err)
		}
		resolvedRules := make([]*firewall.Rule, len(rulesBefore))
		for i, r := range rulesBefore {
			resolvedRules[i] = r.Resolved()
		}
		if !firewall.AnyCoversResolved(resolvedRules, realPath(customBorrowed)) {
			t.Fatalf("rig: hostMachinery did not cover custom borrowed path %s", customBorrowed)
		}
		keptBefore, err := agentMemoryKept(cfg6, cfg6.Tools.CWD)
		if err != nil {
			t.Fatalf("rig: agentMemoryKept with custom borrowed entry failed: %v", err)
		}
		if !keptBefore(realPath(customBorrowed)) {
			t.Fatalf("rig: agentMemoryKept did not cover custom borrowed path %s", customBorrowed)
		}

		if err := os.Remove(p6); err != nil {
			t.Fatal(err)
		}
		if _, err := hostMachinery(cfg6); err == nil {
			t.Errorf("hostMachinery succeeded on missing providers.json instead of refusing")
		} else {
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("hostMachinery error on missing providers.json = %v, want os.ErrNotExist", err)
			}
			if !strings.Contains(err.Error(), "the credentials the provider table has the host borrow could not be named") {
				t.Errorf("hostMachinery error %q missing borrowed-credentials explanation", err.Error())
			}
			if strings.Contains(err.Error(), "turning it off") || strings.Contains(err.Error(), "the sandbox stays on") {
				t.Errorf("hostMachinery error %q still carries misleading sandbox-off switch wording", err.Error())
			}
		}
		if _, err := os.Stat(p6); !os.IsNotExist(err) {
			t.Errorf("hostMachinery recreated missing providers.json: stat err=%v", err)
		}
		_ = os.Remove(p6)
		if _, err := agentMemoryKept(cfg6, cfg6.Tools.CWD); err == nil {
			t.Errorf("agentMemoryKept succeeded on missing providers.json instead of refusing")
		}
		if _, err := os.Stat(p6); !os.IsNotExist(err) {
			t.Errorf("agentMemoryKept recreated missing providers.json: stat err=%v", err)
		}

		_ = os.Remove(p6)
		reg6, err := a6.newToolRegistry(cfg6)
		if err != nil {
			t.Fatalf("rig: newToolRegistry failed: %v", err)
		}
		if reg6.SandboxOff() {
			t.Fatalf("rig: expected sandbox ON for shell refusal control")
		}
		shellRes, shellErr := reg6.Execute(context.Background(), "shell", map[string]any{"command": "echo should-not-run"})
		if shellErr != nil {
			t.Fatalf("shell Execute returned transport error: %v", shellErr)
		}
		t.Logf("sandbox-on shell refusal on missing providers.json: refused=%v reason=%s error=%q", shellRes.Refused, shellRes.ReasonCode, shellRes.Error)
		if !shellRes.Refused || shellRes.ReasonCode != tools.ReasonShellWallUnavailable {
			t.Errorf("sandbox-on shell with missing providers.json = (refused=%v, reason=%q, err=%q, out=%q), want refused with %s", shellRes.Refused, shellRes.ReasonCode, shellRes.Error, shellRes.Output, tools.ReasonShellWallUnavailable)
		}
		wantShellPrefix := "the shell did not run: on this system it runs only behind the operating system's wall, and the wall could not be built: the credentials the provider table has the host borrow could not be named:"
		if !strings.Contains(shellRes.Error, wantShellPrefix) {
			t.Errorf("sandbox-on shell refusal %q missing expected explanation %q", shellRes.Error, wantShellPrefix)
		}
		if strings.Contains(shellRes.Error, "turning it off") || strings.Contains(shellRes.Error, "the sandbox stays on") {
			t.Errorf("sandbox-on shell refusal %q still carries misleading sandbox-off switch wording", shellRes.Error)
		}
		if strings.Contains(shellRes.Output, "should-not-run") {
			t.Errorf("sandbox-on shell ran command despite missing providers.json: out=%q", shellRes.Output)
		}
		if _, err := os.Stat(p6); !os.IsNotExist(err) {
			t.Errorf("sandbox-on shell wall recreated missing providers.json: stat err=%v", err)
		}
	})
}

func TestSiblingListingFailureRefusesShellWithoutSandboxOffWording(t *testing.T) {
	if !machine.Supported {
		t.Skip("machine service not supported on this host")
	}
	a := newProvidersApp(t)
	p := providerFilePath(a.configSnapshot().SourcePath)
	if _, err := loadProvidersFile(p); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	otherSlot := filepath.Join(t.TempDir(), "other-identity")
	if err := os.MkdirAll(otherSlot, 0o700); err != nil {
		t.Fatal(err)
	}
	machineDir := filepath.Join(t.TempDir(), "machine")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(machineDir, "state.json")
	validState, err := json.Marshal(map[string]any{
		"identities": []map[string]string{
			{"slot": otherSlot, "identity": "inert-other", "public_key": "k", "how": "registered", "at": "2026-10-09T00:00:00Z"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, validState, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := a.configSnapshot()
	cfg.Tools.CWD = home
	cfg.Machine.Dir = machineDir
	cfg.Identity = IdentityConfig{
		KeyPath:    filepath.Join(filepath.Dir(p), "identity.sec"),
		LedgerPath: filepath.Join(filepath.Dir(p), "ledger.jsonl"),
		DBPath:     filepath.Join(filepath.Dir(p), "aii.db"),
	}
	a.cfgMu.Lock()
	*a.cfg = cfg
	a.cfgMu.Unlock()

	rulesBefore, err := sandboxOffPlaces(cfg, nil)
	if err != nil {
		t.Fatalf("rig: sandboxOffPlaces with readable inert state failed: %v", err)
	}
	resolvedBefore := make([]*firewall.Rule, len(rulesBefore))
	for i, r := range rulesBefore {
		resolvedBefore[i] = r.Resolved()
	}
	if !firewall.AnyCoversResolved(resolvedBefore, realPath(otherSlot)) {
		t.Fatalf("rig: sandboxOffPlaces did not cover recorded sibling slot %s", otherSlot)
	}

	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(statePath, 0o700); err != nil {
		t.Fatal(err)
	}

	wantPhrase := "every other identity's slot on this account could not be listed:"
	if _, err := sandboxOffPlaces(cfg, nil); err == nil {
		t.Errorf("sandboxOffPlaces succeeded with unreadable sibling state list instead of refusing")
	} else {
		var held *SandboxHeldError
		if errors.As(err, &held) {
			t.Errorf("sandboxOffPlaces returned *SandboxHeldError (%+v); must not speak of a sandbox-off switch", held)
		}
		if !strings.Contains(err.Error(), wantPhrase) {
			t.Errorf("sandboxOffPlaces error %q missing expected phrase %q", err.Error(), wantPhrase)
		}
		if strings.Contains(err.Error(), "turning it off") || strings.Contains(err.Error(), "the sandbox stays on") {
			t.Errorf("sandboxOffPlaces error %q still carries misleading sandbox-off switch wording", err.Error())
		}
	}

	reg, err := a.newToolRegistry(cfg)
	if err != nil {
		t.Fatalf("rig: newToolRegistry failed: %v", err)
	}
	if reg.SandboxOff() {
		t.Fatalf("rig: expected sandbox ON for sibling-listing shell refusal control")
	}
	shellRes, shellErr := reg.Execute(context.Background(), "shell", map[string]any{"command": "echo should-not-run"})
	if shellErr != nil {
		t.Fatalf("shell Execute returned transport error: %v", shellErr)
	}
	t.Logf("sandbox-on shell refusal on unreadable sibling list: refused=%v reason=%s error=%q", shellRes.Refused, shellRes.ReasonCode, shellRes.Error)
	if !shellRes.Refused || shellRes.ReasonCode != tools.ReasonShellWallUnavailable {
		t.Errorf("sandbox-on shell with unreadable sibling list = (refused=%v, reason=%q, err=%q, out=%q), want refused with %s",
			shellRes.Refused, shellRes.ReasonCode, shellRes.Error, shellRes.Output, tools.ReasonShellWallUnavailable)
	}
	wantShellPrefix := "the shell did not run: on this system it runs only behind the operating system's wall, and the wall could not be built: " + wantPhrase
	if !strings.Contains(shellRes.Error, wantShellPrefix) {
		t.Errorf("sandbox-on shell refusal %q missing expected explanation %q", shellRes.Error, wantShellPrefix)
	}
	if strings.Contains(shellRes.Error, "turning it off") || strings.Contains(shellRes.Error, "the sandbox stays on") {
		t.Errorf("sandbox-on shell refusal %q still carries misleading sandbox-off switch wording", shellRes.Error)
	}
	if strings.Contains(shellRes.Output, "should-not-run") {
		t.Errorf("sandbox-on shell ran command despite unreadable sibling list: out=%q", shellRes.Output)
	}
}

func ensureSaveableFailoverHostConfig(t *testing.T, app *App) {
	t.Helper()
	snap := app.configSnapshot()
	onDisk, err := os.ReadFile(snap.SourcePath)
	if err != nil {
		t.Fatalf("rig: read on-disk failoverHost config: %v", err)
	}
	def := defaultConfig()
	def.Identity = snap.Identity
	def.LLM = snap.LLM
	def.SourcePath = snap.SourcePath
	def.Tools = snap.Tools
	def.Agency = snap.Agency
	def.Dashboard.Port = snap.Dashboard.Port
	def.Dashboard.RequireToken = snap.Dashboard.RequireToken
	def.Dashboard.AccessToken = snap.Dashboard.AccessToken
	cfg := *def
	cfg.stated = onDisk
	if _, err := saveConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	decoded, err := ReadConfig(cfg.SourcePath)
	if err != nil {
		t.Fatalf("rig: saved failoverHost config does not decode cleanly: %v", err)
	}
	if !sameLLM(decoded.LLM, snap.LLM) {
		t.Fatalf("rig: saved failoverHost config altered LLM: got %+v, want %+v", decoded.LLM, snap.LLM)
	}
	app.cfgMu.Lock()
	*app.cfg = *decoded
	app.cfgMu.Unlock()
}
