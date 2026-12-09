package conversation

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/hostcap"
)

func steeringNote(said []Steered) string {
	var b strings.Builder
	for i, s := range said {
		if i > 0 {
			b.WriteString("\n\n")
		}
		if i == 0 || said[i-1].By != s.By {
			b.WriteString(steeredFrames[s.By])
		}
		b.WriteString(s.Words)
	}
	return b.String()
}

func checkpointNote(declared, spent, grace int) string {
	if declared > 0 {
		return declare("Declared budget reached: you estimated %d remaining calls and have spent %d since that declaration. "+
			"Checkpoint NOW — `work update next_move=` with the exact resume point (revise plan= if it drifted), "+
			"and say which this is: done with its scope, continue from that point, or stop with why. "+
			"You have %s; then this turn ends and, while its work session is still active, the work continues automatically in a fresh turn.",
			declared, spent, moreRounds(grace))
	}
	return declare("This turn has spent %d calls with no declared budget. "+
		"Checkpoint NOW — `work update next_move=` with the exact resume point, declare steps= for the remainder, "+
		"and say which this is: done with its scope, continue from that point, or stop with why. "+
		"You have %s; then this turn ends and, while its work session is still active, the work continues automatically in a fresh turn.",
		spent, moreRounds(grace))
}

func roundCheckpointNote(used, rounds, grace int) string {
	return declare("This turn has used %d of its %d tool rounds. "+
		"Checkpoint NOW — `work update next_move=` with the exact resume point (revise plan= if it drifted), "+
		"and say which this is: done with its scope, continue from that point, or stop with why. "+
		"You have %s; then this turn ends and, while its work session is still active, the work continues automatically in a fresh turn.",
		used, rounds, moreRounds(grace))
}

func moreRounds(n int) string {
	if n == 1 {
		return "1 more round"
	}
	return fmt.Sprintf("%d more rounds", n)
}

func toolBudgetNote(remaining int) string {
	rounds := "rounds remain"
	if remaining == 1 {
		rounds = "round remains"
	}

	return fmt.Sprintf("\n\n[%d %s in this turn — a round may include several parallel tool calls.]", remaining, rounds)
}

func platformNote() string {
	return "\n\nYou are running on " + platformName() +
		". The tools you can see are all the reach this platform gives you: what you did " +
		"elsewhere may not be possible here, which is a change of circumstance, not of who you are."
}

func platformName() string {
	var base, tail string
	switch runtime.GOOS {
	case "darwin":
		base = "macOS (desktop"
	case "linux":
		base = "Linux (desktop"
	case "windows":
		base = "Windows (desktop"
	case "ios":
		base, tail = "iOS (mobile", ", no file writing"
	case "android":
		base, tail = "Android (mobile", ", no file writing"
	default:
		return runtime.GOOS
	}
	var lacks string
	if !hostcap.Can(hostcap.Shell).Available {
		lacks += ", no shell"
	}
	if !hostcap.Can(hostcap.Subprocess).Available {
		lacks += ", no subprocesses"
	}
	return base + lacks + tail + ")"
}

func systemAdditions() string { return systemAdditionsSaying(turnBlockUpkeep) }

func systemAdditionsSaying(blockSentence string) string {
	return turnContractHead + " " + blockSentence + platformNote() + showNote
}

func SystemAdditions() string { return systemAdditions() }

func SystemAdditionsSaying(blockSentence string) string { return systemAdditionsSaying(blockSentence) }
