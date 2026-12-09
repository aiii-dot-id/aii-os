package dashboard

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	jsCtxCode    byte = 'C'
	jsCtxString  byte = 'S'
	jsCtxComment byte = 'M'
	jsCtxRegex   byte = 'R'
)

var schemeDerivationPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*===?\s*(?:'https:'|"https:")\s*\?\s*(?:'wss://'|"wss://")\s*:\s*(?:'ws://'|"ws://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*===?\s*(?:'https:'|"https:")\s*\?\s*(?:'https://'|"https://")\s*:\s*(?:'http://'|"http://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*!==?\s*(?:'https:'|"https:")\s*\?\s*(?:'ws://'|"ws://")\s*:\s*(?:'wss://'|"wss://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*!==?\s*(?:'https:'|"https:")\s*\?\s*(?:'http://'|"http://")\s*:\s*(?:'https://'|"https://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*===?\s*(?:'http:'|"http:")\s*\?\s*(?:'ws://'|"ws://")\s*:\s*(?:'wss://'|"wss://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*===?\s*(?:'http:'|"http:")\s*\?\s*(?:'http://'|"http://")\s*:\s*(?:'https://'|"https://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*!==?\s*(?:'http:'|"http:")\s*\?\s*(?:'wss://'|"wss://")\s*:\s*(?:'ws://'|"ws://")`),
	regexp.MustCompile(`(?:window\.)?location\.protocol\s*!==?\s*(?:'http:'|"http:")\s*\?\s*(?:'https://'|"https://")\s*:\s*(?:'http://'|"http://")`),
}

var svgNamespaceUse = regexp.MustCompile(
	`(?:\bconst\s+(?:NS|SVG|SVG_NS)\s*=\s*|\bnamespaceURI\s*[!=]==?\s*|\bcreateElementNS\(\s*)(?:'http://www\.w3\.org/2000/svg'|"http://www\.w3\.org/2000/svg")`,
)

func isJSIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$'
}

func hasSafeIdentifierBoundary(s string, pos int) bool {
	if pos == 0 {
		return true
	}
	c := s[pos-1]
	return !isJSIdentByte(c) && c != '.'
}

func scanJSComment(body string, ctx []byte, i int) int {
	ctx[i], ctx[i+1] = jsCtxComment, jsCtxComment
	if body[i+1] == '/' {
		i += 2
		for i < len(body) && body[i] != '\n' {
			ctx[i] = jsCtxComment
			i++
		}
		return i
	}
	i += 2
	for i < len(body) {
		ctx[i] = jsCtxComment
		if body[i] == '*' && i+1 < len(body) && body[i+1] == '/' {
			ctx[i+1] = jsCtxComment
			return i + 2
		}
		i++
	}
	return i
}

func scanJSQuoted(body string, ctx []byte, i int, quote byte) int {
	ctx[i] = jsCtxString
	i++
	for i < len(body) {
		ctx[i] = jsCtxString
		if body[i] == '\\' && i+1 < len(body) {
			ctx[i+1] = jsCtxString
			i += 2
			continue
		}
		if body[i] == quote || body[i] == '\n' {
			return i + 1
		}
		i++
	}
	return i
}

func scanJSRegex(body string, ctx []byte, i int) int {
	ctx[i] = jsCtxRegex
	i++
	inClass := false
	for i < len(body) {
		ctx[i] = jsCtxRegex
		if body[i] == '\\' && i+1 < len(body) {
			ctx[i+1] = jsCtxRegex
			i += 2
			continue
		}
		if body[i] == '\n' {
			return i + 1
		}
		if body[i] == '[' {
			inClass = true
		} else if body[i] == ']' {
			inClass = false
		} else if body[i] == '/' && !inClass {
			return i + 1
		}
		i++
	}
	return i
}

