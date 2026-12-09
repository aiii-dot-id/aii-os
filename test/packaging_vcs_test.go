//go:build !windows

package test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeMinimalPackagingModule(t *testing.T, dir string) {
	t.Helper()
	write := func(rel, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	scripts := []string{
		"build-all.sh",
		"archives.sh",
		"release.sh",
		"assert-source-bound.sh",
		"third-party-licenses.sh",
		"deb/build-deb.sh",
		"windows/build-setup.sh",
		"macos/build-dmg.sh",
	}
	for _, s := range scripts {
		write(filepath.Join("packaging", s), readPackaging(t, strings.Split(s, "/")...), 0o755)
	}

	vcsModePath := filepath.Join(repoRoot(t), "packaging", "vcs-mode.sh")
	if b, err := os.ReadFile(vcsModePath); err == nil {
		write(filepath.Join("packaging", "vcs-mode.sh"), string(b), 0o644)
	}
	write("VERSION", "9.9.9\n", 0o644)
	write("LICENSE", "license\n", 0o644)
	write(".gitignore", "/dist/\n", 0o644)
	write("go.mod", "module example.invalid/vcsfixture\n\ngo 1.27\n", 0o644)

	write("cmd/aii-release/main.go", `package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "assets" {
		fmt.Println("fixture-sentinel-asset unsupported_platform amd64 linux")
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "licenses" {
		for i := 2; i+1 < len(os.Args); i++ {
			if os.Args[i] == "-o" {
				if err := os.WriteFile(os.Args[i+1], []byte("fixture third-party licenses\n"), 0o644); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				return
			}
		}
		os.Exit(2)
	}
}
`, 0o644)

	write("packaging/icon/main.go", `package main

import (
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] == "-o" {
			out := os.Args[i+1]
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if err := os.WriteFile(out, []byte("syso"), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(2)
}
`, 0o644)
}

func cleanVCSBaseEnv(tmp string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GOFLAGS", "BUILD_MACOS", "MAC_BUILDER", "SIGN_CMD", "SIGNTOOL", "IDENTITY",
			"AII_GO", "GO", "VERSION", "OUT", "CAND", "TOOL", "BIN_DIR", "AII_BUILDVCS", "AII_VCS_STATE",
			"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_CEILING_DIRECTORIES",
			"GIT_TEST_ASSUME_DIFFERENT_OWNER":
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"TMPDIR="+tmp,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GO="+goToolPath(),
		"BUILD_MACOS=0",
		"MAC_BUILDER=",
	)
	return append(env, extra...)
}

