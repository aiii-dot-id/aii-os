package dashboard

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStatusSummaryShowsNoVerificationServerWhenWitnessURLEmpty(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}

	tmp := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		dst := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copyStatic := func(rel string) {
		t.Helper()
		b, err := staticFS.ReadFile("static/" + rel)
		if err != nil {
			t.Fatalf("read static/%s: %v", rel, err)
		}
		write(rel, b)
	}

	write("package.json", []byte(`{"type":"module"}`))
	for _, rel := range []string{
		"state.js",
		"util.js",
		"components/button/button.js",
		"components/os-note/os-note.js",
		"shell/page-note.js",
		"views/settings/pass-now.js",
		"views/settings/status.js",
		"strings/status.js",
		"strings/components.js",
	} {
		copyStatic(rel)
	}
	write("ws.js", []byte(`export function query() { return 'q'; }
export function send(m) { return m.request_id || 'r1'; }
`))
	write("dom.js", []byte(`export function patchChildren(root, ...nodes) { root.replaceChildren(...nodes); }
`))

	driver := `
// A default locale handed in by AII_TEST_DEFAULT_LOCALE (the Go test sets it
// on Windows only) is made the default of every Intl formatter and toLocale*String,
// as a browser whose language it is has it, before the page's modules load.
const forcedLocale = process.env.AII_TEST_DEFAULT_LOCALE;
if (forcedLocale) {
  const pick = l => (l === undefined || (Array.isArray(l) && l.length === 0)) ? forcedLocale : l;
  for (const name of ['NumberFormat', 'DateTimeFormat', 'RelativeTimeFormat', 'PluralRules', 'ListFormat', 'Collator']) {
    const Orig = Intl[name];
    if (!Orig) continue;
    const Forced = function (locales, options) { return new Orig(pick(locales), options); };
    Forced.prototype = Orig.prototype;
    Forced.supportedLocalesOf = Orig.supportedLocalesOf.bind(Orig);
    Intl[name] = Forced;
  }
  for (const [proto, names] of [[Number.prototype, ['toLocaleString']], [Date.prototype, ['toLocaleString', 'toLocaleDateString', 'toLocaleTimeString']]]) {
    for (const name of names) {
      const orig = proto[name];
      proto[name] = function (locales, options) { return orig.call(this, pick(locales), options); };
    }
  }
}

class Elem {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.attrs = {};
    this.dataset = {};
    this.children = [];
    this.parent = null;
    this.hidden = false;
    this.disabled = false;
    this._text = '';
    this.classList = { toggle() {}, add() {}, remove() {} };
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === 'id') this.id = String(v);
    if (k === 'class') this.className = String(v);
    if (k.startsWith('data-')) {
      const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      this.dataset[camel] = String(v);
    }
  }
  getAttribute(k) { return this.attrs[k] ?? null; }
  removeAttribute(k) { delete this.attrs[k]; }
  addEventListener() {}
  appendChild(c) {
    if (c && typeof c === 'object') { c.parent = this; this.children.push(c); }
    return c;
  }
  append(...items) {
    for (const it of items) {
      if (it == null || it === false) continue;
      if (typeof it === 'string' || typeof it === 'number') {
        this._text += String(it);
      } else {
        this.appendChild(it);
      }
    }
  }
  replaceChildren(...items) {
    this.children = [];
    this._text = '';
    for (const it of items) {
      if (it == null || it === false) continue;
      if (typeof it === 'string' || typeof it === 'number') {
        this._text += String(it);
      } else {
        this.appendChild(it);
      }
    }
  }
  contains(node) {
    if (node === this) return true;
    return this.children.some(c => c && typeof c.contains === 'function' && c.contains(node));
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    return this._text + this.children.map(c => c.textContent).join('');
  }
  set textContent(v) {
    this.children = [];
    this._text = String(v ?? '');
  }
  findAll(pred, out = []) {
    if (pred(this)) out.push(this);
    for (const c of this.children) {
      if (c && typeof c.findAll === 'function') c.findAll(pred, out);
    }
    return out;
  }
}

const host = new Elem('div');
host.setAttribute('id', 'status-stack');

globalThis.Node = Elem;
globalThis.window = globalThis;
globalThis.document = {
  createElement: tag => new Elem(tag),
  createTextNode: text => { const e = new Elem('#text'); e._text = String(text); return e; },
  getElementById: id => id === 'status-stack' ? host : null,
  querySelector: () => null,
};

const { S } = await import('./state.js');
const { renderStatus } = await import('./views/settings/status.js');
const W = (await import('./strings/status.js')).default;

function assert(cond, msg) {
  if (!cond) {
    console.error('FAIL: ' + msg);
    process.exit(1);
  }
}

function continuityRows() {
  const blocks = host.findAll(e => e.attrs['data-block'] === 'continuity');
  assert(blocks.length === 1, 'continuity block missing');
  const lists = blocks[0].findAll(e => e.tagName === 'UL');
  assert(lists.length === 1, 'continuity rows ul missing');
  return lists[0].children.map(li => li.textContent);
}

function baseState() {
  S.firstConnect = false;
  S.connected = true;
  S.pageFrames = { status: true, continuity: true };
  S.stats = { name: 'Mira', version: '0.2.3', build: 'test', ledger_seq: 1320, lifetime_ticks: 120, belief_count: 1, experience_count: 1, intention_count: 1, reflection_count: 1 };
  S.config = { llm: { provider: 'Example AI', model: 'm1' }, cognition: { pulse_seconds: 60 }, plugins: { installed: [] } };
  S.providers = [];
  S.tools = [];
  S.work = { live: [], queued: 0, delivered: [] };
  S.asks = [];
  S.overlays = [];
  S.thinking = false;
}

const wantNoServer = 'No verification server is set, so no receipts are made.';

// 1. Explicit empty witness_url -> shows plain no-server line.
baseState();
S.cont = { mode: 'normal', ledger_seq: 1320, witness_url: '', witnessed_at: '' };
renderStatus();
let rows = continuityRows();
assert(rows.includes(wantNoServer), 'empty witness_url omitted no-server line; rows=' + JSON.stringify(rows));

// 2. Omitted witness_url (omitempty JSON from Go) -> shows plain no-server line.
baseState();
S.cont = { mode: 'normal', ledger_seq: 1320 };
renderStatus();
rows = continuityRows();
assert(rows.includes(wantNoServer), 'omitted witness_url omitted no-server line; rows=' + JSON.stringify(rows));

// 3. Configured witness_url without receipt yet -> Not yet verified (not no-server).
baseState();
S.cont = { mode: 'normal', ledger_seq: 1320, witness_url: 'https://witness.test', witnessed_at: '' };
renderStatus();
rows = continuityRows();
assert(rows.includes(W.notYetVerified) && !rows.includes(wantNoServer), 'configured unverified witness wrong; rows=' + JSON.stringify(rows));

// 4. Configured witness_url with receipt -> Verified through entry {seq}, {when}, by witness.test.
// Extract the whole {seq} field between "Verified through entry " and ", "
// before {when} so a neighboring longer sequence (e.g. 11,300 / 11.300) cannot
// satisfy a substring check.
function verifiedSeqField(row, witnessHost) {
  const prefix = 'Verified through entry ';
  const suffix = ', by ' + witnessHost;
  if (!row.startsWith(prefix) || !row.endsWith(suffix)) return null;
  const sep = row.indexOf(', ', prefix.length);
  if (sep < 0 || sep >= row.length - suffix.length) return null;
  return row.slice(prefix.length, sep);
}
baseState();
S.cont = { mode: 'normal', ledger_seq: 1320, witness_url: 'https://witness.test', witnessed_at: new Date(Date.now() - 3600e3).toISOString(), anchored_seq: 1300 };
renderStatus();
rows = continuityRows();
const wantAnchored = Number(1300).toLocaleString();
const longerSeqRow = 'Verified through entry ' + Number(11300).toLocaleString() + ', 1 hour ago, by witness.test';
assert(verifiedSeqField(longerSeqRow, 'witness.test') !== wantAnchored, 'matcher must reject neighboring longer sequence');
assert(
  rows.some(r => {
    const seq = verifiedSeqField(r, 'witness.test');
    return seq === wantAnchored && seq.replace(/[^0-9]/g, '') === '1300';
  }) && !rows.includes(wantNoServer),
  'verified witness wrong (wantAnchored=' + wantAnchored + '); rows=' + JSON.stringify(rows),
);

// 5. No continuity frame (S.cont == null) -> must not claim no server.
baseState();
S.cont = null;
renderStatus();
rows = continuityRows();
assert(!rows.includes(wantNoServer), 'null S.cont must not claim no verification server; rows=' + JSON.stringify(rows));

const resolvedLocale = new Intl.NumberFormat().resolvedOptions().locale;
console.log('STATUS_WITNESS_NODE PASS locale=' + resolvedLocale + ' formatted=' + wantAnchored);
`
	write("driver.mjs", []byte(driver))
	for _, tc := range []struct {
		name          string
		locale        string
		tag           string
		wantFormatted string
	}{
		{name: "en_US", locale: "en_US.UTF-8", tag: "en-US", wantFormatted: "1,300"},
		{name: "de_DE", locale: "de_DE.UTF-8", tag: "de-DE", wantFormatted: "1.300"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(node, filepath.Join(tmp, "driver.mjs"))
			cmd.Dir = tmp
			cmd.Env = append(os.Environ(), "LC_ALL="+tc.locale, "LANG="+tc.locale)
			if runtime.GOOS == "windows" {

				cmd.Env = append(cmd.Env, "AII_TEST_DEFAULT_LOCALE="+tc.tag)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("status witness node check (%s) failed: %v\n%s", tc.locale, err, string(out))
			}
			outStr := strings.TrimSpace(string(out))
			t.Logf("locale=%s output=%s", tc.locale, outStr)
			if !strings.Contains(outStr, "STATUS_WITNESS_NODE PASS") {
				t.Fatalf("missing pass sentinel (%s):\n%s", tc.locale, outStr)
			}
			if !strings.Contains(outStr, "formatted="+tc.wantFormatted) {
				t.Fatalf("locale %s did not exercise expected number format %q:\n%s", tc.locale, tc.wantFormatted, outStr)
			}
		})
	}
}
