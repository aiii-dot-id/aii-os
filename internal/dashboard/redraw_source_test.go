package dashboard

import (
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strings"
	"testing"
)

var rawDOMSinkRe = regexp.MustCompile(`\.(?:innerHTML|outerHTML)\s*(?:\+=|=(?:[^=]|$))|\.(?:replaceChildren|replaceWith|insertAdjacentHTML)\s*\(`)

var excludedNodeKindRe = regexp.MustCompile(
	`(?i)<\s*(?:math|template|optgroup|iframe|canvas)\b` +
		`|\btype\s*=\s*["'](?:color|url|email)["']` +
		`|\btype\s*:\s*["'](?:color|url|email)["']` +
		`|\b(?:createElement|h)\s*\(\s*["'](?:math|template|optgroup|iframe|canvas)["']`,
)

var interactiveLeafRe = regexp.MustCompile(
	`(?i)<\s*(?:input|select|textarea|button|details)\b` +
		`|<\s*a\b[^>]*\bhref\b` +
		`|\b(?:createElement|h)\s*\(\s*["'](?:input|select|textarea|button|details|a)["']` +
		`|\b(?:contenteditable|tabindex)\b`,
)

var rawSinkAllowlist = map[string]string{
	"static/components/in-words/in-words.js": "pure non-interactive formatted prose leaf",
	"static/components/mark/mark.js":         "pure non-interactive SVG mark canvas",
}

var rootViewHelperModules = map[string]bool{
	"static/firstboot.js":           true,
	"static/firstboot-restore.js":   true,
	"static/interaction-display.js": true,
	"static/interaction-view.js":    true,
	"static/sandbox.js":             true,
	"static/scripts.js":             true,
	"static/shell-auth.js":          true,
	"static/signin.js":              true,
	"static/tools.js":               true,
	"static/views.js":               true,
}

func isViewRedrawTarget(p string) bool {
	if !strings.HasSuffix(p, ".js") {
		return false
	}
	if strings.HasPrefix(p, "static/views/") ||
		strings.HasPrefix(p, "static/components/") ||
		strings.HasPrefix(p, "static/built-in/") {
		return true
	}
	return rootViewHelperModules[p]
}

