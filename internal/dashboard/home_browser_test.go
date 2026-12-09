package dashboard

import (
	"os"
	"strings"
	"testing"
)

var homeStyles = []string{"tokens/tokens.css", "views/home/home.css", "components/note/note.css", "components/ask/ask.css", "components/reply-box/reply-box.css", "components/button/button.css"}

func runRealPage(t *testing.T, socketJS, measureJS string, styles []string) {
	t.Helper()
	page, modules := realPage(t, socketJS, measureJS, styles)
	runPageInEnginesWithHeaders(t, page, modules, map[string]string{"Content-Security-Policy": uiCSP})
}

func runRealPageAtSize(t *testing.T, socketJS, measureJS string, styles []string, w, h int) {
	t.Helper()
	page, modules := realPage(t, socketJS, measureJS, styles)
	runPageInEnginesAtSizeWithHeaders(t, page, modules, map[string]string{"Content-Security-Policy": uiCSP}, w, h)
}

func runPageInEnginesAtSizeWithHeaders(t *testing.T, page string, modules map[string][]byte, headers map[string]string, w, h int) {
	t.Helper()

	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}

	for _, found := range engines {
		found := found
		t.Run(found.engine.name, func(t *testing.T) {
			runPageInOneEngine(t, found.engine, found.path, page, modules, headers, w, h, 0)
		})
	}
}

func runRealPageServing(t *testing.T, socketJS, measureJS string, styles []string, served map[string][]byte) {
	t.Helper()
	page, modules := realPage(t, socketJS, measureJS, styles)
	for path, body := range served {
		modules[path] = body
	}
	runPageInEnginesWithHeaders(t, page, modules, map[string]string{"Content-Security-Policy": uiCSP})
}

func realPage(t *testing.T, socketJS, measureJS string, styles []string) (string, map[string][]byte) {
	t.Helper()
	read := func(p string) []byte {
		b, err := staticFS.ReadFile("static/" + p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		return b
	}
	frame := string(read("index.html"))
	const first = `<script src="./theme-boot.js"></script>`
	if !strings.Contains(frame, first) || !strings.Contains(frame, "</body>") {
		t.Fatal("index.html no longer has the shape this test loads it by")
	}
	page := strings.Replace(frame, first, `<script src="/__socket.js"></script>`+first, 1)
	page = strings.Replace(page, "</body>", `<script type="module" src="/__measure.js"></script></body>`, 1)
	modules := map[string][]byte{
		"/__socket.js":  []byte(socketJS),
		"/__measure.js": []byte(measureJS),
		"/theme.css":    read("theme.css"),
		"/layout.css":   read("layout.css"),
		"/custom.css":   read("custom.css"),
	}
	for _, s := range styles {
		modules["/"+s] = read(s)
	}
	return page, modules
}

const sixDaysAgoJS = `try { localStorage.setItem('aii.lastSeenAt', String(Date.now() - 6 * 86400000 - 60000)); localStorage.setItem('aii.lastSeenSeq', '100'); localStorage.removeItem('aii.view'); } catch (e) {}
`

func TestAReloadIsTheSameVisit(t *testing.T) {
	visit, err := os.ReadFile("static/shell/visit.js")
	if err != nil {
		t.Fatal(err)
	}
	page := `<!doctype html><script type="module">
import { arrivalOfThisVisit } from '/shell/visit.js';
import { run } from '/__harness.js';
const stage = sessionStorage.getItem('test.stage');
if (!stage) {
  localStorage.setItem('aii.lastSeenAt', '1000'); localStorage.setItem('aii.lastSeenSeq', '5');
  const first = arrivalOfThisVisit();
  if (first.at !== 1000 || first.seq !== 5) run(assert => assert(false, 'the first read did not hold the last visit: ' + JSON.stringify(first)));
  else {
    localStorage.setItem('aii.lastSeenAt', '2000'); localStorage.setItem('aii.lastSeenSeq', '9');
    sessionStorage.setItem('test.stage', 'reloaded');
    location.reload();
  }
} else if (stage === 'reloaded') {
  const again = arrivalOfThisVisit();
  if (again.at !== 1000 || again.seq !== 5) run(assert => assert(false, 'a reload changed what the page says of the last visit: ' + JSON.stringify(again)));
  else { sessionStorage.setItem('test.stage', 'new'); location.assign('/?again'); }
} else {
  run(assert => { const next = arrivalOfThisVisit(); assert(next.at === 2000 && next.seq === 9, 'coming again read the old visit: ' + JSON.stringify(next)); });
}
</script>`
	runPageInEngines(t, page, map[string][]byte{"/shell/visit.js": visit})
}
