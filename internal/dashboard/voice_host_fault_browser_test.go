package dashboard

import "testing"

const voiceHostFaultPage = `<!doctype html>
<div id="voice-transcript" hidden></div>
<script type="module">
import { assert, run } from './__harness.js';
import { voiceEvent } from './voice.js';

run(() => {
  const el = document.getElementById('voice-transcript');
  const hostSays = (when, of, why) => {
    assert(!el.hidden && el.classList.contains('failed') && !el.classList.contains('provisional'),
      'a host fault is shown, not a clean idle, ' + when + ': hidden=' + el.hidden + ' ' + el.className + ' ' + el.textContent);
    assert(el.textContent === 'The host stopped listening to ' + of + ': ' + why + '.',
      'a host fault says the host stopped listening, with its reason, ' + when + ': ' + el.textContent);
    assert(el.textContent.indexOf('engine failed') < 0,
      'A HOST FAULT IS SHOWN AS THE ENGINE FAILING ' + when + ': ' + el.textContent);
  };

  const why = 'the engine sent audio or events the host could not match to a session';
  voiceEvent({ type: 'host_fault', session_id: 'vs-1', reason: why });
  hostSays('for the session', 'this voice session', why);
  voiceEvent({ type: 'host_fault', reason: why });
  hostSays('at the end of its lane', 'the speech engine', why);

  voiceEvent({ type: 'failure', session_id: 'vs-1', reason: 'engine died' });
  assert(el.textContent === 'The speech engine failed: engine died.',
    'an engine failure keeps its own words: ' + el.textContent);
  voiceEvent({ type: 'failed', reason: 'engine reported failure' });
  assert(el.textContent === 'The speech engine failed: engine reported failure.',
    'an engine failure at the end of its lane keeps its own words: ' + el.textContent);
});
</script>`

func TestAHostFaultIsShownAsTheHostsNotTheEngines(t *testing.T) {
	runPageInEngines(t, voiceHostFaultPage, map[string][]byte{
		"/app.js": []byte("export function toast(m) {}\n"),
	})
}
