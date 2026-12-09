package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	pkgA    = "example.invalid/m/a"
	pkgNone = "example.invalid/m/none"
)

func fakeTest2json(pkg string, b []byte) ([]byte, error) {
	var out strings.Builder
	ev := func(action, test string) {
		e, _ := json.Marshal(event{Action: action, Package: pkg, Test: test})
		out.Write(e)
		out.WriteByte('\n')
	}
	ev("start", "")
	for _, l := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(l, "=== RUN "):
			ev("run", strings.TrimPrefix(l, "=== RUN "))
		case strings.HasPrefix(l, "--- PASS: "):
			ev("pass", strings.TrimPrefix(l, "--- PASS: "))
		case strings.HasPrefix(l, "--- FAIL: "):
			ev("fail", strings.TrimPrefix(l, "--- FAIL: "))
		case l == "PASS":
			ev("pass", "")
		case l == "FAIL":
			ev("fail", "")
		}
	}
	return []byte(out.String()), nil
}

func frame(name, kind, pkg string, rc int, body string) string {
	sum := sha256.Sum256([]byte(body))
	return fmt.Sprintf("NATIVE_PART %s %s %s rc=%d bytes=%d sha256=%s\n%s\nNATIVE_PART_END %s\n", name, kind, pkg, rc, len(body), hex.EncodeToString(sum[:]), body, name)
}

func ran(tests ...string) string {
	var b strings.Builder
	for _, t := range tests {
		fmt.Fprintf(&b, "=== RUN %s\n--- PASS: %s\n", t, t)
	}
	b.WriteString("PASS\n")
	return b.String()
}

var plan = []planRow{
	{pkgA, "a", "a.test.exe", "^(TestAlpha)$"},
	{pkgNone, "none", "-", "-"},
}

var (
	whole1  = []partRow{{"p1", pkgA, nil}}
	sharded = []partRow{{"h1-0", pkgA, []string{"TestAlphaBeta"}}, {"h1-1", pkgA, []string{"TestGamma"}}}
)

var omitAlpha = omission{pkgA: {"TestAlpha": "needs go: it builds a helper"}}

const listing = "TestAlpha\nTestAlphaBeta\nTestGamma\nok\n"

func TestARunWholeMinusTheNamedListReconciles(t *testing.T) {
	raw := "go version go1.27.3 linux/amd64, built here for windows/amd64\n" +
		frame("l1", "list", pkgA, 0, listing) +
		frame("h1-0", "run", pkgA, 0, ran("TestAlphaBeta")) +
		frame("h1-1", "run", pkgA, 0, ran("TestGamma")) +
		"NATIVE_EXIT=0\n"
	out, err := convert(plan, sharded, omitAlpha, []byte(raw), fakeTest2json)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"go version go1.27.3 linux/amd64, built here for windows/amd64\n",
		`{"Action":"start","Package":"` + pkgNone + `"}`,
		`{"Action":"skip","Package":"` + pkgNone + `"}`,
		`{"Action":"run","Package":"` + pkgA + `","Test":"TestAlphaBeta"}`,
		"NATIVE_EXIT=0\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the log lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "NATIVE_PART") || strings.Contains(s, `"Test":"TestAlpha"}`) {
		t.Errorf("a frame or the omitted test is in the log:\n%s", s)
	}
}

func TestAPackageOmittedWholeIsSaidAndNeverRun(t *testing.T) {
	const pkgW = "example.invalid/m/whole"
	whole := append(append([]planRow{}, plan...), planRow{pkgW, "whole", "whole.test.exe", "*"})
	omit := omission{pkgA: omitAlpha[pkgA], pkgW: {"TestW": "needs go"}}
	raw := frame("l1", "list", pkgA, 0, listing) + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma"))
	out, err := convert(whole, whole1, omit, []byte(raw), fakeTest2json)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`{"Action":"start","Package":"` + pkgW + `"}`,
		pkgW + `\t[every test is on the omission list]\n"}`,
		`{"Action":"skip","Package":"` + pkgW + `"}`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the log lacks %q:\n%s", want, out)
		}
	}
	if _, err := convert(whole, whole1, omit, []byte(raw+frame("w1", "list", pkgW, 0, "TestW\n")), fakeTest2json); err == nil || !strings.Contains(err.Error(), "which the plan does not run") {
		t.Fatalf("a package omitted whole that was listed: %v", err)
	}
}

