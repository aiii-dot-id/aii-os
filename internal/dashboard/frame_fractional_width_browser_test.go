package dashboard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const frameFractionalWidthCSS = `
html, body { margin: 0; padding: 0; }
iframe { border: 0; display: block; height: 600px; }
iframe.w-767 { width: 767px; }
iframe.w-7675 { width: 767.5px; }
iframe.w-768 { width: 768px; }
`

const frameFractionalWidthOuterPage = `<!doctype html>
<meta charset="utf-8">
<link rel="stylesheet" href="/__outer.css">
<body>
<div id="host"></div>
<script type="module" src="/__outer.js"></script>
</body>`

const frameFractionalWidthOuterJS = `
import { report, until } from '/__harness.js';
import { frameHTML, requireDPR2 } from '/__frame.js';

const tick = () => new Promise(r => setTimeout(r, 40));

async function measureWidth(cls, label, mode) {
  const host = document.getElementById('host');
  host.innerHTML = '';
  const ifr = document.createElement('iframe');
  ifr.className = cls;
  const loaded = new Promise((resolve, reject) => {
    ifr.addEventListener('load', resolve, { once: true });
    ifr.addEventListener('error', () => reject(new Error('iframe load error at ' + label)), { once: true });
  });
  ifr.srcdoc = frameHTML;
  host.appendChild(ifr);
  await loaded;

  const w = ifr.contentWindow;
  const d = ifr.contentDocument;
  await until(() => w.__sockets && w.__sockets.length > 0);
  w.__sockets[0].open();
  await tick();
  w.__sockets[0].say({
    type: 'status',
    stats: {
      born: true, name: 'Mira', version: 'test', build: 'test',
      ledger_seq: 1, lifetime_ticks: 1, belief_count: 0,
      intention_count: 0, experience_count: 0, reflection_count: 0,
    },
  });
  await until(() => d.querySelector('.c-top-bar__who') && d.querySelector('.c-rail__who'));
  await tick();

  const topEl = d.querySelector('.c-top-bar__who');
  const railEl = d.querySelector('.c-rail__who');
  const topDisp = w.getComputedStyle(topEl).display;
  const railDisp = w.getComputedStyle(railEl).display;
  const topShown = topDisp !== 'none';
  const railShown = railDisp !== 'none';
  const shownCount = (topShown ? 1 : 0) + (railShown ? 1 : 0);
  const rectW = ifr.getBoundingClientRect().width;
  const mqMin = w.matchMedia('(min-width: 768px)').matches;
  const mqMax = w.matchMedia('(max-width: 767px)').matches;
  const mqComp = w.matchMedia('not all and (min-width: 768px)').matches;
  const mqMenuList = w.matchMedia('not all and (min-width: 768px), (hover: none) and (pointer: coarse)').matches;
  const summary = label + ' (dpr=' + w.devicePixelRatio + ', rect=' + rectW + 'px, min768=' + mqMin + ', max767=' + mqMax + ', notMin768=' + mqComp + ', menuList=' + mqMenuList + '): top=' + topDisp + ' rail=' + railDisp + ' shown=' + shownCount;

  if (shownCount !== 1) {
    throw new Error('expected exactly one of .c-top-bar__who / .c-rail__who displayed at ' + summary);
  }
  if (mode === '767') {
    if (!topShown || railShown || !mqMenuList) throw new Error('expected phone bar at ' + summary);
  } else if (mode === '768') {
    if (topShown || !railShown) throw new Error('expected desktop rail at ' + summary);
  } else if (mode === '767.5') {
    if (requireDPR2) {
      if (w.devicePixelRatio < 2 || mqMin || mqMax || !mqComp || !mqMenuList) {
        throw new Error('fractional (767, 768) gap was not exercised at ' + summary);
      }
      if (!topShown || railShown) {
        throw new Error('expected phone bar at fractional width ' + summary);
      }
    } else if (topShown !== !mqMin || railShown !== mqMin) {
      throw new Error('display disagreed with (min-width: 768px) at ' + summary);
    }
  }
  return summary;
}

(async () => {
  const lines = [];
  lines.push(await measureWidth('w-767', '767px', '767'));
  lines.push(await measureWidth('w-7675', '767.5px', '767.5'));
  lines.push(await measureWidth('w-768', '768px', '768'));
  report('OK\n' + lines.join('\n'));
})().catch(e => report('FAIL: ' + ((e && e.message) || e)));
`

func withEngineScale2(base browserEngine) (browserEngine, bool) {
	out := base
	switch base.name {
	case "gecko-firefox":
		basePrepare := base.prepare
		out.prepare = func(profileDir string) error {
			if basePrepare != nil {
				if err := basePrepare(profileDir); err != nil {
					return err
				}
			}
			f, err := os.OpenFile(filepath.Join(profileDir, "user.js"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = fmt.Fprintln(f, `user_pref("layout.css.devPixelsPerPx", "2.0");`)
			return err
		}
		return out, true
	case "blink-chrome", "blink-edge":
		baseArgs := base.args
		out.args = func(profileDir, url string) []string {
			return append([]string{"--force-device-scale-factor=2"}, baseArgs(profileDir, url)...)
		}
		return out, true
	default:
		return out, false
	}
}

func TestFrameHasNoFractionalWidthGapAt767Point5(t *testing.T) {
	read := func(p string) []byte {
		b, err := staticFS.ReadFile("static/" + p)
		if err != nil {
			t.Fatalf("read static/%s: %v", p, err)
		}
		return b
	}
	frameHTML := string(read("index.html"))
	const first = `<script src="./theme-boot.js"></script>`
	if !strings.Contains(frameHTML, first) {
		t.Fatal("index.html no longer has the shape this test loads it by")
	}
	frameHTML = strings.Replace(frameHTML, first, `<script src="/__socket.js"></script>`+first, 1)
	encoded, err := json.Marshal(frameHTML)
	if err != nil {
		t.Fatalf("marshal frameHTML: %v", err)
	}

	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}
	for _, found := range engines {
		found := found
		t.Run(found.engine.name, func(t *testing.T) {
			scaled, hasDPR2 := withEngineScale2(found.engine)
			modules := map[string][]byte{
				"/__outer.css": []byte(frameFractionalWidthCSS),
				"/__outer.js":  []byte(frameFractionalWidthOuterJS),
				"/__frame.js":  []byte(fmt.Sprintf("export const frameHTML = %s;\nexport const requireDPR2 = %t;\n", encoded, hasDPR2)),
				"/__socket.js": []byte(statusFakeSocketJS),
				"/theme.css":   read("theme.css"),
				"/layout.css":  read("layout.css"),
				"/custom.css":  read("custom.css"),
			}
			for _, s := range frameStyles {
				modules["/"+s] = read(s)
			}
			runPageInOneEngine(t, scaled, found.path, frameFractionalWidthOuterPage, modules, nil, 0, 0, 0)
		})
	}
}
