//go:build unix

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"golang.org/x/sys/unix"
)

const runToken = "2049:77"

func call(f func([]string, io.Writer, io.Writer) int, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	rc := f(args, &out, &errb)
	return rc, out.String(), errb.String()
}

func writeFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func rcOf(t *testing.T, dir, name, path string, rc int) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		raw = nil
	}
	return writeFile(t, filepath.Join(dir, name), fmt.Sprintf("%d %x\n", rc, sha256.Sum256(raw)))
}

func list(t *testing.T, dir, name, pkg, role string, names ...string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	sum, err := endline.WriteFile(p, runToken, pkg, role, names)
	if err != nil {
		t.Fatal(err)
	}
	return endline.Ref(p, sum)
}

func refOf(t *testing.T, path string) string {
	t.Helper()
	raw, _ := os.ReadFile(path)
	return endline.Ref(path, fmt.Sprintf("%x", sha256.Sum256(raw)))
}

func pathOf(t *testing.T, ref string) string {
	t.Helper()
	p, _, err := endline.SplitRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiscoverTakesOnlyAListingThatEnded(t *testing.T) {
	dir := t.TempDir()
	raw := writeFile(t, filepath.Join(dir, "raw"), "TestA\nExampleB\nFuzzC\nok  \tfixture\t0.01s\n")
	rc0 := rcOf(t, dir, "rc0", raw, 0)
	out := filepath.Join(dir, "out")
	rc, ref, msg := call(discover, "-run", runToken, "-pkg", "./internal/app", raw, rc0, out)
	if rc != 0 || ref != refOf(t, out)+"\n" {
		t.Fatalf("discover: %d %q %s, want its list's ref", rc, ref, msg)
	}
	if got, _, err := endline.ReadRef(strings.TrimSuffix(ref, "\n"), runToken, "./internal/app", "discovered"); err != nil || !slices.Equal(got, []string{"TestA", "ExampleB", "FuzzC"}) {
		t.Fatalf("discovered %v, %v", got, err)
	}
	empty := writeFile(t, filepath.Join(dir, "empty"), "ok  \tfixture\t0.01s\n")
	if rc, _, msg := call(discover, "-run", runToken, "-pkg", "./internal/app", empty, rcOf(t, dir, "rc-empty", empty, 0), filepath.Join(dir, "out2")); rc != 0 {
		t.Fatalf("discover of an empty listing: %d %s", rc, msg)
	}
	for _, c := range []struct{ name, rc, raw, says string }{
		{"exit missing", filepath.Join(dir, "gone"), raw, "cannot be read"},
		{"a listing that exited 7", rcOf(t, dir, "rc7", raw, 7), raw, "its listing exited 7"},
		{"an exit with no digest", writeFile(t, filepath.Join(dir, "rcx"), "0\n"), raw, "are not a job record"},
		{"a listing cut after its job ended", rcOf(t, dir, "rc-whole", raw, 0), writeFile(t, filepath.Join(dir, "cut"), "TestA\n"), "is not what the job left"},
		{"listing unreadable", rc0, filepath.Join(dir, "no-raw"), "could not discover tests for ./internal/app"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rc, ref, msg := call(discover, "-run", runToken, "-pkg", "./internal/app", c.raw, c.rc, filepath.Join(t.TempDir(), "out"))
			if rc != 1 || ref != "" || !strings.Contains(msg, c.says) {
				t.Fatalf("discover: %d %q %q, want 1 and no ref, saying %q", rc, ref, msg, c.says)
			}
		})
	}
}

func TestSplitTakesOnlyItsOwnLists(t *testing.T) {
	dir := t.TempDir()
	listed := list(t, dir, "listed", "./internal/app", "discovered", "TestJourney", "TestPage", "TestPlain")
	browser := list(t, dir, "browser", "./internal/app", "browser", "TestJourney", "TestPage")
	stay := filepath.Join(dir, "stay")
	rc, out, msg := call(split, "-run", runToken, "-pkg", "./internal/app", listed, browser, stay)
	if rc != 0 || out != "2\n" {
		t.Fatalf("split: %d %q %s", rc, out, msg)
	}
	if got, err := endline.ReadFile(stay, runToken, "./internal/app", "stay"); err != nil || !slices.Equal(got, []string{"TestPlain"}) {
		t.Fatalf("stay %v %v", got, err)
	}
	for _, c := range []struct{ name, listed, browser, says string }{
		{"a browser list that is gone", listed, refOf(t, filepath.Join(dir, "gone")), "could not separate"},
		{"a browser list emptied", listed, refOf(t, writeFile(t, filepath.Join(dir, "emptied"), "")), "has no closing line"},
		{"a browser list of another package", listed, list(t, dir, "other", "./internal/dashboard", "browser", "TestPage"), "names package ./internal/dashboard"},
		{"a discovered list read as the browser list", listed, listed, "names role discovered, not browser"},
		{"a selected test the package did not list", listed, list(t, dir, "stray", "./internal/app", "browser", "TestStray"), "TestStray is not among its tests"},

		{"a browser list by its path", listed, pathOf(t, browser), "is not a ref"},
		{"an empty ref", listed, "", "the ref is empty"},
		{"a discovered list resealed after its ref", resealed(t, list(t, dir, "listed-again", "./internal/app", "discovered", "TestJourney", "TestPage", "TestPlain"), "./internal/app", "discovered", "TestJourney", "TestPage", "TestOther"), browser, "its digest is"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := t.TempDir()
			rc, _, msg := call(split, "-run", runToken, "-pkg", "./internal/app", c.listed, c.browser, filepath.Join(d, "stay"))
			if rc != 1 || !strings.Contains(msg, c.says) {
				t.Fatalf("split: %d %q, want 1 saying %q", rc, msg, c.says)
			}
		})
	}
}

