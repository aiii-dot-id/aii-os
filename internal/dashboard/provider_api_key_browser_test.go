package dashboard

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func TestDashboardAPIKeyFormsPreserveExactInputAndRefuseMalformed(t *testing.T) {
	t.Run("settings_providers", func(t *testing.T) {
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			var mu sync.Mutex
			savedKey := "saved-secret"
			var receivedKeys []string
			var upstreamAuths []string

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				upstreamAuths = append(upstreamAuths, r.Header.Get("Authorization"))
				mu.Unlock()
				io.WriteString(w, `{"data":[{"id":"m1"}]}`)
			}))
			t.Cleanup(upstream.Close)

			probeUpstream := func(key string) error {
				req, err := http.NewRequest(http.MethodGet, upstream.URL+"/v1/models", nil)
				if err != nil {
					return err
				}
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
				resp, err := upstream.Client().Do(req)
				if err != nil {
					return err
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				return resp.Body.Close()
			}

			h := &WSHandler{
				GetStats: func() (*StatsResponse, error) {
					return &StatsResponse{Born: true, Name: "KeyTest"}, nil
				},
				GetConfig: func() *ConfigState {
					return &ConfigState{
						LLM: LLMConfigState{
							Provider:         "Alpha",
							Model:            "m1",
							ResolvedProvider: "Alpha",
							ResolvedModel:    "m1",
						},
					}
				},
				GetProviders: func() ProviderDirectory {
					mu.Lock()
					hasKey := savedKey != ""
					mu.Unlock()
					return ProviderDirectory{Providers: []ProviderInfo{
						{
							Name:         "Alpha",
							APIType:      "openai",
							Endpoint:     upstream.URL + "/v1",
							Models:       []string{"m1"},
							DefaultModel: "m1",
							Chat:         true,
							Default:      true,
							HasKey:       hasKey,
						},
						{
							Name:         "Beta",
							APIType:      "openai",
							Endpoint:     upstream.URL + "/v1",
							Models:       []string{"m2"},
							DefaultModel: "m2",
							Chat:         true,
							HasKey:       false,
						},
					}}
				},
				SetProvider: func(in ProviderEdit) error {
					mu.Lock()
					receivedKeys = append(receivedKeys, in.APIKey)
					before := savedKey
					mu.Unlock()

					if err := llm.ValidateStaticAPIKey(in.Name, in.APIKey); err != nil {
						return err
					}
					if in.APIKey != "" {
						if err := probeUpstream(in.APIKey); err != nil {
							return err
						}
						mu.Lock()
						savedKey = in.APIKey
						mu.Unlock()
						return nil
					}
					if in.ClearKey {
						mu.Lock()
						savedKey = ""
						mu.Unlock()
						return nil
					}

					if before != "saved-secret" {
						return errors.New("expected saved-secret to remain intact before empty keep edit")
					}
					return nil
				},
			}

			s := New("127.0.0.1", 0, h)
			t.Cleanup(func() {
				_ = s.Shutdown(context.Background())
				mu.Lock()
				gotKeys := append([]string(nil), receivedKeys...)
				gotAuths := append([]string(nil), upstreamAuths...)
				gotSaved := savedKey
				mu.Unlock()

				wantKeys := []string{" dummy-key ", "   ", "", "clean-key"}
				if !slices.Equal(gotKeys, wantKeys) {
					t.Errorf("SetProvider received keys = %q, want %q", gotKeys, wantKeys)
				}
				wantAuths := []string{"Bearer clean-key"}
				if !slices.Equal(gotAuths, wantAuths) {
					t.Errorf("upstream Authorization headers = %q, want %q (refused edits must make 0 upstream requests)", gotAuths, wantAuths)
				}
				if gotSaved != "clean-key" {
					t.Errorf("final savedKey = %q, want clean-key", gotSaved)
				}
			})
			return s
		}, "/", `
const report = text => fetch('/__result', { method: 'POST', body: text, keepalive: true });
const fail = m => report('FAIL: ' + m);
const until = (fn, ms = 10000, label = 'condition') => new Promise((resolve, reject) => {
  const end = Date.now() + ms;
  const tick = () => {
    try {
      if (fn()) return resolve();
    } catch (e) {
      return reject(e);
    }
    if (Date.now() > end) return reject(new Error('timed out waiting for ' + label));
    setTimeout(tick, 20);
  };
  tick();
});
const stackText = () => (document.getElementById('settings-stack') || { textContent: '' }).textContent;
const keyErr = tag => document.querySelector('[data-key-refusal="pv-key-' + tag + '"]');

(async () => {
  const { S } = await import('/state.js');
  await until(() => S.connected && S.providersLoaded && typeof S.openSettings === 'function', 10000, 'settings ready');
  S.openSettings('providers');

  const openEditor = async (tag) => {
    await until(() => document.querySelector('[data-prov-manage="' + tag + '"]'), 5000, 'provider manage button ' + tag);
    if (!document.getElementById('pv-key-' + tag)) {
      document.querySelector('[data-prov-manage="' + tag + '"]').click();
    }
    await until(() => document.getElementById('pv-key-' + tag) && document.querySelector('[data-prov-commit="' + tag + '"]'), 5000, 'provider editor ' + tag);
  };

  // Both providers must be displayed simultaneously.
  await until(() => document.querySelector('[data-prov-manage="0"]') && document.querySelector('[data-prov-manage="1"]'), 5000, 'two providers displayed');
  await openEditor('0');
  if (!document.getElementById('pv-keepkey-0') || !document.getElementById('pv-keepkey-0').checked) {
    return fail('expected keep-stored-key checkbox checked for saved credential');
  }

  // 1. Padded key on Alpha: refusal must appear beside #pv-key-0 inside Alpha's editor,
  // never echo secret text, never sit as a top-of-section error, and never appear on Beta.
  document.getElementById('pv-key-0').value = ' dummy-key ';
  document.querySelector('[data-prov-commit="0"]').click();
  await until(() => keyErr('0') && keyErr('0').textContent.includes('leading and trailing whitespace'), 5000, 'padded refusal at pv-key-0');
  if (keyErr('0').previousElementSibling !== document.getElementById('pv-key-0')) {
    return fail('pv-key-0 refusal is not directly beside #pv-key-0');
  }
  if (keyErr('0').textContent.includes('dummy-key')) {
    return fail('refusal text leaked secret: ' + keyErr('0').textContent);
  }
  if (document.querySelector('[data-providers] > .config-result.bad')) {
    return fail('key refusal fell back to top-of-section providers banner');
  }

  // Opening Beta must NOT show Alpha's key refusal beside #pv-key-1.
  await openEditor('1');
  if (keyErr('1')) {
    return fail('Alpha key refusal appeared on Beta editor: ' + keyErr('1').textContent);
  }

  // 2. Spaces-only key on Alpha: must NOT trim to empty; refused right beside #pv-key-0.
  await openEditor('0');
  document.getElementById('pv-key-0').value = '   ';
  document.querySelector('[data-prov-commit="0"]').click();
  await until(() => keyErr('0') && keyErr('0').textContent.includes('contains only whitespace'), 5000, 'spaces-only refusal at pv-key-0');
  if (keyErr('0').previousElementSibling !== document.getElementById('pv-key-0')) {
    return fail('spaces-only refusal is not directly beside #pv-key-0');
  }

  // 3. Valid correction (genuinely empty with keep checked): clears refusal and preserves saved credential.
  await openEditor('0');
  document.getElementById('pv-key-0').value = '';
  document.querySelector('[data-prov-commit="0"]').click();
  await until(() => stackText().includes('Saved — Alpha.') && !document.getElementById('pv-key-0') && !keyErr('0'), 5000, 'empty keep save clears refusal');

  // 4. Clean key replaces the stored credential and probes upstream once.
  await openEditor('0');
  if (keyErr('0')) {
    return fail('stale refusal returned after valid correction');
  }
  document.getElementById('pv-key-0').value = 'clean-key';
  document.querySelector('[data-prov-commit="0"]').click();
  await until(() => stackText().includes('Saved — Alpha, key stored.') && !keyErr('0'), 5000, 'clean key save');

  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`)
	})

	t.Run("firstboot_discover_genesis_restore", func(t *testing.T) {
		runDashboardInEachEngine(t, func(t *testing.T) *Server {
			var mu sync.Mutex
			var discoverKeys, genesisKeys, restoreKeys, upstreamAuths []string
			switchEntered := make(chan struct{})
			switchRelease := make(chan struct{})
			var switchEnterOnce, switchReleaseOnce sync.Once
			betaRefused := false
			restoreSwitchEntered := make(chan struct{})
			restoreSwitchRelease := make(chan struct{})
			var restoreSwitchEnterOnce, restoreSwitchReleaseOnce sync.Once
			betaRestoreRefused := false

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				upstreamAuths = append(upstreamAuths, r.Header.Get("Authorization"))
				mu.Unlock()
				io.WriteString(w, `{"data":[{"id":"m1"}]}`)
			}))
			t.Cleanup(upstream.Close)

			probeUpstream := func(key string) error {
				req, err := http.NewRequest(http.MethodGet, upstream.URL+"/v1/models", nil)
				if err != nil {
					return err
				}
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
				resp, err := upstream.Client().Do(req)
				if err != nil {
					return err
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				return resp.Body.Close()
			}

			h := &WSHandler{
				GetStats: func() (*StatsResponse, error) {
					return &StatsResponse{Born: false}, nil
				},
				GetConfig: func() *ConfigState {
					return &ConfigState{Genesis: GenesisConfigState{}}
				},
				GetProviders: func() ProviderDirectory {
					mu.Lock()
					releaseBirth := betaRefused
					releaseRestore := betaRestoreRefused
					mu.Unlock()
					if releaseBirth {
						<-switchEntered
						switchReleaseOnce.Do(func() { close(switchRelease) })
					}
					if releaseRestore {
						<-restoreSwitchEntered
						restoreSwitchReleaseOnce.Do(func() { close(restoreSwitchRelease) })
					}
					return ProviderDirectory{Providers: []ProviderInfo{
						{
							Name:         "Alpha",
							APIType:      "openai",
							Endpoint:     upstream.URL + "/v1",
							Models:       []string{"m1"},
							DefaultModel: "m1",
							Chat:         true,
							Preselect:    true,
							HasKey:       false,
						},
						{
							Name:         "Beta",
							APIType:      "openai",
							Endpoint:     upstream.URL + "/v1",
							Models:       []string{"m2"},
							DefaultModel: "m2",
							Chat:         true,
							HasKey:       false,
						},
					}}
				},
				DiscoverModels: func(provider, baseURL, apiKey string) ([]string, bool, error) {
					if provider == "Beta" {
						if apiKey == "   " {
							mu.Lock()
							betaRefused = true
							mu.Unlock()
						}
						if apiKey == " beta-restore-bad " {
							mu.Lock()
							betaRestoreRefused = true
							mu.Unlock()
						}
						if err := llm.ValidateStaticAPIKey(provider, apiKey); err != nil {
							return nil, false, err
						}
						return []string{"m2"}, false, nil
					}
					mu.Lock()
					discoverKeys = append(discoverKeys, apiKey)
					mu.Unlock()
					if err := llm.ValidateStaticAPIKey(provider, apiKey); err != nil {
						return nil, false, err
					}
					if err := probeUpstream(apiKey); err != nil {
						return nil, false, err
					}
					if apiKey == "clean-key" {
						return []string{"m1-clean"}, false, nil
					}
					return []string{"m1-empty"}, false, nil
				},
				HandleGenesis: func(ctx context.Context, req *GenesisRequest) (string, error) {
					if req.Provider == "Alpha" && req.APIKey == " switch-key " {
						switchEnterOnce.Do(func() { close(switchEntered) })
						select {
						case <-switchRelease:
						case <-ctx.Done():
							return "", ctx.Err()
						}
						return "", llm.ValidateStaticAPIKey(req.Provider, req.APIKey)
					}
					mu.Lock()
					genesisKeys = append(genesisKeys, req.APIKey)
					mu.Unlock()
					if err := llm.ValidateStaticAPIKey(req.Provider, req.APIKey); err != nil {
						return "", err
					}
					if err := probeUpstream(req.APIKey); err != nil {
						return "", err
					}
					if req.APIKey == "" {
						return "", errors.New("genesis-accepted-empty")
					}
					return "", errors.New("genesis-accepted-clean")
				},
				RestoreNew: &RestoreNewHooks{
					Keys: func(sealed, passphrase []byte) (RestoreNewKeys, error) {
						return RestoreNewKeys{Identity: "id-fixture", HoldsSnapshotKey: true}, nil
					},
					Upload: func(snapshot, member string, body io.Reader) error {
						_, err := io.Copy(io.Discard, body)
						return err
					},
					Restore: func(ctx context.Context, snapshot string, provider *GenesisRequest) (RestoreNewDone, error) {
						if provider == nil {
							return RestoreNewDone{}, errors.New("missing provider")
						}
						if provider.Provider == "Alpha" && provider.APIKey == " restore-switch-key " {
							restoreSwitchEnterOnce.Do(func() { close(restoreSwitchEntered) })
							select {
							case <-restoreSwitchRelease:
							case <-ctx.Done():
								return RestoreNewDone{}, ctx.Err()
							}
							return RestoreNewDone{}, llm.ValidateStaticAPIKey(provider.Provider, provider.APIKey)
						}
						mu.Lock()
						restoreKeys = append(restoreKeys, provider.APIKey)
						mu.Unlock()
						if err := llm.ValidateStaticAPIKey(provider.Provider, provider.APIKey); err != nil {
							return RestoreNewDone{}, err
						}
						if err := probeUpstream(provider.APIKey); err != nil {
							return RestoreNewDone{}, err
						}
						if provider.APIKey == "" {
							return RestoreNewDone{}, errors.New("restore-accepted-empty")
						}
						return RestoreNewDone{}, errors.New("restore-accepted-clean")
					},
				},
			}

			s := New("127.0.0.1", 0, h)
			t.Cleanup(func() {
				switchReleaseOnce.Do(func() { close(switchRelease) })
				restoreSwitchReleaseOnce.Do(func() { close(restoreSwitchRelease) })
				_ = s.Shutdown(context.Background())
				mu.Lock()
				gotDiscover := append([]string(nil), discoverKeys...)
				gotGenesis := append([]string(nil), genesisKeys...)
				gotRestore := append([]string(nil), restoreKeys...)
				gotAuths := append([]string(nil), upstreamAuths...)
				mu.Unlock()

				wantDiscover := []string{"", " dummy-key ", "   ", "clean-key", ""}
				if !slices.Equal(gotDiscover, wantDiscover) {
					t.Errorf("DiscoverModels keys = %q, want %q", gotDiscover, wantDiscover)
				}
				wantSubmit := []string{" dummy-key ", "   ", "", "clean-key"}
				if !slices.Equal(gotGenesis, wantSubmit) {
					t.Errorf("HandleGenesis keys = %q, want %q", gotGenesis, wantSubmit)
				}
				if !slices.Equal(gotRestore, wantSubmit) {
					t.Errorf("RestoreNew keys = %q, want %q", gotRestore, wantSubmit)
				}
				wantAuths := []string{"", "Bearer clean-key", "", "Bearer clean-key", "", "", "Bearer clean-key"}
				if !slices.Equal(gotAuths, wantAuths) {
					t.Errorf("upstream Authorization headers = %q, want %q (refused firstboot inputs must make 0 upstream requests)", gotAuths, wantAuths)
				}
			})
			return s
		}, "/", `
const report = text => fetch('/__result', { method: 'POST', body: text, keepalive: true });
const fail = m => report('FAIL: ' + m);
const until = (fn, ms = 10000, label = 'condition') => new Promise((resolve, reject) => {
  const end = Date.now() + ms;
  const tick = () => {
    try {
      if (fn()) return resolve();
    } catch (e) {
      return reject(e);
    }
    if (Date.now() > end) return reject(new Error('timed out waiting for ' + label));
    setTimeout(tick, 20);
  };
  tick();
});
const $ = id => document.getElementById(id);
const fbKeyErr = () => $('fb-key-row') && $('fb-key-row').querySelector('[data-key-refusal="fb-apikey"]');
const fbRes = () => ($('fb-result') || { textContent: '' }).textContent;
const restoreSaid = () => (document.querySelector('[data-restore-said]') || { textContent: '' }).textContent;
const attachFile = (id, name, bytes) => {
  const f = new File([bytes], name);
  const dt = new DataTransfer();
  dt.items.add(f);
  $(id).files = dt.files;
};

(async () => {
  // Wait for initial auto-discovery with genuinely empty api_key.
  await until(() => {
    const fb = $('firstboot');
    const sel = $('fb-model');
    const btn = $('fb-birth');
    return fb && fb.classList.contains('on') && $('fb-apikey') && sel && sel.value === 'm1-empty' && btn && !btn.disabled;
  }, 10000, 'initial firstboot discovery');

  // 1. Discover path (views/firstrun/start.js:258): refusal must appear inside #fb-key-row beside #fb-apikey.
  $('fb-apikey').value = ' dummy-key ';
  $('fb-apikey').dispatchEvent(new Event('change'));
  await until(() => fbKeyErr() && !fbKeyErr().hidden && fbKeyErr().textContent.includes('leading and trailing whitespace'), 5000, 'discover padded refusal at fb-key-row');
  if (fbKeyErr().previousElementSibling !== $('fb-apikey')) return fail('fb-key-err not directly beside #fb-apikey');
  if (fbKeyErr().textContent.includes('dummy-key')) return fail('discover refusal leaked secret: ' + fbKeyErr().textContent);
  if (fbRes().includes('whitespace')) return fail('discover key refusal went to #fb-result instead of #fb-key-row: ' + fbRes());

  $('fb-apikey').value = '   ';
  $('fb-apikey').dispatchEvent(new Event('change'));
  await until(() => fbKeyErr() && !fbKeyErr().hidden && fbKeyErr().textContent.includes('contains only whitespace'), 5000, 'discover spaces-only refusal at fb-key-row');

  // Valid correction clears the field-level refusal.
  $('fb-apikey').value = 'clean-key';
  $('fb-apikey').dispatchEvent(new Event('change'));
  await until(() => $('fb-model').value === 'm1-clean' && fbKeyErr().hidden && fbKeyErr().textContent === '', 5000, 'discover clean clears fb-key-err');

  // 2. Genesis path (views/firstrun/start.js:407) — set value directly without dispatching change.
  const submitBirthRefused = async (key, wantText, label) => {
    $('fb-apikey').value = key;
    $('fb-birth').click();
    await until(() => !$('fb-birth').disabled && !fbKeyErr().hidden && fbKeyErr().textContent.includes(wantText), 5000, label);
    if (fbRes() !== '') throw new Error('genesis key refusal left stale text in #fb-result: ' + JSON.stringify(fbRes()));
  };
  await submitBirthRefused(' dummy-key ', 'leading and trailing whitespace', 'genesis padded refusal at fb-key-row');
  if (fbKeyErr().textContent.includes('dummy-key')) return fail('genesis refusal leaked secret: ' + fbKeyErr().textContent);
  await submitBirthRefused('   ', 'contains only whitespace', 'genesis spaces-only refusal at fb-key-row');

  const submitBirthAccepted = async (key, wantText, label) => {
    $('fb-apikey').value = key;
    $('fb-birth').click();
    await until(() => !$('fb-birth').disabled && fbRes().includes(wantText) && fbKeyErr().hidden && fbKeyErr().textContent === '', 5000, label);
  };
  await submitBirthAccepted('', 'genesis-accepted-empty', 'genesis empty clears fb-key-err');
  await submitBirthAccepted('clean-key', 'genesis-accepted-clean', 'genesis clean clears fb-key-err');

  // A late or unrelated genesis key refusal (including empty request_id) must not paint #fb-key-err.
  const { S } = await import('/state.js');
  S.birthKeyRefused('provider "Alpha": api_key contains only whitespace', 'stale-late-request');
  S.birthKeyRefused('provider "Alpha": api_key contains only whitespace', '');
  if (!fbKeyErr().hidden || fbKeyErr().textContent !== '') {
    return fail('late/unrelated genesis key refusal painted #fb-key-err: ' + JSON.stringify(fbKeyErr().textContent));
  }

  // Provider switch while Alpha's birth is in flight:
  // Alpha's matching refusal settles Begin without painting Beta's field or clearing Beta's feedback.
  $('fb-apikey').value = ' switch-key ';
  $('fb-birth').click();
  await until(() => $('fb-birth').disabled && $('fb-birth').textContent === 'Beginning…', 5000, 'Alpha birth in flight');
  // Switch to Beta while Alpha's birth is still pending, establish Beta's own spaces-only field refusal,
  // then causally release Alpha's held birth refusal via query('providers').
  const { query } = await import('/ws.js');
  $('fb-provider').value = '1';
  $('fb-provider').onchange();
  await until(() => $('fb-model').value === 'm2', 5000, 'Beta selected');
  $('fb-apikey').value = '   ';
  $('fb-apikey').dispatchEvent(new Event('change'));
  await until(() => !fbKeyErr().hidden && fbKeyErr().textContent.includes('Beta') && fbKeyErr().textContent.includes('contains only whitespace'), 5000, 'Beta refusal shown');
  query('providers');
  await until(() => !$('fb-birth').disabled && $('fb-birth').textContent !== 'Beginning…', 5000, 'Alpha birth settled after switch to Beta');
  if (fbRes() !== '') {
    return fail('Alpha stale progress remained in #fb-result after switch to Beta: ' + JSON.stringify(fbRes()));
  }
  if (fbKeyErr().hidden || !fbKeyErr().textContent.includes('Beta') || !fbKeyErr().textContent.includes('contains only whitespace')) {
    return fail('Alpha refusal overwrote or cleared Beta field feedback: ' + JSON.stringify(fbKeyErr().textContent));
  }
  if (fbKeyErr().textContent.includes('Alpha') || fbKeyErr().textContent.includes('leading and trailing')) {
    return fail('Alpha refusal leaked onto Beta field: ' + JSON.stringify(fbKeyErr().textContent));
  }
  // Switch back to Alpha before running restore checks (so restore submits against Alpha as asserted).
  $('fb-provider').value = '0';
  $('fb-provider').onchange();
  await until(() => $('fb-model').value === 'm1-empty' && fbKeyErr().hidden, 5000, 'returned to Alpha');

  // 3. Firstboot restore path (firstboot-restore.js:147).
  $('fb-restore-open').click();
  await until(() => $('fbr-escrow') && $('fbr-pass') && $('fbr-keys'), 5000, 'restore keys step');
  attachFile('fbr-escrow', 'escrow-fixture.age', new Uint8Array([7, 8, 9]));
  $('fbr-pass').value = 'fixture-pass';
  $('fbr-keys').click();
  await until(() => $('fbr-snap') && $('fbr-send'), 5000, 'restore snapshot step');
  attachFile('fbr-snap', 'ledger-20261124T000000Z-seq1-ondemand.tar.age', new Uint8Array([1, 2, 3]));
  $('fbr-send').click();
  await until(() => $('fbr-restore'), 5000, 'restore button');

  const submitRestoreRefused = async (key, wantText, label) => {
    $('fb-apikey').value = key;
    $('fbr-restore').click();
    await until(() => $('fbr-restore') && !$('fbr-restore').disabled && !fbKeyErr().hidden && fbKeyErr().textContent.includes(wantText), 5000, label);
    if (restoreSaid().includes(wantText)) throw new Error('restore key refusal went to [data-restore-said]: ' + restoreSaid());
  };
  await submitRestoreRefused(' dummy-key ', 'leading and trailing whitespace', 'restore padded refusal at fb-key-row');
  if (fbKeyErr().textContent.includes('dummy-key')) return fail('restore refusal leaked secret: ' + fbKeyErr().textContent);
  await submitRestoreRefused('   ', 'contains only whitespace', 'restore spaces-only refusal at fb-key-row');

  const submitRestoreAccepted = async (key, wantText, label) => {
    $('fb-apikey').value = key;
    $('fbr-restore').click();
    await until(() => $('fbr-restore') && !$('fbr-restore').disabled && restoreSaid().includes(wantText) && fbKeyErr().hidden && fbKeyErr().textContent === '', 5000, label);
  };
  await submitRestoreAccepted('', 'restore-accepted-empty', 'restore empty clears fb-key-err');
  await submitRestoreAccepted('clean-key', 'restore-accepted-clean', 'restore clean clears fb-key-err');

  // Provider switch while Alpha's restore is in flight:
  // Alpha's refusal lands in restore's own message ([data-restore-said]) without painting or clearing Beta's field.
  $('fb-apikey').value = ' restore-switch-key ';
  $('fbr-restore').click();
  await until(() => $('fbr-restore') && $('fbr-restore').disabled, 5000, 'Alpha restore in flight');
  $('fb-provider').value = '1';
  $('fb-provider').onchange();
  await until(() => $('fb-model').value === 'm2', 5000, 'switched to Beta during restore');
  $('fb-apikey').value = ' beta-restore-bad ';
  $('fb-apikey').dispatchEvent(new Event('change'));
  await until(() => !fbKeyErr().hidden && fbKeyErr().textContent.includes('Beta') && fbKeyErr().textContent.includes('leading and trailing whitespace'), 5000, 'Beta field refusal shown during restore');
  query('providers');
  await until(() => $('fbr-restore') && !$('fbr-restore').disabled && restoreSaid().includes('Alpha') && restoreSaid().includes('leading and trailing whitespace'), 5000, 'Alpha restore refusal landed in restore panel');
  if (fbKeyErr().hidden || !fbKeyErr().textContent.includes('Beta')) {
    return fail('Alpha restore refusal overwrote or cleared Beta field feedback: ' + JSON.stringify(fbKeyErr().textContent));
  }
  if (fbKeyErr().textContent.includes('Alpha')) {
    return fail('Alpha restore refusal leaked onto Beta field: ' + JSON.stringify(fbKeyErr().textContent));
  }

  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`)
	})
}