func lexViewJS(src string) (codeOnly, noComments string) {
	b := []byte(src)
	n := len(b)
	code := make([]byte, n)
	noCom := make([]byte, n)
	i := 0
	canStartRegex := true
	var tplBraces []int

	blankChar := func(ch byte) byte {
		if ch == '\n' {
			return '\n'
		}
		return ' '
	}
	isIdentStart := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$'
	}
	isIdentPart := func(c byte) bool {
		return isIdentStart(c) || (c >= '0' && c <= '9')
	}
	isRegexKeyword := func(word string) bool {
		switch word {
		case "return", "case", "throw", "in", "of", "typeof", "void", "delete", "new", "else", "do", "yield", "await":
			return true
		}
		return false
	}

	readTemplate := func() {
		for i < n {
			c := b[i]
			noCom[i] = c
			if c == '\\' && i+1 < n {
				code[i] = ' '
				noCom[i+1] = b[i+1]
				code[i+1] = blankChar(b[i+1])
				i += 2
				continue
			}
			if c == '`' {
				code[i] = '`'
				i++
				canStartRegex = false
				return
			}
			if c == '$' && i+1 < n && b[i+1] == '{' {
				code[i], code[i+1] = '$', '{'
				noCom[i+1] = '{'
				i += 2
				tplBraces = append(tplBraces, 1)
				canStartRegex = true
				return
			}
			code[i] = blankChar(c)
			i++
		}
	}

	for i < n {
		c := b[i]

		if c == '/' && i+1 < n && b[i+1] == '/' {
			code[i], code[i+1] = ' ', ' '
			noCom[i], noCom[i+1] = ' ', ' '
			i += 2
			for i < n && b[i] != '\n' {
				code[i], noCom[i] = ' ', ' '
				i++
			}
			continue
		}

		if c == '/' && i+1 < n && b[i+1] == '*' {
			code[i], code[i+1] = ' ', ' '
			noCom[i], noCom[i+1] = ' ', ' '
			i += 2
			for i < n {
				if b[i] == '*' && i+1 < n && b[i+1] == '/' {
					code[i], code[i+1] = ' ', ' '
					noCom[i], noCom[i+1] = ' ', ' '
					i += 2
					break
				}
				ch := blankChar(b[i])
				code[i], noCom[i] = ch, ch
				i++
			}
			continue
		}

		if c == '\'' || c == '"' {
			q := c
			code[i], noCom[i] = q, q
			i++
			for i < n {
				ch := b[i]
				noCom[i] = ch
				if ch == '\\' && i+1 < n {
					code[i] = ' '
					noCom[i+1] = b[i+1]
					code[i+1] = blankChar(b[i+1])
					i += 2
					continue
				}
				if ch == q {
					code[i] = q
					i++
					break
				}
				code[i] = blankChar(ch)
				i++
			}
			canStartRegex = false
			continue
		}

		if c == '`' {
			code[i], noCom[i] = '`', '`'
			i++
			readTemplate()
			continue
		}

		if c == '/' && canStartRegex {
			code[i], noCom[i] = '/', '/'
			i++
			inClass := false
			for i < n {
				ch := b[i]
				noCom[i] = ch
				if ch == '\\' && i+1 < n {
					code[i] = ' '
					noCom[i+1] = b[i+1]
					code[i+1] = blankChar(b[i+1])
					i += 2
					continue
				}
				if ch == '[' {
					inClass = true
					code[i] = ' '
					i++
				} else if ch == ']' {
					inClass = false
					code[i] = ' '
					i++
				} else if ch == '/' && !inClass {
					code[i] = '/'
					i++
					break
				} else if ch == '\n' {
					code[i] = '\n'
					i++
					break
				} else {
					code[i] = ' '
					i++
				}
			}
			for i < n && isIdentStart(b[i]) {
				code[i], noCom[i] = b[i], b[i]
				i++
			}
			canStartRegex = false
			continue
		}

		if isIdentStart(c) {
			start := i
			for i < n && isIdentPart(b[i]) {
				code[i], noCom[i] = b[i], b[i]
				i++
			}
			canStartRegex = isRegexKeyword(string(b[start:i]))
			continue
		}

		if c >= '0' && c <= '9' {
			for i < n && (isIdentPart(b[i]) || b[i] == '.') {
				code[i], noCom[i] = b[i], b[i]
				i++
			}
			canStartRegex = false
			continue
		}
		code[i], noCom[i] = c, c
		i++
		if len(tplBraces) > 0 {
			if c == '{' {
				tplBraces[len(tplBraces)-1]++
				canStartRegex = true
				continue
			}
			if c == '}' {
				tplBraces[len(tplBraces)-1]--
				if tplBraces[len(tplBraces)-1] == 0 {
					tplBraces = tplBraces[:len(tplBraces)-1]
					readTemplate()
					continue
				}
				canStartRegex = true
				continue
			}
		}
		switch c {
		case ' ', '\t', '\r', '\n':

		case ')', ']':
			canStartRegex = false
		default:
			canStartRegex = true
		}
	}
	return string(code), string(noCom)
}

func lineOfOffset(s string, off int) int {
	return strings.Count(s[:off], "\n") + 1
}

func scanViewRedrawSource(path, src string, allowRawSink bool) []string {
	codeOnly, noComments := lexViewJS(src)
	var violations []string
	if !allowRawSink {
		for _, loc := range rawDOMSinkRe.FindAllStringIndex(codeOnly, -1) {
			violations = append(violations, fmt.Sprintf("%s:%d: forbidden raw DOM replacement %q (use dom.js morphHTML/patchChildren/morphElement or announce.js:renderInto)",
				path, lineOfOffset(codeOnly, loc[0]), strings.TrimSpace(codeOnly[loc[0]:loc[1]])))
		}
	} else {
		for _, loc := range interactiveLeafRe.FindAllStringIndex(noComments, -1) {
			violations = append(violations, fmt.Sprintf("%s:%d: allowlisted non-interactive leaf contains interactive markup/control %q",
				path, lineOfOffset(noComments, loc[0]), noComments[loc[0]:loc[1]]))
		}
	}
	for _, loc := range excludedNodeKindRe.FindAllStringIndex(noComments, -1) {
		violations = append(violations, fmt.Sprintf("%s:%d: excluded node kind %q (extend dom.js and its tests before introducing)",
			path, lineOfOffset(noComments, loc[0]), noComments[loc[0]:loc[1]]))
	}
	return violations
}