func runGitFixture(t *testing.T, dir, tmp string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = cleanVCSBaseEnv(tmp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initCommittedRepo(t *testing.T, dir, tmp, msg string) string {
	t.Helper()
	runGitFixture(t, dir, tmp, "init", "-q")
	runGitFixture(t, dir, tmp, "add", "-A")
	runGitFixture(t, dir, tmp,
		"-c", "user.name=fixture",
		"-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false",
		"commit", "-q", "-m", msg,
	)
	return runGitFixture(t, dir, tmp, "rev-parse", "HEAD")
}

func goBuildInfo(t *testing.T, bin, tmp string) (rev, mod string) {
	t.Helper()
	cmd := exec.Command(goToolPath(), "version", "-m", bin)
	cmd.Env = cleanVCSBaseEnv(tmp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go version -m %s: %v\n%s", bin, err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "build" {
			if v, ok := strings.CutPrefix(fields[1], "vcs.revision="); ok {
				rev = v
			}
			if v, ok := strings.CutPrefix(fields[1], "vcs.modified="); ok {
				mod = v
			}
		}
	}
	return rev, mod
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func TestPackagingVCSLessTreeIgnoresAncestorGit(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ws, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		setup func(t *testing.T, parent string) []string
	}{
		{
			name: "incomplete_ancestor_git",
			setup: func(t *testing.T, parent string) []string {
				if err := os.MkdirAll(filepath.Join(parent, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				return nil
			},
		},
		{
			name: "dubious_ownership_ancestor_git",
			setup: func(t *testing.T, parent string) []string {
				if err := os.WriteFile(filepath.Join(parent, "outer.txt"), []byte("outer\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				initCommittedRepo(t, parent, tmp, "outer")
				return []string{"GIT_TEST_ASSUME_DIFFERENT_OWNER=1"}
			},
		},
		{
			name: "valid_ancestor_git_never_stamps_parent_commit",
			setup: func(t *testing.T, parent string) []string {
				if err := os.WriteFile(filepath.Join(parent, "outer.txt"), []byte("outer\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				initCommittedRepo(t, parent, tmp, "outer")

				return []string{"GOFLAGS=-buildvcs=true"}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caseRoot := filepath.Join(ws, tc.name)
			parent := filepath.Join(caseRoot, "parent")
			tree := filepath.Join(parent, "tree")
			outDir := filepath.Join(caseRoot, "out")
			if err := os.MkdirAll(tree, 0o755); err != nil {
				t.Fatal(err)
			}
			extra := tc.setup(t, parent)
			writeMinimalPackagingModule(t, tree)

			cmd := exec.Command("sh", "packaging/build-all.sh")
			cmd.Dir = tree
			cmd.Env = cleanVCSBaseEnv(tmp, append([]string{"OUT=" + outDir}, extra...)...)
			gotBytes, err := cmd.CombinedOutput()
			got := string(gotBytes)

			if err == nil || !strings.Contains(got, "no build rule for asset fixture-sentinel-asset") {
				t.Fatalf("build-all.sh did not build cleanly past ancestor .git (exit=%d):\n%s", exitCodeOf(err), got)
			}
			toolBin := filepath.Join(outDir, "aii-release")
			if rev, mod := goBuildInfo(t, toolBin, tmp); rev != "" || mod != "" {
				t.Fatalf("VCS-less tree unexpectedly stamped VCS metadata (vcs.revision=%q vcs.modified=%q)", rev, mod)
			}
		})
	}
}

func TestPackagingRootCheckoutStampsAndOverridesGoFlagsAndGitEnv(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ws, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	repoA := filepath.Join(ws, "repoA")
	repoB := filepath.Join(ws, "repoB")
	writeMinimalPackagingModule(t, repoA)
	writeMinimalPackagingModule(t, repoB)
	if err := os.WriteFile(filepath.Join(repoB, "distinct.txt"), []byte("repoB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	revA := initCommittedRepo(t, repoA, tmp, "commit-A")
	revB := initCommittedRepo(t, repoB, tmp, "commit-B")
	if revA == revB {
		t.Fatalf("expected distinct commits, both %s", revA)
	}

	linkedWT := filepath.Join(ws, "linkedWT")
	runGitFixture(t, repoA, tmp, "worktree", "add", "-q", "--detach", linkedWT, revA)
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repoA, "worktree", "remove", "--force", linkedWT).Run()
	})

	runBuild := func(t *testing.T, dir, outDir string, extra ...string) string {
		t.Helper()
		cmd := exec.Command("sh", "packaging/build-all.sh")
		cmd.Dir = dir
		cmd.Env = cleanVCSBaseEnv(tmp, append([]string{"OUT=" + outDir}, extra...)...)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		if err == nil || !strings.Contains(got, "no build rule for asset fixture-sentinel-asset") {
			t.Fatalf("build-all.sh failed before sentinel asset check (exit=%d):\n%s", exitCodeOf(err), got)
		}
		return filepath.Join(outDir, "aii-release")
	}

	assertBound := func(t *testing.T, dir, bin, wantRev string, wantOK bool) string {
		t.Helper()
		cmd := exec.Command("sh", "packaging/assert-source-bound.sh", bin, wantRev)
		cmd.Dir = dir
		cmd.Env = cleanVCSBaseEnv(tmp)
		out, err := cmd.CombinedOutput()
		if wantOK && err != nil {
			t.Fatalf("assert-source-bound.sh refused %s for %s (exit=%d):\n%s", bin, wantRev, exitCodeOf(err), out)
		}
		if !wantOK && err == nil {
			t.Fatalf("assert-source-bound.sh unexpectedly accepted %s for %s:\n%s", bin, wantRev, out)
		}
		return string(out)
	}

	t.Run("normal_checkout_overrides_goflags_buildvcs_false", func(t *testing.T) {
		bin := runBuild(t, repoA, filepath.Join(ws, "out-normal"), "GOFLAGS=-buildvcs=false")
		assertBound(t, repoA, bin, revA, true)
	})

	t.Run("linked_worktree_overrides_goflags_buildvcs_false", func(t *testing.T) {
		bin := runBuild(t, linkedWT, filepath.Join(ws, "out-linked"), "GOFLAGS=-buildvcs=false")
		assertBound(t, linkedWT, bin, revA, true)
	})

	t.Run("two_clean_checkouts_git_env_cannot_hijack_build_all", func(t *testing.T) {
		bin := runBuild(t, repoA, filepath.Join(ws, "out-two-checkouts"),
			"GOFLAGS=-buildvcs=false",
			"GIT_DIR="+filepath.Join(repoB, ".git"),
			"GIT_WORK_TREE="+repoB,
		)
		assertBound(t, repoA, bin, revA, true)
		assertBound(t, repoA, bin, revB, false)
	})

	t.Run("locally_dirty_checkout_stamps_modified_true", func(t *testing.T) {
		dirtyRepo := filepath.Join(ws, "dirtyRepo")
		writeMinimalPackagingModule(t, dirtyRepo)
		revDirty := initCommittedRepo(t, dirtyRepo, tmp, "commit-dirty-base")
		if err := os.WriteFile(filepath.Join(dirtyRepo, "LICENSE"), []byte("modified\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := runBuild(t, dirtyRepo, filepath.Join(ws, "out-dirty"), "GOFLAGS=-buildvcs=false")
		rev, mod := goBuildInfo(t, bin, tmp)
		if rev != revDirty || mod != "true" {
			t.Fatalf("dirty checkout stamped vcs.revision=%q vcs.modified=%q, want %q and \"true\"", rev, mod, revDirty)
		}
		out := assertBound(t, dirtyRepo, bin, revDirty, false)
		if !strings.Contains(out, "MODIFIED tree") {
			t.Fatalf("assert-source-bound.sh refused dirty binary for wrong reason:\n%s", out)
		}
	})
}

func TestPackagingInvalidLocalGitRefusesClosedEvenInsideValidOuterRepo(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ws, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	outer := filepath.Join(ws, "valid-outer")
	if err := os.MkdirAll(outer, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outer, "outer.txt"), []byte("outer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initCommittedRepo(t, outer, tmp, "valid-outer")

	markers := []struct {
		name  string
		setup func(t *testing.T, tree string) []string
	}{
		{
			name: "empty_local_git_dir",
			setup: func(t *testing.T, tree string) []string {
				if err := os.MkdirAll(filepath.Join(tree, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				return nil
			},
		},
		{
			name: "malformed_local_git_file",
			setup: func(t *testing.T, tree string) []string {
				if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("not a gitdir line\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				return nil
			},
		},
		{
			name: "dangling_local_git_symlink",
			setup: func(t *testing.T, tree string) []string {
				if err := os.Symlink(filepath.Join(ws, "does-not-exist-target"), filepath.Join(tree, ".git")); err != nil {
					t.Fatal(err)
				}
				return nil
			},
		},
		{
			name: "dubious_ownership_local_git",
			setup: func(t *testing.T, tree string) []string {
				initCommittedRepo(t, tree, tmp, "local-dubious")
				return []string{"GIT_TEST_ASSUME_DIFFERENT_OWNER=1"}
			},
		},
	}

	for _, nested := range []bool{false, true} {
		scope := "standalone"
		if nested {
			scope = "inside_valid_outer_repo"
		}
		for _, m := range markers {
			t.Run(scope+"/"+m.name, func(t *testing.T) {
				var base string
				if nested {
					base = filepath.Join(outer, "sub-"+m.name)
				} else {
					base = filepath.Join(ws, "solo-"+m.name)
				}
				tree := filepath.Join(base, "tree")
				outDir := filepath.Join(ws, "out-"+scope+"-"+m.name)
				writeMinimalPackagingModule(t, tree)
				extra := m.setup(t, tree)

				cmd := exec.Command("sh", "packaging/build-all.sh")
				cmd.Dir = tree
				cmd.Env = cleanVCSBaseEnv(tmp, append([]string{"OUT=" + outDir}, extra...)...)
				gotBytes, err := cmd.CombinedOutput()
				got := string(gotBytes)
				rc := exitCodeOf(err)
				if rc == 0 {
					t.Fatalf("build-all.sh unexpectedly succeeded on invalid local .git:\n%s", got)
				}
				if strings.Contains(got, "no build rule for asset fixture-sentinel-asset") {
					t.Fatalf("build-all.sh built past invalid local .git (script exit=%d):\n%s", rc, got)
				}
				if !strings.Contains(got, "vcs-mode:") {
					t.Fatalf("build-all.sh did not fail closed at vcs-mode (script exit=%d):\n%s", rc, got)
				}
				if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
					t.Fatalf("build-all.sh created OUT=%s despite invalid local .git (%v)", outDir, statErr)
				}
			})
		}
	}
}

func TestPackagingAllSubPackagersResolveVCSAndSanitizeGitEnv(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ws, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	spyLog := filepath.Join(ws, "spy-go.log")
	spyGo := filepath.Join(ws, "spy-go")
	spyScript := `#!/bin/sh
printf 'ARGS=%s GIT_DIR=%s GIT_WORK_TREE=%s\n' "$*" "${GIT_DIR-<unset>}" "${GIT_WORK_TREE-<unset>}" >> "$SPY_LOG"
if [ "$1" = "run" ]; then
  # packaging/windows/build-setup.sh invokes ` + "`go run ./packaging/icon`" + ` before ` + "`go build`" + `.
  exit 0
fi
exit 42
`
	if err := os.WriteFile(spyGo, []byte(spyScript), 0o755); err != nil {
		t.Fatal(err)
	}

	assertFlagBeforePackage := func(t *testing.T, spName, line, wantBuildVCS string) {
		t.Helper()
		argsPart, _, _ := strings.Cut(strings.TrimPrefix(line, "ARGS="), " GIT_DIR=")
		fields := strings.Fields(argsPart)
		flagIdx, pkgIdx := -1, -1
		for i, tok := range fields {
			if tok == wantBuildVCS && flagIdx == -1 {
				flagIdx = i
			}
			if strings.HasPrefix(tok, "./") && pkgIdx == -1 {
				pkgIdx = i
			}
		}
		if flagIdx == -1 {
			t.Fatalf("%s did not pass %s: %s", spName, wantBuildVCS, line)
		}
		if pkgIdx != -1 && flagIdx > pkgIdx {
			t.Fatalf("%s passed %s AFTER package argument %q: %s", spName, wantBuildVCS, fields[pkgIdx], line)
		}
	}

	assertSpyBuild := func(t *testing.T, spName, wantBuildVCS string, wantRun bool) {
		t.Helper()
		raw, err := os.ReadFile(spyLog)
		if err != nil {
			t.Fatalf("%s spy log missing: %v", spName, err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		sawBuild, sawRun := false, false
		for _, line := range lines {
			if !strings.Contains(line, "GIT_DIR=<unset>") || !strings.Contains(line, "GIT_WORK_TREE=<unset>") {
				t.Fatalf("%s invoked go with inherited Git env: %s", spName, line)
			}
			if strings.HasPrefix(line, "ARGS=run ") {
				sawRun = true
				assertFlagBeforePackage(t, spName, line, wantBuildVCS)
			}
			if strings.HasPrefix(line, "ARGS=build ") {
				sawBuild = true
				assertFlagBeforePackage(t, spName, line, wantBuildVCS)
			}
		}
		if wantRun && !sawRun {
			t.Fatalf("%s never recorded a go run invocation:\n%s", spName, string(raw))
		}
		if !sawBuild {
			t.Fatalf("%s never recorded a go build invocation:\n%s", spName, string(raw))
		}
	}

	subPackagers := []struct {
		name, shell string
		args        []string
		expectRun   bool
		env         []string
	}{
		{"archives.sh", "sh", []string{"packaging/archives.sh", "linux"}, false, nil},
		{"build-deb.sh", "sh", []string{"packaging/deb/build-deb.sh"}, false, nil},
		{"build-setup.sh", "sh", []string{"packaging/windows/build-setup.sh"}, true, nil},
		// The public build-dmg.sh names no default signing identity and stops without one, before any VCS step;
		// the spy go exits before any signing, so a stand-in name reaches the steps under test.
		{"build-dmg.sh", "bash", []string{"packaging/macos/build-dmg.sh"}, false, []string{"IDENTITY=fixture-signing-identity"}},
	}

	parentEmpty := filepath.Join(ws, "parent-empty")
	if err := os.MkdirAll(filepath.Join(parentEmpty, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	treeNoVCS := filepath.Join(parentEmpty, "tree")
	writeMinimalPackagingModule(t, treeNoVCS)

	treeRepo := filepath.Join(ws, "tree-repo")
	writeMinimalPackagingModule(t, treeRepo)
	initCommittedRepo(t, treeRepo, tmp, "sub-packager-repo")

	outerValid := filepath.Join(ws, "outer-valid")
	if err := os.MkdirAll(outerValid, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outerValid, "o.txt"), []byte("o\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initCommittedRepo(t, outerValid, tmp, "outer-valid")
	treeDangling := filepath.Join(outerValid, "dangling")
	writeMinimalPackagingModule(t, treeDangling)
	if err := os.Symlink(filepath.Join(ws, "missing-target"), filepath.Join(treeDangling, ".git")); err != nil {
		t.Fatal(err)
	}

	for _, sp := range subPackagers {
		t.Run(sp.name+"/vcsless_under_broken_parent", func(t *testing.T) {
			_ = os.Remove(spyLog)
			cmd := exec.Command(sp.shell, sp.args...)
			cmd.Dir = treeNoVCS
			cmd.Env = cleanVCSBaseEnv(tmp,
				"GO="+spyGo,
				"OUT="+filepath.Join(ws, "out-nv-"+sp.name),
				"SPY_LOG="+spyLog,
				"GOFLAGS=-buildvcs=true",
				"GIT_DIR=/bogus/gitdir",
				"GIT_WORK_TREE=/bogus/worktree",
			)
			cmd.Env = append(cmd.Env, sp.env...)
			out, err := cmd.CombinedOutput()
			if exitCodeOf(err) != 42 {
				t.Fatalf("%s did not reach spy go build (exit=%d):\n%s", sp.name, exitCodeOf(err), out)
			}
			assertSpyBuild(t, sp.name, "-buildvcs=false", sp.expectRun)
		})

		t.Run(sp.name+"/valid_repo_overrides_goflags", func(t *testing.T) {
			_ = os.Remove(spyLog)
			cmd := exec.Command(sp.shell, sp.args...)
			cmd.Dir = treeRepo
			cmd.Env = cleanVCSBaseEnv(tmp,
				"GO="+spyGo,
				"OUT="+filepath.Join(ws, "out-vr-"+sp.name),
				"SPY_LOG="+spyLog,
				"GOFLAGS=-buildvcs=false",
				"GIT_DIR=/bogus/gitdir",
				"GIT_WORK_TREE=/bogus/worktree",
			)
			cmd.Env = append(cmd.Env, sp.env...)
			out, err := cmd.CombinedOutput()
			if exitCodeOf(err) != 42 {
				t.Fatalf("%s did not reach spy go build (exit=%d):\n%s", sp.name, exitCodeOf(err), out)
			}
			assertSpyBuild(t, sp.name, "-buildvcs=true", sp.expectRun)
		})

		t.Run(sp.name+"/dangling_local_git_in_outer_refuses", func(t *testing.T) {
			_ = os.Remove(spyLog)
			cmd := exec.Command(sp.shell, sp.args...)
			cmd.Dir = treeDangling
			cmd.Env = cleanVCSBaseEnv(tmp,
				"GO="+spyGo,
				"OUT="+filepath.Join(ws, "out-dl-"+sp.name),
				"SPY_LOG="+spyLog,
			)
			cmd.Env = append(cmd.Env, sp.env...)
			out, err := cmd.CombinedOutput()
			rc := exitCodeOf(err)
			if rc == 0 || rc == 42 || !strings.Contains(string(out), "vcs-mode:") {
				t.Fatalf("%s did not refuse dangling local .git at vcs-mode (exit=%d):\n%s", sp.name, rc, out)
			}
			if _, statErr := os.Stat(spyLog); !os.IsNotExist(statErr) {
				t.Fatalf("%s invoked go despite invalid local .git", sp.name)
			}
		})
	}
}

func TestReleasePrepareVCSGuardFailsClosedAndIgnoresCallerGitEnv(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ws, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	seedSentinels := func(t *testing.T, repo string) (string, string) {
		t.Helper()
		outSentinel := filepath.Join(repo, "dist", "sentinel.txt")
		candSentinel := filepath.Join(repo, "dist", "candidate", "sentinel.txt")
		for _, p := range []string{outSentinel, candSentinel} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return outSentinel, candSentinel
	}

	assertSentinelsSurvived := func(t *testing.T, outS, candS string) {
		t.Helper()
		for _, p := range []string{outS, candS} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("release.sh prepare cleared %s before failing closed: %v", p, err)
			}
		}
	}

	t.Run("vcs_less_tree_inside_valid_outer_repo_refused", func(t *testing.T) {
		outer := filepath.Join(ws, "prep-outer")
		if err := os.MkdirAll(outer, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outer, "outer.txt"), []byte("outer\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		initCommittedRepo(t, outer, tmp, "prep-outer")
		tree := filepath.Join(outer, "vcsless")
		writeMinimalPackagingModule(t, tree)
		outS, candS := seedSentinels(t, tree)

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = tree
		cmd.Env = cleanVCSBaseEnv(tmp)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		rc := exitCodeOf(err)
		if rc != 1 {
			t.Fatalf("expected release.sh own exit 1, got %d:\n%s", rc, got)
		}
		if strings.Contains(got, "=== candidate") {
			t.Fatalf("release.sh prepare proceeded past guard on VCS-less tree:\n%s", got)
		}
		if !strings.Contains(got, "prepare requires a git checkout") {
			t.Fatalf("expected non-git prepare refusal diagnostic, got:\n%s", got)
		}
		assertSentinelsSurvived(t, outS, candS)
	})

	t.Run("corrupt_git_index_status_failure_never_looks_clean", func(t *testing.T) {
		repo := filepath.Join(ws, "prep-corrupt-index")
		writeMinimalPackagingModule(t, repo)
		initCommittedRepo(t, repo, tmp, "corrupt-index-base")
		outS, candS := seedSentinels(t, repo)

		if err := os.WriteFile(filepath.Join(repo, ".git", "index"), []byte("NOT_A_VALID_INDEX_FILE"), 0o644); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = repo
		cmd.Env = cleanVCSBaseEnv(tmp)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		rc := exitCodeOf(err)
		if rc != 1 {
			t.Fatalf("expected release.sh own exit 1 (distinct from git's 128), got %d:\n%s", rc, got)
		}
		if strings.Contains(got, "=== candidate") {
			t.Fatalf("release.sh treated failed git status as clean and reached revision echo:\n%s", got)
		}
		if !strings.Contains(got, "git status failed") || !strings.Contains(got, "git exit 128") {
			t.Fatalf("missing status-failure diagnostic naming git exit 128 (script exit=%d):\n%s", rc, got)
		}
		assertSentinelsSurvived(t, outS, candS)
	})

	t.Run("dubious_ownership_local_git_refused_before_cleanup", func(t *testing.T) {
		repo := filepath.Join(ws, "prep-dubious")
		writeMinimalPackagingModule(t, repo)
		initCommittedRepo(t, repo, tmp, "dubious-base")
		outS, candS := seedSentinels(t, repo)

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = repo
		cmd.Env = cleanVCSBaseEnv(tmp, "GIT_TEST_ASSUME_DIFFERENT_OWNER=1")
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		rc := exitCodeOf(err)
		if rc != 1 {
			t.Fatalf("expected release.sh own exit 1 (distinct from git's 128), got %d:\n%s", rc, got)
		}
		if strings.Contains(got, "=== candidate") {
			t.Fatalf("release.sh proceeded past dubious ownership:\n%s", got)
		}
		assertSentinelsSurvived(t, outS, candS)
	})

	t.Run("unborn_head_refused_before_cleanup", func(t *testing.T) {
		repo := filepath.Join(ws, "prep-unborn")
		writeMinimalPackagingModule(t, repo)

		if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, repo, tmp, "init", "-q")
		outS, candS := seedSentinels(t, repo)

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = repo
		cmd.Env = cleanVCSBaseEnv(tmp)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		rc := exitCodeOf(err)
		if rc != 1 {
			t.Fatalf("expected release.sh own exit 1 (distinct from git's 128), got %d:\n%s", rc, got)
		}
		if strings.Contains(got, "=== candidate") {
			t.Fatalf("release.sh proceeded on unborn HEAD:\n%s", got)
		}
		if !strings.Contains(got, "cannot resolve HEAD revision") {
			t.Fatalf("expected unborn-HEAD refusal diagnostic, got:\n%s", got)
		}
		assertSentinelsSurvived(t, outS, candS)
	})

	t.Run("dirty_checkout_refused_before_cleanup", func(t *testing.T) {
		repo := filepath.Join(ws, "prep-dirty")
		writeMinimalPackagingModule(t, repo)
		initCommittedRepo(t, repo, tmp, "dirty-base")
		if err := os.WriteFile(filepath.Join(repo, "LICENSE"), []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		outS, candS := seedSentinels(t, repo)

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = repo
		cmd.Env = cleanVCSBaseEnv(tmp)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		rc := exitCodeOf(err)
		if rc != 1 || !strings.Contains(got, "working tree is dirty") {
			t.Fatalf("expected dirty-tree refusal (exit 1), got exit=%d:\n%s", rc, got)
		}
		assertSentinelsSurvived(t, outS, candS)
	})

	t.Run("two_clean_checkouts_git_env_and_goflags_cannot_hijack_prepare", func(t *testing.T) {
		repoA := filepath.Join(ws, "prep-repoA")
		repoB := filepath.Join(ws, "prep-repoB")
		writeMinimalPackagingModule(t, repoA)
		writeMinimalPackagingModule(t, repoB)
		if err := os.WriteFile(filepath.Join(repoB, "other.txt"), []byte("other\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		revA := initCommittedRepo(t, repoA, tmp, "prep-commit-A")
		revB := initCommittedRepo(t, repoB, tmp, "prep-commit-B")
		if revA == revB {
			t.Fatalf("expected distinct commits, both %s", revA)
		}

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = repoA
		cmd.Env = cleanVCSBaseEnv(tmp,
			"GOFLAGS=-buildvcs=false",
			"GIT_DIR="+filepath.Join(repoB, ".git"),
			"GIT_WORK_TREE="+repoB,
		)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)

		if exitCodeOf(err) != 1 || !strings.Contains(got, "no build rule for asset fixture-sentinel-asset") {
			t.Fatalf("prepare did not select revA and reach sentinel asset (exit=%d):\n%s", exitCodeOf(err), got)
		}
		wantBanner := "=== candidate 9.9.9 @ " + revA[:12]
		if !strings.Contains(got, wantBanner) {
			t.Fatalf("prepare did not select repoA's revision %s (got):\n%s", wantBanner, got)
		}
		if strings.Contains(got, revB[:12]) {
			t.Fatalf("prepare leaked repoB's revision %s:\n%s", revB[:12], got)
		}

		toolBin := filepath.Join(repoA, "dist", "aii-release")
		chkA := exec.Command("sh", "packaging/assert-source-bound.sh", toolBin, revA)
		chkA.Dir = repoA
		chkA.Env = cleanVCSBaseEnv(tmp)
		if outA, err := chkA.CombinedOutput(); err != nil {
			t.Fatalf("assert-source-bound.sh refused built binary for revA %s (exit=%d):\n%s", revA, exitCodeOf(err), outA)
		}
		chkB := exec.Command("sh", "packaging/assert-source-bound.sh", toolBin, revB)
		chkB.Dir = repoA
		chkB.Env = cleanVCSBaseEnv(tmp)
		if outB, err := chkB.CombinedOutput(); err == nil {
			t.Fatalf("assert-source-bound.sh unexpectedly accepted built binary for revB %s:\n%s", revB, outB)
		}
	})

	t.Run("dirty_other_checkout_git_env_cannot_falsely_dirty_clean_prepare", func(t *testing.T) {
		repoA := filepath.Join(ws, "prep-cleanA")
		repoB := filepath.Join(ws, "prep-dirtyB")
		writeMinimalPackagingModule(t, repoA)
		writeMinimalPackagingModule(t, repoB)
		revA := initCommittedRepo(t, repoA, tmp, "prep-clean-A")
		initCommittedRepo(t, repoB, tmp, "prep-dirty-B")
		if err := os.WriteFile(filepath.Join(repoB, "LICENSE"), []byte("dirtyB\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = repoA
		cmd.Env = cleanVCSBaseEnv(tmp,
			"GIT_DIR="+filepath.Join(repoB, ".git"),
			"GIT_WORK_TREE="+repoB,
		)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		if strings.Contains(got, "working tree is dirty") {
			t.Fatalf("clean repoA was falsely marked dirty by caller GIT_DIR/GIT_WORK_TREE pointing to repoB:\n%s", got)
		}
		if exitCodeOf(err) != 1 || !strings.Contains(got, "no build rule for asset fixture-sentinel-asset") {
			t.Fatalf("prepare did not proceed cleanly in repoA (exit=%d):\n%s", exitCodeOf(err), got)
		}
		wantBanner := "=== candidate 9.9.9 @ " + revA[:12]
		if !strings.Contains(got, wantBanner) {
			t.Fatalf("prepare did not select repoA's revision %s:\n%s", wantBanner, got)
		}
	})
}

func TestPackagingGoRunGeneratorsIsolateAncestorGitAndRetainMacHandoff(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(ws, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}

	realRunStopBuild := filepath.Join(ws, "go-real-run-stop-build")
	if err := os.WriteFile(realRunStopBuild, []byte("#!/bin/sh\nif [ \"$1\" = \"run\" ]; then\n  exec \"$REAL_GO\" \"$@\"\nfi\nexit 42\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	makeBrokenParentCopy := func(t *testing.T, slug string) string {
		t.Helper()
		parent := filepath.Join(ws, slug+"-parent")
		if err := os.MkdirAll(filepath.Join(parent, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		tree := filepath.Join(parent, "tree")
		writeMinimalPackagingModule(t, tree)
		return tree
	}

	t.Run("windows_icon_generator_runs_under_broken_parent_with_goflags_true", func(t *testing.T) {
		tree := makeBrokenParentCopy(t, "icon-ok")
		cmd := exec.Command("sh", "packaging/windows/build-setup.sh")
		cmd.Dir = tree
		cmd.Env = cleanVCSBaseEnv(tmp,
			"REAL_GO="+goToolPath(),
			"GO="+realRunStopBuild,
			"OUT="+filepath.Join(ws, "out-icon-ok"),
			"GOFLAGS=-buildvcs=true",
			"GIT_DIR=/bogus/gitdir",
			"GIT_WORK_TREE=/bogus/worktree",
		)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		if exitCodeOf(err) != 42 {
			t.Fatalf("build-setup.sh did not finish all 3 real go run icon calls and reach go build (exit=%d):\n%s", exitCodeOf(err), got)
		}
		if !strings.Contains(got, "==> aii.exe") {
			t.Fatalf("build-setup.sh did not get past resource generation:\n%s", got)
		}
	})

	t.Run("windows_icon_generator_negative_omitting_flag_fails", func(t *testing.T) {
		tree := makeBrokenParentCopy(t, "icon-neg")
		setupPath := filepath.Join(tree, "packaging", "windows", "build-setup.sh")
		raw, err := os.ReadFile(setupPath)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		const withFlag = `"$GO" run "$AII_BUILDVCS" ./packaging/icon`
		const withoutFlag = `"$GO" run ./packaging/icon`
		if !strings.Contains(src, withFlag) {
			t.Fatalf("build-setup.sh does not pass \"$AII_BUILDVCS\" to go run ./packaging/icon")
		}

		mutated := strings.Replace(src, withFlag, withoutFlag, 1)
		if err := os.WriteFile(setupPath, []byte(mutated), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "packaging/windows/build-setup.sh")
		cmd.Dir = tree
		cmd.Env = cleanVCSBaseEnv(tmp,
			"REAL_GO="+goToolPath(),
			"GO="+realRunStopBuild,
			"OUT="+filepath.Join(ws, "out-icon-neg"),
			"GOFLAGS=-buildvcs=true",
		)
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		rc := exitCodeOf(err)
		if rc == 0 || rc == 42 || !strings.Contains(got, "error obtaining VCS status") {
			t.Fatalf("mutated build-setup.sh without go run -buildvcs did not fail on broken parent .git (exit=%d):\n%s", rc, got)
		}
	})

	t.Run("third_party_licenses_runs_under_broken_parent_with_goflags_true", func(t *testing.T) {
		tree := makeBrokenParentCopy(t, "lic-ok")
		cmd := exec.Command("sh", "-c", `. packaging/third-party-licenses.sh && third_party_licenses "$GO"`)
		cmd.Dir = tree
		cmd.Env = cleanVCSBaseEnv(tmp,
			"GOFLAGS=-buildvcs=true",
			"GIT_DIR=/bogus/gitdir",
			"GIT_WORK_TREE=/bogus/worktree",
		)
		gotBytes, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("third_party_licenses failed under broken parent .git with GOFLAGS=-buildvcs=true (exit=%d):\n%s", exitCodeOf(err), gotBytes)
		}
		b, err := os.ReadFile(filepath.Join(tree, "THIRD_PARTY_LICENSES"))
		if err != nil || !strings.Contains(string(b), "fixture third-party licenses") {
			t.Fatalf("THIRD_PARTY_LICENSES not generated (%v): %q", err, string(b))
		}
	})

	t.Run("third_party_licenses_valid_repo_passes_buildvcs_true_before_package", func(t *testing.T) {
		repo := filepath.Join(ws, "lic-repo")
		writeMinimalPackagingModule(t, repo)
		initCommittedRepo(t, repo, tmp, "lic-repo")
		spyLog := filepath.Join(ws, "lic-spy.log")
		spyGo := filepath.Join(ws, "lic-spy-go")
		spyScript := "#!/bin/sh\nprintf 'ARGS=%s GIT_DIR=%s GIT_WORK_TREE=%s\\n' \"$*\" \"${GIT_DIR-<unset>}\" \"${GIT_WORK_TREE-<unset>}\" >> \"$SPY_LOG\"\necho 'spy licenses' > THIRD_PARTY_LICENSES\nexit 0\n"
		if err := os.WriteFile(spyGo, []byte(spyScript), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", `. packaging/third-party-licenses.sh && third_party_licenses "$GO"`)
		cmd.Dir = repo
		cmd.Env = cleanVCSBaseEnv(tmp,
			"GO="+spyGo,
			"SPY_LOG="+spyLog,
			"GOFLAGS=-buildvcs=false",
			"GIT_DIR=/bogus/gitdir",
			"GIT_WORK_TREE=/bogus/worktree",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("third_party_licenses on valid repo failed (exit=%d):\n%s", exitCodeOf(err), out)
		}
		lineBytes, err := os.ReadFile(spyLog)
		if err != nil {
			t.Fatalf("spy log missing: %v", err)
		}
		line := strings.TrimSpace(string(lineBytes))
		if !strings.Contains(line, "ARGS=run -buildvcs=true ./cmd/aii-release") ||
			!strings.Contains(line, "GIT_DIR=<unset>") || !strings.Contains(line, "GIT_WORK_TREE=<unset>") {
			t.Fatalf("third_party_licenses did not pass -buildvcs=true before ./cmd/aii-release with cleared Git env: %s", line)
		}
	})

	t.Run("third_party_licenses_negative_omitting_flag_fails", func(t *testing.T) {
		tree := makeBrokenParentCopy(t, "lic-neg")
		licPath := filepath.Join(tree, "packaging", "third-party-licenses.sh")
		raw, err := os.ReadFile(licPath)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		const withFlag = `"$1" run "$AII_BUILDVCS" ./cmd/aii-release`
		const withoutFlag = `"$1" run ./cmd/aii-release`
		if !strings.Contains(src, withFlag) {
			t.Fatalf("third-party-licenses.sh does not pass \"$AII_BUILDVCS\" to go run ./cmd/aii-release")
		}
		mutated := strings.Replace(src, withFlag, withoutFlag, 1)
		if err := os.WriteFile(licPath, []byte(mutated), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", `. packaging/third-party-licenses.sh && third_party_licenses "$GO"`)
		cmd.Dir = tree
		cmd.Env = cleanVCSBaseEnv(tmp, "GOFLAGS=-buildvcs=true")
		gotBytes, err := cmd.CombinedOutput()
		got := string(gotBytes)
		if err == nil || !strings.Contains(got, "error obtaining VCS status") {
			t.Fatalf("mutated third-party-licenses.sh without go run -buildvcs did not fail on broken parent .git (exit=%d):\n%s", exitCodeOf(err), got)
		}
	})

	t.Run("third_party_licenses_retains_prebuilt_mac_handoff_without_source", func(t *testing.T) {
		parent := filepath.Join(ws, "mac-handoff-parent")
		if err := os.MkdirAll(filepath.Join(parent, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		rdir := filepath.Join(parent, "rdir")
		if err := os.MkdirAll(filepath.Join(rdir, "packaging"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(rdir, "packaging", "third-party-licenses.sh"), []byte(readPackaging(t, "third-party-licenses.sh")), 0o644); err != nil {
			t.Fatal(err)
		}
		const handedOff = "handed-off third-party licenses from linux builder\n"
		if err := os.WriteFile(filepath.Join(rdir, "THIRD_PARTY_LICENSES"), []byte(handedOff), 0o644); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command("sh", "-c", `. packaging/third-party-licenses.sh && third_party_licenses nonexistent-go-binary`)
		cmd.Dir = rdir
		cmd.Env = cleanVCSBaseEnv(tmp, "GOFLAGS=-buildvcs=true")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prebuilt Mac handoff without go.mod failed (exit=%d):\n%s", exitCodeOf(err), out)
		}
		got, err := os.ReadFile(filepath.Join(rdir, "THIRD_PARTY_LICENSES"))
		if err != nil || string(got) != handedOff {
			t.Fatalf("handed-off THIRD_PARTY_LICENSES altered (%v): %q", err, string(got))
		}

		if err := os.Remove(filepath.Join(rdir, "THIRD_PARTY_LICENSES")); err != nil {
			t.Fatal(err)
		}
		cmd2 := exec.Command("sh", "-c", `. packaging/third-party-licenses.sh && third_party_licenses nonexistent-go-binary`)
		cmd2.Dir = rdir
		cmd2.Env = cleanVCSBaseEnv(tmp)
		if out, err := cmd2.CombinedOutput(); err == nil || !strings.Contains(string(out), "no THIRD_PARTY_LICENSES here") {
			t.Fatalf("missing THIRD_PARTY_LICENSES without source was not refused (exit=%d):\n%s", exitCodeOf(err), out)
		}
	})
}
