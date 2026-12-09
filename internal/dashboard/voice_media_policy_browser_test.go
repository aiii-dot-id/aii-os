package dashboard

import (
	"testing"
)

const mediaProbeModule = `
import { report, until } from '/__harness.js';

// A real, short, decodable WAV — the shape the host answers /speech/say
// with: 16-bit little-endian samples at 24 kHz, mono.
function wav() {
  const samples = 480, header = 44;
  const buf = new ArrayBuffer(header + samples * 2), v = new DataView(buf);
  const put = (off, s) => { for (let i = 0; i < s.length; i++) v.setUint8(off + i, s.charCodeAt(i)); };
  put(0, 'RIFF'); v.setUint32(4, 36 + samples * 2, true); put(8, 'WAVE'); put(12, 'fmt ');
  v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true);
  v.setUint32(24, 24000, true); v.setUint32(28, 48000, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true);
  put(36, 'data'); v.setUint32(40, samples * 2, true);
  for (let i = 0; i < samples; i++) v.setInt16(header + i * 2, Math.round(3000 * Math.sin(i / 6)), true);
  return new Uint8Array(buf);
}

// SRC 'mse' is a MediaSource that is never fed: the element neither loads
// nor fails, so it is the probe's own timeout that is exercised.
const url = SRC === 'mse' ? URL.createObjectURL(new MediaSource()) : URL.createObjectURL(new Blob([wav()], { type: 'audio/wav' }));
const el = new Audio();
let outcome = '';
el.addEventListener('loadedmetadata', () => { outcome = outcome || 'loaded'; });
el.addEventListener('error', () => { outcome = outcome || 'refused'; });
const began = performance.now();
el.src = url;
el.load();
await until(() => outcome !== '', 4000);
if (outcome === '') {
  const err = el.error ? 'code ' + el.error.code + (el.error.message ? ' ' + el.error.message : '') : 'none';
  outcome = 'timeout (networkState ' + el.networkState + ', readyState ' + el.readyState +
    ', error ' + err + ', ' + Math.round(performance.now() - began) + ' ms waited)';
}
const wanted = WANT.startsWith('re:') ? new RegExp(WANT.slice(3)).test(outcome) : outcome === WANT;
report(wanted ? 'OK' : 'FAIL wanted ' + WANT + ', got ' + outcome);
`

const mediaProbePage = `<!doctype html><html><head><meta charset="utf-8"></head><body>
<script type="module" src="/probe.js"></script>
</body></html>`

func TestTheIdentitysVoiceCanPlayUnderTheUIPolicy(t *testing.T) {
	if testing.Short() {
		t.Skip("browser engines are not run in -short")
	}
	probeOf := func(src, want string) map[string][]byte {
		return map[string][]byte{"/probe.js": []byte("const SRC = '" + src + "'; const WANT = '" + want + "';" + mediaProbeModule)}
	}
	probe := func(want string) map[string][]byte { return probeOf("wav", want) }

	t.Run("under-uiCSP-the-voice-loads", func(t *testing.T) {
		runPageInEnginesWithHeaders(t, mediaProbePage, probe("loaded"),
			map[string]string{"Content-Security-Policy": uiCSP})
	})

	t.Run("a-load-that-never-ends-says-how-far-it-got", func(t *testing.T) {
		runPageInEnginesWithHeaders(t, mediaProbePage, probeOf("mse", `re:^timeout \\(networkState \\d+, readyState \\d+, error none, \\d+ ms waited\\)$`),
			map[string]string{"Content-Security-Policy": uiCSP})
	})

	t.Run("without-media-src-it-is-refused", func(t *testing.T) {
		runPageInEnginesWithHeaders(t, mediaProbePage, probe("refused"),
			map[string]string{"Content-Security-Policy": "default-src 'none'; script-src 'self'; connect-src 'self'"})
	})
}
