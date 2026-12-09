package test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/build"
	"go/build/constraint"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// selectedFiles is exactly the set the compiler would compile for dir
// on this row: go/build evaluates constraints the same way the build
// does, so this is the authority, not a re-implementation of it.
func selectedFiles(t *testing.T, dir, goos, goarch string) []string {
	t.Helper()
	c := build.Default
	c.GOOS, c.GOARCH, c.CgoEnabled = goos, goarch, false
	p, err := c.ImportDir(dir, 0)
	if err != nil {
		t.Fatalf("%s on %s/%s: %v", dir, goos, goarch, err)
	}
	return p.GoFiles
}

func withPrefix(files []string, prefix string) []string {
	var out []string
	for _, f := range files {
		if strings.HasPrefix(f, prefix) {
			out = append(out, f)
		}
	}
	return out
}

// The service installer is the sharp case. Register() shells out —
// systemctl on linux, launchctl on darwin — and neither binary exists
// on a mobile host. hostcap_mobile.go states the law that forbids even
// trying: "this topology cannot spawn subprocesses". The honest answer
// is already written: service_other.go reports "not automated on
// <GOOS> yet — the slot is ready; start it with the command above".
// It was simply unreachable from a mobile row.
func TestServiceInstallerSelectedPerPlatform(t *testing.T) {
	want := map[string]string{
		"linux":   "service_linux.go",
		"darwin":  "service_darwin.go",
		"windows": "service_windows.go",
		"android": "service_other.go",
		"ios":     "service_other.go",
	}
	dir := filepath.Join(repoRoot(t), "internal", "install")
	for _, r := range platformRows {
		got := withPrefix(selectedFiles(t, dir, r.goos, r.goarch), "service_")
		if len(got) != 1 {
			t.Errorf("%s: %d service implementations selected (%v) — exactly one must define Register/Unregister/StartCommand",
				r.goos, len(got), got)
			continue
		}
		if got[0] != want[r.goos] {
			t.Errorf("%s selects %s, want %s — %s cannot run what %s does",
				r.goos, got[0], want[r.goos], r.goos, got[0])
		}
	}
}

// guard:tree
func TestFilenameSuffixNeverLeaksAcrossTheAliasRule(t *testing.T) {
	for _, leak := range aliasLeaks(t, repoRoot(t)) {
		t.Error(leak.path + leak.why)
	}
}

// Every platform-conditional file compiles somewhere the repo ships.
// `!linux && !darwin && !windows` reads like "the rest", and selects
// nothing: android satisfies linux and ios satisfies darwin. Three files
// sat behind that line, never compiled, one of them describing rows it
// never reached.
//
// guard:tree
func TestEveryPlatformFileIsSelectedOnAShippedRow(t *testing.T) {
	root := repoRoot(t)
	sets, err := buildTagSets(root, seamBuilds)
	if err != nil {
		t.Fatal(err)
	}
	for _, dead := range zeroRowFiles(t, root, sets) {
		t.Error(dead.path + dead.why)
	}
}

