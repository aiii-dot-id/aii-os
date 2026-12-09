package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/identity"
)

func readBack(t *testing.T, st *dashboard.ConfigState, key string) any {
	t.Helper()
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for _, part := range strings.Split(key, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}

var cognitionDefaults = map[string]int{
	"agency.rhythm_seconds":                   600,
	"cognition.consolidate_spacing_seconds":   1800,
	"cognition.consolidate_batch":             30,
	"cognition.consolidate_max_ops":           32,
	"cognition.facility_max_output_tokens":    8192,
	"agency.outcome_window":                   512,
	"agency.tool_outcome_min":                 3,
	"agency.tool_outcome_window":              48,
	"prompt.work_card_beliefs":                3,
	"cognition.self_model_every_minutes":      250,
	"cognition.identity_review_every_minutes": 500,
	"cognition.self_model_evidence_rows":      8,
	"cognition.self_model_spoken_rows":        8,
	"prompt.self_model_max_tokens":            2000,
	"prompt.ring2_evidence_max_chars":         240,
	"prompt.charter_max_tokens":               2000,
	"prompt.ring3_max_chars":                  8000,
	"prompt.surfacing_max_chars":              2400,
	"prompt.dream_conversation_max_chars":     12000,
	"prompt.tensions_max_chars":               4000,
	"prompt.brief_max_chars":                  1200,
	"prompt.operator_beliefs_max_chars":       2400,
	"prompt.alarm_firings":                    20,
	"prompt.excerpt_chars":                    240,
	"prompt.ring3_recent_experiences":         5,
	"agency.turn_token_budget":                600000,
	"agency.turn_seconds_local":               2700,
	"agency.tool_schema_refusals":             3,
	"agency.turn_checkpoint_calls":            32,
	"agency.turn_checkpoint_grace_rounds":     4,
	"agency.turn_checkpoint_slack":            2,
	"agency.max_turn_continuations":           8,
	"agency.continuation_wall_seconds":        2700,
	"agency.alarm_wall_seconds":               900,
	"agency.harvest_wall_seconds":             900,

	"agency.work_line_max_chars": 1000,
	"prompt.standing_max_chars":  identity.DefaultStandingMaxChars,
	"prompt.playbook_max_bytes":  2000,
	"record.tool_result_runes":   4000,
	"plugins.context_providers":  2,
	"plugins.context_timeout_ms": 250,

	"plugins.runtime.stop_ms":            5000,
	"plugins.runtime.hand_over_ms":       30000,
	"plugins.runtime.session_control_ms": 5000,
	"plugins.runtime.restart_attempts":   5,

	"plugins.runtime.disk_floor_percent": 15,
	"plugins.runtime.disk_floor_cap_mb":  2048,
}

func TestEachCognitionSettingRoundTripsFromTheFileThroughTheDoorAndIsRefusedOutsideItsBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	if seeded := defaultConfig().Agency.RhythmSeconds; seeded != 600 {
		t.Fatalf("rig: the seeded cadence is %d", seeded)
	}
	for _, cadence := range []int{60, 600} {
		fresh := defaultConfig()
		fresh.SourcePath = path
		fresh.Agency.RhythmSeconds = cadence
		state := New(fresh).configState()
		seen := map[string]bool{}
		for _, s := range state.Cognition.Settings {
			if s.Card != "" {
				continue
			}
			seen[s.Key] = true
			want, ok := cognitionDefaults[s.Key]
			if !ok {
				t.Errorf("the card offers %s, which this test does not know", s.Key)
				continue
			}
			if s.Default != want {
				t.Errorf("at a %d-second cadence %s defaults to %d; contract states %d", cadence, s.Key, s.Default, want)
			}
			if s.Min > want || s.Max < want {
				t.Errorf("%s: its default %d is outside its own bounds %d–%d", s.Key, want, s.Min, s.Max)
			}
			if key := s.Key; key != "agency.rhythm_seconds" && cognitionValue(*fresh, key) != want {
				t.Errorf("at a %d-second cadence %s in force is %d with nothing set; want its default, %d", cadence, key, cognitionValue(*fresh, key), want)
			}
		}
		for key := range cognitionDefaults {
			if !seen[key] {
				t.Errorf("%s is not on the Cognition card", key)
			}
		}
		if state.Cognition.MorningBriefDefault != "07:00" {
			t.Errorf("the brief's hour defaults to %q; the code carried 07:00", state.Cognition.MorningBriefDefault)
		}
		if got := rhythmSpacing(*fresh); got != 30*time.Minute {
			t.Errorf("at a %d-second cadence consolidation's spacing in force is %s; the code carried thirty minutes, and a faster cadence buys no more passes", cadence, got)
		}
		selfModel := reflectionPulses(cognitionValue(*fresh, "cognition.self_model_every_minutes"), pulseSeconds(*fresh))
		review := reflectionPulses(cognitionValue(*fresh, "cognition.identity_review_every_minutes"), pulseSeconds(*fresh))
		if selfModel != 50 || review != 100 {
			t.Errorf("at a %d-second cadence the portrait and the review come every %d and %d pulses; contract ruled 50 and 100", cadence, selfModel, review)
		}
	}

	written := map[string]int{}
	file := map[string]any{"prompt": map[string]any{"recent_turns": 20}, "cognition": map[string]any{"morning_brief_at": "06:45"}}
	for key, def := range cognitionDefaults {
		v := def + 1
		if key == "cognition.consolidate_spacing_seconds" {
			v = 2400
		}
		written[key] = v
		setDotted(file, key, v)
	}
	raw, _ := json.Marshal(file)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadConfig(path)
	if err != nil {
		t.Fatalf("a file with every rhythm setting inside its bounds: %v", err)
	}
	a := New(cfg)
	st := a.configState()
	for key, want := range written {
		if got := readBack(t, st, key); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s written %d in config.json reads back %v", key, want, got)
		}
	}
	if got := readBack(t, st, briefAtKey); got != "06:45" {
		t.Errorf("the brief's hour written 06:45 reads back %v", got)
	}

	change := map[string]any{briefAtKey: "off"}
	for key, def := range cognitionDefaults {
		change[key] = float64(def + 2)
	}
	change["cognition.consolidate_spacing_seconds"] = float64(3000)
	st, err = a.applyConfigChange(change)
	if err != nil {
		t.Fatalf("a change of every rhythm setting inside its bounds was refused: %v", err)
	}
	if len(st.RestartRequired) != 0 {
		t.Errorf("the rhythm's settings apply at the next pass; the door asked for a restart of %v", st.RestartRequired)
	}
	onDisk, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, sent := range change {
		if got := readBack(t, st, key); fmt.Sprint(got) != fmt.Sprint(sent) {
			t.Errorf("%s sent %v reads back %v", key, sent, got)
		}
		if key == briefAtKey {
			if onDisk.Cognition.MorningBriefAt != "off" {
				t.Errorf("the brief's hour was not written to the file: %q", onDisk.Cognition.MorningBriefAt)
			}
			continue
		}
		s, _ := cognitionSettingFor(key)
		if got := s.get(onDisk); fmt.Sprint(got) != fmt.Sprint(sent) {
			t.Errorf("%s sent %v is %s in the file", key, sent, got)
		}
	}

	before := a.configSnapshot()
	for _, s := range cognitionSettings {
		bads := []int{s.min - 1, s.max + 1}
		if s.floor != "" {
			bads = append(bads, max(1, s.def(before).N/100))
		}
		for _, bad := range bads {
			if bad == 0 && s.zero {
				continue
			}
			_, err := a.applyConfigChange(map[string]any{s.key: float64(bad)})
			bounds := fmt.Sprintf("between %d and %d", s.min, s.max)
			var refusal *CognitionRefusal
			if !errors.As(err, &refusal) || refusal.Key != s.key || !strings.Contains(refusal.Requirement, bounds) {
				t.Errorf("%s = %d: the door must refuse it, typed, naming the key and its bounds (%s): %v", s.key, bad, bounds, err)
				continue
			}
			if bad < s.min && !strings.Contains(refusal.Requirement, s.floor) {
				t.Errorf("%s = %d: the refusal does not say why %d is the floor (%q): %v", s.key, bad, s.min, s.floor, err)
			}
		}
	}
	var refusal *CognitionRefusal
	for _, bad := range []any{"7 am", "25:00", 7} {
		if _, err := a.applyConfigChange(map[string]any{briefAtKey: bad}); !errors.As(err, &refusal) || refusal.Key != briefAtKey || !strings.Contains(refusal.Requirement, "HH:MM") {
			t.Errorf("the brief's hour %v must be refused by its type, the requirement naming its form: %v", bad, err)
		}
	}
	if _, err := a.applyConfigChange(map[string]any{"cognition.consolidate_spacing_seconds": float64(before.Agency.RhythmSeconds)}); !errors.As(err, &refusal) ||
		refusal.Key != spacingSetting.key || !strings.Contains(refusal.Requirement, "agency.rhythm_seconds") || !strings.Contains(refusal.Requirement, "DREAM") {
		t.Errorf("a spacing no longer than the cadence must be refused, typed, naming both and why: %v", err)
	}
	after := a.configSnapshot()
	for _, s := range cognitionSettings {
		if s.get(&after) != s.get(&before) {
			t.Errorf("%s moved from %s to %s across refused changes", s.key, s.get(&before), s.get(&after))
		}
	}
	if after.Cognition.MorningBriefAt != before.Cognition.MorningBriefAt {
		t.Errorf("the brief's hour moved across refused changes: %q", after.Cognition.MorningBriefAt)
	}

	st, err = a.applyConfigChange(map[string]any{"cognition.consolidate_spacing_seconds": nil, "agency.rhythm_seconds": float64(1800)})
	if err != nil {
		t.Fatal(err)
	}
	if got := readBack(t, st, "cognition.consolidate_spacing_seconds"); got != nil {
		t.Errorf("a cleared spacing reads back %v; absent is the default", got)
	}
	for _, s := range st.Cognition.Settings {
		if s.Key == "cognition.consolidate_spacing_seconds" && s.Default != 5400 {
			t.Errorf("with the cadence at 1800 the spacing's default is %d; it follows the cadence, three ticks (5400)", s.Default)
		}
	}
}

