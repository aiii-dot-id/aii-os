package dashboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func firstRunPage(script string) string {
	return `<!doctype html><div class="fb on" id="firstboot"></div><script type="module">
import { S } from './state.js';
import { frames, setConnected } from './ws.js';
import { renderProviderOptions, discoveryAnswered, acceptDiscoveryResponse, firstbootConnectionLost } from './views/firstrun/start.js';
import { assert, run } from './__harness.js';
const $ = id => document.getElementById(id);
const sent = since => frames.slice(since);
const hosted = { name: 'OpenAI', endpoint: 'https://api.openai.test/v1', models: ['o-small'], default_model: 'o-small', chat: true };
const pickRow = id => { const r = document.querySelector('[data-row="' + id + '"] input'); r.checked = true; r.dispatchEvent(new Event('change')); };
run(() => {
` + script + `
});
</script>`
}

func TestOnePressStart(t *testing.T) {
	scenarios := map[string]string{
		"local-model-one-press": `
  S.providers = [
    { name: 'Local server', endpoint: 'http://127.0.0.1:8080/v1', local: true, models: ['llama-3.3-70b'], default_model: 'llama-3.3-70b', chat: true, preselect: true, preselect_why: 'found on this computer' },
    hosted,
    { name: 'Anthropic', endpoint: 'https://api.anthropic.test/v1', models: ['a-small'], default_model: 'a-small', chat: true },
  ];
  renderProviderOptions();
  const rec = document.querySelector('[data-row="rec"]');
  assert(rec && rec.querySelector('input').checked, 'the model found on this computer is not chosen for you');
  const said = rec.textContent;
  // "{model}, local": a local entry may
  // be on the person's network, so its label does not say "on this computer".
  // The row's own looking line ("Looking for a model on this computer…") is
  // about where the page looks, which is this computer, so only the label is
  // checked.
  assert(said.includes('llama-3.3-70b, local') && !said.includes('llama-3.3-70b, on this computer') && said.includes('Recommended') && said.includes('Found running here. Private, and no key needed.'), 'the first row does not say what already works and why: ' + said);
  assert([...document.querySelectorAll('[data-row]')].map(r => r.dataset.row).join() === 'rec,OpenAI,Anthropic,other', 'the rows are not the one that works, OpenAI, Anthropic and Another service');
  assert(!$('fb-notes'), 'first run still draws a notes checkbox');
  const asked = frames.filter(f => f.type === 'query' && f.query === 'discover').at(-1);
  assert(asked && asked.base_url === 'http://127.0.0.1:8080/v1', 'the local model was not asked for its models at its address');
  assert(acceptDiscoveryResponse(asked.request_id, 'Local server'), 'the answer to the ask was refused');
  discoveryAnswered(['llama-3.3-70b']);
  const before = frames.length;
  $('fb-birth').click();
  const out = sent(before);
  assert(out.length === 1 && out[0].type === 'genesis', 'one press did not ask for the birth, and only that: ' + JSON.stringify(out));
  assert(out[0].genesis.provider === 'Local server' && out[0].genesis.endpoint === 'http://127.0.0.1:8080/v1' && out[0].genesis.model === 'llama-3.3-70b', 'the birth was not asked at the model that answered: ' + JSON.stringify(out[0]));`,

		"a-configured-name-not-listed": `
  S.providers = [
    { name: 'Ollama', endpoint: 'http://127.0.0.1:11434/v1', local: true, models: ['gone', 'live'], default_model: 'gone', preselect_model: 'live', chat: true, preselect: true },
    hosted,
  ];
  renderProviderOptions();
  const said = document.querySelector('[data-row="rec"]').textContent;
  assert(said.includes('live, local') && !said.includes('gone'), 'the recommendation names a model its server does not list: ' + said);
  const asked = frames.filter(f => f.type === 'query' && f.query === 'discover').at(-1);
  assert(acceptDiscoveryResponse(asked.request_id, 'Ollama'), 'the answer to the ask was refused');
  discoveryAnswered(['live', 'also']);
  assert($('fb-model').value === 'live', 'the discovery left no model chosen, or another: ' + $('fb-model').value);
  const before = frames.length;
  $('fb-birth').click();
  const out = sent(before);
  assert(out.length === 1 && out[0].type === 'genesis' && out[0].genesis.model === 'live', 'the birth was not asked at the model the server lists: ' + JSON.stringify(out));`,

		"rows-kept-through-a-choice-and-a-reply": `
  S.providers = [hosted, { name: 'Anthropic', endpoint: 'https://api.anthropic.test/v1', models: ['a-small'], default_model: 'a-small', chat: true }];
  renderProviderOptions();
  const radio = id => document.querySelector('[data-row="' + id + '"] input');
  const first = radio('OpenAI'), second = radio('Anthropic');
  first.focus();
  pickRow('OpenAI');
  assert(radio('OpenAI') === first && document.activeElement === first, 'choosing a row drew the rows again: the focus is on ' + (document.activeElement && document.activeElement.outerHTML));
  pickRow('Anthropic');
  second.focus();
  assert(radio('OpenAI') === first && radio('Anthropic') === second && document.activeElement === second, 'moving the choice drew the rows again');
  assert(second.checked && !first.checked && second.closest('[data-row]').classList.contains('is-on') && !first.closest('[data-row]').classList.contains('is-on'), 'the mark did not move with the choice');
  assert($('fb-detail').parentElement === second.closest('[data-row]') && !$('fb-detail').hidden, 'the detail did not move under the chosen row');
  S.providers = S.providers.map(p => Object.assign({}, p));
  renderProviderOptions();
  assert(radio('Anthropic') === second && document.activeElement === second && second.checked, 'a reply that changes nothing drew the rows again, or moved the choice');
  $('fb-apikey').focus();
  renderProviderOptions();
  assert(document.activeElement === $('fb-apikey'), 'a reply took the focus from the field being typed in');
  second.focus();
  S.providers = [hosted, { name: 'Anthropic', endpoint: 'https://api.anthropic.test/v1', models: ['a-small'], default_model: 'a-small', chat: true }, { name: 'Local server', endpoint: 'http://127.0.0.1:8080/v1', local: true, models: ['m'], default_model: 'm', chat: true, preselect: true }];
  renderProviderOptions();
  const again = radio('Anthropic');
  assert(document.querySelector('[data-row="rec"]') && again === second && document.activeElement === again && again.checked, 'rows drawn again did not keep the focus and the choice on the same row');`,

		"begin-waits-for-a-model": `
  S.providers = [hosted, { name: 'Anthropic', endpoint: 'https://api.anthropic.test/v1', models: ['a-small'], default_model: 'a-small', chat: true }];
  renderProviderOptions();
  assert($('fb-birth').disabled && $('fb-result').textContent === 'Choose a model first.', 'with nothing chosen Begin can be pressed, or does not say why: ' + $('fb-birth').disabled + ' "' + $('fb-result').textContent + '"');
  const before = frames.length;
  $('fb-birth').click();
  assert(!sent(before).some(f => f.type === 'genesis' || f.type === 'config_set'), 'a press with nothing chosen asked for something: ' + JSON.stringify(sent(before)));
  pickRow('Anthropic');
  assert(!$('fb-birth').disabled && $('fb-result').textContent === '', 'with a model chosen Begin still waits: "' + $('fb-result').textContent + '"');`,
	}

	old, err := os.ReadFile(filepath.Join("testdata", "overlay-0.2.0", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	html := string(old)
	from, to := strings.Index(html, `<div class="fb" id="firstboot">`), strings.Index(html, `<div id="fb-restore-body" hidden></div>`)
	if from < 0 || to < from {
		t.Fatal("0.2.0's index.html fixture has no first-run form")
	}
	oldForm := html[from:to] + `<div id="fb-restore-body" hidden></div></div></div></div>`
	oldPage := strings.Replace(firstRunPage(`
  S.providers = [hosted];
  renderProviderOptions();
  assert(!$('fb-choices') && !$('fb-notes') && $('fb-birth').textContent === 'Birth', 'the screen drew over the old form');
  $('fb-provider').value = '0'; $('fb-provider').onchange();
  $('fb-apikey').value = ' dummy-key ';
  const beforeRefused = frames.length;
  $('fb-birth').click();
  const refused = sent(beforeRefused);
  assert(refused.length === 1 && refused[0].type === 'genesis' && refused[0].genesis.api_key === ' dummy-key ', 'old form did not preserve raw key: ' + JSON.stringify(refused));
  // Unrelated or empty request_id must not create #fb-key-err or re-enable Begin.
  S.birthKeyRefused('provider "OpenAI": api_key contains only whitespace', 'unrelated-request-id');
  S.birthKeyRefused('provider "OpenAI": api_key contains only whitespace', '');
  assert(!$('fb-key-err') && $('fb-birth').disabled, 'unrelated or empty-id key refusal touched active old-form birth');
  // Matching refusal attaches #fb-key-err beside #fb-apikey and clears stale progress text.
  S.birthKeyRefused('provider "OpenAI": api_key has leading and trailing whitespace', refused[0].request_id);
  const oldErr = $('fb-key-err');
  assert(oldErr && !oldErr.hidden && oldErr.previousElementSibling === $('fb-apikey') && oldErr.textContent.includes('leading and trailing whitespace'), 'old form did not attach refusal beside #fb-apikey');
  assert($('fb-result').textContent === '' && !$('fb-birth').disabled, 'old form kept stale progress text or stayed disabled: ' + JSON.stringify($('fb-result').textContent));
  // Valid correction clears #fb-key-err and submits the clean key.
  $('fb-apikey').value = 'k';
  const before = frames.length;
  $('fb-birth').click();
  const out = sent(before);
  assert(oldErr.hidden && oldErr.textContent === '', 'valid old-form submit did not clear #fb-key-err');
  assert(out.length === 1 && out[0].type === 'genesis' && out[0].genesis.provider === 'OpenAI' && out[0].genesis.api_key === 'k', 'the old form did not begin a birth: ' + JSON.stringify(out));`),
		`<div class="fb on" id="firstboot"></div>`, oldForm, 1)
	t.Run("an-old-form-still-begins", func(t *testing.T) {
		runPageInEngines(t, oldPage, substrateModules(t))
	})
	for name, script := range scenarios {
		name, script := name, script
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(script, "assert(") {
				t.Fatal("a scenario with nothing to assert")
			}
			runPageInEngines(t, firstRunPage(script), substrateModules(t))
		})
	}
}

