package dashboard

import "testing"

const settingsModelSuggestionPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(async () => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'fixture', default: true, models: ['base', 'draft', 'deep'], chat: true }];
  S.config = { llm: { provider: 'fixture', model: 'base', resolved_provider: 'fixture', resolved_model: 'base', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  const input = el('cfg-model'), list = input && input.list;
  assert(list && list.id === 'cfg-model-list', 'the model field has no suggestion list');
  input.focus();
  input.value = 'dr';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  input.setSelectionRange(2, 2);

  // Anything that puts the field or its list back into the page took it out first.
  const putBack = [];
  const watch = new MutationObserver(() => {});
  watch.observe(el('settings-stack'), { childList: true, subtree: true });
  const read = () => watch.takeRecords().forEach(r => r.addedNodes.forEach(n => {
    if (n === input || n === list || (n.contains && (n.contains(input) || n.contains(list)))) putBack.push(n.nodeName);
  }));

  // What the socket does with a config frame (ws.js): the new configuration,
  // then Settings drawn again. Four arrive within about 97 ms of opening it,
  // none of them changing the models, so the list's options are not written.
  const listWatch = new MutationObserver(() => {});
  listWatch.observe(list, { childList: true, subtree: true, characterData: true });
  for (let i = 0; i < 4; i++) {
    S.config = { ...S.config, llm: { ...S.config.llm, resolved_model: 'live-status-' + i, timeout_seconds: 321 + i } };
    renderSettings();
    read();
  }
  const rewritten = listWatch.takeRecords().length;
  listWatch.disconnect();
  assert(rewritten === 0, 'the suggestion list was rewritten by frames that did not change it: ' + rewritten + ' changes');
  // A frame that changes the list itself: the provider now serves another model.
  S.providers = [{ name: 'fixture', default: true, models: ['base', 'draft', 'deep', 'wide'], chat: true }];
  renderSettings();
  read();

  assert(putBack.length === 0, 'the model field or its list was taken out and put back: ' + putBack.join(', '));
  assert(el('cfg-model') === input && input.isConnected, 'the model field was replaced');
  assert(input.list === list && list.isConnected, 'the suggestion list was replaced');
  assert(document.activeElement === input, 'focus left the model field');
  assert(input.value === 'dr' && input.selectionStart === 2 && input.selectionEnd === 2, 'the typed text or the caret moved: ' + input.value);
  assert([...list.options].map(o => o.value).join(',') === 'base,draft,deep,wide', 'the list did not follow the provider');
  assert(el('cfg-timeout').value === '324', 'the rest of the page did not follow the frames');
  assert(el('settings-stack').textContent.includes('live-status-3'), 'the status did not follow the frames');

  // Enter takes the suggestion; the model picked is the one saved.
  input.value = 'draft';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  document.querySelector('[data-save="llm"]').click();
  const sent = frames.filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['llm.model'] === 'draft', 'the picked model was not the one saved');

  // Away from the field, a frame draws the page whole as before.
  watch.disconnect();
  input.blur();
  renderSettings();
  assert(el('cfg-model').value === 'draft', 'the picked model did not survive leaving the field');
});
</script>`

func TestAModelBeingPickedIsNotTakenAwayByAnAnswer(t *testing.T) {
	runPageInEngines(t, settingsModelSuggestionPage, settingsDraftModules(t))
}

const keepInPlacePage = `<!doctype html><div id="root"></div><div id="announce" role="status" aria-live="polite"></div>
<script type="module">
import { renderInto } from './announce.js';
import { assert, run } from './__harness.js';
run(async () => {
  const root = document.getElementById('root'), el = id => document.getElementById(id);
  const page = (models, note) => '<div class="card"><label>MODEL</label><div class="f"><input id="m" list="m-list" value="base" placeholder="' + note + '">' +
    '<button type="button">Refresh</button><datalist id="m-list">' + models.map(m => '<option value="' + m + '"></option>').join('') + '</datalist></div>' +
    '<p data-announce>' + note + '</p></div>';
  renderInto(root, page(['a', 'b'], 'one'), true);
  const input = el('m'), list = input.list;
  input.focus();
  input.value = 'typed';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  const watch = new MutationObserver(() => {});
  watch.observe(root, { childList: true, subtree: true });
  renderInto(root, page(['a', 'b', 'c'], 'two'), false);
  const putBack = watch.takeRecords().flatMap(r => [...r.addedNodes]).filter(n => n === input || n === list || (n.contains && (n.contains(input) || n.contains(list))));
  assert(putBack.length === 0 && el('m') === input && input.list === list, 'the kept field or its list was taken out and put back');
  assert(document.activeElement === input && input.value === 'typed', 'focus or the typed value was lost');
  assert(input.placeholder === 'two', 'the kept field did not take its new attributes');
  assert([...list.options].map(o => o.value).join(',') === 'a,b,c', 'the kept list did not take its new options');
  assert(root.querySelector('p').textContent === 'two', 'the nodes around the kept ones did not follow the markup');
  assert(el('announce').textContent.trim() === 'two', 'the changed status line was not announced: ' + el('announce').textContent);
  renderInto(root, '<p>gone</p>', true);
  assert(!input.isConnected && root.textContent === 'gone', 'a field the markup no longer has was not detached');
  renderInto(root, page(['a'], 'three'), true);
  const again = el('m');
  renderInto(root, '<section>' + page(['a'], 'four') + '</section>', true);
  assert(!again.isConnected && el('m') && el('m') !== again, 'a path that changed shape did not replace cleanly');
});
</script>`

func TestARebuildKeepsTheFieldInUseWhereItStands(t *testing.T) {
	runPageInEngines(t, keepInPlacePage, nil)
}

const settingsModelDraftProviderPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(async () => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'alpha', models: ['a1', 'a2'], chat: true }, { name: 'beta', models: ['b1', 'b2'], chat: true }, { name: 'gamma', default: true, models: ['g1'], chat: true }];
  S.config = { llm: { provider: 'alpha', model: 'a1', resolved_provider: 'alpha', resolved_model: 'a1', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  renderSettings();
  const select = el('cfg-provider');
  const choose = name => { el('cfg-provider').value = name; el('cfg-provider').dispatchEvent(new Event('change', { bubbles: true })); };
  const refreshAsks = () => { document.querySelector('[data-refresh-models]').click(); const q = frames.filter(f => f.type === 'query' && f.query === 'discover').at(-1); return q && q.provider; };
  // Refresh asks the provider shown at the press, before anything is drawn again.
  choose('');
  let asked = refreshAsks();
  assert(asked === 'gamma', 'Refresh on the default-flagged choice asked ' + asked);
  renderSettings(); // the discovery answer draws the page again, and Refresh can be pressed
  choose('beta');
  asked = refreshAsks();
  assert(asked === 'beta', 'Refresh right after choosing beta asked ' + asked);
  const input = el('cfg-model'), list = input.list;
  assert([...list.options].map(o => o.value).join(',') === 'b1,b2', 'choosing beta did not show its models');
  input.focus();
  input.value = 'b';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  const listWatch = new MutationObserver(() => {});
  listWatch.observe(list, { childList: true, subtree: true, characterData: true });
  for (let i = 0; i < 4; i++) {
    S.config = { ...S.config, llm: { ...S.config.llm, timeout_seconds: 130 + i } };
    renderSettings();
  }
  const written = listWatch.takeRecords().length;
  assert(written === 0, 'frames that changed nothing wrote the open list: ' + written + ' changes');
  assert(el('cfg-provider').value === 'beta' && el('cfg-model') === input && input.list === list, 'the draft provider or the field was lost');
  assert([...list.options].map(o => o.value).join(',') === 'b1,b2', 'the open list is not beta\'s');
  assert(el('cfg-timeout').value === '133', 'the rest of the page did not follow the frames');
  S.providers = [S.providers[0], { name: 'beta', models: ['b1', 'b2', 'b3'], chat: true }, S.providers[2]];
  renderSettings();
  listWatch.disconnect();
  assert([...list.options].map(o => o.value).join(',') === 'b1,b2,b3', 'the list did not follow beta\'s models');
  input.value = 'b3';
  input.dispatchEvent(new Event('input', { bubbles: true }));
  document.querySelector('[data-save="llm"]').click();
  const sent = frames.filter(f => f.type === 'config_set').at(-1);
  assert(sent && sent.config['llm.provider'] === 'beta' && sent.config['llm.model'] === 'b3',
    'the saved pair is not beta and b3: ' + JSON.stringify(sent && sent.config));
});
</script>`

