package dashboard

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const homeFirstLoadLine = 250_000

const homeFirstLoadSentCeiling = 179_307

const homeFirstLoadCeiling = 507_512

var staticRef = regexp.MustCompile(`(?m)(?:^\s*(?:import|export)\s[^;]*?\sfrom\s*'([^']+)'|^\s*import\s*'([^']+)')`)

func TestHomesFirstLoadIsMeasuredAndHeld(t *testing.T) {
	sent := 0
	read := func(p string) []byte {
		b, err := staticFS.ReadFile(p)
		if err != nil {
			t.Fatalf("%s is loaded by the page and is not embedded: %v", p, err)
		}
		if g := gzipOf(p, b); g != nil {
			sent += len(g)
		} else {
			sent += len(b)
		}
		return b
	}
	idx := read("static/index.html")
	total := len(idx)
	css := 0
	for _, m := range regexp.MustCompile(`<link rel="stylesheet" href="\./([^"]+\.css)"`).FindAllSubmatch(idx, -1) {
		n := len(read("static/" + string(m[1])))
		css += n
		total += n
	}
	var queue []string
	for _, m := range regexp.MustCompile(`<script[^>]*\ssrc="\./([^"]+\.js)"`).FindAllSubmatch(idx, -1) {
		queue = append(queue, "static/"+string(m[1]))
	}
	seen := map[string]bool{}
	js := 0
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		src := read(p)
		js += len(src)
		dir := p[:strings.LastIndex(p, "/")]
		for _, m := range staticRef.FindAllSubmatch(src, -1) {
			ref := string(m[1]) + string(m[2])
			if !strings.HasPrefix(ref, "./") && !strings.HasPrefix(ref, "../") {
				continue
			}
			queue = append(queue, joinStatic(dir, ref))
		}
	}
	total += js
	t.Logf("Home's first load, by the embedded static import graph: %d bytes uncompressed (index.html %d, %d modules %d, stylesheets %d); %d bytes as the server sends them", total, len(idx), len(seen), js, css, sent)
	if sent > homeFirstLoadLine {
		t.Errorf("HOME'S FIRST LOAD IS OVER ITS LINE: %d bytes as sent, the line is %d", sent, homeFirstLoadLine)
	}
	if sent > homeFirstLoadSentCeiling {
		t.Errorf("HOME'S FIRST LOAD AS SENT GREW PAST ITS CEILING: %d bytes, its ceiling is %d", sent, homeFirstLoadSentCeiling)
	}
	if total > homeFirstLoadCeiling {
		t.Errorf("HOME'S FIRST LOAD GREW PAST ITS CEILING: %d bytes, its ceiling is %d", total, homeFirstLoadCeiling)
	}
}

func joinStatic(dir, ref string) string {
	parts := strings.Split(dir, "/")
	for _, seg := range strings.Split(ref, "/") {
		switch seg {
		case ".", "":
		case "..":
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, "/")
}

func TestTheFirstLoadIsAskedForAtOnce(t *testing.T) {
	idx, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	var queue []string
	for _, m := range regexp.MustCompile(`<script type="module"[^>]*\ssrc="\./([^"]+\.js)"`).FindAllSubmatch(idx, -1) {
		queue = append(queue, "static/"+string(m[1]))
	}
	if len(queue) == 0 {
		t.Fatal("index.html loads no module by the shape this test reads")
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		src, err := staticFS.ReadFile(p)
		if err != nil {
			t.Fatalf("%s is loaded by the page and is not embedded: %v", p, err)
		}
		dir := p[:strings.LastIndex(p, "/")]
		for _, m := range staticRef.FindAllSubmatch(src, -1) {
			ref := string(m[1]) + string(m[2])
			if strings.HasPrefix(ref, "./") || strings.HasPrefix(ref, "../") {
				queue = append(queue, joinStatic(dir, ref))
			}
		}
	}
	want := make([]string, 0, len(seen))
	for p := range seen {
		want = append(want, strings.TrimPrefix(p, "static/"))
	}
	sort.Strings(want)
	var b strings.Builder
	for _, p := range want {
		b.WriteString(`<link rel="modulepreload" href="./` + p + `">` + "\n")
	}

	const preload = `<link rel="modulepreload"`
	start, end := strings.Index(string(idx), preload), strings.LastIndex(string(idx), preload)
	if start < 0 {
		t.Fatal("index.html has no modulepreload list")
	}
	end += strings.Index(string(idx)[end:], "\n") + 1
	have := string(idx)[start:end]
	if have == b.String() {
		return
	}
	if os.Getenv("AII_UPDATE_FIRST_LOAD_LIST") != "" {
		if err := os.WriteFile("static/index.html", []byte(strings.Replace(string(idx), have, b.String(), 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("index.html's list is not the first load's %d modules; AII_UPDATE_FIRST_LOAD_LIST=1 go test ./internal/dashboard/ -run '^TestTheFirstLoadIsAskedForAtOnce$' writes it again", len(want))
}
