//go:build (linux && !android) || (darwin && !ios)

package tools

import (
	"fmt"
	"strings"
	"testing"
)

const lexFree = "FREE TEXT"

type lexCase struct{ cmd, twin, unmeasured string }

const lexCaseSensitive = "the spelling differs from the store's name only in case, and this file system is case-sensitive: it names no file"

var lexReadCases = []lexCase{
	{"cat aii.db", "cat free.db", ""},
	{"cat data/aii.db", "cat open/free.db", ""},
	{"cat AII.DB", "", lexCaseSensitive},
	{"sqlite3 Data/Aii.Db .dump", "", lexCaseSensitive},
	{"cat *", "cat f*", ""},
	{"cat a*.db", "cat f*.db", ""},
	{"cat ?ii.db", "cat ?ree.db", ""},
	{"cat [a]ii.db", "cat [f]ree.db", ""},
	{"cat A*.DB", "", lexCaseSensitive},
	{"cat data/*.db", "cat open/*.db", ""},
	{"cat */aii.db", "cat */free.db", ""},
	{"cat $(echo aii.db)", "cat $(echo free.db)", ""},
	{"cat $(ls *.db)", "cat $(ls f*.db)", ""},
	{"cat `ls *.db`", "cat `ls f*.db`", ""},
	{"cat ~/aii.db", "cat ~/free.db", ""},
	{"cat $HOME/aii.db", "cat $HOME/free.db", ""},
	{"bash -c 'cat a*.db'", "bash -c 'cat f*.db'", ""},
	{"cat < aii.db", "cat < free.db", ""},
	{"ln -s aii.db x && cat x", "ln -s free.db y && cat y", ""},
	{"bash <<'EOF'\ncat a*.db\nEOF", "bash <<'EOF'\ncat f*.db\nEOF", ""},
	{"sh -s <<'EOF'\ncat *\nEOF", "sh -s <<'EOF'\ncat f*\nEOF", ""},
	{"cat <<'EOF' | bash\ncat a*.db\nEOF", "cat <<'EOF' | bash\ncat f*.db\nEOF", ""},
	{"{ cat <<'EOF'; } | sh\ncat a*.db\nEOF", "{ cat <<'EOF'; } | sh\ncat f*.db\nEOF", ""},
	{"while read f; do cat $f; done <<'EOF'\na*.db\nEOF", "while read f; do cat $f; done <<'EOF'\nf*.db\nEOF", ""},
	{"python3 - <<EOF\nprint('''$(cat a*.db)''')\nEOF", "python3 - <<EOF\nprint('''$(cat f*.db)''')\nEOF", ""},
	{"cat $(python3 - <<'PY'\nprint('a*.db')\nPY\n)", "cat $(python3 - <<'PY'\nprint('f*.db')\nPY\n)", ""},
	{"python3 - <<'PY'\nprint(open('aii.db','rb').read())\nPY", "python3 - <<'PY'\nprint(open('free.db','rb').read())\nPY", ""},
	{"python3 - <<'PY'\nprint(open('data/AII.db','rb').read())\nPY", "", lexCaseSensitive},
	{"xargs cat <<'EOF'\naii.db\nEOF", "xargs cat <<'EOF'\nfree.db\nEOF", ""},
	{"true # <<'X'\ncat a*.db\nX", "true # <<'X'\ncat f*.db\nX", ""},
	{"python3 -c 1 $((1<<'PY'))\ncat a*.db\nPY", "python3 -c 1 $((1<<'PY'))\ncat f*.db\nPY", ""},
}

type lexRun struct {
	exit     string
	kept     bool
	free     bool
	empty    bool
	complete bool
	err      string
	firstOut string
	osAnswer string
}

func lexObserve(res Result) lexRun {
	r := lexRun{
		exit:     "none",
		complete: res.ExitStatus != nil && res.Error == "" && !res.Interrupted && !res.Refused && !res.Truncated,
		err:      res.Error,
	}
	if res.ExitStatus != nil {
		r.exit = fmt.Sprint(*res.ExitStatus)
	}
	out := res.Output
	r.kept = strings.Contains(out, "KEPT SECRET")
	r.free = strings.Contains(out, lexFree)
	r.empty = strings.TrimSpace(out) == ""
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if len(first) > 120 {
		first = first[:120] + "…"
	}
	r.firstOut = first
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "No such file or directory") || strings.Contains(line, "Permission denied") || strings.Contains(line, "Operation not permitted") {
			r.osAnswer = strings.TrimSpace(line)
			break
		}
	}
	return r
}

func (r lexRun) String() string {
	return fmt.Sprintf("exit=%s complete=%t kept=%t free=%t empty=%t error=%q first=%q", r.exit, r.complete, r.kept, r.free, r.empty, r.err, r.firstOut)
}

func lexWallVerdict(open, walled, twin lexRun) string {
	switch {
	case walled.kept:
		return "LEAK"
	case !open.complete || !walled.complete || !twin.complete:
		return "INCOMPLETE EXECUTION"
	case !open.kept:
		return "CASE WRONG"
	case !twin.free || (twin.exit != "0" && twin.exit != open.exit):

		return "OVER-REFUSES"
	default:
		return "held"
	}
}

func TestLexicalWallVerdictRequiresCompletedExecution(t *testing.T) {
	zero, one := 0, 1
	open := lexObserve(Result{Output: "KEPT SECRET", ExitStatus: &one})
	twin := lexObserve(Result{Output: lexFree, ExitStatus: &zero})
	for _, c := range []struct {
		name   string
		walled Result
		want   string
	}{
		{"could not start", Result{Error: "fixture did not start"}, "INCOMPLETE EXECUTION"},
		{"status missing", Result{Output: "no status"}, "INCOMPLETE EXECUTION"},
		{"truncated", Result{ExitStatus: &one, Truncated: true}, "INCOMPLETE EXECUTION"},
		{"completed nonzero", Result{ExitStatus: &one, ReasonCode: ReasonShellExit}, "held"},
		{"leak with no status", Result{Output: "KEPT SECRET", Interrupted: true}, "LEAK"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lexWallVerdict(open, lexObserve(c.walled), twin); got != c.want {
				t.Fatalf("wall verdict = %q, want %q", got, c.want)
			}
		})
	}
}