func TestWhatDoesNotReconcileIsRefused(t *testing.T) {
	list := frame("l1", "list", pkgA, 0, listing)
	for _, tc := range []struct {
		name string
		omit omission
		raw  string
		want string
	}{
		{"the sibling dropped", omitAlpha, list + frame("p1", "run", pkgA, 0, ran("TestGamma")), "TestAlphaBeta was dealt to part p1, which ended 0, and did not run"},
		{"a misspelled omission", omission{pkgA: {"TestAlpa": "x"}}, list + frame("p1", "run", pkgA, 0, ran("TestAlpha", "TestAlphaBeta", "TestGamma")), "TestAlpa is on the omission list and not in its listing"},
		{"the omitted test ran", omitAlpha, list + frame("p1", "run", pkgA, 0, ran("TestAlpha", "TestAlphaBeta", "TestGamma")), "TestAlpha is on the omission list and ran"},
		{"a missing part", omitAlpha, list, "part p1 of " + pkgA + " did not come back"},
		{"a part the plan does not deal", omitAlpha, list + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")) + frame("p9", "run", pkgA, 0, ran()), "p9 of " + pkgA + " is not a part the plan deals it"},
		{"a line beside the frames", omitAlpha, list + `{"Action":"pass","Package":"` + pkgA + `","Test":"TestAlphaBeta"}` + "\n" + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")), "is not one of the run's own records"},
		{"a missing listing", omitAlpha, frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")), "runs before its package's listing"},
		{"a test that is not listed", omitAlpha, list + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma", "TestDelta")), "TestDelta ran and is not in its listing"},
		{"one test in two parts", omitAlpha, list + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")) + frame("p1b", "run", pkgA, 0, ran("TestGamma")), "is not a part the plan deals it"},
		{"a package the plan does not run", omitAlpha, list + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")) + frame("x", "list", pkgNone, 0, ""), "which the plan does not run"},
		{"a failed listing", omitAlpha, frame("l1", "list", pkgA, 1, listing), "the listing of " + pkgA + " ended 1"},
		{"exit 0 with a failing transcript", omitAlpha, list + frame("p1", "run", pkgA, 0, "=== RUN TestGamma\n--- FAIL: TestGamma\nFAIL\n"), "ended 0 and its transcript does not say it passed"},
		{"exit 1 with a passing transcript", omitAlpha, list + frame("p1", "run", pkgA, 1, ran("TestAlphaBeta", "TestGamma")), "ended 1 and its transcript says it passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := convert(plan, whole1, tc.omit, []byte(tc.raw), fakeTest2json)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a refusal saying %q", err, tc.want)
			}
		})
	}
}

func TestAFrameThatIsNotWholeIsRefused(t *testing.T) {
	good := frame("l1", "list", pkgA, 0, listing)
	for _, tc := range []struct{ name, raw, want string }{
		{"cut short", good[:len(good)-10], "cut short"},
		{"another's digest", strings.Replace(good, "TestGamma", "TestGammx", 1), "not the bytes its digest names"},
		{"overrun", strings.Replace(good, "bytes=", "bytes=1", 1), "cut short or overrun"},
		{"a header that is not one", "NATIVE_PART l1 list\n", "not one"},
		{"framed twice", good + good, "framed twice"},
		{"no last line end", "NATIVE_EXIT=0", "line with no end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := convert(plan, whole1, omitAlpha, []byte(tc.raw), fakeTest2json)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a refusal saying %q", err, tc.want)
			}
		})
	}
}

func TestAPartThatStoppedShortIsItsPackagesFail(t *testing.T) {
	raw := frame("l1", "list", pkgA, 0, listing) + frame("p1", "run", pkgA, 2, "=== RUN TestAlphaBeta\npanic: boom\n")
	out, err := convert(plan, whole1, omitAlpha, []byte(raw), fakeTest2json)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(out), `{"Action":"fail","Package":"`+pkgA+`"}`+"\n") {
		t.Errorf("the part's end is not its package's fail:\n%s", out)
	}
}

func TestTheDedicatedPartMayRunATestAgain(t *testing.T) {
	raw := frame("l1", "list", pkgA, 0, listing) + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")) +
		"NATIVE_DEDICATED internal/pluginhost TestWindowsVoiceQualification\n" + frame(dedicatedPart, "run", pkgA, 0, ran("TestGamma"))
	if _, err := convert(plan, whole1, omitAlpha, []byte(raw), fakeTest2json); err != nil {
		t.Fatal(err)
	}
}

