package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

var (
	faultAfterWrite func(planDir string)
)

func Main(args []string, stdout io.Writer, stderr io.Writer) int {
	ref, err := run(args)
	if err == nil {
		_, err = fmt.Fprintln(stdout, ref)
	}
	if err != nil {
		fmt.Fprintf(stderr, "plan: %v\n", err)
		return 1
	}
	return 0
}

func run(args []string) (string, error) {
	if len(args) != 9 || args[0] != "-run" || args[2] != "-role" {
		return "", errors.New("usage: plan -run RUN -role ROLE TESTS PLAN COUNT WEIGHTS PKG")
	}
	runTok, role := args[1], args[3]
	testsPath, planDir, countStr, weightsPath, pkg := args[4], args[5], args[6], args[7], args[8]
	count, err := parseShardCount(countStr)
	if err != nil {
		return "", err
	}
	names, err := endline.ReadFile(testsPath, runTok, pkg, role)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", errors.New("no top-level tests discovered")
	}
	if err := checkNames(names); err != nil {
		return "", err
	}
	if len(names) < count {
		return "", fmt.Errorf("%d tests cannot fill %d non-empty shards", len(names), count)
	}
	weights, err := loadWeights(weightsPath, pkg)
	if err != nil {
		return "", err
	}
	shards := dealShards(names, count, weights)
	wrote, err := writePlan(planDir, runTok, pkg, shards)
	if err != nil {
		return "", err
	}
	if faultAfterWrite != nil {
		faultAfterWrite(planDir)
	}
	if len(wrote) != count {
		return "", fmt.Errorf("the plan wrote %d of its %d shards", len(wrote), count)
	}
	if err := validatePlan(names, planDir, runTok, pkg, wrote); err != nil {
		return "", err
	}
	return sealPlan(planDir, runTok, pkg, wrote)
}

func parseShardCount(raw string) (int, error) {
	if raw == "" || raw == "0" {
		return 0, fmt.Errorf("the shard count %q is not a positive integer", raw)
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("the shard count %q is not a number", raw)
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("the shard count %q is not a positive integer", raw)
	}
	return n, nil
}

func isSafeTestName(name string) bool {
	var rest string
	switch {
	case strings.HasPrefix(name, "Test"):
		rest = name[len("Test"):]
	case strings.HasPrefix(name, "Example"):
		rest = name[len("Example"):]
	case strings.HasPrefix(name, "Fuzz"):
		rest = name[len("Fuzz"):]
	default:
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func checkNames(names []string) error {
	var bad []string
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !isSafeTestName(name) {
			bad = append(bad, name)
			continue
		}
		if _, dup := seen[name]; dup {
			return fmt.Errorf("duplicate test assignment: %s", name)
		}
		seen[name] = struct{}{}
	}
	if len(bad) > 0 {
		return fmt.Errorf("test name cannot be represented safely in an exact run expression: %s", strings.Join(bad, ", "))
	}
	return nil
}

func awkFormatWeight(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v == 0 {
		return 0
	}
	if v == math.Trunc(v) && v >= -1e15 && v <= 1e15 {
		return v
	}
	parsed, err := strconv.ParseFloat(fmt.Sprintf("%.6g", v), 64)
	if err != nil {
		return v
	}
	return parsed
}

func loadWeights(weightsPath, pkg string) (map[string]float64, error) {
	w := make(map[string]float64)
	f, err := opener.Read(weightsPath, opener.Tree())
	if errors.Is(err, fs.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read weights file %s: %w", weightsPath, err)
	}
	base := path.Base(strings.TrimRight(pkg, "/"))
	for _, line := range strings.Split(string(f.Bytes()), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 3 && (fields[0] == pkg || fields[0] == base) {
			if val, perr := strconv.ParseFloat(fields[2], 64); perr == nil {
				w[fields[1]] = awkFormatWeight(val)
			} else {
				w[fields[1]] = 0
			}
		}
	}
	return w, nil
}

func dealShards(names []string, count int, weights map[string]float64) [][]string {
	type item struct {
		name   string
		weight float64
	}
	items := make([]item, len(names))
	for i, name := range names {
		val, ok := weights[name]
		if !ok {
			val = 1
		}
		items[i] = item{name: name, weight: val}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].weight != items[j].weight {
			return items[i].weight > items[j].weight
		}
		return items[i].name < items[j].name
	})
	loads := make([]float64, count)
	shards := make([][]string, count)
	for _, it := range items {
		best := 0
		for i := 1; i < count; i++ {
			if loads[i] < loads[best] {
				best = i
			}
		}
		loads[best] += it.weight
		shards[best] = append(shards[best], it.name)
	}
	return shards
}