// Both rules refuse what they are for, on a planted tree, and pass its
// decided control files.
//
// guard:tree
func TestThePlatformSelectionGuardsRefuseWhatTheyAreFor(t *testing.T) {
	// The planted checkout's path holds a space, which a folder name keeps
	// whole.
	root := filepath.Join(t.TempDir(), "a checkout")
	write := func(name, src string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module planted\n\ngo 1.22\n")
	write("bare_linux.go", "package p\n")
	write("restated_darwin.go", "//go:build darwin\n\npackage p\n")
	write("mobile_linux.go", "//go:build linux || android\n\npackage p\n")
	write("desktop_darwin.go", "//go:build darwin && !ios\n\npackage p\n")
	write("restated_linux_test.go", "//go:build linux\n\npackage p\n")
	write("rest_other.go", "//go:build !linux && !darwin && !windows\n\npackage p\n")
	write("unshipped_freebsd.go", "package p\n")
	write("acceptance.go", "//go:build acceptance\n\npackage p\n")
	write("mobile_other.go", "//go:build android || ios\n\npackage p\n")
	// A helper's seam build has its one tag; no build sets both seam tags
	// at once. Each tag is set only for its helper and the
	// module's packages that helper depends on: a seam file
	// there passes, and the same constraint anywhere else, or the other
	// helper's tag, is refused.
	write("both_seams.go", "//go:build handoverseams && scopedecideseams\n\npackage p\n")
	write("helper/h.go", "package h\n\nimport _ \"planted/dep\"\n")
	write("helper/seams_on.go", "//go:build unix && handoverseams\n\npackage h\n")
	write("helper/wrong_tag.go", "//go:build scopedecideseams\n\npackage h\n")
	write("dep/dep.go", "package dep\n")
	write("dep/seam_dep.go", "//go:build handoverseams\n\npackage dep\n")
	// sdhelper is built on unix alone, so the windows row has no build of
	// it: a row the helper does not support, not an incomplete graph.
	write("sdhelper/sd.go", "//go:build unix\n\npackage sd\n")
	write("sdhelper/seams_on.go", "//go:build unix && scopedecideseams\n\npackage sd\n")
	write("other/other.go", "package other\n")
	write("other/stray_seams.go", "//go:build unix && handoverseams\n\npackage other\n")
	// The ios row builds./internal/... and./mobile/... and what they
	// import, nothing else: an ios-only file in a package
	// that row builds passes, and so does one in a package it imports; the
	// same file in a test/ package, which no ios build compiles, is refused.
	write("internal/x/x.go", "package x\n\nimport _ \"planted/lib\"\n")
	write("internal/x/x_ios.go", "//go:build ios\n\npackage x\n")
	write("lib/lib.go", "package lib\n")
	write("lib/lib_ios.go", "//go:build ios\n\npackage lib\n")
	write("mobile/m/m.go", "package m\n")
	write("test/t/t.go", "package t\n")
	write("test/t/t_ios.go", "//go:build ios\n\npackage t\n")
	// Another module's files, in a directory of this tree, are not this
	// module's to decide: neither rule reads them.
	write("copied/go.mod", "module copied\n")
	write("copied/bare_linux.go", "package q\n")
	write("copied/with_cgo.go", "//go:build android && cgo\n\npackage q\n")

	if got, want := names(aliasLeaks(t, root)), "bare_linux.go restated_darwin.go"; got != want {
		t.Errorf("alias rule refused [%s], want [%s]", got, want)
	}
	sets, err := buildTagSets(root, []seamBuild{{"handoverseams", "./helper"}, {"scopedecideseams", "./sdhelper"}})
	if err != nil {
		t.Fatalf("the planted tree's seam builds: %v", err)
	}
	if got, want := names(zeroRowFiles(t, root, sets)), "both_seams.go rest_other.go stray_seams.go t_ios.go unshipped_freebsd.go wrong_tag.go"; got != want {
		t.Errorf("zero-row rule refused [%s], want [%s]", got, want)
	}

	// One missing dependency, on one supported row alone, is an incomplete
	// graph: the guard fails and names the row and the package, and never
	// takes it for a row the helper does not support.
	write("helper/missing_linux.go", "//go:build linux && !android\n\npackage h\n\nimport _ \"planted/missing\"\n")
	if _, err := buildTagSets(root, []seamBuild{{"handoverseams", "./helper"}}); err == nil || !strings.Contains(err.Error(), "incomplete graph") ||
		!strings.Contains(err.Error(), "linux/amd64") || !strings.Contains(err.Error(), "planted/missing") {
		t.Errorf("a missing dependency on linux alone: %v, want an incomplete graph on linux/amd64 naming planted/missing", err)
	}
}

// buildModeTags are the tree's tags that are not a platform: a file
// behind one is selected when its build asks for it, on the rows its
// other terms allow. live is the opt-in runs against real providers,
// which spend the operator's quota (internal/app/prompt_cache_live_test.go).
var buildModeTags = []string{"acceptance", "live"}

// seamBuild is a helper's seam build: its one tag and the package built
// with it, as this suite's TestMain builds them for its fixtures; a gate's
// own builds have none.
type seamBuild struct{ tag, pkg string }

var seamBuilds = []seamBuild{{"handoverseams", "./test/handover"}, {"scopedecideseams", "./test/scopedecide"}}

// tagSet is a set of tags the tree is really built with, tried alone,
// and where. On a row in all, every folder of the module counts;
// otherwise only the folders in, keyed "GOOS/GOARCH DIR" with DIR relative
// to the module's root, that the build compiles on that row.
type tagSet struct {
	tags []string
	all  map[string]bool
	in   map[string]bool
}

// counts says whether the set holds for the folder REL on the row R.
func (set tagSet) counts(r platformRow, rel string) bool {
	return set.all[r.String()] || set.in[r.String()+" "+rel]
}

// buildTagSets: no tags, and the build modes above, each on the folders
// every row really builds: on a row whose patterns are./... every folder,
// and on any other row (ios,./internal/... and./mobile/...) the packages
// of its patterns and every package of the module they import.
// Each seam build only for its helper and the module's packages it
// depends on, on the rows that build the helper at all. A
// file selectable only on a row that does not build its package, only with a
// tag on a package no build sets it for, or only with tags no build sets
// together, is refused.
//
// The records are read whole: a folder name
// is kept as go list -deps -json gives it, spaces and all, and every record's
// Error and DepsErrors are read. On a row where a helper has no file to
// build, the row is one the helper does not support, and adds no folder.
// Any other error is an incomplete graph, and fails the guard: a lookup that
// failed is never a lookup that completed.
func buildTagSets(root string, seams []seamBuild) ([]tagSet, error) {
	goBin := os.Getenv("AII_GO")
	if goBin == "" {
		goBin = "go"
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	var sets []tagSet
	for _, tags := range [][]string{nil, buildModeTags} {
		set := tagSet{tags, map[string]bool{}, map[string]bool{}}
		for _, r := range platformRows {
			if len(r.patterns) == 1 && r.patterns[0] == "./..." {
				set.all[r.String()] = true
				continue
			}
			pkgs, err := listDeps(goBin, root, strings.Join(tags, ","), r.patterns, r, false)
			if err != nil {
				return nil, err
			}
			if err := addFolders(set.in, pkgs, realRoot, root, r); err != nil {
				return nil, err
			}
		}
		sets = append(sets, set)
	}
	for _, s := range seams {
		in := map[string]bool{}
		for _, r := range platformRows {
			if !r.builds(s.pkg) {
				continue // a row that builds no test/ (ios), so no seam build either
			}
			pkgs, err := listDeps(goBin, root, s.tag, []string{s.pkg}, r, true)
			if err != nil {
				return nil, err
			}
			if err := addFolders(in, pkgs, realRoot, root, r); err != nil {
				return nil, err
			}
		}
		if len(in) == 0 {
			return nil, fmt.Errorf("go list named no package for the seam build of %s on any row", s.pkg)
		}
		sets = append(sets, tagSet{[]string{s.tag}, nil, in})
	}
	return sets, nil
}

// addFolders adds the folders of the module's own packages among PKGS, as
// they are on the row R, to IN.
func addFolders(in map[string]bool, pkgs []listedPackage, realRoot, root string, r platformRow) error {
	for _, p := range pkgs {
		if p.Module == nil || !p.Module.Main {
			continue
		}
		real, err := filepath.EvalSymlinks(p.Dir)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(realRoot, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return fmt.Errorf("go list named %q, outside the module's root %q", p.Dir, root)
		}
		in[r.String()+" "+rel] = true
	}
	return nil
}

// builds says whether the row's own patterns hold PKG: the ios row builds
// ./internal/... and./mobile/... alone, so no helper of test/ is built
// there.
func (r platformRow) builds(pkg string) bool {
	for _, p := range r.patterns {
		if p == pkg || p == "./..." {
			return true
		}
		if base, ok := strings.CutSuffix(p, "/..."); ok && (pkg == base || strings.HasPrefix(pkg, base+"/")) {
			return true
		}
	}
	return false
}

// listedPackage is the part of a go list -json record the guard reads.
type listedPackage struct {
	ImportPath string
	Dir        string
	Module     *struct{ Main bool }
	Error      *struct{ Err string }
	DepsErrors []*struct{ Err string }
	GoFiles    []string
}

// listDeps is the package graph of PATTERNS with TAGS on one row: the
// packages and what they import, every record read, or the reason the graph
// is incomplete. For a HELPER (one package), a row where the helper itself
// has no file to build, and no other error, gives no package.
func listDeps(goBin, root, tags string, patterns []string, r platformRow, helper bool) ([]listedPackage, error) {
	what := fmt.Sprintf("go list -deps -tags %q %s on %s", tags, strings.Join(patterns, " "), r)
	cmd := exec.Command(goBin, append([]string{"list", "-e", "-deps", "-json", "-tags", tags}, patterns...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS="+r.goos, "GOARCH="+r.goarch, "CGO_ENABLED=0", "PWD="+root)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %v\n%s", what, err, stderr.String())
	}
	var pkgs []listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%s: a record that does not read: %v", what, err)
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("%s gave no record", what)
	}
	// A helper's own record is the last: -deps lists what it imports first.
	last := pkgs[len(pkgs)-1]
	if helper && len(pkgs) == 1 && last.Error != nil && len(last.GoFiles) == 0 && len(last.DepsErrors) == 0 &&
		strings.Contains(last.Error.Err, "build constraints exclude all Go files") {
		return nil, nil
	}
	var problems []string
	for _, p := range pkgs {
		if p.Error != nil {
			problems = append(problems, p.ImportPath+": "+p.Error.Err)
		}
		for _, e := range p.DepsErrors {
			if e != nil {
				problems = append(problems, p.ImportPath+" (a dependency): "+e.Err)
			}
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("the build of %s on %s is an incomplete graph: %s", strings.Join(patterns, " "), r, strings.Join(problems, "; "))
	}
	return pkgs, nil
}

// selectionFinding is one refused file and why.
type selectionFinding struct{ path, why string }

// aliasLeaks names every non-test _linux.go or _darwin.go file whose
// mobile row is an alias rather than a decision.
func aliasLeaks(t *testing.T, root string) []selectionFinding {
	t.Helper()
	alsoSelectedOn := map[string]string{"linux": "android", "darwin": "ios"}
	var found []selectionFinding
	walkGo(t, root, func(path, name string) {
		if strings.HasSuffix(name, "_test.go") {
			return
		}
		for host, mobile := range alsoSelectedOn {
			if !strings.HasSuffix(name, "_"+host+".go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			expr := buildConstraint(t, path, src)
			if tag, ok := expr.(*constraint.TagExpr); expr != nil && !(ok && tag.Tag == host) {
				continue // explicit: the author said what they meant
			}
			found = append(found, selectionFinding{path, " is selected on GOOS=" + mobile + " as well as " + host +
				" — its name is its only constraint, and " + mobile + " satisfies the " + host + " tag. Say which way it goes: " +
				"`//go:build " + host + " || " + mobile + "` if " + mobile + " is meant to compile it, or `//go:build " + host + " && !" + mobile +
				"` and a sibling for " + mobile + " if not."})
		}
	})
	return found
}

// zeroRowFiles names every Go file that no shipped row compiles, with
// each of the tag sets the tree is built with, where it is built with it:
// go/build's MatchFile asks the compiler's own question of the name and the
// constraint together.
func zeroRowFiles(t *testing.T, root string, sets []tagSet) []selectionFinding {
	t.Helper()
	var found []selectionFinding
	walkGo(t, root, func(path, name string) {
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range platformRows {
			for _, set := range sets {
				if !set.counts(r, rel) {
					continue
				}
				c := build.Default
				c.GOOS, c.GOARCH, c.CgoEnabled, c.BuildTags = r.goos, r.goarch, false, set.tags
				ok, err := c.MatchFile(filepath.Dir(path), name)
				if err != nil {
					t.Fatal(err)
				}
				if ok {
					return
				}
			}
		}
		found = append(found, selectionFinding{path, " is compiled on none of the rows the repo ships " +
			"(android satisfies linux and ios satisfies darwin) — delete it, or give it the rows it is for"})
	})
	return found
}

// walkGo calls fn for every Go file in the tree, test files included,
// skipping testdata, vendor and dot directories (other agents' worktrees
// nest under.claude), and a directory with a go.mod of its own: that is
// another module, whose files no row builds as this module's and whose
// build lines are its author's (third_party/anet has a file for a cgo
// build, which the shipped Android program is and no row here is).
func walkGo(t *testing.T, root string, fn func(path, name string)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); path != root && (strings.HasPrefix(n, ".") || n == "vendor" || n == "testdata") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); path != root && err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".go") {
			fn(path, d.Name())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// buildConstraint parses the file's //go:build line from its header —
// the region before the package clause, which is the only place the
// toolchain honours one — or returns nil when it has none.
func buildConstraint(t *testing.T, path string, src []byte) constraint.Expr {
	t.Helper()
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			return nil
		}
		if constraint.IsGoBuild(line) {
			expr, err := constraint.Parse(line)
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			return expr
		}
	}
	return nil
}

// names reduces findings to their files' base names, sorted.
func names(found []selectionFinding) string {
	var out []string
	for _, f := range found {
		out = append(out, filepath.Base(f.path))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}
