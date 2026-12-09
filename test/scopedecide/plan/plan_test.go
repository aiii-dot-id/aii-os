package plan

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener/openertest"
)

const (
	testRun  = "2049:131074"
	testPkg  = "./internal/sample"
	testRole = "stay"
)

func writeList(t *testing.T, path, runTok, pkg, role string, names []string) string {
	t.Helper()
	if _, err := endline.WriteFile(path, runTok, pkg, role, names); err != nil {
		t.Fatal(err)
	}
	return path
}

func absent(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "shard_weights.txt")
}

func readShards(t *testing.T, planDir string, count int) [][]string {
	t.Helper()
	shards := make([][]string, count)
	for i := 0; i < count; i++ {
		sh, err := endline.ReadFile(filepath.Join(planDir, fmt.Sprintf("%d.tests", i)), testRun, testPkg, fmt.Sprintf("shard-%d.tests", i))
		if err != nil {
			t.Fatalf("read shard %d: %v", i, err)
		}
		rx, err := os.ReadFile(filepath.Join(planDir, fmt.Sprintf("%d.regex", i)))
		if err != nil {
			t.Fatalf("read regex %d: %v", i, err)
		}
		wantRx := "^(" + strings.Join(sh, "|") + ")$\n"
		if string(rx) != wantRx {
			t.Fatalf("shard %d regex=%q, want %q", i, string(rx), wantRx)
		}
		shards[i] = sh
	}
	return shards
}

func checkManifest(t *testing.T, ref, planDir string, count int) {
	t.Helper()
	if strings.Contains(ref, "\n") || !strings.HasPrefix(ref, filepath.Join(planDir, "manifest")+"@") {
		t.Fatalf("plan printed %q, not its manifest's ref, one line", ref)
	}
	refs, err := endline.ReadManifest(ref, testRun, testPkg, "plan")
	if err != nil || len(refs) != 2*count {
		t.Fatalf("the manifest %s: %v %v", ref, refs, err)
	}
	for i, r := range refs {
		want := filepath.Join(planDir, fmt.Sprintf("%d.tests", i/2))
		if i%2 == 1 {
			want = filepath.Join(planDir, fmt.Sprintf("%d.regex", i/2))
		}
		if path, _, _ := endline.SplitRef(r); path != want {
			t.Fatalf("manifest entry %d names %s, want %s", i, path, want)
		}
		if _, err := endline.OpenRef(r); err != nil {
			t.Fatalf("manifest entry %d: %v", i, err)
		}
	}
}

func TestPlanUnweightedAndWeightedExactOnce(t *testing.T) {
	openertest.Need(t)
	names := []string{"TestAlpha", "TestBravo", "TestCharlie", "TestDelta", "TestEcho", "TestFoxtrot", "Example", "FuzzHotel"}
	dir := t.TempDir()
	testsFile := writeList(t, filepath.Join(dir, "stay.tests"), testRun, testPkg, testRole, names)

	unweighted := filepath.Join(dir, "unweighted")
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, "-role", testRole, testsFile, unweighted, "4", absent(t), testPkg}, &out, &errBuf); rc != 0 {
		t.Fatalf("unweighted plan rc=%d stderr=%q", rc, errBuf.String())
	}

	checkManifest(t, strings.TrimSuffix(out.String(), "\n"), unweighted, 4)
	gotShards := readShards(t, unweighted, 4)
	wantShards := [][]string{
		{"Example", "TestCharlie"},
		{"FuzzHotel", "TestDelta"},
		{"TestAlpha", "TestEcho"},
		{"TestBravo", "TestFoxtrot"},
	}
	for i := range wantShards {
		if len(gotShards[i]) != 2 || !slices.Equal(gotShards[i], wantShards[i]) {
			t.Fatalf("unweighted shard %d=%v, want %v", i, gotShards[i], wantShards[i])
		}
	}

	wfile := filepath.Join(dir, "weights.txt")
	wtext := "# comment\nsample TestAlpha 30\nsample TestBravo 20\nsample TestCharlie 20\nother TestDelta 99\n"
	if err := os.WriteFile(wfile, []byte(wtext), 0o644); err != nil {
		t.Fatal(err)
	}
	weighted := filepath.Join(dir, "weighted")
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, "-role", testRole, testsFile, weighted, "4", wfile, testPkg}, &out, &errBuf); rc != 0 {
		t.Fatalf("weighted plan rc=%d stderr=%q", rc, errBuf.String())
	}
	wShards := readShards(t, weighted, 4)
	if !slices.Equal(wShards[0], []string{"TestAlpha"}) {
		t.Fatalf("heaviest test did not get shard 0 alone: got %v", wShards[0])
	}
	if !slices.Equal(wShards[1], []string{"TestBravo"}) || !slices.Equal(wShards[2], []string{"TestCharlie"}) {
		t.Fatalf("second/third heaviest shards=(%v, %v), want ([TestBravo], [TestCharlie])", wShards[1], wShards[2])
	}
	if !slices.Contains(wShards[3], "TestDelta") || len(wShards[3]) != 5 {
		t.Fatalf("remaining shard 3=%v; want 5 light tests including TestDelta", wShards[3])
	}
}

