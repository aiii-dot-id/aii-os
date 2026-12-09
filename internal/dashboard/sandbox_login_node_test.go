package dashboard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sandboxLoginStubs = `
-- state.js
export const S = {};
-- dom.js
export function markClean() {}
export function morphHTML() {}
-- ws.js
export function send() { return 'r1'; }
-- shell/sheet.js
export const sheet = () => Promise.resolve();
`

const sandboxLoginDriver = `
let failures = 0;
function check(cond, msg) { if (!cond) { console.error('FAIL: ' + msg); failures++; } }
globalThis.document = { activeElement: null, getElementById() { return null; } };
const { S } = await import('./state.js');
const { sandboxCardHTML } = await import('./sandbox.js');
const part = html => (html.match(/<p class="permissions__hint" data-login-places>([^]*?)<\/p>/) || [])[1];
const base = { root: '/home/a/.aii/identity-1', extra_roots: ['/work/p'], off: false };
const promise = 'While the sandbox is on, their tools do not write the places your login loads';
const window_ = 'can be replaced and not restored';
const reach = 'Their commands can change anything else in a folder you add.';
const cases = [
  ['active', {}, p => p && p.includes(promise) && p.includes(reach) && p.includes(window_) && !p.includes('data-login-promise-now')],
  ['off', { off: true, login_promise: 'off' }, p => p && p.includes(promise) && p.includes(window_) && p.includes('The sandbox is off now, so this does not hold.')],
  ['root', { login_promise: 'root' }, p => p && p.includes(promise) && p.includes(window_) && p.includes('runs as root on Linux and its shell has no wall')],
  ['none', { login_promise: 'none' }, p => p === undefined],
  ['safe', { held_why: 'SAFE', held: 'SAFE holds: fixture' }, p => p && p.includes(promise) && p.includes(window_) && !p.includes(reach) && !p.includes('data-login-promise-now')],
  ['safe root', { held_why: 'SAFE', held: 'SAFE holds: fixture', login_promise: 'root' }, p => p && p.includes(promise) && !p.includes(reach) && p.includes('runs as root on Linux and its shell has no wall')],
  ['safe off', { held_why: 'SAFE', held: 'SAFE holds: fixture', login_promise: 'off' }, p => p && p.includes(promise) && p.includes(window_) && !p.includes(reach) && p.includes('The sandbox is off now, so this does not hold.')],
  ['safe none', { held_why: 'SAFE', held: 'SAFE holds: fixture', login_promise: 'none' }, p => p === undefined],
];
for (const [name, extra, ok] of cases) {
  S.sandbox = Object.assign({}, base, extra);
  const p = part(sandboxCardHTML());
  check(ok(p), name + ': ' + p);
}
// Leaving SAFE gives the line back: the same configuration, no longer held.
S.sandbox = Object.assign({}, base, { held_why: 'SAFE', held: 'SAFE holds: fixture' });
check(!String(part(sandboxCardHTML())).includes(reach), 'safe, then: the reach sentence is said in SAFE');
S.sandbox = Object.assign({}, base);
check(cases[0][2](part(sandboxCardHTML())), 'after SAFE: the active line is not back');
S.sandbox = Object.assign({}, base, { held_roots: { '/work/p': "overlaps /home/a/.ssh, which ssh reads without the user's act" } });
check(sandboxCardHTML().includes('data-root-held>Not applied: it overlaps /home/a/.ssh'), 'held: the row does not say why');
if (failures) process.exit(1);
console.log('SANDBOX-LOGIN-OK');
`

func TestTheSandboxCardSaysTheLoginPlacesPromiseWithItsScope(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available — the Sandbox card's render check skipped")
	}
	tmp := t.TempDir()
	put := func(name string, raw []byte) {
		dst := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"sandbox.js", "util.js", "pending.js", "strings/settings-permissions.js", "strings/components.js"} {
		raw, rerr := staticFS.ReadFile("static/" + f)
		if rerr != nil {
			t.Fatalf("read embedded %s: %v", f, rerr)
		}
		put(f, raw)
	}
	for _, part := range strings.Split(sandboxLoginStubs, "\n-- ")[1:] {
		name, body, _ := strings.Cut(part, "\n")
		put(strings.TrimSpace(name), []byte(body))
	}
	put("package.json", []byte(`{"type":"module"}`))
	put("driver.js", []byte(sandboxLoginDriver))
	out, err := exec.Command(node, filepath.Join(tmp, "driver.js")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "SANDBOX-LOGIN-OK") {
		t.Fatalf("the Sandbox card's login places' sentence (%v):\n%s", err, out)
	}
}
