package weights

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

const weightsHeader = `# Seconds per top-level test, for the tests over four, one line each:
#   <package basename> <TestName> <seconds>
# test/run_race_scope.sh deals a sharded package's tests out longest first, so
# one slow test does not share a shard with the next. A test not listed weighs
# one second. Weights decide balance and nothing else: a stale or missing line
# costs time, never coverage (the runner still holds every test to exactly one
# shard).
#
# Made by ` + "`test/run_race_scope.sh weights <scope.log>`" + ` from the seconds a
# passing run printed for its sharded packages, so they are the seconds a
# loaded gate measured, not a run alone. A gate that keeps evidence writes
# this file beside its scope.log; a later commit copies it here, and that
# commit names the run it came from.
`

var faultBeforeEmit func() error

var errReported = errors.New("weights: the refusals are reported above")

func Main(args []string, stdout, stderr io.Writer) int {
	if err := run(args, stdout, stderr); err != nil {
		if !errors.Is(err, errReported) {
			fmt.Fprintf(stderr, "weights: %v\n", err)
		}
		return 1
	}
	return 0
}

type timedScope struct {
	key   string
	label string
}

type logState struct {
	hasBlock  bool
	timed     []timedScope
	timedSeen map[string]bool
	pending   map[string]bool
}

type weightEntry struct {
	pkg     string
	name    string
	printed string
	rounded float64
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: weights SCOPE_LOG...")
	}

	weights := make(map[string]float64)
	states := make([]*logState, len(args))
	for idx, logPath := range args {
		st := &logState{
			timedSeen: make(map[string]bool),
			pending:   make(map[string]bool),
		}
		states[idx] = st
		if err := scanLog(logPath, weights, st); err != nil {
			return err
		}
	}
	if reportIncomplete(args, states, stderr) {
		return errReported
	}
	if faultBeforeEmit != nil {
		if err := faultBeforeEmit(); err != nil {
			return err
		}
	}
	return emitWeights(weights, stdout)
}

func reportIncomplete(paths []string, states []*logState, stderr io.Writer) bool {
	refused := false
	for idx, logPath := range paths {
		if !states[idx].hasBlock {
			fmt.Fprintf(stderr, "%s holds no timings: the run it logs is missing or cut short\n", logPath)
			refused = true
		}
	}
	for idx, logPath := range paths {
		for _, ts := range states[idx].timed {
			if states[idx].pending[ts.key] {
				fmt.Fprintf(stderr, "scope %s did not pass in %s: its timings are partial\n", ts.label, logPath)
				refused = true
			}
		}
	}
	return refused
}

func emitWeights(weights map[string]float64, stdout io.Writer) error {
	entries := sortedEntries(weights)
	var out strings.Builder
	out.WriteString(weightsHeader)
	for _, e := range entries {
		out.WriteString(e.pkg)
		out.WriteByte(' ')
		out.WriteString(e.name)
		out.WriteByte(' ')
		out.WriteString(e.printed)
		out.WriteByte('\n')
	}
	if _, err := io.WriteString(stdout, out.String()); err != nil {
		return fmt.Errorf("writing weights output: %w", err)
	}
	return nil
}

func scanLog(logPath string, weights map[string]float64, st *logState) error {
	f, err := opener.Read(logPath, opener.WeightsLogs())
	if err != nil {
		return fmt.Errorf("cannot read scope log %s: %w", logPath, err)
	}
	pkg := ""
	for _, line := range strings.Split(string(f.Bytes()), "\n") {
		pkg = processLine(line, pkg, weights, st)
	}
	return nil
}

func markPending(st *logState, key, label string) {
	if !st.timedSeen[key] {
		st.timedSeen[key] = true
		st.timed = append(st.timed, timedScope{key: key, label: label})
	}
	st.pending[key] = true
	st.hasBlock = true
}

func processLine(line, pkg string, weights map[string]float64, st *logState) string {
	switch {
	case strings.HasPrefix(line, "=== TIMINGS scope="):
		f := strings.Fields(line)
		if len(f) >= 3 {
			nextPkg := strings.TrimPrefix(f[2], "scope=")
			markPending(st, nextPkg, nextPkg)
			return nextPkg
		}
		return pkg

	case strings.HasPrefix(line, "=== BROWSER TIMINGS package="):
		f := strings.Fields(line)
		if len(f) >= 4 {
			p := strings.TrimPrefix(f[3], "package=")
			if slash := strings.LastIndexByte(p, '/'); slash >= 0 {
				p = p[slash+1:]
			}
			markPending(st, "browser "+p, "browser ("+p+")")
			return p
		}
		return pkg

	case strings.HasPrefix(line, "race scope browser: PASS"):
		for _, ts := range st.timed {
			if strings.HasPrefix(ts.key, "browser ") {
				st.pending[ts.key] = false
			}
		}
		return ""

	case isNamedScopePass(line):
		f := strings.Fields(line)
		scope := strings.TrimSuffix(f[2], ":")
		st.pending[scope] = false
		return ""

	case strings.HasPrefix(line, "race scope "):
		return ""

	case pkg != "" && strings.HasPrefix(line, "--- PASS: "):
		f := strings.Fields(line)
		if len(f) >= 4 {
			sec := parseSeconds(f[3])
			key := pkg + " " + f[2]
			if sec > 4 {
				weights[key] = sec
			} else {
				delete(weights, key)
			}
		}
		return pkg
	}
	return pkg
}

func isNamedScopePass(line string) bool {
	rest, ok := strings.CutPrefix(line, "race scope ")
	if !ok {
		return false
	}
	colon := strings.IndexByte(rest, ':')
	if colon <= 0 {
		return false
	}
	scope := rest[:colon]
	if strings.ContainsAny(scope, " \t") {
		return false
	}
	return strings.HasPrefix(rest[colon:], ": PASS")
}

func parseSeconds(raw string) float64 {
	cleaned := strings.NewReplacer("(", "", ")", "", "s", "").Replace(raw)
	v, err := strconv.ParseFloat(cleaned, 64)
	if err != nil {
		return 0
	}
	return v
}

func sortedEntries(weights map[string]float64) []weightEntry {
	entries := make([]weightEntry, 0, len(weights))
	for k, v := range weights {
		pkg, name, _ := strings.Cut(k, " ")
		printed := fmt.Sprintf("%.1f", v)
		rounded, _ := strconv.ParseFloat(printed, 64)
		entries = append(entries, weightEntry{pkg: pkg, name: name, printed: printed, rounded: rounded})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].pkg != entries[j].pkg {
			return entries[i].pkg < entries[j].pkg
		}
		if entries[i].rounded != entries[j].rounded {
			return entries[i].rounded > entries[j].rounded
		}
		return entries[i].name < entries[j].name
	})
	return entries
}
