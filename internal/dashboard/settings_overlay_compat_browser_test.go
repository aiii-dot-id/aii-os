package dashboard

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestApprovedBaseSettingsOverlayWorksWithShippedAssets(t *testing.T) {
	const wantBaseSettingsSHA256 = "808d6ccb9329f9e28832ba57f02e5c126382c5551e7c63b19840281ccaf57cf3"
	fixture := filepath.Join("testdata", "overlay-0.2.3-base", "views", "settings.js")
	baseBytes, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read base settings.js fixture: %v", err)
	}
	sum := sha256.Sum256(baseBytes)
	if got := hex.EncodeToString(sum[:]); got != wantBaseSettingsSHA256 {
		t.Fatalf("base settings.js fixture digest mismatch: got %s want %s", got, wantBaseSettingsSHA256)
	}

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
	approveOverlay(t, s, dir, "views/settings.js")

	const driver = `
(async () => {
  const { ready } = await import('/recovery.js');
  await ready;
  await until(() => document.getElementById('p-name')?.textContent === 'Mira', 5000);

  // Open Settings -> Model; base views/settings.js is served as the sole approved overlay.
  location.hash = '#/settings/model';

  await until(() => {
    const inp = document.getElementById('cfg-model');
    return !!(inp && inp.list && inp.list.id === 'cfg-model-list' && inp.list.options.length === 3);
  }, 6000);

  const input = document.getElementById('cfg-model');
  if (!input || !input.list || input.list.id !== 'cfg-model-list') {
    const note = document.getElementById('place-note')?.textContent || '';
    const stackText = document.getElementById('settings-stack')?.textContent || '';
    return fail('Settings -> Model did not render under approved base views/settings.js (note=' + note + ', stack=' + stackText.slice(0, 120) + ')');
  }

  const loadedKeep = performance.getEntriesByType('resource').some(e => {
    try { return new URL(e.name).pathname === '/views/settings/keep.js'; } catch { return false; }
  });
  if (!loadedKeep) return fail('approved base views/settings.js did not resolve /views/settings/keep.js');

  const list = input.list;
  input.focus();
  input.value = 'dr';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.setSelectionRange(2, 2);

  const stack = document.getElementById('settings-stack');
  const detached = [];
  const mo = new MutationObserver(rs => {
    for (const r of rs) {
      for (const n of [...r.removedNodes, ...r.addedNodes]) {
        if (n === input || n === list || (n.contains && (n.contains(input) || n.contains(list)))) {
          detached.push(n.nodeName);
        }
      }
    }
  });
  mo.observe(stack, { childList: true, subtree: true });

  const { S } = await import('/state.js');
  const { renderSettings } = await import('/views/settings.js');
  S.config = {
    ...S.config,
    llm: { ...S.config.llm, resolved_model: 'live-status-1', timeout_seconds: 325 },
  };
  S.providers = [{ name: 'fixture', default: true, chat: true, models: ['base', 'draft', 'deep', 'wide'] }];
  renderSettings();

  for (const r of mo.takeRecords()) {
    for (const n of [...r.removedNodes, ...r.addedNodes]) {
      if (n === input || n === list || (n.contains && (n.contains(input) || n.contains(list)))) {
        detached.push(n.nodeName);
      }
    }
  }
  mo.disconnect();

  if (detached.length > 0) return fail('redraw detached or reinserted model field/datalist: ' + detached.join(','));
  if (document.getElementById('cfg-model') !== input || !input.isConnected) return fail('model field node was replaced');
  if (input.list !== list || !list.isConnected) return fail('datalist node was replaced');
  if (document.activeElement !== input) return fail('focus left model field');
  if (input.value !== 'dr' || input.selectionStart !== 2 || input.selectionEnd !== 2) {
    return fail('typed text or caret lost: val=' + input.value + ' sel=' + input.selectionStart + ',' + input.selectionEnd);
  }
  const opts = [...list.options].map(o => o.value).join(',');
  if (opts !== 'base,draft,deep,wide') return fail('datalist did not follow provider update: ' + opts);
  if (document.getElementById('cfg-timeout')?.value !== '325') {
    return fail('surrounding settings control did not follow config update: ' + document.getElementById('cfg-timeout')?.value);
  }
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`
	runDashboardInEngines(t, s, "/", shellDriver+driver)
}