func jsCanStartRegex(body string, prevCode int) bool {
	if prevCode < 0 {
		return true
	}
	c := body[prevCode]
	if (c == '+' || c == '-') && prevCode > 0 && body[prevCode-1] == c {
		return false
	}
	if strings.IndexByte("=([,:;!&|?{}~^+-*%<>", c) >= 0 {
		return true
	}
	if !isJSIdentByte(c) {
		return false
	}
	start := prevCode
	for start > 0 && isJSIdentByte(body[start-1]) {
		start--
	}
	switch body[start : prevCode+1] {
	case "return", "case", "throw", "in", "of", "typeof", "void", "delete", "new", "else", "do", "yield", "await":
		return true
	}
	return false
}

func scanJSTemplateChunk(body string, ctx []byte, i int, interpStack *[]int) (next int, stillInTemplate bool, prevCode int) {
	n := len(body)
	for i < n {
		ctx[i] = jsCtxString
		if body[i] == '\\' && i+1 < n {
			ctx[i+1] = jsCtxString
			i += 2
			continue
		}
		if body[i] == '`' {
			return i + 1, false, i
		}
		if body[i] == '$' && i+1 < n && body[i+1] == '{' {
			ctx[i+1] = jsCtxString
			*interpStack = append(*interpStack, 0)
			return i + 2, false, i + 1
		}
		i++
	}
	return i, true, -1
}

func jsByteContext(body string) []byte {
	n := len(body)
	ctx := make([]byte, n)
	prevCode := -1
	inTemplate := false
	var interpStack []int

	for i := 0; i < n; {
		if inTemplate {
			var p int
			i, inTemplate, p = scanJSTemplateChunk(body, ctx, i, &interpStack)
			if p >= 0 {
				prevCode = p
			}
			continue
		}
		c := body[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			ctx[i] = jsCtxCode
			i++
		case c == '/' && i+1 < n && (body[i+1] == '/' || body[i+1] == '*'):
			i = scanJSComment(body, ctx, i)
		case c == '\'' || c == '"':
			end := scanJSQuoted(body, ctx, i, c)
			prevCode, i = end-1, end
		case c == '`':
			ctx[i] = jsCtxString
			inTemplate = true
			i++
		case c == '/' && jsCanStartRegex(body, prevCode):
			end := scanJSRegex(body, ctx, i)
			prevCode, i = end-1, end
		case c == '}' && len(interpStack) > 0 && interpStack[len(interpStack)-1] == 0:
			interpStack = interpStack[:len(interpStack)-1]
			ctx[i] = jsCtxString
			inTemplate = true
			i++
		default:
			if c == '{' && len(interpStack) > 0 {
				interpStack[len(interpStack)-1]++
			} else if c == '}' && len(interpStack) > 0 {
				interpStack[len(interpStack)-1]--
			}
			ctx[i] = jsCtxCode
			prevCode = i
			i++
		}
	}
	return ctx
}

func maskExecutablePattern(body string, ctx, out []byte, pat *regexp.Regexp, requireBoundary bool) bool {
	matched := false
	for _, loc := range pat.FindAllStringIndex(body, -1) {
		if ctx[loc[0]] != jsCtxCode {
			continue
		}
		if requireBoundary && !hasSafeIdentifierBoundary(body, loc[0]) {
			continue
		}
		for k := loc[0]; k < loc[1]; k++ {
			out[k] = ' '
		}
		matched = true
	}
	return matched
}

func stripAllowedSchemeUses(body string) (remaining string, sawDerivation bool) {
	ctx := jsByteContext(body)
	out := []byte(body)
	for _, pat := range schemeDerivationPatterns {
		if maskExecutablePattern(body, ctx, out, pat, true) {
			sawDerivation = true
		}
	}
	maskExecutablePattern(body, ctx, out, svgNamespaceUse, false)
	return string(out), sawDerivation
}

func findPlaintextFrameScheme(body string) (string, bool) {
	remaining, _ := stripAllowedSchemeUses(body)
	for _, plain := range []string{"'ws://", `"ws://`, "`ws://", "'http://", `"http://`, "`http://"} {
		if strings.Contains(remaining, plain) {
			return plain, true
		}
	}
	return "", false
}