func TestAnUnsavedProviderKeepsItsOwnList(t *testing.T) {
	runPageInEngines(t, settingsModelDraftProviderPage, settingsDraftModules(t))
}

const settingsModelNoDefaultHead = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames } from './ws.js';
import { renderSettings } from './views/settings.js';
import { assert, run } from './__harness.js';
run(() => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'alpha', models: ['a1'], chat: true }, { name: 'beta', models: ['b1'], chat: true }];
  const configWith = provider => ({ llm: { provider, model: '', resolved_provider: provider, resolved_model: '', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } });
  const choose = name => { el('cfg-provider').value = name; el('cfg-provider').dispatchEvent(new Event('change', { bubbles: true })); };
  const refresh = () => document.querySelector('[data-refresh-models]');
  const asks = () => frames.filter(f => f.type === 'query' && f.query === 'discover').map(f => f.provider);
  const press = () => { const b = refresh(); assert(b, 'no Refresh button in the page'); b.click(); };
`

const settingsModelNoDefaultTail = `});
</script>`

const settingsModelNamedToBlankPage = settingsModelNoDefaultHead + `
  S.config = configWith('alpha');
  renderSettings();
  const shown = refresh();
  assert(shown && !shown.hidden, 'Refresh is not offered for alpha');
  choose('');
  assert(refresh() === shown, 'choosing the blank entry drew the page again');
  assert(shown.hidden, 'Refresh is still offered with no provider resolved');
  press();
  assert(asks().length === 0, 'Refresh with no provider resolved asked ' + asks().join(','));
  choose('alpha');
  assert(refresh() === shown, 'choosing alpha drew the page again');
  assert(!shown.hidden, 'Refresh is not offered after choosing alpha again');
  press();
  assert(asks().join(',') === 'alpha', 'Refresh after choosing alpha again asked ' + asks().join(','));