var shippedImportSpecRe = regexp.MustCompile(
	`(?m)(?:^\s*(?:import|export)[\s*{][^;]*?\bfrom\s*['"]([^'"]+)['"]|^\s*import\s*['"]([^'"]+)['"]|\bimport\s*\(\s*['"]([^'"]+)['"]\s*(?:,|\)))`,
)

const settingsKeepStandInPath = "static/views/settings/keep.js"

func resolvesToDashboardAsset(filePath, spec, targetAsset string) bool {
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") &&
		!(strings.HasPrefix(spec, "/") && !strings.HasPrefix(spec, "//")) {
		return false
	}
	ref, err := url.Parse(spec)
	if err != nil || ref.Scheme != "" || ref.Host != "" {
		return false
	}
	rel := strings.TrimPrefix(filePath, "static/")
	for _, routeRoot := range []string{"/", shippedPrefix, plainPrefix} {
		base := &url.URL{Scheme: "http", Host: "dashboard.invalid", Path: routeRoot + rel}
		p := path.Clean(base.ResolveReference(ref).Path)
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if rest, ok := strings.CutPrefix(p, shippedPrefix); ok {
			p = "/" + rest
		} else if rest, ok := strings.CutPrefix(p, plainPrefix); ok {
			p = "/" + rest
		}
		p = path.Clean(p)
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		if "static"+p == targetAsset {
			return true
		}
	}
	return false
}

func scanForbiddenKeepImports(filePath, src string) []string {
	codeOnly, noComments := lexViewJS(src)
	var violations []string
	for _, m := range shippedImportSpecRe.FindAllStringSubmatchIndex(noComments, -1) {
		head := codeOnly[m[0]:m[1]]
		if !strings.Contains(head, "import") && !strings.Contains(head, "export") {
			continue
		}
		var spec string
		for g := 2; g+1 < len(m); g += 2 {
			if m[g] >= 0 {
				spec = noComments[m[g]:m[g+1]]
				break
			}
		}
		if spec == "" {
			continue
		}
		if resolvesToDashboardAsset(filePath, spec, settingsKeepStandInPath) {
			violations = append(violations, fmt.Sprintf("%s:%d: shipped module imports stand-in %q (use announce.js:renderInto / dom.js directly)",
				filePath, lineOfOffset(noComments, m[0]), spec))
		}
	}
	return violations
}

func TestNoShippedModuleImportsSettingsKeep(t *testing.T) {
	if _, err := staticFS.ReadFile(settingsKeepStandInPath); err != nil {
		t.Fatalf("stand-in %s is missing from embed: %v", settingsKeepStandInPath, err)
	}
	scanned := 0
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".js") {
			return nil
		}
		scanned++
		raw, rerr := staticFS.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read embedded %s: %v", p, rerr)
		}
		for _, v := range scanForbiddenKeepImports(p, string(raw)) {
			t.Error(v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d embedded JS modules; walk may be broken", scanned)
	}
}

