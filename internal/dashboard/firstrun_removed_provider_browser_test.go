package dashboard

import "testing"

func TestFirstRunARemovedChoiceDoesNotFallBackToTheRecommendedProvider(t *testing.T) {
	page := firstRunPage(`
  const recommended = { name: 'Anthropic', endpoint: 'https://api.anthropic.test/v1', models: ['a-small'], default_model: 'a-small', chat: true, preselect: true, preselect_why: 'already set up here' };
  S.providers = [recommended, hosted];
  renderProviderOptions();
  const radio = id => document.querySelector('[data-row="' + id + '"] input');
  assert(radio('rec') && radio('rec').checked && radio('OpenAI') && !radio('OpenAI').checked, 'the recommended provider is not the one chosen at first: ' + [...document.querySelectorAll('[data-row]')].map(r => r.dataset.row + '=' + r.querySelector('input').checked).join());

  // The person chooses OpenAI and types its key (input as they type, change
  // as they leave the field).
  pickRow('OpenAI');
  assert(radio('OpenAI').checked && !radio('rec').checked, 'choosing OpenAI did not take the choice');
  const key = $('fb-apikey');
  key.value = 'fixture-openai-key';
  key.dispatchEvent(new Event('input', { bubbles: true }));
  key.dispatchEvent(new Event('change', { bubbles: true }));
  assert(!$('fb-birth').disabled, 'with OpenAI and its model chosen Begin still waits, so the press below would prove nothing: "' + $('fb-result').textContent + '"');

  // The refresh: the recommended provider remains, OpenAI is gone.
  const refreshed = frames.length;
  S.providers = [Object.assign({}, recommended)];
  renderProviderOptions();

  // The choice clears, and the recommended provider is not chosen in its place.
  const checked = [...document.querySelectorAll('#fb-choices input')].filter(r => r.checked).map(r => r.value);
  assert(checked.length === 0, 'after the refresh a row is chosen that the person did not choose: ' + JSON.stringify(checked));
  assert($('fb-provider').value === '', 'after the refresh the service list still names a provider: ' + $('fb-provider').value);
  assert(!sent(refreshed).some(f => f.type === 'query' && f.query === 'discover'), 'the refresh asked a provider for its models as if it had been chosen: ' + JSON.stringify(sent(refreshed)));
  assert($('fb-birth').disabled && $('fb-result').textContent === 'Choose a model first.', 'after the refresh Begin can be pressed, or does not say a choice is needed: ' + $('fb-birth').disabled + ' "' + $('fb-result').textContent + '"');

  // The key typed for the removed provider clears.
  assert($('fb-apikey').value === '', 'the key typed for the removed provider is still in the form');

  // A direct Begin asks for nothing. A disabled button takes no click, so its
  // handler is called as well, as a press that reached it would.
  const before = frames.length;
  $('fb-birth').click();
  assert(typeof $('fb-birth').onclick === 'function', 'Begin has no handler of its own to press directly');
  $('fb-birth').onclick();
  assert(!sent(before).some(f => f.type === 'genesis' || (f.type === 'query' && f.query === 'discover')), 'Begin after the refresh asked for a discovery or a birth: ' + JSON.stringify(sent(before)));`)
	runPageInEngines(t, page, substrateModules(t))
}
