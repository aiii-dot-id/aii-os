package dashboard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

const wantBase023SettingsSHA256 = "808d6ccb9329f9e28832ba57f02e5c126382c5551e7c63b19840281ccaf57cf3"

func verifyServedSettingsOverlay(s *Server, host, wantDigest string) (status int, gotDigest string, err error) {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/views/settings.js", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(rec, req)
	sum := sha256.Sum256(rec.Body.Bytes())
	got := hex.EncodeToString(sum[:])
	if rec.Code != http.StatusOK {
		return rec.Code, got, fmt.Errorf("GET /views/settings.js status = %d, want 200", rec.Code)
	}
	if got != wantDigest {
		return rec.Code, got, fmt.Errorf("served /views/settings.js sha256 = %s, want %s", got, wantDigest)
	}
	return rec.Code, got, nil
}

func TestApprovedBaseSettingsOverlayOpensModelPage(t *testing.T) {
	fixture := filepath.Join("testdata", "overlay-0.2.3-base", "views", "settings.js")
	baseBytes, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read base settings.js fixture: %v", err)
	}
	sum := sha256.Sum256(baseBytes)
	if got := hex.EncodeToString(sum[:]); got != wantBase023SettingsSHA256 {
		t.Fatalf("base settings.js fixture digest mismatch: got %s want %s", got, wantBase023SettingsSHA256)
	}
	shippedBytes, err := staticFS.ReadFile("static/views/settings.js")
	if err != nil {
		t.Fatalf("read embedded shipped static/views/settings.js: %v", err)
	}
	shippedSum := sha256.Sum256(shippedBytes)
	shippedDigest := hex.EncodeToString(shippedSum[:])
	if shippedDigest == wantBase023SettingsSHA256 {
		t.Fatalf("embedded shipped views/settings.js unexpectedly matches 0.2.3 base digest %s", shippedDigest)
	}

	makeServer := func(t *testing.T, approve bool) *Server {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "ui")
		writeOverlay(t, dir, "views/settings.js", string(baseBytes))
		s := New("127.0.0.1", 0, &WSHandler{
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: true, Name: "Mira", Version: "0.2.3-test"}, nil
			},
			GetConfig: func() *ConfigState {
				return &ConfigState{
					LLM: LLMConfigState{
						Provider:         "fixture",
						Model:            "base",
						ResolvedProvider: "fixture",
						ResolvedModel:    "base",
						TimeoutSeconds:   120,
					},
					Dashboard: DashboardState{Host: "127.0.0.1", Port: 8180, TLS: false},
				}
			},
			GetProviders: func() ProviderDirectory {
				return ProviderDirectory{
					Providers: []ProviderInfo{
						{Name: "fixture", Default: true, Chat: true, Models: []string{"base", "draft", "deep"}},
					},
				}
			},
		})
		s.SetUIOverlay(dir)
		if approve {
			approveOverlay(t, s, dir, "views/settings.js")
		}
		return s
	}

	t.Run("shipped_fallback_rejected_by_digest_check", func(t *testing.T) {
		const testHost = "127.0.0.1:8080"
		s := makeServer(t, false)
		s.AllowHost(testHost)
		status, got, err := verifyServedSettingsOverlay(s, testHost, wantBase023SettingsSHA256)
		if err == nil {
			t.Fatalf("expected unapproved overlay fallback to fail 0.2.3 digest check, but got matching %s", got)
		}
		if status != http.StatusOK {
			t.Fatalf("unapproved overlay fallback status = %d, want 200 (err=%v)", status, err)
		}
		if got != shippedDigest {
			t.Fatalf("unapproved overlay fallback served sha256 = %s, want embedded shipped %s", got, shippedDigest)
		}
	})

	t.Run("approved_023_overlay_opens_model", func(t *testing.T) {
		const driver = `
(async () => {
  const { ready } = await import('/recovery.js');
  await ready;
  await until(() => document.getElementById('p-name')?.textContent === 'Mira', 5000);

  location.hash = '#/settings/model';

  const readPartFailure = () => {
    const pf = document.getElementById('part-failure');
    if (!pf) return { title: '', err: '' };
    const paras = Array.from(pf.querySelectorAll(':scope > div > p'), p => (p.textContent || '').trim());
    return { title: paras[0] || '', err: paras[1] || '' };
  };

  await until(() => {
    const inp = document.getElementById('cfg-model');
    if (inp && inp.list && inp.list.id === 'cfg-model-list' && inp.list.options.length === 3) return true;
    const pf = readPartFailure();
    return pf.title === 'Settings did not open.' && pf.err.length > 0;
  }, 6000);

  const input = document.getElementById('cfg-model');
  if (!input || !input.list || input.list.id !== 'cfg-model-list') {
    await until(() => {
      const pf = readPartFailure();
      return pf.title === 'Settings did not open.' && pf.err.length > 0;
    }, 1500);
    const pf = readPartFailure();
    const note = document.getElementById('place-note')?.textContent || '';
    const stackText = document.getElementById('settings-stack')?.textContent || '';
    return fail('Settings -> Model did not render under approved base views/settings.js (partTitle=' + JSON.stringify(pf.title) + '; partErr=' + JSON.stringify(pf.err) + '; note=' + note + ', stack=' + stackText.slice(0, 120) + ')');
  }
  if (document.getElementById('part-failure')) {
    return fail('unexpected #part-failure alert rendered while Settings -> Model is open');
  }
  const gotModels = Array.from(input.list.options, o => o.value);
  const wantModels = ['base', 'draft', 'deep'];
  if (gotModels.length !== wantModels.length || wantModels.some((m, i) => gotModels[i] !== m)) {
    return fail('Settings -> Model rendered with wrong model choices: got=' + JSON.stringify(gotModels) + ', want=' + JSON.stringify(wantModels));
  }

  const settingsMod = await import('/views/settings.js');
  if ('provKeyRefusal' in settingsMod) {
    return fail('browser loaded shipped views/settings.js with provKeyRefusal instead of 0.2.3 overlay');
  }

  const manage = document.querySelector('[data-prov-manage="0"]');
  if (!manage) return fail('provider manage button missing under approved base views/settings.js');
  manage.click();
  await until(() => !!document.getElementById('pv-key-0'), 4000);
  if (!document.getElementById('pv-key-0')) {
    return fail('provider editor did not open under approved base views/settings.js');
  }
  if (document.querySelector('[data-key-refusal="pv-key-0"]')) {
    return fail('unexpected key refusal rendered under approved base views/settings.js');
  }
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`
		var mu sync.Mutex
		var curServer *Server
		var servedDigests []string
		routes := map[string]http.HandlerFunc{
			"/views/settings.js": func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				s := curServer
				mu.Unlock()
				r2 := r.Clone(r.Context())
				r2.Header.Del("Accept-Encoding")
				rec := httptest.NewRecorder()
				s.server.Handler.ServeHTTP(rec, r2)
				sum := sha256.Sum256(rec.Body.Bytes())
				digest := hex.EncodeToString(sum[:])
				mu.Lock()
				servedDigests = append(servedDigests, fmt.Sprintf("%d:%s", rec.Code, digest))
				mu.Unlock()
				for k, v := range rec.Header() {
					w.Header()[k] = v
				}
				w.WriteHeader(rec.Code)
				_, _ = w.Write(rec.Body.Bytes())
			},
		}
		runDashboardSized(t, func(t *testing.T) *Server {
			s := makeServer(t, true)
			mu.Lock()
			curServer = s
			servedDigests = nil
			mu.Unlock()
			t.Cleanup(func() {
				mu.Lock()
				got := append([]string(nil), servedDigests...)
				mu.Unlock()
				if len(got) == 0 {
					t.Errorf("browser never requested /views/settings.js")
					return
				}
				wantEntry := "200:" + wantBase023SettingsSHA256
				for _, entry := range got {
					if entry != wantEntry {
						t.Errorf("browser received /views/settings.js %s, want %s", entry, wantEntry)
					}
				}
			})
			return s
		}, "/", shellDriver+driver, 0, 0, routes)
	})
}