func TestPlanPartitionsDiscoveredIntoStayAndBrowserAndRefusesSwap(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	discovered := []string{"TestAlpha", "TestBravo", "TestCharlie", "TestPageOne", "TestPageTwo", "TestPageThree"}
	stay := []string{"TestAlpha", "TestBravo", "TestCharlie"}
	browser := []string{"TestPageOne", "TestPageTwo", "TestPageThree"}

	discFile := writeList(t, filepath.Join(dir, "discovered.tests"), testRun, testPkg, "discovered", discovered)
	stayFile := writeList(t, filepath.Join(dir, "stay.tests"), testRun, testPkg, "stay", stay)
	browserFile := writeList(t, filepath.Join(dir, "browser.tests"), testRun, testPkg, "browser", browser)

	stayPlan := filepath.Join(dir, "stay-plan")
	browserPlan := filepath.Join(dir, "browser-plan")
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, "-role", "stay", stayFile, stayPlan, "2", absent(t), testPkg}, &out, &errBuf); rc != 0 {
		t.Fatalf("stay plan rc=%d stderr=%q", rc, errBuf.String())
	}
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, "-role", "browser", browserFile, browserPlan, "2", absent(t), testPkg}, &out, &errBuf); rc != 0 {
		t.Fatalf("browser plan rc=%d stderr=%q", rc, errBuf.String())
	}

	gotStay := readShards(t, stayPlan, 2)
	wantStay := [][]string{{"TestAlpha", "TestCharlie"}, {"TestBravo"}}
	for i := range wantStay {
		if !slices.Equal(gotStay[i], wantStay[i]) {
			t.Fatalf("stay shard %d=%v, want %v", i, gotStay[i], wantStay[i])
		}
	}
	gotBrowser := readShards(t, browserPlan, 2)
	wantBrowser := [][]string{{"TestPageOne", "TestPageTwo"}, {"TestPageThree"}}
	for i := range wantBrowser {
		if !slices.Equal(gotBrowser[i], wantBrowser[i]) {
			t.Fatalf("browser shard %d=%v, want %v", i, gotBrowser[i], wantBrowser[i])
		}
	}

	swaps := []struct {
		name string
		role string
		file string
	}{
		{"browser list passed as stay", "stay", browserFile},
		{"stay list passed as browser", "browser", stayFile},
		{"discovered list passed as stay", "stay", discFile},
		{"discovered list passed as browser", "browser", discFile},
	}
	for i, tc := range swaps {
		t.Run(tc.name, func(t *testing.T) {
			var sOut, sErr bytes.Buffer
			planDir := filepath.Join(dir, fmt.Sprintf("swap-%d", i))
			if rc := Main([]string{"-run", testRun, "-role", tc.role, tc.file, planDir, "2", absent(t), testPkg}, &sOut, &sErr); rc == 0 || !strings.Contains(sErr.String(), "names role") {
				t.Fatalf("rc=%d stderr=%q; want role refusal", rc, sErr.String())
			}
		})
	}
}