func TestElsewhereSealsOneListAPackage(t *testing.T) {
	dir := t.TempDir()
	app := list(t, dir, "app-listed", "./internal/app", "discovered", "TestJourney", "TestPage", "TestPlain")
	appSel := list(t, dir, "app-browser", "./internal/app", "browser", "TestPage", "TestJourney")
	dash := list(t, dir, "dash-listed", "./internal/dashboard", "discovered", "TestDash", "TestPlain")
	dashSel := list(t, dir, "dash-browser", "./internal/dashboard", "browser", "TestDash")
	none := list(t, dir, "none", "-", "elsewhere")
	refOfCall := func(t *testing.T, args ...string) string {
		t.Helper()
		rc, out, msg := call(elsewhere, args...)
		if rc != 0 || strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
			t.Fatalf("elsewhere: %d %q %s", rc, out, msg)
		}
		return strings.TrimSuffix(out, "\n")
	}
	first := refOfCall(t, "-left", "-run", runToken, "-pkg", "./internal/app", none, app, appSel, filepath.Join(dir, "app-elsewhere"), filepath.Join(dir, "m1"))
	if got, err := endline.ReadFile(filepath.Join(dir, "app-elsewhere"), runToken, "./internal/app", "elsewhere"); err != nil || !slices.Equal(got, []string{"TestPlain"}) {
		t.Fatalf("-left: %v %v", got, err)
	}
	second := refOfCall(t, "-left", "-run", runToken, "-pkg", "./internal/dashboard", first, dash, dashSel, filepath.Join(dir, "dash-elsewhere"), filepath.Join(dir, "m2"))
	refs, err := endline.ReadManifest(second, runToken, "-", "elsewhere")
	if err != nil || len(refs) != 2 || refs[0] != refOf(t, filepath.Join(dir, "app-elsewhere")) || refs[1] != refOf(t, filepath.Join(dir, "dash-elsewhere")) {
		t.Fatalf("the manifest of two packages: %v %v", refs, err)
	}
	moved := refOfCall(t, "-moved", "-run", runToken, "-pkg", "./internal/app", none, app, appSel, filepath.Join(dir, "app-moved"), filepath.Join(dir, "m3"))
	if got, err := endline.ReadFile(filepath.Join(dir, "app-moved"), runToken, "./internal/app", "elsewhere"); err != nil || !slices.Equal(got, []string{"TestPage", "TestJourney"}) {
		t.Fatalf("-moved: %v %v", got, err)
	}
	if refs, err := endline.ReadManifest(moved, runToken, "-", "elsewhere"); err != nil || len(refs) != 1 {
		t.Fatalf("the manifest of one package: %v %v", refs, err)
	}
	for _, c := range []struct {
		name string
		args []string
		rc   int
		says string
	}{
		{"no mode", []string{"-run", runToken, "-pkg", "./internal/app", none, app, appSel}, 2, "usage"},
		{"no package", []string{"-left", "-run", runToken, none, app, appSel}, 2, "usage"},
		{"the lists so far by their path", []string{"-left", "-run", runToken, "-pkg", "./internal/app", pathOf(t, none), app, appSel}, 1, "is not a ref"},
		{"the lists so far of another role", []string{"-left", "-run", runToken, "-pkg", "./internal/app", list(t, dir, "logs", "-", "logs"), app, appSel}, 1, "names role logs, not elsewhere"},
		{"an empty ref", []string{"-left", "-run", runToken, "-pkg", "./internal/app", none, "", appSel}, 1, "the ref is empty"},
		{"a listed list of another package", []string{"-left", "-run", runToken, "-pkg", "./internal/app", none, dash, appSel}, 1, "names package ./internal/dashboard"},
		{"a selection of another run", []string{"-left", "-run", runToken, "-pkg", "./internal/app", none, app, refOf(t, writeFile(t, filepath.Join(dir, "other-run"), strings.Replace(string(mustRead(t, pathOf(t, appSel))), runToken, "9:9", 1)))}, 1, "names run 9:9"},
		{"a selected test the package did not list", []string{"-left", "-run", runToken, "-pkg", "./internal/app", none, app, list(t, dir, "stray", "./internal/app", "browser", "TestStray")}, 1, "TestStray is not among its tests"},
		{"a selection resealed after its ref", []string{"-moved", "-run", runToken, "-pkg", "./internal/app", none, app, resealed(t, list(t, dir, "sel-again", "./internal/app", "browser", "TestPage"), "./internal/app", "browser", "TestPlain")}, 1, "its digest is"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := t.TempDir()
			rc, out, msg := call(elsewhere, append(c.args, filepath.Join(d, "list"), filepath.Join(d, "out"))...)
			if rc != c.rc || out != "" || !strings.Contains(msg, c.says) {
				t.Fatalf("elsewhere: %d %q %q, want %d and no ref, saying %q", rc, out, msg, c.rc, c.says)
			}
		})
	}

	if rc, out, msg := call(elsewhere, "-left", "-run", runToken, "-pkg", "./internal/app", none, app, appSel, filepath.Join(dir, "app-elsewhere"), filepath.Join(dir, "m9")); rc != 1 || out != "" || !strings.Contains(msg, "exists") {
		t.Fatalf("elsewhere over a list that is there: %d %q %q", rc, out, msg)
	}

	var errb strings.Builder
	if rc := elsewhere([]string{"-left", "-run", runToken, "-pkg", "./internal/app", none, app, appSel, filepath.Join(dir, "w-list"), filepath.Join(dir, "w-out")}, failingWriter{}, &errb); rc != 1 || !strings.Contains(errb.String(), "could not be written") {
		t.Fatalf("elsewhere to a writer that refuses its ref: %d %q", rc, errb.String())
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestBrowserPickTakesOnlyASelectionReadWhole(t *testing.T) {
	dir := t.TempDir()
	listed := list(t, dir, "listed", "./internal/app", "discovered", "TestJourney", "TestPage", "TestPlain")
	pick := func(t *testing.T, pkg, listedRef, tests string) (int, string, string, string) {
		t.Helper()
		d := t.TempDir()
		assigned := filepath.Join(d, "assigned")
		rc, out, msg := call(browserPick, "-run", runToken, "-pkg", pkg, "-dir", strings.TrimPrefix(pkg, "./"), listedRef, tests, assigned)
		a, _ := os.ReadFile(assigned)
		return rc, out, msg, string(a)
	}
	empty := list(t, dir, "empty", "./internal/app", "browser")
	if rc, out, msg, a := pick(t, "./internal/app", listed, empty); rc != 0 || out != "none\n" || a != "" {
		t.Fatalf("an empty selection read whole: %d %q %s %q", rc, out, msg, a)
	}
	two := list(t, dir, "two", "./internal/app", "browser", "TestJourney", "TestPage")
	if rc, out, msg, a := pick(t, "./internal/app", listed, two); rc != 0 || out != "2\n" || a != "internal/app TestJourney\ninternal/app TestPage\n" {
		t.Fatalf("a selection with names: %d %q %s %q", rc, out, msg, a)
	}
	whole := list(t, dir, "finder-listed", "./internal/browsertest", "discovered", "TestAllows", "TestFinds")
	wholeTests := filepath.Join(dir, "finder-tests")
	if rc, out, msg, a := pick(t, "./internal/browsertest", whole, wholeTests); rc != 0 || out != "2\n" || a != "internal/browsertest TestAllows\ninternal/browsertest TestFinds\n" {
		t.Fatalf("a package nobody shards: %d %q %s %q", rc, out, msg, a)
	}
	if got, err := endline.ReadFile(wholeTests, runToken, "./internal/browsertest", "browser"); err != nil || len(got) != 2 {
		t.Fatalf("the whole list written for a package nobody shards: %v %v", got, err)
	}
	raw, _ := os.ReadFile(pathOf(t, two))
	for _, c := range []struct{ name, listed, tests, says string }{
		{"a selection removed", listed, refOf(t, filepath.Join(dir, "removed")), "no such file"},
		{"a selection emptied", listed, refOf(t, writeFile(t, filepath.Join(dir, "emptied"), "")), "has no closing line"},
		{"a selection cut", listed, refOf(t, writeFile(t, filepath.Join(dir, "cut"), string(raw[:len(raw)-3]))), "cut short"},
		{"a selection of another run", listed, refOf(t, writeFile(t, filepath.Join(dir, "other-run"), strings.Replace(string(raw), runToken, "9:9", 1))), "names run 9:9"},
		{"a selection of another package", listed, list(t, dir, "other-pkg", "./internal/dashboard", "browser", "TestPage"), "names package ./internal/dashboard"},
		{"a selection of another role", listed, list(t, dir, "other-role", "./internal/app", "stay", "TestPage"), "names role stay"},
		{"a selection resealed after its ref", listed, resealed(t, list(t, dir, "two-again", "./internal/app", "browser", "TestJourney", "TestPage"), "./internal/app", "browser", "TestJourney", "TestPlain"), "its digest is"},
		{"a selection by its path", listed, pathOf(t, two), "is not a ref"},
		{"an empty ref", listed, "", "the ref is empty"},
		{"a discovered list by its path", pathOf(t, listed), two, "is not a ref"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if rc, out, msg, _ := pick(t, "./internal/app", c.listed, c.tests); rc != 1 || out != "" || !strings.Contains(msg, c.says) {
				t.Fatalf("browser-pick: %d %q %q, want 1 and no answer, saying %q", rc, out, msg, c.says)
			}
		})
	}
}