func regexLine(names []string) string {
	return "^(" + strings.Join(names, "|") + ")$\n"
}

type written struct{ tests, regex string }

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func writePlan(planDir, runTok, pkg string, shards [][]string) ([]written, error) {
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		return nil, err
	}
	wrote := make([]written, len(shards))
	for i, sh := range shards {
		role := fmt.Sprintf("shard-%d.tests", i)
		testsFile := filepath.Join(planDir, fmt.Sprintf("%d.tests", i))
		testsSum, err := endline.WriteFile(testsFile, runTok, pkg, role, sh)
		if err != nil {
			return nil, fmt.Errorf("write shard %d tests: %w", i, err)
		}
		regex := []byte(regexLine(sh))
		regexFile := filepath.Join(planDir, fmt.Sprintf("%d.regex", i))
		if err := writeExclusiveFile(regexFile, regex); err != nil {
			return nil, fmt.Errorf("write shard %d regex: %w", i, err)
		}
		wrote[i] = written{tests: testsSum, regex: digestOf(regex)}
	}
	return wrote, nil
}

func writeExclusiveFile(filePath string, data []byte) error {
	f, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func validatePlan(expected []string, planDir, runTok, pkg string, wrote []written) error {
	combined := make([]string, 0, len(expected))
	for i, w := range wrote {
		role := fmt.Sprintf("shard-%d.tests", i)
		testsFile := filepath.Join(planDir, fmt.Sprintf("%d.tests", i))
		tests, err := opener.Read(testsFile, opener.Digest(w.tests))
		if err != nil {
			return fmt.Errorf("shard %d could not be read back as written: %w", i, err)
		}
		got, err := endline.Parse(tests.Bytes(), runTok, pkg, role)
		if err != nil {
			return fmt.Errorf("shard %d could not be read: %s: %w", i, testsFile, err)
		}
		if len(got) == 0 {
			return fmt.Errorf("empty shard %d", i)
		}
		regexFile := filepath.Join(planDir, fmt.Sprintf("%d.regex", i))
		rawRegex, err := opener.Read(regexFile, opener.Digest(w.regex))
		if err != nil {
			return fmt.Errorf("shard %d regex could not be read back as written: %w", i, err)
		}
		if string(rawRegex.Bytes()) != regexLine(got) {
			return fmt.Errorf("shard %d regex does not match its test list", i)
		}
		combined = append(combined, got...)
	}
	wantSorted := slices.Clone(expected)
	sort.Strings(wantSorted)
	sort.Strings(combined)
	for i := 1; i < len(combined); i++ {
		if combined[i] == combined[i-1] {
			return fmt.Errorf("duplicate test assignment: %s", combined[i])
		}
	}
	if !slices.Equal(wantSorted, combined) {
		return errors.New("shards do not cover the discovered tests exactly once")
	}
	return nil
}

func sealPlan(planDir, runTok, pkg string, wrote []written) (string, error) {
	var refs []string
	for i, w := range wrote {
		refs = append(refs,
			endline.Ref(filepath.Join(planDir, fmt.Sprintf("%d.tests", i)), w.tests),
			endline.Ref(filepath.Join(planDir, fmt.Sprintf("%d.regex", i)), w.regex))
	}
	ref, err := endline.WriteManifest(filepath.Join(planDir, "manifest"), runTok, pkg, "plan", refs)
	if err != nil {
		return "", fmt.Errorf("the plan's manifest could not be written: %w", err)
	}
	return ref, nil
}