func TestASaveThatSetsNoRhythmKeyWritesNoCognitionBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"prompt":{"recent_turns":20}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	saved := func(change map[string]any) map[string]json.RawMessage {
		t.Helper()
		if _, err := a.applyConfigChange(change); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file map[string]json.RawMessage
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
		return file
	}
	if block, written := saved(map[string]any{"prompt.ring3_max_chars": float64(9000)})["cognition"]; written {
		t.Fatalf("a save of another setting wrote a cognition block an older binary refuses: %s", block)
	}
	if block := saved(map[string]any{"cognition.consolidate_batch": float64(20)})["cognition"]; string(block) == "" || !strings.Contains(string(block), `"consolidate_batch": 20`) {
		t.Fatalf("a rhythm key that is set is written under cognition: %q", block)
	}
}

func TestTheRhythmsSettingsApplyAtOnceOnALiveIdentity(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Rhythm")
	a := New(safebootConfig(t, dir, "Rhythm", keyPath, ledgerPath, dbPath))
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("startLive: %v", err)
	}
	t.Cleanup(func() { stopApp(t, a) })
	set := a.cognition.rhythm.Load()
	if set == nil {
		t.Fatal("the live boot did not publish the rhythm's facilities")
	}
	if got := set.rhythm.Spacing(); got != 30*time.Minute {
		t.Fatalf("rig: the boot's spacing is %s", got)
	}
	alarm := func(clock, id string) (deadline, repeat int64, ok bool) {
		t.Helper()
		rows, err := a.store.DueAlarms(clock, math.MaxInt64, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.AlarmID == id {
				if r.RepeatEvery != nil {
					repeat = *r.RepeatEvery
				}
				return r.Deadline, repeat, true
			}
		}
		return 0, 0, false
	}
	if _, every, ok := alarm("life", cognitive.ReflectSelfModelAlarm); !ok || every != cognitive.SelfModelCadence {
		t.Fatalf("rig: the portrait's alarm repeats every %d pulses (armed %v)", every, ok)
	}

	if _, err := a.applyConfigChange(map[string]any{
		"cognition.consolidate_spacing_seconds": float64(2400),
		"prompt.self_model_max_tokens":          float64(1500),
		"prompt.ring2_evidence_max_chars":       float64(120),
		"prompt.charter_max_tokens":             float64(900),
		"cognition.self_model_every_minutes":    float64(100),
		briefAtKey:                              "off",
	}); err != nil {
		t.Fatal(err)
	}
	if got := set.rhythm.Spacing(); got != 40*time.Minute {
		t.Errorf("the spacing in force is %s; the door set 2400 seconds", got)
	}
	if got := a.store.SelfModelMaxTokens(); got != 1500 {
		t.Errorf("the portrait's budget in force is %d; the door set 1500", got)
	}
	if got := a.store.CharterMaxTokens(); got != 900 {
		t.Errorf("the charter's budget in force is %d; the door set 900", got)
	}
	if identity, err := a.store.PromptIdentity(); err != nil || identity.Ring2EvidenceChars != 120 || identity.CharterMaxTokens != 900 {
		t.Errorf("the next prompt prints %d characters of each Ring 2 source and says a charter budget of %d (%v); the door set 120 and 900", identity.Ring2EvidenceChars, identity.CharterMaxTokens, err)
	}
	if _, every, _ := alarm("life", cognitive.ReflectSelfModelAlarm); every != 20 {
		t.Errorf("the portrait's alarm repeats every %d pulses; 100 lived minutes at a 300-second pulse is 20", every)
	}

	if deadline, _, ok := alarm("wall", "morning_brief"); !ok || time.Until(time.UnixMilli(deadline)) < 50*365*24*time.Hour {
		t.Errorf("the brief was turned off: its alarm's row there %v, due %s; want it there and out of the clock's reach", ok, time.UnixMilli(deadline).UTC().Format("2006-01-02"))
	}
	if res := set.brief.OnAlarm(context.Background(), "morning_brief", "wall", 0, ""); !res.Accepted || res.NextDeadline == nil || time.Until(time.UnixMilli(*res.NextDeadline)) < 50*365*24*time.Hour {
		t.Errorf("with the brief off a firing was: accepted %v, held again %v; want it accepted and its alarm held far ahead", res.Accepted, res.NextDeadline != nil)
	}

	if _, err := a.applyConfigChange(map[string]any{briefAtKey: "08:30"}); err != nil {
		t.Fatal(err)
	}
	deadline, _, ok := alarm("wall", "morning_brief")
	if !ok {
		t.Fatal("the brief was turned back on at 08:30 and no alarm is armed")
	}
	if at := time.UnixMilli(deadline).In(time.UTC); at.Hour() != 8 || at.Minute() != 30 {
		t.Errorf("the brief's alarm is set for %s; the door set 08:30 (UTC, no zone configured)", at.Format("15:04"))
	}
}