func checkFrameSchemeFile(filePath, body string) (sawDerivation bool, errs []string) {

	for _, bad := range []string{"new WebSocket('", `new WebSocket("`, "new WebSocket(`"} {
		if strings.Contains(body, bad) {
			errs = append(errs, fmt.Sprintf("%s dials a socket from a literal scheme (%s) — derive it from location.protocol, which cannot disagree with the page", filePath, bad))
		}
	}

	remaining, sawDerivation := stripAllowedSchemeUses(body)
	for _, plain := range []string{"'ws://", `"ws://`, "`ws://", "'http://", `"http://`, "`http://"} {
		if strings.Contains(remaining, plain) {
			errs = append(errs, fmt.Sprintf("%s names a plaintext scheme (%s) outside a location.protocol derivation", filePath, plain))
		}
	}
	return sawDerivation, errs
}

func checkFrameSchemeTree(fsys fs.FS, root string) (checked int, sawDerivation bool, errs []string, err error) {
	walkErr := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, inErr error) error {
		if inErr != nil {
			return inErr
		}
		if d.IsDir() || (!strings.HasSuffix(d.Name(), ".js") && !strings.HasSuffix(d.Name(), ".html")) {
			return nil
		}
		raw, readErr := fs.ReadFile(fsys, p)
		if readErr != nil {
			return readErr
		}
		checked++
		derived, fileErrs := checkFrameSchemeFile(p, string(raw))
		errs = append(errs, fileErrs...)
		if derived {
			sawDerivation = true
		}
		return nil
	})
	return checked, sawDerivation, errs, walkErr
}

func TestTheShippedFrameDerivesItsSchemeRatherThanNamingOne(t *testing.T) {
	checked, sawDerivation, errs, err := checkFrameSchemeTree(staticFS, "static")
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range errs {
		t.Error(msg)
	}
	if checked == 0 {
		t.Fatal("no frame files were read; this test proves nothing")
	}

	if !sawDerivation {
		t.Error("no frame file derives its scheme from location.protocol — the socket is either gone or hardcoded again")
	}
	t.Logf("checked %d frame files", checked)
}

type schemeRejectCase struct {
	name        string
	body        string
	wantSubstr  string
	wantDerived bool
}

var schemeRejectCases = []schemeRejectCase{
	{
		name:        "derivation_plus_hardcoded_http_double_quotes",
		body:        "const s = location.protocol === 'https:' ? 'wss://' : 'ws://';\nconst u = \"http://127.0.0.1:8080/x\";\n",
		wantSubstr:  `"http://`,
		wantDerived: true,
	},
	{
		name:        "derivation_plus_hardcoded_http_template_literal",
		body:        "const s = location.protocol === 'https:' ? 'wss://' : 'ws://';\nconst u = `http://${host}/x`;\n",
		wantSubstr:  "`http://",
		wantDerived: true,
	},
	{
		name:        "derivation_plus_hardcoded_ws",
		body:        "const s = location.protocol === 'https:' ? 'wss://' : 'ws://';\nconst u = 'ws://127.0.0.1:9000/ws';\n",
		wantSubstr:  "'ws://",
		wantDerived: true,
	},
	{
		name:        "bare_location_protocol_does_not_excuse_plaintext",
		body:        "const via = channelWanted(location.protocol, location.hostname);\nconst u = 'http://127.0.0.1/x';\n",
		wantSubstr:  "'http://",
		wantDerived: false,
	},
	{
		name:        "inverted_polarity_derivation_rejected",
		body:        "const s = location.protocol === 'https:' ? 'ws://' : 'wss://';\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "mismatched_scheme_pair_rejected",
		body:        "const s = location.protocol === 'https:' ? 'wss://' : 'http://';\n",
		wantSubstr:  "'http://",
		wantDerived: false,
	},
	{
		name:        "host_baked_into_plaintext_branch_rejected",
		body:        "const s = location.protocol === 'https:' ? 'wss://' : 'ws://127.0.0.1:8080';\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "fake_receiver_location_protocol_rejected",
		body:        "const s = fake.location.protocol === 'https:' ? 'wss://' : 'ws://';\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "line_comment_derivation_does_not_count_or_excuse",
		body:        "// const s = location.protocol === 'https:' ? 'wss://' : 'ws://';\nconst u = 'http://127.0.0.1/x';\n",
		wantSubstr:  "'http://",
		wantDerived: false,
	},
	{
		name:        "inline_line_comment_derivation_does_not_count",
		body:        "const x = 1; // location.protocol === 'https:' ? 'wss://' : 'ws://'\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "multiline_block_comment_without_star_does_not_count",
		body:        "/*\nlocation.protocol === 'https:' ? 'wss://' : 'ws://'\n*/\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "inline_block_comment_derivation_does_not_count",
		body:        "const x = 1; /* location.protocol === 'https:' ? 'wss://' : 'ws://' */\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "double_quoted_string_derivation_does_not_count",
		body:        "const doc = \"location.protocol === 'https:' ? 'wss://' : 'ws://'\";\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "template_literal_derivation_does_not_count",
		body:        "const doc = `location.protocol === 'https:' ? 'wss://' : 'ws://'`;\n",
		wantSubstr:  "'ws://",
		wantDerived: false,
	},
	{
		name:        "derivation_and_svg_ns_plus_planted_http_rejected",
		body:        "const SVG_NS = 'http://www.w3.org/2000/svg';\nconst s = location.protocol === 'https:' ? 'wss://' : 'ws://';\nconst u = 'http://127.0.0.1:8080/api';\n",
		wantSubstr:  "'http://",
		wantDerived: true,
	},
}

