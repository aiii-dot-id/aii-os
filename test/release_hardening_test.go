package test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func readPackaging(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{repoRoot(t), "packaging"}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNoBuildSiteStampsAVersion(t *testing.T) {
	root := repoRoot(t)
	stamp := regexp.MustCompile(`-X\s+\S*\.Version=`)
	var sites []string
	for _, dir := range []string{"packaging", filepath.Join(".github", "workflows")} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			switch filepath.Ext(path) {
			case ".sh", ".yml", ".md", ".ps1":
			default:
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(b), "\n") {
				if stamp.MatchString(line) {
					rel, _ := filepath.Rel(root, path)
					sites = append(sites, fmt.Sprintf("%s:%d", filepath.ToSlash(rel), i+1))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(sites) > 0 {
		t.Fatalf("a build site stamps a version with -ldflags -X; the version is compiled in (internal/version), and a stamp is a second path to it: %v", sites)
	}
}

func TestReleasePrepareRefusesAnUnsafeOutputPath(t *testing.T) {
	root := repoRoot(t)
	for _, bad := range []string{"/", "/tmp/anything", "..", "../x", "a/../b", "a/.."} {
		cmd := exec.Command("sh", "packaging/release.sh", "prepare")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "OUT="+bad)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("OUT=%q was accepted: %s", bad, out)
		}
		if !strings.Contains(string(out), "must be a relative path under the repo") {
			t.Fatalf("OUT=%q refused for the wrong reason (the guard did not fire): %s", bad, out)
		}
	}
}

func TestReleaseBindingIsNotPipedAwayAndCoversEveryExecutable(t *testing.T) {
	s := readPackaging(t, "release.sh")

	if regexp.MustCompile(`assert-source-bound\.sh[^\n]*[^|]\|[^|]`).MatchString(s) {
		t.Fatal("assert-source-bound.sh is piped again — a pipeline's status is sed's, and sed always succeeds")
	}
	if !strings.Contains(s, `2>&1) || die "$out"`) {
		t.Fatal("bind() no longer dies on the assertion's failure")
	}
	for _, site := range []string{
		`bind "$work/x/usr/bin/aii"`, `bind "$work/x/aii"`, `bind "$work/x/aii.exe"`, `bind "$exe"`,
		`bind "$work/x/usr/bin/aii-vulkan-probe"`, `bind "$work/x/aii-vulkan-probe"`,
		`bind "$work/x/AII OS.app/Contents/MacOS/aii"`, `bind "$work/x/AII OS.app/Contents/MacOS/AII OS"`,

		`bind "$work/x/usr/bin/aii-app"`, `bind "$work/x/aii-app"`, `bind "$work/x/AII OS.exe"`,
	} {
		if !strings.Contains(s, site) {
			t.Fatalf("an executable escaped source binding: %s", site)
		}
	}
}

func TestReleaseInventoryRequiresTheInstallers(t *testing.T) {
	s := readPackaging(t, "release.sh")
	for _, want := range []string{`"$OUT"/*.deb`, `MISSING $asset`, `.exe"`, `"AII-OS-${VERSION}.dmg"`, `MISSING installer`} {
		if !strings.Contains(s, want) {
			t.Fatalf("inventory does not require %s", want)
		}
	}
	if strings.Contains(s, `installers() { printf '%s\n' "aii-os_`) {
		t.Fatal("the Ubuntu package is listed as an installer outside the signed set again")
	}
}

func TestBuildAllForwardsIdentityAndFailsClosed(t *testing.T) {
	s := readPackaging(t, "build-all.sh")
	if strings.Contains(s, "SIGN_ID") {
		t.Fatal("SIGN_ID is back — a variable nothing reads")
	}
	if !strings.Contains(s, "IDENTITY=${IDENTITY:-} OUT=$rdir/out") {
		t.Fatal("IDENTITY is not forwarded to the remote build-dmg.sh")
	}
	if strings.Contains(s, "|| true") {
		t.Fatal("a failure is swallowed with || true")
	}
	if _, err := exec.LookPath("dpkg-deb"); err != nil {
		t.Skip("dpkg-deb not on this host; the live fail-closed probe needs the Debian packager")
	}
	out := t.TempDir()

	bin := t.TempDir()
	for name, script := range map[string]string{
		"uname": "#!/bin/sh\nprintf 'Linux\\n'\n",
		"ssh":   "#!/bin/sh\nexit 255\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	tree := t.TempDir()
	if cp, err := exec.Command("sh", "-c", `tar -C "$1" --exclude=./.git -cf - . | tar -C "$2" -xf -`, "sh", repoRoot(t), tree).CombinedOutput(); err != nil {
		t.Fatalf("the tree could not be copied: %v\n%s", err, cp)
	}
	cmd := exec.Command("sh", "packaging/build-all.sh")
	cmd.Dir = tree
	cmd.Env = buildAllCmdEnv(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "BUILD_MACOS=1", "MAC_BUILDER=nobody@127.0.0.1", "OUT="+out, "GO="+goToolPath())
	got, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("BUILD_MACOS=1 with no reachable Mac exited 0 — a candidate with no macOS package would be announced complete:\n%s", got)
	}
	if !strings.Contains(string(got), "staged (not packaged)") {
		t.Fatalf("failed for the wrong reason:\n%s", got)
	}
}

func buildAllCmdEnv(base []string, extra ...string) []string {
	out := make([]string, 0, len(base)+len(extra)+1)
	var goflags string
	for _, kv := range base {
		if v, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			goflags = strings.TrimSpace(v)
			continue
		}
		out = append(out, kv)
	}
	if goflags == "" {
		out = append(out, "GOFLAGS=-v")
	} else {
		out = append(out, "GOFLAGS="+goflags+" -v")
	}
	return append(out, extra...)
}

