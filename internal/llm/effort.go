package llm

import (
	"fmt"
	"slices"
)

type Dialect string

const (
	DialectOpenAI Dialect = "openai"

	DialectResponses Dialect = "responses"

	DialectAnthropic Dialect = "anthropic"

	DialectGemini Dialect = "gemini"
)

var effortField = map[Dialect]string{
	DialectOpenAI:    "reasoning_effort",
	DialectResponses: "reasoning.effort",
	DialectAnthropic: "output_config.effort",
	DialectGemini:    "generationConfig.thinkingConfig.thinkingLevel",
}

func DialectFor(provider string) Dialect {
	switch provider {
	case "chatgpt", "responses":
		return DialectResponses
	case "anthropic":
		return DialectAnthropic
	case "gemini":
		return DialectGemini
	default:
		return DialectOpenAI
	}
}

type WirePlan struct {
	Requested string

	Wire string

	Field string

	Sent bool

	Note string
}

func (p WirePlan) Summary() string {
	switch {
	case p.Requested == "" && p.Sent:
		return fmt.Sprintf("%s → %s (profile default)", p.Wire, p.Field)
	case p.Requested == "" && p.Note != "":
		return p.Note
	case p.Requested == "":
		return "provider default (none set)"
	case p.Sent:
		return fmt.Sprintf("%s → %s", p.Requested, p.Field)
	default:
		return fmt.Sprintf("%s — NOT SENT: %s", p.Requested, p.Note)
	}
}

func (cfg *ClientConfig) EffortPlan() WirePlan {
	dialect := DialectFor(cfg.Provider)
	plan := PlanEffort(dialect, cfg.ReasoningEffort, cfg.EffortLevels)

	if dialect == DialectGemini && cfg.ThinkingMode == "off" && plan.Note == "" {
		plan.Wire, plan.Sent = "", false
		plan.Note = "thinking is off; no effort level is sent"
	}

	profile := cfg.ClaudeCode
	if cfg.ReasoningEffort == "" && dialect == DialectAnthropic && cfg.Credential != nil &&
		profile != nil && profile.Enabled && profile.OutputConfig != nil &&
		slices.Contains(cfg.EffortLevels, profile.OutputConfig.Effort) {
		plan.Wire, plan.Sent = profile.OutputConfig.Effort, true
	}
	return plan
}

func PlanEffort(d Dialect, requested string, levels []string) WirePlan {
	field, known := effortField[d]
	if !known {
		field = "reasoning_effort"
	}
	p := WirePlan{Requested: requested, Field: field}
	if requested == "" {
		return p
	}

	if levels == nil {
		p.Wire, p.Sent = requested, true
		return p
	}
	if len(levels) == 0 {
		p.Note = "this model has no effort parameter"
		return p
	}
	for _, l := range levels {
		if l == requested {
			p.Wire, p.Sent = requested, true
			return p
		}
	}
	p.Note = fmt.Sprintf("this provider accepts %s", joinOr(levels))
	return p
}

func joinOr(levels []string) string {
	switch len(levels) {
	case 0:
		return "no effort values"
	case 1:
		return levels[0]
	}
	out := ""
	for i, l := range levels[:len(levels)-1] {
		if i > 0 {
			out += ", "
		}
		out += l
	}
	return out + " or " + levels[len(levels)-1]
}

var summaryField = map[Dialect]string{
	DialectResponses: "reasoning.summary",
	DialectAnthropic: "thinking.display",
	DialectGemini:    "generationConfig.thinkingConfig.includeThoughts",
}

var summaryVocabulary = map[Dialect][]string{
	DialectResponses: {"auto", "concise", "detailed"},
	DialectAnthropic: {"summarized"},

	DialectGemini: {"summarized"},
}

var summaryAliases = map[Dialect]map[string]string{
	DialectResponses: {"summarized": "auto"},
	DialectAnthropic: {"auto": "summarized", "concise": "summarized", "detailed": "summarized"},
	DialectGemini:    {"auto": "summarized", "concise": "summarized", "detailed": "summarized"},
}

var summaryDefault = map[Dialect]string{
	DialectResponses: "auto",
	DialectAnthropic: "summarized",
	DialectGemini:    "summarized",
}

const SummaryOmitted = "omitted"

func PlanReasoningSummary(d Dialect, requested string) WirePlan {
	field := summaryField[d]
	p := WirePlan{Requested: requested, Field: field}
	if requested == SummaryOmitted {
		return p
	}
	if field == "" {
		if requested != "" {
			p.Note = "this dialect has no readable-reasoning parameter"
		}
		return p
	}
	want := requested
	if want == "" {
		want = summaryDefault[d]
	}
	if alias, ok := summaryAliases[d][want]; ok {
		want = alias
	}
	for _, v := range summaryVocabulary[d] {
		if v == want {
			p.Wire, p.Sent = want, true
			return p
		}
	}
	p.Note = fmt.Sprintf("this dialect accepts %s", joinOr(summaryVocabulary[d]))
	return p
}

func (c *Client) summaryPlan() WirePlan {
	return PlanReasoningSummary(c.dialect, c.thinkingDisplay)
}

func ReasoningSummaryField(d Dialect) string    { return summaryField[d] }
func ReasoningSummaryLevels(d Dialect) []string { return summaryVocabulary[d] }

func ReasoningSummaryDefault(d Dialect) string { return summaryDefault[d] }
