//go:build (linux && !android) || (darwin && !ios)

package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/browsertest"
)

func checkNotDrivenSkipReport(rep map[string]any) (string, error) {
	if rep == nil {
		return "", fmt.Errorf("skip report is nil")
	}
	rawDriven, ok := rep["driven"]
	if !ok {
		return "", fmt.Errorf("skip report missing \"driven\" field: %v", rep)
	}
	driven, isBool := rawDriven.(bool)
	if !isBool {
		return "", fmt.Errorf("skip report \"driven\" has type %T (%v), want bool false", rawDriven, rawDriven)
	}
	if driven {
		return "", fmt.Errorf("skip report \"driven\" = true, want false: %v", rep)
	}
	rawWhy, ok := rep["why"]
	if !ok {
		return "", fmt.Errorf("skip report missing \"why\" field: %v", rep)
	}
	why, isStr := rawWhy.(string)
	if !isStr || why == "" {
		return "", fmt.Errorf("skip report \"why\" has type %T (%q), want non-empty string", rawWhy, rawWhy)
	}
	return why, nil
}

func TestResolveMeaningTrialChrome(t *testing.T) {
	t.Run("skip_report_driven_flag_presence_and_type_enforced", func(t *testing.T) {
		if why, err := checkNotDrivenSkipReport(map[string]any{"driven": false, "why": "reason"}); err != nil || why != "reason" {
			t.Fatalf("valid skip report rejected: why=%q err=%v", why, err)
		}
		for _, tc := range []struct {
			name string
			rep  map[string]any
		}{
			{"missing_driven_field", map[string]any{"why": "valid reason"}},
			{"string_false_driven_field", map[string]any{"driven": "false", "why": "valid reason"}},
			{"true_driven_field", map[string]any{"driven": true, "why": "valid reason"}},
			{"missing_why_field", map[string]any{"driven": false}},
		} {
			if _, err := checkNotDrivenSkipReport(tc.rep); err == nil {
				t.Errorf("%s: expected rejection for %v", tc.name, tc.rep)
			}
		}
	})

	t.Run("webkit_only_reports_exclusion_without_searching", func(t *testing.T) {
		called := false
		var chrome string
		var rep map[string]any
		fatalMsg, skipMsg, logs := runAppRecordingTB(t, func(tb testing.TB) {
			chrome, rep = meaningTrialPageChromeWith(tb, browsertest.WebKit, func(string) (string, []string) {
				called = true
				return "/stub/browser", nil
			})
		})
		if called || fatalMsg != "" || skipMsg != "" || chrome != "" {
			t.Fatalf("got called=%v fatal=%q skip=%q chrome=%q rep=%v", called, fatalMsg, skipMsg, chrome, rep)
		}
		why, err := checkNotDrivenSkipReport(rep)
		if err != nil {
			t.Fatal(err)
		}
		wantExclusion := browsertest.Chrome + " is not among AII_BROWSER_ENGINES=" + browsertest.WebKit
		if !strings.Contains(why, wantExclusion) {
			t.Fatalf("report why %q did not report AII_BROWSER_ENGINES exclusion", why)
		}
		if strings.Contains(why, "no Chrome or Chromium on this machine") {
			t.Fatalf("report why %q falsely claims browser missing on machine", why)
		}
		if len(logs) != 1 || !strings.Contains(logs[0], wantExclusion) {
			t.Fatalf("logs=%v missing exclusion reason %q", logs, wantExclusion)
		}
	})

	t.Run("unset_missing_reports_search_locations", func(t *testing.T) {
		var chrome string
		var rep map[string]any
		fatalMsg, skipMsg, logs := runAppRecordingTB(t, func(tb testing.TB) {
			chrome, rep = meaningTrialPageChromeWith(tb, "", func(string) (string, []string) {
				return "", []string{"stub-path-1", "stub-path-2"}
			})
		})
		if fatalMsg != "" || skipMsg != "" || chrome != "" {
			t.Fatalf("got fatal=%q skip=%q chrome=%q rep=%v", fatalMsg, skipMsg, chrome, rep)
		}
		why, err := checkNotDrivenSkipReport(rep)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"looked:", "stub-path-1", "stub-path-2"} {
			if !strings.Contains(why, want) {
				t.Fatalf("report why %q missing %q", why, want)
			}
		}
		if len(logs) != 1 || !strings.Contains(logs[0], "stub-path-1") {
			t.Fatalf("logs=%v missing search locations", logs)
		}
	})

	t.Run("named_chrome_missing_fails_with_resolver_reason", func(t *testing.T) {
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_, _ = meaningTrialPageChromeWith(tb, browsertest.Chrome, func(string) (string, []string) {
				return "", []string{"stub-path-1", "/stub/bundle/app"}
			})
		})
		if skipMsg != "" {
			t.Fatalf("meaningTrialPageChromeWith skipped instead of failing: %q", skipMsg)
		}
		for _, want := range []string{"AII_BROWSER_ENGINES", browsertest.Chrome, "stub-path-1", "/stub/bundle/app"} {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})

	t.Run("unknown_engine_fails_loudly", func(t *testing.T) {
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_, _ = meaningTrialPageChromeWith(tb, "bogus-browser", func(string) (string, []string) {
				return "/stub/browser", nil
			})
		})
		if skipMsg != "" {
			t.Fatalf("unexpected skip: %q", skipMsg)
		}
		for _, want := range []string{"bogus-browser", "unknown browser engine"} {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})
}

