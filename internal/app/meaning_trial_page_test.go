//go:build (linux && !android) || (darwin && !ios)

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

func resolveMeaningTrialChrome(rawEnv string, find func(string) (string, []string)) (chrome string, skipReport map[string]any, err error) {
	bin, skipWhy, err := resolveChromeOrErr(rawEnv, find)
	if err != nil {
		return "", nil, err
	}
	if bin == "" {
		return "", map[string]any{"driven": false, "why": skipWhy}, nil
	}
	return bin, nil, nil
}

func meaningTrialPageChromeWith(t testing.TB, rawEnv string, find func(string) (string, []string)) (chrome string, skipReport map[string]any) {
	t.Helper()
	chrome, skipReport, err := resolveMeaningTrialChrome(rawEnv, find)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if skipReport != nil {
		t.Log("the page was not driven: " + fmt.Sprint(skipReport["why"]))
	}
	return chrome, skipReport
}

func meaningTrialPageChrome(t testing.TB) (chrome string, skipReport map[string]any) {
	t.Helper()
	return meaningTrialPageChromeWith(t, os.Getenv("AII_BROWSER_ENGINES"), browsertest.Find)
}

func meaningTrialPage(t *testing.T, a *App, card, cue, expect string) map[string]any {
	t.Helper()
	chrome, skipReport := meaningTrialPageChrome(t)
	if skipReport != nil {
		return skipReport
	}
	var want struct {
		Source   string  `json:"source"`
		Plugin   string  `json:"plugin"`
		Basis    string  `json:"basis"`
		Floor    float64 `json:"floor"`
		Coverage []struct {
			Store    string `json:"store"`
			Rows     int64  `json:"rows"`
			Embedded int64  `json:"embedded"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal([]byte(card), &want); err != nil || want.Source != "plugin" || want.Basis == "" {
		t.Fatalf("the App's own account of the meaning layer is not a plugin's with a basis (%v): %s", err, card)
	}
	out := map[string]any{"driven": true, "browser": filepath.Base(chrome), "origin_scheme": strings.SplitN(a.dashboard.Origin(), ":", 2)[0]}
	page := openInChrome(t, chrome, a.dashboard.Origin(), "/#/identity/beliefs")

	state, err := page.evalRetry(awaitJS(`
    if (document.querySelector('iframe.section-frame[title="About"]')) return 'in';
    const f = document.querySelector('#dashboard-signin form');
    if (f && !f.hidden) return 'asked';
    last = 'neither the section nor the sign-in form is on the page';
    return null;
  `, 30000), true, 40*time.Second, 5)
	if err != nil || strings.HasPrefix(state, "TIMEOUT") {
		t.Fatalf("the Memory view never showed its card or a sign-in: %v %s", err, state)
	}
	out["sign_in_asked"] = state == "asked"
	if state == "asked" {
		token, _ := json.Marshal(a.dashboardToken())
		if _, err := page.eval(`(function(){
      const f = document.querySelector('#dashboard-signin form');
      f.querySelector('input').value = `+string(token)+`;
      f.requestSubmit();
      return 'sent';
    })()`, false, 10*time.Second); err != nil {
			t.Fatalf("the page's sign-in form could not be filled and sent: %v", err)
		}
	}

	const about = "/built-in-sections/about/"
	raw, err := page.evalInFrame(about, awaitJS(`
    const c = document.querySelector('#mem-meaning');
    if (!c) {
      last = 'no meaning card';
      return null;
    }
    const sel = document.querySelector('#mem-source');
    const items = Array.from(c.querySelectorAll('.item')).map(e => e.textContent);
    last = items.join(' | ');
    if (!sel || !items.some(x => x.startsWith('Source: '))) return null;
    return JSON.stringify({choice: sel.value, label: sel.options[sel.selectedIndex].textContent, items: items});
  `, 30000), 40*time.Second)
	if err != nil || strings.HasPrefix(raw, "TIMEOUT") {
		t.Fatalf("the meaning card never named a source: %v %s", err, raw)
	}
	var shown struct {
		Choice string   `json:"choice"`
		Label  string   `json:"label"`
		Items  []string `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &shown); err != nil {
		t.Fatalf("the card as read: %v: %s", err, raw)
	}
	out["card"] = shown.Items
	out["choice"] = shown.Label
	has := func(sentence string) bool {
		for _, item := range shown.Items {
			if item == sentence {
				return true
			}
		}
		return false
	}
	if shown.Choice != meaningChoicePlugin+want.Plugin {
		t.Fatalf("the card's choice is %q (%s), want the plugin %s", shown.Choice, shown.Label, want.Plugin)
	}
	source := fmt.Sprintf("Source: the plugin %s, on this machine basis %s · floor %.3f", want.Plugin, want.Basis, want.Floor)
	if !has(source) {
		t.Fatalf("the card does not say %q; it says: %s", source, strings.Join(shown.Items, " | "))
	}
	var rows, embedded int64
	for _, c := range want.Coverage {
		rows, embedded = rows+c.Rows, embedded+c.Embedded
		if line := fmt.Sprintf("%s %d of %d hold a vector", c.Store, c.Embedded, c.Rows); !has(line) {
			t.Fatalf("the card does not say %q; it says: %s", line, strings.Join(shown.Items, " | "))
		}
	}
	if rows == 0 {
		t.Fatal("the App counts no row in scope: the card's coverage was compared with nothing")
	}
	if rows == embedded {
		if err := checkMeaningTrialFullCoverageCard(shown.Items); err != nil {
			t.Fatal(err)
		}
	}

	q, _ := json.Marshal(cue)
	if _, err := page.evalInFrame(about, `(function(){
      const box = document.querySelector('#mem-search');
      box.focus();
      box.value = `+string(q)+`;
      box.dispatchEvent(new Event('input', {bubbles: true}));
      document.querySelector('#mem-search').dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}));
      return 'asked';
    })()`, 10*time.Second); err != nil {
		t.Fatalf("the view's box could not be typed into: %v", err)
	}
	text, err := page.evalInFrame(about, awaitJS(`
    const r = document.querySelector('#mem-recall');
    if (!r) { last = 'no recall on the page'; return null; }
    return r.textContent;
  `, 60000), 70*time.Second)
	if err != nil || strings.HasPrefix(text, "TIMEOUT") {
		t.Fatalf("the page never showed a recall for the cue: %v %s", err, text)
	}
	out["recall"] = text
	footer := fmt.Sprintf("Meaning layer: consulted (basis %s, floor %.3f); a hit marked meaning or both carries its similarity", want.Basis, want.Floor)
	if !strings.Contains(text, footer) {
		t.Fatalf("the recall on the page does not end with %q:\n%s", footer, text)
	}
	marked := regexp.MustCompile(regexp.QuoteMeta(expect) + `, [^|\]]*\| rank \d+, (meaning, similarity \d\.\d{3}|both \([a-z_ +]*meaning \d\.\d{3}\)), score \d\.\d{5}`)
	hit := marked.FindString(text)
	if hit == "" {
		t.Fatalf("the recall on the page does not show memory %s as found by meaning with its similarity:\n%s", expect, text)
	}
	out["hit"] = hit
	return out
}

const fullCoverageCardSentence = "Every row in scope holds a vector. A row whose text has changed since the last pass is read by its words until the next pass makes its vector again."

func checkMeaningTrialFullCoverageCard(items []string) error {
	for _, item := range items {
		if item == fullCoverageCardSentence {
			return nil
		}
	}
	return fmt.Errorf("every row holds a vector and the card does not say %q; it says: %s", fullCoverageCardSentence, strings.Join(items, " | "))
}

func TestMeaningTrialFullCoverageCardSentence(t *testing.T) {
	valid := []string{
		"Source: the plugin id.aiii.meaning, on this machine basis id.aiii.meaning/test/f1 · floor 0.300",
		"experiences 300 of 300 hold a vector",
		fullCoverageCardSentence,
	}
	if err := checkMeaningTrialFullCoverageCard(valid); err != nil {
		t.Fatalf("whole full-coverage sentence rejected: %v", err)
	}
	for _, tc := range []struct {
		name  string
		items []string
	}{
		{
			name:  "old_sentence_without_freshness_caveat",
			items: []string{"Every row in scope holds a vector."},
		},
		{
			name:  "caveat_only_without_coverage_statement",
			items: []string{"A row whose text has changed since the last pass is read by its words until the next pass makes its vector again."},
		},
		{
			name: "split_across_two_items",
			items: []string{
				"Every row in scope holds a vector.",
				"A row whose text has changed since the last pass is read by its words until the next pass makes its vector again.",
			},
		},
		{
			name:  "absent",
			items: []string{"experiences 300 of 300 hold a vector"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkMeaningTrialFullCoverageCard(tc.items); err == nil {
				t.Fatalf("%s unexpectedly accepted", tc.name)
			}
		})
	}
}