func extractJSExportArray(src, constName string) (string, bool) {
	marker := "export const " + constName + " = ["
	start := strings.Index(src, marker)
	if start < 0 {
		return "", false
	}
	pos := start + len(marker) - 1
	depth := 0
	var quote byte
	for i := pos; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(src) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return src[pos : i+1], true
			}
		}
	}
	return "", false
}

func checkTechnicalSettingPlaces(reflectionJS, limitsJS, settingNamesJS, wordsJS string, settings []cognitionSetting) []string {
	var errs []string
	var rendered strings.Builder

	reflMapMatch := regexp.MustCompile(`REFLECTION_GROUPS\.slice\(1\)\.map\(\(\[[^,\]]+,\s*([a-zA-Z_$][a-zA-Z0-9_$]*)\]\)\s*=>\s*groupHTML\([^,]+,\s*fields\(([a-zA-Z_$][a-zA-Z0-9_$]*)\)\)\)`).FindStringSubmatch(reflectionJS)
	reflImported := strings.Contains(reflectionJS, "import { REFLECTION_GROUPS } from './setting-names.js';")
	reflRendered := strings.Contains(reflectionJS, "settingHTML(") &&
		strings.Contains(reflectionJS, "fields(REFLECTION_GROUPS[0][1])") &&
		reflMapMatch != nil && reflMapMatch[1] == reflMapMatch[2]
	if !reflImported || !reflRendered {
		errs = append(errs, "reflection.js does not import and render REFLECTION_GROUPS from ./setting-names.js")
	} else if body, ok := extractJSExportArray(settingNamesJS, "REFLECTION_GROUPS"); !ok {
		errs = append(errs, "setting-names.js does not export REFLECTION_GROUPS")
	} else {
		rendered.WriteString(body)
		rendered.WriteByte('\n')
	}

	limMapMatch := regexp.MustCompile(`LIMIT_GROUPS\.map\(\(\[[^,\]]+,\s*([a-zA-Z_$][a-zA-Z0-9_$]*)\],\s*([a-zA-Z_$][a-zA-Z0-9_$]*)\)\s*=>\s*([a-zA-Z_$][a-zA-Z0-9_$]*)\s*===\s*2\s*\?\s*kept\s*:\s*groupHTML\([^,]+,\s*fields\(([a-zA-Z_$][a-zA-Z0-9_$]*)\)`).FindStringSubmatch(limitsJS)
	limImported := strings.Contains(limitsJS, "import { LIMIT_GROUPS } from './setting-names.js';")
	limRendered := strings.Contains(limitsJS, "settingHTML(") &&
		strings.Contains(limitsJS, "fields(LIMIT_GROUPS[2][1])") &&
		limMapMatch != nil && limMapMatch[1] == limMapMatch[4] && limMapMatch[2] == limMapMatch[3]
	if !limImported || !limRendered {
		errs = append(errs, "limits.js does not import and render LIMIT_GROUPS from ./setting-names.js")
	} else if body, ok := extractJSExportArray(settingNamesJS, "LIMIT_GROUPS"); !ok {
		errs = append(errs, "setting-names.js does not export LIMIT_GROUPS")
	} else {
		rendered.WriteString(body)
		rendered.WriteByte('\n')
	}

	groups := rendered.String()
	for _, set := range settings {
		if set.key == "prompt.max_tokens" {
			if !strings.Contains(limitsJS, "'"+set.key+"'") {
				errs = append(errs, set.key+" is not on the limits panel")
			}
			continue
		}
		m := regexp.MustCompile(`\['` + regexp.QuoteMeta(set.key) + `', '([a-zA-Z]+)'\]`).FindStringSubmatch(groups)
		if m == nil {
			errs = append(errs, set.key+" has no place on Technical")
			continue
		}
		if !strings.Contains(wordsJS, m[1]+": \"") {
			errs = append(errs, fmt.Sprintf("%s names words %q that do not exist", set.key, m[1]))
		}
	}
	return errs
}