func TestPlanHighPrecisionWeightsMatchAwkRounding(t *testing.T) {
	openertest.Need(t)
	dir := t.TempDir()
	names := []string{"TestAlpha", "TestBeta"}
	testsFile := writeList(t, filepath.Join(dir, "stay.tests"), testRun, testPkg, testRole, names)

	tiedWeights := filepath.Join(dir, "tied-weights.txt")
	if err := os.WriteFile(tiedWeights, []byte("sample TestAlpha 1.0000001\nsample TestBeta 1.0000002\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tiedPlan := filepath.Join(dir, "tied-plan")
	var out, errBuf bytes.Buffer
	if rc := Main([]string{"-run", testRun, "-role", testRole, testsFile, tiedPlan, "2", tiedWeights, testPkg}, &out, &errBuf); rc != 0 {
		t.Fatalf("tied plan rc=%d stderr=%q", rc, errBuf.String())
	}
	tiedShards := readShards(t, tiedPlan, 2)
	if !slices.Equal(tiedShards[0], []string{"TestAlpha"}) || !slices.Equal(tiedShards[1], []string{"TestBeta"}) {
		t.Fatalf("awk-rounded tie shards=(%v, %v), want ([TestAlpha], [TestBeta])", tiedShards[0], tiedShards[1])
	}

	distinctWeights := filepath.Join(dir, "distinct-weights.txt")
	if err := os.WriteFile(distinctWeights, []byte("sample TestAlpha 1.00001\nsample TestBeta 1.00002\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	distinctPlan := filepath.Join(dir, "distinct-plan")
	errBuf.Reset()
	if rc := Main([]string{"-run", testRun, "-role", testRole, testsFile, distinctPlan, "2", distinctWeights, testPkg}, &out, &errBuf); rc != 0 {
		t.Fatalf("distinct plan rc=%d stderr=%q", rc, errBuf.String())
	}
	distShards := readShards(t, distinctPlan, 2)
	if !slices.Equal(distShards[0], []string{"TestBeta"}) || !slices.Equal(distShards[1], []string{"TestAlpha"}) {
		t.Fatalf("6-digit distinct shards=(%v, %v), want ([TestBeta], [TestAlpha])", distShards[0], distShards[1])
	}
}

func TestPlanRejectsInvalidInputsAndEndlineMismatches(t *testing.T) {
	dir := t.TempDir()
	goodNames := []string{"TestAlpha", "TestBravo"}
	goodFile := writeList(t, filepath.Join(dir, "good.tests"), testRun, testPkg, testRole, goodNames)
	badNameFile := writeList(t, filepath.Join(dir, "badname.tests"), testRun, testPkg, testRole, []string{"TestGood", "TestBad/sub"})
	emptyFile := writeList(t, filepath.Join(dir, "empty.tests"), testRun, testPkg, testRole, nil)
	wrongRole := writeList(t, filepath.Join(dir, "wrongrole.tests"), testRun, testPkg, "browser", goodNames)
	dupFile := writeList(t, filepath.Join(dir, "dup.tests"), testRun, testPkg, testRole, []string{"TestAlpha", "TestAlpha"})

	cases := []struct {
		name   string
		args   []string
		want   string
		opener bool
	}{
		{"bad usage", []string{"-run", testRun}, "usage:", false},
		{"missing role flag", []string{"-run", testRun, goodFile, filepath.Join(dir, "p0"), "1", absent(t), testPkg}, "usage:", false},
		{"zero shards", []string{"-run", testRun, "-role", testRole, goodFile, filepath.Join(dir, "p1"), "0", absent(t), testPkg}, "not a positive integer", false},
		{"non-numeric shards", []string{"-run", testRun, "-role", testRole, goodFile, filepath.Join(dir, "p2"), "abc", absent(t), testPkg}, "not a number", false},
		{"more shards than tests", []string{"-run", testRun, "-role", testRole, goodFile, filepath.Join(dir, "p3"), "3", absent(t), testPkg}, "cannot fill 3 non-empty shards", false},
		{"unsafe name", []string{"-run", testRun, "-role", testRole, badNameFile, filepath.Join(dir, "p4"), "1", absent(t), testPkg}, "cannot be represented safely", false},
		{"empty list", []string{"-run", testRun, "-role", testRole, emptyFile, filepath.Join(dir, "p5"), "1", absent(t), testPkg}, "no top-level tests discovered", false},
		{"wrong run token", []string{"-run", "2049:999", "-role", testRole, goodFile, filepath.Join(dir, "p6"), "1", absent(t), testPkg}, "names run", false},
		{"wrong package", []string{"-run", testRun, "-role", testRole, goodFile, filepath.Join(dir, "p7"), "1", absent(t), "./internal/other"}, "names package", false},
		{"wrong role", []string{"-run", testRun, "-role", testRole, wrongRole, filepath.Join(dir, "p8"), "1", absent(t), testPkg}, "names role", false},
		{"duplicate name", []string{"-run", testRun, "-role", testRole, dupFile, filepath.Join(dir, "p9"), "1", absent(t), testPkg}, "duplicate test assignment", false},
		{"directory as weights", []string{"-run", testRun, "-role", testRole, goodFile, filepath.Join(dir, "p10"), "1", dir, testPkg}, "it is a folder, not a regular file", true},
		{"/dev/null as weights, a device", []string{"-run", testRun, "-role", testRole, goodFile, filepath.Join(dir, "p11"), "1", "/dev/null", testPkg}, "not a regular file", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.opener {
				openertest.Need(t)
			}
			var out, errBuf bytes.Buffer
			if rc := Main(tc.args, &out, &errBuf); rc == 0 || !strings.Contains(errBuf.String(), tc.want) {
				t.Fatalf("rc=%d stderr=%q; want non-zero containing %q", rc, errBuf.String(), tc.want)
			}
		})
	}
}

func TestPlanReadBackValidationRefusesPostWriteTampering(t *testing.T) {
	openertest.Need(t)
	names := []string{"TestAlpha", "TestBravo", "TestCharlie", "TestDelta"}
	cases := []struct {
		name  string
		fault func(t *testing.T, planDir string)
		want  string
	}{
		{
			name: "duplicate assignment across shards",
			fault: func(t *testing.T, planDir string) {
				sh0, err := endline.ReadFile(filepath.Join(planDir, "0.tests"), testRun, testPkg, "shard-0.tests")
				if err != nil {
					t.Fatal(err)
				}
				sh1, err := endline.ReadFile(filepath.Join(planDir, "1.tests"), testRun, testPkg, "shard-1.tests")
				if err != nil {
					t.Fatal(err)
				}
				sh1 = append(sh1, sh0[0])
				p1 := filepath.Join(planDir, "1.tests")
				if err := os.Remove(p1); err != nil {
					t.Fatal(err)
				}
				if _, err := endline.WriteFile(p1, testRun, testPkg, "shard-1.tests", sh1); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(planDir, "1.regex"), []byte(regexLine(sh1)), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "shard 1 could not be read back as written",
		},
		{
			name: "omitted test from shard",
			fault: func(t *testing.T, planDir string) {
				sh0, err := endline.ReadFile(filepath.Join(planDir, "0.tests"), testRun, testPkg, "shard-0.tests")
				if err != nil {
					t.Fatal(err)
				}
				sh0 = sh0[1:]
				p0 := filepath.Join(planDir, "0.tests")
				if err := os.Remove(p0); err != nil {
					t.Fatal(err)
				}
				if _, err := endline.WriteFile(p0, testRun, testPkg, "shard-0.tests", sh0); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(planDir, "0.regex"), []byte(regexLine(sh0)), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "shard 0 could not be read back as written",
		},
		{
			name: "mismatched regex file",
			fault: func(t *testing.T, planDir string) {
				if err := os.WriteFile(filepath.Join(planDir, "0.regex"), []byte("^(TestWrong)$\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "shard 0 regex could not be read back as written",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			testsFile := writeList(t, filepath.Join(dir, "stay.tests"), testRun, testPkg, testRole, names)
			planDir := filepath.Join(dir, "plan")
			faultAfterWrite = func(pd string) { tc.fault(t, pd) }
			t.Cleanup(func() { faultAfterWrite = nil })
			var out, errBuf bytes.Buffer
			if rc := Main([]string{"-run", testRun, "-role", testRole, testsFile, planDir, "2", absent(t), testPkg}, &out, &errBuf); rc == 0 || out.Len() != 0 || !strings.Contains(errBuf.String(), tc.want) {
				t.Fatalf("rc=%d stdout=%q stderr=%q; want non-zero, no ref, containing %q", rc, out.String(), errBuf.String(), tc.want)
			}
			if _, err := os.Lstat(filepath.Join(planDir, "manifest")); err == nil {
				t.Fatal("a plan refused at its read-back wrote its manifest")
			}
		})
	}
}
