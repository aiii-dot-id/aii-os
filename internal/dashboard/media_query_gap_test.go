package dashboard

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var mediaWidthClauseRE = regexp.MustCompile(`(?i)\(\s*(min|max)-width\s*:\s*(\d+)\s*px\s*\)`)

type mediaWidthHit struct {
	file string
	line int
	kind string
	px   int
	text string
}

func findMediaQueryBreakpointGaps(files map[string]string) []string {
	minSet := map[int]string{}
	var maxHits []mediaWidthHit

	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, p := range paths {
		for i, line := range strings.Split(files[p], "\n") {
			for _, m := range mediaWidthClauseRE.FindAllStringSubmatch(line, -1) {
				kind := strings.ToLower(m[1])
				px, err := strconv.Atoi(m[2])
				if err != nil {
					continue
				}
				if kind == "min" {
					if _, ok := minSet[px]; !ok {
						minSet[px] = fmt.Sprintf("%s:%d", p, i+1)
					}
				} else {
					maxHits = append(maxHits, mediaWidthHit{
						file: p,
						line: i + 1,
						kind: kind,
						px:   px,
						text: strings.TrimSpace(line),
					})
				}
			}
		}
	}

	var gaps []string
	for _, h := range maxHits {
		if pairLoc, ok := minSet[h.px+1]; ok {
			gaps = append(gaps, fmt.Sprintf("%s:%d: (max-width: %dpx) leaves (%d, %d)px gap with (min-width: %dpx) at %s: %s",
				h.file, h.line, h.px, h.px, h.px+1, h.px+1, pairLoc, h.text))
		}
	}
	return gaps
}

func TestEmbeddedStaticHasNoMediaQueryBreakpointGap(t *testing.T) {
	t.Run("rejects_paired_gap_and_accepts_complement", func(t *testing.T) {
		bad := findMediaQueryBreakpointGaps(map[string]string{
			"a.css": "@media (min-width: 768px) { .a { display: none; } }\n@media (max-width: 767px) { .b { display: none; } }\n",
			"b.js":  "const m = window.matchMedia('(max-width: 767px)');\n",
		})
		if len(bad) != 2 {
			t.Fatalf("expected 2 paired gaps (CSS + JS), got %d: %v", len(bad), bad)
		}
		good := findMediaQueryBreakpointGaps(map[string]string{
			"a.css": "@media (min-width: 768px) { .a { display: none; } }\n@media not all and (min-width: 768px) { .b { display: none; } }\n@media (max-width: 520px) { .c { width: 100%; } }\n",
			"b.js":  "const m = window.matchMedia('not all and (min-width: 768px)');\n",
		})
		if len(good) != 0 {
			t.Fatalf("complement and unpaired max-width should have 0 gaps, got: %v", good)
		}
	})

	t.Run("embedded_static_files", func(t *testing.T) {
		files := map[string]string{}
		err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".css", ".js", ".mjs", ".html", ".svg":
			default:
				return nil
			}
			raw, rerr := staticFS.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			files[p] = string(raw)
			return nil
		})
		if err != nil {
			t.Fatalf("walk staticFS: %v", err)
		}
		if gaps := findMediaQueryBreakpointGaps(files); len(gaps) > 0 {
			t.Fatalf("found %d paired (max-width: Npx)/(min-width: N+1px) breakpoint gap(s) in embedded static/:\n%s",
				len(gaps), strings.Join(gaps, "\n"))
		}
	})
}