func TestFirstRunIsThePageAtEveryAddress(t *testing.T) {
	s := New("127.0.0.1", 0, &WSHandler{
		GetStats: func() (*StatsResponse, error) { return &StatsResponse{}, nil },
		GetProviders: func() ProviderDirectory {
			return ProviderDirectory{Providers: []ProviderInfo{{Name: "OpenAI", Endpoint: "https://api.openai.test/v1", Chat: true, Models: []string{"o-small"}}}}
		},
	})
	runDashboardInEngines(t, s, "/", shellDriver+`
const cases = [
  ['#/home', ''], ['#/settings/model', ''], ['#/settings/substrate', ''], ['#/settings', ''], ['#/identity', ''], ['#/identity/record/3', ''],
  ['#/projects', ''], ['#/chat', ''], ['', 'settings'], ['', 'home'], ['', 'identity'],
];
// An old Settings name may already read as its new place, from the design
// (Substrate is the first section of Model): the same place, not a move
// away. Which one shows depends on whether views/settings.js, the only
// file that knows the new names, has loaded yet.
const newPlace = { '#/settings/substrate': '#/settings/model', '#/home': '#/chat' };
// Drawn: it has a box and can be seen (a view not open keeps its box,
// hidden by visibility).
const drawn = el => !!el && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
(async () => {
  const { ready } = await import('/recovery.js');
  await ready;
  let i = +(sessionStorage.getItem('fr-case') || '-1');
  if (i >= 0) {
    const [hash, kept] = cases[i];
    const at = hash || ('a kept view of ' + kept);
    const screen = document.getElementById('firstboot');
    await until(() => screen && screen.classList.contains('on') && drawn(document.getElementById('fb-birth')) && document.querySelector('[data-row]'));
    const begin = document.getElementById('fb-birth');
    if (!drawn(begin)) return fail(at + ': the one screen is not shown');
    if (screen.parentElement !== document.body) return fail(at + ': the screen is still inside ' + screen.parentElement.id);
    begin.scrollIntoView({ block: 'center' });
    const r = begin.getBoundingClientRect();
    const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
    if (!top || !screen.contains(top)) return fail(at + ': Begin is under ' + (top && (top.id || top.className)));
    const views = [...document.querySelectorAll('.view')].filter(drawn).map(v => v.id);
    if (views.length) return fail(at + ': a view is drawn beside the screen: ' + views.join());
    for (const sel of ['.c-top-bar', '#slot-panel', '#composer-wrap', '#place-tabs']) {
      if (drawn(document.querySelector(sel))) return fail(at + ': ' + sel + ' is drawn beside the screen');
    }
    if (!document.querySelector('.app').inert) return fail(at + ': the shell behind the screen can be reached');
    // (Settings' own address names the section it opens on, as it does
    // for a born page: TestEveryOldRouteLandsOnItsNewPlace.)
    const same = hash === '#/settings' ? /^#\/settings(\/[a-z-]+)?$/.test(location.hash) : location.hash === hash || location.hash === newPlace[hash];
    if (hash && !same) return fail(hash + ' was moved to ' + location.hash);
  }
  i++;
  if (i === cases.length) return report('OK');
  sessionStorage.setItem('fr-case', String(i));
  const [hash, kept] = cases[i];
  try { if (kept) localStorage.setItem('aii.view', kept); else localStorage.removeItem('aii.view'); } catch (e) {}
  history.replaceState(null, '', location.pathname + hash);
  location.reload();
})().catch(e => fail((e && e.message) || String(e)));
`)
}