func TestBuildAllVerboseGoFlagsNamesFailingLocalGitRoot(t *testing.T) {
	t.Run("goflags_keep_what_is_set", func(t *testing.T) {
		if got := buildAllCmdEnv([]string{"PATH=/usr/bin", "GOFLAGS=-mod=readonly"}, "OUT=dist"); strings.Join(got, "|") != "PATH=/usr/bin|GOFLAGS=-mod=readonly -v|OUT=dist" {
			t.Fatalf("existing GOFLAGS were not preserved: %v", got)
		}
	})
	t.Run("build_all_names_the_failing_local_git_root", func(t *testing.T) {

		if runtime.GOOS == "windows" {
			t.Skip("build-all.sh runs only on the Linux and macOS release hosts")
		}
		ws, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		tmp := filepath.Join(ws, "tmp")
		bin := filepath.Join(ws, "bin")
		tree := filepath.Join(ws, "tree")
		for _, dir := range []string{tmp, bin, tree} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}

		goWrap := filepath.Join(bin, "go-first-build-only")
		for path, script := range map[string]string{
			goWrap:                      "#!/bin/sh\n\"$REAL_GO\" \"$@\" || exit $?\necho 'unexpected first go build success; stopping before packagers' >&2\nexit 99\n",
			filepath.Join(bin, "uname"): "#!/bin/sh\nprintf 'Linux\\n'\n",
			filepath.Join(bin, "ssh"):   "#!/bin/sh\nexit 255\n",
		} {
			if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if cp, err := exec.Command("sh", "-c", `tar -C "$1" --exclude=./.git -cf - . | tar -C "$2" -xf -`, "sh", repoRoot(t), tree).CombinedOutput(); err != nil {
			t.Fatalf("the tree could not be copied: %v\n%s", err, cp)
		}

		var sanitizedBase []string
		for _, kv := range os.Environ() {
			key, _, _ := strings.Cut(kv, "=")
			switch key {
			case "GOFLAGS", "BUILD_MACOS", "MAC_BUILDER", "SIGN_CMD", "SIGNTOOL", "IDENTITY",
				"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
				"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_CEILING_DIRECTORIES":
				continue
			}
			sanitizedBase = append(sanitizedBase, kv)
		}
		sanitizedBase = append(sanitizedBase, "GOFLAGS=-mod=readonly")

		t.Run("corrupt_local_git_index_names_failing_local_git_root", func(t *testing.T) {
			for _, args := range [][]string{
				{"init", "-q"},
				{"add", "VERSION"},
				{"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture"},
			} {
				g := exec.Command("git", append([]string{"-C", tree}, args...)...)
				g.Env = append(sanitizedBase, "TMPDIR="+tmp, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
				if out, err := g.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(tree, ".git")) })
			if err := os.WriteFile(filepath.Join(tree, ".git", "index"), []byte("NOT_A_VALID_INDEX_FILE"), 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command("sh", "packaging/build-all.sh")
			cmd.Dir = tree
			cmd.Env = buildAllCmdEnv(sanitizedBase,
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"TMPDIR="+tmp,
				"OUT="+filepath.Join(ws, "out-corrupt-index"),
				"REAL_GO="+goToolPath(),
				"GO="+goWrap,
				"BUILD_MACOS=0",
				"MAC_BUILDER=",
				"SIGN_CMD=",
				"SIGNTOOL=",
				"IDENTITY=",
				"GIT_CONFIG_GLOBAL=/dev/null",
				"GIT_CONFIG_NOSYSTEM=1",
			)
			gotBytes, err := cmd.CombinedOutput()
			got := string(gotBytes)
			if err == nil {
				t.Fatalf("build-all.sh unexpectedly succeeded with corrupt local .git/index:\n%s", got)
			}
			if strings.Contains(got, "unexpected first go build success") {
				t.Fatalf("first go build unexpectedly succeeded instead of failing on local VCS status:\n%s", got)
			}
			wantCmdLine := "# cd " + tree + "; git status --porcelain"
			if !strings.Contains(got, wantCmdLine) {
				t.Fatalf("missing failing git command and local directory %q in output:\n%s", wantCmdLine, got)
			}
			if !strings.Contains(got, "index file smaller than expected") {
				t.Fatalf("missing git index diagnostic in output:\n%s", got)
			}
		})

		t.Run("wrapper_stops_before_packagers_on_unexpected_first_build_success", func(t *testing.T) {
			if err := os.RemoveAll(filepath.Join(tree, ".git")); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "packaging/build-all.sh")
			cmd.Dir = tree
			cmd.Env = buildAllCmdEnv(sanitizedBase,
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"TMPDIR="+tmp,
				"OUT="+filepath.Join(ws, "out-wrapper-stop"),
				"REAL_GO="+goToolPath(),
				"GO="+goWrap,
				"BUILD_MACOS=0",
				"MAC_BUILDER=",
				"SIGN_CMD=",
				"SIGNTOOL=",
				"IDENTITY=",
			)
			gotBytes, err := cmd.CombinedOutput()
			got := string(gotBytes)
			if err == nil {
				t.Fatalf("wrapper did not stop build-all.sh after first go build succeeded:\n%s", got)
			}
			if !strings.Contains(got, "unexpected first go build success; stopping before packagers") || strings.Contains(got, "=== ubuntu") {
				t.Fatalf("wrapper did not stop before packagers:\n%s", got)
			}
		})
	})
}

