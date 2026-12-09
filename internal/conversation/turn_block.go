package conversation

import (
	"context"
	"fmt"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

func scrubTurnMarkers(s string) string {
	s = strings.ReplaceAll(s, TurnClose, forgedTurnMarker)
	return strings.ReplaceAll(s, TurnOpen, forgedTurnMarker)
}

func TurnBlock(facts string, omitted, abridged int, tight, thinking bool) string {
	var parts []string
	if f := strings.TrimSpace(scrubTurnMarkers(facts)); f != "" {
		parts = append(parts, f)
	}
	if n := historyNote(omitted, abridged, thinking); n != "" {
		parts = append(parts, n)
	}
	if tight {
		parts = append(parts, strings.TrimSpace(contextTightNote))
	}
	if len(parts) == 0 {
		return ""
	}
	return wrapBlock(strings.Join(parts, "\n\n"))
}

func wrapBlock(body string) string {
	return "\n\n" + TurnOpen + "\n" + body + "\n" + TurnClose
}

func TurnBlockFrame(omitted int, thinking bool) string {
	if n := historyNote(omitted, 0, thinking); n != "" {
		return wrapBlock("\n\n" + n)
	}
	return wrapBlock("")
}

func renderCurrent(messages []llm.Message, st *fitState) bool {
	if st.current <= 0 || st.current >= len(messages) {
		return false
	}
	m := &messages[st.current]
	if !st.based {
		st.base, st.based = m.Content, true
	}
	want := st.base + TurnBlock(st.facts, st.omitted, st.abridged, st.tight, st.thinking)
	if m.Content == want {
		return false
	}
	m.Content = want
	return true
}

func declare(format string, args ...any) string {
	return "[" + fmt.Sprintf(format, args...) + "]"
}

func withLimits(limits, facts string) string {
	switch {
	case limits == "":
		return facts
	case strings.TrimSpace(facts) == "":
		return limits
	}
	return limits + "\n\n" + facts
}

func offerFacts(ctx context.Context, wall func([]llm.ToolDefinition) string, offered, callable []llm.ToolDefinition, plain string) (string, error) {
	limits, err := LimitsNote(ctx, offered)
	if err != nil {
		return "", err
	}
	fact := ""
	if wall != nil {
		fact = wall(callable)
	}
	return withLimits(limits, withLimits(fact, plain)), nil
}