func TestNoRawViewMarkupReplacement(t *testing.T) {
	seenAllow := map[string]bool{}
	seenRoot := map[string]bool{}
	scanned := 0
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !isViewRedrawTarget(p) {
			return nil
		}
		scanned++
		if rootViewHelperModules[p] {
			seenRoot[p] = true
		}
		raw, rerr := staticFS.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read embedded %s: %v", p, rerr)
		}
		_, allow := rawSinkAllowlist[p]
		if allow {
			seenAllow[p] = true
		}
		for _, v := range scanViewRedrawSource(p, string(raw), allow) {
			t.Error(v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 60 {
		t.Fatalf("scanned only %d view/component JS files; target matcher may be broken", scanned)
	}
	for p := range rootViewHelperModules {
		if !seenRoot[p] {
			t.Errorf("expected root view/helper module %s was not visited", p)
		}
	}
	for p := range rawSinkAllowlist {
		if !seenAllow[p] {
			t.Errorf("stale rawSinkAllowlist entry %s was not visited", p)
		}
	}
}

func TestNoRawViewMarkupReplacementRefusesViolations(t *testing.T) {
	for _, mustInclude := range []string{
		"static/tools.js",
		"static/sandbox.js",
		"static/signin.js",
		"static/shell-auth.js",
		"static/firstboot.js",
		"static/firstboot-restore.js",
		"static/views/settings.js",
		"static/components/note/note.js",
	} {
		if !isViewRedrawTarget(mustInclude) {
			t.Errorf("isViewRedrawTarget(%q) = false, want true", mustInclude)
		}
	}
	if isViewRedrawTarget("static/dom.js") {
		t.Errorf("isViewRedrawTarget(static/dom.js) = true, want false (single morph owner)")
	}

	badCases := []struct {
		name         string
		path         string
		src          string
		allowRawSink bool
	}{
		{"innerHTML assign", "static/views/x.js", `el.innerHTML = '<p>hi</p>';`, false},
		{"innerHTML assign newline", "static/views/x.js", "el.innerHTML =\n '<p>hi</p>';", false},
		{"innerHTML concat", "static/views/x.js", `el.innerHTML += '<p>hi</p>';`, false},
		{"outerHTML assign", "static/views/x.js", `el.outerHTML = '<div></div>';`, false},
		{"replaceChildren", "static/views/x.js", `el.replaceChildren(child);`, false},
		{"replaceWith", "static/views/x.js", `el.replaceWith(other);`, false},
		{"insertAdjacentHTML", "static/views/x.js", `el.insertAdjacentHTML('beforeend', '<p>x</p>');`, false},
		{"offending root helper tools.js", "static/tools.js", `export function renderTools(el) { el.innerHTML = '<input type="checkbox">'; }`, false},
		{"sink inside template expression", "static/views/x.js", "const s = `${(el.innerHTML = 'x')}`;", false},
		{"sink after backtick regex literal", "static/views/x.js", "const FENCE = /^ {0,3}```/;\nel.innerHTML = '<p>hidden</p>';", false},
		{"excluded optgroup markup", "static/views/x.js", `return '<select><optgroup label="a"></optgroup></select>';`, false},
		{"excluded iframe markup", "static/views/x.js", `return '<iframe src="about:blank"></iframe>';`, false},
		{"excluded canvas markup", "static/views/x.js", `return '<canvas width="10"></canvas>';`, false},
		{"excluded math markup", "static/views/x.js", `return '<math><mi>x</mi></math>';`, false},
		{"excluded template markup", "static/views/x.js", `return '<template><div></div></template>';`, false},
		{"excluded input email attr", "static/views/x.js", `return '<input type="email" id="e">';`, false},
		{"excluded input color attr", "static/views/x.js", `return '<input type="color" id="c">';`, false},
		{"excluded input url attr", "static/views/x.js", `return '<input type="url" id="u">';`, false},
		{"excluded h input email", "static/views/x.js", `return h('input', { type: 'email' });`, false},
		{"excluded h iframe", "static/views/x.js", `return h('iframe', { src: 'x' });`, false},
		{"excluded createElement canvas", "static/views/x.js", `const c = document.createElement('canvas');`, false},
		{"interactive button in allowlisted leaf", "static/components/in-words/in-words.js", `el.replaceChildren(h('button', {}, 'x'));`, true},
		{"interactive link markup in allowlisted leaf", "static/components/in-words/in-words.js", `el.replaceChildren('<a href="https://example.com">x</a>');`, true},
		{"interactive h link in allowlisted leaf", "static/components/in-words/in-words.js", `el.replaceChildren(h('a', { href: '#x' }, 'x'));`, true},
		{"focusable tabindex in allowlisted leaf", "static/components/mark/mark.js", `el.replaceChildren(h('span', { tabindex: '0' }, 'x'));`, true},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scanViewRedrawSource(tc.path, tc.src, tc.allowRawSink); len(got) == 0 {
				t.Fatalf("expected violation for %s, got none", tc.name)
			}
		})
	}

	goodCases := []struct {
		name string
		src  string
	}{
		{"commented sinks and inputmode url", "// el.innerHTML = 'commented out';\n/* <iframe src='x'></iframe> */\nconst FENCE = /^ {0,3}```/;\nexport function draw(el) { morphHTML(el, '<input type=\"text\" inputmode=\"url\">'); }\n"},
		{"read-only innerHTML equality comparison", "export function same(a, b) { return a.innerHTML === b.innerHTML || a.innerHTML == b.outerHTML; }\n"},
		{"quoted diagnostic prose naming forbidden APIs", "export const msg = 'avoid el.innerHTML = x, el.replaceChildren(y), or el.insertAdjacentHTML(z)';\n"},
	}
	for _, tc := range goodCases {
		t.Run("clean/"+tc.name, func(t *testing.T) {
			if got := scanViewRedrawSource("static/views/good.js", tc.src, false); len(got) != 0 {
				t.Fatalf("unexpected violation on %s: %v", tc.name, got)
			}
		})
	}

	keepBad := []struct {
		name string
		path string
		src  string
	}{
		{"relative import from views/settings.js", "static/views/settings.js", `import { renderKeeping } from './settings/keep.js';`},
		{"sibling import from views/settings/model.js", "static/views/settings/model.js", `import { renderKeeping } from "./keep.js";`},
		{"dynamic relative import from app.js", "static/app.js", `const m = await import('./views/settings/keep.js');`},
		{"dynamic root-relative import from app.js", "static/app.js", `const m = await import('/views/settings/keep.js');`},
		{"shipped route import from app.js", "static/app.js", `import { renderKeeping } from '/shipped/views/settings/keep.js';`},
		{"plain route re-export from app.js", "static/app.js", `export { renderKeeping } from '/plain/views/settings/keep.js';`},
		{"relative import with query", "static/views/settings/model.js", `import { renderKeeping } from './keep.js?v=1';`},
		{"relative import with fragment", "static/views/settings/model.js", `import { renderKeeping } from './keep.js#frag';`},
		{"shipped route dynamic import with query and fragment", "static/app.js", `const m = await import('/shipped/views/settings/keep.js?v=1#frag');`},
		{"percent-encoded path spelling", "static/app.js", `import '/views/settings/%6be%65p.js';`},
	}
	for _, tc := range keepBad {
		t.Run("keep_import/"+tc.name, func(t *testing.T) {
			if got := scanForbiddenKeepImports(tc.path, tc.src); len(got) == 0 {
				t.Fatalf("expected forbidden keep.js import violation for %s, got none", tc.name)
			}
		})
	}
	keepGood := []struct {
		name string
		path string
		src  string
	}{
		{"commented import", "static/views/settings/model.js", "// import { renderKeeping } from './keep.js';\nexport const x = 1;\n"},
		{"shell keep import is distinct", "static/views/settings/model.js", "import { collect } from '../../shell/keep.js';\n"},
		{"shipped shell keep import is distinct", "static/app.js", "import { collect } from '/shipped/shell/keep.js?v=1#frag';\n"},
		{"plain shell keep import is distinct", "static/app.js", "import { collect } from '/plain/shell/keep.js';\n"},
	}
	for _, tc := range keepGood {
		t.Run("keep_import_clean/"+tc.name, func(t *testing.T) {
			if got := scanForbiddenKeepImports(tc.path, tc.src); len(got) != 0 {
				t.Fatalf("unexpected violation for %s: %v", tc.name, got)
			}
		})
	}
}