func TestFirstRunFieldsAreSixteenOnAPhone(t *testing.T) {
	s := New("127.0.0.1", 0, &WSHandler{
		GetStats: func() (*StatsResponse, error) { return &StatsResponse{}, nil },
		GetProviders: func() ProviderDirectory {
			return ProviderDirectory{Providers: []ProviderInfo{{Name: "OpenAI", Endpoint: "https://api.openai.test/v1", Chat: true, Models: []string{"o-small"}}}}
		},
	})
	runDashboardInEnginesAtSize(t, s, "/", shellDriver+`
(async () => {
  const { ready } = await import('/recovery.js');
  await ready;
  await until(() => document.querySelector('[data-row="OpenAI"] input'));
  const pick = document.querySelector('[data-row="OpenAI"] input');
  if (!pick) return fail('no OpenAI row');
  if (innerWidth > 767) return fail('the window is ' + innerWidth + ' px wide: no phone rule is in force');
  pick.click();
  await until(() => document.getElementById('fb-apikey').getClientRects().length);
  if (!document.getElementById('fb-apikey').getClientRects().length) return fail('the chosen row does not ask for the key');
  const small = [...document.querySelectorAll('.first-run__field input, .first-run__field select')]
    .map(el => [el.id, parseFloat(getComputedStyle(el).fontSize)]).filter(([, px]) => !(px >= 16));
  if (small.length) return fail('fields under 16 px at ' + innerWidth + ' px: ' + JSON.stringify(small));
  if (document.getElementById('fb-notes-row') || document.getElementById('fb-notes')) return fail('first run still draws a notes box');
  report('OK');
})().catch(e => fail((e && e.message) || String(e)));
`, 390, 844)
}
