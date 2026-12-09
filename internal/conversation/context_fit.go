package conversation

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/tokenestimate"
)

type fitState struct {
	current  int
	omitted  int
	abridged int
	warned   bool

	thinking bool

	chunk int

	baseOmitted int

	folded int

	readOnly func(llm.ToolCall) bool

	fallback bool

	facts string
	base  string
	based bool

	tight bool

	replayOff bool
}

func fitRequest(messages *[]llm.Message, st *fitState, systemBase string,
	tools []llm.ToolDefinition, budget int, transcript Transcript) error {
	changed := (*messages)[0].Content != systemBase
	(*messages)[0].Content = systemBase
	if renderCurrent(*messages, st) {
		changed = true
	}
	if changed {
		resetProviderReasoning(messages)
	}
	if st.replayOff {
		llm.DropReasoning(*messages)
	}

	toolTokens, err := llm.EstimateToolTokens(tools)
	if err != nil {
		return err
	}
	for {
		used, err := llm.AdmitPriced(*messages, toolTokens, budget)
		if err == nil {
			used = warnIfTight(messages, st, used, budget)
			noteIfPressured(messages, st, used, budget)
			return nil
		}
		var limitErr *llm.ContextLimitError
		if !errors.As(err, &limitErr) {
			return err
		}

		if !st.replayOff && llm.DropReasoning(*messages) > 0 {
			st.replayOff = true
			continue
		}
		if st.current > 1 {
			yieldOldestChunk(messages, st)
			continue
		}

		if foldToolResult(*messages, st, transcript, true) || foldToolResult(*messages, st, transcript, false) {
			resetProviderReasoning(messages)
			continue
		}
		return err
	}
}

func yieldOldestChunk(messages *[]llm.Message, st *fitState) {
	end := historyChunkEnd(*messages, st)
	last := end == st.current
	if last {
		end = exchangeEnd(*messages, st)
	}
	if !showsAbridged((*messages)[1:end]) && abridgeRange(messages, st, 1, end) {
		renderCurrent(*messages, st)
		return
	}
	dropHistory(messages, st, end)
	if !last && st.current > 1 {
		abridgeRange(messages, st, 1, historyChunkEnd(*messages, st))
	}
	renderCurrent(*messages, st)
}

func opensExchange(m llm.Message) bool {
	return m.Role == "user" && !m.Qualifies
}

func exchangeEnd(messages []llm.Message, st *fitState) int {
	end := 2
	for end < st.current && !opensExchange(messages[end]) {
		end++
	}
	if end > st.current {
		end = st.current
	}
	return end
}

func historyChunkEnd(messages []llm.Message, st *fitState) int {
	chunk := st.chunk
	if chunk <= 0 {
		chunk = defaultHistoryChunk
	}
	end := 1 + chunk
	if end >= st.current {
		return st.current
	}
	for end < st.current && !opensExchange(messages[end]) {
		end++
	}
	return end
}

func showsAbridged(rows []llm.Message) bool {
	for _, m := range rows {
		if m.Abridged {
			return true
		}
	}
	return false
}

func abridgeRange(messages *[]llm.Message, st *fitState, from, to int) bool {
	changed := false
	for i := from; i < to; i++ {
		row := (*messages)[i]
		if row.Abridged || strings.Contains(row.Content, prompt.SummaryMarker) {
			continue
		}
		shrunk := prompt.SummarizeUnits(row.Content, historyRoute)

		cost := len(TurnBlock(st.facts, st.omitted, st.abridged+1, st.tight, st.thinking)) -
			len(TurnBlock(st.facts, st.omitted, st.abridged, st.tight, st.thinking))
		if len(row.Content)-len(shrunk) > cost {
			(*messages)[i].Content = shrunk
			(*messages)[i].Abridged = true
			st.abridged++
			changed = true
		}
	}
	if changed {
		resetProviderReasoning(messages)
	}
	return changed
}

func dropHistory(messages *[]llm.Message, st *fitState, end int) {
	if end > st.current {
		end = st.current
	}
	for end < st.current && !opensExchange((*messages)[end]) {
		end++
	}
	for _, m := range (*messages)[1:end] {
		if m.Abridged {
			st.abridged--
		}
		if !m.Qualifies {
			st.omitted++
		}
	}
	n := end - 1
	*messages = append((*messages)[:1], (*messages)[end:]...)
	st.current -= n
	resetProviderReasoning(messages)
}

func noteIfPressured(messages *[]llm.Message, st *fitState, used, budget int) {
	if budget <= 0 || len(*messages) == 0 {
		return
	}
	last := &(*messages)[len(*messages)-1]
	if last.Role != "tool" || strings.Contains(last.Content, contextLinePrefix) {
		return
	}
	dropped := st.omitted - st.baseOmitted
	if st.folded == 0 && st.abridged == 0 && dropped <= 0 && !st.replayOff && used*100 < budget*contextTightPercent {
		return
	}
	line := contextLine(used, budget, dropped, st)
	was := *last
	last.Content += line
	if after, err := reprice(used, was, *last); err != nil || after > budget {
		last.Content = strings.TrimSuffix(last.Content, line)
	}
}

