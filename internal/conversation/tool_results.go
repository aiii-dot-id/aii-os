package conversation

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/untrusted"
)

func foldToolResult(messages []llm.Message, st *fitState, transcript Transcript, mustPay bool) bool {
	ordinal := 0
	for i := st.current + 1; i < len(messages); i++ {
		m := messages[i]
		if m.Role != "tool" {
			continue
		}
		ordinal++
		if strings.HasPrefix(m.Content, foldNoticePrefix) {
			continue
		}
		call, found := callFor(messages, st.current, i, m.ToolCallID)
		notice := foldNotice(call, found, st.readOnly, transcript)
		if strings.Contains(m.Content, contextTightNote) {

			notice += contextTightNote
		}
		if len(m.Content) <= len(notice) || (mustPay && len(m.Content) < 2*len(notice)) {
			continue
		}
		name := "a tool"
		if found {
			name = call.Function.Name
		}
		how := "folded"
		if !mustPay {
			how = "folded as a last resort, saving little"
		}
		logsink.Info("turn.budget", "fold: result %d of this turn (%s, %d runes) %s under context pressure — %d folded so far", ordinal, name, utf8.RuneCountInString(m.Content), how, st.folded+1)
		messages[i].Content = notice
		st.folded++
		return true
	}
	return false
}

func callFor(messages []llm.Message, from, to int, id string) (llm.ToolCall, bool) {
	if id == "" {
		return llm.ToolCall{}, false
	}
	for j := to - 1; j > from; j-- {
		if messages[j].Role != "assistant" {
			continue
		}
		for _, tc := range messages[j].ToolCalls {
			if tc.ID == id {
				return tc, true
			}
		}
	}
	return llm.ToolCall{}, false
}

func foldNotice(call llm.ToolCall, found bool, readOnly func(llm.ToolCall) bool, transcript Transcript) string {
	if found && readOnly != nil && readOnly(call) {
		return fmt.Sprintf("%s — it was the read-only call %s(%s) and may be repeated exactly if its content is needed]",
			foldNoticePrefix, call.Function.Name, argExcerpt(call.Function.Arguments))
	}
	notice := foldNoticePrefix
	if found {
		notice += fmt.Sprintf(" — it was %s(%s);", call.Function.Name, argExcerpt(call.Function.Arguments))
	} else {
		notice += " —"
	}
	notice += " do not repeat the tool solely to recover this output; continue from available evidence"
	if kept := transcript != nil && transcript.TranscriptResultExcerptLimit() > 0; kept && found && isHeardRecall(call.Function.Name, call.Function.Arguments) {
		notice += "; ask the operator for the transcript if essential (the whole result is retained)"
	} else if kept {
		notice += fmt.Sprintf("; ask the operator for the transcript excerpt if essential (first %d characters retained)", transcript.TranscriptResultExcerptLimit())
	} else {
		notice += "; no transcript excerpt is available"
	}
	return notice + "]"
}

func argExcerpt(args string) string {
	r := []rune(strings.TrimSpace(args))
	if len(r) <= foldNoticeArgRunes {
		return string(r)
	}
	return string(r[:foldNoticeArgRunes]) + "…"
}

func logPreview(s string) string { return logsink.Preview(s) }

func isHeardRecall(tool, args string) bool {
	if tool != "recall" {
		return false
	}
	var call map[string]any
	return json.Unmarshal([]byte(args), &call) == nil && call["source"] == "heard"
}

func heardScope(result string) string {
	var page struct {
		Scope string `json:"scope"`
	}
	if json.Unmarshal([]byte(result), &page) != nil {
		return ""
	}
	return page.Scope
}

func truncateToolResult(result string, maxChars, transcriptChars int) string {

	if utf8.RuneCountInString(result) <= maxChars {
		return result
	}
	runes := []rune(result)
	omitted := len(runes) - maxChars
	retention := "no transcript excerpt is available"
	switch {
	case transcriptChars == retainedWhole:
		retention = "the whole result is retained in the operator transcript"
	case transcriptChars > 0:
		retention = fmt.Sprintf("the first %d characters are retained in the operator transcript", transcriptChars)
	}

	wrapped, hostNote, hostPrefix := result, "", ""
	if strings.HasPrefix(wrapped, "Error: "+untrusted.Open) {
		wrapped = strings.TrimPrefix(wrapped, "Error: ")
		hostPrefix = "Error: "
	}
	if strings.HasPrefix(wrapped, untrusted.Open) && strings.HasSuffix(wrapped, "\n"+untrusted.Close+"\n[truncated]") {
		wrapped = strings.TrimSuffix(wrapped, "\n[truncated]")
		hostNote = "\n[truncated]"
	}
	if strings.HasPrefix(wrapped, untrusted.Open) && strings.HasSuffix(wrapped, "\n"+untrusted.Close) {
		head, _, _ := strings.Cut(wrapped, "\n")
		wrappedRunes := runes[utf8.RuneCountInString(hostPrefix) : len(runes)-utf8.RuneCountInString(hostNote)]
		first := utf8.RuneCountInString(head) + 1
		last := len(wrappedRunes) - utf8.RuneCountInString(untrusted.Close) - 1
		if first <= last {
			keep := maxChars - utf8.RuneCountInString(hostPrefix) - first - utf8.RuneCountInString(untrusted.Close) - 1 - utf8.RuneCountInString(hostNote)
			if keep < 0 {
				keep = 0
			}
			if keep >= last-first {
				return result
			}
			omitted := last - first - keep
			return hostPrefix + fmt.Sprintf("[output truncated — first %d content characters omitted; %s]\n%s\n%s\n%s%s",
				omitted, retention, head, string(wrappedRunes[last-keep:last]), untrusted.Close, hostNote)
		}
	}
	return fmt.Sprintf("[output truncated — first %d characters omitted; %s]\n%s", omitted, retention, string(runes[omitted:]))
}