func TestTheDiskImageIsMadeWithDiskutil(t *testing.T) {
	s := readPackaging(t, "macos", "build-dmg.sh")
	if strings.Contains(s, "hdiutil create") {
		t.Fatal("build-dmg.sh makes the image with `hdiutil create`, which macOS deprecates")
	}
	if !strings.Contains(s, `diskutil image create from --format UDZO --volumeName "AII OS" "$stage" "$dmg"`) {
		t.Fatal("build-dmg.sh does not make the image with `diskutil image create from`, UDZO, volume AII OS")
	}
}

func TestReleaseAttachCannotPipeAwayTheVerdict(t *testing.T) {
	s := readPackaging(t, "release.sh")
	if regexp.MustCompile(`"\$TOOL" verify[^\n]*[^|]\|[^|]`).MatchString(s) {
		t.Fatal("aii-release verify is piped again — its refusal would be indented and ignored")
	}
}

func TestReleasePrepareDiesOnAFailedInstallerCopy(t *testing.T) {
	s := readPackaging(t, "release.sh")
	if !strings.Contains(s, `|| die "copy $(basename "$a") into the candidate"`) {
		t.Fatal("a failed installer copy no longer fails prepare")
	}
}

func TestReleaseWorkflowCanActuallyRun(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "refs/tags/v") {
		t.Fatal("a tag gate is back — with workflow_dispatch and no tags, every run fails before building")
	}
	if strings.Contains(s, "files:") {
		t.Fatal("upload-artifact is given `files:` — it has no such input, and the missing required `path:` aborts the step")
	}
	uploads := strings.Count(s, "uses: actions/upload-artifact@v4")
	names := strings.Count(s, "name: aii-os-${{ matrix.")
	paths := strings.Count(s, "          path: |")
	if uploads == 0 || names != uploads || paths != uploads {
		t.Fatalf("%d upload steps, %d unique names, %d path inputs — a leg without its own name collides on the second run", uploads, names, paths)
	}
	if strings.Contains(s, "continue-on-error") {
		t.Fatal("a leg may pass while producing nothing again")
	}
	if strings.Contains(s, "platform: ios") {
		t.Fatal("the ios placeholder leg is back")
	}
}