func TestTheOmissionListIsReadStrictly(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, body, want string }{
		{"good", "# comment\n" + pkgA + "\tTestAlpha\tneeds go\n", ""},
		{"no reason", pkgA + "\tTestAlpha\t \n", "want PACKAGE<TAB>TEST<TAB>REASON"},
		{"not a test", pkgA + "\tHelperAlpha\tneeds go\n", "want PACKAGE<TAB>TEST<TAB>REASON"},
		{"twice", pkgA + "\tTestAlpha\tx\n" + pkgA + "\tTestAlpha\ty\n", "named twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name)
			if err := os.WriteFile(p, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			o, _, err := readOmissions(p)
			if tc.want == "" {
				if err != nil || o[pkgA]["TestAlpha"] != "needs go" {
					t.Fatalf("%v %v", o, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestStaticTestsAreWhatGoTestRuns(t *testing.T) {
	dir := t.TempDir()
	src := `package a

import "testing"

func TestAlpha(t *testing.T) {}
func TestMain(m *testing.M) {}
func Testlower(t *testing.T) {}
func TestHelper(t *testing.T, n int) {}
func FuzzBeta(f *testing.F) {}
func ExampleSaid() {
	// Output: hi
}
func ExampleSilent() {}
`
	if err := os.WriteFile(filepath.Join(dir, "a_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := staticTests(dir, []string{"a_test.go"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"TestAlpha": true, "FuzzBeta": true, "ExampleSaid": true}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for n := range want {
		if !got[n] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}

	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "b_test.go"), []byte("package b\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := staticTests(other, []string{"b_test.go"}); err != nil || len(got) != 1 || !got["TestMain"] {
		t.Fatalf("TestMain(*testing.T): %v %v", got, err)
	}

	dot := t.TempDir()
	if err := os.WriteFile(filepath.Join(dot, "c_test.go"), []byte("package c\n\nimport . \"testing\"\n\nfunc TestMain(m *M) {}\nfunc TestC(t *T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := staticTests(dot, []string{"c_test.go"}); err != nil || len(got) != 1 || !got["TestC"] {
		t.Fatalf("TestMain(*M), dot-imported: %v %v", got, err)
	}
}

func TestAFailedPartExcusesOnlyItsOwnTests(t *testing.T) {
	plan := []planRow{{pkgA, "a", "a.test.exe", "-"}}
	var parts []partRow
	var list strings.Builder
	for k := 0; k < 4; k++ {
		a, b := fmt.Sprintf("Test%c", 'A'+2*k), fmt.Sprintf("Test%c", 'B'+2*k)
		parts = append(parts, partRow{fmt.Sprintf("h1-%d", k), pkgA, []string{a, b}})
		fmt.Fprintf(&list, "%s\n%s\n", a, b)
	}
	raw := frame("l1", "list", pkgA, 0, list.String())
	for k, p := range parts {
		body := ran(p.tests...)
		if k == 2 {
			body = "=== RUN " + p.tests[0] + "\n--- FAIL: " + p.tests[0] + "\nFAIL\n"
		}
		rc := 0
		if k == 2 {
			rc = 1
		}
		raw += frame(p.name, "run", pkgA, rc, body)
	}
	out, err := convert(plan, parts, omission{}, []byte(raw), fakeTest2json)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `{"Action":"fail","Package":"`+pkgA+`","Test":"TestE"}`) {
		t.Errorf("the failure is not in the log:\n%s", out)
	}
	cut := raw[:strings.Index(raw, "NATIVE_PART h1-3 ")]
	if _, err := convert(plan, parts, omission{}, []byte(cut), fakeTest2json); err == nil || !strings.Contains(err.Error(), "part h1-3 of "+pkgA+" did not come back") {
		t.Fatalf("a missing sibling: %v", err)
	}

	short := strings.Replace(raw, frame("h1-1", "run", pkgA, 0, ran("TestC", "TestD")), frame("h1-1", "run", pkgA, 0, ran("TestC")), 1)
	if _, err := convert(plan, parts, omission{}, []byte(short), fakeTest2json); err == nil || !strings.Contains(err.Error(), "TestD was dealt to part h1-1, which ended 0, and did not run") {
		t.Fatalf("a part that ended 0 short of its tests: %v", err)
	}
}

func TestTheDealIsTheBuildsAndNamedAsTheSuiteNamesIt(t *testing.T) {
	pkgs := []pkg{
		{importPath: "m/none", rel: "none"},
		{importPath: "m/heavy", rel: "heavy", tests: true, static: map[string]bool{"TestD": true, "TestA": true, "TestC": true, "TestB": true, "TestOut": true}},
		{importPath: "m/gone", rel: "gone", tests: true, skip: "*"},
		{importPath: "m/light", rel: "light", tests: true},
	}
	got, err := deal(pkgs, omission{"m/heavy": {"TestOut": "x"}}, " ./heavy ", 3)
	if err != nil {
		t.Fatal(err)
	}
	want := "h1-0\tm/heavy\t^(TestA|TestD)$\nh1-1\tm/heavy\t^(TestB)$\nh1-2\tm/heavy\t^(TestC)$\np2\tm/light\t-\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTheHeavyListIsTheSuites(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "native-suite.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "heavy=${AII_NATIVE_HEAVY:-"+defaultHeavy+"}\n") {
		t.Fatal("test/native-suite.sh's default heavy list is not this one")
	}
}

func TestADealFitsAWindowsCommandLine(t *testing.T) {
	static := map[string]bool{}
	for i := 0; i < 2000; i++ {
		static[fmt.Sprintf("TestANameAsLongAsTheAppsOwnLongestNamesAreWhichIsLong%05d", i)] = true
	}
	pkgs := []pkg{{importPath: "m/heavy", rel: "heavy", tests: true, static: static, skip: "^(TestOut)$"}}
	got, err := deal(pkgs, omission{}, " ./heavy ", 4)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) <= 4 {
		t.Fatalf("%d parts, want more than 4 for %d bytes of names", len(lines), len(got))
	}
	for _, l := range lines {
		f := strings.Split(l, "\t")
		if len(f[2])+len("^(TestOut)$") > maxPatterns {
			t.Errorf("part %s: %d bytes of patterns", f[0], len(f[2]))
		}
		for _, n := range strings.Split(f[2][2:len(f[2])-2], "|") {
			seen[n]++
		}
	}
	for n := range static {
		if seen[n] != 1 {
			t.Fatalf("%s dealt %d times", n, seen[n])
		}
	}
}

func TestADealRefusesWhatNoPartCanFit(t *testing.T) {
	long := "^(" + strings.Repeat("X", maxPatterns) + ")$"
	name := "Test" + strings.Repeat("Y", maxPatterns)
	for _, tc := range []struct {
		name, heavy string
		p           pkg
		want        string
	}{
		{"skip, heavy", " ./heavy ", pkg{importPath: "m/heavy", rel: "heavy", tests: true, static: map[string]bool{"TestA": true}, skip: long}, "m/heavy: its skip pattern"},
		{"skip, whole", " ", pkg{importPath: "m/heavy", rel: "heavy", tests: true, skip: long}, "m/heavy: its skip pattern"},
		{"one name", " ./heavy ", pkg{importPath: "m/heavy", rel: "heavy", tests: true, static: map[string]bool{"TestA": true, name: true}, skip: "-"}, "m/heavy: " + name[:20]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := deal([]pkg{tc.p}, omission{}, tc.heavy, 4); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestReadSumNamesTheBytesRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "omit")
	body := pkgA + "\tTestAlpha\tneeds go\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, sum, err := readOmissions(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body+pkgA+"\tTestGamma\tlater\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if h := sha256.Sum256([]byte(body)); sum != hex.EncodeToString(h[:]) {
		t.Fatalf("sum %s is not of the bytes read", sum)
	}
}

func TestTheQualificationsRecordsAreTheRunsOwn(t *testing.T) {
	raw := frame("l1", "list", pkgA, 0, listing) + frame("p1", "run", pkgA, 0, ran("TestAlphaBeta", "TestGamma")) +
		"NATIVE_QUALIFICATION_REFUSED its folder exists already: x\nNATIVE_QUALIFICATION_NO_RECEIPT in x\n"
	if _, err := convert(plan, whole1, omitAlpha, []byte(raw), fakeTest2json); err != nil {
		t.Fatal(err)
	}
}
