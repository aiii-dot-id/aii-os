package dashboard

import (
	"encoding/json"
	"testing"
)

// A VIEW'S COLUMN STAYS WHERE IT IS when a scrollbar comes: the tabs and the rail
// above and beside it do not move, so neither does it. Where the engine draws no
// scrollbar there is nothing to move. And it stands in the middle, under the
// tabs, the bar balanced by as much room on its left as util.js measured: in
// WebKit, Safari's own included, scrollbar-gutter:both-edges left it 9 px off
// (2026-11-18).
func TestAViewsColumnStaysWhereItIsWhenItScrolls(t *testing.T) {
	page := `<!doctype html><html><head><link rel="stylesheet" href="/tokens/tokens.css"><link rel="stylesheet" href="/theme.css"><link rel="stylesheet" href="/layout.css"></head><body>
<div class="views" id="views"><section class="view on" id="view"><div class="stack" id="column"><p>Short.</p></div></section></div>
<script type="module">
import { run, report } from '/__harness.js';
import { balanceViewBar } from '/viewbar.js';
run(async (assert) => {
  await Promise.all([...document.querySelectorAll('link[rel="stylesheet"]')].map(l => l.sheet ? 0 : new Promise(r => { l.addEventListener('load', r, { once: true }); l.addEventListener('error', r, { once: true }); })));
  document.getElementById('views').style.height = '600px';
  balanceViewBar();
  const view = document.getElementById('view'), column = document.getElementById('column');
  const before = column.getBoundingClientRect();
  assert(before.width > 0, 'the column is not drawn');
  const tall = document.createElement('div');
  tall.style.minHeight = '4000px';
  column.appendChild(tall);
  await new Promise(r => setTimeout(r, 30));
  assert(view.scrollHeight > view.clientHeight, 'the view does not scroll: ' + view.scrollHeight + ' in ' + view.clientHeight + ', ' + getComputedStyle(view).overflowY);
  const after = column.getBoundingClientRect();
  assert(Math.abs(after.left - before.left) < 0.5 && Math.abs(after.width - before.width) < 0.5,
    'the column moved: ' + before.left + ' wide ' + before.width + ' to ' + after.left + ' wide ' + after.width + ', scrollbar ' + (view.offsetWidth - view.clientWidth));
  // And it stands in the middle of the window, under the tabs.
  const scrollbar = view.offsetWidth - view.clientWidth;
  assert(Math.abs(after.left - (view.offsetWidth - after.width) / 2) < 0.5, 'off the middle: ' + after.left + ' wide ' + after.width + ' in ' + view.offsetWidth + ', scrollbar ' + scrollbar);
  const room = getComputedStyle(view).paddingInlineStart;
  assert(room === scrollbar + 'px', 'the room on the left is ' + room + ', the bar ' + scrollbar + 'px');
  report('OK\nthe column at ' + after.left + ' wide ' + after.width + ' in ' + view.offsetWidth + ', the bar ' + scrollbar + ' px, as much room on its left');
});
</script></body></html>`
	modules := map[string][]byte{}
	for _, name := range []string{"layout.css", "theme.css", "tokens/tokens.css", "viewbar.js"} {
		data, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		modules["/"+name] = data
	}
	runPageInEnginesAtSize(t, page, modules, 1280, 800)
}

// A WINDOW THAT WIDENS KEEPS THE COLUMN IN THE MIDDLE. The page
// measures the bar once, as it starts; below 768px a view has none, so a page started narrow
// measured nothing, and widened past 768px it padded by that nothing while its bar took its room.
// Here a page starts at 600 px in a frame, measures as app.js does, and the frame then widens to
// 1280 px: the column stands in the middle, with the bar's room on its left.
func TestAColumnStaysInTheMiddleWhenANarrowWindowWidens(t *testing.T) {
	inner := `<!doctype html><html><head><link rel="stylesheet" href="/tokens/tokens.css"><link rel="stylesheet" href="/theme.css"><link rel="stylesheet" href="/layout.css"></head><body>` +
		`<div class="views" id="views" style="height:600px"><section class="view on" id="view"><div class="stack" id="column"><p>Short.</p><div style="min-height:4000px"></div></div></section></div>` +
		`<script type="module">import { balanceViewBar } from '/viewbar.js'; window.balanceViewBar = balanceViewBar;</script></body></html>`
	innerJSON, err := json.Marshal(inner)
	if err != nil {
		t.Fatal(err)
	}
	page := `<!doctype html><html><head></head><body style="margin:0">
<script type="module">
import { run } from '/__harness.js';
run(async (assert) => {
  const f = document.createElement('iframe');
  f.style.cssText = 'width:600px;height:700px;border:0;display:block';
  f.srcdoc = ` + string(innerJSON) + `;
  document.body.appendChild(f);
  const ready = () => { const w = f.contentWindow, d = f.contentDocument; return w && w.balanceViewBar && d && [...d.querySelectorAll('link[rel="stylesheet"]')].every(l => l.sheet); };
  // The frame's own document, as written: in standards mode, its first node the doctype.
  for (let i = 0; i < 100 && !ready(); i++) await new Promise(r => setTimeout(r, 50));
  assert(ready(), 'the page in the frame did not start');
  const w = f.contentWindow, d = f.contentDocument;
  assert(d.compatMode === 'CSS1Compat' && d.firstChild && d.firstChild.nodeType === Node.DOCUMENT_TYPE_NODE, 'the frame is not the document meant: ' + d.compatMode + ', first ' + (d.firstChild && d.firstChild.nodeName));
  w.balanceViewBar();
  f.style.width = '1280px';
  for (let i = 0; i < 40 && w.innerWidth !== 1280; i++) await new Promise(r => setTimeout(r, 25));
  await new Promise(r => setTimeout(r, 50));
  const view = d.getElementById('view'), column = d.getElementById('column').getBoundingClientRect();
  const bar = view.offsetWidth - view.clientWidth, room = w.getComputedStyle(view).paddingInlineStart;
  assert(w.innerWidth === 1280, 'the frame did not widen: ' + w.innerWidth);
  assert(room === bar + 'px', 'started at 600 px and widened, the room on the left is ' + room + ', the bar ' + bar + 'px');
  assert(Math.abs(column.left - (view.offsetWidth - column.width) / 2) < 0.5, 'off the middle: ' + column.left + ' wide ' + column.width + ' in ' + view.offsetWidth + ', the bar ' + bar);
});
</script></body></html>`
	modules := map[string][]byte{}
	for _, name := range []string{"layout.css", "theme.css", "tokens/tokens.css", "viewbar.js"} {
		data, err := staticFS.ReadFile("static/" + name)
		if err != nil {
			t.Fatal(err)
		}
		modules["/"+name] = data
	}
	runPageInEnginesAtSize(t, page, modules, 1280, 800)
}
