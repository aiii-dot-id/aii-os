package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

func extractLimitsStrings(t *testing.T) map[string]string {
	t.Helper()
	raw, err := staticFS.ReadFile("static/strings/settings-technical-forms.js")
	if err != nil {
		t.Fatalf("read settings-technical-forms.js: %v", err)
	}
	src := string(raw)
	start := strings.Index(src, "limits: Object.freeze({")
	if start < 0 {
		t.Fatal("settings-technical-forms.js missing limits block")
	}
	rest := src[start:]
	end := strings.Index(rest, "\n  }),")
	if end < 0 {
		t.Fatal("settings-technical-forms.js missing end of limits block")
	}
	block := rest[:end]
	pat := regexp.MustCompile(`(?m)^\s*([A-Za-z0-9_]+):\s*"((?:[^"\\]|\\.)*)"\s*,?\s*$`)
	got := make(map[string]string)
	for _, m := range pat.FindAllStringSubmatch(block, -1) {
		got[m[1]] = m[2]
	}
	return got
}

func checkAlarmWallHint(alarmHint string) []string {
	var errs []string
	low := strings.ToLower(alarmHint)
	if !strings.Contains(alarmHint, "{name}") || !strings.Contains(low, "free") {
		errs = append(errs, "alarmWallHint omits waiting for {name} to be free")
	}
	hasStream := strings.Contains(low, "stream")
	hasStop := strings.Contains(low, "stops") || strings.Contains(low, "cut")
	if !hasStream || !hasStop {
		errs = append(errs, "alarmWallHint omits stream cutoff at the limit")
	}
	hasCondition := strings.Contains(low, "if retries remain") || strings.Contains(low, "if another attempt remains")
	if !hasCondition {
		errs = append(errs, "alarmWallHint lacks a conditional retry guard")
	}
	if !strings.Contains(low, "new turn") || !strings.Contains(low, "earlier delivery outcomes") {
		errs = append(errs, "alarmWallHint omits that a new turn starts with earlier delivery outcomes")
	}
	if strings.Contains(low, "retries from the beginning") || strings.Contains(low, "always retries") {
		errs = append(errs, "alarmWallHint promises an unconditional restart")
	}
	return errs
}

func TestTurnLimitsSayTheirEffect(t *testing.T) {
	t.Run("rejects_omitted_stream_cut", func(t *testing.T) {
		bad := "Waits until {name} is free. If retries remain, a new turn starts with earlier delivery outcomes available."
		if errs := checkAlarmWallHint(bad); len(errs) == 0 || !strings.Contains(strings.Join(errs, "; "), "omits stream cutoff") {
			t.Fatalf("expected stream-cutoff rejection, got %v", errs)
		}
	})
	t.Run("rejects_unconditional_retry_promise", func(t *testing.T) {
		for _, bad := range []string{
			"Waits until {name} is free. At the limit, streaming stops. A new turn starts with earlier delivery outcomes available.",
			"Waits until {name} is free. At the limit, streaming stops. The alarm retries from the beginning.",
		} {
			if errs := checkAlarmWallHint(bad); len(errs) == 0 {
				t.Fatalf("expected unconditional-retry rejection for %q", bad)
			}
		}
	})

	limitsJS, err := staticFS.ReadFile("static/views/settings/technical/limits.js")
	if err != nil {
		t.Fatalf("read limits.js: %v", err)
	}
	js := string(limitsJS)
	for _, want := range []string{
		"import { LIMIT_GROUPS } from './setting-names.js';",
		"L[word + 'Hint']",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("limits.js missing wiring %q", want)
		}
	}
	settingNamesJS, err := staticFS.ReadFile("static/views/settings/technical/setting-names.js")
	if err != nil {
		t.Fatalf("read setting-names.js: %v", err)
	}
	sn := string(settingNamesJS)
	for _, want := range []string{
		"['agency.alarm_wall_seconds', 'alarmWall']",
		"['agency.harvest_wall_seconds', 'harvestWall']",
	} {
		if !strings.Contains(sn, want) {
			t.Fatalf("setting-names.js missing wiring %q", want)
		}
	}

	words := extractLimitsStrings(t)

	alarmHint, ok := words["alarmWallHint"]
	if !ok {
		t.Fatal("settings-technical-forms.js limits missing alarmWallHint")
	}
	for _, e := range checkAlarmWallHint(alarmHint) {
		t.Errorf("%s: %q", e, alarmHint)
	}

	harvestHint, ok := words["harvestWallHint"]
	if !ok {
		t.Fatal("settings-technical-forms.js limits missing harvestWallHint")
	}
	harvestLow := strings.ToLower(harvestHint)
	if !strings.Contains(harvestLow, "stream") || (!strings.Contains(harvestLow, "cut") && !strings.Contains(harvestLow, "stops")) {
		t.Errorf("harvestWallHint omits stream cutoff at the limit: %q", harvestHint)
	}
	if !strings.Contains(harvestLow, "next turn") {
		t.Errorf("harvestWallHint omits that the helper's delivery stays for the next turn: %q", harvestHint)
	}
}