func resealed(t *testing.T, ref, pkg, role string, names ...string) string {
	t.Helper()
	p := pathOf(t, ref)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, err := endline.WriteFile(p, runToken, pkg, role, names); err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestFinderHoldsTheLoopToTheList(t *testing.T) {
	dir := t.TempDir()
	rows := []string{"fixture/internal/app internal/app", "fixture/internal/browsertest internal/browsertest"}
	f := list(t, dir, "finder", "-", "finder", rows...)
	if rc, out, msg := call(finder, "-run", runToken, f); rc != 0 || out != rows[0]+"\n"+rows[1]+"\n" {
		t.Fatalf("finder: %d %q %s", rc, out, msg)
	}
	if rc, out, msg := call(finder, append([]string{"-consumed", "-run", runToken, f}, rows...)...); rc != 0 || out != "" {
		t.Fatalf("finder with the rows the loop read: %d %q %s", rc, out, msg)
	}
	for name, consumed := range map[string][]string{
		"its last row lost":          rows[:1],
		"no row read":                nil,
		"one row in another's place": {rows[0], rows[0]},
		"its rows out of order":      {rows[1], rows[0]},
		"a row read twice":           {rows[0], rows[1], rows[1]},
	} {
		if rc, _, msg := call(finder, append([]string{"-consumed", "-run", runToken, f}, consumed...)...); rc != 1 || !strings.Contains(msg, "not each once in its order") {
			t.Fatalf("finder with %s: %d %q", name, rc, msg)
		}
	}
	empty := refOf(t, writeFile(t, filepath.Join(dir, "empty"), ""))
	if rc, _, msg := call(finder, "-run", runToken, empty); rc != 1 || !strings.Contains(msg, "no closing line") {
		t.Fatalf("finder of an empty file: %d %q", rc, msg)
	}
	bad := list(t, dir, "bad", "-", "finder", "onlyimport")
	if rc, _, msg := call(finder, "-run", runToken, bad); rc != 1 || !strings.Contains(msg, "not an import path and a folder") {
		t.Fatalf("finder of a malformed row: %d %q", rc, msg)
	}
	for _, ref := range []string{"", pathOf(t, f), pathOf(t, f) + "@x"} {
		if rc, out, msg := call(finder, "-run", runToken, ref); rc != 1 || out != "" || !strings.Contains(msg, "ref") {
			t.Fatalf("finder of the ref %q: %d %q %q", ref, rc, out, msg)
		}
	}
	if rc, _, _ := call(finder, "-run", runToken, f, rows[0]); rc != 2 {
		t.Fatal("finder given rows without -consumed: want 2")
	}
}

func TestPackagesNamesOnlyTheRunnersScopes(t *testing.T) {
	if rc, out, _ := call(packagesCall); rc != 0 || strings.Count(out, "\n") != len(shardedPackages) || !strings.HasPrefix(out, "./internal/app\n") {
		t.Fatalf("packages: %d %q", rc, out)
	}
	if rc, out, _ := call(packagesCall, "store"); rc != 0 || out != "./internal/store\n" {
		t.Fatalf("packages store: %d %q", rc, out)
	}
	if rc, _, msg := call(packagesCall, "nonesuch"); rc != 1 || !strings.Contains(msg, "unknown scope: nonesuch") {
		t.Fatalf("packages nonesuch: %d %q", rc, msg)
	}
}

func TestRestRunsItsOwnGoList(t *testing.T) {
	dir := t.TempDir()
	stand := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := stand("go", `if [ "$2" = ./... ]; then printf 'fixture/internal/app\nfixture/internal/browsertest\nfixture/internal/other\n'; exit 0; fi
shift; for p in "$@"; do echo "fixture/${p#./}"; done
`)
	f := list(t, dir, "finder", "-", "finder", "fixture/internal/browsertest internal/browsertest")
	if rc, out, msg := call(rest, "-go", good, "-run", runToken, f); rc != 0 || out != "fixture/internal/other\n" {
		t.Fatalf("rest: %d %q %s", rc, out, msg)
	}
	failing := stand("go-fails", "exit 1\n")
	if rc, _, msg := call(rest, "-go", failing, "-run", runToken, f); rc != 1 || !strings.Contains(msg, "could not list repository packages: go list exited 1") {
		t.Fatalf("rest with a failed go list: %d %q", rc, msg)
	}
	short := stand("go-short", `if [ "$2" = ./... ]; then echo fixture/internal/other; exit 0; fi
[ "$2" = ./internal/store ] && exit 0
echo "fixture/${2#./}"
`)
	if rc, _, msg := call(rest, "-go", short, "-run", runToken, f); rc != 1 || !strings.Contains(msg, "could not resolve ./internal/store: go list named 0 packages") {
		t.Fatalf("rest with a sharded package unresolved: %d %q", rc, msg)
	}
	if rc, _, msg := call(rest, "-go", good, "-run", runToken, refOf(t, writeFile(t, filepath.Join(dir, "cut"), "x\n"))); rc != 1 || !strings.Contains(msg, "browser finder") {
		t.Fatalf("rest with a finder list cut: %d %q", rc, msg)
	}
	if rc, out, msg := call(rest, "-go", good, "-run", runToken, pathOf(t, f)); rc != 1 || out != "" || !strings.Contains(msg, "is not a ref") {
		t.Fatalf("rest with the finder list by its path: %d %q %q", rc, out, msg)
	}
	none := stand("go-none", `if [ "$2" = ./... ]; then echo fixture/internal/app; exit 0; fi
shift; for p in "$@"; do echo "fixture/${p#./}"; done
`)
	if rc, _, msg := call(rest, "-go", none, "-run", runToken, f); rc != 1 || !strings.Contains(msg, "remaining-package scope is empty") {
		t.Fatalf("rest with nothing left: %d %q", rc, msg)
	}
}

func TestImportPathAnswersOnePathThatGoListNamed(t *testing.T) {
	dir := t.TempDir()
	stand := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := stand("go", `case "$*" in
  "list -tags acceptance -f {{.ImportPath}} ./test/acceptance"|"list -race -gcflags=x=-race=false -tags acceptance -f {{.ImportPath}} ./test/acceptance") ;;
  *) echo "asked: $*" >&2; exit 9 ;;
esac
echo github.com/fixture/mod/test/acceptance
`)
	if rc, out, msg := call(importPath, "-go", good, "-tags", "acceptance", "./test/acceptance"); rc != 0 || out != "github.com/fixture/mod/test/acceptance\n" {
		t.Fatalf("importpath: %d %q %s", rc, out, msg)
	}

	if rc, out, msg := call(importPath, "-go", good, "-tags", "acceptance", "./test/acceptance", "-race", "-gcflags=x=-race=false"); rc != 0 || out != "github.com/fixture/mod/test/acceptance\n" {
		t.Fatalf("importpath with the build flags: %d %q %s", rc, out, msg)
	}
	for _, c := range []struct{ name, body, msg string }{
		{"a go list that fails", "echo 'go: build constraints exclude all Go files' >&2\nexit 1\n", "go list exited 1"},
		{"an empty answer", "exit 0\n", "not one import path of it"},
		{"two lines", "printf 'a/test/acceptance\\nb/test/acceptance\\n'\n", "not one import path of it"},
		{"a space in the answer", "echo 'a b/test/acceptance'\n", "not one import path of it"},
		{"another package's path", "echo github.com/fixture/mod/test/other\n", "not one import path of it"},
	} {
		bin := stand("go-"+strings.ReplaceAll(c.name, " ", "-"), c.body)
		if rc, out, msg := call(importPath, "-go", bin, "-tags", "acceptance", "./test/acceptance"); rc != 1 || out != "" || !strings.Contains(msg, c.msg) {
			t.Fatalf("importpath with %s: %d %q %q, want 1 saying %q", c.name, rc, out, msg, c.msg)
		}
	}
	defer func(d time.Duration) { listWaitDelay = d }(listWaitDelay)
	listWaitDelay = 200 * time.Millisecond
	holder := stand("go-holder", "(sleep 30) &\necho github.com/fixture/mod/test/acceptance\n")
	start := time.Now()
	if rc, _, msg := call(importPath, "-go", holder, "-tags", "acceptance", "./test/acceptance"); rc != 1 || time.Since(start) > 10*time.Second || !strings.Contains(msg, "stayed open 200ms after it exited") {
		t.Fatalf("importpath with a descendant holding go list's output: %d after %v, %q", rc, time.Since(start), msg)
	}
	for _, args := range [][]string{{"-go", good, "-tags", "acceptance"}, {"-go", good, "-tags", "", "./test/acceptance"}, {"-tags", "acceptance", "-go", good, "./test/acceptance"}} {
		if rc, _, _ := call(importPath, args...); rc != 2 {
			t.Fatalf("importpath %v: %d, want the usage refusal, 2", args, rc)
		}
	}
}

func TestRestFailsWhenALaterPackageCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	goBin := filepath.Join(dir, "go")
	if err := os.WriteFile(goBin, []byte(`#!/bin/sh
if [ "$2" = ./... ]; then printf 'fixture/internal/app\nfixture/internal/one\nfixture/internal/two\n'; exit 0; fi
shift; for p in "$@"; do echo "fixture/${p#./}"; done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	f := list(t, dir, "finder", "-", "finder")
	var errb strings.Builder
	w := &firstLineOnly{}
	if rc := rest([]string{"-go", goBin, "-run", runToken, f}, w, &errb); rc != 1 || !strings.Contains(errb.String(), "could not be written") {
		t.Fatalf("rest with its second line refused: %d %q", rc, errb.String())
	}
	if w.got != "fixture/internal/one\n" {
		t.Fatalf("rest delivered %q before the refusal, want its first package", w.got)
	}
	var out strings.Builder
	if rc := rest([]string{"-go", goBin, "-run", runToken, f}, &out, &errb); rc != 0 || out.String() != "fixture/internal/one\nfixture/internal/two\n" {
		t.Fatalf("rest with its output taken: %d %q", rc, out.String())
	}
}

func TestTheListsFailWhenTheyCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	f := list(t, dir, "finder", "-", "finder", "fixture/internal/browsertest internal/browsertest", "fixture/internal/app internal/app")
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.invalid/fixture\n")
	for _, c := range []struct {
		name string
		w    func() io.Writer
		call func(w io.Writer, errb io.Writer) int
	}{
		{"finder's second row", func() io.Writer { return &firstLineOnly{} }, func(w, errb io.Writer) int {
			return finder([]string{"-run", runToken, f}, w, errb)
		}},
		{"the sharded packages' second line", func() io.Writer { return &firstLineOnly{} }, func(w, errb io.Writer) int {
			return packagesCall(nil, w, errb)
		}},
		{"one scope's package", func() io.Writer { return failingWriter{} }, func(w, errb io.Writer) int {
			return packagesCall([]string{"app"}, w, errb)
		}},
		{"module's answer", func() io.Writer { return failingWriter{} }, func(w, errb io.Writer) int {
			return moduleCall([]string{dir}, w, errb)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var errb strings.Builder
			if rc := c.call(c.w(), &errb); rc != 1 || !strings.Contains(errb.String(), "could not be written") {
				t.Fatalf("%s refused: %d %q", c.name, rc, errb.String())
			}
		})
	}
	if rc, out, msg := call(finder, "-run", runToken, f); rc != 0 || out != "fixture/internal/browsertest internal/browsertest\nfixture/internal/app internal/app\n" {
		t.Fatalf("finder, its rows taken: %d %q %s", rc, out, msg)
	}
	if rc, out, _ := call(packagesCall); rc != 0 || out != strings.Join(shardedPackages, "\n")+"\n" {
		t.Fatalf("packages, its lines taken: %d %q", rc, out)
	}
	if rc, out, _ := call(moduleCall, dir); rc != 0 || out != "fixture\n" {
		t.Fatalf("module, its answer taken: %d %q", rc, out)
	}
}

func TestRestRefusesAFinderRowThatFinderRefuses(t *testing.T) {
	dir := t.TempDir()
	goBin := filepath.Join(dir, "go")
	writeFile(t, goBin, "#!/bin/sh\nif [ \"$2\" = ./... ]; then echo fixture/internal/other; exit 0; fi\nshift; for p in \"$@\"; do echo \"fixture/${p#./}\"; done\n")
	if err := os.Chmod(goBin, 0o755); err != nil {
		t.Fatal(err)
	}
	f := list(t, dir, "finder", "-", "finder", "fixture/internal/browsertest")
	if rc, out, msg := call(rest, "-go", goBin, "-run", runToken, f); rc != 1 || out != "" || !strings.Contains(msg, "is not an import path and a folder") {
		t.Fatalf("rest with a finder row of one field: %d %q %q", rc, out, msg)
	}
}

func TestNeedRefusesAStatThatFailedForAnotherReason(t *testing.T) {
	fixture := t.TempDir()
	writeFile(t, filepath.Join(fixture, "go.mod"), "module example.invalid/fixture\n")
	writeFile(t, filepath.Join(fixture, "test"), "not a folder\n")
	if rc, _, msg := call(need, fixture, "browserscope"); rc != 1 || !strings.Contains(msg, "cannot read") {
		t.Fatalf("need browserscope under a file: %d %q", rc, msg)
	}
	empty := t.TempDir()
	writeFile(t, filepath.Join(empty, "go.mod"), "module example.invalid/fixture\n")
	if rc, _, msg := call(need, empty, "browserscope"); rc != 3 {
		t.Fatalf("need browserscope in a fixture without it: %d %q", rc, msg)
	}
}

type firstLineOnly struct{ got string }

func (w *firstLineOnly) Write(p []byte) (int, error) {
	n := len(p)
	if i := bytes.IndexByte(p, '\n'); i >= 0 {
		n = i + 1
	}
	w.got += string(p[:n])
	return n, nil
}

func TestNeedFailsAMissingListOnlyInItsOwnRepository(t *testing.T) {
	own, fixture := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(own, "go.mod"), "module github.com/aiii-dot-id/aii-os\n\ngo 1.27\n")
	writeFile(t, filepath.Join(fixture, "go.mod"), "module example.invalid/fixture\n")
	if rc, out, _ := call(moduleCall, own); rc != 0 || out != "own\n" {
		t.Fatalf("module of its own: %d %q", rc, out)
	}
	if rc, out, _ := call(moduleCall, fixture); rc != 0 || out != "fixture\n" {
		t.Fatalf("module of a fixture: %d %q", rc, out)
	}
	if rc, _, msg := call(need, own, "browserscope"); rc != 1 || !strings.Contains(msg, "test/browserscope is missing from the repository") {
		t.Fatalf("need in its own repository: %d %q", rc, msg)
	}
	if rc, _, msg := call(need, own, "release_critical"); rc != 1 || !strings.Contains(msg, "test/release_critical.txt is missing") {
		t.Fatalf("need in its own repository: %d %q", rc, msg)
	}
	if rc, _, _ := call(need, fixture, "browserscope"); rc != 3 {
		t.Fatalf("need in a fixture: %d, want 3", rc)
	}

	if rc, _, msg := call(need, own, "acceptance"); rc != 1 || !strings.Contains(msg, "test/acceptance is missing from the repository") {
		t.Fatalf("need acceptance in its own repository: %d %q", rc, msg)
	}
	if rc, _, _ := call(need, fixture, "acceptance"); rc != 3 {
		t.Fatalf("need acceptance in a fixture: %d, want 3", rc)
	}
	if err := os.MkdirAll(filepath.Join(own, "test", "acceptance"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rc, _, msg := call(need, own, "acceptance"); rc != 0 {
		t.Fatalf("need acceptance with the folder there: %d %q", rc, msg)
	}

	for _, root := range []string{own, fixture} {
		if err := os.MkdirAll(filepath.Join(root, "test"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mkfifo(filepath.Join(root, "test", "release_critical.txt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if rc, _, msg := call(need, root, "release_critical"); rc != 1 || !strings.Contains(msg, "cannot read "+filepath.Join(root, "test", "release_critical.txt")) || !strings.Contains(msg, "a named pipe, not a regular file") {
			t.Fatalf("need with a FIFO for the release list: %d %q", rc, msg)
		}
	}
	if err := os.MkdirAll(filepath.Join(own, "test", "browserscope"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rc, _, msg := call(need, own, "browserscope"); rc != 0 {
		t.Fatalf("need with browserscope beside it: %d %q", rc, msg)
	}

	if err := os.Remove(filepath.Join(own, "test", "release_critical.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(own, "go.mod"), 0); err == nil && os.Geteuid() != 0 {
		if rc, _, msg := call(need, own, "release_critical"); rc != 1 || !strings.Contains(msg, "cannot read "+filepath.Join(own, "go.mod")) {
			t.Fatalf("need with an unreadable go.mod: %d %q", rc, msg)
		}
	}
}

func TestSealKeepsTheClosingLine(t *testing.T) {
	dir := t.TempDir()
	e := filepath.Join(dir, "none")
	rc, ref, msg := call(seal, "-run", runToken, "-pkg", "-", "-role", "finder", e)
	if rc != 0 || ref != refOf(t, e)+"\n" {
		t.Fatalf("seal of no name: %d %q %s, want its ref", rc, ref, msg)
	}
	if got, _, err := endline.ReadRef(strings.TrimSuffix(ref, "\n"), runToken, "-", "finder"); err != nil || len(got) != 0 {
		t.Fatalf("the empty list reads %v, %v", got, err)
	}
	if rc, _, _ := call(seal, "-run", runToken, "-pkg", "-", "-role", "finder", e); rc != 1 {
		t.Fatalf("seal wrote over a list that exists")
	}
	l := filepath.Join(dir, "logs")
	if rc, _, msg := call(seal, "-run", runToken, "-pkg", "-", "-role", "logs", l, "/a/0.log", "/b/1.log"); rc != 0 {
		t.Fatalf("seal: %d %s", rc, msg)
	}
	if got, err := endline.ReadFile(l, runToken, "-", "logs"); err != nil || strings.Join(got, " ") != "/a/0.log /b/1.log" {
		t.Fatalf("the sealed list reads %v, %v", got, err)
	}
	if rc, _, _ := call(seal, "-run", runToken, "-pkg", "-", "-role", "logs", filepath.Join(dir, "bad"), "#not a name"); rc != 1 {
		t.Fatalf("seal took a name a list cannot hold")
	}
	twice := filepath.Join(dir, "twice")
	if rc, _, msg := call(seal, "-distinct", "-run", runToken, "-pkg", "-", "-role", "logs", twice, "/a/0.log", "/b/1.log", "/a/0.log"); rc != 1 || !strings.Contains(msg, "would name /a/0.log twice") {
		t.Fatalf("seal -distinct of a doubled name: %d %q", rc, msg)
	}
	if _, err := os.Lstat(twice); err == nil {
		t.Fatal("seal -distinct wrote the list it refused")
	}
	short := filepath.Join(dir, "short")
	if rc, _, msg := call(seal, "-distinct", "-count", "3", "-run", runToken, "-pkg", "-", "-role", "logs", short, "/a/0.log", "/b/1.log"); rc != 1 || !strings.Contains(msg, "would name 2, not 3") {
		t.Fatalf("seal -count of a list one short: %d %q", rc, msg)
	}
	if _, err := os.Lstat(short); err == nil {
		t.Fatal("seal -count wrote the list it refused")
	}
	if rc, _, msg := call(seal, "-distinct", "-count", "2", "-run", runToken, "-pkg", "-", "-role", "logs", twice, "/a/0.log", "/b/1.log"); rc != 0 {
		t.Fatalf("seal -distinct -count of distinct names: %d %s", rc, msg)
	}
	if rc, _, _ := call(seal, "-count", "x", "-run", runToken, "-pkg", "-", "-role", "logs", short); rc != 2 {
		t.Fatal("seal -count of a word: want 2")
	}
	if rc, _, _ := call(seal, "-run", runToken, "-pkg", "-", "-role", "logs"); rc != 2 {
		t.Fatalf("seal with no list: want 2")
	}
}

func TestRestDoesNotWaitOnAListingsDescendant(t *testing.T) {
	dir := t.TempDir()
	holder := filepath.Join(dir, "go")
	if err := os.WriteFile(holder, []byte("#!/bin/sh\n(sleep 30) &\necho fixture/internal/other\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := list(t, dir, "finder", "-", "finder")
	defer func(d time.Duration) { listWaitDelay = d }(listWaitDelay)
	listWaitDelay = 200 * time.Millisecond
	start := time.Now()
	rc, _, msg := call(rest, "-go", holder, "-run", runToken, f)
	if rc != 1 || time.Since(start) > 10*time.Second || !strings.Contains(msg, "could not list repository packages: go list's output stayed open 200ms after it exited") {
		t.Fatalf("rest with a listing's descendant holding its output: %d after %v, %q", rc, time.Since(start), msg)
	}
	failing := filepath.Join(dir, "failing-go")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\necho 'go: cannot start' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rc, _, msg = call(rest, "-go", failing, "-run", runToken, f)
	if rc != 1 || !strings.Contains(msg, "could not list repository packages: go list exited 1") || strings.Contains(msg, "stayed open") {
		t.Fatalf("rest with a listing that failed at once: %d %q, want its own exit and not the wait", rc, msg)
	}
}

func TestProducedTakesOnlyWhatItsProducerNamed(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "browser out")
	ref := list(t, dir, "browser out", "./internal/app", "browser", "TestPage")
	sum := strings.TrimPrefix(ref, out+"@")
	log := filepath.Join(dir, "browser.log")
	producer := func(t *testing.T, body string, rc int) {
		t.Helper()
		writeFile(t, log, body)
		writeFile(t, log+".rc", fmt.Sprintf("%d %x\n", rc, sha256.Sum256([]byte(body))))
	}
	ask := func(pkg, role string) (int, string, string) {
		return call(produced, "-run", runToken, "-pkg", pkg, "-role", role, log, out)
	}
	producer(t, "go: building\n"+out+" "+sum+"\n", 0)
	if rc, got, msg := ask("./internal/app", "browser"); rc != 0 || got != ref+"\n" {
		t.Fatalf("produced: %d %q %s, want %q", rc, got, msg, ref)
	}
	listed := list(t, dir, "listed", "./internal/app", "discovered", "TestPage", "TestPlain")
	for _, c := range []struct {
		name, body string
		rc         int
		pkg, role  string
		says       string
	}{
		{"a producer that exited 1 with a valid trailer", out + " " + sum + "\n", 1, "./internal/app", "browser", "its producer exited 1"},
		{"a trailer naming another path", filepath.Join(dir, "other") + " " + sum + "\n", 0, "./internal/app", "browser", "is not " + out + " and its digest"},
		{"a trailer that is not the last line", out + " " + sum + "\nmore\n", 0, "./internal/app", "browser", "is not " + out + " and its digest"},
		{"a trailer without its newline", out + " " + sum, 0, "./internal/app", "browser", "does not end with a line"},
		{"a trailer with a short digest", out + " " + sum[:63] + "\n", 0, "./internal/app", "browser", "is not " + out + " and its digest"},
		{"an output changed after its producer ended", out + " " + strings.Repeat("0", 64) + "\n", 0, "./internal/app", "browser", "its digest is"},
		{"a list of another package", out + " " + sum + "\n", 0, "./internal/dashboard", "browser", "names package ./internal/app"},
		{"a list of another role", out + " " + sum + "\n", 0, "-", "finder", "names package ./internal/app"},
		{"a list of another role, the same package", out + " " + sum + "\n", 0, "./internal/app", "stay", "names role browser, not stay"},
	} {
		t.Run(c.name, func(t *testing.T) {
			producer(t, c.body, c.rc)
			if rc, got, msg := ask(c.pkg, c.role); rc != 1 || got != "" || !strings.Contains(msg, c.says) {
				t.Fatalf("produced: %d %q %q, want 1 and no ref, saying %q", rc, got, msg, c.says)
			}
		})
	}
	t.Run("a log changed after its record", func(t *testing.T) {
		producer(t, out+" "+sum+"\n", 0)
		writeFile(t, log, "go: building\n"+out+" "+sum+"\n")
		if rc, got, msg := ask("./internal/app", "browser"); rc != 1 || got != "" || !strings.Contains(msg, "is not what the job left") {
			t.Fatalf("produced: %d %q %q", rc, got, msg)
		}
	})
	t.Run("no record", func(t *testing.T) {
		producer(t, out+" "+sum+"\n", 0)
		os.Remove(log + ".rc")
		if rc, got, _ := ask("./internal/app", "browser"); rc != 1 || got != "" {
			t.Fatalf("produced with no record: %d %q", rc, got)
		}
	})

	t.Run("the ref read for another package", func(t *testing.T) {
		d := t.TempDir()
		other := list(t, d, "listed", "./internal/dashboard", "discovered", "TestPage")
		rc, got, msg := call(browserPick, "-run", runToken, "-pkg", "./internal/dashboard", "-dir", "internal/dashboard", other, ref, filepath.Join(d, "a"))
		if rc != 1 || got != "" || !strings.Contains(msg, "names package ./internal/app") {
			t.Fatalf("browser-pick of app's selection for dashboard: %d %q %q", rc, got, msg)
		}
	})
	if rc, got, msg := call(browserPick, "-run", runToken, "-pkg", "./internal/app", "-dir", "internal/app", listed, ref, filepath.Join(dir, "a")); rc != 0 || got != "1\n" {
		t.Fatalf("browser-pick of the produced selection: %d %q %s", rc, got, msg)
	}
	if rc, _, _ := call(produced, "-run", runToken, "-pkg", "./internal/app", log, out); rc != 2 {
		t.Fatal("produced with no -role: want 2")
	}
}

func TestTheCountsFailWhenTheyCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	listed := list(t, dir, "listed", "./internal/app", "discovered", "TestPage", "TestPlain")
	empty := list(t, dir, "empty", "./internal/app", "browser")
	one := list(t, dir, "one", "./internal/app", "browser", "TestPage")
	for _, c := range []struct {
		name string
		call func(d string, w io.Writer, errb io.Writer) int
	}{
		{"split's count", func(d string, w, errb io.Writer) int {
			return split([]string{"-run", runToken, "-pkg", "./internal/app", listed, one, filepath.Join(d, "stay")}, w, errb)
		}},
		{"browser-pick's none", func(d string, w, errb io.Writer) int {
			return browserPick([]string{"-run", runToken, "-pkg", "./internal/app", "-dir", "internal/app", listed, empty, filepath.Join(d, "a")}, w, errb)
		}},
		{"browser-pick's count", func(d string, w, errb io.Writer) int {
			return browserPick([]string{"-run", runToken, "-pkg", "./internal/app", "-dir", "internal/app", listed, one, filepath.Join(d, "a")}, w, errb)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var errb strings.Builder
			if rc := c.call(t.TempDir(), failingWriter{}, &errb); rc != 1 || !strings.Contains(errb.String(), "could not be written") {
				t.Fatalf("%s to a writer that refuses it: %d %q", c.name, rc, errb.String())
			}
		})
	}
	var out, errb strings.Builder
	if rc := browserPick([]string{"-run", runToken, "-pkg", "./internal/app", "-dir", "internal/app", listed, empty, filepath.Join(dir, "a")}, &out, &errb); rc != 0 || out.String() != "none\n" {
		t.Fatalf("browser-pick of the empty selection, its answer taken: %d %q %s", rc, out.String(), errb.String())
	}
}

func TestTheEmptySelectionPassesOnlyBySeal(t *testing.T) {
	dir := t.TempDir()
	listed := list(t, dir, "listed", "./internal/app", "discovered", "TestPage", "TestPlain")
	sel := filepath.Join(dir, "browser")
	rc, ref, msg := call(seal, "-run", runToken, "-pkg", "./internal/app", "-role", "browser", sel)
	if rc != 0 {
		t.Fatalf("seal of the empty selection: %d %s", rc, msg)
	}
	ref = strings.TrimSuffix(ref, "\n")
	d := t.TempDir()
	if rc, got, msg := call(browserPick, "-run", runToken, "-pkg", "./internal/app", "-dir", "internal/app", listed, ref, filepath.Join(d, "a")); rc != 0 || got != "none\n" {
		t.Fatalf("browser-pick of seal's empty selection: %d %q %s", rc, got, msg)
	}
	if rc, got, msg := call(split, "-run", runToken, "-pkg", "./internal/app", listed, ref, filepath.Join(d, "stay")); rc != 0 || got != "0\n" {
		t.Fatalf("split with seal's empty selection: %d %q %s", rc, got, msg)
	}
	other := writeFile(t, filepath.Join(dir, "hand-made"), "# end "+runToken+" ./internal/app browser 0 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n")
	if rc, got, msg := call(browserPick, "-run", runToken, "-pkg", "./internal/app", "-dir", "internal/app", listed, other, filepath.Join(d, "a2")); rc != 1 || got != "" || !strings.Contains(msg, "is not a ref") {
		t.Fatalf("browser-pick of an empty selection by its path: %d %q %q", rc, got, msg)
	}
}