var schemeAcceptCases = []struct {
	name string
	body string
}{
	{name: "https_eq_wss_ws_single", body: "const s = location.protocol === 'https:' ? 'wss://' : 'ws://';"},
	{name: "https_eq_https_http_double", body: `const s = location.protocol === "https:" ? "https://" : "http://";`},
	{name: "window_https_neq_ws_wss", body: "const s = window.location.protocol !== 'https:' ? 'ws://' : 'wss://';"},
	{name: "http_eq_http_https", body: "const s = location.protocol === 'http:' ? 'http://' : 'https://';"},
	{name: "http_neq_wss_ws", body: "const s = location.protocol !== 'http:' ? 'wss://' : 'ws://';"},
	{name: "regex_with_quote_before_derivation", body: "const c = s.replace(/\"/g, '');\nconst ws = location.protocol === 'https:' ? 'wss://' : 'ws://';"},
	{name: "template_interpolation_derivation", body: "const u = `${location.protocol === 'https:' ? 'wss://' : 'ws://'}${location.host}/ws`;"},
	{name: "derivation_plus_exact_svg_ns", body: "const SVG_NS = 'http://www.w3.org/2000/svg';\nconst ws = location.protocol === 'https:' ? 'wss://' : 'ws://';"},
}

func TestSchemeExceptionAppliesOnlyToTheDerivation(t *testing.T) {
	t.Run("shipped_ws_js_with_planted_http_fails", func(t *testing.T) {
		raw, err := fs.ReadFile(staticFS, "static/ws.js")
		if err != nil {
			t.Fatal(err)
		}
		derived, errs := checkFrameSchemeFile("static/ws.js", string(raw))
		if !derived || len(errs) != 0 {
			t.Fatalf("shipped static/ws.js expected derived=true errs=0, got derived=%v errs=%v", derived, errs)
		}
		planted := string(raw) + "\nconst planted = fetch('http://127.0.0.1:8080/api');\n"
		_, errs = checkFrameSchemeFile("static/ws.js", planted)
		if !hasErrContaining(errs, "'http://") {
			t.Fatalf("planted hardcoded http:// in static/ws.js was excused by the file's derivation; errs=%v", errs)
		}
	})
	for _, tc := range schemeRejectCases {
		t.Run(tc.name, func(t *testing.T) {
			derived, errs := checkFrameSchemeFile("static/fake.js", tc.body)
			if !hasErrContaining(errs, tc.wantSubstr) {
				t.Errorf("expected error containing %q, got errs=%v", tc.wantSubstr, errs)
			}
			if derived != tc.wantDerived {
				t.Errorf("derived=%v, want %v", derived, tc.wantDerived)
			}
		})
	}
	for _, tc := range schemeAcceptCases {
		t.Run(tc.name, func(t *testing.T) {
			derived, errs := checkFrameSchemeFile("static/fake.js", tc.body)
			if !derived || len(errs) != 0 {
				t.Errorf("expected derived=true errs=0, got derived=%v errs=%v", derived, errs)
			}
		})
	}
}