func TestShippedModelEditorReadsProvKeyRefusalLiveAfterStateChange(t *testing.T) {
	runDashboardInEachEngine(t, func(t *testing.T) *Server {
		var mu sync.Mutex
		savedKey := "saved-secret"
		var receivedKeys []string
		s := New("127.0.0.1", 0, &WSHandler{
			GetStats: func() (*StatsResponse, error) {
				return &StatsResponse{Born: true, Name: "Mira", Version: "0.2.3-test"}, nil
			},
			GetConfig: func() *ConfigState {
				return &ConfigState{
					LLM: LLMConfigState{
						Provider:         "Alpha",
						Model:            "alpha-m",
						ResolvedProvider: "Alpha",
						ResolvedModel:    "alpha-m",
					},
					Dashboard: DashboardState{Host: "127.0.0.1", Port: 8180, TLS: false},
				}
			},
			GetProviders: func() ProviderDirectory {
				mu.Lock()
				hasKey := savedKey != ""
				mu.Unlock()
				return ProviderDirectory{
					Providers: []ProviderInfo{
						{Name: "Alpha", APIType: "openai", Endpoint: "http://127.0.0.1:1/v1", DefaultModel: "alpha-m", Default: true, Chat: true, HasKey: hasKey, Models: []string{"alpha-m"}},
					},
				}
			},
			SetProvider: func(in ProviderEdit) error {
				mu.Lock()
				receivedKeys = append(receivedKeys, in.APIKey)
				mu.Unlock()
				if err := llm.ValidateStaticAPIKey(in.Name, in.APIKey); err != nil {
					return err
				}
				mu.Lock()
				if in.APIKey != "" {
					savedKey = in.APIKey
				}
				mu.Unlock()
				return nil
			},
		})
		t.Cleanup(func() {
			mu.Lock()
			got := append([]string(nil), receivedKeys...)
			mu.Unlock()
			want := []string{" bad-key ", ""}
			if !slices.Equal(got, want) {
				t.Errorf("SetProvider received keys = %q, want %q", got, want)
			}
		})
		return s
	}, "/", shellDriver+`
(async () => {
  const { ready } = await import('/recovery.js');
  await ready;
  const { S } = await import('/state.js');
  const stackText = () => (document.getElementById('settings-stack') || { textContent: '' }).textContent;
  await until(() => S.connected && S.providersLoaded && typeof S.openSettings === 'function', 8000);
  if (!(S.connected && S.providersLoaded && typeof S.openSettings === 'function')) {
    return fail('settings never became ready');
  }
  S.openSettings('providers');

  await until(() => !!document.querySelector('[data-prov-manage="0"]'), 5000);
  if (!document.querySelector('[data-prov-manage="0"]')) {
    return fail('provider manage button missing');
  }
  document.querySelector('[data-prov-manage="0"]').click();
  await until(() => !!document.getElementById('pv-key-0') && !!document.querySelector('[data-prov-commit="0"]'), 5000);
  if (!document.getElementById('pv-key-0') || !document.querySelector('[data-prov-commit="0"]')) {
    return fail('provider editor did not open');
  }

  if (document.querySelector('[data-key-refusal="pv-key-0"]')) {
    return fail('initial editor render unexpectedly showed a key refusal before state change');
  }

  // Mutate provider state after module load by submitting a malformed key;
  // model.js must read the updated namespace export on redraw.
  document.getElementById('pv-key-0').value = ' bad-key ';
  document.querySelector('[data-prov-commit="0"]').click();
  await until(() => {
    const el = document.querySelector('[data-key-refusal="pv-key-0"]');
    return !!(el && el.textContent.includes('leading and trailing whitespace'));
  }, 5000);

  const errEl = document.querySelector('[data-key-refusal="pv-key-0"]');
  if (!errEl || !errEl.textContent.includes('leading and trailing whitespace')) {
    return fail('shipped provider editor did not display provKeyRefusal after state change');
  }

  // Subsequent valid save: explicitly verify server-acknowledged save text,
  // editor closure, and cleared refusal (shellDriver.until resolves on timeout).
  document.getElementById('pv-key-0').value = '';
  document.querySelector('[data-prov-commit="0"]').click();
  await until(() => stackText().includes('Saved — Alpha.') && !document.getElementById('pv-key-0') && !document.querySelector('[data-key-refusal="pv-key-0"]'), 5000);
  if (!stackText().includes('Saved — Alpha.')) {
    return fail('valid save was not acknowledged on settings stack: ' + stackText().slice(0, 160));
  }
  if (document.getElementById('pv-key-0')) {
    return fail('provider editor remained open after acknowledged save');
  }
  if (document.querySelector('[data-key-refusal="pv-key-0"]')) {
    return fail('refusal remained after acknowledged save');
  }
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`)
}