func reprice(used int, was, now llm.Message) (int, error) {
	before, err := llm.EstimateMessageTokens(was)
	if err != nil {
		return 0, err
	}
	after, err := llm.EstimateMessageTokens(now)
	if err != nil {
		return 0, err
	}
	return used - before + after, nil
}

func contextLine(used, budget, dropped int, st *fitState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s~%d of %d tokens used", contextLinePrefix, used, budget)
	if st.fallback {
		b.WriteString(" — that window is a FALLBACK guess: the provider declares no context_length and none was discovered, so the model's real window may be far larger; your operator can set it on the provider entry")
	}
	fmt.Fprintf(&b, "; %d tool result(s) folded this turn", st.folded)
	if dropped > 0 || st.abridged > 0 {
		fmt.Fprintf(&b, "; %d older turn(s) dropped and %d abridged under pressure", max(dropped, 0), st.abridged)
	}
	if st.replayOff {
		b.WriteString("; your reasoning from earlier calls this turn was dropped to fit and is not sent again this turn")
	}
	b.WriteString(". A spawned sub-agent starts with an empty history.]")
	return b.String()
}

func addBoundaryNote(messages *[]llm.Message, st *fitState, note string) {
	last := len(*messages) - 1
	if last > st.current && (*messages)[last].Role == "user" {
		(*messages)[last].Content += "\n\n" + note
		return
	}
	*messages = append(*messages, llm.Message{Role: "user", Content: note})
}

func warnIfTight(messages *[]llm.Message, st *fitState, used, budget int) int {
	if st.warned || budget <= 0 {
		return used
	}

	bare, err := withoutReplay(*messages, used)
	if err != nil || bare*100 < budget*contextTightPercent {
		return used
	}
	last := len(*messages) - 1
	was := (*messages)[last]
	if last == st.current {
		st.tight = true
		renderCurrent(*messages, st)
	} else {
		(*messages)[last].Content += contextTightNote
	}
	after, err := reprice(used, was, (*messages)[last])
	if err != nil || after > budget {
		if last == st.current {
			st.tight = false
			renderCurrent(*messages, st)
		} else {
			(*messages)[last].Content = strings.TrimSuffix((*messages)[last].Content, contextTightNote)
		}
		return used
	}
	st.warned = true
	return after
}

func withoutReplay(messages []llm.Message, used int) (int, error) {
	for _, m := range messages {
		if m.Reasoning == "" {
			continue
		}
		bare := m
		bare.Reasoning = ""
		var err error
		if used, err = reprice(used, m, bare); err != nil {
			return 0, err
		}
	}
	return used, nil
}

func historyAbridgedNote(abridged int) string {
	if abridged <= 0 {
		return ""
	}
	return fmt.Sprintf("%d older turn(s) are shown abridged; %s.", abridged, historyRoute)
}

func historyNote(omitted, abridged int, thinking bool) string {
	var lines []string
	if n := HistoryOmissionNote(omitted); n != "" {
		lines = append(lines, n)
	}
	if n := historyAbridgedNote(abridged); n != "" {
		lines = append(lines, n)
	}
	if len(lines) == 0 {
		return ""
	}
	if thinking {
		lines = append(lines, ThinkingRouteNote)
	}
	return "### Conversation context\n" + strings.Join(lines, "\n")
}

func HistoryOmissionNote(omitted int) string {
	if omitted <= 0 {
		return ""
	}

	return fmt.Sprintf("%d older conversation turns are not shown. Each is still individually searchable by its own words: recall(query=\"<a distinctive word or phrase>\", source=conversation).", omitted)
}

func estimateSilentCall(msgs []llm.Message, tools []llm.ToolDefinition, reply string) int {

	if n, err := llm.EstimateInputTokens(msgs, tools); err == nil {
		return n + tokenestimate.Estimate(reply)
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
	}
	b.WriteString(reply)
	return tokenestimate.Estimate(b.String())
}

func resetProviderReasoning(messages *[]llm.Message) {
	if llm.ResetThinking(*messages) == 0 || len(*messages) == 0 {
		return
	}
	last := len(*messages) - 1
	(*messages)[last].Content += "\n[Earlier provider reasoning was reset because its context changed. Re-derive from the retained evidence; recall reaches recorded facts.]"
}

func fitFinalRequest(messages *[]llm.Message, st *fitState, base string, defs []llm.ToolDefinition, budget int, tr Transcript, sending func([]llm.ToolDefinition)) ([]llm.ToolDefinition, error) {

	st.warned = true

	sending(defs)
	err := fitRequest(messages, st, base, defs, budget, tr)
	if err == nil {
		return defs, nil
	}
	var limit *llm.ContextLimitError
	if !errors.As(err, &limit) {
		return nil, err
	}
	resetProviderReasoning(messages)
	sending(nil)
	return nil, fitRequest(messages, st, base, nil, budget, tr)
}