type errFS struct{ err error }

func (e errFS) Open(string) (fs.File, error) { return nil, e.err }

func TestShippedFrameWalksNestedModulesAndFailsOnReadError(t *testing.T) {
	t.Run("nested_module_hardcoded_http_fails", func(t *testing.T) {
		tree := fstest.MapFS{
			"static/ws.js":           {Data: []byte("const ws = location.protocol === 'https:' ? 'wss://' : 'ws://';\n")},
			"static/shell/nested.js": {Data: []byte("export const leak = () => fetch('http://127.0.0.1:8080/api');\n")},
		}
		checked, derived, errs, err := checkFrameSchemeTree(tree, "static")
		if err != nil {
			t.Fatalf("unexpected traversal error: %v", err)
		}
		if checked != 2 || !derived {
			t.Errorf("checked=%d derived=%v, want checked=2 derived=true", checked, derived)
		}
		if !hasErrContaining(errs, "static/shell/nested.js") || !hasErrContaining(errs, "'http://") {
			t.Errorf("expected nested module error naming static/shell/nested.js and 'http://, got errs=%v", errs)
		}
	})
	t.Run("traversal_error_is_returned", func(t *testing.T) {
		boom := errors.New("boom-read-dir")
		_, _, _, err := checkFrameSchemeTree(errFS{err: boom}, "static")
		if !errors.Is(err, boom) {
			t.Fatalf("expected traversal error %v, got %v", boom, err)
		}
	})
}

func TestFrameSchemeAllowsOnlyExactSVGNamespaceAndRefusesPlaintextURLs(t *testing.T) {
	for _, okSrc := range []string{
		`const NS = 'http://www.w3.org/2000/svg';`,
		`const SVG = 'http://www.w3.org/2000/svg';`,
		`const SVG_NS = 'http://www.w3.org/2000/svg';`,
		`const SVG_NS = "http://www.w3.org/2000/svg";`,
		`if (!root.firstChild && root.namespaceURI !== 'http://www.w3.org/2000/svg') {}`,
		`if (root.namespaceURI === "http://www.w3.org/2000/svg") {}`,
		`document.createElementNS('http://www.w3.org/2000/svg', 'svg');`,
		`const u = (location.protocol === 'https:' ? 'https://' : 'http://') + 'x';`,
	} {
		if plain, bad := findPlaintextFrameScheme(okSrc); bad {
			t.Fatalf("unexpected refusal (%s) for %q", plain, okSrc)
		}
	}
	for _, badSrc := range []string{
		`fetch('http://www.w3.org/2000/svg')`,
		`fetch("http://www.w3.org/2000/svg")`,
		`const endpoint = 'http://www.w3.org/2000/svg';`,
		`fetch('http://www.w3.org/2000/svg/extra')`,
		`// const SVG = 'http://www.w3.org/2000/svg';`,
		`const s = "const SVG = 'http://www.w3.org/2000/svg'";`,
		`fetch("http://127.0.0.1:8080/api")`,
		`const u = 'http://example.test';`,
		`const s = 'ws://127.0.0.1/ws';`,
		`const s = "ws://example.test/ws";`,
	} {
		if _, bad := findPlaintextFrameScheme(badSrc); !bad {
			t.Fatalf("expected plaintext scheme refusal for %q", badSrc)
		}
	}
}

func hasErrContaining(errs []string, needle string) bool {
	for _, e := range errs {
		if strings.Contains(e, needle) {
			return true
		}
	}
	return false
}