func TestMeaningTrialPageChromeFailsWhenNamedChromeMissing(t *testing.T) {
	t.Run("meaning_trial_page_webkit_only_carries_exclusion_reason", func(t *testing.T) {
		t.Setenv("AII_BROWSER_ENGINES", browsertest.WebKit)
		rep := meaningTrialPage(t, nil, "", "", "")
		why, err := checkNotDrivenSkipReport(rep)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(why, browsertest.Chrome+" is not among AII_BROWSER_ENGINES="+browsertest.WebKit) {
			t.Fatalf("meaningTrialPage why=%q missing exclusion reason", why)
		}
		if strings.Contains(why, "no Chrome or Chromium on this machine") {
			t.Fatalf("meaningTrialPage why=%q falsely reports Chrome missing on machine", why)
		}
	})

	t.Run("meaning_trial_page_unset_missing_carries_looked_locations", func(t *testing.T) {
		empty := t.TempDir()
		t.Setenv("PATH", empty)
		t.Setenv("HOME", empty)
		t.Setenv("AII_BROWSER_ENGINES", "")
		existing, looked := browsertest.Find(browsertest.Chrome)
		if existing != "" {
			t.Skipf("system Chrome bundle %q still resolves outside PATH/HOME; injected missing-Chrome path is exercised by TestResolveMeaningTrialChrome", existing)
		}
		if len(looked) == 0 {
			t.Fatal("control: browsertest.Find(Chrome) returned empty looked slice")
		}
		rep := meaningTrialPage(t, nil, "", "", "")
		why, err := checkNotDrivenSkipReport(rep)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range append([]string{"looked:"}, looked...) {
			if !strings.Contains(why, want) {
				t.Fatalf("meaningTrialPage why=%q missing %q", why, want)
			}
		}
	})

	t.Run("meaning_trial_page_named_chrome_missing_fails", func(t *testing.T) {
		empty := t.TempDir()
		t.Setenv("PATH", empty)
		t.Setenv("HOME", empty)
		t.Setenv("AII_BROWSER_ENGINES", browsertest.Chrome)
		existing, looked := browsertest.Find(browsertest.Chrome)
		if existing != "" {
			t.Skipf("system Chrome bundle %q still resolves outside PATH/HOME; injected missing-Chrome path is exercised by TestResolveMeaningTrialChrome", existing)
		}
		if len(looked) == 0 {
			t.Fatal("control: browsertest.Find(Chrome) returned empty looked slice")
		}
		fatalMsg, skipMsg, _ := runAppRecordingTB(t, func(tb testing.TB) {
			_, _ = meaningTrialPageChrome(tb)
		})
		if skipMsg != "" {
			t.Fatalf("unexpected skip: %q", skipMsg)
		}
		for _, want := range append([]string{"AII_BROWSER_ENGINES", browsertest.Chrome, "did not resolve ("}, looked...) {
			if !strings.Contains(fatalMsg, want) {
				t.Fatalf("Fatalf %q missing %q", fatalMsg, want)
			}
		}
	})
}