func TestEverySettingHasAPlaceOnTechnical(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("..", "dashboard", "static", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	reflectionJS := read("views/settings/technical/reflection.js")
	limitsJS := read("views/settings/technical/limits.js")
	settingNamesJS := read("views/settings/technical/setting-names.js")
	wordsJS := read("strings/settings-technical-forms.js")

	for _, msg := range checkTechnicalSettingPlaces(reflectionJS, limitsJS, settingNamesJS, wordsJS, cognitionSettings) {
		t.Error(msg)
	}

	t.Run("control_removed_setting_or_unrendered_group_fails", func(t *testing.T) {
		withoutRefl := strings.Replace(settingNamesJS, "['agency.rhythm_seconds', 'cadence']", "", 1)
		if withoutRefl == settingNamesJS {
			t.Fatal("rig: could not remove agency.rhythm_seconds from setting-names.js")
		}
		errs := checkTechnicalSettingPlaces(reflectionJS, limitsJS, withoutRefl, wordsJS, cognitionSettings)
		if !strings.Contains(strings.Join(errs, "\n"), "agency.rhythm_seconds has no place on Technical") {
			t.Fatalf("removing agency.rhythm_seconds did not fail as expected: %v", errs)
		}

		withoutLim := strings.Replace(settingNamesJS, "['agency.turn_token_budget', 'turnTokens']", "", 1)
		if withoutLim == settingNamesJS {
			t.Fatal("rig: could not remove agency.turn_token_budget from setting-names.js")
		}
		errs = checkTechnicalSettingPlaces(reflectionJS, limitsJS, withoutLim, wordsJS, cognitionSettings)
		if !strings.Contains(strings.Join(errs, "\n"), "agency.turn_token_budget has no place on Technical") {
			t.Fatalf("removing agency.turn_token_budget did not fail as expected: %v", errs)
		}

		brokenRefl := strings.Replace(reflectionJS, "import { REFLECTION_GROUPS } from './setting-names.js';", "", 1)
		errs = checkTechnicalSettingPlaces(brokenRefl, limitsJS, settingNamesJS, wordsJS, cognitionSettings)
		if !strings.Contains(strings.Join(errs, "\n"), "reflection.js does not import and render REFLECTION_GROUPS") {
			t.Fatalf("dropping REFLECTION_GROUPS import did not fail as expected: %v", errs)
		}

		omittedReflFields := strings.Replace(reflectionJS, "groupHTML(title, fields(rows))", "groupHTML(title, '')", 1)
		if omittedReflFields == reflectionJS {
			t.Fatal("rig: could not remove fields(rows) from reflection.js map")
		}
		errs = checkTechnicalSettingPlaces(omittedReflFields, limitsJS, settingNamesJS, wordsJS, cognitionSettings)
		if !strings.Contains(strings.Join(errs, "\n"), "reflection.js does not import and render REFLECTION_GROUPS") {
			t.Fatalf("omitting fields(rows) in reflection.js did not fail as expected: %v", errs)
		}

		omittedLimFields := strings.Replace(limitsJS, "groupHTML(title, fields(rows) +", "groupHTML(title, '' +", 1)
		if omittedLimFields == limitsJS {
			t.Fatal("rig: could not remove fields(rows) from limits.js map")
		}
		errs = checkTechnicalSettingPlaces(reflectionJS, omittedLimFields, settingNamesJS, wordsJS, cognitionSettings)
		if !strings.Contains(strings.Join(errs, "\n"), "limits.js does not import and render LIMIT_GROUPS") {
			t.Fatalf("omitting fields(rows) in limits.js did not fail as expected: %v", errs)
		}
	})
}
