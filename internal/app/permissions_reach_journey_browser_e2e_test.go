package app

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTheFoldersAndToolsAreReachedFromPluginsAndPermissionsInARealBrowser(t *testing.T) {
	chrome := needChrome(t)
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Journey")
	a := New(safebootConfig(t, dir, "Journey", keyPath, ledgerPath, dbPath))
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLive: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	if !a.toolReg.ToolEnabled("read") {
		t.Fatal("rig: the read tool is not on before the journey")
	}
	work := t.TempDir()

	page := openInChrome(t, chrome, a.dashboard.Origin(), "/#/settings/model")

	clickFound := func(what, find string) {
		t.Helper()
		awaitOnPage(t, page, what, `const el = (`+find+`);
    last = el ? 'disabled=' + !!el.disabled : 'absent';
    return el && !el.disabled ? 'ok' : null;`)
		if _, err := page.eval(`(() => { (`+find+`).click(); return 'clicked'; })()`, false, 10*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	click := func(what, selector string) {
		t.Helper()
		clickFound(what, `document.querySelector(`+jsString(selector)+`)`)
	}

	awaitOnPage(t, page, "Model's page, with Settings' list beside it", `
    const on = document.getElementById('view-settings');
    last = 'hash=' + location.hash + ' settings=' + !!(on && on.classList.contains('on'));
    return location.hash === '#/settings/model' && on && on.classList.contains('on') ? 'ok' : null;`)
	click("Plugins and permissions in Settings' list", `#place-tabs [data-item="permissions"]`)
	const there = `
    const row = document.querySelector('#place-tabs [data-item="permissions"]'), on = document.getElementById('view-plugins');
    const folders = document.querySelector('#plugins-stack [data-folders]'), box = folders && folders.querySelector('#sbx-off');
    const tools = document.querySelector('#plugins-stack [data-tools]'), read = tools && tools.querySelector('[data-tool="read"]');
    last = 'hash=' + location.hash + ' marked=' + (row && row.getAttribute('aria-current')) + ' page=' + !!(on && on.classList.contains('on')) +
      ' folders=' + !!folders + ' switch=' + !!box + ' tools=' + !!tools + ' read=' + !!read;
    if (!(location.hash === '#/settings/permissions' && row && row.getAttribute('aria-current') === 'page' && on && on.classList.contains('on') && box && read)) return null;
    if (document.querySelector('#settings-stack [data-folders], #settings-stack [data-tools]')) return 'FAIL the folders or the tools are still drawn on another Settings page';
    // As the host holds it: on, and held on with its reason, here.
    const held = folders.querySelector('[data-sandbox-held]');
    if (box.checked || !box.disabled || !held || !held.textContent.trim()) return 'FAIL the switch is not drawn as the host holds it: checked=' + box.checked + ' disabled=' + box.disabled + ' held=' + (held && held.textContent);
    return read.checked ? 'ok' : 'FAIL the read tool is drawn off';`
	if got := awaitOnPage(t, page, "the folders and the tools on Plugins and permissions", there); got != "ok" {
		t.Fatal(got)
	}

	if _, err := page.eval(`(() => { document.getElementById('sbx-add').value = `+strconv.Quote(work)+`; return 'typed'; })()`, false, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	click("the folder's Add", "#plugins-stack #sbx-grant")
	waitUntil(t, func() bool { _, roots := a.toolReg.Roots(); return len(roots) == 1 }, "the host granted the folder")
	_, roots := a.toolReg.Roots()
	if got := awaitOnPage(t, page, "the granted folder in the list, with its Remove", `
    const rows = [...document.querySelectorAll('#plugins-stack [data-folders] li')];
    const row = rows.find(r => r.textContent.includes(`+strconv.Quote(roots[0])+`));
    last = rows.map(r => r.textContent).join(' | ');
    return row && row.querySelector('[data-rmroot]') && document.getElementById('sbx-add').value === '' ? 'ok' : null;`); got != "ok" {
		t.Fatal(got)
	}
	clickFound("the folder's Remove", rmRootButtonJS(roots[0]))
	waitUntil(t, func() bool { _, roots := a.toolReg.Roots(); return len(roots) == 0 }, "the host removed the folder")
	awaitOnPage(t, page, "the folder gone from the list", `
    last = document.querySelector('#plugins-stack [data-folders]').textContent;
    return document.querySelector('#plugins-stack [data-rmroot]') ? null : 'ok';`)

	const read = `#plugins-stack [data-tools] [data-tool="read"]`
	click("the read tool's switch", read)
	waitUntil(t, func() bool { return !a.toolReg.ToolEnabled("read") }, "the host switched the read tool off")
	awaitOnPage(t, page, "the read tool drawn off, from the host's answer", `const sw = document.querySelector('`+read+`');
    last = sw ? 'checked=' + sw.checked + ' disabled=' + sw.disabled : 'absent';
    return sw && !sw.checked && !sw.disabled ? 'ok' : null;`)
	if !slices.Contains(a.configSnapshot().Tools.Disabled, "read") {
		t.Fatalf("the saved configuration does not hold the read tool off: %v", a.configSnapshot().Tools.Disabled)
	}
	click("the read tool's switch again", read)
	waitUntil(t, func() bool { return a.toolReg.ToolEnabled("read") }, "the host switched the read tool on")
	awaitOnPage(t, page, "the read tool drawn on, from the host's answer", `const sw = document.querySelector('`+read+`');
    last = sw ? 'checked=' + sw.checked + ' disabled=' + sw.disabled : 'absent';
    return sw && sw.checked && !sw.disabled ? 'ok' : null;`)

	for _, old := range []string{"#/settings/sandbox", "#/settings/tools"} {
		if _, err := page.eval(`(() => { location.hash = '#/settings/model'; return 'moved'; })()`, false, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		awaitOnPage(t, page, "back on Model before "+old, `
    const on = document.getElementById('view-settings');
    last = location.hash;
    return location.hash === '#/settings/model' && on && on.classList.contains('on') ? 'ok' : null;`)
		if _, err := page.eval(`(() => { location.hash = '`+old+`'; return 'moved'; })()`, false, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if got := awaitOnPage(t, page, old+" lands on Plugins and permissions", there); got != "ok" {
			t.Fatalf("%s: %s", old, got)
		}
	}
}

func rmRootButtonJS(root string) string {
	return `[...document.querySelectorAll('#plugins-stack [data-folders] li [data-rmroot]')].find(el => el.getAttribute('data-rmroot') === ` + jsString(root) + `) || null`
}

func jsStringLiterals(src string) (lits []string, open bool) {
	for i := 0; i < len(src); i++ {
		q := src[i]
		if q != '\'' && q != '"' {
			continue
		}
		j := i + 1
		for ; j < len(src) && src[j] != q; j++ {
			if src[j] == '\\' {
				j++
			}
		}
		if j >= len(src) {
			return lits, true
		}
		lits = append(lits, src[i:j+1])
		i = j
	}
	return lits, false
}

func TestRmRootButtonJSCarriesAnyPathAsAValue(t *testing.T) {
	for _, root := range []string{
		`C:\Users\O'Brien\AppData\Local\Temp\TestX\001`,
		`/private/var/folders/xy/it's "here"/T/001`,
		`C:\Users\a\b'c\"d\\e`,
		"/tmp/line\u2028sep'</script>",
	} {
		js := rmRootButtonJS(root)
		lits, open := jsStringLiterals(js)
		if open {
			t.Fatalf("%q: the expression ends inside a string literal: %s", root, js)
		}
		var single, double []string
		for _, l := range lits {
			if l[0] == '\'' {
				single = append(single, l)
			} else {
				double = append(double, l)
			}
		}
		if want := []string{`'#plugins-stack [data-folders] li [data-rmroot]'`, `'data-rmroot'`}; !slices.Equal(single, want) {
			t.Fatalf("%q: single-quoted literals %q, want only %q: the path reached a single-quoted string: %s", root, single, want, js)
		}
		if len(double) != 1 {
			t.Fatalf("%q: want the path as the one double-quoted literal, got %q: %s", root, double, js)
		}
		if !strings.Contains(js, "=== "+double[0]+")") {
			t.Fatalf("%q: the literal %s is not what the attribute is compared to: %s", root, double[0], js)
		}
		var got string
		if err := json.Unmarshal([]byte(double[0]), &got); err != nil {
			t.Fatalf("%q: the literal %s is not JSON: %v", root, double[0], err)
		}
		if got != root {
			t.Fatalf("the literal %s decodes to %q, want %q", double[0], got, root)
		}
		if strings.ContainsAny(double[0], "\u2028\u2029") {
			t.Fatalf("%q: the literal %s carries a raw line separator, which ends a JS string in older engines", root, double[0])
		}
	}
}