` + settingsModelNoDefaultTail

const settingsModelBlankToNamedPage = settingsModelNoDefaultHead + `
  S.config = configWith('');
  renderSettings();
  const shown = refresh();
  assert(shown, 'a page drawn with no provider resolved has no Refresh button to offer later');
  assert(shown.hidden, 'Refresh is offered on a page drawn with no provider resolved');
  press();
  assert(asks().length === 0, 'Refresh on a page drawn with no provider asked ' + asks().join(','));
  choose('beta');
  assert(refresh() === shown, 'choosing beta drew the page again');
  assert(!shown.hidden, 'Refresh is missing after choosing beta');
  press();
  assert(asks().join(',') === 'beta', 'Refresh after choosing beta asked ' + asks().join(','));
` + settingsModelNoDefaultTail

func TestRefreshIsOfferedOnlyForAProviderThatResolves(t *testing.T) {
	runPageInEngines(t, settingsModelNamedToBlankPage, settingsDraftModules(t))
	runPageInEngines(t, settingsModelBlankToNamedPage, settingsDraftModules(t))
}

const settingsModelRefreshAcrossSwitchPage = substratePageMarkup + `<script type="module">
import { S } from './state.js';
import { frames, setConnected } from './ws.js';
import { renderSettings, refreshAnswered, settingsConnectionLost } from './views/settings.js';
import { assert, run } from './__harness.js';
run(async () => {
  const el = id => document.getElementById(id);
  S.identityExists = true;
  S.view = 'settings';
  S.providersLoaded = true;
  S.providers = [{ name: 'alpha', models: ['a1'], chat: true }, { name: 'beta', models: ['b1'], chat: true }];
  S.config = { llm: { provider: 'alpha', model: '', resolved_provider: 'alpha', resolved_model: '', timeout_seconds: 120, probe_timeout_seconds: 20 },
    prompt: { max_tokens: 1000, recent_turns: 5 }, dashboard: { host: '127.0.0.1', port: 8180, tls: false } };
  const choose = name => { el('cfg-provider').value = name; el('cfg-provider').dispatchEvent(new Event('change', { bubbles: true })); };
  const refresh = () => document.querySelector('[data-refresh-models]');
  const discover = () => frames.filter(f => f.type === 'query' && f.query === 'discover');
  const asks = () => discover().map(f => f.provider).join(',');
  const state = b => 'hidden=' + b.hidden + ' disabled=' + b.disabled + ' words="' + b.textContent + '"';
  const free = (b, who) => assert(b && !b.hidden && !b.disabled && b.textContent === 'Refresh', 'Refresh is not free to press for ' + who + ': ' + (b ? state(b) : 'no button'));
  const held = (b, who) => assert(b && !b.hidden && b.disabled && b.textContent === 'Asking…', 'Refresh is not held for ' + who + ': ' + (b ? state(b) : 'no button'));
  renderSettings();
  const shown = refresh();
  free(shown, 'alpha, never pressed');
  shown.click();
  assert(asks() === 'alpha', 'the first press asked ' + asks());
  const alphaID = discover()[0].request_id;
  held(shown, 'alpha, its question out');
  choose('');
  assert(refresh() === shown, 'choosing the blank entry drew the page again');
  assert(shown.hidden, 'Refresh is offered with no provider resolved');
  shown.click();
  assert(asks() === 'alpha', 'Refresh with no provider resolved asked ' + asks());
  choose('beta');
  assert(refresh() === shown, 'choosing beta drew the page again');
  free(shown, 'beta while alpha\'s question is out');
  shown.click();
  assert(asks() === 'alpha,beta', 'Refresh on beta with alpha\'s question out asked ' + asks());
  held(shown, 'beta, its question out');
  choose('alpha');
  assert(refresh() === shown, 'choosing alpha again drew the page again');
  held(shown, 'alpha, its question still out');
  shown.disabled = false; // the guard is the code's, not only the disabled button's
  shown.click();
  assert(asks() === 'alpha,beta', 'alpha was asked twice before it answered: ' + asks());
  assert(!refreshAnswered('not-' + alphaID, 'alpha'), 'an answer to another question freed alpha');
  assert(!refreshAnswered(alphaID, 'beta'), 'alpha\'s answer freed beta');
  assert(refreshAnswered(alphaID, 'alpha'), 'alpha\'s own answer was not taken');
  assert(!refreshAnswered(alphaID, 'alpha'), 'alpha\'s answer was taken twice');
  renderSettings(); // the answer draws the page again, as ws.js does
  free(refresh(), 'alpha after its answer');
  refresh().click();
  assert(asks() === 'alpha,beta,alpha', 'Refresh on alpha after its answer asked ' + asks());
  settingsConnectionLost();
  setConnected(false);
  renderSettings();
  choose('beta');
  free(refresh(), 'beta after the connection was lost');
  refresh().click();
  assert(asks() === 'alpha,beta,alpha', 'a press with no connection was recorded as asked: ' + asks());
  free(refresh(), 'beta after a press that sent nothing');
});
</script>`

func TestARefreshStillOutForOneProviderDoesNotHoldAnother(t *testing.T) {
	runPageInEngines(t, settingsModelRefreshAcrossSwitchPage, settingsDraftModules(t))
}
